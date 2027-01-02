package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/**
 * 资料库标识区分「同一份数据库文件」与「由它复制出来的另一份」。迁移时副本会换发新标识，
 * 旧目录的登记里保存旧标识，因此两份库分叉之后不会再被混为一谈，也不需要依赖容易碰撞的自增主键。
 */

/** libraryIDKey 为 library_meta 中资料库标识的键。 */
const libraryIDKey = "library_id"

/**
 * libraryDDL 为资料库标识与旧目录登记所用的表，与业务结构无关，因此幂等创建而不占用迁移版本号。
 *
 * retired_libraries 每行对应一个迁移后保留的旧目录，目录位置取自同主键的 storage_migrations_log。
 * digest 是旧数据库文件的摘要：旧库只要再次被写入，摘要就会改变，由此识别它已经成为独立的资料库。
 * next_digest 在替换旧库之前写入，崩溃后两个摘要中的任意一个都算作由本应用写出。
 * retired_files 与 retired_pending 只保存以 mac_key 计算的摘要，不含文件名、内容或可直接比对的哈希。
 */
const libraryDDL = `
	CREATE TABLE IF NOT EXISTS library_meta (
		key TEXT PRIMARY KEY,
		value TEXT NOT NULL
	);
	CREATE TABLE IF NOT EXISTS retired_libraries (
		log_id INTEGER PRIMARY KEY,
		library_id TEXT NOT NULL,
		digest TEXT NOT NULL,
		next_digest TEXT NOT NULL DEFAULT '',
		mac_key BLOB NOT NULL,
		state TEXT NOT NULL DEFAULT 'kept',
		scrub_pending INTEGER NOT NULL DEFAULT 1,
		exposed INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE IF NOT EXISTS retired_files (
		log_id INTEGER NOT NULL,
		name_mac BLOB NOT NULL,
		content_mac BLOB NOT NULL,
		PRIMARY KEY (log_id, name_mac, content_mac)
	) WITHOUT ROWID;
	CREATE TABLE IF NOT EXISTS retired_pending (
		log_id INTEGER NOT NULL,
		kind TEXT NOT NULL,
		key TEXT NOT NULL,
		PRIMARY KEY (log_id, kind, key)
	) WITHOUT ROWID;`

/**
 * ensureLibrary 幂等创建上述各表与资料库标识，返回标识。
 * @param renew 为 true 时换发新标识，见 temporarilyActive。
 */
func ensureLibrary(ctx context.Context, db *sql.DB, renew bool) (string, error) {
	known, err := tableExists(ctx, db, "retired_libraries")
	if err != nil {
		return "", fmt.Errorf("storage: inspect library tables: %w", err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", fmt.Errorf("storage: begin library tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if !known {
		if _, err := tx.ExecContext(ctx, libraryDDL); err != nil {
			return "", fmt.Errorf("storage: create library tables: %w", err)
		}
		// 建表之前已经迁移过的旧目录没有摘要可供核对，无法确认其后是否被使用，登记为需要用户自行处理。
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO retired_libraries (log_id, library_id, digest, mac_key, scrub_pending)
			SELECT MAX(id), '', '', randomblob(32), 1 FROM storage_migrations_log
			WHERE result = ? GROUP BY source_dir
			HAVING source_dir != (SELECT target_dir FROM storage_migrations_log WHERE result = ? ORDER BY started_at DESC, id DESC LIMIT 1)`,
			string(domain.StorageMigrationSucceeded), string(domain.StorageMigrationSucceeded)); err != nil {
			return "", fmt.Errorf("storage: register earlier retired directories: %w", err)
		}
	}
	id, err := readLibraryID(ctx, tx)
	if err != nil {
		return "", err
	}
	if id == "" || renew {
		if id, err = renewLibraryID(ctx, tx); err != nil {
			return "", err
		}
	}
	if err := tx.Commit(); err != nil {
		return "", fmt.Errorf("storage: commit library tx: %w", err)
	}
	return id, nil
}

/** sqlRowQueryer 统一 *sql.DB 与 *sql.Tx 的单行查询。 */
type sqlRowQueryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func tableExists(ctx context.Context, q sqlRowQueryer, name string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&n)
	return n > 0, err
}

/**
 * readLibraryID 读取资料库标识，尚未分配时返回空字符串。
 */
func readLibraryID(ctx context.Context, q sqlRowQueryer) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT value FROM library_meta WHERE key = '`+libraryIDKey+`'`).Scan(&id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("storage: read library id: %w", err)
	}
	return id, nil
}

func renewLibraryID(ctx context.Context, tx *sql.Tx) (string, error) {
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO library_meta (key, value) VALUES ('`+libraryIDKey+`', lower(hex(randomblob(16))))
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`); err != nil {
		return "", fmt.Errorf("storage: assign library id: %w", err)
	}
	return readLibraryID(ctx, tx)
}

/**
 * temporarilyActive 判断 dir 是否为「引导文件已经指向别处，用户却临时从这里打开」的旧库。
 * 此时换发标识，真正的资料库之后就能确认两者已经分叉，不会再改写这里的内容。
 * 引导文件不存在或无法解析时返回 false：旧库一旦写入，数据库摘要仍会变化，识别不依赖这一处。
 */
func temporarilyActive(dir string) bool {
	raw, err := os.ReadFile(filepath.Join(dir, BootstrapFileName))
	if err != nil {
		return false
	}
	var cfg bootstrapFile
	if json.Unmarshal(raw, &cfg) != nil || !filepath.IsAbs(cfg.DataDir) || filepath.Clean(cfg.DataDir) == filepath.Clean(dir) {
		return false
	}
	here, err := os.Stat(dir)
	if err != nil {
		return false
	}
	configured, err := os.Stat(cfg.DataDir)
	return err != nil || !os.SameFile(here, configured)
}
