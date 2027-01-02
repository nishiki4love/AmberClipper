package storage

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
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

	/** janitor 负责失去引用的媒体文件，见 residueJanitor。 */
	janitor *residueJanitor
}

/**
 * NewClipRepository 创建绑定 SQLite 连接与可选媒体目录管理器的剪贴板仓储实例。
 */
func NewClipRepository(db *sql.DB, media *MediaStore) *ClipRepository {
	return &ClipRepository{
		db:    db,
		media: media,
		nowFn: time.Now,

		janitor: newResidueJanitor(db, media),
	}
}

/**
 * Create 插入一条新的剪贴板或截图记录，回填生成的主键 ID，并同步更新 FTS5 全文索引。
 */
func (r *ClipRepository) Create(ctx context.Context, item *domain.ClipItem) error {
	if err := r.validateNewItem(item); err != nil {
		return err
	}

	savedMedia := []string{item.MediaOriginalPath, item.MediaThumbPath}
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
	r.janitor.unlease(savedMedia...)
	return nil
}

/**
 * CreateBatch 在单个事务内批量插入多条记录并同步写入 FTS5 索引，适用于数据迁移或大样本压测初始化。
 */
func (r *ClipRepository) CreateBatch(ctx context.Context, items []*domain.ClipItem) error {
	if len(items) == 0 {
		return nil
	}
	savedMedia := make([][2]string, 0, len(items))
	for _, item := range items {
		if err := r.validateNewItem(item); err != nil {
			return err
		}
		savedMedia = append(savedMedia, [2]string{item.MediaOriginalPath, item.MediaThumbPath})
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("storage: begin batch create tx: %w", err)
	}
	insert, err := prepareClipInsert(ctx, tx)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	defer insert.close()
	for _, item := range items {
		if err := r.insertClipWith(ctx, tx, insert, item); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: commit batch create tx: %w", err)
	}
	for _, m := range savedMedia {
		r.janitor.unlease(m[0], m[1])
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
 * 密文行只允许改动置顶、来源、时间等元数据；正文、密文载荷、媒体、哈希与分组必须与库内一致，
 * 否则返回 domain.ErrEncryptedItemImmutable。明文行也不能借此标记为加密或移入私密分组。
 * 图片换成新文件后，不再被任何条目引用的旧文件会随之删除；删除失败不影响本次更新，下次启动会补清。
 */
func (r *ClipRepository) Update(ctx context.Context, item *domain.ClipItem) error {
	if item == nil || item.ID <= 0 {
		return fmt.Errorf("%w: invalid clip item id", domain.ErrInvalidArgument)
	}
	return r.updateInTx(ctx, func(*sql.Tx) (*domain.ClipItem, error) { return item, nil })
}

/**
 * UpdateIfMatch 在同一事务内核对基线并写入，契约见 domain.ClipRepository。
 */
func (r *ClipRepository) UpdateIfMatch(
	ctx context.Context, id int64, match func(current domain.ClipItem) bool, edit func(item *domain.ClipItem),
) (*domain.ClipItem, error) {
	var written *domain.ClipItem
	err := r.updateInTx(ctx, func(tx *sql.Tx) (*domain.ClipItem, error) {
		item, err := scanClipItem(tx.QueryRowContext(ctx, selectClipColumns+` FROM clip_items WHERE id = ?`, id))
		switch {
		case errors.Is(err, sql.ErrNoRows) || err == nil && item.DeletedAt != nil:
			return nil, domain.ErrNotFound
		case err != nil:
			return nil, fmt.Errorf("storage: load clip %d for conditional update: %w", id, err)
		case item.IsEncrypted:
			return nil, domain.ErrEncryptedItemImmutable
		case !match(item):
			return nil, domain.ErrItemChanged
		}
		edit(&item)
		item.ID = id
		written = &item
		return written, nil
	})
	if err != nil {
		return nil, err
	}
	return written, nil
}

/** validateClipUpdate 检查更新内容并补齐默认值。 */
func (r *ClipRepository) validateClipUpdate(item *domain.ClipItem) error {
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
	return nil
}

/** updateInTx 写入 load 在事务内给出的行。load 返回错误时放弃整个事务。 */
func (r *ClipRepository) updateInTx(ctx context.Context, load func(tx *sql.Tx) (*domain.ClipItem, error)) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("storage: begin update tx: %w", err)
	}
	item, err := load(tx)
	if err == nil {
		err = r.validateClipUpdate(item)
	}
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	savedMedia := []string{item.MediaOriginalPath, item.MediaThumbPath}
	r.media.adopt(&item.MediaOriginalPath, &item.MediaThumbPath)
	existing, err := guardClipUpdateTx(ctx, tx, item)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	if item.ContextApp == "" && item.ContextBundleID == "" {
		item.ContextApp, item.ContextBundleID = existing.ContextApp, existing.ContextBundleID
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
			context_app = ?,
			context_bundle_id = ?,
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
			is_encrypted = ?,
			encrypted_payload = ?,
			media_encrypted = ?,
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
		item.ContextApp,
		item.ContextBundleID,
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
		boolToInt(item.IsEncrypted),
		nullableBytes(item.EncryptedPayload),
		boolToInt(item.MediaEncrypted),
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

	if item.IsEncrypted {
		if err := deleteFTSTx(ctx, tx, item.ID); err != nil {
			_ = tx.Rollback()
			return err
		}
	} else {
		if err := upsertFTSTx(ctx, tx, item.ID, item.Title, item.ContentText, item.OCRText, item.SourceApp); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	var replaced []string
	if existing.MediaOriginalPath != item.MediaOriginalPath || existing.MediaThumbPath != item.MediaThumbPath {
		replaced, err = releaseMediaTx(ctx, tx, []string{existing.MediaOriginalPath, existing.MediaThumbPath})
		if err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: commit update tx: %w", err)
	}
	r.janitor.unlease(savedMedia...)
	r.dropReplacedMedia(ctx, replaced, item.MediaOriginalPath, item.MediaThumbPath)
	return nil
}

/**
 * dropReplacedMedia 在新文件确实落盘之后删除被替换的旧文件。
 * 任一步失败都保留旧文件与登记，由下次启动补清，绝不冒两份都丢的风险。
 */
func (r *ClipRepository) dropReplacedMedia(ctx context.Context, replaced []string, current ...string) {
	if len(replaced) == 0 {
		return
	}
	for _, p := range uniquePaths(current) {
		if syncPath(p) != nil || syncPath(filepath.Dir(p)) != nil {
			return
		}
	}
	_, _ = r.janitor.settle(context.WithoutCancel(ctx), replaced, true)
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
	var isEncrypted int
	err = tx.QueryRowContext(ctx,
		`SELECT content_text, ocr_text, source_app, is_encrypted FROM clip_items WHERE id = ?`,
		id,
	).Scan(&contentText, &ocrText, &sourceApp, &isEncrypted)
	if err != nil {
		_ = tx.Rollback()
		if errors.Is(err, sql.ErrNoRows) {
			return domain.ErrNotFound
		}
		return fmt.Errorf("storage: load clip for title update: %w", err)
	}
	if isEncrypted != 0 {
		_ = tx.Rollback()
		return domain.ErrEncryptedItemImmutable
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
	return r.updateOCRText(ctx, id, "", ocrText)
}

/**
 * UpdateOCRTextIfHash 仅在条目内容仍是 contentHash 时回写识别文本，否则返回 domain.ErrNotFound。
 * 识别耗时较长，期间图片可能已被打码覆盖，此时回写旧结果会让被遮住的文字重新可见、可搜。
 */
func (r *ClipRepository) UpdateOCRTextIfHash(ctx context.Context, id int64, contentHash, ocrText string) error {
	if strings.TrimSpace(contentHash) == "" {
		return fmt.Errorf("%w: empty content hash", domain.ErrInvalidArgument)
	}
	return r.updateOCRText(ctx, id, contentHash, ocrText)
}

func (r *ClipRepository) updateOCRText(ctx context.Context, id int64, wantHash, ocrText string) error {
	if id <= 0 {
		return domain.ErrNotFound
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("storage: begin update ocr tx: %w", err)
	}

	var title, contentText, sourceApp, hash string
	var isEncrypted int
	err = tx.QueryRowContext(ctx,
		`SELECT title, content_text, source_app, content_hash, is_encrypted FROM clip_items WHERE id = ?`,
		id,
	).Scan(&title, &contentText, &sourceApp, &hash, &isEncrypted)
	if err != nil {
		_ = tx.Rollback()
		if errors.Is(err, sql.ErrNoRows) {
			return domain.ErrNotFound
		}
		return fmt.Errorf("storage: load clip for ocr update: %w", err)
	}
	if isEncrypted != 0 {
		_ = tx.Rollback()
		return domain.ErrEncryptedItemImmutable
	}
	if wantHash != "" && hash != wantHash {
		_ = tx.Rollback()
		return domain.ErrNotFound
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
 * AssignPinboard 将指定记录归类到目标普通分组，传入 nil 表示移出当前分组。
 * 密文行绑定所属分组的密钥，单独改动分组会让它永久无法解密；明文行直接进入私密分组会让明文留在磁盘。
 * 两种情况都返回 domain.ErrEncryptedItemImmutable，应改用 VaultService 的加密与移出接口。
 */
func (r *ClipRepository) AssignPinboard(ctx context.Context, id int64, pinboardID *int64) error {
	if id <= 0 {
		return domain.ErrNotFound
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("storage: begin assign pinboard tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	encrypted, currentBoard, err := clipEncryptionStateTx(ctx, tx, id)
	if err != nil {
		return err
	}
	if encrypted {
		if sameOptionalID(currentBoard, pinboardID) {
			return nil
		}
		return domain.ErrEncryptedItemImmutable
	}
	if pinboardID != nil {
		boardEncrypted, err := pinboardEncryptedTx(ctx, tx, *pinboardID)
		if err != nil {
			return err
		}
		if boardEncrypted {
			return domain.ErrEncryptedItemImmutable
		}
	}

	if _, err := tx.ExecContext(ctx, `UPDATE clip_items SET pinboard_id = ? WHERE id = ?`, nullableInt64(pinboardID), id); err != nil {
		return fmt.Errorf("storage: assign pinboard: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: commit assign pinboard tx: %w", err)
	}
	return nil
}

/**
 * LatestByCopiedAt 按最近复制时间降序返回最新一条未删除的明文记录（忽略置顶排序）。
 * 密文行没有可粘贴的正文，跳过后直贴取到的是最近一条可用内容。
 * 实现该可选方法后，全局无面板纯文本直贴（⌘⌥⇧V）可直接走索引 O(1) 命中。
 */
func (r *ClipRepository) LatestByCopiedAt(ctx context.Context) (*domain.ClipItem, error) {
	row := r.db.QueryRowContext(ctx,
		selectClipColumns+` FROM clip_items WHERE deleted_at IS NULL AND is_encrypted = 0 ORDER BY last_copied_at DESC, id DESC LIMIT 1`,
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
 * FindByHash 按内容哈希查找最新一条未删除的已有明文记录，不存在时返回 domain.ErrNotFound。
 * 密文行永不命中：命中会把刚复制的内容静默并入锁定分组，还会把密文媒体路径交给明文条目。
 * 采集方会直接沿用命中图片的媒体路径写入新条目，因此返回前同样占用这些文件，规则与 MediaStore.SaveImage 一致；
 * 文件已经不在磁盘上时视为未命中，让调用方重新落盘。
 */
func (r *ClipRepository) FindByHash(ctx context.Context, contentHash string) (*domain.ClipItem, error) {
	trimmed := strings.TrimSpace(contentHash)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: empty content hash", domain.ErrInvalidArgument)
	}
	row := r.db.QueryRowContext(ctx,
		selectClipByHash,
		trimmed,
	)
	item, err := scanClipItem(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("storage: find clip by hash: %w", err)
	}
	if item.MediaOriginalPath != "" {
		r.janitor.lease(item.MediaOriginalPath, item.MediaThumbPath)
		if !fileExistsNonEmpty(item.MediaOriginalPath) {
			r.janitor.unlease(item.MediaOriginalPath, item.MediaThumbPath)
			return nil, domain.ErrNotFound
		}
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

	savedMedia := []string{item.MediaOriginalPath, item.MediaThumbPath}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("storage: begin upsert tx: %w", err)
	}
	r.media.adopt(&item.MediaOriginalPath, &item.MediaThumbPath)

	// 自动归类依赖缓存，分组刚改成私密时可能仍指向旧目标。此处只放弃归类，不丢弃刚复制的内容。
	if item.PinboardID != nil {
		boardEncrypted, lookupErr := pinboardEncryptedTx(ctx, tx, *item.PinboardID)
		if lookupErr != nil && !errors.Is(lookupErr, domain.ErrNotFound) {
			_ = tx.Rollback()
			return false, lookupErr
		}
		if boardEncrypted {
			item.PinboardID = nil
		}
	}

	row := tx.QueryRowContext(ctx,
		selectClipByHash,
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
		r.janitor.unlease(savedMedia...)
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
			context_app = ?,
			context_bundle_id = ?,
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
		merged.ContextApp,
		merged.ContextBundleID,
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

	// 重复复制通常只刷新时间，索引内容不变时不重写：secure-delete 下改写一行索引要数毫秒。
	if merged.Title != existing.Title || merged.OCRText != existing.OCRText || merged.SourceApp != existing.SourceApp {
		if err := upsertFTSTx(ctx, tx, merged.ID, merged.Title, merged.ContentText, merged.OCRText, merged.SourceApp); err != nil {
			_ = tx.Rollback()
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("storage: commit upsert update tx: %w", err)
	}
	r.janitor.unlease(savedMedia...)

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

	if query.OnlyDeleted {
		conditions = append(conditions, "c.deleted_at IS NOT NULL")
	} else if !query.IncludeDeleted {
		conditions = append(conditions, "c.deleted_at IS NULL")
	}
	if query.ExcludeEncryptedLocked {
		conditions = append(conditions, "c.is_encrypted = 0")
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
	 * 采用延迟物化 CTE：先仅收集轻量排序键完成单次 FTS5 匹配、总数统计与 Top-K 分页裁剪，
	 * 最后仅对当前页的至多 limit 条记录回表读取全部 23 列，显著降低高命中查询的内存拷贝与排序开销。
	 * 当 query.OnlyDeleted 为 true 时，走 idx_clip_items_trash 按 deleted_at DESC, id DESC 排序。
	 */
	var listSQL string
	if query.OnlyDeleted {
		listSQL = "WITH matched AS MATERIALIZED (" +
			"SELECT c.id, c.deleted_at " + fromClause.String() + whereSQL +
			") " +
			selectClipColumnsAliased + ", (SELECT COUNT(*) FROM matched) AS total_count " +
			"FROM (SELECT id, deleted_at FROM matched ORDER BY deleted_at DESC, id DESC LIMIT ? OFFSET ?) p " +
			"INNER JOIN clip_items c ON c.id = p.id " +
			"ORDER BY p.deleted_at DESC, p.id DESC"
	} else {
		listSQL = "WITH matched AS MATERIALIZED (" +
			"SELECT c.id, c.is_pinned, c.last_copied_at " + fromClause.String() + whereSQL +
			") " +
			selectClipColumnsAliased + ", (SELECT COUNT(*) FROM matched) AS total_count " +
			"FROM (SELECT id, is_pinned, last_copied_at FROM matched ORDER BY is_pinned DESC, last_copied_at DESC, id DESC LIMIT ? OFFSET ?) p " +
			"INNER JOIN clip_items c ON c.id = p.id " +
			"ORDER BY p.is_pinned DESC, p.last_copied_at DESC, p.id DESC"
	}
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
	// 全部历史不展示密文行，定位与排位都要使用同一口径，否则页码会偏移。
	err := r.db.QueryRowContext(ctx,
		`SELECT is_pinned, last_copied_at, deleted_at FROM clip_items WHERE id = ? AND is_encrypted = 0`,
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
		WHERE deleted_at IS NULL AND is_encrypted = 0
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

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("storage: begin soft delete tx: %w", err)
	}
	if err := softDeleteIDsTx(ctx, tx, uniqueIDs, deletedAt); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: commit soft delete tx: %w", err)
	}
	return nil
}

/**
 * softDeleteIDsTx 在调用方事务内把仍可见的记录标记为已删除。
 */
func softDeleteIDsTx(ctx context.Context, tx *sql.Tx, ids []int64, deletedAt time.Time) error {
	for _, chunk := range chunkInt64s(ids, sqliteBatchChunkSize) {
		args := append([]any{deletedAt.UTC().UnixNano()}, int64SliceToArgs(chunk)...)
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(
			`UPDATE clip_items SET deleted_at = ? WHERE id IN (%s) AND deleted_at IS NULL`,
			makePlaceholders(len(chunk)),
		), args...); err != nil {
			return fmt.Errorf("storage: soft delete clips: %w", err)
		}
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
 * 这是用户的主动删除，仍然可见的条目会留下墓碑，让其他设备一并删除。
 */
func (r *ClipRepository) HardDelete(ctx context.Context, ids []int64) (domain.CleanupResult, error) {
	return r.hardDeleteIDs(ctx, dedupePositiveIDs(ids), true)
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
	return r.hardDeleteIDs(ctx, ids, false)
}

/**
 * CountTrash 统计当前位于本地 24 小时回收站中的软删除记录总数。
 * 该查询直接命中 idx_clip_items_trash 部分索引，开销极低。
 */
func (r *ClipRepository) CountTrash(ctx context.Context) (int64, error) {
	var count int64
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM clip_items WHERE deleted_at IS NOT NULL`).Scan(&count); err != nil {
		return 0, fmt.Errorf("storage: count trash clips: %w", err)
	}
	return count, nil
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
	return r.hardDeleteIDs(ctx, ids, false)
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
	return r.hardDeleteIDs(ctx, ids, false)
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

	return r.hardDeleteIDs(ctx, orderedIDs, false)
}

/**
 * ListPinboards 按 SortOrder 升序、主键升序返回全部系统预置与自定义分组。
 */
func (r *ClipRepository) ListPinboards(ctx context.Context) ([]domain.Pinboard, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, name, color_token, sort_order, is_system, smart_rule_json, smart_rule_version, auto_apply_enabled, is_encrypted, vault_id, created_at, updated_at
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
		SELECT id, name, color_token, sort_order, is_system, smart_rule_json, smart_rule_version, auto_apply_enabled, is_encrypted, vault_id, created_at, updated_at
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
		INSERT INTO pinboards (name, color_token, sort_order, is_system, smart_rule_json, smart_rule_version, auto_apply_enabled, is_encrypted, vault_id, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		board.Name,
		board.ColorToken,
		board.SortOrder,
		boolToInt(board.IsSystem),
		board.SmartRuleJSON,
		board.SmartRuleVersion,
		boolToInt(board.AutoApplyEnabled),
		boolToInt(board.IsEncrypted),
		nullableInt64(board.VaultID),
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

	// 已绑定加密库的分组以 encrypted_vaults 为准。界面持有的旧快照改名时不得顺带解除加密标记或恢复自动归类。
	var vaultID int64
	err := r.db.QueryRowContext(ctx, `SELECT id FROM encrypted_vaults WHERE pinboard_id = ?`, board.ID).Scan(&vaultID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("storage: check pinboard %d vault: %w", board.ID, err)
	}
	if err == nil {
		board.IsEncrypted = true
		board.VaultID = &vaultID
		board.AutoApplyEnabled = false
		board.SmartRuleJSON = ""
		board.SmartRuleVersion = 0
	}

	res, err := r.db.ExecContext(ctx, `
		UPDATE pinboards SET
			name = ?,
			color_token = ?,
			sort_order = ?,
			smart_rule_json = ?,
			smart_rule_version = ?,
			auto_apply_enabled = ?,
			is_encrypted = ?,
			vault_id = ?,
			updated_at = ?
		WHERE id = ?
	`,
		board.Name,
		board.ColorToken,
		board.SortOrder,
		board.SmartRuleJSON,
		board.SmartRuleVersion,
		boolToInt(board.AutoApplyEnabled),
		boolToInt(board.IsEncrypted),
		nullableInt64(board.VaultID),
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
 * encrypted_vaults 会随分组级联删除，密文条目此后再也无法解密：deleteItems 为 true 时连同 .enc 文件永久删除，
 * 为 false 且仍有密文条目（含回收站）时返回 domain.ErrVaultNotEmpty，调用方应先执行 VaultService.ReleaseVault。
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

	encryptedIDs, err := queryIDsTx(ctx, tx, `SELECT id FROM clip_items WHERE pinboard_id = ? AND is_encrypted = 1`, id)
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("storage: list encrypted items of pinboard %d: %w", id, err)
	}
	if len(encryptedIDs) > 0 && !deleteItems {
		_ = tx.Rollback()
		return domain.ErrVaultNotEmpty
	}
	_, encryptedMedia, err := hardDeleteIDsTx(ctx, tx, encryptedIDs)
	if err != nil {
		_ = tx.Rollback()
		return err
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
	_, err = r.janitor.settle(context.WithoutCancel(ctx), encryptedMedia, false)
	return err
}

/**
 * TopSourceApps 按未删除记录出现频次降序返回前 limit（默认 6）个高频来源应用统计。
 * 密文行不计入，否则在锁定状态下也能从来源筛选看出私密分组里有哪些应用的内容。
 */
func (r *ClipRepository) TopSourceApps(ctx context.Context, limit int) ([]domain.SourceAppStat, error) {
	if limit <= 0 {
		limit = 6
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT source_app, source_bundle_id, COUNT(*) AS cnt
		FROM clip_items
		WHERE deleted_at IS NULL AND is_encrypted = 0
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
	normalizeContext(item)
	return nil
}

/**
 * normalizeContext 在入库时补齐条目产生时所在的应用。剪贴板条目的来源应用就是当时的前台应用，
 * 截图则由采集方在遮罩弹出之前单独记录。敏感凭证与密文行不参与关联，也不保留该信息。
 */
func normalizeContext(item *domain.ClipItem) {
	if item.IsSecret || item.IsEncrypted {
		item.ContextApp, item.ContextBundleID = "", ""
		return
	}
	item.ContextApp, item.ContextBundleID = item.EffectiveContext()
}

const insertClipSQL = `
		INSERT INTO clip_items (
			content_type, title, content_text, rich_html, content_hash,
			source_app, source_bundle_id, source_type, context_app, context_bundle_id,
			media_original_path, media_thumb_path, image_width, image_height,
			byte_size, char_count, ocr_text,
			is_pinned, pinboard_id, is_secret,
			is_encrypted, encrypted_payload, media_encrypted,
			expires_at, deleted_at, created_at, last_copied_at,
			sync_uuid, sync_version, sync_updated_at, sync_origin_device, sync_dirty
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ` + sqlDeviceID + `, ?)`

/**
 * insertClipTx 在给定事务内向 clip_items 与 clip_items_fts 原子写入记录并回填 item.ID。
 */
func (r *ClipRepository) insertClipTx(ctx context.Context, tx *sql.Tx, item *domain.ClipItem) error {
	insert, err := prepareClipInsert(ctx, tx)
	if err != nil {
		return err
	}
	defer insert.close()
	return r.insertClipWith(ctx, tx, insert, item)
}

/**
 * clipInsert 为一次事务内复用的插入语句。编译 clip_items 的插入要一并解析表上的触发器，批量写入时逐条编译代价很高。
 */
type clipInsert struct {
	clip, fts *sql.Stmt
}

func prepareClipInsert(ctx context.Context, tx *sql.Tx) (clipInsert, error) {
	clip, err := tx.PrepareContext(ctx, insertClipSQL)
	if err != nil {
		return clipInsert{}, fmt.Errorf("storage: prepare clip insert: %w", err)
	}
	fts, err := tx.PrepareContext(ctx, insertFTSSQL)
	if err != nil {
		_ = clip.Close()
		return clipInsert{}, fmt.Errorf("storage: prepare fts insert: %w", err)
	}
	return clipInsert{clip: clip, fts: fts}, nil
}

func (i clipInsert) close() {
	_ = i.clip.Close()
	_ = i.fts.Close()
}

/**
 * insertClipWith 使用已编译的语句写入单条记录。
 */
func (r *ClipRepository) insertClipWith(ctx context.Context, tx *sql.Tx, insert clipInsert, item *domain.ClipItem) error {
	if item.IsEncrypted {
		item.Title = ""
		item.ContentText = ""
		item.RichHTML = ""
		item.OCRText = ""
	} else if err := rejectEncryptedBoardTx(ctx, tx, item.PinboardID); err != nil {
		return err
	}
	r.media.adopt(&item.MediaOriginalPath, &item.MediaThumbPath)
	// 主要写入路径直接给出同步元数据，省去新增触发器的一次回写；绕过仓储的插入仍由触发器补齐，两处规则必须一致。
	uuid, err := newSyncUUID()
	if err != nil {
		return err
	}
	syncable := boolToInt(item.DeletedAt == nil && !item.IsSecret && !item.IsEncrypted)
	res, err := insert.clip.ExecContext(ctx,
		string(item.ContentType),
		item.Title,
		item.ContentText,
		item.RichHTML,
		item.ContentHash,
		item.SourceApp,
		item.SourceBundleID,
		string(item.SourceType),
		item.ContextApp,
		item.ContextBundleID,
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
		boolToInt(item.IsEncrypted),
		nullableBytes(item.EncryptedPayload),
		boolToInt(item.MediaEncrypted),
		nullableTimeNano(item.ExpiresAt),
		nullableTimeNano(item.DeletedAt),
		item.CreatedAt.UTC().UnixNano(),
		item.LastCopiedAt.UTC().UnixNano(),
		uuid, syncable, r.nowFn().UTC().UnixNano(), syncable,
	)
	if err != nil {
		return fmt.Errorf("storage: insert clip item: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("storage: clip last insert id: %w", err)
	}
	item.ID = id

	if item.IsEncrypted {
		return deleteFTSTx(ctx, tx, item.ID)
	}
	// 主键自增且不复用，新行不可能已有索引，省去先删后插。
	if _, err := insert.fts.ExecContext(ctx, ftsArgs(item.ID, item.Title, item.ContentText, item.OCRText, item.SourceApp)...); err != nil {
		return fmt.Errorf("storage: insert fts row %d: %w", item.ID, err)
	}
	return nil
}

/**
 * hardDeleteIDs 在事务内彻底删除指定 ID 集合的数据库记录与 FTS 索引，
 * 计算零引用孤立媒体路径并在事务提交后立即物理删除对应磁盘文件。
 * @param byUser 为 true 时先把仍可见的条目标记为已删除，由触发器写入墓碑；保留策略与到期销毁只影响本机，传 false。
 */
func (r *ClipRepository) hardDeleteIDs(ctx context.Context, ids []int64, byUser bool) (domain.CleanupResult, error) {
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
	if byUser {
		err = softDeleteIDsTx(ctx, tx, ids, r.nowFn().UTC())
	}
	var deletedIDs []int64
	var unreferencedMedia []string
	if err == nil {
		deletedIDs, unreferencedMedia, err = hardDeleteIDsTx(ctx, tx, ids)
	}
	if err != nil {
		_ = tx.Rollback()
		return result, err
	}
	if len(deletedIDs) == 0 {
		_ = tx.Rollback()
		return result, nil
	}
	if err := tx.Commit(); err != nil {
		return result, fmt.Errorf("storage: commit hard delete tx: %w", err)
	}

	removedPaths, removeErr := r.janitor.settle(context.WithoutCancel(ctx), unreferencedMedia, false)
	result.DeletedIDs = deletedIDs
	result.RemovedMediaPaths = removedPaths
	result.Count = len(deletedIDs)
	return result, removeErr
}

/**
 * hardDeleteIDsTx 在调用方事务内删除记录与 FTS 行，返回实际删除的主键与已无条目引用的媒体路径。
 * 媒体路径已在同一事务内登记，调用方须在提交后交给 residueJanitor.settle 删除，回滚不会留下指向空文件的记录。
 */
func hardDeleteIDsTx(ctx context.Context, tx *sql.Tx, ids []int64) ([]int64, []string, error) {
	if len(ids) == 0 {
		return nil, nil, nil
	}
	deletedIDs := make([]int64, 0, len(ids))
	candidateMedia := make([]string, 0, len(ids)*2)

	// 冲突副本由触发器随条目删除，它们的图片要在此之前记下。冲突表通常为空，此时不增加开销。
	conflictMedia, err := conflictMediaTx(ctx, tx, ids)
	if err != nil {
		return nil, nil, err
	}
	candidateMedia = append(candidateMedia, conflictMedia...)

	for _, chunk := range chunkInt64s(ids, sqliteBatchChunkSize) {
		rows, err := tx.QueryContext(ctx, fmt.Sprintf(
			`SELECT id, media_original_path, media_thumb_path FROM clip_items WHERE id IN (%s)`,
			makePlaceholders(len(chunk)),
		), int64SliceToArgs(chunk)...)
		if err != nil {
			return nil, nil, fmt.Errorf("storage: inspect clips for hard delete: %w", err)
		}
		for rows.Next() {
			var id int64
			var origPath, thumbPath string
			if err := rows.Scan(&id, &origPath, &thumbPath); err != nil {
				rows.Close()
				return nil, nil, fmt.Errorf("storage: scan clip for hard delete: %w", err)
			}
			deletedIDs = append(deletedIDs, id)
			candidateMedia = append(candidateMedia, origPath, thumbPath)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, nil, fmt.Errorf("storage: iterate clips for hard delete: %w", err)
		}
		rows.Close()
	}

	for _, chunk := range chunkInt64s(deletedIDs, sqliteBatchChunkSize) {
		args := int64SliceToArgs(chunk)
		placeholders := makePlaceholders(len(chunk))
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`DELETE FROM clip_items_fts WHERE rowid IN (%s)`, placeholders), args...); err != nil {
			return nil, nil, fmt.Errorf("storage: delete fts rows: %w", err)
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`DELETE FROM clip_items WHERE id IN (%s)`, placeholders), args...); err != nil {
			return nil, nil, fmt.Errorf("storage: delete clip rows: %w", err)
		}
	}

	unreferenced, err := releaseMediaTx(ctx, tx, candidateMedia)
	if err != nil {
		return nil, nil, err
	}
	return deletedIDs, unreferenced, nil
}

/**
 * conflictMediaTx 返回给定条目的全部冲突副本所引用的媒体路径。
 */
func conflictMediaTx(ctx context.Context, tx *sql.Tx, ids []int64) ([]string, error) {
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sync_conflicts)`).Scan(&exists); err != nil {
		return nil, fmt.Errorf("storage: inspect sync conflicts: %w", err)
	}
	if exists == 0 {
		return nil, nil
	}
	var out []string
	for _, chunk := range chunkInt64s(ids, sqliteBatchChunkSize) {
		paths, err := queryStrings(ctx, tx, fmt.Sprintf(`
			WITH doomed AS (SELECT sync_uuid, content_hash FROM clip_items WHERE id IN (%s)),
			hit AS (
				SELECT media_original_path, media_thumb_path FROM sync_conflicts
				WHERE sync_uuid IN (SELECT sync_uuid FROM doomed) OR content_hash IN (SELECT content_hash FROM doomed)
			)
			SELECT media_original_path FROM hit UNION SELECT media_thumb_path FROM hit`,
			makePlaceholders(len(chunk)),
		), int64SliceToArgs(chunk)...)
		if err != nil {
			return nil, fmt.Errorf("storage: list conflict media: %w", err)
		}
		out = append(out, paths...)
	}
	return out, nil
}

/**
 * clipEncryptionStateTx 返回条目是否为密文行及其当前分组，不存在时返回 domain.ErrNotFound。
 */
func clipEncryptionStateTx(ctx context.Context, tx *sql.Tx, id int64) (bool, *int64, error) {
	var encrypted int
	var board sql.NullInt64
	err := tx.QueryRowContext(ctx, `SELECT is_encrypted, pinboard_id FROM clip_items WHERE id = ?`, id).Scan(&encrypted, &board)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil, domain.ErrNotFound
		}
		return false, nil, fmt.Errorf("storage: inspect clip %d encryption: %w", id, err)
	}
	if !board.Valid {
		return encrypted != 0, nil, nil
	}
	v := board.Int64
	return encrypted != 0, &v, nil
}

/**
 * pinboardEncryptedTx 判断分组是否为私密分组，不存在时返回 domain.ErrNotFound。
 */
func pinboardEncryptedTx(ctx context.Context, tx *sql.Tx, id int64) (bool, error) {
	var encrypted int
	if err := tx.QueryRowContext(ctx, `SELECT is_encrypted FROM pinboards WHERE id = ?`, id).Scan(&encrypted); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, domain.ErrNotFound
		}
		return false, fmt.Errorf("storage: check pinboard %d: %w", id, err)
	}
	return encrypted != 0, nil
}

/**
 * rejectEncryptedBoardTx 在明文行准备写入私密分组时返回 domain.ErrEncryptedItemImmutable。
 * 分组不存在时放行，由外键约束给出原有错误。
 */
func rejectEncryptedBoardTx(ctx context.Context, tx *sql.Tx, pinboardID *int64) error {
	if pinboardID == nil {
		return nil
	}
	encrypted, err := pinboardEncryptedTx(ctx, tx, *pinboardID)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return err
	}
	if encrypted {
		return domain.ErrEncryptedItemImmutable
	}
	return nil
}

/**
 * guardClipUpdateTx 校验 Update 不会破坏密文行或绕过加密流程，并返回更新前的行。
 */
func guardClipUpdateTx(ctx context.Context, tx *sql.Tx, item *domain.ClipItem) (domain.ClipItem, error) {
	row := tx.QueryRowContext(ctx, selectClipColumns+` FROM clip_items WHERE id = ?`, item.ID)
	existing, err := scanClipItem(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return existing, domain.ErrNotFound
		}
		return existing, fmt.Errorf("storage: load clip %d for update: %w", item.ID, err)
	}
	if !existing.IsEncrypted {
		if item.IsEncrypted || item.MediaEncrypted || len(item.EncryptedPayload) > 0 {
			return existing, domain.ErrEncryptedItemImmutable
		}
		return existing, rejectEncryptedBoardTx(ctx, tx, item.PinboardID)
	}
	unchanged := item.IsEncrypted &&
		item.Title == "" && item.ContentText == "" && item.RichHTML == "" && item.OCRText == "" &&
		bytes.Equal(item.EncryptedPayload, existing.EncryptedPayload) &&
		item.ContentHash == existing.ContentHash &&
		item.MediaEncrypted == existing.MediaEncrypted &&
		item.MediaOriginalPath == existing.MediaOriginalPath &&
		item.MediaThumbPath == existing.MediaThumbPath &&
		sameOptionalID(item.PinboardID, existing.PinboardID)
	if !unchanged {
		return existing, domain.ErrEncryptedItemImmutable
	}
	return existing, nil
}

/**
 * sameOptionalID 比较两个可空主键是否指向同一目标。
 */
func sameOptionalID(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

/**
 * queryIDs 执行只返回单列整数主键列表的查询辅助函数。
 */
func (r *ClipRepository) queryIDs(ctx context.Context, sqlStr string, args ...any) ([]int64, error) {
	rows, err := r.db.QueryContext(ctx, sqlStr, args...)
	if err != nil {
		return nil, err
	}
	return collectIDs(rows)
}

/**
 * queryIDsTx 在调用方事务内执行单列整数主键查询。
 */
func queryIDsTx(ctx context.Context, tx *sql.Tx, sqlStr string, args ...any) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, sqlStr, args...)
	if err != nil {
		return nil, err
	}
	return collectIDs(rows)
}

/**
 * collectIDs 读取并关闭单列整数结果集。
 */
func collectIDs(rows *sql.Rows) ([]int64, error) {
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
 * deleteFTSTx 在事务内彻底删除指定主键对应的 FTS5 索引行，用于加密记录与物理删除隔离。
 */
func deleteFTSTx(ctx context.Context, tx *sql.Tx, id int64) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM clip_items_fts WHERE rowid = ?`, id); err != nil {
		return fmt.Errorf("storage: clear fts row %d: %w", id, err)
	}
	return nil
}

/**
 * upsertFTSTx 在事务内同步更新指定主键对应的 FTS5 分词检索行。
 */
func upsertFTSTx(ctx context.Context, tx *sql.Tx, id int64, title, contentText, ocrText, sourceApp string) error {
	if err := deleteFTSTx(ctx, tx, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, insertFTSSQL, ftsArgs(id, title, contentText, ocrText, sourceApp)...); err != nil {
		return fmt.Errorf("storage: insert fts row %d: %w", id, err)
	}
	return nil
}

const insertFTSSQL = `INSERT INTO clip_items_fts (rowid, title, content_text, ocr_text, source_app) VALUES (?, ?, ?, ?, ?)`

/**
 * ftsArgs 返回 insertFTSSQL 的参数，各列写入分词后的文本。
 */
func ftsArgs(id int64, title, contentText, ocrText, sourceApp string) []any {
	return []any{id, TokenizeForFTS(title), TokenizeForFTS(contentText), TokenizeForFTS(ocrText), TokenizeForFTS(sourceApp)}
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
	if incoming.ContextApp != "" || incoming.ContextBundleID != "" {
		merged.ContextApp, merged.ContextBundleID = incoming.ContextApp, incoming.ContextBundleID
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
		merged.ContextApp, merged.ContextBundleID = "", ""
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
	source_app, source_bundle_id, source_type, context_app, context_bundle_id,
	media_original_path, media_thumb_path, image_width, image_height,
	byte_size, char_count, ocr_text,
	is_pinned, pinboard_id, is_secret,
	is_encrypted, encrypted_payload, media_encrypted,
	expires_at, deleted_at, created_at, last_copied_at`

/**
 * selectClipByHash 按内容哈希取最近一条可见的明文记录。必须指定哈希索引：规划器会选择能满足排序的时间线索引，
 * 再逐行比对哈希，万条历史时每次复制都接近全表扫描。
 */
const selectClipByHash = selectClipColumns + ` FROM clip_items INDEXED BY idx_clip_items_hash
	WHERE content_hash = ? AND deleted_at IS NULL AND is_encrypted = 0
	ORDER BY last_copied_at DESC, id DESC LIMIT 1`

const selectClipColumnsAliased = `
SELECT
	c.id, c.content_type, c.title, c.content_text, c.rich_html, c.content_hash,
	c.source_app, c.source_bundle_id, c.source_type, c.context_app, c.context_bundle_id,
	c.media_original_path, c.media_thumb_path, c.image_width, c.image_height,
	c.byte_size, c.char_count, c.ocr_text,
	c.is_pinned, c.pinboard_id, c.is_secret,
	c.is_encrypted, c.encrypted_payload, c.media_encrypted,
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
	var isPinned, isSecret, isEncrypted, mediaEncrypted int
	var encryptedPayload []byte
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
		&item.ContextApp,
		&item.ContextBundleID,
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
		&isEncrypted,
		&encryptedPayload,
		&mediaEncrypted,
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
	item.IsEncrypted = isEncrypted != 0
	item.MediaEncrypted = mediaEncrypted != 0
	if len(encryptedPayload) > 0 {
		item.EncryptedPayload = append([]byte(nil), encryptedPayload...)
	}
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
	var isPinned, isSecret, isEncrypted, mediaEncrypted int
	var encryptedPayload []byte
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
		&item.ContextApp,
		&item.ContextBundleID,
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
		&isEncrypted,
		&encryptedPayload,
		&mediaEncrypted,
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
	item.IsEncrypted = isEncrypted != 0
	item.MediaEncrypted = mediaEncrypted != 0
	if len(encryptedPayload) > 0 {
		item.EncryptedPayload = append([]byte(nil), encryptedPayload...)
	}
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
	var isSystem, autoApplyEnabled, isEncrypted int
	var vaultID sql.NullInt64
	var createdAt, updatedAt int64

	err := scanner.Scan(
		&board.ID,
		&board.Name,
		&board.ColorToken,
		&board.SortOrder,
		&isSystem,
		&board.SmartRuleJSON,
		&board.SmartRuleVersion,
		&autoApplyEnabled,
		&isEncrypted,
		&vaultID,
		&createdAt,
		&updatedAt,
	)
	if err != nil {
		return domain.Pinboard{}, err
	}
	board.IsSystem = isSystem != 0
	board.AutoApplyEnabled = autoApplyEnabled != 0
	board.IsEncrypted = isEncrypted != 0
	if vaultID.Valid {
		v := vaultID.Int64
		board.VaultID = &v
	}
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
 * nullableBytes 将可选字节切片转换为 SQL BLOB 参数值（空切片存为 NULL）。
 */
func nullableBytes(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return b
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
