package storage

import (
	"context"
	"crypto/rand"
	"crypto/sha1"
	"database/sql"
	"fmt"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

const (
	/** syncStateDeviceID 为 sync_state 中保存本机设备标识的键。 */
	syncStateDeviceID = "device_id"
	/**
	 * syncStateApplying 存在时全部标脏触发器停用。它只在应用远端改动的事务内写入并在提交前删除，
	 * 崩溃时随事务回滚，不会让触发器长期失效。
	 */
	syncStateApplying = "applying_remote"

	/**
	 * syncStateCopiedPrefix 记录某条目曾经有过、随后被改小的最晚复制时间。远端时间可能超前，本机再次复制会把它改回当前时间，
	 * 而其他设备仍保留较晚的值，墓碑需要据此排在它之后。
	 */
	syncStateCopiedPrefix = "copied/"

	/** 以下片段供触发器与迁移共用。时间精确到毫秒，以纳秒保存，与其他时间列单位一致。 */
	sqlNowNano   = `CAST(ROUND(unixepoch('subsec') * 1000) AS INTEGER) * 1000000`
	sqlDeviceID  = `COALESCE((SELECT value FROM sync_state WHERE key = '` + syncStateDeviceID + `'), '')`
	sqlNotRemote = `NOT EXISTS (SELECT 1 FROM sync_state WHERE key = '` + syncStateApplying + `')`
	/** sqlRandomUUID 在 SQL 内生成随机的第 4 版 UUID。 */
	sqlRandomUUID = `lower(hex(randomblob(4)) || '-' || hex(randomblob(2)) || '-4' || substr(hex(randomblob(2)), 2) || '-' ||
		substr('89AB', 1 + (random() & 3), 1) || substr(hex(randomblob(2)), 2) || '-' || hex(randomblob(6)))`
)

/** pinboardNamespace 为系统分组确定性 UUID 的命名空间，一经发布不可更改，否则旧设备会出现重复的系统分组。 */
var pinboardNamespace = [16]byte{0x6f, 0x1c, 0x0a, 0x52, 0x3b, 0x7e, 0x4d, 0x0b, 0x9a, 0x55, 0x41, 0x6d, 0x62, 0x65, 0x72, 0x43}

/**
 * systemPinboardUUID 由分组名称派生第 5 版 UUID，让每台设备各自预置的系统分组互相对应。
 */
func systemPinboardUUID(name string) string {
	h := sha1.New()
	h.Write(pinboardNamespace[:])
	h.Write([]byte("system-pinboard:" + name))
	sum := h.Sum(nil)[:16]
	sum[6] = sum[6]&0x0f | 0x50
	sum[8] = sum[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", sum[:4], sum[4:6], sum[6:8], sum[8:10], sum[10:])
}

/**
 * newSyncUUID 生成随机的第 4 版 UUID，格式与 sqlRandomUUID 一致。
 */
func newSyncUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("storage: generate sync uuid: %w", err)
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}

/** maintenanceJournalDDL 见 ensureMaintenanceJournal。冲突副本的触发器会写入该表，因此迁移时也要保证它存在。 */
const maintenanceJournalDDL = `
	CREATE TABLE IF NOT EXISTS maintenance_journal (
		kind TEXT NOT NULL,
		key TEXT NOT NULL,
		created_at INTEGER NOT NULL,
		PRIMARY KEY (kind, key)
	) WITHOUT ROWID`

/**
 * clipSyncable 返回「该行可以离开本机」的条件：未删除、非敏感、非密文。
 */
func clipSyncable(row string) string {
	return fmt.Sprintf(`(%[1]s.deleted_at IS NULL AND %[1]s.is_secret = 0 AND %[1]s.is_encrypted = 0)`, row)
}

/**
 * changedColumns 生成「任一列的值真正发生变化」的条件，写回相同内容不产生同步流量。
 */
func changedColumns(columns []string) string {
	out := ""
	for i, c := range columns {
		if i > 0 {
			out += " OR "
		}
		out += "OLD." + c + " IS NOT NEW." + c
	}
	return "(" + out + ")"
}

func joinColumns(columns []string) string {
	out := ""
	for i, c := range columns {
		if i > 0 {
			out += ", "
		}
		out += c
	}
	return out
}

var (
	/**
	 * clipSyncColumns 为会同步到其他设备的条目列。媒体路径只在本机有意义，图片变化由 content_hash 体现，
	 * 因此迁移数据目录重写路径时不会把全部历史标脏。
	 */
	clipSyncColumns = []string{
		"content_type", "title", "content_text", "rich_html", "content_hash",
		"source_app", "source_bundle_id", "source_type", "context_app", "context_bundle_id",
		"image_width", "image_height", "byte_size", "char_count", "ocr_text", "is_pinned", "pinboard_id",
	}
	/** pinboardSyncColumns 为会同步到其他设备的分组列。 */
	pinboardSyncColumns = []string{
		"name", "color_token", "sort_order", "smart_rule_json", "smart_rule_version", "auto_apply_enabled",
	}
)

var (
	/** rowAfter 与 clipAfter 为「排在该记录已知全部事件之后」的时间表达式，用于给改动与墓碑定时间。 */
	rowAfter = `MAX(` + sqlNowNano + `, OLD.sync_updated_at + 1)`
	/**
	 * clipAfter 用于删除、移入私密与恢复，还要晚于本机已知的复制时间。复制时间可能来自时钟偏快的设备，
	 * 只取当前时间会让墓碑看起来早于那次复制，对端据此认为「删除之后又被复制过」而撤销删除，私密内容的明文就会继续传播。
	 */
	clipAfter = `MAX(` + sqlNowNano + `, OLD.sync_updated_at + 1, OLD.last_copied_at + 1, NEW.last_copied_at + 1,
		COALESCE((SELECT CAST(value AS INTEGER) FROM sync_state WHERE key = '` + syncStateCopiedPrefix + `' || OLD.sync_uuid), 0) + 1)`
)

/**
 * tombstoneSQL 生成写入墓碑的触发器语句，已有墓碑时只提高版本。
 * 经由触发器产生的墓碑都来自用户操作，因此同时清空 merged_into，不再当作标识合并处理。
 * @param at 删除时间表达式，见 rowAfter 与 clipAfter。
 */
func tombstoneSQL(entity domain.SyncEntity, at string) string {
	return fmt.Sprintf(`
		INSERT INTO sync_tombstones (entity, sync_uuid, sync_version, deleted_at, origin_device, sync_dirty)
		VALUES ('%s', OLD.sync_uuid, OLD.sync_version + 1, %s, %s, 1)
		ON CONFLICT (entity, sync_uuid) DO UPDATE SET
			sync_version = MAX(sync_version, excluded.sync_version),
			deleted_at = MAX(deleted_at + 1, excluded.deleted_at),
			origin_device = excluded.origin_device,
			merged_into = '',
			sync_dirty = 1;`, entity, at, sqlDeviceID)
}

/**
 * bumpSQL 生成递增版本的语句。更新时间取当前时间与旧值加一中的较大者，
 * 其他设备时钟偏快时，随后的本地改动仍能排在后面。
 * @param version 新版本号表达式。
 * @param at 更新时间表达式。
 * @param dirty 新的脏标记。
 */
func bumpSQL(table, version, at string, dirty domain.SyncDirty) string {
	return fmt.Sprintf(`
		UPDATE %s SET
			sync_version = %s,
			sync_updated_at = %s,
			sync_origin_device = %s,
			sync_dirty = %d
		WHERE id = NEW.id;`, table, version, at, sqlDeviceID, dirty)
}

/**
 * revokeTombstoneSQL 以高于墓碑的版本重新发布记录，并撤销墓碑。各设备先比较时间再比较版本，
 * 墓碑时间可能晚于当前时间，因此恢复的时间也必须排在墓碑之后。
 */
func revokeTombstoneSQL(table string, entity domain.SyncEntity, at string) string {
	tomb := fmt.Sprintf(`entity = '%s' AND sync_uuid = NEW.sync_uuid`, entity)
	return bumpSQL(table,
		`MAX(NEW.sync_version, COALESCE((SELECT sync_version FROM sync_tombstones WHERE `+tomb+`), 0)) + 1`,
		`MAX(`+at+`, COALESCE((SELECT deleted_at FROM sync_tombstones WHERE `+tomb+`), 0) + 1)`,
		domain.SyncDirtyContent,
	) + `
		DELETE FROM sync_tombstones WHERE ` + tomb + `;`
}

/**
 * syncTriggers 返回全部同步触发器。把标脏放在数据库里，是因为写入 clip_items 的路径分散在多个仓储与外键级联中，
 * 由业务代码逐处标记必然遗漏。
 *
 * 保留策略清理与敏感凭证到期使用 DELETE，这里刻意没有对应的墓碑触发器：它们只代表本机不再保留，
 * 一台设备的保留时长不应清掉另一台的历史。用户主动删除总会先经过 deleted_at。
 */
func syncTriggers() []string {
	trigger := func(name, event, when, body string) string {
		return fmt.Sprintf("CREATE TRIGGER IF NOT EXISTS %s\n%s\nWHEN %s\nBEGIN%s\nEND;", name, event, when, body)
	}
	oldOK, newOK := clipSyncable("OLD"), clipSyncable("NEW")
	// 内容摘要相同的副本同样是该条目的明文，一并清除。
	dropConflicts := `
		DELETE FROM sync_conflicts
		WHERE sync_uuid = OLD.sync_uuid OR (OLD.content_hash != '' AND content_hash = OLD.content_hash);`

	return []string{
		// 远端写入总会带上自己的 UUID，缺少 UUID 即为本地新增。
		trigger("trg_sync_clip_insert", `AFTER INSERT ON clip_items`, `NEW.sync_uuid = ''`, fmt.Sprintf(`
			UPDATE clip_items SET
				sync_uuid = %s,
				sync_version = %s,
				sync_updated_at = %s,
				sync_origin_device = %s,
				sync_dirty = %s
			WHERE id = NEW.id;`, sqlRandomUUID, newOK, sqlNowNano, sqlDeviceID, newOK)),
		trigger("trg_sync_clip_edit",
			`AFTER UPDATE OF `+joinColumns(clipSyncColumns)+` ON clip_items`,
			oldOK+` AND `+newOK+` AND `+changedColumns(clipSyncColumns)+` AND `+sqlNotRemote,
			bumpSQL("clip_items", "NEW.sync_version + 1", rowAfter, domain.SyncDirtyContent)),
		// 重复复制只记录一次轻量标记，直到下次同步清除之前不再写入。
		trigger("trg_sync_clip_touch", `AFTER UPDATE OF last_copied_at ON clip_items`,
			newOK+` AND NEW.sync_dirty = 0 AND OLD.last_copied_at IS NOT NEW.last_copied_at AND `+sqlNotRemote,
			fmt.Sprintf(`
			UPDATE clip_items SET sync_dirty = %d WHERE id = NEW.id AND sync_dirty = 0;`, domain.SyncDirtyTouch)),
		trigger("trg_sync_clip_rewind", `AFTER UPDATE OF last_copied_at ON clip_items`,
			newOK+` AND NEW.last_copied_at < OLD.last_copied_at AND NEW.sync_uuid != ''`, fmt.Sprintf(`
			INSERT INTO sync_state (key, value, updated_at) VALUES ('%s' || NEW.sync_uuid, OLD.last_copied_at, %s)
			ON CONFLICT (key) DO UPDATE SET value = MAX(CAST(value AS INTEGER), CAST(excluded.value AS INTEGER));`,
				syncStateCopiedPrefix, sqlNowNano)),
		// 移入回收站、标记为敏感、转为密文：三者都意味着其他设备上的副本应当进入删除流程。
		trigger("trg_sync_clip_hide", `AFTER UPDATE OF deleted_at, is_secret, is_encrypted ON clip_items`,
			oldOK+` AND NOT `+newOK+` AND `+sqlNotRemote,
			tombstoneSQL(domain.SyncEntityClip, clipAfter)+bumpSQL("clip_items", "NEW.sync_version + 1", clipAfter, domain.SyncClean)),
		trigger("trg_sync_clip_show", `AFTER UPDATE OF deleted_at, is_secret, is_encrypted ON clip_items`,
			`NOT `+oldOK+` AND `+newOK+` AND `+sqlNotRemote,
			revokeTombstoneSQL("clip_items", domain.SyncEntityClip, clipAfter)),

		// 系统分组每台设备都会自行预置，以零版本起步，避免新设备的默认值覆盖其他设备上的修改。
		trigger("trg_sync_pinboard_insert", `AFTER INSERT ON pinboards`, `NEW.sync_uuid = ''`, fmt.Sprintf(`
			UPDATE pinboards SET
				sync_uuid = %s,
				sync_version = (NEW.is_system = 0 AND NEW.is_encrypted = 0),
				sync_updated_at = CASE NEW.is_system WHEN 0 THEN %s ELSE 0 END,
				sync_origin_device = %s,
				sync_dirty = (NEW.is_system = 0 AND NEW.is_encrypted = 0)
			WHERE id = NEW.id;`, sqlRandomUUID, sqlNowNano, sqlDeviceID)),
		trigger("trg_sync_pinboard_edit",
			`AFTER UPDATE OF `+joinColumns(pinboardSyncColumns)+` ON pinboards`,
			`OLD.is_encrypted = 0 AND NEW.is_encrypted = 0 AND `+changedColumns(pinboardSyncColumns)+` AND `+sqlNotRemote,
			bumpSQL("pinboards", "NEW.sync_version + 1", rowAfter, domain.SyncDirtyContent)),
		// 私密分组只属于本机。系统分组在其他设备上不可删除，因此只停止同步，不写墓碑。
		trigger("trg_sync_pinboard_hide", `AFTER UPDATE OF is_encrypted ON pinboards`,
			`OLD.is_encrypted = 0 AND NEW.is_encrypted != 0 AND OLD.is_system = 0 AND `+sqlNotRemote,
			tombstoneSQL(domain.SyncEntityPinboard, rowAfter)+bumpSQL("pinboards", "NEW.sync_version + 1", rowAfter, domain.SyncClean)),
		trigger("trg_sync_pinboard_hide_system", `AFTER UPDATE OF is_encrypted ON pinboards`,
			`NEW.is_encrypted != 0 AND NEW.is_system != 0`, `
			UPDATE pinboards SET sync_dirty = 0 WHERE id = NEW.id;`),
		trigger("trg_sync_pinboard_show", `AFTER UPDATE OF is_encrypted ON pinboards`,
			`OLD.is_encrypted != 0 AND NEW.is_encrypted = 0 AND `+sqlNotRemote,
			revokeTombstoneSQL("pinboards", domain.SyncEntityPinboard, rowAfter)),
		trigger("trg_sync_pinboard_delete", `AFTER DELETE ON pinboards`,
			`OLD.is_encrypted = 0 AND OLD.is_system = 0 AND `+sqlNotRemote,
			tombstoneSQL(domain.SyncEntityPinboard, rowAfter)),

		// 冲突副本是明文，以下清理不受抑制标志影响。
		trigger("trg_sync_conflict_sealed", `AFTER UPDATE OF is_secret, is_encrypted ON clip_items`,
			`(OLD.is_secret = 0 AND NEW.is_secret != 0) OR (OLD.is_encrypted = 0 AND NEW.is_encrypted != 0)`, dropConflicts),
		trigger("trg_sync_conflict_deleted", `AFTER DELETE ON clip_items`, `1`, dropConflicts),
		// 副本可能是某张图片的唯一引用，随行登记后由残留清理统一删除文件。
		trigger("trg_sync_conflict_media", `AFTER DELETE ON sync_conflicts`,
			`OLD.media_original_path != '' OR OLD.media_thumb_path != ''`, fmt.Sprintf(`
			INSERT OR IGNORE INTO maintenance_journal (kind, key, created_at)
			SELECT '%[1]s', path, %[2]s FROM (SELECT OLD.media_original_path AS path UNION SELECT OLD.media_thumb_path)
			WHERE path != '';`, journalKindMedia, sqlNowNano)),
	}
}

/**
 * migrateV4ContextIndexAndSyncState 增补同步元数据与上下文应用列，创建墓碑、设备、冲突与状态表，
 * 以及持久化的恢复密钥消费记录。已有行在同一事务内取得 UUID 并标记为待同步，触发器最后创建，回填不会触发它们。
 */
func migrateV4ContextIndexAndSyncState(ctx context.Context, tx *sql.Tx) error {
	// sync_dirty 只表示相对 WebDAV 同步空间的待上传程度。局域网每次按清单对比，没有待上传状态，
	// 经它收到的改动写入时同样记为待上传，见 SyncRepository.ApplyRemoteVia。
	// merged_into 为合并相同内容时保留下来的标识，为空表示用户主动删除或移入私密。
	var statements []string
	for _, table := range []string{"clip_items", "pinboards"} {
		statements = append(statements,
			`ALTER TABLE `+table+` ADD COLUMN sync_uuid TEXT NOT NULL DEFAULT '';`,
			`ALTER TABLE `+table+` ADD COLUMN sync_version INTEGER NOT NULL DEFAULT 0;`,
			`ALTER TABLE `+table+` ADD COLUMN sync_updated_at INTEGER NOT NULL DEFAULT 0;`,
			`ALTER TABLE `+table+` ADD COLUMN sync_origin_device TEXT NOT NULL DEFAULT '';`,
			`ALTER TABLE `+table+` ADD COLUMN sync_dirty INTEGER NOT NULL DEFAULT 0;`,
		)
	}
	statements = append(statements,
		`ALTER TABLE clip_items ADD COLUMN context_app TEXT NOT NULL DEFAULT '';`,
		`ALTER TABLE clip_items ADD COLUMN context_bundle_id TEXT NOT NULL DEFAULT '';`,

		maintenanceJournalDDL,

		`CREATE TABLE sync_state (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL,
			updated_at INTEGER NOT NULL
		) WITHOUT ROWID;`,
		`INSERT INTO sync_state (key, value, updated_at) VALUES ('`+syncStateDeviceID+`', `+sqlRandomUUID+`, `+sqlNowNano+`);`,

		`CREATE TABLE sync_tombstones (
			entity TEXT NOT NULL,
			sync_uuid TEXT NOT NULL,
			sync_version INTEGER NOT NULL,
			deleted_at INTEGER NOT NULL,
			origin_device TEXT NOT NULL DEFAULT '',
			merged_into TEXT NOT NULL DEFAULT '',
			sync_dirty INTEGER NOT NULL DEFAULT 1,
			PRIMARY KEY (entity, sync_uuid)
		) WITHOUT ROWID;`,
		`CREATE INDEX idx_sync_tombstones_dirty ON sync_tombstones (deleted_at) WHERE sync_dirty != 0;`,

		`CREATE TABLE sync_peers (
			device_id TEXT PRIMARY KEY,
			name TEXT NOT NULL DEFAULT '',
			transport TEXT NOT NULL DEFAULT 'none',
			address TEXT NOT NULL DEFAULT '',
			cert_fingerprint TEXT NOT NULL DEFAULT '',
			sync_cursor TEXT NOT NULL DEFAULT '',
			paired_at INTEGER NOT NULL,
			last_seen_at INTEGER NULL,
			last_synced_at INTEGER NULL
		) WITHOUT ROWID;`,

		`CREATE TABLE sync_conflicts (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			sync_uuid TEXT NOT NULL,
			sync_version INTEGER NOT NULL DEFAULT 0,
			sync_updated_at INTEGER NOT NULL DEFAULT 0,
			origin_device TEXT NOT NULL DEFAULT '',
			content_type TEXT NOT NULL,
			title TEXT NOT NULL DEFAULT '',
			content_text TEXT NOT NULL DEFAULT '',
			rich_html TEXT NOT NULL DEFAULT '',
			ocr_text TEXT NOT NULL DEFAULT '',
			content_hash TEXT NOT NULL,
			source_app TEXT NOT NULL DEFAULT '',
			source_bundle_id TEXT NOT NULL DEFAULT '',
			media_original_path TEXT NOT NULL DEFAULT '',
			media_thumb_path TEXT NOT NULL DEFAULT '',
			image_width INTEGER NOT NULL DEFAULT 0,
			image_height INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL
		);`,
		`CREATE INDEX idx_sync_conflicts_uuid ON sync_conflicts (sync_uuid);`,
		`CREATE INDEX idx_sync_conflicts_hash ON sync_conflicts (content_hash);`,

		`CREATE TABLE vault_consumed_recovery_keys (
			vault_id INTEGER NOT NULL REFERENCES encrypted_vaults(id) ON DELETE CASCADE,
			key_hash BLOB NOT NULL,
			consumed_at INTEGER NOT NULL,
			PRIMARY KEY (vault_id, key_hash)
		) WITHOUT ROWID;`,
		// 旧库中已标记用掉但尚未轮换的恢复密钥同样属于已消费。
		`INSERT INTO vault_consumed_recovery_keys (vault_id, key_hash, consumed_at)
			SELECT id, recovery_key_hash, recovery_used_at FROM encrypted_vaults WHERE recovery_used_at IS NOT NULL;`,

		// 更新时间取最近复制时间，首次同步时以真实使用先后决定取舍，与迁移执行的时刻无关。
		`UPDATE clip_items SET
			sync_uuid = `+sqlRandomUUID+`,
			sync_version = 1,
			sync_updated_at = last_copied_at,
			sync_origin_device = `+sqlDeviceID+`,
			sync_dirty = `+clipSyncable("clip_items")+`,
			context_app = CASE WHEN is_secret = 0 AND is_encrypted = 0 AND source_app != '`+domain.SelfAppName+`' THEN source_app ELSE '' END,
			context_bundle_id = CASE WHEN is_secret = 0 AND is_encrypted = 0 AND source_app != '`+domain.SelfAppName+`' THEN source_bundle_id ELSE '' END;`,
		`UPDATE pinboards SET
			sync_uuid = `+sqlRandomUUID+`,
			sync_version = (is_system = 0),
			sync_updated_at = CASE is_system WHEN 0 THEN updated_at ELSE 0 END,
			sync_origin_device = `+sqlDeviceID+`,
			sync_dirty = (is_system = 0 AND is_encrypted = 0);`,
	)
	for _, stmt := range statements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("exec v4 ddl: %w", err)
		}
	}

	for _, seed := range defaultSystemPinboards {
		// 旧库可能存在同名的系统分组，只有最早的一个取得确定性标识。
		if _, err := tx.ExecContext(ctx,
			`UPDATE pinboards SET sync_uuid = ? WHERE id = (SELECT MIN(id) FROM pinboards WHERE is_system = 1 AND name = ?)`,
			systemPinboardUUID(seed.name), seed.name,
		); err != nil {
			return fmt.Errorf("assign system pinboard uuid: %w", err)
		}
	}

	statements = []string{
		`CREATE UNIQUE INDEX idx_clip_items_sync_uuid ON clip_items (sync_uuid) WHERE sync_uuid != '';`,
		`CREATE UNIQUE INDEX idx_pinboards_sync_uuid ON pinboards (sync_uuid) WHERE sync_uuid != '';`,
		`CREATE INDEX idx_clip_items_sync_dirty ON clip_items (id) WHERE sync_dirty != 0;`,
		`CREATE INDEX idx_clip_items_context_bundle ON clip_items (context_bundle_id, created_at)
			WHERE deleted_at IS NULL AND is_secret = 0 AND is_encrypted = 0;`,
		`CREATE INDEX idx_clip_items_context_app ON clip_items (context_app, created_at)
			WHERE deleted_at IS NULL AND is_secret = 0 AND is_encrypted = 0;`,
	}
	for _, stmt := range append(statements, syncTriggers()...) {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("exec v4 index or trigger: %w", err)
		}
	}
	return nil
}

/**
 * migrateV5StorageMigrationAudit 创建数据目录迁移的审计表。
 */
func migrateV5StorageMigrationAudit(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `
		CREATE TABLE storage_migrations_log (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			source_dir TEXT NOT NULL,
			target_dir TEXT NOT NULL,
			phase TEXT NOT NULL DEFAULT '',
			file_count INTEGER NOT NULL DEFAULT 0,
			total_bytes INTEGER NOT NULL DEFAULT 0,
			result TEXT NOT NULL,
			error TEXT NOT NULL DEFAULT '',
			started_at INTEGER NOT NULL,
			finished_at INTEGER NULL
		);`,
	); err != nil {
		return fmt.Errorf("exec v5 ddl: %w", err)
	}
	return nil
}
