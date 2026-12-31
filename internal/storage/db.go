package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

const (
	/** DefaultAppDirName 表示应用本地数据支持目录名称。 */
	DefaultAppDirName = "AmberClipper"
	/** DefaultDatabaseFileName 表示统一本地 SQLite 数据库文件名。 */
	DefaultDatabaseFileName = "amberclipper.db"
	/** DefaultBusyTimeoutMillis 表示 SQLite 写锁等待超时毫秒数。 */
	DefaultBusyTimeoutMillis = 5000
)

/**
 * Store 封装统一本地资料库的 SQLite 连接池、媒体文件存储以及剪贴板与设置仓储实例。
 */
type Store struct {
	db       *sql.DB
	dbPath   string
	baseDir  string
	media    *MediaStore
	clips    *ClipRepository
	settings *SettingsRepository
}

/**
 * DefaultDataDir 返回当前用户下 AmberClipper 的默认本地数据根目录。
 * 在 macOS 上对应 ~/Library/Application Support/AmberClipper。
 */
func DefaultDataDir() (string, error) {
	configDir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("storage: resolve user config dir: %w", err)
	}
	return filepath.Join(configDir, DefaultAppDirName), nil
}

/**
 * Open 在指定数据根目录下初始化目录结构、打开 SQLite WAL 数据库并执行全部架构迁移。
 */
func Open(baseDir string) (*Store, error) {
	trimmed := strings.TrimSpace(baseDir)
	if trimmed == "" {
		return nil, errors.New("storage: base directory is empty")
	}
	absDir, err := filepath.Abs(trimmed)
	if err != nil {
		return nil, fmt.Errorf("storage: resolve base dir: %w", err)
	}
	dbPath := filepath.Join(absDir, DefaultDatabaseFileName)
	return OpenWithPath(dbPath, absDir)
}

/**
 * OpenWithPath 使用指定的数据库文件路径与媒体根目录初始化本地资料库。
 */
func OpenWithPath(dbPath string, mediaRoot string) (*Store, error) {
	trimmedDB := strings.TrimSpace(dbPath)
	if trimmedDB == "" {
		return nil, errors.New("storage: database path is empty")
	}

	isMemory := isInMemorySQLitePath(trimmedDB)
	if !isMemory {
		if err := os.MkdirAll(filepath.Dir(trimmedDB), 0o755); err != nil {
			return nil, fmt.Errorf("storage: create database directory: %w", err)
		}
	}

	var mediaStore *MediaStore
	if strings.TrimSpace(mediaRoot) != "" {
		ms, err := NewMediaStore(mediaRoot)
		if err != nil {
			return nil, err
		}
		mediaStore = ms
	}

	dsn := buildSQLiteDSN(trimmedDB)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("storage: open sqlite: %w", err)
	}

	/**
	 * 本地单进程桌面端使用单连接池可彻底避免 modernc.org/sqlite 多连接写竞争触发 SQLITE_BUSY，
	 * 同时配合 WAL 日志与 busy_timeout 保证崩溃一致性与极低内存占用。
	 */
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	ctx := context.Background()
	if err := configurePragmas(ctx, db, !isMemory); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := RunMigrations(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}

	store := &Store{
		db:       db,
		dbPath:   trimmedDB,
		baseDir:  mediaRoot,
		media:    mediaStore,
		clips:    NewClipRepository(db, mediaStore),
		settings: NewSettingsRepository(db),
	}
	return store, nil
}

/**
 * Close 关闭底层 SQLite 数据库连接。
 */
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

/**
 * DB 返回底层 *sql.DB 连接实例，供高级诊断或迁移测试使用。
 */
func (s *Store) DB() *sql.DB {
	return s.db
}

/**
 * BaseDir 返回资料库根数据目录。
 */
func (s *Store) BaseDir() string {
	return s.baseDir
}

/**
 * DBPath 返回当前打开的 SQLite 数据库文件路径。
 */
func (s *Store) DBPath() string {
	return s.dbPath
}

/**
 * Media 返回图片原图、缩略图与 OCR 模型目录管理器。
 */
func (s *Store) Media() *MediaStore {
	return s.media
}

/**
 * Clips 返回实现 domain.ClipRepository 的剪贴板与分组仓储实例。
 */
func (s *Store) Clips() *ClipRepository {
	return s.clips
}

/**
 * Settings 返回实现 domain.SettingsRepository 的应用设置仓储实例。
 */
func (s *Store) Settings() *SettingsRepository {
	return s.settings
}

/**
 * buildSQLiteDSN 构造附带连接级 PRAGMA 参数的 modernc.org/sqlite URI 连接串。
 */
func buildSQLiteDSN(dbPath string) string {
	params := url.Values{}
	params.Add("_pragma", "foreign_keys(1)")
	params.Add("_pragma", "journal_mode(WAL)")
	params.Add("_pragma", "synchronous(NORMAL)")
	params.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", DefaultBusyTimeoutMillis))

	if strings.HasPrefix(dbPath, "file:") {
		if strings.Contains(dbPath, "?") {
			return dbPath + "&" + params.Encode()
		}
		return dbPath + "?" + params.Encode()
	}
	if dbPath == ":memory:" {
		return "file::memory:?" + params.Encode()
	}
	u := &url.URL{
		Scheme:   "file",
		Path:     dbPath,
		RawQuery: params.Encode(),
	}
	return u.String()
}

/**
 * configurePragmas 显式应用并校验 WAL、外键约束、同步级别与忙等待超时四项关键配置。
 */
func configurePragmas(ctx context.Context, db *sql.DB, verifyWAL bool) error {
	var journalMode string
	if err := db.QueryRowContext(ctx, `PRAGMA journal_mode = WAL;`).Scan(&journalMode); err != nil {
		return fmt.Errorf("storage: enable wal mode: %w", err)
	}
	if verifyWAL && !strings.EqualFold(journalMode, "wal") {
		return fmt.Errorf("storage: expected journal_mode=wal, got %q", journalMode)
	}

	pragmas := []string{
		`PRAGMA foreign_keys = ON;`,
		`PRAGMA synchronous = NORMAL;`,
		fmt.Sprintf(`PRAGMA busy_timeout = %d;`, DefaultBusyTimeoutMillis),
		`PRAGMA temp_store = MEMORY;`,
		`PRAGMA cache_size = -16000;`,
	}
	for _, stmt := range pragmas {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("storage: apply pragma %q: %w", stmt, err)
		}
	}

	var foreignKeys int
	if err := db.QueryRowContext(ctx, `PRAGMA foreign_keys;`).Scan(&foreignKeys); err != nil {
		return fmt.Errorf("storage: verify foreign_keys: %w", err)
	}
	if foreignKeys != 1 {
		return fmt.Errorf("storage: expected foreign_keys=1, got %d", foreignKeys)
	}
	return nil
}

/**
 * isInMemorySQLitePath 判断数据库路径是否为 SQLite 内存模式。
 */
func isInMemorySQLitePath(path string) bool {
	lower := strings.ToLower(strings.TrimSpace(path))
	return lower == ":memory:" || strings.Contains(lower, "mode=memory") || strings.HasPrefix(lower, "file::memory:")
}
