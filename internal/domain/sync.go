package domain

import (
	"context"
	"time"
)

/**
 * SyncEntity 标识同步记录与墓碑所属的实体类型。
 */
type SyncEntity string

const (
	/** SyncEntityClip 表示剪贴板条目。 */
	SyncEntityClip SyncEntity = "clip"
	/** SyncEntityPinboard 表示剪贴板分组。 */
	SyncEntityPinboard SyncEntity = "pinboard"
)

/**
 * Valid 判断实体类型是否合法。
 */
func (e SyncEntity) Valid() bool {
	return e == SyncEntityClip || e == SyncEntityPinboard
}

/**
 * SyncDirty 表示本地记录相对 WebDAV 同步空间的改动程度，局域网同步不会清除它。
 */
type SyncDirty int

const (
	/** SyncClean 表示没有待上传的改动。 */
	SyncClean SyncDirty = 0
	/** SyncDirtyContent 表示内容或归属有改动，版本号已经递增。 */
	SyncDirtyContent SyncDirty = 1
	/**
	 * SyncDirtyTouch 表示只有最近复制时间变化。版本号保持不变，
	 * 两端合并时取较晚的时间即可，同步引擎可以把这类改动攒到下一轮再传。
	 */
	SyncDirtyTouch SyncDirty = 2
)

/**
 * SyncMeta 为一条记录的同步元数据。Version 每次内容改动递增，UpdatedAt 与 OriginDevice 用于在版本相同时分出先后。
 */
type SyncMeta struct {
	UUID         string    `json:"uuid"`
	Version      int64     `json:"version"`
	UpdatedAt    time.Time `json:"updated_at"`
	OriginDevice string    `json:"origin_device"`
	Dirty        SyncDirty `json:"-"`
}

/**
 * SyncClip 为一条可同步的剪贴板记录。分组以 UUID 表示，本地主键在不同设备上没有意义。
 */
type SyncClip struct {
	Meta         SyncMeta
	Item         ClipItem
	PinboardUUID string
}

/**
 * SyncPinboard 为一条可同步的普通分组。
 */
type SyncPinboard struct {
	Meta  SyncMeta
	Board Pinboard
}

/**
 * SyncTombstone 记录一次需要传播到其他设备的删除。只含标识与时间，不含任何内容或内容摘要。
 */
type SyncTombstone struct {
	Entity       SyncEntity `json:"entity"`
	UUID         string     `json:"uuid"`
	Version      int64      `json:"version"`
	DeletedAt    time.Time  `json:"deleted_at"`
	OriginDevice string     `json:"origin_device"`
	Dirty        bool       `json:"-"`
}

/**
 * SyncPeer 描述一台已知的同步设备。配对密钥存放在系统钥匙串，这里只保存证书指纹等公开信息。
 */
type SyncPeer struct {
	DeviceID        string        `json:"device_id"`
	Name            string        `json:"name"`
	Transport       SyncTransport `json:"transport"`
	Address         string        `json:"address"`
	CertFingerprint string        `json:"cert_fingerprint"`
	Cursor          string        `json:"cursor"`
	PairedAt        time.Time     `json:"paired_at"`
	LastSeenAt      *time.Time    `json:"last_seen_at,omitempty"`
	LastSyncedAt    *time.Time    `json:"last_synced_at,omitempty"`
}

/**
 * SyncConflict 保留合并时落败一方的完整内容，供用户查看与取回。
 * 它是明文副本：条目移入私密分组、标记为敏感或被彻底删除时，同 UUID 与同内容的副本会一并清除。
 */
type SyncConflict struct {
	ID        int64
	Meta      SyncMeta
	Item      ClipItem
	CreatedAt time.Time
}

/**
 * ContextFinder 查找与给定条目在同一应用、相近时间产生的历史记录。
 */
type ContextFinder interface {
	FindNearbyContext(ctx context.Context, item ClipItem, window time.Duration, limit int) ([]ClipItem, error)
}

/**
 * StorageMigrationPhase 表示数据目录迁移进行到的阶段，取值由迁移模块定义。
 */
type StorageMigrationPhase string

/**
 * StorageMigrationResult 表示一次数据目录迁移的结果。
 */
type StorageMigrationResult string

const (
	/** StorageMigrationRunning 表示迁移仍在进行，启动时看到该值说明上次迁移被中断。 */
	StorageMigrationRunning StorageMigrationResult = "running"
	/** StorageMigrationSucceeded 表示迁移完成并已切换到新目录。 */
	StorageMigrationSucceeded StorageMigrationResult = "succeeded"
	/** StorageMigrationFailed 表示迁移失败，仍使用原目录。 */
	StorageMigrationFailed StorageMigrationResult = "failed"
	/** StorageMigrationCanceled 表示用户取消，仍使用原目录。 */
	StorageMigrationCanceled StorageMigrationResult = "canceled"
)

/**
 * Valid 判断迁移结果取值是否合法。
 */
func (r StorageMigrationResult) Valid() bool {
	switch r {
	case StorageMigrationRunning, StorageMigrationSucceeded, StorageMigrationFailed, StorageMigrationCanceled:
		return true
	default:
		return false
	}
}

/**
 * StorageMigrationRecord 为一次数据目录迁移的审计记录。
 */
type StorageMigrationRecord struct {
	ID         int64
	SourceDir  string
	TargetDir  string
	Phase      StorageMigrationPhase
	FileCount  int64
	TotalBytes int64
	Result     StorageMigrationResult
	Error      string
	StartedAt  time.Time
	FinishedAt *time.Time
}
