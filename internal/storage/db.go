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
	db         *sql.DB
	connector  *switchConnector
	media      *MediaStore
	clips      *ClipRepository
	queue      *PasteQueueRepository
	vaults     *VaultRepository
	settings   *SettingsRepository
	sync       *SyncRepository
	migrations *StorageMigrationRepository

	/** residueErr 为启动补清未能完成的原因，登记仍在库内，可以稍后重试。 */
	residueErr error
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

	connector := newSwitchConnector(trimmedDB)
	db := sql.OpenDB(connector)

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
	if err := RunMigrationsWithBackup(ctx, db, trimmedDB); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := ensureFTSSecureDelete(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := ensureMaintenanceJournal(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	libraryID, err := ensureLibrary(ctx, db, !isMemory && temporarilyActive(filepath.Dir(cleanSQLitePath(trimmedDB))))
	if err != nil {
		_ = db.Close()
		return nil, err
	}

	// 此后重建的连接只接受这一份资料库，磁盘断开、换盘或文件被移走时报错而不是新建空库。
	connector.target.Store(&connTarget{path: trimmedDB, libraryID: libraryID})
	connector.opened.Store(true)

	// 各仓储共用同一清理器，历史清理与私密分组还原才能互相看到对方正在使用的文件。
	janitor := newResidueJanitor(db, mediaStore)
	if !isMemory {
		// 数据目录切换后备份目录随之改变，因此每次使用时再计算。
		janitor.backupDir = func() string { return migrationBackupDir(connector.dbPath()) }
	}
	if mediaStore != nil {
		mediaStore.lease, mediaStore.unlease = janitor.lease, janitor.unlease
	}
	clips, vaults := NewClipRepository(db, mediaStore), NewVaultRepository(db)
	clips.janitor, vaults.janitor = janitor, janitor
	queue := NewPasteQueueRepository(db)
	queue.media = mediaStore

	store := &Store{
		db:         db,
		connector:  connector,
		media:      mediaStore,
		clips:      clips,
		queue:      queue,
		vaults:     vaults,
		settings:   NewSettingsRepository(db),
		sync:       &SyncRepository{db: db, janitor: janitor},
		migrations: &StorageMigrationRepository{db: db},
	}
	store.residueErr = janitor.recover(ctx)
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
 * BaseDir 返回资料库根数据目录的绝对路径，切换数据目录后返回新值。没有媒体目录时为空。
 */
func (s *Store) BaseDir() string {
	if s.media == nil {
		return ""
	}
	return s.media.BaseDir()
}

/**
 * DBPath 返回当前打开的 SQLite 数据库文件路径，切换数据目录后返回新值。
 */
func (s *Store) DBPath() string {
	return s.connector.dbPath()
}

/**
 * Sync 返回多设备同步的元数据仓储。
 */
func (s *Store) Sync() *SyncRepository {
	return s.sync
}

/**
 * StorageMigrations 返回数据目录迁移的审计记录仓储。
 */
func (s *Store) StorageMigrations() *StorageMigrationRepository {
	return s.migrations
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
 * Queue 返回实现 domain.PasteQueueRepository 的顺序粘贴队列仓储实例。
 */
func (s *Store) Queue() *PasteQueueRepository {
	return s.queue
}

/**
 * Vaults 返回实现 domain.VaultRepository 的本地加密私密分组仓储实例。
 */
func (s *Store) Vaults() *VaultRepository {
	return s.vaults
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
	params.Add("_pragma", "secure_delete(1)")
	// macOS 的 fsync 不保证写入介质，检查点是删除旧媒体之前的落盘屏障，必须使用 F_FULLFSYNC。
	params.Add("_pragma", "checkpoint_fullfsync(1)")
	params.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", DefaultBusyTimeoutMillis))
	params.Add("_pragma", "temp_store(MEMORY)")
	params.Add("_pragma", "cache_size(-16000)")

	if isSQLiteURI(dbPath) {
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
 * configurePragmas 显式应用并校验 WAL、外键约束、同步级别与忙等待超时与安全删除五项关键配置。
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
		// 删除或改短单元格时以零覆写原位置，缩短旧内容在空闲页中的留存时间。
		`PRAGMA secure_delete = ON;`,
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

	var secureDelete int
	if err := db.QueryRowContext(ctx, `PRAGMA secure_delete;`).Scan(&secureDelete); err != nil {
		return fmt.Errorf("storage: verify secure_delete: %w", err)
	}
	if secureDelete != 1 {
		return fmt.Errorf("storage: expected secure_delete=1, got %d", secureDelete)
	}
	return nil
}

/**
 * ensureFTSSecureDelete 幂等开启 FTS5 的 secure-delete 配置。
 * FTS5 默认只在新段里写入删除标记，旧段仍保留原词元，直到段合并才消失。
 * 旧库首次开启时在同一事务内重建索引，把此前已经积累的删除标记与残留词元一并清掉。
 * 该配置写入 clip_items_fts_config 并持久生效，再次打开时直接返回。
 */
func ensureFTSSecureDelete(ctx context.Context, db *sql.DB) error {
	var enabled int
	err := db.QueryRowContext(ctx, `SELECT CAST(v AS INTEGER) FROM clip_items_fts_config WHERE k = 'secure-delete'`).Scan(&enabled)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("storage: inspect fts secure-delete: %w", err)
	}
	if enabled == 1 {
		return nil
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("storage: begin fts secure-delete tx: %w", err)
	}
	for _, stmt := range []string{
		`INSERT INTO clip_items_fts (clip_items_fts, rank) VALUES ('secure-delete', 1)`,
		`INSERT INTO clip_items_fts (clip_items_fts) VALUES ('rebuild')`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("storage: enable fts secure-delete: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: commit fts secure-delete: %w", err)
	}
	return nil
}

/**
 * purgePlaintextResidue 重写整个数据库文件并把 WAL 截断为零字节。
 * secure_delete 只覆写被显式释放的单元格，B 树分裂与再平衡搬走的单元格副本仍会留在页内空隙，
 * 因此必须用 VACUUM 按现存行重建全部页；随后的 TRUNCATE 检查点清除日志中的历史帧。
 * 万条历史约 35 MB 时耗时在百毫秒量级，批量加密应在整批提交后只调用一次。
 */
func purgePlaintextResidue(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, `VACUUM`); err != nil {
		return fmt.Errorf("storage: vacuum plaintext residue: %w", err)
	}
	return truncateWAL(ctx, db)
}

/**
 * truncateWAL 把 WAL 全部写回并同步主库，随后截断为零字节。返回 nil 时此前的提交已经落盘，日志中也不再有历史帧。
 */
func truncateWAL(ctx context.Context, db interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}) error {
	var busy, logFrames, checkpointed int
	if err := db.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logFrames, &checkpointed); err != nil {
		return fmt.Errorf("storage: truncate wal: %w", err)
	}
	if busy != 0 {
		return errors.New("storage: truncate wal: database is busy")
	}
	return nil
}

/**
 * isInMemorySQLitePath 判断数据库路径是否为 SQLite 内存模式。普通路径中的同样字样只是目录名。
 */
func isInMemorySQLitePath(path string) bool {
	lower := strings.ToLower(strings.TrimSpace(path))
	return lower == ":memory:" || isSQLiteURI(lower) && strings.Contains(lower, "mode=memory") || strings.HasPrefix(lower, "file::memory:")
}

/**
 * isSQLiteURI 判断路径是否为 SQLite URI。用户选择的目录名可以包含问号与井号，只有 URI 形式才能把它们当作分隔符。
 */
func isSQLiteURI(path string) bool {
	return strings.HasPrefix(path, "file:")
}

/**
 * uriHasMode 判断 URI 是否自带打开模式。
 */
func uriHasMode(uri string) bool {
	_, query, _ := strings.Cut(uri, "?")
	return strings.Contains(query, "mode=")
}
