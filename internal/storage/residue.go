package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"modernc.org/sqlite"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

const (
	/** journalKindMedia 登记「失去引用后应当删除」的媒体路径。 */
	journalKindMedia = "media"
	/** journalKindSealed 登记有明文行转为密文，数据库文件与升级备份中的旧内容尚待清除；键为明文去重哈希。 */
	journalKindSealed = "sealed"
	/** journalKindState 记录只需执行一次的维护步骤是否已经完成。 */
	journalKindState = "state"

	/** journalRebuildKey 为不含内容信息的占位键，仅表示「重写数据库文件」尚未完成。 */
	journalRebuildKey = "*"
	/** journalOrphanSweepKey 标记历史孤儿媒体已经清理过。 */
	journalOrphanSweepKey = "orphan_media_sweep"

	/** backupScrubTempPrefix 为清理备份时使用的临时副本前缀。 */
	backupScrubTempPrefix = ".scrub-"
	/** mediaTempPrefix 为媒体原子写入使用的临时文件前缀，与 internal/vault 的写入约定一致。 */
	mediaTempPrefix = ".tmp-"

	sqliteCorruptCode = 11
	sqliteNotADBCode  = 26
)

/** managedMediaName 匹配媒体目录按内容哈希命名的文件，孤儿清理只处理符合该约定的文件。 */
var managedMediaName = regexp.MustCompile(`^[0-9a-f]{64}\.(png|jpg|gif)$`)

/**
 * residueJanitor 负责把「数据库已经提交」与「磁盘旧文件已经删除」连成可恢复的流程。
 *
 * 需要删除的文件先在业务事务内写入 maintenance_journal，提交后才真正删除，删除成功再销账。
 * 因此删除失败可以重试，提交后崩溃也能在下次启动时补清。ClipRepository 与 VaultRepository 共用同一实例，
 * 让历史清理与私密分组还原看到相同的占用登记。
 */
type residueJanitor struct {
	db        *sql.DB
	media     *MediaStore
	backupDir func() string

	/**
	 * mu 把「确认零引用」与「删除文件」合成一步，并保护 held 与 leases。
	 * 持有 mu 时会访问数据库，因此已经开启事务的代码不得再获取它，否则单连接池会死锁。
	 */
	mu     sync.Mutex
	held   map[string]int
	leases map[string]mediaLease
	nowFn  func() time.Time

	/** retiredMu 让旧目录的清理、移除与状态查询依次进行。加锁顺序在闸门之后、mu 与数据库连接之前。 */
	retiredMu sync.Mutex
}

/** mediaLeaseTTL 为占用的最长时间。正常流程在毫秒级内入库，到期只用于回收没有入库的落盘结果。 */
const mediaLeaseTTL = 2 * time.Minute

/**
 * mediaLease 记录同一文件上尚未入库的使用次数。
 */
type mediaLease struct {
	count   int
	expires time.Time
}

func newResidueJanitor(db *sql.DB, media *MediaStore) *residueJanitor {
	return &residueJanitor{
		db: db, media: media, nowFn: time.Now,
		held: make(map[string]int), leases: make(map[string]mediaLease),
	}
}

/**
 * enter 持有写入闸门，冻结资料库时会等待。没有媒体目录时不需要闸门。
 */
func (j *residueJanitor) enter() func() {
	if j.media == nil {
		return func() {}
	}
	return j.media.gate.enter()
}

/**
 * lease 占用已经落盘、但数据库里还看不到引用的媒体文件，期间 settle 不会删除它们。
 * settle 在查询引用到删除文件的整个过程中持有 mu，因此占用要么早于查询，要么晚于删除；
 * 晚于删除时调用方随后的存在性检查会发现文件缺失并重新写入。
 */
func (j *residueJanitor) lease(paths ...string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	expires := j.nowFn().Add(mediaLeaseTTL)
	for _, p := range uniquePaths(paths) {
		j.leases[p] = mediaLease{count: j.leases[p].count + 1, expires: expires}
	}
}

/**
 * unlease 结束一次占用，在条目提交或放弃之后调用。没有占用的路径忽略。
 */
func (j *residueJanitor) unlease(paths ...string) {
	paths = uniquePaths(paths)
	if len(paths) == 0 {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, p := range paths {
		if l, ok := j.leases[p]; ok && l.count > 1 {
			l.count--
			j.leases[p] = l
		} else {
			delete(j.leases, p)
		}
	}
}

/**
 * inUseLocked 判断文件是否仍被占用，并回收到期的占用。调用方持有 mu。
 */
func (j *residueJanitor) inUseLocked(path string) bool {
	if l, ok := j.leases[path]; ok {
		if j.nowFn().Before(l.expires) {
			return true
		}
		delete(j.leases, path)
	}
	return j.held[path] > 0
}

/**
 * ensureMaintenanceJournal 幂等创建维护登记表。
 * 它只保存未完成的清理工作，与业务结构无关，不单独占用迁移版本号，也就不会为此再生成一份升级备份。
 */
func ensureMaintenanceJournal(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, maintenanceJournalDDL); err != nil {
		return fmt.Errorf("storage: create maintenance journal: %w", err)
	}
	return nil
}

/** sqlExecer 统一 *sql.DB 与 *sql.Tx 的写入方法。 */
type sqlExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

/** sqlQueryer 统一 *sql.DB 与 *sql.Tx 的查询方法。 */
type sqlQueryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

/**
 * addJournal 登记待完成的清理工作，重复登记忽略。
 */
func addJournal(ctx context.Context, ex sqlExecer, kind string, keys ...string) error {
	now := time.Now().UTC().UnixNano()
	for _, key := range keys {
		if key == "" {
			continue
		}
		if _, err := ex.ExecContext(ctx,
			`INSERT OR IGNORE INTO maintenance_journal (kind, key, created_at) VALUES (?, ?, ?)`, kind, key, now,
		); err != nil {
			return fmt.Errorf("storage: journal %s cleanup: %w", kind, err)
		}
	}
	return nil
}

/**
 * dropJournal 销去已经完成的登记。
 */
func dropJournal(ctx context.Context, ex sqlExecer, kind string, keys []string) error {
	for start := 0; start < len(keys); start += sqliteBatchChunkSize {
		chunk := keys[start:min(start+sqliteBatchChunkSize, len(keys))]
		args := append([]any{kind}, stringArgs(chunk)...)
		if _, err := ex.ExecContext(ctx, fmt.Sprintf(
			`DELETE FROM maintenance_journal WHERE kind = ? AND key IN (%s)`, makePlaceholders(len(chunk)),
		), args...); err != nil {
			return fmt.Errorf("storage: clear %s journal: %w", kind, err)
		}
	}
	return nil
}

func listJournal(ctx context.Context, q sqlQueryer, kind string) ([]string, error) {
	return queryStrings(ctx, q, `SELECT key FROM maintenance_journal WHERE kind = ? ORDER BY created_at, key`, kind)
}

func queryStrings(ctx context.Context, q sqlQueryer, query string, args ...any) ([]string, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func stringArgs(values []string) []any {
	args := make([]any, len(values))
	for i, v := range values {
		args[i] = v
	}
	return args
}

/**
 * uniquePaths 去除空白与重复路径，保持原有顺序。
 */
func uniquePaths(paths []string) []string {
	out := make([]string, 0, len(paths))
	seen := make(map[string]struct{}, len(paths))
	for _, raw := range paths {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	return out
}

/**
 * clipReferencedMedia 返回 paths 中仍被任一历史行或同步冲突副本引用的部分。
 * 媒体列没有索引，按批合并为一次扫描，避免批量删除时每个文件都扫描整表。
 */
func clipReferencedMedia(ctx context.Context, q sqlQueryer, paths []string) (map[string]struct{}, error) {
	refs := make(map[string]struct{})
	const size = sqliteBatchChunkSize / 4
	for start := 0; start < len(paths); start += size {
		chunk := paths[start:min(start+size, len(paths))]
		marks := makePlaceholders(len(chunk))
		args := append(stringArgs(chunk), stringArgs(chunk)...)
		args = append(args, args...)
		rows, err := q.QueryContext(ctx, fmt.Sprintf(`
			SELECT media_original_path, media_thumb_path FROM clip_items WHERE media_original_path IN (%[1]s) OR media_thumb_path IN (%[1]s)
			UNION ALL
			SELECT media_original_path, media_thumb_path FROM sync_conflicts WHERE media_original_path IN (%[1]s) OR media_thumb_path IN (%[1]s)`,
			marks,
		), args...)
		if err != nil {
			return nil, fmt.Errorf("storage: check media references: %w", err)
		}
		for rows.Next() {
			var original, thumb string
			if err := rows.Scan(&original, &thumb); err != nil {
				rows.Close()
				return nil, fmt.Errorf("storage: scan media references: %w", err)
			}
			refs[original], refs[thumb] = struct{}{}, struct{}{}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, fmt.Errorf("storage: iterate media references: %w", err)
		}
	}
	return refs, nil
}

/**
 * queueReferencedMedia 返回 paths 中仍被顺序粘贴队列引用的部分。
 */
func queueReferencedMedia(ctx context.Context, q sqlQueryer, paths []string) (map[string]struct{}, error) {
	refs := make(map[string]struct{})
	for start := 0; start < len(paths); start += sqliteBatchChunkSize {
		chunk := paths[start:min(start+sqliteBatchChunkSize, len(paths))]
		found, err := queryStrings(ctx, q, fmt.Sprintf(
			`SELECT media_path FROM paste_queue_items WHERE media_path IN (%s)`, makePlaceholders(len(chunk)),
		), stringArgs(chunk)...)
		if err != nil {
			return nil, fmt.Errorf("storage: check queued media references: %w", err)
		}
		for _, p := range found {
			refs[p] = struct{}{}
		}
	}
	return refs, nil
}

/**
 * releaseMediaTx 找出 candidates 中已无历史行引用的媒体路径，并在同一事务内登记删除。
 */
func releaseMediaTx(ctx context.Context, tx *sql.Tx, candidates []string) ([]string, error) {
	paths := uniquePaths(candidates)
	if len(paths) == 0 {
		return nil, nil
	}
	refs, err := clipReferencedMedia(ctx, tx, paths)
	if err != nil {
		return nil, err
	}
	released := make([]string, 0, len(paths))
	for _, p := range paths {
		if _, used := refs[p]; !used {
			released = append(released, p)
		}
	}
	return released, addJournal(ctx, tx, journalKindMedia, released...)
}

/**
 * hold 登记正在使用的媒体路径，返回解除登记的函数。登记期间 settle 不会删除这些文件。
 * 还原私密图片时，目标明文文件可能与另一条历史共用，而还原尚未提交，数据库里还看不到这次引用。
 */
func (j *residueJanitor) hold(paths ...string) func() {
	j.mu.Lock()
	for _, p := range paths {
		j.held[p]++
	}
	j.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			j.mu.Lock()
			defer j.mu.Unlock()
			for _, p := range paths {
				if j.held[p]--; j.held[p] <= 0 {
					delete(j.held, p)
				}
			}
		})
	}
}

/**
 * barrier 把此前提交的事务真正同步到磁盘。
 * synchronous=NORMAL 的 WAL 提交不做 fsync，断电后可能整体回退；若先删了旧文件，回退后的行就会指向不存在的媒体。
 */
func (j *residueJanitor) barrier(ctx context.Context) error {
	return truncateWAL(ctx, j.db)
}

/**
 * settle 删除 paths 中确认零引用的文件并销账。删除失败的路径保留登记，等待下次清理。
 * @param durable 为 true 时先执行 barrier。引用它的事务一旦回退就无法找回内容的场景必须开启。
 * @returns 实际删除的文件与首个错误。
 */
func (j *residueJanitor) settle(ctx context.Context, paths []string, durable bool) ([]string, error) {
	paths = uniquePaths(paths)
	if len(paths) == 0 {
		return []string{}, nil
	}
	defer j.enter()()
	if durable {
		if err := j.barrier(ctx); err != nil {
			return []string{}, err
		}
	}

	j.mu.Lock()
	defer j.mu.Unlock()
	clipRefs, err := clipReferencedMedia(ctx, j.db, paths)
	if err != nil {
		return []string{}, err
	}
	queueRefs, err := queueReferencedMedia(ctx, j.db, paths)
	if err != nil {
		return []string{}, err
	}

	removed := make([]string, 0, len(paths))
	done := make([]string, 0, len(paths))
	dirs := make(map[string]struct{}, 2)
	var firstErr error
	for _, p := range paths {
		if j.inUseLocked(p) {
			// 占用方可能最终没有入库，登记后才能在之后的清理中再次检查。
			if err := addJournal(ctx, j.db, journalKindMedia, p); err != nil && firstErr == nil {
				firstErr = err
			}
			continue
		}
		if _, used := clipRefs[p]; used {
			done = append(done, p)
			continue
		}
		if _, used := queueRefs[p]; used {
			// 队列粘贴完就会释放，保留登记才能在之后继续清理。
			if err := addJournal(ctx, j.db, journalKindMedia, p); err != nil && firstErr == nil {
				firstErr = err
			}
			continue
		}
		files, err := j.removeFile(p)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			if err := addJournal(ctx, j.db, journalKindMedia, p); err != nil {
				firstErr = errors.Join(firstErr, err)
			}
			continue
		}
		removed = append(removed, files...)
		done = append(done, p)
		dirs[filepath.Dir(p)] = struct{}{}
	}
	if durable {
		// 删除同样要落盘，否则断电后文件可能重新出现而登记已经销去。
		for dir := range dirs {
			if err := syncPath(dir); err != nil && !errors.Is(err, os.ErrNotExist) && firstErr == nil {
				firstErr = err
			}
		}
	}
	if err := dropJournal(ctx, j.db, journalKindMedia, done); err != nil && firstErr == nil {
		firstErr = err
	}
	return removed, firstErr
}

/**
 * removeFile 删除单个媒体文件，文件不存在视为成功。
 * 资料库目录之外的路径一律跳过：登记来自数据库中的媒体列，不能借此删除用户自己的文件。
 */
func (j *residueJanitor) removeFile(path string) ([]string, error) {
	if j.media != nil {
		if j.media.isManagedMediaPath(path) {
			return j.media.deleteFiles([]string{path})
		}
		if !isPathInside(j.media.BaseDir(), path) {
			return nil, nil
		}
	}
	if err := os.Remove(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("storage: remove file %s: %w", path, err)
	}
	return []string{path}, nil
}

func isPathInside(base, path string) bool {
	rel, err := filepath.Rel(base, path)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

/**
 * settleAll 处理全部已登记的媒体删除。
 */
func (j *residueJanitor) settleAll(ctx context.Context) error {
	paths, err := listJournal(ctx, j.db, journalKindMedia)
	if err != nil {
		return fmt.Errorf("storage: list pending media cleanup: %w", err)
	}
	_, err = j.settle(ctx, paths, true)
	return err
}

/**
 * purge 清除全部旧明文：已登记的媒体文件、升级备份中的同一内容，以及数据库文件与 WAL 中的残留页。
 * 每一步完成后才销账，任何位置失败或崩溃都可以从头重试。
 */
func (j *residueJanitor) purge(ctx context.Context) error {
	// 整个过程持有闸门：若在清理备份与销账之间切换数据目录，新目录里的旧备份就不会再被清理。
	defer j.enter()()
	mediaErr := j.settleAll(ctx)

	hashes, err := listJournal(ctx, j.db, journalKindSealed)
	if err != nil {
		return errors.Join(mediaErr, fmt.Errorf("storage: list pending plaintext cleanup: %w", err))
	}
	// backupErr 非空时保留登记从头重试；旧目录没有完成的部分已经另行登记，不影响销账。
	retiredErr, backupErr := j.scrubBackups(ctx, hashes)
	if backupErr == nil {
		// 哈希本身可以用来离线猜测内容，重写数据库文件之前先换成不含信息的占位键。
		if err := j.replaceSealedMarkers(ctx, hashes); err != nil {
			return errors.Join(mediaErr, retiredErr, err)
		}
	}
	if err := purgePlaintextResidue(ctx, j.db); err != nil {
		return errors.Join(mediaErr, retiredErr, backupErr, err)
	}
	if backupErr == nil {
		if err := dropJournal(ctx, j.db, journalKindSealed, []string{journalRebuildKey}); err != nil {
			return errors.Join(mediaErr, retiredErr, err)
		}
		if err := truncateWAL(ctx, j.db); err != nil {
			return errors.Join(mediaErr, retiredErr, err)
		}
	}
	return errors.Join(mediaErr, retiredErr, backupErr)
}

func (j *residueJanitor) replaceSealedMarkers(ctx context.Context, hashes []string) error {
	tx, err := j.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("storage: begin sealed marker tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := dropJournal(ctx, tx, journalKindSealed, hashes); err != nil {
		return err
	}
	if err := addJournal(ctx, tx, journalKindSealed, journalRebuildKey); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: commit sealed marker tx: %w", err)
	}
	return nil
}

/**
 * recover 在启动时补做上次未完成的清理，须在任何业务写入之前调用。
 * 错误不应阻止应用启动：登记仍然保留，可以稍后重试。
 */
func (j *residueJanitor) recover(ctx context.Context) error {
	err := errors.Join(j.sweepOrphansOnce(ctx), j.removeStaleTempFiles())
	sealed, listErr := listJournal(ctx, j.db, journalKindSealed)
	if listErr != nil {
		return errors.Join(err, listErr)
	}
	if len(sealed) > 0 {
		return errors.Join(err, j.purge(ctx))
	}
	return errors.Join(err, j.settleAll(ctx), j.retryRetired(ctx))
}

/**
 * sweepOrphansOnce 清理旧版本遗留的无引用媒体。旧版本覆盖保存图片后不会删除原图，也没有登记，只能扫描目录找出。
 * 每个资料库只执行一次，并且只处理以内容哈希命名的文件。资料库为空时不删除任何文件：
 * 那可能是数据库丢失后新建的，媒体目录里的图片是用户恢复数据的唯一来源。
 */
func (j *residueJanitor) sweepOrphansOnce(ctx context.Context) error {
	if j.media == nil {
		return nil
	}
	var done, rows int
	if err := j.db.QueryRowContext(ctx, `
		SELECT
			(SELECT COUNT(*) FROM maintenance_journal WHERE kind = ? AND key = ?),
			(SELECT COUNT(*) FROM (SELECT 1 FROM clip_items WHERE media_original_path != '' LIMIT 1))
	`, journalKindState, journalOrphanSweepKey).Scan(&done, &rows); err != nil {
		return fmt.Errorf("storage: inspect orphan sweep state: %w", err)
	}
	if done > 0 {
		return nil
	}
	if rows > 0 {
		var candidates []string
		for _, dir := range []string{j.media.OriginalsDir(), j.media.ThumbnailsDir()} {
			entries, err := os.ReadDir(dir)
			if err != nil {
				return fmt.Errorf("storage: scan media directory: %w", err)
			}
			for _, entry := range entries {
				if entry.Type().IsRegular() && managedMediaName.MatchString(entry.Name()) {
					candidates = append(candidates, filepath.Join(dir, entry.Name()))
				}
			}
		}
		if _, err := j.settle(ctx, candidates, true); err != nil {
			return err
		}
	}
	return addJournal(ctx, j.db, journalKindState, journalOrphanSweepKey)
}

/**
 * removeStaleTempFiles 删除写到一半时崩溃留下的临时媒体文件，其中可能是解密后的明文。
 */
func (j *residueJanitor) removeStaleTempFiles() error {
	if j.media == nil {
		return nil
	}
	var firstErr error
	for _, dir := range []string{j.media.OriginalsDir(), j.media.ThumbnailsDir()} {
		if err := removeFilesWithPrefix(dir, mediaTempPrefix); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func removeFilesWithPrefix(dir, prefix string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("storage: scan %s: %w", dir, err)
	}
	var firstErr error
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.HasPrefix(entry.Name(), prefix) {
			continue
		}
		if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil && !errors.Is(err, os.ErrNotExist) && firstErr == nil {
			firstErr = fmt.Errorf("storage: remove stale temp file: %w", err)
		}
	}
	return firstErr
}

// ---------- 升级备份中的私密内容 ----------

/**
 * scrubBackups 从全部升级备份与旧目录中移除已经移入私密分组的内容，其余历史保持可回溯。
 * @returns retired 为旧目录中尚未完成的部分，已经持久登记；err 非空时调用方必须保留自己的登记。
 */
func (j *residueJanitor) scrubBackups(ctx context.Context, hashes []string) (retired, err error) {
	if j.backupDir == nil {
		return nil, nil
	}
	targets, err := j.scrubTargets(ctx, hashes)
	if err != nil {
		return nil, err
	}
	err = scrubBackupDir(ctx, j.backupDir(), targets, backupHooks{})
	// 迁移后保留的旧目录同样是一份历史副本，见 retired.go。
	j.retiredMu.Lock()
	defer j.retiredMu.Unlock()
	retired, fatal := j.scrubAllRetired(ctx, targets, false)
	return retired, errors.Join(err, fatal)
}

/**
 * backupHooks 供旧目录的备份清理核对来源与登记改写后的摘要，字段均可为空。
 */
type backupHooks struct {
	accept    func(name string) (bool, error)
	replacing func(name, digest string) error
}

/**
 * scrubBackupDir 清理单个备份目录，目录不存在视为没有备份。
 */
func scrubBackupDir(ctx context.Context, backupDir string, t scrubTargets, hooks backupHooks) error {
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("storage: list migration backups: %w", err)
	}
	if err := removeFilesWithPrefix(backupDir, backupScrubTempPrefix); err != nil {
		return err
	}
	var firstErr error
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() || !isMigrationBackupName(name) {
			continue
		}
		path := filepath.Join(backupDir, name)
		accepted := true
		var err error
		if hooks.accept != nil {
			accepted, err = hooks.accept(name)
		}
		if err == nil && accepted {
			err = scrubBackupFile(ctx, path, t, func(digest string) error {
				if hooks.replacing == nil {
					return nil
				}
				return hooks.replacing(name, digest)
			})
			if isDamagedDatabase(err) {
				// 损坏的备份无法用于回溯，却仍可能含有明文片段，留着只有风险。
				err = os.Remove(path)
			}
		}
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("storage: scrub migration backup: %w", err)
		}
	}
	return firstErr
}

func isMigrationBackupName(name string) bool {
	return strings.HasPrefix(name, "amberclipper.v") && strings.HasSuffix(name, ".bak.db")
}

func isDamagedDatabase(err error) bool {
	var sqliteErr *sqlite.Error
	if !errors.As(err, &sqliteErr) {
		return false
	}
	code := sqliteErr.Code() & 0xff
	return code == sqliteCorruptCode || code == sqliteNotADBCode
}

/**
 * scrubBackupFile 从单份备份中移除指定内容与全部敏感凭证。
 * 先只读检查，没有命中时不改动文件；命中时在临时副本上处理并重写，再原子替换，中途崩溃不会损坏原备份。
 * @param replacing 在替换之前以新文件的摘要调用，返回错误则放弃替换。
 */
func scrubBackupFile(ctx context.Context, path string, t scrubTargets, replacing func(digest string) error) error {
	if err := settleBackupLog(ctx, path); err != nil {
		return err
	}
	var match scrubMatch
	if _, err := withBackup(path, "mode=ro&immutable=1", func(db *sql.DB) (_ bool, err error) {
		match, err = matchRows(ctx, db, t)
		return false, err
	}); err != nil || !match.needed() {
		return err
	}
	return rewriteBackup(path, func(db *sql.DB) error { return scrubRows(ctx, db, match) }, replacing)
}

/**
 * settleBackupLog 把备份旁边的日志写回主文件。备份本身是没有日志的单个文件，日志只会来自用户用其他工具打开之后异常退出。
 * 只读检查看不到日志里的内容，整体替换又会让旧日志套到新文件上造成损坏，因此写不回去时必须放弃本次清理。
 */
func settleBackupLog(ctx context.Context, path string) error {
	info, err := os.Stat(path + "-wal")
	if errors.Is(err, os.ErrNotExist) || err == nil && info.Size() == 0 {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = withBackup(path, "mode=rw", func(db *sql.DB) (bool, error) { return true, truncateWAL(ctx, db) })
	return err
}

/**
 * rewriteBackup 在同目录的临时副本上执行 fn，完成并同步后原子替换 path。
 */
func rewriteBackup(path string, fn func(db *sql.DB) error, replacing func(digest string) error) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), backupScrubTempPrefix+"*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() {
		_ = os.Remove(tmpPath)
		_ = os.Remove(tmpPath + "-journal")
	}()
	if err := copyInto(tmp, path); err != nil {
		return err
	}
	if _, err := withBackup(tmpPath, "_pragma=journal_mode(DELETE)&_pragma=secure_delete(1)", func(db *sql.DB) (bool, error) {
		return true, fn(db)
	}); err != nil {
		return err
	}
	if err := syncPath(tmpPath); err != nil {
		return err
	}
	digest, err := fileDigest(tmpPath)
	if err != nil {
		return err
	}
	if replacing != nil {
		if err := replacing(digest); err != nil {
			return err
		}
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	return syncPath(filepath.Dir(path))
}

/**
 * withBackup 以独立连接打开备份文件并执行 fn。
 */
func withBackup(path, query string, fn func(db *sql.DB) (bool, error)) (bool, error) {
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path, RawQuery: query}).String())
	if err != nil {
		return false, err
	}
	db.SetMaxOpenConns(1)
	out, err := fn(db)
	if closeErr := db.Close(); err == nil {
		err = closeErr
	}
	return out, err
}

func copyInto(dst *os.File, srcPath string) error {
	src, err := os.Open(srcPath)
	if err != nil {
		_ = dst.Close()
		return err
	}
	defer src.Close()
	if info, statErr := src.Stat(); statErr == nil {
		_ = dst.Chmod(info.Mode().Perm())
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		return err
	}
	return dst.Close()
}

/**
 * syncPath 把文件内容或目录项同步到磁盘。
 */
func syncPath(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// ---------- 仓储接口 ----------

/**
 * DiscardMedia 删除已经写入媒体目录、但最终没有入库的文件。仍被其他条目或队列引用的文件保留。
 * 用于图片编辑写盘后落库失败的场景，避免留下无人管理的明文。
 */
func (r *ClipRepository) DiscardMedia(ctx context.Context, paths ...string) error {
	r.janitor.unlease(paths...)
	_, err := r.janitor.settle(context.WithoutCancel(ctx), paths, false)
	return err
}

/**
 * ReserveMedia 在写出解密后的媒体之前登记目标路径：登记已经落盘，写出后崩溃会在下次启动时清理；
 * 同时阻止历史清理删除与之同名的共享文件。
 * @returns 解除占用的函数，数据库提交或放弃后必须调用，随后用 SettleMedia 处理这些路径。
 */
func (r *VaultRepository) ReserveMedia(ctx context.Context, paths []string) (func(), error) {
	paths = uniquePaths(paths)
	release := r.janitor.hold(paths...)
	if len(paths) == 0 {
		return release, nil
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		release()
		return nil, fmt.Errorf("storage: begin reserve media tx: %w", err)
	}
	if err := addJournal(ctx, tx, journalKindMedia, paths...); err != nil {
		_ = tx.Rollback()
		release()
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		release()
		return nil, fmt.Errorf("storage: commit reserve media tx: %w", err)
	}
	if err := r.janitor.barrier(ctx); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

/**
 * SettleMedia 先确保此前的提交已经同步到磁盘，再删除 paths 中已无引用的文件。
 */
func (r *VaultRepository) SettleMedia(ctx context.Context, paths []string) error {
	_, err := r.janitor.settle(context.WithoutCancel(ctx), paths, true)
	return err
}

/**
 * CountPlainCopies 统计与给定明文哈希相同、仍以明文保存的历史行，包含回收站。
 */
func (r *VaultRepository) CountPlainCopies(ctx context.Context, hashes []string) (int, error) {
	total := 0
	for start := 0; start < len(hashes); start += sqliteBatchChunkSize {
		chunk := hashes[start:min(start+sqliteBatchChunkSize, len(hashes))]
		var n int
		if err := r.db.QueryRowContext(ctx, fmt.Sprintf(
			`SELECT COUNT(*) FROM clip_items WHERE is_encrypted = 0 AND content_hash IN (%s)`, makePlaceholders(len(chunk)),
		), stringArgs(chunk)...).Scan(&n); err != nil {
			return total, fmt.Errorf("storage: count plain copies: %w", err)
		}
		total += n
	}
	return total, nil
}

/**
 * ResidueRecoveryError 返回启动时补做清理遇到的错误，nil 表示没有遗留工作。
 */
func (s *Store) ResidueRecoveryError() error {
	if s == nil || s.residueErr == nil {
		return nil
	}
	return fmt.Errorf("%w: %w", domain.ErrPlaintextResidue, s.residueErr)
}
