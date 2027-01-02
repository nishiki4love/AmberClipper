package storage

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/** rowRef 以主键和创建时间共同指认一条历史，用于没有同步标识的旧版本备份。创建时间精确到纳秒，分叉的库不会同时撞上两者。 */
type rowRef struct {
	id      int64
	created int64
}

/**
 * scrubTargets 描述需要从某份历史副本中移除的内容。任意一项命中即视为同一条目。
 */
type scrubTargets struct {
	/** hashes 为明文去重哈希与明文图片文件名中的哈希。 */
	hashes map[string]struct{}
	/** macs 为补做清理时使用的哈希摘要，以 macKey 计算，见 retired_pending。 */
	macs   map[string]struct{}
	macKey []byte
	/** uuids 与 rows 指认当前已经是密文的条目。旧版本的正文可能与移入时不同，只靠哈希找不到。 */
	uuids map[string]struct{}
	rows  map[rowRef]struct{}
	/** ids 只用于资料库自己的升级备份，那里的主键一定属于同一份库。旧目录绝不使用。 */
	ids map[int64]struct{}
}

func (t scrubTargets) hasHash(hash string) bool {
	if hash == "" {
		return false
	}
	if _, ok := t.hashes[hash]; ok {
		return true
	}
	if len(t.macs) == 0 {
		return false
	}
	_, ok := t.macs[hex.EncodeToString(keyedDigest(t.macKey, "hash", hash))]
	return ok
}

/**
 * hasNew 判断是否有新近移入私密分组的内容。uuids 总是包含全部密文行，其中多数在旧目录产生之前就已经加密，不能作为依据。
 */
func (t scrubTargets) hasNew() bool {
	return len(t.hashes)+len(t.macs) > 0
}

/**
 * keyedDigest 以随机密钥计算摘要，domain 区分用途，防止不同用途的值互相比对。
 */
func keyedDigest(key []byte, domain, value string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(domain))
	h.Write([]byte{0})
	h.Write([]byte(value))
	return h.Sum(nil)[:16]
}

/**
 * mediaStems 返回路径中由应用按内容哈希命名的文件名主干，原图与缩略图共用同一个。
 */
func mediaStems(paths ...string) []string {
	var out []string
	for _, p := range paths {
		if name := filepath.Base(p); managedMediaName.MatchString(name) {
			out = append(out, name[:64])
		}
	}
	return uniquePaths(out)
}

/**
 * scrubTargets 由待清理登记与当前全部密文行得出清理目标。
 */
func (j *residueJanitor) scrubTargets(ctx context.Context, hashes []string) (scrubTargets, error) {
	t := scrubTargets{
		hashes: make(map[string]struct{}, len(hashes)), uuids: make(map[string]struct{}),
		rows: make(map[rowRef]struct{}), ids: make(map[int64]struct{}),
	}
	for _, h := range hashes {
		if h != journalRebuildKey {
			t.hashes[h] = struct{}{}
		}
	}
	rows, err := j.db.QueryContext(ctx, `SELECT id, created_at, sync_uuid FROM clip_items WHERE is_encrypted = 1`)
	if err != nil {
		return t, fmt.Errorf("storage: list encrypted rows: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var ref rowRef
		var uuid string
		if err := rows.Scan(&ref.id, &ref.created, &uuid); err != nil {
			return t, fmt.Errorf("storage: scan encrypted rows: %w", err)
		}
		t.ids[ref.id], t.rows[ref] = struct{}{}, struct{}{}
		if uuid != "" {
			t.uuids[uuid] = struct{}{}
		}
	}
	return t, rows.Err()
}

/**
 * scrubMatch 为一份副本中命中的行，以及它们引用的图片。
 */
type scrubMatch struct {
	clips, queue, conflicts []int64
	media                   map[string]struct{}
	/** staleJournal 表示副本自己还有没做完的清理登记，需要重写文件才能清除。 */
	staleJournal bool
}

func (m scrubMatch) needed() bool {
	return m.staleJournal || len(m.clips)+len(m.queue)+len(m.conflicts) > 0
}

/**
 * matchRows 在副本中查找需要移除的行。备份可能来自任何旧版本，缺少的表与列按不存在处理。
 * 队列与冲突副本只挑出同一条目或同一内容的行，其余是用户尚未处理的数据，必须保留。
 */
func matchRows(ctx context.Context, db *sql.DB, t scrubTargets) (scrubMatch, error) {
	m := scrubMatch{media: make(map[string]struct{})}
	columns, err := queryStrings(ctx, db, `SELECT name FROM pragma_table_info('clip_items')`)
	if err != nil {
		return m, err
	}
	if len(columns) == 0 {
		return m, nil
	}
	has := make(map[string]bool, len(columns))
	for _, name := range columns {
		has[name] = true
	}
	column := func(name, fallback string) string {
		if has[name] {
			return name
		}
		return fallback
	}

	matched := make(map[int64]struct{})
	uuids := make(map[string]struct{})
	rows, err := db.QueryContext(ctx, fmt.Sprintf(`
		SELECT id, content_hash, is_secret, created_at, %s, media_original_path, media_thumb_path FROM clip_items WHERE %s = 0`,
		column("sync_uuid", "''"), column("is_encrypted", "0")))
	if err != nil {
		return m, err
	}
	for rows.Next() {
		var ref rowRef
		var secret int
		var hash, uuid, original, thumb string
		if err := rows.Scan(&ref.id, &hash, &secret, &ref.created, &uuid, &original, &thumb); err != nil {
			_ = rows.Close()
			return m, err
		}
		_, sameID := t.ids[ref.id]
		_, sameUUID := t.uuids[uuid]
		sameRow := false
		if uuid == "" {
			_, sameRow = t.rows[ref]
		}
		// 敏感凭证本应按时销毁，任何副本里都不保留。
		if secret == 0 && !sameID && !sameRow && !(uuid != "" && sameUUID) && !t.hasHash(hash) {
			continue
		}
		matched[ref.id] = struct{}{}
		m.clips = append(m.clips, ref.id)
		m.media[original], m.media[thumb] = struct{}{}, struct{}{}
		if uuid != "" {
			uuids[uuid] = struct{}{}
		}
	}
	if err := finishRows(rows); err != nil {
		return m, err
	}

	if ok, err := tableExists(ctx, db, "maintenance_journal"); err != nil {
		return m, err
	} else if ok {
		pending, err := listJournal(ctx, db, journalKindSealed)
		if err != nil {
			return m, err
		}
		m.staleJournal = len(pending) > 0
	}
	if err := m.matchQueue(ctx, db, t, matched); err != nil {
		return m, err
	}
	return m, m.matchConflicts(ctx, db, t, uuids)
}

func finishRows(rows *sql.Rows) error {
	err := rows.Err()
	if closeErr := rows.Close(); err == nil {
		err = closeErr
	}
	return err
}

/**
 * matchQueue 找出由命中条目加入队列的行，以及没有关联条目但内容相同的行。
 */
func (m *scrubMatch) matchQueue(ctx context.Context, db *sql.DB, t scrubTargets, matched map[int64]struct{}) error {
	if ok, err := tableExists(ctx, db, "paste_queue_items"); err != nil || !ok {
		return err
	}
	var queued int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM paste_queue_items`).Scan(&queued); err != nil || queued == 0 {
		return err
	}
	bodies := make(map[string]struct{})
	for _, chunk := range chunkInt64s(m.clips, sqliteBatchChunkSize) {
		marks := makePlaceholders(len(chunk))
		args := int64SliceToArgs(chunk)
		found, err := queryStrings(ctx, db, fmt.Sprintf(`
			SELECT content_text FROM clip_items WHERE id IN (%[1]s) UNION SELECT rich_html FROM clip_items WHERE id IN (%[1]s)
			UNION SELECT ocr_text FROM clip_items WHERE id IN (%[1]s)`, marks), append(append(append([]any{}, args...), args...), args...)...)
		if err != nil {
			return err
		}
		for _, body := range found {
			bodies[body] = struct{}{}
		}
	}
	delete(bodies, "")

	rows, err := db.QueryContext(ctx, `SELECT id, COALESCE(clip_item_id, 0), payload_type, content_text, rich_html, media_path FROM paste_queue_items`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id, clip int64
		var kind, text, html, media string
		if err := rows.Scan(&id, &clip, &kind, &text, &html, &media); err != nil {
			_ = rows.Close()
			return err
		}
		_, linked := matched[clip]
		_, sameText := bodies[text]
		_, sameHTML := bodies[html]
		hit := linked || sameText || sameHTML
		if !hit && text != "" {
			hit = t.hasHash(domain.ComputeContentHash(domain.ContentType(kind), text, html, nil, strings.Split(text, "\n")))
		}
		for _, stem := range mediaStems(media) {
			hit = hit || t.hasHash(stem)
		}
		if hit {
			m.queue = append(m.queue, id)
			m.media[media] = struct{}{}
		}
	}
	return finishRows(rows)
}

/**
 * matchConflicts 找出命中条目的同步冲突副本。条目本身删除后副本仍可能单独留下，因此也按哈希查找。
 */
func (m *scrubMatch) matchConflicts(ctx context.Context, db *sql.DB, t scrubTargets, uuids map[string]struct{}) error {
	if ok, err := tableExists(ctx, db, "sync_conflicts"); err != nil || !ok {
		return err
	}
	rows, err := db.QueryContext(ctx, `SELECT id, sync_uuid, content_hash, media_original_path, media_thumb_path FROM sync_conflicts`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id int64
		var uuid, hash, original, thumb string
		if err := rows.Scan(&id, &uuid, &hash, &original, &thumb); err != nil {
			_ = rows.Close()
			return err
		}
		_, local := uuids[uuid]
		_, sealed := t.uuids[uuid]
		if (local || sealed) && uuid != "" || t.hasHash(hash) {
			m.conflicts = append(m.conflicts, id)
			m.media[original], m.media[thumb] = struct{}{}, struct{}{}
		}
	}
	return finishRows(rows)
}

/**
 * scrubRows 删除命中的行、重建全文索引并重写文件。副本自己的清理登记到此已经完成，一并清除。
 */
func scrubRows(ctx context.Context, db *sql.DB, m scrubMatch) error {
	tables, err := queryStrings(ctx, db, `SELECT name FROM sqlite_master WHERE type = 'table'`)
	if err != nil {
		return err
	}
	has := make(map[string]bool, len(tables))
	for _, name := range tables {
		has[name] = true
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, del := range []struct {
		table, column string
		ids           []int64
	}{
		{"paste_queue_items", "id", m.queue}, {"sync_conflicts", "id", m.conflicts},
		{"clip_items_fts", "rowid", m.clips}, {"clip_items", "id", m.clips},
	} {
		if !has[del.table] {
			continue
		}
		for _, chunk := range chunkInt64s(del.ids, sqliteBatchChunkSize) {
			if _, err := tx.ExecContext(ctx, fmt.Sprintf(`DELETE FROM %s WHERE %s IN (%s)`, del.table, del.column, makePlaceholders(len(chunk))),
				int64SliceToArgs(chunk)...); err != nil {
				return err
			}
		}
	}
	if has["clip_items_fts"] {
		if _, err := tx.ExecContext(ctx, `INSERT INTO clip_items_fts (clip_items_fts) VALUES ('rebuild')`); err != nil {
			return err
		}
	}
	if has["maintenance_journal"] {
		if _, err := tx.ExecContext(ctx, `DELETE FROM maintenance_journal WHERE kind IN (?, ?)`, journalKindSealed, journalKindMedia); err != nil {
			return err
		}
	}
	if has["retired_pending"] {
		// 更早的旧目录由当前资料库继续负责，这里的待办已经随迁移带走。
		if _, err := tx.ExecContext(ctx, `DELETE FROM retired_pending`); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `VACUUM`)
	return err
}
