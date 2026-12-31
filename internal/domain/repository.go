package domain

import (
	"context"
	"time"
)

/**
 * ClipRepository 定义统一本地资料库（SQLite + FTS5）的剪贴板、分组与清理仓储契约。
 * 涉及彻底删除与过期清理的方法会返回关联的媒体路径，以便调用方或存储层同步清理磁盘文件。
 */
type ClipRepository interface {
	/** Create 插入一条新的剪贴板或截图记录，并在成功后回填生成的主键 ID。 */
	Create(ctx context.Context, item *ClipItem) error
	/** GetByID 按主键查询单条记录，不存在时返回 ErrNotFound。 */
	GetByID(ctx context.Context, id int64) (*ClipItem, error)
	/** Update 全量更新已有记录的标题、正文、OCR 文本、置顶与分组等可变字段。 */
	Update(ctx context.Context, item *ClipItem) error
	/** UpdateTitle 仅更新指定记录的展示标题（用于卡片内联重命名）。 */
	UpdateTitle(ctx context.Context, id int64, title string) error
	/** UpdateOCRText 回写图片记录的离线 OCR 识别文本并同步刷新 FTS5 索引。 */
	UpdateOCRText(ctx context.Context, id int64, ocrText string) error
	/** SetPinned 设置或取消指定记录的置顶保护状态。 */
	SetPinned(ctx context.Context, id int64, pinned bool) error
	/** AssignPinboard 将指定记录归类到目标分组，传入 nil 表示移出分组。 */
	AssignPinboard(ctx context.Context, id int64, pinboardID *int64) error

	/** FindByHash 按内容哈希查找未删除的已有记录，不存在时返回 ErrNotFound。 */
	FindByHash(ctx context.Context, contentHash string) (*ClipItem, error)
	/**
	 * UpsertByHash 按内容哈希执行去重写入：若已存在未删除记录则刷新其 LastCopiedAt 并前置排序，
	 * 返回 deduped=true；否则插入新记录并回填 ID。
	 */
	UpsertByHash(ctx context.Context, item *ClipItem) (deduped bool, err error)

	/** Search 基于 FTS5 全文索引与多维条件组合检索历史记录。 */
	Search(ctx context.Context, query SearchQuery) (SearchResult, error)
	/** LocateHistoryIndex 计算指定记录在完整未删除历史时间线中的 0 起始排序位置。 */
	LocateHistoryIndex(ctx context.Context, id int64) (int, error)

	/** SoftDelete 将目标记录标记 deleted_at 移入 24 小时本地回收站。 */
	SoftDelete(ctx context.Context, ids []int64, deletedAt time.Time) error
	/** Restore 将回收站中的目标记录恢复为正常可见状态。 */
	Restore(ctx context.Context, ids []int64) error
	/** HardDelete 彻底从数据库删除目标记录并返回需清理的媒体文件路径。 */
	HardDelete(ctx context.Context, ids []int64) (CleanupResult, error)
	/** ClearUnpinned 将全部未置顶且未归入分组的正常记录移入回收站，返回受影响条数。 */
	ClearUnpinned(ctx context.Context, deletedAt time.Time) (int, error)
	/** EmptyTrash 彻底清空当前回收站内的全部记录并返回需清理的媒体路径。 */
	EmptyTrash(ctx context.Context) (CleanupResult, error)

	/** PurgeExpiredSecrets 彻底清除到期时间早于或等于 now 的敏感凭证记录。 */
	PurgeExpiredSecrets(ctx context.Context, now time.Time) (CleanupResult, error)
	/** PurgeExpiredTrash 彻底清除删除时间早于或等于 cutoff（默认 24 小时前）的回收站记录。 */
	PurgeExpiredTrash(ctx context.Context, cutoff time.Time) (CleanupResult, error)
	/** EnforceRetention 按条数上限与保留天数清理未受保护的历史记录（置顶与分组内条目免受清理）。 */
	EnforceRetention(ctx context.Context, maxCount RetentionCount, maxDays RetentionDays, now time.Time) (CleanupResult, error)

	/** ListPinboards 按 SortOrder 升序返回全部系统预置与自定义分组。 */
	ListPinboards(ctx context.Context) ([]Pinboard, error)
	/** GetPinboard 按主键查询单个分组，不存在时返回 ErrNotFound。 */
	GetPinboard(ctx context.Context, id int64) (*Pinboard, error)
	/** CreatePinboard 新建分组并回填主键 ID。 */
	CreatePinboard(ctx context.Context, board *Pinboard) error
	/** UpdatePinboard 更新分组名称、颜色 Token、排序、智能规则或加密标记。 */
	UpdatePinboard(ctx context.Context, board *Pinboard) error
	/**
	 * DeletePinboard 删除非系统分组；deleteItems 为 true 时连同组内记录移入回收站，
	 * 为 false 时仅解除组内记录的分组关联并保留历史。
	 */
	DeletePinboard(ctx context.Context, id int64, deleteItems bool, deletedAt time.Time) error

	/** TopSourceApps 按出现频次降序返回前 limit（默认 6）个高频来源应用统计。 */
	TopSourceApps(ctx context.Context, limit int) ([]SourceAppStat, error)
}

/**
 * SettingsRepository 定义应用偏好设置的持久化读写契约。
 */
type SettingsRepository interface {
	/** LoadSettings 读取已持久化的应用设置，尚未保存时返回 ErrNotFound。 */
	LoadSettings(ctx context.Context) (AppSettings, error)
	/** SaveSettings 原子写入完整的应用偏好设置。 */
	SaveSettings(ctx context.Context, settings AppSettings) error
}
