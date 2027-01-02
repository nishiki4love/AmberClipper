/**
 * @file internal/clip/context_link.go
 * @description 邻近上下文关联：为一张图片找出同一应用、前后两分钟内留下的其他历史，并给出可读的相对时间。
 * 只读本地仓储，不写入任何表，也不缓存结果，条目移入私密分组后不会在这里留下副本。
 */
package clip

import (
	"context"
	"fmt"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/locales"
)

const (
	/** ContextLinkWindow 为图片前后各自查找的时长。 */
	ContextLinkWindow = 2 * time.Minute
	/** ContextLinkLimit 为一次最多返回的关联条数，侧边提示一屏放得下。 */
	ContextLinkLimit = 8
)

/**
 * ContextEntry 为一条关联历史及其与图片的时间关系。
 */
type ContextEntry struct {
	/** Item 为关联到的历史条目，不含敏感凭证与私密条目。 */
	Item domain.ClipItem
	/** Offset 为该条目相对图片的时间差，负值表示早于图片。 */
	Offset time.Duration
	/** Screenshot 表示参照的图片是本机截图，否则为复制得到的图片。 */
	Screenshot bool
}

/**
 * RelativeLabel 返回当前语言的相对时间文案，例如「截图前 40 秒」。结果随界面语言变化，界面应在绑定中调用。
 */
func (e ContextEntry) RelativeLabel() string {
	return relativeContextLabel(e.Screenshot, e.Offset)
}

/**
 * ContextLinker 提供图片的邻近上下文查询，可并发使用。
 */
type ContextLinker struct {
	finder domain.ContextFinder
	window time.Duration
	limit  int
}

/**
 * NewContextLinker 使用默认的前后两分钟与 8 条上限创建查询服务。
 * @param finder 提供邻近查询的仓储，通常是 storage.ClipRepository。
 */
func NewContextLinker(finder domain.ContextFinder) *ContextLinker {
	return &ContextLinker{finder: finder, window: ContextLinkWindow, limit: ContextLinkLimit}
}

/**
 * FindNearbyContext 返回图片的邻近历史，按时间接近程度排序。
 * 非图片条目、敏感凭证与私密条目直接返回空切片，不访问仓储。
 * 仓储已经排除敏感与密文行，这里再过滤一次：结果会直接显示在界面上，不能只依赖查询条件。
 */
func (l *ContextLinker) FindNearbyContext(ctx context.Context, item domain.ClipItem) ([]ContextEntry, error) {
	if l == nil || l.finder == nil || !SupportsContextLink(item) {
		return []ContextEntry{}, nil
	}
	found, err := l.finder.FindNearbyContext(ctx, item, l.window, l.limit)
	if err != nil {
		return nil, fmt.Errorf("clip: find nearby context: %w", err)
	}
	entries := make([]ContextEntry, 0, min(len(found), l.limit))
	screenshot := item.SourceType == domain.SourceTypeLocalScreenshot
	for _, it := range found {
		if len(entries) == l.limit {
			break
		}
		if it.ID == item.ID || isPrivateItem(it) || it.DeletedAt != nil {
			continue
		}
		offset := it.CreatedAt.Sub(item.CreatedAt)
		if offset.Abs() > l.window {
			continue
		}
		entries = append(entries, ContextEntry{Item: it, Offset: offset, Screenshot: screenshot})
	}
	return entries, nil
}

/**
 * SupportsContextLink 判断条目是否参与上下文关联：仅限已入库、非敏感、非私密的图片。
 */
func SupportsContextLink(item domain.ClipItem) bool {
	return item.ID > 0 && item.ContentType == domain.ContentTypeImage && !isPrivateItem(item)
}

func isPrivateItem(item domain.ClipItem) bool {
	return item.IsSecret || item.IsEncrypted || item.ContentType == domain.ContentTypeSecret
}

/**
 * relativeContextLabel 把时间差写成相对图片的短语。本机截图以「截图」为参照，其他图片以「复制图片」为参照。
 * 不足一秒视为同时，避免出现「前 0 秒」。
 * @param screenshot 参照的图片是否为本机截图。
 * @param offset 关联条目减去图片的时间差。
 */
func relativeContextLabel(screenshot bool, offset time.Duration) string {
	seconds := int(offset.Abs().Round(time.Second) / time.Second)
	if seconds == 0 {
		if screenshot {
			return locales.NearbySameScreenshot()
		}
		return locales.NearbySameImage()
	}

	duration := locales.NearbySeconds(seconds)
	if minutes, rest := seconds/60, seconds%60; minutes > 0 && rest == 0 {
		duration = locales.NearbyMinutes(minutes)
	} else if minutes > 0 {
		duration = locales.NearbyMinutesSeconds(minutes, rest)
	}
	switch {
	case screenshot && offset < 0:
		return locales.NearbyBeforeScreenshot(duration)
	case screenshot:
		return locales.NearbyAfterScreenshot(duration)
	case offset < 0:
		return locales.NearbyBeforeImage(duration)
	default:
		return locales.NearbyAfterImage(duration)
	}
}
