/**
 * Package migration 把本地资料库整体迁移到用户指定的目录。
 *
 * 迁移分六个阶段：预检、冻结、复制、重写、校验、提交。提交之前的任何失败或取消都会完整回滚：
 * 源目录保持不变，目标目录只清理本次创建的内容，资料库恢复可用。
 * 唯一的提交点是原子写入引导文件（storage.CommitBootstrap）。进程在任意时刻退出，
 * 下次启动都会按引导文件打开完整的旧库或新库，残留内容由 Service.Recover 清理。
 */
package migration

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/storage"
)

/** Phase 为迁移所处的阶段，取值写入审计记录。 */
type Phase = domain.StorageMigrationPhase

const (
	/** PhasePrecheck 检查目标目录、卷类型与可用空间，不改动任何内容。 */
	PhasePrecheck Phase = "precheck"
	/** PhaseFreeze 等待进行中的写入结束并冻结资料库。 */
	PhaseFreeze Phase = "freeze"
	/** PhaseCopy 把受管文件复制到目标内的暂存目录。 */
	PhaseCopy Phase = "copy"
	/** PhaseRewrite 改写数据库副本中的媒体路径。 */
	PhaseRewrite Phase = "rewrite"
	/** PhaseVerify 重新读取副本并核对摘要与数据库完整性。 */
	PhaseVerify Phase = "verify"
	/** PhaseCommit 放入正式位置、写引导文件并切换。写入引导文件之后不可取消。 */
	PhaseCommit Phase = "commit"
	/** PhaseRollback 表示正在撤销，只出现在进度回调中。 */
	PhaseRollback Phase = "rollback"
)

var (
	/** ErrMigrationRunning 表示已有一次迁移在进行，或另一个应用实例正在迁移。 */
	ErrMigrationRunning = errors.New("migration: another migration is running")
	/** ErrInvalidTarget 表示目标路径不可用：为空、不是目录，或与源目录相同、互为上下级。 */
	ErrInvalidTarget = errors.New("migration: invalid target directory")
	/** ErrTargetHasLibrary 表示目标目录里已有资料库。不会覆盖它。 */
	ErrTargetHasLibrary = errors.New("migration: target directory already contains a library")
	/** ErrTargetConflict 表示目标目录里已有同名的无关文件。 */
	ErrTargetConflict = errors.New("migration: target directory contains conflicting files")
	/** ErrTargetNotWritable 表示没有目标目录的写入权限。 */
	ErrTargetNotWritable = errors.New("migration: target directory is not writable")
	/** ErrTargetReadOnly 表示目标位于只读卷。 */
	ErrTargetReadOnly = errors.New("migration: target volume is read-only")
	/** ErrNetworkVolume 表示目标位于网络卷。SQLite 的 WAL 依赖共享内存，在网络文件系统上会损坏数据。 */
	ErrNetworkVolume = errors.New("migration: target is on a network volume")
	/** ErrInsufficientSpace 表示可用空间不足，具体数值见 SpaceError。 */
	ErrInsufficientSpace = errors.New("migration: not enough free space on target volume")
	/** ErrSourceUnavailable 表示源资料库无法读取，例如所在磁盘已经断开。 */
	ErrSourceUnavailable = errors.New("migration: source library is unavailable")
	/** ErrSourceDamaged 表示源数据库本身没有通过完整性检查。 */
	ErrSourceDamaged = errors.New("migration: source database is damaged")
	/** ErrVerifyFailed 表示副本与源不一致。 */
	ErrVerifyFailed = errors.New("migration: copied data failed verification")
	/**
	 * ErrRestartRequired 表示引导文件已经指向新目录，但运行中的资料库既没能切换，也没能撤回引导文件。
	 * 两份资料都完整。资料库会保持冻结，避免继续写入重启后不再使用的旧库；调用方应提示用户立即重启应用。
	 */
	ErrRestartRequired = errors.New("migration: restart required to finish switching")
)

/**
 * SpaceError 说明空间不足的具体数值。errors.Is(err, ErrInsufficientSpace) 成立。
 */
type SpaceError struct {
	Required  uint64
	Available uint64
}

func (e *SpaceError) Error() string {
	return fmt.Sprintf("%v: need %d bytes, have %d", ErrInsufficientSpace, e.Required, e.Available)
}

func (e *SpaceError) Unwrap() error { return ErrInsufficientSpace }

/**
 * Failure 为 Migrate 失败或取消时返回的错误。用户取消时 errors.Is(err, context.Canceled) 成立。
 */
type Failure struct {
	Phase Phase
	Err   error
	/** Rollback 为撤销过程中的错误，通常是目标磁盘断开。残留内容会在下次 Recover 时清理，资料库不受影响。 */
	Rollback error
}

func (e *Failure) Error() string {
	msg := fmt.Sprintf("migration: %s: %v", e.Phase, e.Err)
	if e.Rollback != nil {
		msg += fmt.Sprintf(" (rollback incomplete: %v)", e.Rollback)
	}
	return msg
}

func (e *Failure) Unwrap() []error {
	if e.Rollback == nil {
		return []error{e.Err}
	}
	return []error{e.Err, e.Rollback}
}

/**
 * Progress 为一次进度上报。字节与文件数按阶段分别计数，复制与校验阶段各自从零开始。
 */
type Progress struct {
	Phase      Phase
	DoneBytes  int64
	TotalBytes int64
	DoneFiles  int
	TotalFiles int
	/** CurrentFile 为相对数据目录的路径，没有正在处理的文件时为空。 */
	CurrentFile string
	/** Cancelable 为 false 时应禁用取消按钮。 */
	Cancelable bool
}

/** SkipReason 说明文件没有被迁移或没有被删除的原因。 */
type SkipReason string

const (
	/** SkipSymlink 表示符号链接。 */
	SkipSymlink SkipReason = "symlink"
	/** SkipIrregular 表示管道、套接字等非常规文件。 */
	SkipIrregular SkipReason = "irregular"
	/** SkipTemporary 表示写到一半的临时文件，其中可能有解密后的明文，不应复制。 */
	SkipTemporary SkipReason = "temporary"
	/** SkipUnreadable 表示文件无法读取。 */
	SkipUnreadable SkipReason = "unreadable"
	/** SkipModified 表示迁移之后内容被改动过，仅用于 RemoveOldData。 */
	SkipModified SkipReason = "modified"
	/** SkipFailed 表示删除失败，仅用于 RemoveOldData。 */
	SkipFailed SkipReason = "failed"
)

/**
 * SkippedFile 为一个没有处理的文件，Path 为相对数据目录的路径。
 */
type SkippedFile struct {
	Path   string     `json:"path"`
	Reason SkipReason `json:"reason"`
}

/**
 * FileRecord 为迁移清单中的一个文件。数据库改写过路径，新旧两份的摘要不同，其余文件两者一致。
 */
type FileRecord struct {
	Path         string `json:"path"`
	Size         int64  `json:"size"`
	SHA256       string `json:"sha256"`
	TargetSize   int64  `json:"target_size"`
	TargetSHA256 string `json:"target_sha256"`
}

/**
 * Result 为一次成功迁移的结果，供结果页展示与 RemoveOldData 使用。
 * 只应保存在内存里：清单中的图片文件名是明文内容的哈希，条目移入私密分组后不应再留存。
 * 重启之后移除旧数据依靠资料库内不含文件名的清单，见 Service.ListOldData 与 Service.RemoveOldDir。
 */
type Result struct {
	SourceDir string       `json:"source_dir"`
	TargetDir string       `json:"target_dir"`
	Files     []FileRecord `json:"files"`
	/** Dirs 为受管子目录，按从外到内排列。 */
	Dirs       []string      `json:"dirs"`
	TotalBytes int64         `json:"total_bytes"`
	Skipped    []SkippedFile `json:"skipped"`
	/** MissingMedia 为被条目引用、但迁移之前就已经丢失的图片。迁移不会因此失败。 */
	MissingMedia []string `json:"missing_media"`
	/** DamagedMedia 为内容与文件名哈希不符或为空的图片，已经原样复制。 */
	DamagedMedia []string `json:"damaged_media"`
	/** Warnings 为切换之后的收尾错误，新资料库已经生效，不影响使用。 */
	Warnings   []string  `json:"warnings"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
}

/**
 * Options 为创建 Service 的参数。
 */
type Options struct {
	Store *storage.Store
	/** BootstrapDir 为存放引导文件的固定目录，生产环境为 storage.DefaultDataDir()。 */
	BootstrapDir string
	/** ExtraPaths 为其他模块存放在数据目录根下、需要一起迁移的文件或目录名。 */
	ExtraPaths []string
}

/**
 * Service 执行数据目录迁移，同一时刻只允许一次。全部方法都会阻塞，应在后台 goroutine 调用。
 */
type Service struct {
	store        *storage.Store
	bootstrapDir string
	roots        []string
	mu           sync.Mutex

	/** volume 与 hook 供测试替换卷信息、注入失败与暂停。 */
	volume func(path string) (volumeInfo, error)
	hook   func(point, path string) error
}

/** managedRoots 为数据库之外的受管目录。 */
var managedRoots = []string{"media", "models", "backups"}

/**
 * New 创建迁移服务。
 */
func New(opts Options) (*Service, error) {
	if opts.Store == nil || strings.TrimSpace(opts.BootstrapDir) == "" {
		return nil, fmt.Errorf("%w: migration requires store and bootstrap directory", domain.ErrInvalidArgument)
	}
	boot, err := filepath.Abs(strings.TrimSpace(opts.BootstrapDir))
	if err != nil {
		return nil, fmt.Errorf("migration: resolve bootstrap directory: %w", err)
	}
	roots := append([]string(nil), managedRoots...)
	for _, name := range opts.ExtraPaths {
		// 只接受根下的单级名称，数据库与本模块自己的文件不能当作普通文件复制。
		if name != filepath.Base(name) || !filepath.IsLocal(name) || name == "." || isReservedName(name) {
			return nil, fmt.Errorf("%w: unsupported managed path %q", domain.ErrInvalidArgument, name)
		}
		roots = append(roots, name)
	}
	return &Service{
		store: opts.Store, bootstrapDir: boot, roots: roots,
		volume: statVolume, hook: func(string, string) error { return nil },
	}, nil
}

func isReservedName(name string) bool {
	return strings.HasPrefix(name, storage.DefaultDatabaseFileName) || name == storage.BootstrapFileName ||
		strings.HasPrefix(name, stagingPrefix) || strings.HasPrefix(name, pendingPrefix)
}

/**
 * Migrate 把资料库迁移到 targetDir 并热切换。成功后全部仓储直接读写新目录，旧目录保留。
 * @param ctx 取消后回滚并返回 *Failure。写入引导文件之后取消不再生效。
 * @param onProgress 在调用方的 goroutine 内同步回调，可为 nil。界面代码须自行切回界面线程再更新信号。
 * @returns 失败时为 *Failure；已有迁移在进行时为 ErrMigrationRunning。
 */
func (s *Service) Migrate(ctx context.Context, targetDir string, onProgress func(Progress)) (*Result, error) {
	if !s.mu.TryLock() {
		return nil, ErrMigrationRunning
	}
	defer s.mu.Unlock()
	// 先清理上次中断的残留，否则它们会占用空间，或让同一目标被误判为冲突。离线磁盘上的残留留待以后处理。
	if _, err := s.recoverLocked(ctx); err != nil {
		return nil, &Failure{Phase: PhasePrecheck, Err: err}
	}
	r := &run{s: s, progress: newProgressMeter(onProgress), started: time.Now().UTC()}
	res, err := r.execute(ctx, targetDir)
	if err == nil {
		return res, nil
	}
	return nil, &Failure{Phase: r.failedPhase, Err: normalizeError(ctx, err), Rollback: r.rollbackErr}
}

/**
 * normalizeError 让取消与空间耗尽总能用固定的错误值识别，SQLite 与文件系统各有自己的表达方式。
 */
func normalizeError(ctx context.Context, err error) error {
	if ctx.Err() != nil && !errors.Is(err, ctx.Err()) && !errors.Is(err, ErrRestartRequired) {
		return errors.Join(ctx.Err(), err)
	}
	if errors.Is(err, syscall.ENOSPC) && !errors.Is(err, ErrInsufficientSpace) {
		return fmt.Errorf("%w: %w", ErrInsufficientSpace, err)
	}
	return err
}

/**
 * run 为一次迁移的运行状态。
 */
type run struct {
	s           *Service
	progress    *progressMeter
	started     time.Time
	failedPhase Phase
	rollbackErr error
}

func (r *run) enter(ctx context.Context, phase Phase) error {
	r.failedPhase = phase
	r.progress.start(phase, 0, 0)
	if err := ctx.Err(); err != nil {
		return err
	}
	return r.s.hook(string(phase), "")
}

func (r *run) execute(ctx context.Context, targetDir string) (_ *Result, err error) {
	s := r.s
	if err := r.enter(ctx, PhasePrecheck); err != nil {
		return nil, err
	}
	plan, err := s.precheck(ctx, targetDir)
	if err != nil {
		return nil, err
	}

	if err := r.enter(ctx, PhaseFreeze); err != nil {
		return nil, err
	}
	frozen, err := s.store.Freeze(ctx)
	if err != nil {
		return nil, err
	}
	keepFrozen := false
	defer func() {
		if !keepFrozen {
			_ = frozen.Release()
		}
	}()

	if err := r.enter(ctx, PhaseCopy); err != nil {
		return nil, err
	}
	// 冻结之后重新列出文件，预检到冻结之间可能又有新内容。
	list, err := s.scan(ctx, frozen.BaseDir())
	if err != nil {
		return nil, err
	}
	area, err := s.createStaging(plan, r.started)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil && !keepFrozen {
			r.progress.start(PhaseRollback, 0, 0)
			r.rollbackErr = errors.Join(r.rollbackErr, area.rollback())
		}
		area.close()
	}()

	res := &Result{SourceDir: frozen.BaseDir(), TargetDir: plan.TargetDir, StartedAt: r.started, Skipped: list.skipped}
	if err := r.copyAll(ctx, list, area, res); err != nil {
		return nil, err
	}

	if err := r.enter(ctx, PhaseRewrite); err != nil {
		return nil, err
	}
	if err := r.rewriteDatabase(ctx, area, res); err != nil {
		return nil, err
	}

	if err := r.enter(ctx, PhaseVerify); err != nil {
		return nil, err
	}
	if err := r.verify(ctx, frozen, area, res); err != nil {
		return nil, err
	}

	if err := r.enter(ctx, PhaseCommit); err != nil {
		return nil, err
	}
	keepFrozen, err = r.commit(ctx, frozen, area, res)
	if err != nil {
		return nil, err
	}
	s.finish(context.WithoutCancel(ctx), area, res)
	return res, nil
}

/**
 * commit 把副本移入正式位置，写引导文件并切换。
 * @returns keepFrozen 为 true 时引导文件与运行中的资料库不一致，见 ErrRestartRequired。
 */
func (r *run) commit(ctx context.Context, frozen *storage.FrozenStore, area *staging, res *Result) (keepFrozen bool, err error) {
	s := r.s
	if err := area.prepareCommit(res); err != nil {
		return false, err
	}
	for _, root := range append(append([]string(nil), s.roots...), storage.DefaultDatabaseFileName) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if err := area.promote(root); err != nil {
			return false, err
		}
		if err := s.hook("promoted", root); err != nil {
			return false, err
		}
	}
	if err := area.syncTarget(); err != nil {
		return false, err
	}
	previous, err := readBootstrap(s.bootstrapDir)
	if err != nil {
		return false, err
	}
	if err := errors.Join(s.hook("before-bootstrap", ""), ctx.Err()); err != nil {
		return false, err
	}

	// 从这里开始不再响应取消。写入报错时文件仍可能已经替换成功，必须按撤回处理。
	r.progress.lock()
	err = storage.CommitBootstrap(s.bootstrapDir, res.TargetDir, area.rec.Staging)
	if err == nil {
		err = s.hook("after-bootstrap", "")
	}
	if err == nil {
		err = frozen.SwitchTo(context.WithoutCancel(ctx), res.TargetDir)
	}
	if err == nil {
		return false, nil
	}
	restoreErr := s.hook("restore-bootstrap", "")
	if restoreErr == nil {
		restoreErr = restoreBootstrap(s.bootstrapDir, previous)
	}
	if restoreErr != nil {
		return true, fmt.Errorf("%w: %w", ErrRestartRequired, errors.Join(err, restoreErr))
	}
	return false, err
}

/**
 * finish 完成切换之后的收尾：审计记录、旧目录中的敏感内容与暂存目录。
 * 新资料库此时已经生效，这里的错误只作为提示。旧目录的清理由资料库自身的登记跟踪，失败时下次启动会补做，
 * 因此不必为它保留暂存目录；其余没有完成的部分由 Recover 补做。
 */
func (s *Service) finish(ctx context.Context, area *staging, res *Result) {
	res.FinishedAt = time.Now().UTC()
	if err := errors.Join(s.hook("switched", ""), s.recordSuccess(ctx, res)); err != nil {
		res.Warnings = append(res.Warnings, err.Error())
	} else if err := area.discard(); err != nil {
		res.Warnings = append(res.Warnings, err.Error())
	}
	if err := s.scrubSource(ctx, res); err != nil {
		res.Warnings = append(res.Warnings, err.Error())
	}
}

/**
 * recordSuccess 确认新资料库中有本次迁移的审计记录。记录通常已随副本写入，缺失时在此补上。
 * 失败与取消不写：源目录必须保持逐字节不变，写库会破坏这一点。
 */
func (s *Service) recordSuccess(ctx context.Context, res *Result) error {
	repo := s.store.StorageMigrations()
	records, err := repo.List(ctx, 0)
	if err != nil {
		return err
	}
	for _, rec := range records {
		// 上次在写入记录之后、清理暂存目录之前中断时会再次走到这里。
		if rec.SourceDir == res.SourceDir && rec.TargetDir == res.TargetDir && rec.StartedAt.Equal(res.StartedAt) {
			return nil
		}
	}
	finished := res.FinishedAt
	return repo.Begin(ctx, &domain.StorageMigrationRecord{
		SourceDir: res.SourceDir, TargetDir: res.TargetDir, Phase: PhaseCommit,
		FileCount: int64(len(res.Files)), TotalBytes: res.TotalBytes,
		Result: domain.StorageMigrationSucceeded, StartedAt: res.StartedAt, FinishedAt: &finished,
	})
}

/**
 * scrubSource 清除旧目录中的敏感凭证。它们在新库里会按时销毁，留在旧目录等于取消了销毁。
 * 旧目录没有敏感内容时不会被改动。
 */
func (s *Service) scrubSource(ctx context.Context, res *Result) error {
	if err := s.store.ScrubRetiredDir(ctx, res.SourceDir); err != nil {
		return fmt.Errorf("migration: remove secrets from previous directory: %w", err)
	}
	return nil
}

/** progressInterval 为同一阶段内两次上报的最短间隔，避免数万个小文件淹没界面线程。 */
const progressInterval = 50 * time.Millisecond

/**
 * progressMeter 汇总进度并限制上报频率。阶段开始与结束总会上报。
 */
type progressMeter struct {
	fn   func(Progress)
	p    Progress
	last time.Time
}

func newProgressMeter(fn func(Progress)) *progressMeter {
	if fn == nil {
		fn = func(Progress) {}
	}
	return &progressMeter{fn: fn, p: Progress{Cancelable: true}}
}

func (m *progressMeter) start(phase Phase, totalBytes int64, totalFiles int) {
	m.p = Progress{Phase: phase, TotalBytes: totalBytes, TotalFiles: totalFiles, Cancelable: phase != PhaseRollback}
	m.emit(true)
}

/**
 * lock 在越过提交点时通知界面不可再取消。
 */
func (m *progressMeter) lock() {
	m.p.Cancelable = false
	m.emit(true)
}

func (m *progressMeter) file(path string) {
	m.p.CurrentFile = path
	m.emit(false)
}

func (m *progressMeter) add(n int64) {
	m.p.DoneBytes += n
	// 文件可能在预估之后变大，总数随之上调，避免出现超过百分之百的进度。
	m.p.TotalBytes = max(m.p.TotalBytes, m.p.DoneBytes)
	m.emit(false)
}

func (m *progressMeter) fileDone() {
	m.p.DoneFiles++
	m.emit(m.p.DoneFiles == m.p.TotalFiles)
}

func (m *progressMeter) emit(force bool) {
	now := time.Now()
	if !force && now.Sub(m.last) < progressInterval {
		return
	}
	m.last = now
	m.fn(m.p)
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}
