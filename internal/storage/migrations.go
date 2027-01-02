package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	/** SystemPinboardCommon 表示内置系统分组「常用片段」的名称。 */
	SystemPinboardCommon = "常用片段"
	/** SystemPinboardBookmarks 表示内置系统分组「网页书签」的名称。 */
	SystemPinboardBookmarks = "网页书签"
	/** SystemPinboardCodeColor 表示内置系统分组「代码与色值」的名称。 */
	SystemPinboardCodeColor = "代码与色值"

	/** maxMigrationBackups 表示跨版本迁移前自动备份快照的最多保留份数。 */
	maxMigrationBackups = 3
)

/**
 * migration 表示单个版本化数据库结构迁移步骤。
 */
type migration struct {
	version int
	name    string
	apply   func(ctx context.Context, tx *sql.Tx) error
}

/**
 * systemPinboardSeed 定义启动迁移时幂等预置的系统分组元数据。
 */
type systemPinboardSeed struct {
	name          string
	colorToken    string
	sortOrder     int
	smartRuleJSON string
}

var defaultSystemPinboards = []systemPinboardSeed{
	{
		name:          SystemPinboardCommon,
		colorToken:    "amber",
		sortOrder:     1,
		smartRuleJSON: "",
	},
	{
		name:          SystemPinboardBookmarks,
		colorToken:    "indigo",
		sortOrder:     2,
		smartRuleJSON: `{"content_types":["link"]}`,
	},
	{
		name:          SystemPinboardCodeColor,
		colorToken:    "sage",
		sortOrder:     3,
		smartRuleJSON: `{"content_types":["code","color"]}`,
	},
}

var allMigrations = []migration{
	{
		version: 1,
		name:    "init_core_schema_and_system_pinboards",
		apply:   migrateV1InitCoreSchema,
	},
	{
		version: 2,
		name:    "p1_trash_and_paste_queue",
		apply:   migrateV2TrashAndPasteQueue,
	},
	{
		version: 3,
		name:    "p1_smart_pinboards_and_encrypted_vault",
		apply:   migrateV3SmartPinboardsAndEncryptedVault,
	},
	{
		version: 4,
		name:    "p2_context_index_and_sync_state",
		apply:   migrateV4ContextIndexAndSyncState,
	},
	{
		version: 5,
		name:    "p2_storage_migration_audit",
		apply:   migrateV5StorageMigrationAudit,
	},
}

/**
 * RunMigrations 幂等执行全部尚未应用的数据库迁移脚本，并记录版本历史。
 */
func RunMigrations(ctx context.Context, db *sql.DB) error {
	return RunMigrationsWithBackup(ctx, db, "")
}

/**
 * RunMigrationsWithBackup 幂等执行全部尚未应用的数据库迁移脚本；
 * 当检测到磁盘数据库存在旧版本且即将执行跨版本升级时，自动在 <dataDir>/backups/ 下通过
 * SQLite VACUUM INTO 生成一致性快照并按时间仅保留最近 3 份，保障升级可安全回溯。
 * @param ctx 上下文对象。
 * @param db 已打开的 SQLite 数据库连接。
 * @param dbPath 磁盘数据库文件路径（内存库或空串时自动跳过备份）。
 * @returns 迁移失败时返回错误。
 */
func RunMigrationsWithBackup(ctx context.Context, db *sql.DB, dbPath string) error {
	if _, err := db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version INTEGER PRIMARY KEY,
			name TEXT NOT NULL,
			applied_at INTEGER NOT NULL
		);
	`); err != nil {
		return fmt.Errorf("storage: create schema_migrations table: %w", err)
	}

	var currentMaxVersion int
	if err := db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&currentMaxVersion); err != nil {
		return fmt.Errorf("storage: inspect current schema version: %w", err)
	}

	latestVersion := 0
	for _, m := range allMigrations {
		if m.version > latestVersion {
			latestVersion = m.version
		}
	}

	// 仅在已有旧版磁盘库且存在待执行的更高版本迁移时，生成迁移前一致性快照。
	if currentMaxVersion > 0 && currentMaxVersion < latestVersion && strings.TrimSpace(dbPath) != "" && !isInMemorySQLitePath(dbPath) {
		if err := createPreMigrationBackup(ctx, db, dbPath, currentMaxVersion); err != nil {
			return fmt.Errorf("storage: create pre-migration backup: %w", err)
		}
	}

	for _, m := range allMigrations {
		var exists int
		err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE version = ?`, m.version).Scan(&exists)
		if err != nil {
			return fmt.Errorf("storage: check migration v%d: %w", m.version, err)
		}
		if exists > 0 {
			continue
		}

		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("storage: begin migration v%d tx: %w", m.version, err)
		}
		if err := m.apply(ctx, tx); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("storage: apply migration v%d (%s): %w", m.version, m.name, err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, ?)`,
			m.version, m.name, time.Now().UTC().UnixNano(),
		); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("storage: record migration v%d: %w", m.version, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("storage: commit migration v%d: %w", m.version, err)
		}
	}

	return ensureSystemPinboards(ctx, db)
}

/**
 * createPreMigrationBackup 通过 SQLite VACUUM INTO 在 <dataDir>/backups/ 目录生成迁移前独立快照，
 * 并自动裁剪超额历史备份，最多保留最近 maxMigrationBackups（3）份。
 */
func createPreMigrationBackup(ctx context.Context, db *sql.DB, dbPath string, oldVersion int) error {
	cleanDBPath := cleanSQLitePath(dbPath)
	if cleanDBPath == "" {
		return nil
	}
	if _, err := os.Stat(cleanDBPath); err != nil {
		return nil
	}

	backupDir := migrationBackupDir(dbPath)
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		return fmt.Errorf("create backup dir: %w", err)
	}

	ts := time.Now().UTC().Format("20060102-150405.000000000")
	backupName := fmt.Sprintf("amberclipper.v%d.%s.bak.db", oldVersion, ts)
	backupPath := filepath.Join(backupDir, backupName)

	escapedPath := strings.ReplaceAll(backupPath, `'`, `''`)
	if _, err := db.ExecContext(ctx, fmt.Sprintf(`VACUUM INTO '%s'`, escapedPath)); err != nil {
		_ = os.Remove(backupPath)
		return fmt.Errorf("vacuum into %s: %w", backupPath, err)
	}
	// 敏感凭证会按时从资料库销毁，留在快照里等于取消了销毁。
	if err := scrubBackupFile(ctx, backupPath, scrubTargets{}, nil); err != nil {
		_ = os.Remove(backupPath)
		return fmt.Errorf("remove secrets from %s: %w", backupPath, err)
	}

	pruneMigrationBackups(backupDir, maxMigrationBackups)
	return nil
}

/**
 * cleanSQLitePath 返回数据库文件路径。只有 URI 形式才去掉前缀、参数并还原转义，
 * 普通路径原样返回：目录名里的问号会让截断后的路径落到上一级，备份清理与升级备份都会静默跳过。
 */
func cleanSQLitePath(dbPath string) string {
	path, isURI := strings.CutPrefix(strings.TrimSpace(dbPath), "file:")
	if !isURI {
		return path
	}
	if idx := strings.IndexAny(path, "?#"); idx >= 0 {
		path = path[:idx]
	}
	if decoded, err := url.PathUnescape(path); err == nil {
		path = decoded
	}
	if strings.HasPrefix(path, "///") {
		path = path[2:]
	}
	return path
}

/**
 * migrationBackupDir 返回升级备份所在目录，与数据库文件同级。
 */
func migrationBackupDir(dbPath string) string {
	return filepath.Join(filepath.Dir(cleanSQLitePath(dbPath)), "backups")
}

/**
 * pruneMigrationBackups 按文件名与修改时间倒序保留最新 keep 份迁移快照，清理更早的冗余备份。
 */
func pruneMigrationBackups(backupDir string, keep int) {
	if keep <= 0 {
		return
	}
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		return
	}
	type backupFile struct {
		name    string
		modTime time.Time
	}
	files := make([]backupFile, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !isMigrationBackupName(name) {
			continue
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			continue
		}
		files = append(files, backupFile{name: name, modTime: info.ModTime()})
	}
	if len(files) <= keep {
		return
	}
	sort.Slice(files, func(i, j int) bool {
		if !files[i].modTime.Equal(files[j].modTime) {
			return files[i].modTime.After(files[j].modTime)
		}
		return files[i].name > files[j].name
	})
	for _, old := range files[keep:] {
		_ = os.Remove(filepath.Join(backupDir, old.name))
	}
}

/**
 * migrateV2TrashAndPasteQueue 新增 24 小时回收站部分索引及顺序粘贴队列持久化表与排序索引。
 */
func migrateV2TrashAndPasteQueue(ctx context.Context, tx *sql.Tx) error {
	statements := []string{
		`CREATE INDEX IF NOT EXISTS idx_clip_items_trash
			ON clip_items (deleted_at DESC, id DESC) WHERE deleted_at IS NOT NULL;`,

		`CREATE TABLE IF NOT EXISTS paste_queue_items (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			clip_item_id INTEGER NULL REFERENCES clip_items(id) ON DELETE SET NULL,
			payload_type TEXT NOT NULL DEFAULT 'text',
			title TEXT NOT NULL DEFAULT '',
			content_text TEXT NOT NULL DEFAULT '',
			rich_html TEXT NOT NULL DEFAULT '',
			media_path TEXT NOT NULL DEFAULT '',
			sort_order INTEGER NOT NULL DEFAULT 0,
			status TEXT NOT NULL DEFAULT 'pending',
			dequeued_at INTEGER NULL,
			created_at INTEGER NOT NULL
		);`,

		`CREATE INDEX IF NOT EXISTS idx_paste_queue_status_order
			ON paste_queue_items (status, sort_order ASC, id ASC);`,
	}

	for _, stmt := range statements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("exec v2 ddl: %w", err)
		}
	}
	return nil
}

/**
 * migrateV3SmartPinboardsAndEncryptedVault 扩展智能分组规则树版本与自动归类开关、
 * 新建本地加密私密分组元信息表（encrypted_vaults）及 clip_items 密文存储列，
 * 并在同一事务内将旧版扁平 smart_rule_json（如 {"content_types":["link"]}）无损升级至 v1 结构化规则树。
 */
func migrateV3SmartPinboardsAndEncryptedVault(ctx context.Context, tx *sql.Tx) error {
	statements := []string{
		`ALTER TABLE pinboards ADD COLUMN smart_rule_version INTEGER NOT NULL DEFAULT 0;`,
		`ALTER TABLE pinboards ADD COLUMN auto_apply_enabled INTEGER NOT NULL DEFAULT 1;`,
		`ALTER TABLE pinboards ADD COLUMN vault_id INTEGER NULL;`,

		`CREATE TABLE IF NOT EXISTS encrypted_vaults (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			pinboard_id INTEGER NOT NULL UNIQUE REFERENCES pinboards(id) ON DELETE CASCADE,
			kdf_algorithm TEXT NOT NULL DEFAULT 'argon2id',
			kdf_salt BLOB NOT NULL,
			kdf_memory_kib INTEGER NOT NULL DEFAULT 65536,
			kdf_iterations INTEGER NOT NULL DEFAULT 3,
			kdf_parallelism INTEGER NOT NULL DEFAULT 4,
			wrapped_dek BLOB NOT NULL,
			verifier_ciphertext BLOB NOT NULL,
			recovery_key_hash BLOB NOT NULL,
			recovery_wrapped_dek BLOB NOT NULL,
			recovery_used_at INTEGER NULL,
			touch_id_enabled INTEGER NOT NULL DEFAULT 0,
			auto_lock_after_seconds INTEGER NOT NULL DEFAULT 300,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		);`,

		`ALTER TABLE clip_items ADD COLUMN is_encrypted INTEGER NOT NULL DEFAULT 0;`,
		`ALTER TABLE clip_items ADD COLUMN encrypted_payload BLOB NULL;`,
		`ALTER TABLE clip_items ADD COLUMN media_encrypted INTEGER NOT NULL DEFAULT 0;`,

		`CREATE INDEX IF NOT EXISTS idx_clip_items_encrypted_board
			ON clip_items (is_encrypted, pinboard_id, deleted_at);`,
	}

	for _, stmt := range statements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("exec v3 ddl: %w", err)
		}
	}

	return upgradeLegacyPinboardRulesTx(ctx, tx)
}

/**
 * upgradeLegacyPinboardRulesTx 扫描已有 pinboards 记录，将旧版扁平 {"content_types":[...]} JSON
 * 无损转换为 v1 结构化规则树并写入 smart_rule_version = 1。
 */
func upgradeLegacyPinboardRulesTx(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT id, smart_rule_json FROM pinboards WHERE smart_rule_json != ''`)
	if err != nil {
		return fmt.Errorf("query legacy pinboard rules: %w", err)
	}
	type legacyRow struct {
		id      int64
		rawJSON string
	}
	pending := make([]legacyRow, 0, 8)
	for rows.Next() {
		var r legacyRow
		if scanErr := rows.Scan(&r.id, &r.rawJSON); scanErr != nil {
			rows.Close()
			return fmt.Errorf("scan legacy pinboard rule: %w", scanErr)
		}
		pending = append(pending, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("iterate legacy pinboard rules: %w", err)
	}
	rows.Close()

	now := time.Now().UTC().UnixNano()
	for _, r := range pending {
		trimmed := strings.TrimSpace(r.rawJSON)
		if trimmed == "" {
			continue
		}
		upgraded, version, ok := upgradeLegacyRuleJSON(trimmed)
		if !ok {
			continue
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE pinboards SET smart_rule_json = ?, smart_rule_version = ?, updated_at = ? WHERE id = ?`,
			upgraded, version, now, r.id,
		); err != nil {
			return fmt.Errorf("upgrade pinboard %d rule: %w", r.id, err)
		}
	}
	return nil
}

/**
 * upgradeLegacyRuleJSON 将旧版扁平规则 JSON 升级为 v1 结构化规则树 JSON；
 * 若已为 v1 格式则直接标记版本 1 返回。
 */
func upgradeLegacyRuleJSON(raw string) (string, int, bool) {
	var probe struct {
		Version      int      `json:"version"`
		ContentTypes []string `json:"content_types"`
	}
	if err := json.Unmarshal([]byte(raw), &probe); err != nil {
		return "", 0, false
	}
	if probe.Version >= 1 {
		return raw, probe.Version, true
	}
	if len(probe.ContentTypes) == 0 {
		return "", 0, false
	}

	type v1Condition struct {
		Field    string   `json:"field"`
		Operator string   `json:"operator"`
		Values   []string `json:"values"`
	}
	type v1Rule struct {
		Version    int           `json:"version"`
		Match      string        `json:"match"`
		Conditions []v1Condition `json:"conditions"`
	}
	upgraded := v1Rule{
		Version: 1,
		Match:   "all",
		Conditions: []v1Condition{
			{
				Field:    "content_type",
				Operator: "in",
				Values:   probe.ContentTypes,
			},
		},
	}
	data, err := json.Marshal(upgraded)
	if err != nil {
		return "", 0, false
	}
	return string(data), 1, true
}

/**
 * migrateV1InitCoreSchema 创建兼容一、二期功能的 4 张核心表及高频查询索引，并初始化系统分组。
 */
func migrateV1InitCoreSchema(ctx context.Context, tx *sql.Tx) error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS pinboards (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL,
			color_token TEXT NOT NULL DEFAULT 'amber',
			sort_order INTEGER NOT NULL DEFAULT 0,
			is_system INTEGER NOT NULL DEFAULT 0,
			smart_rule_json TEXT NOT NULL DEFAULT '',
			is_encrypted INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_pinboards_sort ON pinboards (sort_order ASC, id ASC);`,

		`CREATE TABLE IF NOT EXISTS clip_items (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			content_type TEXT NOT NULL,
			title TEXT NOT NULL DEFAULT '',
			content_text TEXT NOT NULL DEFAULT '',
			rich_html TEXT NOT NULL DEFAULT '',
			content_hash TEXT NOT NULL,
			source_app TEXT NOT NULL DEFAULT '',
			source_bundle_id TEXT NOT NULL DEFAULT '',
			source_type TEXT NOT NULL DEFAULT 'system_copy',
			media_original_path TEXT NOT NULL DEFAULT '',
			media_thumb_path TEXT NOT NULL DEFAULT '',
			image_width INTEGER NOT NULL DEFAULT 0,
			image_height INTEGER NOT NULL DEFAULT 0,
			byte_size INTEGER NOT NULL DEFAULT 0,
			char_count INTEGER NOT NULL DEFAULT 0,
			ocr_text TEXT NOT NULL DEFAULT '',
			is_pinned INTEGER NOT NULL DEFAULT 0,
			pinboard_id INTEGER NULL REFERENCES pinboards(id) ON DELETE SET NULL,
			is_secret INTEGER NOT NULL DEFAULT 0,
			expires_at INTEGER NULL,
			deleted_at INTEGER NULL,
			created_at INTEGER NOT NULL,
			last_copied_at INTEGER NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_clip_items_timeline ON clip_items (deleted_at, is_pinned DESC, last_copied_at DESC, id DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_clip_items_last_copied ON clip_items (deleted_at, last_copied_at DESC, id DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_clip_items_fts_cover ON clip_items (deleted_at, id, is_pinned, last_copied_at);`,
		`CREATE INDEX IF NOT EXISTS idx_clip_items_hash ON clip_items (content_hash, deleted_at);`,
		`CREATE INDEX IF NOT EXISTS idx_clip_items_type ON clip_items (content_type, deleted_at);`,
		`CREATE INDEX IF NOT EXISTS idx_clip_items_pinboard ON clip_items (pinboard_id, deleted_at);`,
		`CREATE INDEX IF NOT EXISTS idx_clip_items_bundle ON clip_items (source_bundle_id, deleted_at);`,
		`CREATE INDEX IF NOT EXISTS idx_clip_items_expires ON clip_items (expires_at) WHERE expires_at IS NOT NULL;`,
		`CREATE INDEX IF NOT EXISTS idx_clip_items_source_app ON clip_items (source_app, source_bundle_id) WHERE deleted_at IS NULL;`,

		`CREATE TABLE IF NOT EXISTS app_settings (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL,
			updated_at INTEGER NOT NULL
		);`,

		/**
		 * clip_items_fts 以 clip_items.id 作为 rowid 同步维护预处理后的中英混合分词内容，
		 * 结合 unicode61 分词器支持中文单字/短语、英文前缀与代码标识符高效检索。
		 */
		`CREATE VIRTUAL TABLE IF NOT EXISTS clip_items_fts USING fts5(
			title,
			content_text,
			ocr_text,
			source_app,
			tokenize = 'unicode61 remove_diacritics 2'
		);`,
	}

	for _, stmt := range statements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("exec ddl: %w", err)
		}
	}

	return seedSystemPinboardsTx(ctx, tx, false)
}

/**
 * ensureSystemPinboards 校验 3 个内置系统分组是否完整存在，避免手工清理或旧库缺失默认分组。
 */
func ensureSystemPinboards(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("storage: begin system pinboard seed tx: %w", err)
	}
	if err := seedSystemPinboardsTx(ctx, tx, true); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: commit system pinboard seed tx: %w", err)
	}
	return nil
}

/**
 * seedSystemPinboardsTx 在事务内幂等写入 3 个系统预置分组。
 * @param withUUID 表结构已有同步列时为 true，此时写入由名称派生的标识，使各设备的系统分组互相对应。
 */
func seedSystemPinboardsTx(ctx context.Context, tx *sql.Tx, withUUID bool) error {
	now := time.Now().UTC().UnixNano()
	for _, seed := range defaultSystemPinboards {
		var count int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM pinboards WHERE is_system = 1 AND name = ?`,
			seed.name,
		).Scan(&count); err != nil {
			return fmt.Errorf("storage: query system pinboard %q: %w", seed.name, err)
		}
		if count > 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO pinboards (name, color_token, sort_order, is_system, smart_rule_json, is_encrypted, created_at, updated_at)
			 VALUES (?, ?, ?, 1, ?, 0, ?, ?)`,
			seed.name, seed.colorToken, seed.sortOrder, seed.smartRuleJSON, now, now,
		); err != nil {
			return fmt.Errorf("storage: insert system pinboard %q: %w", seed.name, err)
		}
		if !withUUID {
			continue
		}
		// 标识已被改过名的系统分组占用时保留触发器生成的随机标识，启动不能因此失败。
		uuid := systemPinboardUUID(seed.name)
		if _, err := tx.ExecContext(ctx, `
			UPDATE pinboards SET sync_uuid = ?
			WHERE id = (SELECT MIN(id) FROM pinboards WHERE is_system = 1 AND name = ?)
			  AND NOT EXISTS (SELECT 1 FROM pinboards WHERE sync_uuid = ?)
		`, uuid, seed.name, uuid); err != nil {
			return fmt.Errorf("storage: assign system pinboard uuid: %w", err)
		}
	}
	return nil
}
