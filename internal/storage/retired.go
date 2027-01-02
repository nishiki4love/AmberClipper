package storage

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/**
 * 数据目录迁移后旧目录默认保留，它是切换时刻的一份完整明文副本。
 * 条目此后移入私密分组、或敏感凭证到期销毁时，只处理新库会让同一内容在旧目录里永久留存，
 * 因此旧目录与升级备份一样接入残留清理。旧目录的其余历史不受影响。
 *
 * 自动清理只针对「迁移之后再没有被使用过」的旧目录，以数据库文件的摘要判断。用户临时使用过的旧库是另一份独立的资料库，
 * 里面有别处没有的内容，此后不再改写，只登记它可能含有同内容的明文，由上层提示用户自行处理。
 * 没能完成的清理持久登记，旧目录所在磁盘重新可用后补做，完成之前不会销账。
 */

var (
	/** ErrRetiredOffline 表示旧目录当前无法访问，清理已经登记，重新可用后补做。 */
	ErrRetiredOffline = errors.New("storage: previous data directory is offline")
	/** ErrRetiredIndependent 表示旧目录在迁移之后又被使用过，已是独立的资料库，不再自动改写或删除。 */
	ErrRetiredIndependent = errors.New("storage: previous data directory is now an independent library")
)

const (
	retiredKept        = "kept"
	retiredRemoving    = "removing"
	retiredIndependent = "independent"

	pendingHash = "hash"
	pendingUUID = "uuid"
	pendingRow  = "row"

	/** retiredDirMark 为目录在清单中的内容占位，文件摘要不会与它相同。 */
	retiredDirMark = "directory"
)

/**
 * Retirement 描述一次迁移后保留的旧目录。
 */
type Retirement struct {
	SourceDir string
	TargetDir string
	/** Digest 为旧数据库文件的 SHA-256，WAL 必须已经写回。 */
	Digest string
	/** Files 与 Dirs 为受管内容的相对路径，用于重启之后继续移除旧数据。可以为空。 */
	Files      []RetiredFile
	Dirs       []string
	TotalBytes int64
	StartedAt  time.Time
}

/**
 * RetiredFile 为旧目录中的一个文件。
 */
type RetiredFile struct {
	Path   string
	SHA256 string
}

/**
 * RetiredLibrary 为一个保留中的旧目录，供界面列出与提示。
 */
type RetiredLibrary struct {
	Dir        string
	RetiredAt  time.Time
	TotalBytes int64
	/** Available 为 false 表示目录当前无法访问，通常是外置磁盘没有连接。 */
	Available bool
	/** Independent 表示旧目录在迁移之后又被使用过，不再自动清理，也不能由应用移除。 */
	Independent bool
	/** Removing 表示用户已经确认移除，但上次没有全部完成，可以继续。 */
	Removing bool
	/** PendingCleanup 表示有私密或敏感内容尚待从中清除。 */
	PendingCleanup bool
	/** MayHoldPlaintext 表示其中可能仍有已移入私密分组内容的明文，应当提示用户。 */
	MayHoldPlaintext bool
}

/**
 * RegisterRetired 在迁移副本 dbPath 中登记它的旧目录，并让副本换发新的资料库标识。
 * 必须在副本投入使用之前调用：登记随副本一起生效，不存在「已经切换却没有登记」的时刻。
 */
func RegisterRetired(ctx context.Context, dbPath string, r Retirement) error {
	if !filepath.IsAbs(r.SourceDir) || !filepath.IsAbs(r.TargetDir) || r.Digest == "" {
		return fmt.Errorf("%w: retirement requires directories and digest", domain.ErrInvalidArgument)
	}
	now := time.Now().UTC()
	if r.StartedAt.IsZero() {
		r.StartedAt = now
	}
	return withExistingDatabase(dbPath, func(db *sql.DB) error {
		if _, err := ensureLibrary(ctx, db, false); err != nil {
			return err
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("storage: begin retirement tx: %w", err)
		}
		defer func() { _ = tx.Rollback() }()
		sourceID, err := readLibraryID(ctx, tx)
		if err != nil {
			return err
		}
		// 迁回曾经的旧目录时它重新成为活动库；同一目录再次退役时以最新一次为准。
		stale, err := retiredIDs(ctx, tx, r.SourceDir, r.TargetDir)
		if err != nil {
			return err
		}
		for _, id := range stale {
			if err := dropRetired(ctx, tx, id); err != nil {
				return err
			}
		}
		res, err := tx.ExecContext(ctx, `
			INSERT INTO storage_migrations_log (source_dir, target_dir, phase, file_count, total_bytes, result, error, started_at, finished_at)
			VALUES (?, ?, ?, ?, ?, ?, '', ?, ?)`,
			r.SourceDir, r.TargetDir, "commit", len(r.Files), r.TotalBytes, string(domain.StorageMigrationSucceeded),
			r.StartedAt.UTC().UnixNano(), now.UnixNano())
		if err != nil {
			return fmt.Errorf("storage: record migration: %w", err)
		}
		logID, err := res.LastInsertId()
		if err != nil {
			return err
		}
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return fmt.Errorf("storage: generate manifest key: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO retired_libraries (log_id, library_id, digest, mac_key) VALUES (?, ?, ?, ?)`,
			logID, sourceID, r.Digest, key); err != nil {
			return fmt.Errorf("storage: register retired directory: %w", err)
		}
		lib := retiredRow{id: logID, macKey: key}
		for _, f := range r.Files {
			if err := lib.addFile(ctx, tx, f.Path, f.SHA256); err != nil {
				return err
			}
		}
		for _, dir := range r.Dirs {
			if err := lib.addFile(ctx, tx, dir, retiredDirMark); err != nil {
				return err
			}
		}
		if _, err := renewLibraryID(ctx, tx); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("storage: commit retirement tx: %w", err)
		}
		return truncateWAL(ctx, db)
	})
}

func retiredIDs(ctx context.Context, q sqlQueryer, dirs ...string) ([]int64, error) {
	rows, err := q.QueryContext(ctx, fmt.Sprintf(`
		SELECT r.log_id FROM retired_libraries r JOIN storage_migrations_log l ON l.id = r.log_id WHERE l.source_dir IN (%s)`,
		makePlaceholders(len(dirs))), stringArgs(dirs)...)
	if err != nil {
		return nil, fmt.Errorf("storage: list retired directories: %w", err)
	}
	return collectIDs(rows)
}

func dropRetired(ctx context.Context, ex sqlExecer, id int64) error {
	for _, table := range []string{"retired_files", "retired_pending", "retired_libraries"} {
		if _, err := ex.ExecContext(ctx, `DELETE FROM `+table+` WHERE log_id = ?`, id); err != nil {
			return fmt.Errorf("storage: drop retired directory: %w", err)
		}
	}
	return nil
}

/**
 * retiredRow 为 retired_libraries 的一行。
 */
type retiredRow struct {
	id         int64
	dir        string
	libraryID  string
	digest     string
	nextDigest string
	macKey     []byte
	state      string
	scrub      bool
	exposed    bool
	pending    int
	bytes      int64
	retiredAt  int64
}

func (r retiredRow) dbPath() string { return filepath.Join(r.dir, DefaultDatabaseFileName) }

func (r retiredRow) nameMAC(rel string) []byte {
	return keyedDigest(r.macKey, "name", filepath.ToSlash(rel))
}

func (r retiredRow) contentMAC(sum string) []byte { return keyedDigest(r.macKey, "content", sum) }

func (r retiredRow) addFile(ctx context.Context, ex sqlExecer, rel, sum string) error {
	if _, err := ex.ExecContext(ctx, `INSERT OR IGNORE INTO retired_files (log_id, name_mac, content_mac) VALUES (?, ?, ?)`,
		r.id, r.nameMAC(rel), r.contentMAC(sum)); err != nil {
		return fmt.Errorf("storage: register retired file: %w", err)
	}
	return nil
}

/**
 * fileState 查询清单：文件是否在列，内容是否与登记一致。
 */
func (r retiredRow) fileState(ctx context.Context, q sqlRowQueryer, rel, sum string) (listed, same bool, err error) {
	var total, matched int
	err = q.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(content_mac = ?), 0) FROM retired_files WHERE log_id = ? AND name_mac = ?`,
		r.contentMAC(sum), r.id, r.nameMAC(rel)).Scan(&total, &matched)
	if err != nil {
		return false, false, fmt.Errorf("storage: inspect retired file: %w", err)
	}
	return total > 0, matched > 0, nil
}

func (r retiredRow) dropFile(ctx context.Context, ex sqlExecer, rel string) error {
	if _, err := ex.ExecContext(ctx, `DELETE FROM retired_files WHERE log_id = ? AND name_mac = ?`, r.id, r.nameMAC(rel)); err != nil {
		return fmt.Errorf("storage: drop retired file: %w", err)
	}
	return nil
}

/**
 * retiredRows 返回登记中的旧目录，dir 非空时只返回该目录。
 */
func (j *residueJanitor) retiredRows(ctx context.Context, dir string) ([]retiredRow, error) {
	if j.media == nil {
		return nil, nil
	}
	rows, err := j.db.QueryContext(ctx, `
		SELECT r.log_id, l.source_dir, r.library_id, r.digest, r.next_digest, r.mac_key, r.state, r.scrub_pending, r.exposed,
			(SELECT COUNT(*) FROM retired_pending p WHERE p.log_id = r.log_id), l.total_bytes, l.started_at
		FROM retired_libraries r JOIN storage_migrations_log l ON l.id = r.log_id
		WHERE ? = '' OR l.source_dir = ? ORDER BY r.log_id`, dir, dir)
	if err != nil {
		return nil, fmt.Errorf("storage: list retired directories: %w", err)
	}
	defer rows.Close()
	var out []retiredRow
	for rows.Next() {
		var r retiredRow
		if err := rows.Scan(&r.id, &r.dir, &r.libraryID, &r.digest, &r.nextDigest, &r.macKey, &r.state, &r.scrub, &r.exposed,
			&r.pending, &r.bytes, &r.retiredAt); err != nil {
			return nil, fmt.Errorf("storage: scan retired directory: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ---------- 状态判断 ----------

/** retiredStatus 为旧目录当前的实际状态。 */
type retiredStatus int

const (
	/** retiredMissing 表示目录不存在，或其中没有任何受管内容。磁盘断开后挂载点可能留下空目录，两者无法区分。 */
	retiredMissing retiredStatus = iota
	/** retiredCurrent 表示该目录就是正在使用的资料库。 */
	retiredCurrent
	/** retiredPristine 表示迁移之后没有被使用过。 */
	retiredPristine
	/** retiredMediaOnly 表示数据库已经移除，只剩图片或备份。 */
	retiredMediaOnly
	/** retiredForked 表示迁移之后又被使用过，或换成了别的资料库。 */
	retiredForked
)

/**
 * inspectRetired 判断旧目录的状态，只读。日志非空说明迁移之后有过写入：切换时日志已经清空，
 * 此后本应用只在副本上改写并整体替换，不会在旧库旁边留下日志。
 */
func (j *residueJanitor) inspectRetired(r retiredRow) (retiredStatus, error) {
	old, err := os.Stat(r.dbPath())
	if errors.Is(err, os.ErrNotExist) {
		for _, sub := range []string{"media", "backups"} {
			if info, err := os.Stat(filepath.Join(r.dir, sub)); err == nil && info.IsDir() {
				return retiredMediaOnly, nil
			}
		}
		return retiredMissing, nil
	}
	if err != nil {
		return retiredMissing, fmt.Errorf("storage: inspect retired database: %w", err)
	}
	current, err := os.Stat(filepath.Join(j.media.BaseDir(), DefaultDatabaseFileName))
	if err != nil {
		return retiredMissing, fmt.Errorf("storage: inspect current database: %w", err)
	}
	if os.SameFile(old, current) {
		return retiredCurrent, nil
	}
	for _, suffix := range []string{"-wal", "-journal"} {
		info, err := os.Stat(r.dbPath() + suffix)
		if err == nil && info.Size() > 0 {
			return retiredForked, nil
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return retiredMissing, fmt.Errorf("storage: inspect retired log: %w", err)
		}
	}
	digest, err := fileDigest(r.dbPath())
	if err != nil {
		return retiredMissing, fmt.Errorf("storage: hash retired database: %w", err)
	}
	if digest == r.digest || r.nextDigest != "" && digest == r.nextDigest {
		return retiredPristine, nil
	}
	return retiredForked, nil
}

/**
 * markIndependent 把旧目录转为独立资料库，此后不再自动改写。待办随之作废，只留下是否需要提示的标记。
 */
func (j *residueJanitor) markIndependent(ctx context.Context, r retiredRow, exposed bool) error {
	tx, err := j.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("storage: begin retired state tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, stmt := range []string{
		`DELETE FROM retired_pending WHERE log_id = ?1`,
		`DELETE FROM retired_files WHERE log_id = ?1`,
		`UPDATE retired_libraries SET state = '` + retiredIndependent + `', scrub_pending = 0, exposed = MAX(exposed, ?2) WHERE log_id = ?1`,
	} {
		args := []any{r.id}
		if strings.Contains(stmt, "?2") {
			args = append(args, boolToInt(exposed))
		}
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return fmt.Errorf("storage: mark retired directory independent: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: commit retired state tx: %w", err)
	}
	return nil
}

/**
 * OnlyRetiredOffline 判断清理失败是否全部因为旧目录离线。此时当前资料库已经清理干净，待办也已登记，
 * 立即重试没有意义；混有其他原因时返回 false，调用方仍应重试。
 */
func OnlyRetiredOffline(err error) bool {
	return errors.Is(err, ErrRetiredOffline) && onlyRetiredOffline(err)
}

func onlyRetiredOffline(err error) bool {
	if err == nil || err == ErrRetiredOffline || err == domain.ErrPlaintextResidue {
		return true
	}
	switch e := err.(type) {
	case interface{ Unwrap() []error }:
		for _, inner := range e.Unwrap() {
			if !onlyRetiredOffline(inner) {
				return false
			}
		}
		return true
	case interface{ Unwrap() error }:
		inner := e.Unwrap()
		return inner != nil && onlyRetiredOffline(inner)
	}
	return false
}

// ---------- 清理 ----------

/**
 * scrubAllRetired 清理全部旧目录。没有完成的部分先登记再返回，调用方随后可以放心销去本次的待清理登记。
 * @param onlyPending 为 true 时只处理还有待办的旧目录，用于启动与磁盘重新连接之后的补做。
 * @returns pending 为尚未完成的原因；fatal 非空说明连登记都没有成功，调用方必须保留自己的登记。
 */
func (j *residueJanitor) scrubAllRetired(ctx context.Context, t scrubTargets, onlyPending bool) (pending, fatal error) {
	rows, err := j.retiredRows(ctx, "")
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if onlyPending && !r.scrub && r.pending == 0 {
			continue
		}
		p, f := j.scrubRetired(ctx, r, t)
		pending, fatal = errors.Join(pending, p), errors.Join(fatal, f)
	}
	return pending, fatal
}

/**
 * scrubRetired 处理单个旧目录，返回值含义见 scrubAllRetired。
 */
func (j *residueJanitor) scrubRetired(ctx context.Context, r retiredRow, t scrubTargets) (pending, fatal error) {
	if r.state == retiredIndependent {
		if !t.hasNew() || r.exposed {
			return nil, nil
		}
		return nil, j.markIndependent(ctx, r, true)
	}
	work, err := j.withPendingTargets(ctx, r, t)
	if err != nil {
		return nil, err
	}
	status, err := j.inspectRetired(r)
	if err == nil {
		switch status {
		case retiredCurrent:
			return nil, nil
		case retiredForked:
			return nil, j.markIndependent(ctx, r, r.scrub || work.hasNew())
		case retiredMissing:
			if r.state == retiredRemoving && dirExists(r.dir) || r.digest == "" {
				// 已经全部移除，只差销账；或建表之前就已经移除。
				return nil, dropRetired(ctx, j.db, r.id)
			}
			err = fmt.Errorf("%w: %s", ErrRetiredOffline, r.dir)
		case retiredMediaOnly:
			err = j.scrubRetiredFiles(ctx, r, work)
		case retiredPristine:
			err = j.scrubRetiredDatabase(ctx, r, work)
		}
	}
	if errors.Is(err, ErrRetiredIndependent) {
		return nil, j.markIndependent(ctx, r, true)
	}
	if err != nil {
		return err, j.savePending(ctx, r, t)
	}
	if !r.scrub && r.pending == 0 {
		return nil, nil
	}
	if _, err := j.db.ExecContext(ctx, `DELETE FROM retired_pending WHERE log_id = ?`, r.id); err != nil {
		return fmt.Errorf("storage: clear retired cleanup: %w", err), nil
	}
	if _, err := j.db.ExecContext(ctx, `UPDATE retired_libraries SET scrub_pending = 0 WHERE log_id = ?`, r.id); err != nil {
		return fmt.Errorf("storage: clear retired cleanup: %w", err), nil
	}
	return nil, nil
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

/**
 * withPendingTargets 把此前没有完成的目标并入本次目标。
 */
func (j *residueJanitor) withPendingTargets(ctx context.Context, r retiredRow, t scrubTargets) (scrubTargets, error) {
	out := scrubTargets{
		hashes: t.hashes, macs: make(map[string]struct{}), macKey: r.macKey,
		uuids: make(map[string]struct{}, len(t.uuids)), rows: make(map[rowRef]struct{}, len(t.rows)),
	}
	for k := range t.uuids {
		out.uuids[k] = struct{}{}
	}
	for k := range t.rows {
		out.rows[k] = struct{}{}
	}
	if r.pending == 0 {
		return out, nil
	}
	rows, err := j.db.QueryContext(ctx, `SELECT kind, key FROM retired_pending WHERE log_id = ?`, r.id)
	if err != nil {
		return out, fmt.Errorf("storage: list retired cleanup: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var kind, key string
		if err := rows.Scan(&kind, &key); err != nil {
			return out, fmt.Errorf("storage: scan retired cleanup: %w", err)
		}
		switch kind {
		case pendingHash:
			out.macs[key] = struct{}{}
		case pendingUUID:
			out.uuids[key] = struct{}{}
		case pendingRow:
			var ref rowRef
			if _, err := fmt.Sscanf(key, "%d:%d", &ref.id, &ref.created); err == nil {
				out.rows[ref] = struct{}{}
			}
		}
	}
	return out, rows.Err()
}

/**
 * savePending 持久登记没有完成的目标。哈希以该旧目录专属的随机密钥再做一次摘要，清理完成后连同登记一起删除。
 */
func (j *residueJanitor) savePending(ctx context.Context, r retiredRow, t scrubTargets) error {
	tx, err := j.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("storage: begin retired cleanup tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	add := func(kind, key string) error {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO retired_pending (log_id, kind, key) VALUES (?, ?, ?)`, r.id, kind, key); err != nil {
			return fmt.Errorf("storage: register retired cleanup: %w", err)
		}
		return nil
	}
	for h := range t.hashes {
		if err := add(pendingHash, hex.EncodeToString(keyedDigest(r.macKey, "hash", h))); err != nil {
			return err
		}
	}
	for u := range t.uuids {
		if err := add(pendingUUID, u); err != nil {
			return err
		}
	}
	for ref := range t.rows {
		if err := add(pendingRow, fmt.Sprintf("%d:%d", ref.id, ref.created)); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: commit retired cleanup tx: %w", err)
	}
	return nil
}

/**
 * scrubRetiredDatabase 清理保持原样的旧库：先删除命中条目的明文图片，再重写旧库，最后处理其中的升级备份。
 * 图片先于数据库处理，中途崩溃后重试时仍能从旧库找到它们。
 */
func (j *residueJanitor) scrubRetiredDatabase(ctx context.Context, r retiredRow, t scrubTargets) error {
	if err := removeStaleScrubCopies(r.dir); err != nil {
		return err
	}
	var match scrubMatch
	var media []string
	_, err := withBackup(r.dbPath(), "mode=ro&immutable=1", func(db *sql.DB) (bool, error) {
		id, err := readLibraryID(ctx, db)
		if err != nil {
			return false, err
		}
		if id != r.libraryID {
			return false, ErrRetiredIndependent
		}
		if match, err = matchRows(ctx, db, t); err != nil {
			return false, err
		}
		media, err = unreferencedMedia(ctx, db, match)
		return false, err
	})
	if err != nil {
		return fmt.Errorf("storage: scrub retired database: %w", err)
	}
	if err := j.removeRetiredMedia(ctx, r, media); err != nil {
		return err
	}
	if match.needed() {
		err := rewriteBackup(r.dbPath(), func(db *sql.DB) error { return scrubRows(ctx, db, match) }, func(digest string) error {
			// 摘要先于替换落盘，否则此刻退出会让旧库看起来像是被别人改过。
			if _, err := j.db.ExecContext(ctx, `UPDATE retired_libraries SET next_digest = ? WHERE log_id = ?`, digest, r.id); err != nil {
				return fmt.Errorf("storage: register scrubbed digest: %w", err)
			}
			if err := j.barrier(ctx); err != nil {
				return err
			}
			// 替换之前再确认一次，准备副本期间旧库可能刚被另一个应用实例打开。
			if status, err := j.inspectRetired(r); err != nil || status != retiredPristine {
				return errors.Join(err, ErrRetiredIndependent)
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("storage: scrub retired database: %w", err)
		}
		if _, err := j.db.ExecContext(ctx, `UPDATE retired_libraries SET digest = next_digest, next_digest = '' WHERE log_id = ?`, r.id); err != nil {
			return fmt.Errorf("storage: register scrubbed digest: %w", err)
		}
	}
	return j.scrubRetiredBackups(ctx, r, t, false)
}

/** staleScrubCopy 匹配改写旧库时中途退出留下的临时副本，其中是完整的明文。旧目录可能是用户自选的普通文件夹，因此匹配整个名称。 */
var staleScrubCopy = regexp.MustCompile(`^` + regexp.QuoteMeta(backupScrubTempPrefix) + `[0-9]+(-journal)?$`)

func removeStaleScrubCopies(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("storage: list retired directory: %w", err)
	}
	for _, entry := range entries {
		if entry.Type().IsRegular() && staleScrubCopy.MatchString(entry.Name()) {
			if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("storage: remove stale scrub copy: %w", err)
			}
		}
	}
	return nil
}

/**
 * scrubRetiredFiles 处理数据库已经移除的旧目录。图片以内容哈希命名，可以直接按名称找出；
 * 只删除清单里登记过且内容没有变化的文件，别处放进来的同名文件不受影响。
 */
func (j *residueJanitor) scrubRetiredFiles(ctx context.Context, r retiredRow, t scrubTargets) error {
	if err := removeStaleScrubCopies(r.dir); err != nil {
		return err
	}
	var media []string
	for _, sub := range []string{"originals", "thumbnails"} {
		dir := filepath.Join("media", sub)
		entries, err := os.ReadDir(filepath.Join(r.dir, dir))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("storage: list retired media: %w", err)
		}
		for _, entry := range entries {
			name := entry.Name()
			if !entry.Type().IsRegular() || !managedMediaName.MatchString(name) || !t.hasHash(name[:64]) {
				continue
			}
			sum, err := fileDigest(filepath.Join(r.dir, dir, name))
			if err != nil {
				return fmt.Errorf("storage: hash retired media: %w", err)
			}
			if _, same, err := r.fileState(ctx, j.db, filepath.Join(dir, name), sum); err != nil {
				return err
			} else if same {
				media = append(media, filepath.Join(dir, name))
			}
		}
	}
	if err := j.removeRetiredMedia(ctx, r, media); err != nil {
		return err
	}
	return j.scrubRetiredBackups(ctx, r, t, true)
}

/**
 * removeRetiredMedia 删除旧目录中的图片并从清单销去。以目录句柄为界，其中的符号链接无法把删除引向别处。
 */
func (j *residueJanitor) removeRetiredMedia(ctx context.Context, r retiredRow, media []string) error {
	if len(media) == 0 {
		return nil
	}
	root, err := os.OpenRoot(r.dir)
	if err != nil {
		return fmt.Errorf("storage: open retired directory: %w", err)
	}
	defer root.Close()
	for _, rel := range media {
		if err := root.Remove(rel); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("storage: remove retired media: %w", err)
		}
		if err := r.dropFile(ctx, j.db, rel); err != nil {
			return err
		}
	}
	return nil
}

/**
 * scrubRetiredBackups 清理旧目录中的升级备份，并让清单跟随改写后的内容。
 * @param listedOnly 为 true 时只处理清单中且没有变化的备份，用于数据库已经不在、无法确认来源的情况。
 */
func (j *residueJanitor) scrubRetiredBackups(ctx context.Context, r retiredRow, t scrubTargets, listedOnly bool) error {
	return scrubBackupDir(ctx, filepath.Join(r.dir, "backups"), t, backupHooks{
		accept: func(name string) (bool, error) {
			if !listedOnly {
				return true, nil
			}
			sum, err := fileDigest(filepath.Join(r.dir, "backups", name))
			if err != nil {
				return false, err
			}
			_, same, err := r.fileState(ctx, j.db, filepath.Join("backups", name), sum)
			return same, err
		},
		replacing: func(name, digest string) error {
			rel := filepath.Join("backups", name)
			if listed, _, err := r.fileState(ctx, j.db, rel, ""); err != nil || !listed {
				return err
			}
			return errors.Join(r.addFile(ctx, j.db, rel, digest), j.barrier(ctx))
		},
	})
}

/**
 * unreferencedMedia 找出只被命中的行引用的图片，并附上旧库登记过、尚未删除的图片，返回相对旧目录的路径。
 * 旧库可能经由另一种写法的路径打开过，因此按所在子目录与文件名归一，不比较完整前缀。
 */
func unreferencedMedia(ctx context.Context, db *sql.DB, m scrubMatch) ([]string, error) {
	relative := func(path string) string {
		sub := filepath.Base(filepath.Dir(path))
		if path == "" || sub != "originals" && sub != "thumbnails" || filepath.Base(filepath.Dir(filepath.Dir(path))) != "media" {
			return ""
		}
		return filepath.Join("media", sub, filepath.Base(path))
	}
	journal, err := listJournal(ctx, db, journalKindMedia)
	if err != nil {
		return nil, err
	}
	candidates := make([]string, 0, len(m.media)+len(journal))
	for p := range m.media {
		candidates = append(candidates, relative(p))
	}
	for _, p := range journal {
		candidates = append(candidates, relative(p))
	}
	candidates = uniquePaths(candidates)
	if len(candidates) == 0 {
		return nil, nil
	}

	keep := make(map[string]struct{})
	for _, ref := range []struct {
		query string
		gone  []int64
	}{
		{`SELECT id, media_original_path, media_thumb_path FROM clip_items`, m.clips},
		{`SELECT id, media_path, '' FROM paste_queue_items`, m.queue},
		{`SELECT id, media_original_path, media_thumb_path FROM sync_conflicts`, m.conflicts},
	} {
		gone := make(map[int64]struct{}, len(ref.gone))
		for _, id := range ref.gone {
			gone[id] = struct{}{}
		}
		rows, err := db.QueryContext(ctx, ref.query)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id int64
			var original, thumb string
			if err := rows.Scan(&id, &original, &thumb); err != nil {
				_ = rows.Close()
				return nil, err
			}
			if _, removed := gone[id]; !removed {
				keep[relative(original)], keep[relative(thumb)] = struct{}{}, struct{}{}
			}
		}
		if err := finishRows(rows); err != nil {
			return nil, err
		}
	}
	out := candidates[:0]
	for _, rel := range candidates {
		if _, used := keep[rel]; !used {
			out = append(out, rel)
		}
	}
	return out, nil
}

/**
 * fileDigest 返回文件内容的 SHA-256。
 */
func fileDigest(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ---------- 对外接口 ----------

/**
 * ScrubRetiredDir 清除旧数据目录中的全部敏感凭证，以及已经移入私密分组的内容。没有这类内容时不改动任何文件。
 * 迁移完成后调用一次；此后再有条目移入私密分组，由残留清理自动处理。
 * @param dir 未登记为本资料库旧目录的路径不做任何处理。
 * @returns 旧目录离线时为 ErrRetiredOffline，清理已经登记，之后会自动补做。
 */
func (s *Store) ScrubRetiredDir(ctx context.Context, dir string) error {
	j := s.clips.janitor
	defer j.enter()()
	j.retiredMu.Lock()
	defer j.retiredMu.Unlock()
	rows, err := j.retiredRows(ctx, filepath.Clean(dir))
	if err != nil || len(rows) == 0 {
		return err
	}
	hashes, err := listJournal(ctx, j.db, journalKindSealed)
	if err != nil {
		return fmt.Errorf("storage: list pending plaintext cleanup: %w", err)
	}
	targets, err := j.scrubTargets(ctx, hashes)
	if err != nil {
		return err
	}
	return errors.Join(j.scrubRetired(ctx, rows[0], targets))
}

/**
 * RetryRetiredCleanup 补做旧目录中此前没有完成的清理，没有待办时立即返回。
 * 打开资料库时会自动执行一次；应用运行中外置磁盘重新连接后可以再次调用。应在后台调用。
 * @returns 仍然离线的旧目录返回 ErrRetiredOffline，登记保留。
 */
func (s *Store) RetryRetiredCleanup(ctx context.Context) error {
	return s.clips.janitor.retryRetired(ctx)
}

func (j *residueJanitor) retryRetired(ctx context.Context) error {
	if j.media == nil {
		return nil
	}
	var waiting int
	if err := j.db.QueryRowContext(ctx, `
		SELECT (SELECT COUNT(*) FROM retired_libraries WHERE scrub_pending = 1) + (SELECT COUNT(*) FROM retired_pending)`).Scan(&waiting); err != nil {
		return fmt.Errorf("storage: inspect retired cleanup: %w", err)
	}
	if waiting == 0 {
		return nil
	}
	defer j.enter()()
	j.retiredMu.Lock()
	defer j.retiredMu.Unlock()
	targets, err := j.scrubTargets(ctx, nil)
	if err != nil {
		return err
	}
	pending, fatal := j.scrubAllRetired(ctx, targets, true)
	return errors.Join(pending, fatal, truncateWAL(ctx, j.db))
}

/**
 * ScrubbedDigest 返回旧目录中数据库文件应有的 SHA-256，残留清理改写后随之更新，重启之后仍然有效。
 * path 不是已登记旧目录的数据库时返回 false。
 */
func (s *Store) ScrubbedDigest(path string) (string, bool) {
	if filepath.Base(path) != DefaultDatabaseFileName {
		return "", false
	}
	rows, err := s.clips.janitor.retiredRows(context.Background(), filepath.Dir(path))
	if err != nil || len(rows) == 0 {
		return "", false
	}
	return rows[0].digest, rows[0].digest != ""
}

/**
 * RetiredLibraries 列出全部保留中的旧目录，按迁移先后排列。需要读取旧数据库核对是否被使用过，应在后台调用。
 */
func (s *Store) RetiredLibraries(ctx context.Context) ([]RetiredLibrary, error) {
	j := s.clips.janitor
	defer j.enter()()
	j.retiredMu.Lock()
	defer j.retiredMu.Unlock()
	rows, err := j.retiredRows(ctx, "")
	if err != nil {
		return nil, err
	}
	out := make([]RetiredLibrary, 0, len(rows))
	for _, r := range rows {
		status, err := j.inspectRetired(r)
		switch {
		case err != nil:
			status = retiredMissing
		case status == retiredCurrent, status == retiredMissing && r.digest == "":
			continue
		case status == retiredForked && r.state != retiredIndependent:
			if err := j.markIndependent(ctx, r, r.scrub || r.pending > 0); err != nil {
				return nil, err
			}
			r.state, r.exposed = retiredIndependent, r.exposed || r.scrub || r.pending > 0
			r.scrub, r.pending = false, 0
		}
		out = append(out, RetiredLibrary{
			Dir: r.dir, RetiredAt: time.Unix(0, r.retiredAt).UTC(), TotalBytes: r.bytes,
			Available: status != retiredMissing, Independent: r.state == retiredIndependent, Removing: r.state == retiredRemoving,
			PendingCleanup: r.scrub || r.pending > 0, MayHoldPlaintext: r.exposed || r.scrub || r.pending > 0,
		})
	}
	return out, nil
}

/**
 * ForgetRetired 不再跟踪一个旧目录，只删除登记，不触碰任何文件。用于用户已经自行处理该目录的情况。
 * 之后其中若仍有内容，移入私密分组时不会再被清理。
 */
func (s *Store) ForgetRetired(ctx context.Context, dir string) error {
	j := s.clips.janitor
	j.retiredMu.Lock()
	defer j.retiredMu.Unlock()
	rows, err := j.retiredRows(ctx, filepath.Clean(dir))
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return domain.ErrNotFound
	}
	return dropRetired(ctx, j.db, rows[0].id)
}

/**
 * RetiredRemoval 为一次旧目录移除，核对依据全部来自持久登记，因此可以在重启之后继续。
 */
type RetiredRemoval struct {
	j   *residueJanitor
	dir string
}

/**
 * BeginRetiredRemoval 确认旧目录可以移除，并记下用户已经确认，中途退出后可以从登记得知需要继续。
 * @returns 没有登记时为 domain.ErrNotFound，离线时为 ErrRetiredOffline，迁移后又被使用过时为 ErrRetiredIndependent。
 */
func (s *Store) BeginRetiredRemoval(ctx context.Context, dir string) (*RetiredRemoval, error) {
	j := s.clips.janitor
	j.retiredMu.Lock()
	defer j.retiredMu.Unlock()
	dir = filepath.Clean(dir)
	rows, err := j.retiredRows(ctx, dir)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, domain.ErrNotFound
	}
	r := rows[0]
	if r.state == retiredIndependent {
		return nil, fmt.Errorf("%w: %s", ErrRetiredIndependent, dir)
	}
	status, err := j.inspectRetired(r)
	switch {
	case err != nil:
		return nil, err
	case status == retiredCurrent:
		return nil, fmt.Errorf("%w: directory is still in use", domain.ErrInvalidArgument)
	case status == retiredForked:
		if err := j.markIndependent(ctx, r, r.scrub || r.pending > 0); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %s", ErrRetiredIndependent, dir)
	case status == retiredMissing && !dirExists(dir):
		return nil, fmt.Errorf("%w: %s", ErrRetiredOffline, dir)
	}
	if err := removeStaleScrubCopies(dir); err != nil {
		return nil, err
	}
	if _, err := j.db.ExecContext(ctx, `UPDATE retired_libraries SET state = ? WHERE log_id = ?`, retiredRemoving, r.id); err != nil {
		return nil, fmt.Errorf("storage: register retired removal: %w", err)
	}
	return &RetiredRemoval{j: j, dir: dir}, nil
}

/**
 * Inspect 查询清单：rel 是否在列，内容摘要是否与登记一致。残留清理改写过的文件按改写后的内容比较。
 * @param sum 文件当前内容的 SHA-256，目录传空字符串。
 */
func (r *RetiredRemoval) Inspect(ctx context.Context, rel, sum string) (listed, same bool, err error) {
	rows, err := r.j.retiredRows(ctx, r.dir)
	if err != nil || len(rows) == 0 {
		return false, false, err
	}
	row := rows[0]
	if rel == DefaultDatabaseFileName {
		return true, sum != "" && (sum == row.digest || sum == row.nextDigest), nil
	}
	if sum == "" {
		sum = retiredDirMark
	}
	return row.fileState(ctx, r.j.db, rel, sum)
}

/**
 * Finish 在全部文件处理完后调用，销去该旧目录的登记。仍有文件没能删除时不要调用，登记会保留到下次继续。
 */
func (r *RetiredRemoval) Finish(ctx context.Context) error {
	r.j.retiredMu.Lock()
	defer r.j.retiredMu.Unlock()
	rows, err := r.j.retiredRows(ctx, r.dir)
	if err != nil || len(rows) == 0 {
		return err
	}
	return dropRetired(ctx, r.j.db, rows[0].id)
}

/**
 * ReferencedMediaPaths 返回数据库副本中全部业务行引用的媒体路径，去重并按字典序排列，供目录迁移核对完整性。
 * 待清理登记不算引用：它们指向本应删除的文件。
 */
func ReferencedMediaPaths(ctx context.Context, dbPath string) ([]string, error) {
	var queries []string
	for _, col := range mediaPathColumns {
		if col.table != "maintenance_journal" {
			queries = append(queries, fmt.Sprintf(`SELECT %[2]s FROM %[1]s WHERE %[2]s != ''`, col.table, col.column))
		}
	}
	var out []string
	err := withExistingDatabase(dbPath, func(db *sql.DB) (err error) {
		out, err = queryStrings(ctx, db, strings.Join(queries, ` UNION `)+` ORDER BY 1`)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("storage: list referenced media: %w", err)
	}
	return out, nil
}
