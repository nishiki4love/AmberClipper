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
	/**
	 * UpdateIfMatch 在同一事务内读取当前行、核对基线并写入，返回写入后的行。同步等其他写入无法插在核对与写入之间。
	 * match 判断当前行是否仍是编辑时所见的内容，不满足时返回 ErrItemChanged；edit 在当前行上改动，未涉及的字段保持最新值。
	 * 条目不存在或已在回收站时返回 ErrNotFound，密文行返回 ErrEncryptedItemImmutable。
	 * 两个回调在事务内执行，不得访问仓储。
	 */
	UpdateIfMatch(ctx context.Context, id int64, match func(current ClipItem) bool, edit func(item *ClipItem)) (*ClipItem, error)
	/** UpdateTitle 仅更新指定记录的展示标题（用于卡片内联重命名）。 */
	UpdateTitle(ctx context.Context, id int64, title string) error
	/** UpdateOCRText 回写图片记录的离线 OCR 识别文本并同步刷新 FTS5 索引。 */
	UpdateOCRText(ctx context.Context, id int64, ocrText string) error
	/** SetPinned 设置或取消指定记录的置顶保护状态。 */
	SetPinned(ctx context.Context, id int64, pinned bool) error
	/**
	 * AssignPinboard 将指定记录归类到目标普通分组，传入 nil 表示移出分组。
	 * 密文行离开所属分组或明文行进入私密分组时返回 ErrEncryptedItemImmutable。
	 */
	AssignPinboard(ctx context.Context, id int64, pinboardID *int64) error

	/** FindByHash 按内容哈希查找未删除的已有明文记录，不存在时返回 ErrNotFound；密文行永不命中。 */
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
	/** CountTrash 统计当前位于 24 小时本地回收站中的软删除记录总数。 */
	CountTrash(ctx context.Context) (int64, error)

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
	 * 私密分组的密钥随分组一并销毁：deleteItems 为 true 时密文条目直接永久删除，
	 * 为 false 且仍有密文条目时返回 ErrVaultNotEmpty。
	 */
	DeletePinboard(ctx context.Context, id int64, deleteItems bool, deletedAt time.Time) error

	/** TopSourceApps 按出现频次降序返回前 limit（默认 6）个高频来源应用统计。 */
	TopSourceApps(ctx context.Context, limit int) ([]SourceAppStat, error)
}

/**
 * PasteQueueRepository 定义顺序粘贴队列的持久化存储契约，支持重启恢复、拖拽排序与撤销出队。
 */
type PasteQueueRepository interface {
	/** ListPending 按 SortOrder 升序、主键升序返回全部待出队条目。 */
	ListPending(ctx context.Context) ([]PasteQueueItem, error)
	/** Enqueue 顺序批量追加新的待出队条目，并在原切片元素上回填生成的主键 ID 与排序值。 */
	Enqueue(ctx context.Context, items []PasteQueueItem) error
	/** Remove 按主键移除单条队列记录；目标不存在时返回 ErrNotFound。 */
	Remove(ctx context.Context, id int64) error
	/** Reorder 在单事务内按给定主键顺序重写待出队条目的连续 SortOrder。 */
	Reorder(ctx context.Context, orderedIDs []int64) error
	/** MarkDequeued 将指定待出队条目标记为已出队并记录出队时间，供后续撤销恢复。 */
	MarkDequeued(ctx context.Context, id int64, dequeuedAt time.Time) error
	/** RestoreLastDequeued 将最近一条已出队条目恢复回队头待出队状态；无记录时返回 ErrNotFound。 */
	RestoreLastDequeued(ctx context.Context) (*PasteQueueItem, error)
	/** ClearAll 彻底清空全部待出队与已出队历史记录。 */
	ClearAll(ctx context.Context) error
	/** CountPending 返回当前处于待出队状态的条目总数。 */
	CountPending(ctx context.Context) (int, error)
}

/**
 * SealResult 描述一次密文落盘事务提交后，调用方仍需在事务外完成的磁盘清理工作。
 */
type SealResult struct {
	/** ReleasedMedia 为本次加密后已无历史行引用、需要交给 SettleMedia 或 PurgePlaintextResidue 处理的旧媒体路径。 */
	ReleasedMedia []string
	/** HadPlaintext 为 true 表示明文曾写入过数据库，必须执行 PurgePlaintextResidue。 */
	HadPlaintext bool
}

/**
 * RecoveryKeyRotation 描述一次恢复密钥轮换的完整写入内容。
 * 消费旧密钥与写入新包裹必须由同一条带条件的语句完成，避免中途崩溃后两把密钥都不可用。
 */
type RecoveryKeyRotation struct {
	/** VaultID 为目标加密库主键。 */
	VaultID int64
	/** ExpectedKeyHash 为本次消费的旧恢复密钥摘要，与库内当前值不一致时轮换失败。 */
	ExpectedKeyHash []byte
	/** Next 提供新的 KDF 参数、口令包裹、验证密文与恢复密钥包裹，其余字段会被忽略。 */
	Next EncryptedVaultMeta
	/** RotatedAt 为轮换时间，零值时由仓储取当前时间。 */
	RotatedAt time.Time
}

/**
 * VaultRepository 定义本地加密私密分组元信息（encrypted_vaults 表）及密文条目的持久化仓储契约。
 * 写入加密条目时必须保证数据库明文列全部清空并从 FTS5 索引彻底移除。
 */
type VaultRepository interface {
	/** CreateVault 创建加密私密分组元数据并关联绑定 pinboards.vault_id，成功回填主键 ID。 */
	CreateVault(ctx context.Context, meta *EncryptedVaultMeta) error
	/** GetVaultByID 按加密库主键查询元信息，不存在返回 ErrNotFound。 */
	GetVaultByID(ctx context.Context, id int64) (*EncryptedVaultMeta, error)
	/** GetVaultByPinboardID 按所属分组主键查询加密库元信息，不存在返回 ErrNotFound。 */
	GetVaultByPinboardID(ctx context.Context, pinboardID int64) (*EncryptedVaultMeta, error)
	/** ListVaults 返回全部本地加密私密分组的元信息列表。 */
	ListVaults(ctx context.Context) ([]EncryptedVaultMeta, error)
	/** UpdateVault 更新口令验证标签、包裹后的 DEK、Touch ID 与自动锁定配置；恢复密钥字段只能经 RotateRecoveryKey 变更。 */
	UpdateVault(ctx context.Context, meta *EncryptedVaultMeta) error
	/** MarkRecoveryKeyUsed 原子标记一次性恢复密钥已被消费并记录消费时间。 */
	MarkRecoveryKeyUsed(ctx context.Context, vaultID int64, usedAt time.Time) error
	/**
	 * RotateRecoveryKey 用单条带条件的 UPDATE 同时消费旧恢复密钥并写入新包裹；
	 * 旧密钥已被消费或轮换时返回 ErrRecoveryKeyUsed，且库内内容不变。
	 */
	RotateRecoveryKey(ctx context.Context, rotation RecoveryKeyRotation) error
	/** IsRecoveryKeyConsumed 判断给定恢复密钥摘要是否曾在该加密库上成功消费过。 */
	IsRecoveryKeyConsumed(ctx context.Context, vaultID int64, keyHash []byte) (bool, error)
	/** DeleteVault 删除指定加密库元数据并解除对应分组的加密标记；组内仍有密文条目时返回 ErrVaultNotEmpty。 */
	DeleteVault(ctx context.Context, vaultID int64) error
	/** GetClipItem 按主键读取条目原始行，加密条目保持密文，不存在返回 ErrNotFound。 */
	GetClipItem(ctx context.Context, itemID int64) (*ClipItem, error)
	/** ListEncryptedItems 查询指定私密分组下全部未删除的密文条目。 */
	ListEncryptedItems(ctx context.Context, pinboardID int64) ([]ClipItem, error)
	/** ListAllEncryptedItems 查询指定私密分组下全部密文条目，包含回收站中的记录。 */
	ListAllEncryptedItems(ctx context.Context, pinboardID int64) ([]ClipItem, error)
	/** SaveEncryptedClip 原子持久化密文条目（强制清空全部明文列并从 FTS5 删除），支持新建与原位加密更新。 */
	SaveEncryptedClip(ctx context.Context, item *ClipItem) error
	/**
	 * SealClip 在单个事务内确定条目主键、调用 seal 生成绑定该主键的密文、写入密文行，
	 * 并清除明文列、FTS5 行与引用该条目的粘贴队列行。seal 返回错误时整体回滚。
	 * seal 运行在事务内，不得再访问数据库。
	 */
	SealClip(ctx context.Context, item *ClipItem, seal func(itemID int64) error) (SealResult, error)
	/**
	 * RestorePlainClip 把密文行改写为普通明文条目并重建 FTS5 索引，返回应交给 SettleMedia 的密文媒体路径。
	 * item.PinboardID 为目标普通分组，nil 表示无分组。
	 */
	RestorePlainClip(ctx context.Context, item *ClipItem) ([]string, error)
	/**
	 * ReleaseVault 在单个事务内把 items 全部还原为所在分组的普通条目、删除加密库并解除分组加密标记。
	 * 任一条失败或仍有未还原的密文行时整体回滚。返回可删除的密文媒体路径。
	 */
	ReleaseVault(ctx context.Context, vaultID int64, items []ClipItem) ([]string, error)
	/**
	 * ReserveMedia 在写出解密后的明文媒体之前登记目标路径：崩溃后下次启动会清理未被引用的文件，
	 * 登记期间历史清理也不会删除与之同名的共享文件。返回的函数用于解除占用，之后须对这些路径调用 SettleMedia。
	 */
	ReserveMedia(ctx context.Context, paths []string) (func(), error)
	/**
	 * SettleMedia 先把此前的提交同步到磁盘，再删除 paths 中已无引用的文件。
	 * 失败的路径保留登记，由下一次 PurgePlaintextResidue 或启动补清重试。
	 */
	SettleMedia(ctx context.Context, paths []string) error
	/**
	 * PurgePlaintextResidue 清除全部已登记的旧明文：媒体文件、升级备份中的同一内容、
	 * 数据库空闲页与页内空隙，以及 WAL 历史帧。任何一项未完成都会返回错误，可重复调用。
	 */
	PurgePlaintextResidue(ctx context.Context) error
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
