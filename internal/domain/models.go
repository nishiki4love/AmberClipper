package domain

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	/** MinPanelOpacity 表示剪切板主面板允许的最小背景不透明度百分比。 */
	MinPanelOpacity = 50
	/** MaxPanelOpacity 表示剪切板主面板允许的最大背景不透明度百分比。 */
	MaxPanelOpacity = 100
	/** DefaultPanelOpacity 表示剪切板主面板的默认背景不透明度百分比。 */
	DefaultPanelOpacity = 88
	/** DefaultDrawerWidth 表示左右边缘吸附抽屉的默认宽度（像素）。 */
	DefaultDrawerWidth = 380
	/** DefaultGalleryHeight 表示上下边缘吸附横向画廊的默认高度（像素，容纳胶囊、单行 286px 五卡与底栏）。 */
	DefaultGalleryHeight = 460
	/** DefaultSearchPageSize 表示剪贴板列表分页懒加载的默认单页条数。 */
	DefaultSearchPageSize = 120

	/** DefaultBeautifyPresetID 表示本地截图美化的默认背景预设标识。 */
	DefaultBeautifyPresetID = BeautifyPresetWarmAmber
	/** DefaultBeautifyPadding 表示本地截图美化的默认留白内边距（像素）。 */
	DefaultBeautifyPadding = 32
	/** MinBeautifyPadding 表示本地截图美化允许的最小内边距（像素）。 */
	MinBeautifyPadding = 0
	/** MaxBeautifyPadding 表示本地截图美化允许的最大内边距（像素）。 */
	MaxBeautifyPadding = 160
	/** DefaultBeautifyCornerRadius 表示本地截图美化的默认圆角半径（像素）。 */
	DefaultBeautifyCornerRadius = 12
	/** MinBeautifyCornerRadius 表示本地截图美化允许的最小圆角半径（像素）。 */
	MinBeautifyCornerRadius = 0
	/** MaxBeautifyCornerRadius 表示本地截图美化允许的最大圆角半径（像素）。 */
	MaxBeautifyCornerRadius = 48

	/** DefaultCollageMode 表示多选图片拼图的默认拼接方向。 */
	DefaultCollageMode = CollageModeVertical
	/** DefaultCollageSpacing 表示多选图片拼图的默认图片间距（像素）。 */
	DefaultCollageSpacing = 12
	/** MinCollageSpacing 表示多选图片拼图允许的最小间距（像素）。 */
	MinCollageSpacing = 0
	/** MaxCollageSpacing 表示多选图片拼图允许的最大间距（像素）。 */
	MaxCollageSpacing = 96
	/** DefaultCollagePadding 表示多选图片拼图的默认外缘留白（像素）。 */
	DefaultCollagePadding = 16
	/** MinCollagePadding 表示多选图片拼图允许的最小外缘留白（像素）。 */
	MinCollagePadding = 0
	/** MaxCollagePadding 表示多选图片拼图允许的最大外缘留白（像素）。 */
	MaxCollagePadding = 128
	/** DefaultCollageAlign 表示多选图片拼图的默认对齐方式。 */
	DefaultCollageAlign = CollageAlignCenter
	/** DefaultCollageBackgroundHex 表示多选图片拼图的默认背景十六进制色值。 */
	DefaultCollageBackgroundHex = "#FAF8F4"

	/** DefaultTrashRetentionHours 表示本地轻量回收站的默认保留小时数（24 小时）。 */
	DefaultTrashRetentionHours = 24
	/** MinTrashRetentionHours 表示本地回收站允许的最小保留小时数。 */
	MinTrashRetentionHours = 1
	/** MaxTrashRetentionHours 表示本地回收站允许的最大保留小时数（7 天）。 */
	MaxTrashRetentionHours = 168
	/** DefaultQueueMergeSeparator 表示顺序粘贴队列合并粘贴的默认文本分隔符。 */
	DefaultQueueMergeSeparator = "\n"

	/** DefaultVaultAutoLockSeconds 表示本地加密私密分组默认的空闲自动锁定秒数（5 分钟）。 */
	DefaultVaultAutoLockSeconds = 300
	/** MinVaultAutoLockSeconds 表示自动锁定秒数下限（0 表示主面板隐藏时立即锁定）。 */
	MinVaultAutoLockSeconds = 0
	/** MaxVaultAutoLockSeconds 表示自动锁定秒数上限（60 分钟）。 */
	MaxVaultAutoLockSeconds = 3600
	/** DefaultOCRModelID 表示内置推荐的本地增强多语言 ONNX OCR 模型标识。 */
	DefaultOCRModelID = "pp-ocr-v5-cjk-en"

	/** SelfAppName 为本应用的展示名称，用于识别「前台应用就是自己」的情况。 */
	SelfAppName = "AmberClipper"
	/** SelfBundleID 为本应用自身产生的记录使用的固定 Bundle 标识符。 */
	SelfBundleID = "com.amberclipper.app"

	/** DefaultSyncIntervalMinutes 表示自动同步的默认间隔分钟数。 */
	DefaultSyncIntervalMinutes = 15
	/** MinSyncIntervalMinutes 表示自动同步允许的最短间隔分钟数。 */
	MinSyncIntervalMinutes = 1
	/** MaxSyncIntervalMinutes 表示自动同步允许的最长间隔分钟数（24 小时）。 */
	MaxSyncIntervalMinutes = 1440
	/** MaxSyncDeviceNameRunes 表示本机在其他设备上展示名称的最大字符数。 */
	MaxSyncDeviceNameRunes = 64
)

/**
 * ClipItem 表示统一本地资料库中的单条剪贴板或截图记录。
 * 该结构体完整映射 SQLite `clip_items` 表字段，同时服务于一、二期检索、贴图与 OCR 联动。
 */
type ClipItem struct {
	ID             int64       `json:"id"`
	ContentType    ContentType `json:"content_type"`
	Title          string      `json:"title"`
	ContentText    string      `json:"content_text"`
	RichHTML       string      `json:"rich_html,omitempty"`
	ContentHash    string      `json:"content_hash"`
	SourceApp      string      `json:"source_app"`
	SourceBundleID string      `json:"source_bundle_id"`
	SourceType     SourceType  `json:"source_type"`
	/**
	 * ContextApp 与 ContextBundleID 记录内容产生时用户正在使用的应用。
	 * 截图的 SourceApp 可能是本应用自身，无法用来关联前后复制的内容，因此单独保存；未知时为空。
	 */
	ContextApp        string     `json:"context_app,omitempty"`
	ContextBundleID   string     `json:"context_bundle_id,omitempty"`
	MediaOriginalPath string     `json:"media_original_path,omitempty"`
	MediaThumbPath    string     `json:"media_thumb_path,omitempty"`
	ImageWidth        int        `json:"image_width,omitempty"`
	ImageHeight       int        `json:"image_height,omitempty"`
	ByteSize          int64      `json:"byte_size"`
	CharCount         int        `json:"char_count"`
	OCRText           string     `json:"ocr_text,omitempty"`
	IsPinned          bool       `json:"is_pinned"`
	PinboardID        *int64     `json:"pinboard_id,omitempty"`
	IsSecret          bool       `json:"is_secret"`
	IsEncrypted       bool       `json:"is_encrypted"`
	EncryptedPayload  []byte     `json:"encrypted_payload,omitempty"`
	MediaEncrypted    bool       `json:"media_encrypted"`
	ExpiresAt         *time.Time `json:"expires_at,omitempty"`
	DeletedAt         *time.Time `json:"deleted_at,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	LastCopiedAt      time.Time  `json:"last_copied_at"`
}

/**
 * IsDeleted 判断条目当前是否处于 24 小时软删除回收站状态。
 */
func (c ClipItem) IsDeleted() bool {
	return c.DeletedAt != nil
}

/**
 * IsSelfApp 判断给定的前台应用是否为本应用自身。
 * 打包标识随 mygo.json 与发布渠道变化，因此按名称与标识末段识别，不依赖某个固定标识。
 */
func IsSelfApp(name, bundleID string) bool {
	bundle := strings.ToLower(strings.TrimSpace(bundleID))
	return strings.EqualFold(strings.TrimSpace(name), SelfAppName) ||
		bundle == SelfBundleID || strings.HasSuffix(bundle, ".amberclipper")
}

/**
 * EffectiveContext 返回条目产生时所在应用的名称与 Bundle ID。
 * 没有单独记录时退回来源应用；来源是本应用自身时视为未知，避免把所有截图关联在一起。
 */
func (c ClipItem) EffectiveContext() (app, bundleID string) {
	for _, pair := range [][2]string{{c.ContextApp, c.ContextBundleID}, {c.SourceApp, c.SourceBundleID}} {
		app, bundleID = strings.TrimSpace(pair[0]), strings.TrimSpace(pair[1])
		if (app != "" || bundleID != "") && !IsSelfApp(app, bundleID) {
			return app, bundleID
		}
	}
	return "", ""
}

/**
 * IsExpired 判断条目在指定时间点是否已达到敏感凭证过期时间。
 */
func (c ClipItem) IsExpired(now time.Time) bool {
	if c.ExpiresAt == nil {
		return false
	}
	return !now.Before(*c.ExpiresAt)
}

/**
 * IsProtected 判断条目是否因已置顶或已归入分组而免受自动过期与清空未置顶操作影响。
 */
func (c ClipItem) IsProtected() bool {
	return c.IsPinned || c.PinboardID != nil
}

/**
 * Pinboard 表示剪贴板分组，支持系统预置分组、智能规则分组以及本地加密私密分组。
 */
type Pinboard struct {
	ID               int64     `json:"id"`
	Name             string    `json:"name"`
	ColorToken       string    `json:"color_token"`
	SortOrder        int       `json:"sort_order"`
	IsSystem         bool      `json:"is_system"`
	SmartRuleJSON    string    `json:"smart_rule_json,omitempty"`
	SmartRuleVersion int       `json:"smart_rule_version"`
	AutoApplyEnabled bool      `json:"auto_apply_enabled"`
	IsEncrypted      bool      `json:"is_encrypted"`
	VaultID          *int64    `json:"vault_id,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

/**
 * SmartRuleCondition 描述智能分组规则树中的单条结构化匹配条件。
 */
type SmartRuleCondition struct {
	Field    RuleField    `json:"field"`
	Operator RuleOperator `json:"operator"`
	Value    string       `json:"value,omitempty"`
	Values   []string     `json:"values,omitempty"`
	Min      *int         `json:"min,omitempty"`
	Max      *int         `json:"max,omitempty"`
	Negate   bool         `json:"negate,omitempty"`
}

/**
 * SmartRuleGroup 表示版本化智能分组规则树根节点（v1 规范）。
 */
type SmartRuleGroup struct {
	Version    int                  `json:"version"`
	Match      RuleMatchMode        `json:"match"`
	Conditions []SmartRuleCondition `json:"conditions"`
}

/**
 * EncryptedVaultMeta 映射本地加密私密分组（encrypted_vaults 表）的密码学派生与恢复元数据。
 * 所有字段均仅存放公开盐值、KDF 参数、加密后的验证标签/密钥包裹与恢复密钥哈希，绝不落盘明文口令或明文密钥。
 */
type EncryptedVaultMeta struct {
	ID                   int64      `json:"id"`
	PinboardID           int64      `json:"pinboard_id"`
	KDFAlgorithm         string     `json:"kdf_algorithm"`
	KDFSalt              []byte     `json:"kdf_salt"`
	KDFMemoryKiB         uint32     `json:"kdf_memory_kib"`
	KDFIterations        uint32     `json:"kdf_iterations"`
	KDFParallelism       uint8      `json:"kdf_parallelism"`
	WrappedDEK           []byte     `json:"wrapped_dek"`
	VerifierCiphertext   []byte     `json:"verifier_ciphertext"`
	RecoveryKeyHash      []byte     `json:"recovery_key_hash"`
	RecoveryWrappedDEK   []byte     `json:"recovery_wrapped_dek"`
	RecoveryUsedAt       *time.Time `json:"recovery_used_at,omitempty"`
	TouchIDEnabled       bool       `json:"touch_id_enabled"`
	AutoLockAfterSeconds int        `json:"auto_lock_after_seconds"`
	CreatedAt            time.Time  `json:"created_at"`
	UpdatedAt            time.Time  `json:"updated_at"`
}

/**
 * OCRModelInfo 描述一个按需手动下载的本地增强 ONNX OCR 模型清单条目。
 */
type OCRModelInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description"`
	DownloadURL string `json:"download_url"`
	SHA256      string `json:"sha256"`
	SizeBytes   int64  `json:"size_bytes"`
	Languages   string `json:"languages"`
}

/**
 * OCRModelStatus 描述离线增强 OCR 模型当前的安装、下载、校验与磁盘状态。
 */
type OCRModelStatus struct {
	ModelID          string     `json:"model_id"`
	Installed        bool       `json:"installed"`
	Verified         bool       `json:"verified"`
	Downloading      bool       `json:"downloading"`
	Progress         float64    `json:"progress"`
	InstalledPath    string     `json:"installed_path,omitempty"`
	InstalledBytes   int64      `json:"installed_bytes,omitempty"`
	LastVerifiedAt   *time.Time `json:"last_verified_at,omitempty"`
	LastErrorMessage string     `json:"last_error_message,omitempty"`
}

/**
 * WindowGeometry 记录主面板上次停靠位置、悬浮尺寸、边缘抽屉/画廊自定义尺寸及所在显示器标识。
 */
type WindowGeometry struct {
	DockEdge      DockEdge `json:"dock_edge"`
	X             float64  `json:"x"`
	Y             float64  `json:"y"`
	Width         float64  `json:"width"`
	Height        float64  `json:"height"`
	DrawerWidth   float64  `json:"drawer_width"`
	GalleryHeight float64  `json:"gallery_height"`
	DisplayID     string   `json:"display_id,omitempty"`
}

/**
 * LastCaptureRegion 记录上一次成功区域截图的所在显示器标识与屏幕选区矩形，
 * 供“重复上次区域截图”功能在同会话及重启后恢复上次选区。
 */
type LastCaptureRegion struct {
	DisplayID string `json:"display_id,omitempty"`
	Region    Rect   `json:"region"`
}

/**
 * Valid 判断上次截图选区记录的宽高是否均有效（严格大于 0 且为有限数值）。
 * @returns 宽高合法时返回 true，否则返回 false。
 */
func (r LastCaptureRegion) Valid() bool {
	return r.Region.Width > 0 &&
		r.Region.Height > 0 &&
		!math.IsInf(r.Region.Width, 0) &&
		!math.IsInf(r.Region.Height, 0)
}

/**
 * BeautifySettings 保存本地截图美化的开关、背景预设、内边距、圆角与阴影偏好。
 */
type BeautifySettings struct {
	Enabled       bool   `json:"enabled"`
	PresetID      string `json:"preset_id"`
	Padding       int    `json:"padding"`
	CornerRadius  int    `json:"corner_radius"`
	ShadowEnabled bool   `json:"shadow_enabled"`
}

/**
 * DefaultBeautifySettings 返回符合视觉规范的本地截图美化默认偏好。
 * @returns 默认 BeautifySettings 配置。
 */
func DefaultBeautifySettings() BeautifySettings {
	return BeautifySettings{
		Enabled:       false,
		PresetID:      DefaultBeautifyPresetID,
		Padding:       DefaultBeautifyPadding,
		CornerRadius:  DefaultBeautifyCornerRadius,
		ShadowEnabled: true,
	}
}

/**
 * UnmarshalJSON 以 DefaultBeautifySettings 为缺省基线反序列化美化偏好，
 * 确保局部 JSON 缺省 ShadowEnabled 时维持默认 true，且显式写入 false 时完整保留。
 * @param data 原始 JSON 字节切片。
 * @returns JSON 解析失败时返回错误。
 */
func (b *BeautifySettings) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return nil
	}
	type beautifyAlias BeautifySettings
	aux := beautifyAlias(DefaultBeautifySettings())
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	*b = BeautifySettings(aux)
	return nil
}

/**
 * Normalize 对本地截图美化预设、内边距与圆角半径执行边界钳制与非法值回退。
 * @returns 归一化后的 BeautifySettings 副本。
 */
func (b BeautifySettings) Normalize() BeautifySettings {
	out := b
	out.PresetID = strings.TrimSpace(strings.ToLower(out.PresetID))
	if !IsValidBeautifyPresetID(out.PresetID) {
		out.PresetID = DefaultBeautifyPresetID
	}
	if out.Padding < MinBeautifyPadding {
		out.Padding = MinBeautifyPadding
	} else if out.Padding > MaxBeautifyPadding {
		out.Padding = MaxBeautifyPadding
	}
	if out.CornerRadius < MinBeautifyCornerRadius {
		out.CornerRadius = MinBeautifyCornerRadius
	} else if out.CornerRadius > MaxBeautifyCornerRadius {
		out.CornerRadius = MaxBeautifyCornerRadius
	}
	return out
}

/**
 * CollageSettings 保存多选图片一键拼图的布局方向、间距、外边距、对齐方式与背景色偏好。
 */
type CollageSettings struct {
	Mode          string `json:"mode"`
	Spacing       int    `json:"spacing"`
	Padding       int    `json:"padding"`
	Align         string `json:"align"`
	BackgroundHex string `json:"background_hex"`
}

/**
 * DefaultCollageSettings 返回多选图片拼图的默认偏好配置。
 * @returns 默认 CollageSettings 配置。
 */
func DefaultCollageSettings() CollageSettings {
	return CollageSettings{
		Mode:          DefaultCollageMode,
		Spacing:       DefaultCollageSpacing,
		Padding:       DefaultCollagePadding,
		Align:         DefaultCollageAlign,
		BackgroundHex: DefaultCollageBackgroundHex,
	}
}

/**
 * UnmarshalJSON 以 DefaultCollageSettings 为缺省基线反序列化拼图偏好，
 * 避免旧版或局部 JSON 缺省字段被误覆写为零值。
 * @param data 原始 JSON 字节切片。
 * @returns JSON 解析失败时返回错误。
 */
func (c *CollageSettings) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return nil
	}
	type collageAlias CollageSettings
	aux := collageAlias(DefaultCollageSettings())
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	*c = CollageSettings(aux)
	return nil
}

/**
 * Normalize 对拼图模式、对齐方式、间距、外边距与十六进制背景色执行边界归一化。
 * @returns 归一化后的 CollageSettings 副本。
 */
func (c CollageSettings) Normalize() CollageSettings {
	out := c
	out.Mode = strings.TrimSpace(strings.ToLower(out.Mode))
	if !IsValidCollageMode(out.Mode) {
		out.Mode = DefaultCollageMode
	}
	if out.Spacing < MinCollageSpacing {
		out.Spacing = MinCollageSpacing
	} else if out.Spacing > MaxCollageSpacing {
		out.Spacing = MaxCollageSpacing
	}
	if out.Padding < MinCollagePadding {
		out.Padding = MinCollagePadding
	} else if out.Padding > MaxCollagePadding {
		out.Padding = MaxCollagePadding
	}
	out.Align = strings.TrimSpace(strings.ToLower(out.Align))
	if !IsValidCollageAlign(out.Align) {
		out.Align = DefaultCollageAlign
	}
	out.BackgroundHex = normalizeHexColor(out.BackgroundHex, DefaultCollageBackgroundHex)
	return out
}

/**
 * normalizeHexColor 校验并规范化 3/6/8 位十六进制颜色为大写标准串，非法时回退默认值。
 */
func normalizeHexColor(raw string, fallback string) string {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "#") {
		return fallback
	}
	hexPart := trimmed[1:]
	switch len(hexPart) {
	case 3, 6, 8:
	default:
		return fallback
	}
	for i := 0; i < len(hexPart); i++ {
		ch := hexPart[i]
		isDigit := ch >= '0' && ch <= '9'
		isLower := ch >= 'a' && ch <= 'f'
		isUpper := ch >= 'A' && ch <= 'F'
		if !isDigit && !isLower && !isUpper {
			return fallback
		}
	}
	return "#" + strings.ToUpper(hexPart)
}

/**
 * PasteQueueItem 表示持久化存储于本地资料库中的单条顺序粘贴队列记录。
 * ClipItemID 可为空，用于承载从单段文本按换行/逗号/Tab 拆分生成的独立队列片段。
 */
type PasteQueueItem struct {
	ID          int64       `json:"id"`
	ClipItemID  *int64      `json:"clip_item_id,omitempty"`
	PayloadType ContentType `json:"payload_type"`
	Title       string      `json:"title"`
	ContentText string      `json:"content_text"`
	RichHTML    string      `json:"rich_html,omitempty"`
	MediaPath   string      `json:"media_path,omitempty"`
	// SourceType 为原记录的来源类型，仅在读取队列时填写，用来辨认自动生成的标题；原记录已删除时为空。
	SourceType SourceType       `json:"source_type,omitempty"`
	SortOrder  int              `json:"sort_order"`
	Status     PasteQueueStatus `json:"status"`
	DequeuedAt *time.Time       `json:"dequeued_at,omitempty"`
	CreatedAt  time.Time        `json:"created_at"`
}

/**
 * PasteQueueSettings 保存顺序粘贴队列的出队方向、粘贴后附加按键、自动入队、暂停与合并分隔符偏好。
 */
type PasteQueueSettings struct {
	Order          PasteQueueOrder     `json:"order"`
	SuffixKey      PasteQueueSuffixKey `json:"suffix_key"`
	AutoEnqueue    bool                `json:"auto_enqueue"`
	Paused         bool                `json:"paused"`
	MergeSeparator string              `json:"merge_separator"`
}

/**
 * DefaultPasteQueueSettings 返回符合 Product.md 5.3 节约定的默认顺序粘贴队列偏好。
 * @returns 默认 PasteQueueSettings 配置。
 */
func DefaultPasteQueueSettings() PasteQueueSettings {
	return PasteQueueSettings{
		Order:          PasteQueueOrderFIFO,
		SuffixKey:      PasteQueueSuffixNone,
		AutoEnqueue:    false,
		Paused:         false,
		MergeSeparator: DefaultQueueMergeSeparator,
	}
}

/**
 * UnmarshalJSON 以 DefaultPasteQueueSettings 为缺省基线反序列化队列配置，
 * 保证旧版 JSON 缺失 MergeSeparator 时自动补齐默认换行符，显式写入空串时忠实保留。
 * @param data 原始 JSON 字节切片。
 * @returns JSON 解析失败时返回错误。
 */
func (p *PasteQueueSettings) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return nil
	}
	type pasteQueueAlias PasteQueueSettings
	aux := pasteQueueAlias(DefaultPasteQueueSettings())
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	*p = PasteQueueSettings(aux)
	return nil
}

/**
 * Normalize 对顺序粘贴队列出队方向与附加按键枚举执行合法性归一化。
 * @returns 归一化后的 PasteQueueSettings 副本。
 */
func (p PasteQueueSettings) Normalize() PasteQueueSettings {
	out := p
	if !out.Order.Valid() {
		out.Order = PasteQueueOrderFIFO
	}
	if !out.SuffixKey.Valid() {
		out.SuffixKey = PasteQueueSuffixNone
	}
	return out
}

/**
 * QueueSnapshot 封装顺序粘贴队列当前待出队列表、计数、是否可撤销出队与运行配置快照。
 */
type QueueSnapshot struct {
	Items    []PasteQueueItem   `json:"items"`
	Count    int                `json:"count"`
	CanUndo  bool               `json:"can_undo"`
	Settings PasteQueueSettings `json:"settings"`
}

/**
 * AppSettings 表示应用全部持久化偏好设置。
 * 所有切片、映射与指针字段在读写与跨组件传递时应使用 Clone 以避免原地并发修改。
 */
type AppSettings struct {
	ThemePack                  ThemePack                 `json:"theme_pack"`
	AppearanceMode             AppearanceMode            `json:"appearance_mode"`
	PanelOpacity               int                       `json:"panel_opacity"`
	RetentionCount             RetentionCount            `json:"retention_count"`
	RetentionDays              RetentionDays             `json:"retention_days"`
	PasteMode                  PasteMode                 `json:"paste_mode"`
	DefaultPlainText           bool                      `json:"default_plain_text"`
	ForcePlainTextBundles      []string                  `json:"force_plain_text_bundles"`
	EdgeSnapEnabled            bool                      `json:"edge_snap_enabled"`
	DockEdge                   DockEdge                  `json:"dock_edge"`
	WindowGeometry             WindowGeometry            `json:"window_geometry"`
	IgnoredBundleIDs           []string                  `json:"ignored_bundle_ids"`
	SecretTTLSeconds           SecretTTLSeconds          `json:"secret_ttl_seconds"`
	HideStatusBarIcon          bool                      `json:"hide_status_bar_icon"`
	LaunchAtLogin              bool                      `json:"launch_at_login"`
	SafeBlurEnabled            bool                      `json:"safe_blur_enabled"`
	GlobalShortcuts            map[ShortcutAction]string `json:"global_shortcuts"`
	AutoSaveScreenshot         bool                      `json:"auto_save_screenshot"`
	ScreenshotFormat           ImageFormat               `json:"screenshot_format"`
	ScreenshotSaveDir          string                    `json:"screenshot_save_dir"`
	ManualSaveMode             ManualSaveMode            `json:"manual_save_mode"`
	PinAcrossSpaces            bool                      `json:"pin_across_spaces"`
	QRCodeAutoOpenURL          bool                      `json:"qr_code_auto_open_url"`
	HidePanelOnCapture         bool                      `json:"hide_panel_on_capture"`
	LastCaptureRegion          *LastCaptureRegion        `json:"last_capture_region,omitempty"`
	DefaultWindowShadowCapture bool                      `json:"default_window_shadow_capture"`
	Beautify                   BeautifySettings          `json:"beautify"`
	Collage                    CollageSettings           `json:"collage"`
	TrashRetentionHours        int                       `json:"trash_retention_hours"`
	PasteQueue                 PasteQueueSettings        `json:"paste_queue"`
	SmartRuleAutoAssign        bool                      `json:"smart_rule_auto_assign"`
	ScreenShareAutoBlur        bool                      `json:"screen_share_auto_blur"`
	ScreenShareProcessList     []string                  `json:"screen_share_process_list"`
	VaultAutoLockSeconds       int                       `json:"vault_auto_lock_seconds"`
	OCREngine                  OCREngine                 `json:"ocr_engine"`
	OCRModelID                 string                    `json:"ocr_model_id"`

	/**
	 * 以下同步配置只描述「是否同步、经由哪里」。口令、WebDAV 密码与配对密钥一律存放在系统钥匙串，
	 * 不得新增到本结构体：设置表是明文，并且会进入升级备份。
	 */
	SyncEnabled         bool          `json:"sync_enabled"`
	SyncTransport       SyncTransport `json:"sync_transport"`
	SyncWebDAVURL       string        `json:"sync_webdav_url"`
	SyncWebDAVUsername  string        `json:"sync_webdav_username"`
	SyncIntervalMinutes int           `json:"sync_interval_minutes"`
	SyncDeviceName      string        `json:"sync_device_name"`
	SyncIncludeImages   bool          `json:"sync_include_images"`

	/** InterfaceLanguage 为界面语言，空值表示跟随系统。 */
	InterfaceLanguage InterfaceLanguage `json:"interface_language"`

	/** QuickPasteModifier 为数字速贴修饰键。 */
	QuickPasteModifier QuickPasteModifier `json:"quick_paste_modifier"`
	/** CanvasShortcuts 为截图画布单键映射。 */
	CanvasShortcuts map[CanvasAction]string `json:"canvas_shortcuts"`
	/** ItemShortcuts 为单条记录专属全局快捷键绑定。 */
	ItemShortcuts []ItemShortcut `json:"item_shortcuts"`
	/** AutoCheckUpdates 控制是否在后台自动检查更新，默认关闭以坚持零主动联网。 */
	AutoCheckUpdates bool `json:"auto_check_updates"`
}

/**
 * DefaultScreenShareProcessList 返回内置的主流视频会议与屏幕录制应用进程或 Bundle 匹配名单。
 * 用于屏幕共享/录屏自动开启安全模糊保护（F-11）。
 */
func DefaultScreenShareProcessList() []string {
	return []string{
		"zoom.us",
		"TencentMeeting",
		"Lark",
		"Feishu",
		"DingTalk",
		"Microsoft Teams",
		"OBS",
		"QuickTime Player",
		"Loom",
		"Discord",
		"Slack",
		"Webex",
		"ScreenFlow",
	}
}

/**
 * DefaultScreenshotSaveDir 返回截图默认的本地保存目录路径（~/Pictures/AmberClipper）。
 * 若当前环境无法解析用户主目录，则安全回退至相对路径 Pictures/AmberClipper。
 * @returns 默认截图保存目录路径。
 */
func DefaultScreenshotSaveDir() string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return filepath.Join("Pictures", "AmberClipper")
	}
	return filepath.Join(home, "Pictures", "AmberClipper")
}

/**
 * DefaultIgnoredBundleIDs 返回内置的主流密码管理器与 macOS 钥匙串应用 Bundle ID 忽略名单。
 */
func DefaultIgnoredBundleIDs() []string {
	return []string{
		"com.1password.1password",
		"com.agilebits.onepassword7",
		"com.bitwarden.desktop",
		"org.keepassxc.keepassxc",
		"com.dashlane.Dashlane",
		"com.lastpass.LastPass",
		"in.sinew.Enpass-Desktop",
		"com.strongboxsafe.strongbox",
		"com.apple.Passwords",
		"com.apple.keychainaccess",
	}
}

/**
 * DefaultForcePlainTextBundles 返回默认强制纯文本粘贴的目标应用 Bundle ID 名单（终端与代码编辑器）。
 */
func DefaultForcePlainTextBundles() []string {
	return []string{
		"com.apple.Terminal",
		"com.googlecode.iterm2",
		"com.mitchellh.ghostty",
		"dev.warp.Warp-Stable",
		"com.microsoft.VSCode",
		"com.todesktop.230313mzl4w4u92",
		"com.apple.dt.Xcode",
	}
}

/**
 * DefaultGlobalShortcuts 返回对齐 Product.md 7.1 节的默认 macOS 全局快捷键映射表。
 */
func DefaultGlobalShortcuts() map[ShortcutAction]string {
	return map[ShortcutAction]string{
		ShortcutCaptureRegion:    "⌘⇧A",
		ShortcutCaptureRepeat:    "⌘⇧D",
		ShortcutCaptureScroll:    "⌥C",
		ShortcutCaptureOCR:       "⌘⇧T",
		ShortcutTogglePanel:      "⌘⇧V",
		ShortcutDirectPlainPaste: "⌘⌥⇧V",
		ShortcutQuickList:        "⌥V",
		ShortcutResetPanel:       "⌘\\",
		ShortcutPrevPinboard:     "⌘[",
		ShortcutNextPinboard:     "⌘]",
	}
}

/**
 * DefaultAppSettings 返回符合 Product.md 与 DESIGN.md 约定的默认应用设置。
 */
func DefaultAppSettings() AppSettings {
	return AppSettings{
		ThemePack:             ThemePackAmber,
		AppearanceMode:        AppearanceModeSystem,
		PanelOpacity:          DefaultPanelOpacity,
		RetentionCount:        RetentionCount1000,
		RetentionDays:         RetentionDays30,
		PasteMode:             PasteModeDirect,
		DefaultPlainText:      false,
		ForcePlainTextBundles: DefaultForcePlainTextBundles(),
		EdgeSnapEnabled:       true,
		DockEdge:              DockEdgeCenter,
		WindowGeometry: WindowGeometry{
			DockEdge:      DockEdgeCenter,
			Width:         944,
			Height:        656,
			DrawerWidth:   DefaultDrawerWidth,
			GalleryHeight: DefaultGalleryHeight,
		},
		IgnoredBundleIDs:           DefaultIgnoredBundleIDs(),
		SecretTTLSeconds:           SecretTTL90,
		HideStatusBarIcon:          false,
		LaunchAtLogin:              false,
		SafeBlurEnabled:            false,
		GlobalShortcuts:            DefaultGlobalShortcuts(),
		AutoSaveScreenshot:         false,
		ScreenshotFormat:           ImageFormatPNG,
		ScreenshotSaveDir:          "",
		ManualSaveMode:             ManualSaveAskEachTime,
		PinAcrossSpaces:            true,
		QRCodeAutoOpenURL:          false,
		HidePanelOnCapture:         true,
		LastCaptureRegion:          nil,
		DefaultWindowShadowCapture: false,
		Beautify:                   DefaultBeautifySettings(),
		Collage:                    DefaultCollageSettings(),
		TrashRetentionHours:        DefaultTrashRetentionHours,
		PasteQueue:                 DefaultPasteQueueSettings(),
		SmartRuleAutoAssign:        true,
		ScreenShareAutoBlur:        false,
		ScreenShareProcessList:     DefaultScreenShareProcessList(),
		VaultAutoLockSeconds:       DefaultVaultAutoLockSeconds,
		OCREngine:                  OCREngineAppleVision,
		OCRModelID:                 DefaultOCRModelID,
		SyncTransport:              SyncTransportNone,
		SyncIntervalMinutes:        DefaultSyncIntervalMinutes,
		InterfaceLanguage:          InterfaceLanguageSystem,
		QuickPasteModifier:         QuickPasteModifierCommand,
		CanvasShortcuts:            DefaultCanvasShortcuts(),
		ItemShortcuts:              []ItemShortcut{},
		AutoCheckUpdates:           false,
	}
}

/**
 * SyncActive 判断同步是否应当运行：总开关开启，并且已经选定传输方式。
 */
func (s AppSettings) SyncActive() bool {
	return s.SyncEnabled && s.SyncTransport != SyncTransportNone
}

/**
 * NormalizeWebDAVURL 校验 WebDAV 地址并返回可以持久化的形式，空地址原样返回。
 * 地址里夹带的账号与密码会被拒绝：设置表是明文，凭证只能进入系统钥匙串。
 * @returns 协议不是 http 或 https、缺少主机名、含有用户信息或片段时返回 ErrInvalidArgument。
 */
func NormalizeWebDAVURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	// 解析失败的错误文本会带上原始地址，其中可能含有密码，因此不向外传递。
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: malformed webdav url", ErrInvalidArgument)
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Hostname() == "" {
		return "", fmt.Errorf("%w: webdav url must be an http or https address", ErrInvalidArgument)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("%w: webdav url must not carry credentials, query or fragment", ErrInvalidArgument)
	}
	u.Scheme = scheme
	return u.String(), nil
}

/**
 * EffectiveScreenshotSaveDir 返回运行时实际生效的截图保存目录；
 * 当 ScreenshotSaveDir 未配置或仅含空白字符时回退至 DefaultScreenshotSaveDir。
 * @returns 截图落盘使用的目录路径。
 */
func (s AppSettings) EffectiveScreenshotSaveDir() string {
	if trimmed := strings.TrimSpace(s.ScreenshotSaveDir); trimmed != "" {
		return trimmed
	}
	return DefaultScreenshotSaveDir()
}

/**
 * UnmarshalJSON 以 DefaultAppSettings 为缺省基线反序列化配置 JSON。
 * 当旧版配置 JSON 缺失 PinAcrossSpaces、HidePanelOnCapture、EdgeSnapEnabled 等默认 true 的布尔字段时，
 * 自动保留合理默认 true，同时完整尊重 JSON 中显式写入的 false 值。
 * @param data 原始 JSON 字节切片。
 * @returns JSON 语法或字段类型不合法时返回解析错误。
 */
func (s *AppSettings) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return nil
	}
	type appSettingsAlias AppSettings
	aux := appSettingsAlias(DefaultAppSettings())
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	*s = AppSettings(aux)
	return nil
}

/**
 * Clone 深拷贝 AppSettings 中的切片、映射与指针字段，避免外部修改污染内部缓存或信号状态。
 */
func (s AppSettings) Clone() AppSettings {
	out := s
	out.ForcePlainTextBundles = slices.Clone(s.ForcePlainTextBundles)
	out.IgnoredBundleIDs = slices.Clone(s.IgnoredBundleIDs)
	out.ScreenShareProcessList = slices.Clone(s.ScreenShareProcessList)
	if s.GlobalShortcuts != nil {
		out.GlobalShortcuts = maps.Clone(s.GlobalShortcuts)
	}
	if s.CanvasShortcuts != nil {
		out.CanvasShortcuts = maps.Clone(s.CanvasShortcuts)
	}
	out.ItemShortcuts = slices.Clone(s.ItemShortcuts)
	if s.LastCaptureRegion != nil {
		regionCopy := *s.LastCaptureRegion
		out.LastCaptureRegion = &regionCopy
	}
	return out
}

/**
 * Normalize 对设置值进行合法性归一化与缺省补全，确保不透明度、枚举和窗口停靠信息始终有效。
 */
func (s AppSettings) Normalize() AppSettings {
	defaults := DefaultAppSettings()
	out := s.Clone()

	if !out.ThemePack.Valid() {
		out.ThemePack = defaults.ThemePack
	}
	if !out.AppearanceMode.Valid() {
		out.AppearanceMode = defaults.AppearanceMode
	}
	if out.PanelOpacity < MinPanelOpacity {
		out.PanelOpacity = MinPanelOpacity
	} else if out.PanelOpacity > MaxPanelOpacity {
		out.PanelOpacity = MaxPanelOpacity
	}
	if !out.RetentionCount.Valid() {
		out.RetentionCount = defaults.RetentionCount
	}
	if !out.RetentionDays.Valid() {
		out.RetentionDays = defaults.RetentionDays
	}
	if !out.PasteMode.Valid() {
		out.PasteMode = defaults.PasteMode
	}
	if !out.DockEdge.Valid() {
		out.DockEdge = defaults.DockEdge
	}
	if !out.WindowGeometry.DockEdge.Valid() {
		out.WindowGeometry.DockEdge = out.DockEdge
	}
	if out.WindowGeometry.DrawerWidth <= 0 {
		out.WindowGeometry.DrawerWidth = DefaultDrawerWidth
	}
	if out.WindowGeometry.GalleryHeight <= 0 {
		out.WindowGeometry.GalleryHeight = DefaultGalleryHeight
	}
	if !out.SecretTTLSeconds.Valid() {
		out.SecretTTLSeconds = defaults.SecretTTLSeconds
	}
	if !out.ScreenshotFormat.Valid() {
		out.ScreenshotFormat = defaults.ScreenshotFormat
	}
	out.ScreenshotSaveDir = strings.TrimSpace(out.ScreenshotSaveDir)
	if !out.ManualSaveMode.Valid() {
		out.ManualSaveMode = defaults.ManualSaveMode
	}
	if out.LastCaptureRegion != nil {
		out.LastCaptureRegion.DisplayID = strings.TrimSpace(out.LastCaptureRegion.DisplayID)
		if !out.LastCaptureRegion.Valid() {
			out.LastCaptureRegion = nil
		}
	}
	out.Beautify = out.Beautify.Normalize()
	out.Collage = out.Collage.Normalize()
	if out.TrashRetentionHours <= 0 {
		out.TrashRetentionHours = DefaultTrashRetentionHours
	} else if out.TrashRetentionHours > MaxTrashRetentionHours {
		out.TrashRetentionHours = MaxTrashRetentionHours
	}
	out.PasteQueue = out.PasteQueue.Normalize()
	if out.VaultAutoLockSeconds < MinVaultAutoLockSeconds {
		out.VaultAutoLockSeconds = DefaultVaultAutoLockSeconds
	} else if out.VaultAutoLockSeconds > MaxVaultAutoLockSeconds {
		out.VaultAutoLockSeconds = MaxVaultAutoLockSeconds
	}
	if !out.OCREngine.Valid() {
		out.OCREngine = OCREngineAppleVision
	}
	out.OCRModelID = strings.TrimSpace(out.OCRModelID)
	if out.OCRModelID == "" {
		out.OCRModelID = DefaultOCRModelID
	}

	if !out.SyncTransport.Valid() {
		out.SyncTransport = SyncTransportNone
	}
	if normalized, err := NormalizeWebDAVURL(out.SyncWebDAVURL); err == nil {
		out.SyncWebDAVURL = normalized
	} else {
		// 非法地址可能夹带凭证，宁可清空也不写入设置表。
		out.SyncWebDAVURL = ""
	}
	out.SyncWebDAVUsername = strings.TrimSpace(out.SyncWebDAVUsername)
	if out.SyncIntervalMinutes <= 0 {
		out.SyncIntervalMinutes = DefaultSyncIntervalMinutes
	} else if out.SyncIntervalMinutes > MaxSyncIntervalMinutes {
		out.SyncIntervalMinutes = MaxSyncIntervalMinutes
	}
	out.SyncDeviceName = strings.TrimSpace(out.SyncDeviceName)
	if runes := []rune(out.SyncDeviceName); len(runes) > MaxSyncDeviceNameRunes {
		out.SyncDeviceName = strings.TrimSpace(string(runes[:MaxSyncDeviceNameRunes]))
	}
	if !out.InterfaceLanguage.Valid() {
		out.InterfaceLanguage = InterfaceLanguageSystem
	}

	out.IgnoredBundleIDs = normalizeBundleList(out.IgnoredBundleIDs)
	out.ForcePlainTextBundles = normalizeBundleList(out.ForcePlainTextBundles)
	out.ScreenShareProcessList = normalizeBundleList(out.ScreenShareProcessList)

	mergedShortcuts := DefaultGlobalShortcuts()
	for action, combo := range out.GlobalShortcuts {
		if action.Valid() {
			trimmed := strings.TrimSpace(combo)
			if trimmed != "" {
				mergedShortcuts[action] = trimmed
			}
		}
	}
	out.GlobalShortcuts = mergedShortcuts

	if !out.QuickPasteModifier.Valid() {
		out.QuickPasteModifier = defaults.QuickPasteModifier
	}
	out.CanvasShortcuts = normalizeCanvasShortcuts(out.CanvasShortcuts)
	out.ItemShortcuts = normalizeItemShortcuts(out.ItemShortcuts)
	return out
}

/**
 * normalizeBundleList 去除空白并按大小写不敏感方式对 Bundle ID 切片去重，保留首次出现顺序。
 */
func normalizeBundleList(list []string) []string {
	if len(list) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(list))
	out := make([]string, 0, len(list))
	for _, raw := range list {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		key := strings.ToLower(trimmed)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

/**
 * SearchQuery 定义全文检索、类型/分组/时间/来源组合筛选与分页参数。
 */
type SearchQuery struct {
	Keyword                string        `json:"keyword,omitempty"`
	ContentTypes           []ContentType `json:"content_types,omitempty"`
	PinboardID             *int64        `json:"pinboard_id,omitempty"`
	TimeRange              TimeRange     `json:"time_range,omitempty"`
	SourceApp              string        `json:"source_app,omitempty"`
	IncludeDeleted         bool          `json:"include_deleted,omitempty"`
	OnlyDeleted            bool          `json:"only_deleted,omitempty"`
	ExcludeEncryptedLocked bool          `json:"exclude_encrypted_locked,omitempty"`
	Limit                  int           `json:"limit,omitempty"`
	Offset                 int           `json:"offset,omitempty"`
}

/**
 * SearchResult 封装分页查询结果与总数信息。
 */
type SearchResult struct {
	Items   []ClipItem `json:"items"`
	Total   int        `json:"total"`
	HasMore bool       `json:"has_more"`
}

/**
 * SourceAppStat 表示高频来源应用统计信息，供主面板来源筛选前 6 展示。
 */
type SourceAppStat struct {
	SourceApp      string `json:"source_app"`
	SourceBundleID string `json:"source_bundle_id"`
	Count          int    `json:"count"`
}

/**
 * CleanupResult 记录彻底删除、过期清理或超限裁剪所移除的条目与关联磁盘媒体路径。
 */
type CleanupResult struct {
	DeletedIDs        []int64  `json:"deleted_ids"`
	RemovedMediaPaths []string `json:"removed_media_paths"`
	Count             int      `json:"count"`
}
