package storage

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

const (
	/** SystemPinboardCommon 表示内置系统分组「常用片段」的名称。 */
	SystemPinboardCommon = "常用片段"
	/** SystemPinboardBookmarks 表示内置系统分组「网页书签」的名称。 */
	SystemPinboardBookmarks = "网页书签"
	/** SystemPinboardCodeColor 表示内置系统分组「代码与色值」的名称。 */
	SystemPinboardCodeColor = "代码与色值"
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
}

/**
 * RunMigrations 幂等执行全部尚未应用的数据库迁移脚本，并记录版本历史。
 */
func RunMigrations(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version INTEGER PRIMARY KEY,
			name TEXT NOT NULL,
			applied_at INTEGER NOT NULL
		);
	`); err != nil {
		return fmt.Errorf("storage: create schema_migrations table: %w", err)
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

	return seedSystemPinboardsTx(ctx, tx)
}

/**
 * ensureSystemPinboards 校验 3 个内置系统分组是否完整存在，避免手工清理或旧库缺失默认分组。
 */
func ensureSystemPinboards(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("storage: begin system pinboard seed tx: %w", err)
	}
	if err := seedSystemPinboardsTx(ctx, tx); err != nil {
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
 */
func seedSystemPinboardsTx(ctx context.Context, tx *sql.Tx) error {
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
	}
	return nil
}
