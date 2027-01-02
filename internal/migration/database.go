package migration

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nishiki4love/AmberClipper/internal/storage"
)

/**
 * rewriteDatabase 把数据库副本中的媒体路径改写到新目录。改写前先核对副本，改写后更新清单中的摘要。
 */
func (r *run) rewriteDatabase(ctx context.Context, area *staging, res *Result) error {
	dbPath := area.path(storage.DefaultDatabaseFileName)
	rec := &res.Files[0]
	sum, _, err := hashFile(ctx, dbPath, make([]byte, copyBufferSize), nil)
	if err != nil {
		return fmt.Errorf("migration: read database copy: %w", err)
	}
	if sum != rec.SHA256 {
		return fmt.Errorf("%w: %s", ErrVerifyFailed, rec.Path)
	}

	if _, err := storage.RebaseMediaPaths(ctx, dbPath, res.SourceDir, res.TargetDir); err != nil {
		return err
	}
	// 同一目录曾以另一种写法打开过时（经由符号链接或大小写不同），库里会有前缀不同的路径。
	// 漏掉它们不会立刻出错，但用户清理旧目录之后图片就会丢失。
	refs, err := storage.ReferencedMediaPaths(ctx, dbPath)
	if err != nil {
		return err
	}
	aliases, err := sourceAliases(refs, res.SourceDir, res.TargetDir)
	if err != nil {
		return err
	}
	for _, alias := range aliases {
		if _, err := storage.RebaseMediaPaths(ctx, dbPath, alias, res.TargetDir); err != nil {
			return err
		}
	}

	// 旧目录在副本投入使用之前登记，与切换同时生效：无论之后在哪一步退出，新库都知道旧目录的存在与待办。
	files := make([]storage.RetiredFile, 0, len(res.Files))
	for _, f := range res.Files {
		files = append(files, storage.RetiredFile{Path: f.Path, SHA256: f.SHA256})
	}
	if err := storage.RegisterRetired(ctx, dbPath, storage.Retirement{
		SourceDir: res.SourceDir, TargetDir: res.TargetDir, Digest: rec.SHA256, Files: files, Dirs: res.Dirs,
		TotalBytes: res.TotalBytes, StartedAt: res.StartedAt,
	}); err != nil {
		return err
	}

	if err := syncFile(dbPath); err != nil {
		return fmt.Errorf("migration: sync rewritten database: %w", err)
	}
	removeSQLiteSidecars(dbPath)
	if exists(dbPath + "-wal") {
		return fmt.Errorf("%w: rewritten database still has a write-ahead log", ErrVerifyFailed)
	}
	rec.TargetSHA256, rec.TargetSize, err = hashFile(ctx, dbPath, make([]byte, copyBufferSize), nil)
	if err != nil {
		return fmt.Errorf("migration: read rewritten database: %w", err)
	}
	return nil
}

/**
 * sourceAliases 找出引用路径中指向源目录的其他写法。
 */
func sourceAliases(refs []string, source, target string) ([]string, error) {
	root, err := os.Stat(source)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSourceUnavailable, err)
	}
	var aliases []string
	seen := make(map[string]struct{})
	for _, ref := range refs {
		if !filepath.IsAbs(ref) || pathInside(target, ref) {
			continue
		}
		for dir := filepath.Dir(ref); ; dir = filepath.Dir(dir) {
			if _, done := seen[dir]; done {
				break
			}
			seen[dir] = struct{}{}
			if info, err := os.Stat(dir); err == nil && os.SameFile(info, root) {
				aliases = append(aliases, dir)
				break
			}
			if dir == filepath.Dir(dir) {
				break
			}
		}
	}
	return aliases, nil
}

/**
 * verify 重新读取全部副本核对摘要，并检查数据库完整性、行数与图片引用。
 */
func (r *run) verify(ctx context.Context, frozen *storage.FrozenStore, area *staging, res *Result) error {
	var total int64
	for _, f := range res.Files {
		total += f.TargetSize
	}
	r.progress.start(PhaseVerify, total, len(res.Files))
	buf := make([]byte, copyBufferSize)
	for _, f := range res.Files {
		r.progress.file(f.Path)
		if err := r.s.hook("verify-file", f.Path); err != nil {
			return err
		}
		sum, size, err := hashFile(ctx, area.path(f.Path), buf, r.progress.add)
		if err != nil {
			return fmt.Errorf("migration: read copy of %s: %w", f.Path, err)
		}
		if sum != f.TargetSHA256 || size != f.TargetSize {
			return fmt.Errorf("%w: %s", ErrVerifyFailed, f.Path)
		}
		r.progress.fileDone()
	}

	conn, err := frozen.Conn()
	if err != nil {
		return err
	}
	dbPath := area.path(storage.DefaultDatabaseFileName)
	db, err := openReadOnly(dbPath)
	if err != nil {
		return err
	}
	if err := errors.Join(verifyDatabase(ctx, conn, db), db.Close()); err != nil {
		return err
	}
	return r.verifyReferences(ctx, dbPath, area, res)
}

/**
 * openReadOnly 以不可变只读方式打开副本，检查过程不会在旁边留下日志文件，也不会改动刚刚核对过的内容。
 */
func openReadOnly(path string) (*sql.DB, error) {
	dsn := (&url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&immutable=1"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("migration: open database copy: %w", err)
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

/** queryer 统一 *sql.DB 与 *sql.Conn 的查询方法。 */
type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func verifyDatabase(ctx context.Context, source, target queryer) error {
	problems, err := firstColumn(ctx, target, `PRAGMA integrity_check`)
	if err != nil {
		return fmt.Errorf("migration: check database copy: %w", err)
	}
	if !slices.Equal(problems, []string{"ok"}) {
		// 副本与源逐字节一致，问题多半早已存在。单独区分出来，否则用户会反复重试一次注定失败的迁移。
		if original, err := firstColumn(ctx, source, `PRAGMA integrity_check`); err == nil && !slices.Equal(original, []string{"ok"}) {
			return fmt.Errorf("%w: %s", ErrSourceDamaged, original[0])
		}
		return fmt.Errorf("%w: integrity check reported %q", ErrVerifyFailed, strings.Join(problems, "; "))
	}

	violations, err := firstColumn(ctx, target, `PRAGMA foreign_key_check`)
	if err != nil {
		return fmt.Errorf("migration: check foreign keys: %w", err)
	}
	if len(violations) > 0 {
		original, err := firstColumn(ctx, source, `PRAGMA foreign_key_check`)
		if err != nil {
			return fmt.Errorf("migration: check source foreign keys: %w", err)
		}
		if len(violations) > len(original) {
			return fmt.Errorf("%w: %d foreign key violations", ErrVerifyFailed, len(violations))
		}
	}

	before, err := tableCounts(ctx, source)
	if err != nil {
		return fmt.Errorf("migration: count source rows: %w", err)
	}
	after, err := tableCounts(ctx, target)
	if err != nil {
		return fmt.Errorf("migration: count copied rows: %w", err)
	}
	if len(before) != len(after) {
		return fmt.Errorf("%w: table list differs", ErrVerifyFailed)
	}
	for table, want := range before {
		got, ok := after[table]
		switch {
		case ok && got == want:
		case ok && table == "maintenance_journal" && got < want:
			// 待清理登记改写后可能与已有登记合并，只会变少。
		case ok && table == "storage_migrations_log" && got == want+1:
			// 本次迁移的审计记录已经写入副本。
		case ok && strings.HasPrefix(table, "retired_"):
			// 旧目录登记随迁移增减，与用户数据无关。
		default:
			return fmt.Errorf("%w: table %s has %d rows, expected %d", ErrVerifyFailed, table, got, want)
		}
	}
	return nil
}

/**
 * tableCounts 返回各业务表的行数。全文索引的内部表由 integrity_check 覆盖，不在此列。
 */
func tableCounts(ctx context.Context, q queryer) (map[string]int64, error) {
	tables, err := firstColumn(ctx, q, `
		SELECT name FROM sqlite_master
		WHERE type = 'table' AND name NOT LIKE 'sqlite\_%' ESCAPE '\' AND name NOT LIKE 'clip\_items\_fts%' ESCAPE '\'`)
	if err != nil {
		return nil, err
	}
	counts := make(map[string]int64, len(tables))
	for _, table := range tables {
		rows, err := q.QueryContext(ctx, `SELECT COUNT(*) FROM "`+strings.ReplaceAll(table, `"`, `""`)+`"`)
		if err != nil {
			return nil, err
		}
		var n int64
		if rows.Next() {
			err = rows.Scan(&n)
		}
		if err := errors.Join(err, rows.Err(), rows.Close()); err != nil {
			return nil, err
		}
		counts[table] = n
	}
	return counts, nil
}

/**
 * firstColumn 返回查询结果的第一列。
 */
func firstColumn(ctx context.Context, q queryer, query string) ([]string, error) {
	rows, err := q.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var out []string
	for rows.Next() {
		values := make([]sql.NullString, len(columns))
		dest := make([]any, len(columns))
		for i := range values {
			dest[i] = &values[i]
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		out = append(out, values[0].String)
	}
	return out, rows.Err()
}

/**
 * verifyReferences 核对条目引用的图片都在副本中。迁移前就已丢失或无法读取的只记录下来；
 * 源目录里明明可以读到、却没有进入副本的，说明会造成实际损失，必须中止。
 */
func (r *run) verifyReferences(ctx context.Context, dbPath string, area *staging, res *Result) error {
	refs, err := storage.ReferencedMediaPaths(ctx, dbPath)
	if err != nil {
		return err
	}
	unreadable := make(map[string]struct{})
	for _, f := range res.Skipped {
		if f.Reason == SkipUnreadable {
			unreadable[f.Path] = struct{}{}
		}
	}
	for _, ref := range refs {
		if !pathInside(res.TargetDir, ref) {
			if pathInside(res.SourceDir, ref) {
				return fmt.Errorf("%w: media path was not rewritten", ErrVerifyFailed)
			}
			// 资料库之外的文件不归本应用管理，路径保持原样。
			if _, err := os.Stat(ref); err != nil {
				res.MissingMedia = append(res.MissingMedia, ref)
			}
			continue
		}
		rel, err := filepath.Rel(res.TargetDir, ref)
		if err != nil {
			return err
		}
		if _, err := os.Stat(area.path(rel)); err == nil {
			continue
		}
		_, lost := unreadable[rel]
		if _, err := os.Stat(filepath.Join(res.SourceDir, rel)); err == nil && !lost {
			return fmt.Errorf("%w: referenced file %s was not copied, replace symbolic links in the library with real files", ErrVerifyFailed, rel)
		}
		res.MissingMedia = append(res.MissingMedia, rel)
	}
	return nil
}

func pathInside(base, path string) bool {
	rel, err := filepath.Rel(base, path)
	return err == nil && rel != "." && filepath.IsLocal(rel)
}
