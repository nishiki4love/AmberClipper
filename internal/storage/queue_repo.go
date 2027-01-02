package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

var _ domain.PasteQueueRepository = (*PasteQueueRepository)(nil)

/**
 * PasteQueueRepository 基于 SQLite paste_queue_items 表实现 domain.PasteQueueRepository，
 * 保障顺序粘贴队列支持重启持久恢复、拖拽排序、单条移除、撤销出队与一键清空。
 */
type PasteQueueRepository struct {
	db    *sql.DB
	nowFn func() time.Time

	/** media 用于把已切走目录中的图片路径换成当前目录，可为空。 */
	media *MediaStore
}

/**
 * NewPasteQueueRepository 创建绑定 SQLite 连接的顺序粘贴队列仓储实例。
 * @param db 底层 SQLite 数据库连接。
 * @returns 初始化完成的 PasteQueueRepository 指针。
 */
func NewPasteQueueRepository(db *sql.DB) *PasteQueueRepository {
	return &PasteQueueRepository{
		db:    db,
		nowFn: time.Now,
	}
}

/** pasteQueueColumns 为读取队列条目的列，顺序与 scanPasteQueueItem 一致。来源类型取自原记录，原记录已删除时为空。 */
const pasteQueueColumns = `id, clip_item_id, payload_type, title, content_text, rich_html, media_path, sort_order, status, dequeued_at, created_at,
		COALESCE((SELECT c.source_type FROM clip_items c WHERE c.id = clip_item_id), '')`

/**
 * ListPending 按 SortOrder 升序、主键升序返回全部待出队条目。
 */
func (r *PasteQueueRepository) ListPending(ctx context.Context) ([]domain.PasteQueueItem, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT `+pasteQueueColumns+`
		FROM paste_queue_items
		WHERE status = ?
		ORDER BY sort_order ASC, id ASC
	`, string(domain.PasteQueueStatusPending))
	if err != nil {
		return nil, fmt.Errorf("storage: list pending paste queue items: %w", err)
	}
	defer rows.Close()

	items := make([]domain.PasteQueueItem, 0, 16)
	for rows.Next() {
		item, scanErr := scanPasteQueueItem(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("storage: scan paste queue item: %w", scanErr)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: iterate paste queue items: %w", err)
	}
	return items, nil
}

/**
 * Enqueue 在单个事务内按顺序批量追加新的待出队条目，并回填每个条目的主键 ID、SortOrder 与状态。
 */
func (r *PasteQueueRepository) Enqueue(ctx context.Context, items []domain.PasteQueueItem) error {
	if len(items) == 0 {
		return nil
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("storage: begin enqueue tx: %w", err)
	}

	var maxOrder int
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(sort_order), 0) FROM paste_queue_items WHERE status = ?`,
		string(domain.PasteQueueStatusPending),
	).Scan(&maxOrder); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("storage: query max queue sort_order: %w", err)
	}

	now := r.nowFn().UTC()
	for i := range items {
		item := &items[i]
		if !item.PayloadType.Valid() {
			item.PayloadType = domain.ContentTypeText
		}
		if item.CreatedAt.IsZero() {
			item.CreatedAt = now
		}
		// 队列表保存明文，引用密文行的条目入队会把私密内容重新写回磁盘。
		if item.ClipItemID != nil {
			encrypted, _, lookupErr := clipEncryptionStateTx(ctx, tx, *item.ClipItemID)
			if lookupErr != nil && !errors.Is(lookupErr, domain.ErrNotFound) {
				_ = tx.Rollback()
				return lookupErr
			}
			if encrypted {
				_ = tx.Rollback()
				return domain.ErrEncryptedItemImmutable
			}
		}
		r.media.adopt(&item.MediaPath)
		maxOrder++
		item.SortOrder = maxOrder
		item.Status = domain.PasteQueueStatusPending
		item.DequeuedAt = nil

		res, execErr := tx.ExecContext(ctx, `
			INSERT INTO paste_queue_items (
				clip_item_id, payload_type, title, content_text, rich_html,
				media_path, sort_order, status, dequeued_at, created_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULL, ?)
		`,
			nullableInt64(item.ClipItemID),
			string(item.PayloadType),
			item.Title,
			item.ContentText,
			item.RichHTML,
			item.MediaPath,
			item.SortOrder,
			string(item.Status),
			item.CreatedAt.UTC().UnixNano(),
		)
		if execErr != nil {
			_ = tx.Rollback()
			return fmt.Errorf("storage: insert paste queue item: %w", execErr)
		}
		id, idErr := res.LastInsertId()
		if idErr != nil {
			_ = tx.Rollback()
			return fmt.Errorf("storage: paste queue last insert id: %w", idErr)
		}
		item.ID = id
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: commit enqueue tx: %w", err)
	}
	return nil
}

/**
 * Remove 按主键从队列中删除单条记录；若不存在返回 domain.ErrNotFound。
 */
func (r *PasteQueueRepository) Remove(ctx context.Context, id int64) error {
	if id <= 0 {
		return domain.ErrNotFound
	}
	res, err := r.db.ExecContext(ctx, `DELETE FROM paste_queue_items WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("storage: remove paste queue item %d: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

/**
 * Reorder 在单事务内按 orderedIDs 的顺序重写全部待出队条目的连续 SortOrder。
 * 未出现在 orderedIDs 中的其余待出队条目按原相对顺序顺延排在末尾，确保拖拽排序不丢项。
 */
func (r *PasteQueueRepository) Reorder(ctx context.Context, orderedIDs []int64) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("storage: begin reorder queue tx: %w", err)
	}

	rows, err := tx.QueryContext(ctx,
		`SELECT id FROM paste_queue_items WHERE status = ? ORDER BY sort_order ASC, id ASC`,
		string(domain.PasteQueueStatusPending),
	)
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("storage: list pending ids for reorder: %w", err)
	}
	existing := make([]int64, 0, len(orderedIDs))
	existingSet := make(map[int64]struct{}, len(orderedIDs))
	for rows.Next() {
		var id int64
		if scanErr := rows.Scan(&id); scanErr != nil {
			rows.Close()
			_ = tx.Rollback()
			return fmt.Errorf("storage: scan pending id for reorder: %w", scanErr)
		}
		existing = append(existing, id)
		existingSet[id] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		_ = tx.Rollback()
		return err
	}
	rows.Close()

	if len(existing) == 0 {
		_ = tx.Rollback()
		return nil
	}

	finalOrder := make([]int64, 0, len(existing))
	placed := make(map[int64]struct{}, len(existing))
	for _, id := range orderedIDs {
		if _, ok := existingSet[id]; !ok {
			continue
		}
		if _, dup := placed[id]; dup {
			continue
		}
		placed[id] = struct{}{}
		finalOrder = append(finalOrder, id)
	}
	for _, id := range existing {
		if _, ok := placed[id]; ok {
			continue
		}
		finalOrder = append(finalOrder, id)
	}

	for idx, id := range finalOrder {
		if _, err := tx.ExecContext(ctx,
			`UPDATE paste_queue_items SET sort_order = ? WHERE id = ?`,
			idx+1, id,
		); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("storage: update queue sort_order for %d: %w", id, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: commit reorder queue tx: %w", err)
	}
	return nil
}

/**
 * MarkDequeued 将指定待出队条目标记为已出队并记录出队时间戳，支持后续撤销出队。
 */
func (r *PasteQueueRepository) MarkDequeued(ctx context.Context, id int64, dequeuedAt time.Time) error {
	if id <= 0 {
		return domain.ErrNotFound
	}
	if dequeuedAt.IsZero() {
		dequeuedAt = r.nowFn().UTC()
	}
	res, err := r.db.ExecContext(ctx, `
		UPDATE paste_queue_items
		SET status = ?, dequeued_at = ?
		WHERE id = ? AND status = ?
	`,
		string(domain.PasteQueueStatusDequeued),
		dequeuedAt.UTC().UnixNano(),
		id,
		string(domain.PasteQueueStatusPending),
	)
	if err != nil {
		return fmt.Errorf("storage: mark queue item %d dequeued: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

/**
 * RestoreLastDequeued 在事务内查找最近一次已出队的记录，将其恢复为待出队并置回队头位置。
 * 若没有可撤销的已出队记录，返回 domain.ErrNotFound。
 */
func (r *PasteQueueRepository) RestoreLastDequeued(ctx context.Context) (*domain.PasteQueueItem, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("storage: begin restore dequeued tx: %w", err)
	}

	row := tx.QueryRowContext(ctx, `
		SELECT `+pasteQueueColumns+`
		FROM paste_queue_items
		WHERE status = ?
		ORDER BY dequeued_at DESC, id DESC
		LIMIT 1
	`, string(domain.PasteQueueStatusDequeued))
	item, err := scanPasteQueueItem(row)
	if err != nil {
		_ = tx.Rollback()
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("storage: query last dequeued item: %w", err)
	}

	var minOrder sql.NullInt64
	if err := tx.QueryRowContext(ctx,
		`SELECT MIN(sort_order) FROM paste_queue_items WHERE status = ?`,
		string(domain.PasteQueueStatusPending),
	).Scan(&minOrder); err != nil {
		_ = tx.Rollback()
		return nil, fmt.Errorf("storage: query min pending sort_order: %w", err)
	}
	restoredOrder := 1
	if minOrder.Valid {
		restoredOrder = int(minOrder.Int64) - 1
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE paste_queue_items
		SET status = ?, dequeued_at = NULL, sort_order = ?
		WHERE id = ?
	`, string(domain.PasteQueueStatusPending), restoredOrder, item.ID); err != nil {
		_ = tx.Rollback()
		return nil, fmt.Errorf("storage: restore dequeued item %d: %w", item.ID, err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("storage: commit restore dequeued tx: %w", err)
	}

	item.Status = domain.PasteQueueStatusPending
	item.DequeuedAt = nil
	item.SortOrder = restoredOrder
	return &item, nil
}

/**
 * ClearAll 彻底清空顺序粘贴队列中的全部待出队与已出队记录。
 */
func (r *PasteQueueRepository) ClearAll(ctx context.Context) error {
	if _, err := r.db.ExecContext(ctx, `DELETE FROM paste_queue_items`); err != nil {
		return fmt.Errorf("storage: clear paste queue: %w", err)
	}
	return nil
}

/**
 * CountPending 返回当前待出队条目的总数。
 */
func (r *PasteQueueRepository) CountPending(ctx context.Context) (int, error) {
	var count int
	if err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM paste_queue_items WHERE status = ?`,
		string(domain.PasteQueueStatusPending),
	).Scan(&count); err != nil {
		return 0, fmt.Errorf("storage: count pending paste queue items: %w", err)
	}
	return count, nil
}

/**
 * HasDequeued 检查是否存在至少一条可撤销恢复的已出队记录。
 */
func (r *PasteQueueRepository) HasDequeued(ctx context.Context) (bool, error) {
	var exists int
	if err := r.db.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM paste_queue_items WHERE status = ?)`,
		string(domain.PasteQueueStatusDequeued),
	).Scan(&exists); err != nil {
		return false, fmt.Errorf("storage: check dequeued paste queue items: %w", err)
	}
	return exists != 0, nil
}

/**
 * scanPasteQueueItem 将单行 SQL 查询结果映射为 domain.PasteQueueItem。
 */
func scanPasteQueueItem(scanner rowScanner) (domain.PasteQueueItem, error) {
	var item domain.PasteQueueItem
	var clipItemID, dequeuedAt sql.NullInt64
	var payloadType, status, sourceType string
	var createdAt int64

	err := scanner.Scan(
		&item.ID,
		&clipItemID,
		&payloadType,
		&item.Title,
		&item.ContentText,
		&item.RichHTML,
		&item.MediaPath,
		&item.SortOrder,
		&status,
		&dequeuedAt,
		&createdAt,
		&sourceType,
	)
	if err != nil {
		return domain.PasteQueueItem{}, err
	}
	if clipItemID.Valid {
		v := clipItemID.Int64
		item.ClipItemID = &v
	}
	item.PayloadType = domain.ContentType(payloadType)
	item.SourceType = domain.SourceType(sourceType)
	item.Status = domain.PasteQueueStatus(status)
	if dequeuedAt.Valid {
		t := time.Unix(0, dequeuedAt.Int64).UTC()
		item.DequeuedAt = &t
	}
	item.CreatedAt = time.Unix(0, createdAt).UTC()
	return item, nil
}
