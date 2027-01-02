package storage

import (
	"context"
	"fmt"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

const (
	/** DefaultContextWindow 为上下文关联默认向前与向后查找的时长。 */
	DefaultContextWindow = 2 * time.Minute
	/** defaultContextLimit 与 maxContextLimit 为上下文关联的默认与最大返回条数。 */
	defaultContextLimit = 6
	maxContextLimit     = 50
)

var _ domain.ContextFinder = (*ClipRepository)(nil)

/**
 * FindNearbyContext 返回与 item 在同一应用、前后 window 内产生的其他历史，按时间接近程度排序。
 * 时间以首次产生（created_at）为准：再次复制会刷新最近复制时间，若以它为准，原本同时产生的内容会逐渐失去关联。
 * 结果不含回收站、敏感凭证与密文行；item 自身敏感、已加密或所在应用未知时返回空列表。
 * @param window 非正值采用 DefaultContextWindow。
 * @param limit 非正值采用 6，上限 50。
 */
func (r *ClipRepository) FindNearbyContext(
	ctx context.Context, item domain.ClipItem, window time.Duration, limit int,
) ([]domain.ClipItem, error) {
	if item.IsSecret || item.IsEncrypted || item.CreatedAt.IsZero() {
		return []domain.ClipItem{}, nil
	}
	query, key := nearbyContextQuery(item)
	if query == "" {
		return []domain.ClipItem{}, nil
	}
	if window <= 0 {
		window = DefaultContextWindow
	}
	if limit <= 0 {
		limit = defaultContextLimit
	}
	at := item.CreatedAt.UTC().UnixNano()
	rows, err := r.db.QueryContext(ctx, query,
		key, at-int64(window), at+int64(window), item.ID, at, min(limit, maxContextLimit))
	if err != nil {
		return nil, fmt.Errorf("storage: query nearby context: %w", err)
	}
	defer rows.Close()
	items := make([]domain.ClipItem, 0, limit)
	for rows.Next() {
		found, err := scanClipItem(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan nearby context: %w", err)
		}
		items = append(items, found)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: iterate nearby context: %w", err)
	}
	return items, nil
}

/**
 * nearbyContextQuery 按可用的应用标识选择查询语句。Bundle ID 不随系统语言变化，优先使用。
 * 条件与两个部分索引的 WHERE 子句保持一致，缺一项都会退化为全表扫描。
 */
func nearbyContextQuery(item domain.ClipItem) (query, key string) {
	app, bundleID := item.EffectiveContext()
	column := "context_bundle_id"
	if key = bundleID; key == "" {
		column, key = "context_app", app
	}
	if key == "" {
		return "", ""
	}
	return selectClipColumns + ` FROM clip_items
		WHERE ` + column + ` = ? AND created_at BETWEEN ? AND ?
		  AND deleted_at IS NULL AND is_secret = 0 AND is_encrypted = 0 AND id != ?
		ORDER BY ABS(created_at - ?) ASC, id DESC
		LIMIT ?`, key
}
