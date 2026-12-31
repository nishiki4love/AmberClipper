package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

const (
	/** sqliteBatchChunkSize 表示批量 SQL IN 子句的单批参数上限，防止超长参数触发 SQLite 限制。 */
	sqliteBatchChunkSize = 400
)

var _ domain.ClipRepository = (*ClipRepository)(nil)

/**
 * ClipRepository 基于 SQLite WAL、FTS5 全文索引与本地媒体存储实现 domain.ClipRepository 契约。
 */
type ClipRepository struct {
	db    *sql.DB
	media *MediaStore
	nowFn func() time.Time
}

/**
 * NewClipRepository 创建绑定 SQLite 连接与可选媒体目录管理器的剪贴板仓储实例。
 */
func NewClipRepository(db *sql.DB, media *MediaStore) *ClipRepository {
	return &ClipRepository{
		db:    db,
		media: media,
		nowFn: time.Now,
	}
}

/**
 * Create 插入一条新的剪贴板或截图记录，回填生成的主键 ID，并同步更新 FTS5 全文索引。
 */
func (r *ClipRepository) Create(ctx context.Context, item *domain.ClipItem) error {
	if err := r.validateNewItem(item); err != nil {
		return err
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("storage: begin create tx: %w", err)
	}
	if err := r.insertClipTx(ctx, tx, item); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: commit create tx: %w", err)
	}
	return nil
}

/**
 * CreateBatch 在单个事务内批量插入多条记录并同步写入 FTS5 索引，适用于数据迁移或大样本压测初始化。
 */
func (r *ClipRepository) CreateBatch(ctx context.Context, items []*domain.ClipItem) error {
	if len(items) == 0 {
		return nil
	}
	for _, item := range items {
		if err := r.validateNewItem(item); err != nil {
			return err
		}
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("storage: begin batch create tx: %w", err)
	}
	for _, item := range items {
		if err := r.insertClipTx(ctx, tx, item); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: commit batch create tx: %w", err)
	}
	return nil
}

/**
 * GetByID 按主键查询单条记录，记录不存在时返回 domain.ErrNotFound。
 */
func (r *ClipRepository) GetByID(ctx context.Context, id int64) (*domain.ClipItem, error) {
	if id <= 0 {
		return nil, domain.ErrNotFound
	}
	row := r.db.QueryRowContext(ctx, selectClipColumns+` FROM clip_items WHERE id = ?`, id)
	item, err := scanClipItem(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("storage: get clip by id %d: %w", id, err)
	}
	return &item, nil
}

/**
 * Update 全量更新已有记录的可变字段并同步重建其 FTS5 全文索引行。
 */
func (r *ClipRepository) Update(ctx context.Context, item *domain.ClipItem) error {
	if item == nil || item.ID <= 0 {
		return fmt.Errorf("%w: invalid clip item id", domain.ErrInvalidArgument)
	}
	if !item.ContentType.Valid() {
		return fmt.Errorf("%w: invalid content type %q", domain.ErrInvalidArgument, item.ContentType)
	}
	if item.SourceType == "" {
		item.SourceType = domain.SourceTypeSystemCopy
	}
	if !item.SourceType.Valid() {
		return fmt.Errorf("%w: invalid source type %q", domain.ErrInvalidArgument, item.SourceType)
	}
	if strings.TrimSpace(item.ContentHash) == "" {
		return fmt.Errorf("%w: empty content hash", domain.ErrInvalidArgument)
	}
	if item.LastCopiedAt.IsZero() {
		item.LastCopiedAt = r.nowFn().UTC()
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("storage: begin update tx: %w", err)
	}

	res, err := tx.ExecContext(ctx, `
		UPDATE clip_items SET
			content_type = ?,
			title = ?,
			content_text = ?,
			rich_html = ?,
			content_hash = ?,
			source_app = ?,
			source_bundle_id = ?,
			source_type = ?,
			media_original_path = ?,
			media_thumb_path = ?,
			image_width = ?,
			image_height = ?,
			byte_size = ?,
			char_count = ?,
			ocr_text = ?,
			is_pinned = ?,
			pinboard_id = ?,
			is_secret = ?,
			expires_at = ?,
			deleted_at = ?,
			last_copied_at = ?
		WHERE id = ?
	`,
		string(item.ContentType),
		item.Title,
		item.ContentText,
		item.RichHTML,
		item.ContentHash,
		item.SourceApp,
		item.SourceBundleID,
		string(item.SourceType),
		item.MediaOriginalPath,
		item.MediaThumbPath,
		item.ImageWidth,
		item.ImageHeight,
		item.ByteSize,
		item.CharCount,
		item.OCRText,
		boolToInt(item.IsPinned),
		nullableInt64(item.PinboardID),
		boolToInt(item.IsSecret),
		nullableTimeNano(item.ExpiresAt),
		nullableTimeNano(item.DeletedAt),
		item.LastCopiedAt.UTC().UnixNano(),
		item.ID,
	)
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("storage: update clip %d: %w", item.ID, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("storage: update clip rows affected: %w", err)
	}
	if affected == 0 {
		_ = tx.Rollback()
		return domain.ErrNotFound
	}

	if err := upsertFTSTx(ctx, tx, item.ID, item.Title, item.ContentText, item.OCRText, item.SourceApp); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: commit update tx: %w", err)
	}
	return nil
}

/**
 * UpdateTitle 仅更新指定记录的展示标题并同步刷新 FTS5 索引。
 */
func (r *ClipRepository) UpdateTitle(ctx context.Context, id int64, title string) error {
	if id <= 0 {
		return domain.ErrNotFound
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("storage: begin update title tx: %w", err)
	}

	var contentText, ocrText, sourceApp string
	err = tx.QueryRowContext(ctx,
		`SELECT content_text, ocr_text, source_app FROM clip_items WHERE id = ?`,
		id,
	).Scan(&contentText, &ocrText, &sourceApp)
	if err != nil {
		_ = tx.Rollback()
		if errors.Is(err, sql.ErrNoRows) {
			return domain.ErrNotFound
		}
		return fmt.Errorf("storage: load clip for title update: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `UPDATE clip_items SET title = ? WHERE id = ?`, title, id); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("storage: update clip title: %w", err)
	}
	if err := upsertFTSTx(ctx, tx, id, title, contentText, ocrText, sourceApp); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: commit update title tx: %w", err)
	}
	return nil
}

/**
 * UpdateOCRText 回写图片记录的离线 OCR 识别文本并同步刷新 FTS5 全文索引，支持以文搜图。
 */
func (r *ClipRepository) UpdateOCRText(ctx context.Context, id int64, ocrText string) error {
	if id <= 0 {
		return domain.ErrNotFound
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("storage: begin update ocr tx: %w", err)
	}

	var title, contentText, sourceApp string
	err = tx.QueryRowContext(ctx,
		`SELECT title, content_text, source_app FROM clip_items WHERE id = ?`,
		id,
	).Scan(&title, &contentText, &sourceApp)
	if err != nil {
		_ = tx.Rollback()
		if errors.Is(err, sql.ErrNoRows) {
			return domain.ErrNotFound
		}
		return fmt.Errorf("storage: load clip for ocr update: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `UPDATE clip_items SET ocr_text = ? WHERE id = ?`, ocrText, id); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("storage: update clip ocr text: %w", err)
	}
	if err := upsertFTSTx(ctx, tx, id, title, contentText, ocrText, sourceApp); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: commit update ocr tx: %w", err)
	}
	return nil
}

/**
 * SetPinned 设置或取消指定记录的置顶状态。
 */
func (r *ClipRepository) SetPinned(ctx context.Context, id int64, pinned bool) error {
	if id <= 0 {
		return domain.ErrNotFound
	}
	res, err := r.db.ExecContext(ctx, `UPDATE clip_items SET is_pinned = ? WHERE id = ?`, boolToInt(pinned), id)
	if err != nil {
		return fmt.Errorf("storage: set pinned %d: %w", id, err)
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
 * AssignPinboard 将指定记录归类到目标分组，传入 nil 表示移出当前分组。
 */
func (r *ClipRepository) AssignPinboard(ctx context.Context, id int64, pinboardID *int64) error {
	if id <= 0 {
		return domain.ErrNotFound
	}
	if pinboardID != nil {
		var exists int
		if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pinboards WHERE id = ?`, *pinboardID).Scan(&exists); err != nil {
			return fmt.Errorf("storage: check pinboard %d: %w", *pinboardID, err)
		}
		if exists == 0 {
			return domain.ErrNotFound
		}
	}

	res, err := r.db.ExecContext(ctx, `UPDATE clip_items SET pinboard_id = ? WHERE id = ?`, nullableInt64(pinboardID), id)
	if err != nil {
		return fmt.Errorf("storage: assign pinboard: %w", err)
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
 * LatestByCopiedAt 按最近复制时间降序返回最新一条未删除记录（忽略置顶排序）。
 * 实现该可选方法后，全局无面板纯文本直贴（⌘⌥⇧V）可直接走索引 O(1) 命中。
 */
func (r *ClipRepository) LatestByCopiedAt(ctx context.Context) (*domain.ClipItem, error) {
	row := r.db.QueryRowContext(ctx,
		selectClipColumns+` FROM clip_items WHERE deleted_at IS NULL ORDER BY last_copied_at DESC, id DESC LIMIT 1`,
	)
	item, err := scanClipItem(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("storage: query latest clip by copied time: %w", err)
	}
	return &item, nil
}

/**
 * FindByHash 按内容哈希查找最新一条未删除的已有记录，不存在时返回 domain.ErrNotFound。
 */
func (r *ClipRepository) FindByHash(ctx context.Context, contentHash string) (*domain.ClipItem, error) {
	trimmed := strings.TrimSpace(contentHash)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: empty content hash", domain.ErrInvalidArgument)
	}
	row := r.db.QueryRowContext(ctx,
		selectClipColumns+` FROM clip_items WHERE content_hash = ? AND deleted_at IS NULL ORDER BY last_copied_at DESC, id DESC LIMIT 1`,
		trimmed,
	)
	item, err := scanClipItem(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("storage: find clip by hash: %w", err)
	}
	return &item, nil
}

/**
 * UpsertByHash 按内容哈希执行去重写入：
 * 若命中未删除记录，则刷新 LastCopiedAt 使其前置排序、按需合并补充元数据并回填 *item，返回 deduped=true；
 * 否则插入新记录并回填主键 ID，返回 deduped=false。
 */
func (r *ClipRepository) UpsertByHash(ctx context.Context, item *domain.ClipItem) (bool, error) {
	if err := r.validateNewItem(item); err != nil {
		return false, err
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("storage: begin upsert tx: %w", err)
	}

	row := tx.QueryRowContext(ctx,
		selectClipColumns+` FROM clip_items WHERE content_hash = ? AND deleted_at IS NULL ORDER BY last_copied_at DESC, id DESC LIMIT 1`,
		item.ContentHash,
	)
	existing, err := scanClipItem(row)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			_ = tx.Rollback()
			return false, fmt.Errorf("storage: lookup hash in upsert: %w", err)
		}

		if err := r.insertClipTx(ctx, tx, item); err != nil {
			_ = tx.Rollback()
			return false, err
		}
		if err := tx.Commit(); err != nil {
			return false, fmt.Errorf("storage: commit upsert insert tx: %w", err)
		}
		return false, nil
	}

	merged := mergeDeduplicatedClip(existing, *item, r.nowFn().UTC())
	if _, err := tx.ExecContext(ctx, `
		UPDATE clip_items SET
			title = ?,
			rich_html = ?,
			source_app = ?,
			source_bundle_id = ?,
			source_type = ?,
			media_original_path = ?,
			media_thumb_path = ?,
			image_width = ?,
			image_height = ?,
			byte_size = ?,
			char_count = ?,
			ocr_text = ?,
			pinboard_id = ?,
			is_secret = ?,
			expires_at = ?,
			last_copied_at = ?
		WHERE id = ?
	`,
		merged.Title,
		merged.RichHTML,
		merged.SourceApp,
		merged.SourceBundleID,
		string(merged.SourceType),
		merged.MediaOriginalPath,
		merged.MediaThumbPath,
		merged.ImageWidth,
		merged.ImageHeight,
		merged.ByteSize,
		merged.CharCount,
		merged.OCRText,
		nullableInt64(merged.PinboardID),
		boolToInt(merged.IsSecret),
		nullableTimeNano(merged.ExpiresAt),
		merged.LastCopiedAt.UTC().UnixNano(),
		merged.ID,
	); err != nil {
		_ = tx.Rollback()
		return false, fmt.Errorf("storage: update deduplicated clip %d: %w", merged.ID, err)
	}

	if err := upsertFTSTx(ctx, tx, merged.ID, merged.Title, merged.ContentText, merged.OCRText, merged.SourceApp); err != nil {
		_ = tx.Rollback()
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("storage: commit upsert update tx: %w", err)
	}

	*item = merged
	return true, nil
}

/**
 * Search 基于 FTS5 全文索引与类型、分组、时间范围、来源应用组合条件执行分页查询。
 * 结果严格按照置顶优先、最后复制时间降序、主键降序稳定排列，默认单页返回 120 条。
 */
func (r *ClipRepository) Search(ctx context.Context, query domain.SearchQuery) (domain.SearchResult, error) {
	if !query.TimeRange.Valid() {
		return domain.SearchResult{}, fmt.Errorf("%w: invalid time range %q", domain.ErrInvalidArgument, query.TimeRange)
	}

	limit := query.Limit
	if limit <= 0 {
		limit = domain.DefaultSearchPageSize
	}
	offset := query.Offset
	if offset < 0 {
		offset = 0
	}

	var fromClause strings.Builder
	fromClause.WriteString("FROM clip_items c")

	conditions := make([]string, 0, 8)
	args := make([]any, 0, 12)

	keyword := strings.TrimSpace(query.Keyword)
	if keyword != "" {
		ftsExpr := BuildFTSQuery(keyword)
		if ftsExpr != "" {
			fromClause.WriteString(" INNER JOIN clip_items_fts ON clip_items_fts.rowid = c.id")
			conditions = append(conditions, "clip_items_fts MATCH ?")
			args = append(args, ftsExpr)
		} else {
			pattern := "%" + escapeLikePattern(keyword) + "%"
			conditions = append(conditions, `(c.title LIKE ? ESCAPE '\' OR c.content_text LIKE ? ESCAPE '\' OR c.ocr_text LIKE ? ESCAPE '\' OR c.source_app LIKE ? ESCAPE '\')`)
			args = append(args, pattern, pattern, pattern, pattern)
		}
	}

	if !query.IncludeDeleted {
		conditions = append(conditions, "c.deleted_at IS NULL")
	}

	if len(query.ContentTypes) > 0 {
		placeholders := make([]string, 0, len(query.ContentTypes))
		for _, ct := range query.ContentTypes {
			if !ct.Valid() {
				return domain.SearchResult{}, fmt.Errorf("%w: invalid content type %q", domain.ErrInvalidArgument, ct)
			}
			placeholders = append(placeholders, "?")
			args = append(args, string(ct))
		}
		conditions = append(conditions, "c.content_type IN ("+strings.Join(placeholders, ",")+")")
	}

	if query.PinboardID != nil {
		conditions = append(conditions, "c.pinboard_id = ?")
		args = append(args, *query.PinboardID)
	}

	if src := strings.TrimSpace(query.SourceApp); src != "" {
		conditions = append(conditions, "(c.source_app = ? OR c.source_bundle_id = ?)")
		args = append(args, src, src)
	}

	if cutoffNano, ok := timeRangeCutoffNano(query.TimeRange, r.nowFn()); ok {
		conditions = append(conditions, "c.last_copied_at >= ?")
		args = append(args, cutoffNano)
	}

	whereSQL := ""
	if len(conditions) > 0 {
		whereSQL = " WHERE " + strings.Join(conditions, " AND ")
	}

	/**
	 * 采用延迟物化 CTE：先仅收集轻量排序键 (id, is_pinned, last_copied_at) 完成单次 FTS5 匹配、
	 * 总数统计与 Top-K 分页裁剪，最后仅对当前页的至多 limit 条记录回表读取全部 23 列，
	 * 显著降低高命中查询的内存拷贝与排序开销。
	 */
	listSQL := "WITH matched AS MATERIALIZED (" +
		"SELECT c.id, c.is_pinned, c.last_copied_at " + fromClause.String() + whereSQL +
		") " +
		selectClipColumnsAliased + ", (SELECT COUNT(*) FROM matched) AS total_count " +
		"FROM (SELECT id, is_pinned, last_copied_at FROM matched ORDER BY is_pinned DESC, last_copied_at DESC, id DESC LIMIT ? OFFSET ?) p " +
		"INNER JOIN clip_items c ON c.id = p.id " +
		"ORDER BY p.is_pinned DESC, p.last_copied_at DESC, p.id DESC"
	listArgs := append(append([]any{}, args...), limit, offset)

	rows, err := r.db.QueryContext(ctx, listSQL, listArgs...)
	if err != nil {
		return domain.SearchResult{}, fmt.Errorf("storage: query search results: %w", err)
	}
	defer rows.Close()

	items := make([]domain.ClipItem, 0, min(limit, domain.DefaultSearchPageSize))
	total := 0
	for rows.Next() {
		item, rowTotal, err := scanClipItemWithTotal(rows)
		if err != nil {
			return domain.SearchResult{}, fmt.Errorf("storage: scan search item: %w", err)
		}
		total = rowTotal
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return domain.SearchResult{}, fmt.Errorf("storage: iterate search rows: %w", err)
	}

	if len(items) == 0 && offset > 0 {
		countSQL := "SELECT COUNT(*) " + fromClause.String() + whereSQL
		if err := r.db.QueryRowContext(ctx, countSQL, args...).Scan(&total); err != nil {
			return domain.SearchResult{}, fmt.Errorf("storage: count search results: %w", err)
		}
	}

	return domain.SearchResult{
		Items:   items,
		Total:   total,
		HasMore: offset+len(items) < total,
	}, nil
}

/**
 * LocateHistoryIndex 计算指定记录在完整未筛选、未删除历史时间线中的 0 起始排序索引。
 * 若记录不存在或处于软删除状态，返回 -1 与 domain.ErrNotFound。
 */
func (r *ClipRepository) LocateHistoryIndex(ctx context.Context, id int64) (int, error) {
	if id <= 0 {
		return -1, domain.ErrNotFound
	}

	var isPinned int
	var lastCopiedAt int64
	var deletedAt sql.NullInt64
	err := r.db.QueryRowContext(ctx,
		`SELECT is_pinned, last_copied_at, deleted_at FROM clip_items WHERE id = ?`,
		id,
	).Scan(&isPinned, &lastCopiedAt, &deletedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return -1, domain.ErrNotFound
		}
		return -1, fmt.Errorf("storage: locate clip %d: %w", id, err)
	}
	if deletedAt.Valid {
		return -1, domain.ErrNotFound
	}

	var pos int
	err = r.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM clip_items
		WHERE deleted_at IS NULL
		  AND (
		      is_pinned > ?
		      OR (is_pinned = ? AND last_copied_at > ?)
		      OR (is_pinned = ? AND last_copied_at = ? AND id > ?)
		  )
	`, isPinned, isPinned, lastCopiedAt, isPinned, lastCopiedAt, id).Scan(&pos)
	if err != nil {
		return -1, fmt.Errorf("storage: compute history index for %d: %w", id, err)
	}
	return pos, nil
}

/**
 * SoftDelete 将目标记录标记 deleted_at 移入本地 24 小时回收站，不删除磁盘媒体文件。
 */
func (r *ClipRepository) SoftDelete(ctx context.Context, ids []int64, deletedAt time.Time) error {
	uniqueIDs := dedupePositiveIDs(ids)
	if len(uniqueIDs) == 0 {
		return nil
	}
	if deletedAt.IsZero() {
		deletedAt = r.nowFn().UTC()
	}
	deletedNano := deletedAt.UTC().UnixNano()

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("storage: begin soft delete tx: %w", err)
	}
	for _, chunk := range chunkInt64s(uniqueIDs, sqliteBatchChunkSize) {
		args := make([]any, 0, len(chunk)+1)
		args = append(args, deletedNano)
		for _, id := range chunk {
			args = append(args, id)
		}
		stmt := fmt.Sprintf(
			`UPDATE clip_items SET deleted_at = ? WHERE id IN (%s) AND deleted_at IS NULL`,
			makePlaceholders(len(chunk)),
		)
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("storage: soft delete clips: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: commit soft delete tx: %w", err)
	}
	return nil
}

/**
 * Restore 将回收站中的目标记录清除 deleted_at 恢复为正常可见状态。
 */
func (r *ClipRepository) Restore(ctx context.Context, ids []int64) error {
	uniqueIDs := dedupePositiveIDs(ids)
	if len(uniqueIDs) == 0 {
		return nil
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("storage: begin restore tx: %w", err)
	}
	for _, chunk := range chunkInt64s(uniqueIDs, sqliteBatchChunkSize) {
		args := int64SliceToArgs(chunk)
		stmt := fmt.Sprintf(
			`UPDATE clip_items SET deleted_at = NULL WHERE id IN (%s) AND deleted_at IS NOT NULL`,
			makePlaceholders(len(chunk)),
		)
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("storage: restore clips: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: commit restore tx: %w", err)
	}
	return nil
}

/**
 * HardDelete 在事务内彻底删除目标数据库记录与 FTS 索引，并同步物理清理已无任何记录引用的磁盘原图与缩略图。
 */
func (r *ClipRepository) HardDelete(ctx context.Context, ids []int64) (domain.CleanupResult, error) {
	return r.hardDeleteIDs(ctx, dedupePositiveIDs(ids))
}

/**
 * ClearUnpinned 将全部未置顶且未归入分组的正常记录移入回收站，返回受影响条数。
 */
func (r *ClipRepository) ClearUnpinned(ctx context.Context, deletedAt time.Time) (int, error) {
	if deletedAt.IsZero() {
		deletedAt = r.nowFn().UTC()
	}
	res, err := r.db.ExecContext(ctx, `
		UPDATE clip_items
		SET deleted_at = ?
		WHERE deleted_at IS NULL AND is_pinned = 0 AND pinboard_id IS NULL
	`, deletedAt.UTC().UnixNano())
	if err != nil {
		return 0, fmt.Errorf("storage: clear unpinned clips: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	return int(affected), nil
}

/**
 * EmptyTrash 彻底清空当前回收站中的全部记录，并同步删除无引用磁盘媒体文件。
 */
func (r *ClipRepository) EmptyTrash(ctx context.Context) (domain.CleanupResult, error) {
	ids, err := r.queryIDs(ctx, `SELECT id FROM clip_items WHERE deleted_at IS NOT NULL`)
	if err != nil {
		return domain.CleanupResult{}, fmt.Errorf("storage: list trash ids: %w", err)
	}
	return r.hardDeleteIDs(ctx, ids)
}

/**
 * PurgeExpiredSecrets 无条件彻底清除到期时间早于或等于 now 的敏感凭证记录及其磁盘文件。
 * 到期敏感凭证不受置顶、分组或回收站状态保护。
 */
func (r *ClipRepository) PurgeExpiredSecrets(ctx context.Context, now time.Time) (domain.CleanupResult, error) {
	if now.IsZero() {
		now = r.nowFn().UTC()
	}
	ids, err := r.queryIDs(ctx,
		`SELECT id FROM clip_items WHERE expires_at IS NOT NULL AND expires_at <= ?`,
		now.UTC().UnixNano(),
	)
	if err != nil {
		return domain.CleanupResult{}, fmt.Errorf("storage: query expired secrets: %w", err)
	}
	return r.hardDeleteIDs(ctx, ids)
}

/**
 * PurgeExpiredTrash 彻底清除删除时间早于或等于 cutoff（如 24 小时前）的回收站记录与磁盘媒体。
 */
func (r *ClipRepository) PurgeExpiredTrash(ctx context.Context, cutoff time.Time) (domain.CleanupResult, error) {
	if cutoff.IsZero() {
		cutoff = r.nowFn().UTC().Add(-24 * time.Hour)
	}
	ids, err := r.queryIDs(ctx,
		`SELECT id FROM clip_items WHERE deleted_at IS NOT NULL AND deleted_at <= ?`,
		cutoff.UTC().UnixNano(),
	)
	if err != nil {
		return domain.CleanupResult{}, fmt.Errorf("storage: query expired trash: %w", err)
	}
	return r.hardDeleteIDs(ctx, ids)
}

/**
 * EnforceRetention 按历史条数上限与保留天数清理未受保护的正常记录并同步删除磁盘媒体文件。
 * 已置顶（is_pinned=1）与已归入分组（pinboard_id IS NOT NULL）的条目严格受保护，绝不清理。
 */
func (r *ClipRepository) EnforceRetention(
	ctx context.Context,
	maxCount domain.RetentionCount,
	maxDays domain.RetentionDays,
	now time.Time,
) (domain.CleanupResult, error) {
	if now.IsZero() {
		now = r.nowFn().UTC()
	}

	toDelete := make(map[int64]struct{})
	orderedIDs := make([]int64, 0)
	addID := func(id int64) {
		if _, exists := toDelete[id]; exists {
			return
		}
		toDelete[id] = struct{}{}
		orderedIDs = append(orderedIDs, id)
	}

	if maxDays > 0 {
		cutoff := now.UTC().Add(-time.Duration(maxDays) * 24 * time.Hour).UnixNano()
		expiredIDs, err := r.queryIDs(ctx, `
			SELECT id FROM clip_items
			WHERE deleted_at IS NULL
			  AND is_pinned = 0
			  AND pinboard_id IS NULL
			  AND last_copied_at < ?
		`, cutoff)
		if err != nil {
			return domain.CleanupResult{}, fmt.Errorf("storage: query retention expired ids: %w", err)
		}
		for _, id := range expiredIDs {
			addID(id)
		}
	}

	if maxCount > 0 {
		/**
		 * 结合已按天数标记淘汰的记录，再对剩余未受保护记录按最新复制时间降序保留前 maxCount 条。
		 */
		remainingIDs, err := r.queryIDs(ctx, `
			SELECT id FROM clip_items
			WHERE deleted_at IS NULL
			  AND is_pinned = 0
			  AND pinboard_id IS NULL
			ORDER BY last_copied_at DESC, id DESC
		`)
		if err != nil {
			return domain.CleanupResult{}, fmt.Errorf("storage: query retention count ids: %w", err)
		}
		kept := 0
		for _, id := range remainingIDs {
			if _, alreadyExpired := toDelete[id]; alreadyExpired {
				continue
			}
			kept++
			if kept > int(maxCount) {
				addID(id)
			}
		}
	}

	return r.hardDeleteIDs(ctx, orderedIDs)
}

/**
 * ListPinboards 按 SortOrder 升序、主键升序返回全部系统预置与自定义分组。
 */
func (r *ClipRepository) ListPinboards(ctx context.Context) ([]domain.Pinboard, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, name, color_token, sort_order, is_system, smart_rule_json, is_encrypted, created_at, updated_at
		FROM pinboards
		ORDER BY sort_order ASC, id ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("storage: list pinboards: %w", err)
	}
	defer rows.Close()

	boards := make([]domain.Pinboard, 0, 8)
	for rows.Next() {
		board, err := scanPinboard(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan pinboard: %w", err)
		}
		boards = append(boards, board)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: iterate pinboards: %w", err)
	}
	return boards, nil
}

/**
 * GetPinboard 按主键查询单个分组，不存在时返回 domain.ErrNotFound。
 */
func (r *ClipRepository) GetPinboard(ctx context.Context, id int64) (*domain.Pinboard, error) {
	if id <= 0 {
		return nil, domain.ErrNotFound
	}
	row := r.db.QueryRowContext(ctx, `
		SELECT id, name, color_token, sort_order, is_system, smart_rule_json, is_encrypted, created_at, updated_at
		FROM pinboards
		WHERE id = ?
	`, id)
	board, err := scanPinboard(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("storage: get pinboard %d: %w", id, err)
	}
	return &board, nil
}

/**
 * CreatePinboard 新建分组并回填生成的主键 ID。
 */
func (r *ClipRepository) CreatePinboard(ctx context.Context, board *domain.Pinboard) error {
	if board == nil || strings.TrimSpace(board.Name) == "" {
		return fmt.Errorf("%w: empty pinboard name", domain.ErrInvalidArgument)
	}
	board.Name = strings.TrimSpace(board.Name)
	if strings.TrimSpace(board.ColorToken) == "" {
		board.ColorToken = "amber"
	}
	now := r.nowFn().UTC()
	if board.CreatedAt.IsZero() {
		board.CreatedAt = now
	}
	if board.UpdatedAt.IsZero() {
		board.UpdatedAt = board.CreatedAt
	}

	if board.SortOrder == 0 {
		var maxSort int
		if err := r.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(sort_order), 0) FROM pinboards`).Scan(&maxSort); err != nil {
			return fmt.Errorf("storage: query max pinboard sort order: %w", err)
		}
		board.SortOrder = maxSort + 1
	}

	res, err := r.db.ExecContext(ctx, `
		INSERT INTO pinboards (name, color_token, sort_order, is_system, smart_rule_json, is_encrypted, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`,
		board.Name,
		board.ColorToken,
		board.SortOrder,
		boolToInt(board.IsSystem),
		board.SmartRuleJSON,
		boolToInt(board.IsEncrypted),
		board.CreatedAt.UTC().UnixNano(),
		board.UpdatedAt.UTC().UnixNano(),
	)
	if err != nil {
		return fmt.Errorf("storage: create pinboard: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("storage: pinboard last insert id: %w", err)
	}
	board.ID = id
	return nil
}

/**
 * UpdatePinboard 更新已有分组的名称、主题色 Token、排序权重、智能规则与加密标记。
 */
func (r *ClipRepository) UpdatePinboard(ctx context.Context, board *domain.Pinboard) error {
	if board == nil || board.ID <= 0 || strings.TrimSpace(board.Name) == "" {
		return fmt.Errorf("%w: invalid pinboard update argument", domain.ErrInvalidArgument)
	}
	board.Name = strings.TrimSpace(board.Name)
	if strings.TrimSpace(board.ColorToken) == "" {
		board.ColorToken = "amber"
	}
	board.UpdatedAt = r.nowFn().UTC()

	res, err := r.db.ExecContext(ctx, `
		UPDATE pinboards SET
			name = ?,
			color_token = ?,
			sort_order = ?,
			smart_rule_json = ?,
			is_encrypted = ?,
			updated_at = ?
		WHERE id = ?
	`,
		board.Name,
		board.ColorToken,
		board.SortOrder,
		board.SmartRuleJSON,
		boolToInt(board.IsEncrypted),
		board.UpdatedAt.UTC().UnixNano(),
		board.ID,
	)
	if err != nil {
		return fmt.Errorf("storage: update pinboard %d: %w", board.ID, err)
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
 * DeletePinboard 删除非系统分组；
 * 当 deleteItems 为 true 时将组内正常记录移入回收站并解除分组关联，否则仅解除关联保留历史记录。
 * 尝试删除内置系统分组时返回 domain.ErrSystemPinboardProtected。
 */
func (r *ClipRepository) DeletePinboard(ctx context.Context, id int64, deleteItems bool, deletedAt time.Time) error {
	if id <= 0 {
		return domain.ErrNotFound
	}
	if deletedAt.IsZero() {
		deletedAt = r.nowFn().UTC()
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("storage: begin delete pinboard tx: %w", err)
	}

	var isSystem int
	err = tx.QueryRowContext(ctx, `SELECT is_system FROM pinboards WHERE id = ?`, id).Scan(&isSystem)
	if err != nil {
		_ = tx.Rollback()
		if errors.Is(err, sql.ErrNoRows) {
			return domain.ErrNotFound
		}
		return fmt.Errorf("storage: check pinboard %d: %w", id, err)
	}
	if isSystem != 0 {
		_ = tx.Rollback()
		return domain.ErrSystemPinboardProtected
	}

	if deleteItems {
		if _, err := tx.ExecContext(ctx, `
			UPDATE clip_items
			SET deleted_at = ?, pinboard_id = NULL
			WHERE pinboard_id = ? AND deleted_at IS NULL
		`, deletedAt.UTC().UnixNano(), id); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("storage: soft delete pinboard items: %w", err)
		}
	}

	if _, err := tx.ExecContext(ctx, `UPDATE clip_items SET pinboard_id = NULL WHERE pinboard_id = ?`, id); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("storage: detach pinboard items: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM pinboards WHERE id = ?`, id); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("storage: delete pinboard %d: %w", id, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: commit delete pinboard tx: %w", err)
	}
	return nil
}

/**
 * TopSourceApps 按未删除记录出现频次降序返回前 limit（默认 6）个高频来源应用统计。
 */
func (r *ClipRepository) TopSourceApps(ctx context.Context, limit int) ([]domain.SourceAppStat, error) {
	if limit <= 0 {
		limit = 6
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT source_app, source_bundle_id, COUNT(*) AS cnt
		FROM clip_items
		WHERE deleted_at IS NULL
		  AND (source_app != '' OR source_bundle_id != '')
		GROUP BY source_app, source_bundle_id
		ORDER BY cnt DESC, MAX(last_copied_at) DESC, source_app ASC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, fmt.Errorf("storage: query top source apps: %w", err)
	}
	defer rows.Close()

	stats := make([]domain.SourceAppStat, 0, limit)
	for rows.Next() {
		var stat domain.SourceAppStat
		if err := rows.Scan(&stat.SourceApp, &stat.SourceBundleID, &stat.Count); err != nil {
			return nil, fmt.Errorf("storage: scan source app stat: %w", err)
		}
		stats = append(stats, stat)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: iterate source app stats: %w", err)
	}
	return stats, nil
}

/**
 * validateNewItem 校验待插入或去重写入的 ClipItem 并补齐默认值。
 */
func (r *ClipRepository) validateNewItem(item *domain.ClipItem) error {
	if item == nil {
		return fmt.Errorf("%w: nil clip item", domain.ErrInvalidArgument)
	}
	if !item.ContentType.Valid() {
		return fmt.Errorf("%w: invalid content type %q", domain.ErrInvalidArgument, item.ContentType)
	}
	if item.SourceType == "" {
		item.SourceType = domain.SourceTypeSystemCopy
	}
	if !item.SourceType.Valid() {
		return fmt.Errorf("%w: invalid source type %q", domain.ErrInvalidArgument, item.SourceType)
	}
	if strings.TrimSpace(item.ContentHash) == "" {
		return fmt.Errorf("%w: empty content hash", domain.ErrInvalidArgument)
	}
	now := r.nowFn().UTC()
	if item.CreatedAt.IsZero() {
		item.CreatedAt = now
	}
	if item.LastCopiedAt.IsZero() {
		item.LastCopiedAt = item.CreatedAt
	}
	if item.CharCount == 0 && item.ContentText != "" {
		item.CharCount = utf8.RuneCountInString(item.ContentText)
	}
	if item.ByteSize == 0 && item.ContentText != "" {
		item.ByteSize = int64(len(item.ContentText))
	}
	return nil
}

/**
 * insertClipTx 在给定事务内向 clip_items 与 clip_items_fts 原子写入记录并回填 item.ID。
 */
func (r *ClipRepository) insertClipTx(ctx context.Context, tx *sql.Tx, item *domain.ClipItem) error {
	res, err := tx.ExecContext(ctx, `
		INSERT INTO clip_items (
			content_type, title, content_text, rich_html, content_hash,
			source_app, source_bundle_id, source_type,
			media_original_path, media_thumb_path, image_width, image_height,
			byte_size, char_count, ocr_text,
			is_pinned, pinboard_id, is_secret,
			expires_at, deleted_at, created_at, last_copied_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		string(item.ContentType),
		item.Title,
		item.ContentText,
		item.RichHTML,
		item.ContentHash,
		item.SourceApp,
		item.SourceBundleID,
		string(item.SourceType),
		item.MediaOriginalPath,
		item.MediaThumbPath,
		item.ImageWidth,
		item.ImageHeight,
		item.ByteSize,
		item.CharCount,
		item.OCRText,
		boolToInt(item.IsPinned),
		nullableInt64(item.PinboardID),
		boolToInt(item.IsSecret),
		nullableTimeNano(item.ExpiresAt),
		nullableTimeNano(item.DeletedAt),
		item.CreatedAt.UTC().UnixNano(),
		item.LastCopiedAt.UTC().UnixNano(),
	)
	if err != nil {
		return fmt.Errorf("storage: insert clip item: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("storage: clip last insert id: %w", err)
	}
	item.ID = id

	return upsertFTSTx(ctx, tx, item.ID, item.Title, item.ContentText, item.OCRText, item.SourceApp)
}

/**
 * hardDeleteIDs 在事务内彻底删除指定 ID 集合的数据库记录与 FTS 索引，
 * 计算零引用孤立媒体路径并在事务提交后立即物理删除对应磁盘文件。
 */
func (r *ClipRepository) hardDeleteIDs(ctx context.Context, ids []int64) (domain.CleanupResult, error) {
	result := domain.CleanupResult{
		DeletedIDs:        []int64{},
		RemovedMediaPaths: []string{},
		Count:             0,
	}
	if len(ids) == 0 {
		return result, nil
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return result, fmt.Errorf("storage: begin hard delete tx: %w", err)
	}

	deletedIDs := make([]int64, 0, len(ids))
	candidateMedia := make([]string, 0, len(ids)*2)
	mediaSeen := make(map[string]struct{}, len(ids)*2)

	for _, chunk := range chunkInt64s(ids, sqliteBatchChunkSize) {
		args := int64SliceToArgs(chunk)
		querySQL := fmt.Sprintf(
			`SELECT id, media_original_path, media_thumb_path FROM clip_items WHERE id IN (%s)`,
			makePlaceholders(len(chunk)),
		)
		rows, err := tx.QueryContext(ctx, querySQL, args...)
		if err != nil {
			_ = tx.Rollback()
			return result, fmt.Errorf("storage: inspect clips for hard delete: %w", err)
		}
		for rows.Next() {
			var id int64
			var origPath, thumbPath string
			if err := rows.Scan(&id, &origPath, &thumbPath); err != nil {
				rows.Close()
				_ = tx.Rollback()
				return result, fmt.Errorf("storage: scan clip for hard delete: %w", err)
			}
			deletedIDs = append(deletedIDs, id)
			for _, p := range []string{origPath, thumbPath} {
				p = strings.TrimSpace(p)
				if p == "" {
					continue
				}
				if _, ok := mediaSeen[p]; !ok {
					mediaSeen[p] = struct{}{}
					candidateMedia = append(candidateMedia, p)
				}
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			_ = tx.Rollback()
			return result, fmt.Errorf("storage: iterate clips for hard delete: %w", err)
		}
		rows.Close()
	}

	if len(deletedIDs) == 0 {
		_ = tx.Rollback()
		return result, nil
	}

	for _, chunk := range chunkInt64s(deletedIDs, sqliteBatchChunkSize) {
		args := int64SliceToArgs(chunk)
		placeholders := makePlaceholders(len(chunk))
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`DELETE FROM clip_items_fts WHERE rowid IN (%s)`, placeholders), args...); err != nil {
			_ = tx.Rollback()
			return result, fmt.Errorf("storage: delete fts rows: %w", err)
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`DELETE FROM clip_items WHERE id IN (%s)`, placeholders), args...); err != nil {
			_ = tx.Rollback()
			return result, fmt.Errorf("storage: delete clip rows: %w", err)
		}
	}

	unreferencedMedia := make([]string, 0, len(candidateMedia))
	for _, mediaPath := range candidateMedia {
		var refCount int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM clip_items WHERE media_original_path = ? OR media_thumb_path = ?`,
			mediaPath, mediaPath,
		).Scan(&refCount); err != nil {
			_ = tx.Rollback()
			return result, fmt.Errorf("storage: check remaining media references: %w", err)
		}
		if refCount == 0 {
			unreferencedMedia = append(unreferencedMedia, mediaPath)
		}
	}

	if err := tx.Commit(); err != nil {
		return result, fmt.Errorf("storage: commit hard delete tx: %w", err)
	}

	removedPaths, removeErr := r.removeMediaFiles(unreferencedMedia)
	result.DeletedIDs = deletedIDs
	result.RemovedMediaPaths = removedPaths
	result.Count = len(deletedIDs)
	return result, removeErr
}

/**
 * removeMediaFiles 物理删除已确认零引用的磁盘原图与缩略图文件。
 */
func (r *ClipRepository) removeMediaFiles(paths []string) ([]string, error) {
	if len(paths) == 0 {
		return []string{}, nil
	}
	if r.media != nil {
		return r.media.DeleteFiles(paths)
	}
	removed := make([]string, 0, len(paths))
	var firstErr error
	for _, p := range paths {
		if err := os.Remove(p); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if firstErr == nil {
				firstErr = fmt.Errorf("storage: remove file %s: %w", p, err)
			}
			continue
		}
		removed = append(removed, p)
	}
	return removed, firstErr
}

/**
 * queryIDs 执行只返回单列整数主键列表的查询辅助函数。
 */
func (r *ClipRepository) queryIDs(ctx context.Context, sqlStr string, args ...any) ([]int64, error) {
	rows, err := r.db.QueryContext(ctx, sqlStr, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	ids := make([]int64, 0)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

/**
 * upsertFTSTx 在事务内同步更新指定主键对应的 FTS5 分词检索行。
 */
func upsertFTSTx(ctx context.Context, tx *sql.Tx, id int64, title, contentText, ocrText, sourceApp string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM clip_items_fts WHERE rowid = ?`, id); err != nil {
		return fmt.Errorf("storage: clear fts row %d: %w", id, err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO clip_items_fts (rowid, title, content_text, ocr_text, source_app) VALUES (?, ?, ?, ?, ?)`,
		id,
		TokenizeForFTS(title),
		TokenizeForFTS(contentText),
		TokenizeForFTS(ocrText),
		TokenizeForFTS(sourceApp),
	); err != nil {
		return fmt.Errorf("storage: insert fts row %d: %w", id, err)
	}
	return nil
}

/**
 * mergeDeduplicatedClip 合并哈希去重命中的新旧记录，刷新最近复制时间并按需补充缺失元数据。
 */
func mergeDeduplicatedClip(existing domain.ClipItem, incoming domain.ClipItem, now time.Time) domain.ClipItem {
	merged := existing
	if !incoming.LastCopiedAt.IsZero() {
		merged.LastCopiedAt = incoming.LastCopiedAt.UTC()
	} else {
		merged.LastCopiedAt = now
	}

	if merged.Title == "" && incoming.Title != "" {
		merged.Title = incoming.Title
	}
	if merged.RichHTML == "" && incoming.RichHTML != "" {
		merged.RichHTML = incoming.RichHTML
	}
	if merged.OCRText == "" && incoming.OCRText != "" {
		merged.OCRText = incoming.OCRText
	}
	if incoming.SourceApp != "" {
		merged.SourceApp = incoming.SourceApp
	}
	if incoming.SourceBundleID != "" {
		merged.SourceBundleID = incoming.SourceBundleID
	}
	if incoming.SourceType.Valid() {
		merged.SourceType = incoming.SourceType
	}
	if merged.MediaOriginalPath == "" && incoming.MediaOriginalPath != "" {
		merged.MediaOriginalPath = incoming.MediaOriginalPath
	}
	if merged.MediaThumbPath == "" && incoming.MediaThumbPath != "" {
		merged.MediaThumbPath = incoming.MediaThumbPath
	}
	if merged.ImageWidth == 0 && incoming.ImageWidth > 0 {
		merged.ImageWidth = incoming.ImageWidth
	}
	if merged.ImageHeight == 0 && incoming.ImageHeight > 0 {
		merged.ImageHeight = incoming.ImageHeight
	}
	if merged.ByteSize == 0 && incoming.ByteSize > 0 {
		merged.ByteSize = incoming.ByteSize
	}
	if merged.CharCount == 0 && incoming.CharCount > 0 {
		merged.CharCount = incoming.CharCount
	}
	if merged.PinboardID == nil && incoming.PinboardID != nil {
		idCopy := *incoming.PinboardID
		merged.PinboardID = &idCopy
	}
	if incoming.IsSecret {
		merged.IsSecret = true
	}
	if incoming.ExpiresAt != nil {
		exp := incoming.ExpiresAt.UTC()
		merged.ExpiresAt = &exp
	}
	return merged
}

const selectClipColumns = `
SELECT
	id, content_type, title, content_text, rich_html, content_hash,
	source_app, source_bundle_id, source_type,
	media_original_path, media_thumb_path, image_width, image_height,
	byte_size, char_count, ocr_text,
	is_pinned, pinboard_id, is_secret,
	expires_at, deleted_at, created_at, last_copied_at`

const selectClipColumnsAliased = `
SELECT
	c.id, c.content_type, c.title, c.content_text, c.rich_html, c.content_hash,
	c.source_app, c.source_bundle_id, c.source_type,
	c.media_original_path, c.media_thumb_path, c.image_width, c.image_height,
	c.byte_size, c.char_count, c.ocr_text,
	c.is_pinned, c.pinboard_id, c.is_secret,
	c.expires_at, c.deleted_at, c.created_at, c.last_copied_at`

/**
 * rowScanner 统一抽象 *sql.Row 与 *sql.Rows 的 Scan 方法，减少重复扫描代码。
 */
type rowScanner interface {
	Scan(dest ...any) error
}

/**
 * scanClipItem 将单行数据库查询结果映射为 domain.ClipItem。
 */
func scanClipItem(scanner rowScanner) (domain.ClipItem, error) {
	var item domain.ClipItem
	var contentType, sourceType string
	var isPinned, isSecret int
	var pinboardID, expiresAt, deletedAt sql.NullInt64
	var createdAt, lastCopiedAt int64

	err := scanner.Scan(
		&item.ID,
		&contentType,
		&item.Title,
		&item.ContentText,
		&item.RichHTML,
		&item.ContentHash,
		&item.SourceApp,
		&item.SourceBundleID,
		&sourceType,
		&item.MediaOriginalPath,
		&item.MediaThumbPath,
		&item.ImageWidth,
		&item.ImageHeight,
		&item.ByteSize,
		&item.CharCount,
		&item.OCRText,
		&isPinned,
		&pinboardID,
		&isSecret,
		&expiresAt,
		&deletedAt,
		&createdAt,
		&lastCopiedAt,
	)
	if err != nil {
		return domain.ClipItem{}, err
	}

	item.ContentType = domain.ContentType(contentType)
	item.SourceType = domain.SourceType(sourceType)
	item.IsPinned = isPinned != 0
	item.IsSecret = isSecret != 0
	if pinboardID.Valid {
		v := pinboardID.Int64
		item.PinboardID = &v
	}
	if expiresAt.Valid {
		t := time.Unix(0, expiresAt.Int64).UTC()
		item.ExpiresAt = &t
	}
	if deletedAt.Valid {
		t := time.Unix(0, deletedAt.Int64).UTC()
		item.DeletedAt = &t
	}
	item.CreatedAt = time.Unix(0, createdAt).UTC()
	item.LastCopiedAt = time.Unix(0, lastCopiedAt).UTC()
	return item, nil
}

/**
 * scanClipItemWithTotal 将附带窗口总数列（COUNT(*) OVER()）的查询行映射为 domain.ClipItem 与命中总数。
 */
func scanClipItemWithTotal(scanner rowScanner) (domain.ClipItem, int, error) {
	var item domain.ClipItem
	var contentType, sourceType string
	var isPinned, isSecret int
	var pinboardID, expiresAt, deletedAt sql.NullInt64
	var createdAt, lastCopiedAt int64
	var total int

	err := scanner.Scan(
		&item.ID,
		&contentType,
		&item.Title,
		&item.ContentText,
		&item.RichHTML,
		&item.ContentHash,
		&item.SourceApp,
		&item.SourceBundleID,
		&sourceType,
		&item.MediaOriginalPath,
		&item.MediaThumbPath,
		&item.ImageWidth,
		&item.ImageHeight,
		&item.ByteSize,
		&item.CharCount,
		&item.OCRText,
		&isPinned,
		&pinboardID,
		&isSecret,
		&expiresAt,
		&deletedAt,
		&createdAt,
		&lastCopiedAt,
		&total,
	)
	if err != nil {
		return domain.ClipItem{}, 0, err
	}

	item.ContentType = domain.ContentType(contentType)
	item.SourceType = domain.SourceType(sourceType)
	item.IsPinned = isPinned != 0
	item.IsSecret = isSecret != 0
	if pinboardID.Valid {
		v := pinboardID.Int64
		item.PinboardID = &v
	}
	if expiresAt.Valid {
		t := time.Unix(0, expiresAt.Int64).UTC()
		item.ExpiresAt = &t
	}
	if deletedAt.Valid {
		t := time.Unix(0, deletedAt.Int64).UTC()
		item.DeletedAt = &t
	}
	item.CreatedAt = time.Unix(0, createdAt).UTC()
	item.LastCopiedAt = time.Unix(0, lastCopiedAt).UTC()
	return item, total, nil
}

/**
 * scanPinboard 将单行数据库查询结果映射为 domain.Pinboard。
 */
func scanPinboard(scanner rowScanner) (domain.Pinboard, error) {
	var board domain.Pinboard
	var isSystem, isEncrypted int
	var createdAt, updatedAt int64

	err := scanner.Scan(
		&board.ID,
		&board.Name,
		&board.ColorToken,
		&board.SortOrder,
		&isSystem,
		&board.SmartRuleJSON,
		&isEncrypted,
		&createdAt,
		&updatedAt,
	)
	if err != nil {
		return domain.Pinboard{}, err
	}
	board.IsSystem = isSystem != 0
	board.IsEncrypted = isEncrypted != 0
	board.CreatedAt = time.Unix(0, createdAt).UTC()
	board.UpdatedAt = time.Unix(0, updatedAt).UTC()
	return board, nil
}

/**
 * timeRangeCutoffNano 根据筛选时间范围返回对应的起始 UTC 纳秒时间戳。
 */
func timeRangeCutoffNano(tr domain.TimeRange, now time.Time) (int64, bool) {
	switch tr {
	case "", domain.TimeRangeAll:
		return 0, false
	case domain.TimeRangeToday:
		localNow := now.In(time.Local)
		startOfDay := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, localNow.Location())
		return startOfDay.UTC().UnixNano(), true
	case domain.TimeRangeLast7Days:
		return now.UTC().Add(-7 * 24 * time.Hour).UnixNano(), true
	case domain.TimeRangeLast30Days:
		return now.UTC().Add(-30 * 24 * time.Hour).UnixNano(), true
	default:
		return 0, false
	}
}

/**
 * escapeLikePattern 对 SQL LIKE 模式中的通配符与转义符执行转义。
 */
func escapeLikePattern(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return s
}

/**
 * boolToInt 将布尔值转换为 SQLite 整型标志位（0 或 1）。
 */
func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

/**
 * nullableInt64 将可选 int64 指针转换为 SQL 参数值。
 */
func nullableInt64(v *int64) any {
	if v == nil {
		return nil
	}
	return *v
}

/**
 * nullableTimeNano 将可选时间指针转换为 UTC 纳秒整型 SQL 参数值。
 */
func nullableTimeNano(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC().UnixNano()
}

/**
 * dedupePositiveIDs 过滤非正主键并按原始顺序去重。
 */
func dedupePositiveIDs(ids []int64) []int64 {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[int64]struct{}, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

/**
 * chunkInt64s 按指定批次大小切分整型主键切片。
 */
func chunkInt64s(ids []int64, size int) [][]int64 {
	if len(ids) == 0 {
		return nil
	}
	chunks := make([][]int64, 0, (len(ids)+size-1)/size)
	for start := 0; start < len(ids); start += size {
		end := min(start+size, len(ids))
		chunks = append(chunks, ids[start:end])
	}
	return chunks
}

/**
 * int64SliceToArgs 将 int64 切片转换为 database/sql 可变参数切片。
 */
func int64SliceToArgs(ids []int64) []any {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return args
}

/**
 * makePlaceholders 生成指定数量的逗号分隔 SQL 占位符（如 ?,?,?）。
 */
func makePlaceholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.Repeat("?,", n-1) + "?"
}
