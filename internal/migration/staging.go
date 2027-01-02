package migration

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/storage"
)

const (
	/** stagingPrefix 为目标目录内暂存目录的名称前缀，其后是随机标识。 */
	stagingPrefix = ".amberclipper-migration-"
	/** pendingPrefix 与 pendingSuffix 组成引导目录内的登记文件名，用于在异常退出后找到暂存目录。 */
	pendingPrefix = "storage_migration_"
	pendingSuffix = ".pending.json"
	/** manifestName 为暂存目录内的清单文件名，存在即表示副本已经完整，可能开始移入正式位置。 */
	manifestName = "manifest.json"
)

/**
 * errTargetInUse 表示目标目录曾经作为资料库使用过，其中可能有别处没有的内容，不能当作残留副本删除。
 */
var errTargetInUse = errors.New("migration: target directory has been used as a library")

/** errTargetOffline 表示目标磁盘没有连接，残留内容暂时无法清理。 */
var errTargetOffline = errors.New("migration: target volume is not connected")

/**
 * pendingRecord 在创建暂存目录之前写入引导目录。异常退出后，它是找到其他磁盘上残留副本的唯一线索。
 */
type pendingRecord struct {
	SourceDir string `json:"source_dir"`
	TargetDir string `json:"target_dir"`
	Staging   string `json:"staging"`
	/** Anchor 为迁移之前目标路径上已经存在的最近一级目录。它不存在说明磁盘没有连接。 */
	Anchor string `json:"anchor"`
	/** CreatedDirs 为本次创建的目标目录及其上级，按从内到外排列。 */
	CreatedDirs []string  `json:"created_dirs"`
	StartedAt   time.Time `json:"started_at"`
}

/**
 * manifestFile 为写入暂存目录的清单。
 */
type manifestFile struct {
	Result Result `json:"result"`
	/** KeepDirs 为目标中原本就有的同名目录，撤回时不能删除。 */
	KeepDirs []string `json:"keep_dirs"`
}

/**
 * staging 管理一次迁移在目标内创建的全部内容，以及引导目录中的登记文件。
 *
 * 移入正式位置时以重命名逐项进行，因此「某个文件是否已经移入」可以由它是否还在暂存目录里准确判断，
 * 不需要另外记录进度，异常退出后同样成立。
 */
type staging struct {
	rec         pendingRecord
	pendingPath string
	/** lock 为持有独占锁的登记文件句柄，让其他实例知道迁移仍在进行。 */
	lock *os.File
	keep []string
}

func (a *staging) path(rel string) string {
	return filepath.Join(a.rec.TargetDir, a.rec.Staging, rel)
}

func (a *staging) target(rel string) string {
	return filepath.Join(a.rec.TargetDir, rel)
}

/**
 * createStaging 先登记再创建目录，任何时刻中断都不会留下无法找回的副本。
 */
func (s *Service) createStaging(plan *Plan, started time.Time) (_ *staging, err error) {
	var id [8]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, fmt.Errorf("migration: generate staging id: %w", err)
	}
	name := hex.EncodeToString(id[:])
	a := &staging{
		pendingPath: filepath.Join(s.bootstrapDir, pendingPrefix+name+pendingSuffix),
		rec: pendingRecord{
			SourceDir: plan.SourceDir, TargetDir: plan.TargetDir, Staging: stagingPrefix + name,
			Anchor: plan.anchor, StartedAt: started,
		},
	}
	for dir := plan.TargetDir; dir != plan.anchor; dir = filepath.Dir(dir) {
		a.rec.CreatedDirs = append(a.rec.CreatedDirs, dir)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, a.rollback())
			a.close()
		}
	}()

	if err := os.MkdirAll(s.bootstrapDir, 0o755); err != nil {
		return a, fmt.Errorf("migration: create bootstrap directory: %w", err)
	}
	if a.lock, err = os.OpenFile(a.pendingPath, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600); err != nil {
		return a, fmt.Errorf("migration: create pending record: %w", err)
	}
	if ok, err := tryLock(a.lock); err != nil || !ok {
		return a, errors.Join(errors.New("migration: lock pending record"), err)
	}
	raw, err := json.Marshal(a.rec)
	if err != nil {
		return a, err
	}
	if _, err := a.lock.Write(raw); err != nil {
		return a, fmt.Errorf("migration: write pending record: %w", err)
	}
	if err := errors.Join(a.lock.Sync(), syncDir(s.bootstrapDir)); err != nil {
		return a, fmt.Errorf("migration: sync pending record: %w", err)
	}

	mode := fs.FileMode(0o755)
	if info, err := os.Stat(plan.SourceDir); err == nil {
		mode = info.Mode().Perm() | 0o700
	}
	if err := os.MkdirAll(plan.TargetDir, mode); err != nil {
		return a, fmt.Errorf("migration: create target directory: %w", err)
	}
	if err := os.Mkdir(a.path(""), 0o700); err != nil {
		return a, fmt.Errorf("migration: create staging directory: %w", err)
	}
	return a, nil
}

func (a *staging) close() {
	if a.lock != nil {
		_ = a.lock.Close()
	}
}

/**
 * prepareCommit 写入清单，此后才允许移入正式位置。
 */
func (a *staging) prepareCommit(res *Result) error {
	a.keep = nil
	for _, dir := range res.Dirs {
		if exists(a.target(dir)) {
			a.keep = append(a.keep, dir)
		}
	}
	raw, err := json.Marshal(manifestFile{Result: *res, KeepDirs: a.keep})
	if err != nil {
		return err
	}
	tmp := a.path(manifestName + ".tmp")
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("migration: write manifest: %w", err)
	}
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	if err := errors.Join(err, f.Close()); err != nil {
		return fmt.Errorf("migration: write manifest: %w", err)
	}
	if err := os.Rename(tmp, a.path(manifestName)); err != nil {
		return fmt.Errorf("migration: write manifest: %w", err)
	}
	return syncDir(a.path(""))
}

/**
 * readManifest 读取清单。没有清单说明尚未开始移入正式位置，返回 nil。
 */
func (a *staging) readManifest() (*manifestFile, error) {
	raw, err := os.ReadFile(a.path(manifestName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("migration: read manifest: %w", err)
	}
	var m manifestFile
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("migration: parse manifest: %w", err)
	}
	return &m, nil
}

/**
 * promote 把暂存目录中的一项移入正式位置。目标已有同名目录时逐层并入，不触碰其中已有的文件。
 */
func (a *staging) promote(rel string) error {
	src, err := os.Lstat(a.path(rel))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("migration: inspect staged %s: %w", rel, err)
	}
	dst, err := os.Lstat(a.target(rel))
	if errors.Is(err, fs.ErrNotExist) {
		err = renameNoReplace(a.path(rel), a.target(rel))
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("%w: %s", ErrTargetConflict, rel)
		}
		return err
	}
	if err != nil {
		return fmt.Errorf("migration: inspect target %s: %w", rel, err)
	}
	if !src.IsDir() || !dst.IsDir() {
		return fmt.Errorf("%w: %s", ErrTargetConflict, rel)
	}
	entries, err := os.ReadDir(a.path(rel))
	if err != nil {
		return fmt.Errorf("migration: list staged %s: %w", rel, err)
	}
	for _, entry := range entries {
		if err := a.promote(filepath.Join(rel, entry.Name())); err != nil {
			return err
		}
	}
	return syncDir(a.target(rel))
}

/**
 * syncTarget 让重命名的结果落盘，之后才能写引导文件。
 */
func (a *staging) syncTarget() error {
	if err := syncFile(a.target(storage.DefaultDatabaseFileName)); err != nil {
		return fmt.Errorf("migration: sync target database: %w", err)
	}
	dirs := []string{a.path(""), a.rec.TargetDir}
	for _, dir := range a.rec.CreatedDirs {
		dirs = append(dirs, filepath.Dir(dir))
	}
	for _, dir := range dirs {
		if err := syncDir(dir); err != nil {
			return fmt.Errorf("migration: sync target directory: %w", err)
		}
	}
	return nil
}

/**
 * rollback 撤销本次在目标中创建的全部内容，并删除登记文件。没有完成时保留登记，留待 Recover 重试。
 */
func (a *staging) rollback() error {
	// 登记文件没有创建成功时，目标中也不会有任何内容。
	if a.lock == nil {
		return nil
	}
	m, err := a.readManifest()
	if err != nil {
		return err
	}
	if m == nil {
		return a.discard()
	}
	if err := a.checkNeverActive(m); err != nil {
		return err
	}
	if err := a.removePromoted(m); err != nil {
		return err
	}
	return a.discard()
}

/**
 * checkNeverActive 在删除已经移入正式位置的文件之前，确认那份数据库自放入以来没有任何改动。
 * 数据库总是最后移入，还在暂存目录里就说明从未被打开过。引导文件可能被用户删除或恢复成旧版本，
 * 因此不能只凭它判断迁移是否提交。
 * @returns 数据库被使用过时为 errTargetInUse。
 */
func (a *staging) checkNeverActive(m *manifestFile) error {
	path := a.target(storage.DefaultDatabaseFileName)
	if exists(a.path(storage.DefaultDatabaseFileName)) || !exists(path) {
		return nil
	}
	for _, suffix := range []string{"-wal", "-journal"} {
		if info, err := os.Lstat(path + suffix); err == nil && info.Size() > 0 {
			return fmt.Errorf("%w: %s", errTargetInUse, a.rec.TargetDir)
		}
	}
	sum, _, err := hashFile(context.Background(), path, make([]byte, copyBufferSize), nil)
	if err != nil {
		return fmt.Errorf("migration: inspect target database: %w", err)
	}
	for _, f := range m.Result.Files {
		if f.Path == storage.DefaultDatabaseFileName && f.TargetSHA256 == sum {
			return nil
		}
	}
	return fmt.Errorf("%w: %s", errTargetInUse, a.rec.TargetDir)
}

/**
 * removePromoted 删除已经移入正式位置的文件。只处理清单列出、已经离开暂存目录且大小一致的文件，
 * 用户在此期间放入目标的内容不受影响。
 */
func (a *staging) removePromoted(m *manifestFile) error {
	for _, f := range m.Result.Files {
		if !filepath.IsLocal(f.Path) || exists(a.path(f.Path)) {
			continue
		}
		path := a.target(f.Path)
		info, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("migration: inspect %s: %w", f.Path, err)
		}
		if !info.Mode().IsRegular() || info.Size() != f.TargetSize {
			continue
		}
		if err := os.Remove(path); err != nil {
			return fmt.Errorf("migration: remove %s: %w", f.Path, err)
		}
		if f.Path == storage.DefaultDatabaseFileName {
			removeSQLiteSidecars(path)
		}
	}
	for _, dir := range slices.Backward(m.Result.Dirs) {
		if filepath.IsLocal(dir) && !slices.Contains(m.KeepDirs, dir) {
			_ = os.Remove(a.target(dir))
		}
	}
	return nil
}

/**
 * discard 删除暂存目录与登记文件。本次创建的目标目录为空时一并删除，已经迁入资料库时自然保留。
 */
func (a *staging) discard() error {
	// 磁盘断开时删除操作会因路径不存在而看似成功，此时必须保留登记，否则副本会永久遗留在那块磁盘上。
	if !exists(a.rec.Anchor) {
		return fmt.Errorf("%w: %s", errTargetOffline, a.rec.Anchor)
	}
	if err := os.RemoveAll(a.path("")); err != nil {
		return fmt.Errorf("migration: remove staging directory: %w", err)
	}
	for _, dir := range a.rec.CreatedDirs {
		if os.Remove(dir) != nil {
			break
		}
	}
	if err := os.Remove(a.pendingPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("migration: remove pending record: %w", err)
	}
	return nil
}

/**
 * removeSQLiteSidecars 删除数据库旁边的共享内存文件与空日志。日志非空时保留，其中可能有尚未写回的内容。
 */
func removeSQLiteSidecars(dbPath string) {
	if info, err := os.Lstat(dbPath + "-wal"); err == nil && info.Size() == 0 {
		_ = os.Remove(dbPath + "-wal")
	}
	if !exists(dbPath + "-wal") {
		_ = os.Remove(dbPath + "-shm")
	}
}

/**
 * readBootstrap 返回引导文件的原始内容，文件不存在时返回 nil。
 */
func readBootstrap(dir string) ([]byte, error) {
	raw, err := os.ReadFile(filepath.Join(dir, storage.BootstrapFileName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("migration: read bootstrap file: %w", err)
	}
	return raw, nil
}

/**
 * restoreBootstrap 把引导文件恢复为迁移之前的内容。
 */
func restoreBootstrap(dir string, previous []byte) error {
	path := filepath.Join(dir, storage.BootstrapFileName)
	current, err := readBootstrap(dir)
	if err != nil {
		return err
	}
	if string(current) == string(previous) {
		return nil
	}
	if previous == nil {
		if err := os.Remove(path); err != nil {
			return fmt.Errorf("migration: restore bootstrap file: %w", err)
		}
		return syncDir(dir)
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("migration: restore bootstrap file: %w", err)
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(previous)
	if err == nil {
		err = tmp.Sync()
	}
	if err = errors.Join(err, tmp.Close()); err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		return fmt.Errorf("migration: restore bootstrap file: %w", err)
	}
	return syncDir(dir)
}

func syncFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

/**
 * syncDir 同步目录项。部分外置磁盘格式不支持对目录执行同步，此时没有更强的手段，忽略即可。
 */
func syncDir(path string) error {
	err := syncFile(path)
	if errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.ENOTSUP) {
		return nil
	}
	return err
}

func isPendingName(name string) bool {
	return strings.HasPrefix(name, pendingPrefix) && strings.HasSuffix(name, pendingSuffix)
}
