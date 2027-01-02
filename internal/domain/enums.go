package domain

import (
	"time"

	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * ContentType 表示剪贴板与截图资料库支持的 10 类标准内容类型。
 */
type ContentType string

const (
	/** ContentTypeText 表示普通纯文本内容。 */
	ContentTypeText ContentType = "text"
	/** ContentTypeRichText 表示包含富文本 HTML 格式的内容。 */
	ContentTypeRichText ContentType = "richtext"
	/** ContentTypeCode 表示程序源代码或配置片段。 */
	ContentTypeCode ContentType = "code"
	/** ContentTypeLink 表示标准网址链接。 */
	ContentTypeLink ContentType = "link"
	/** ContentTypeImage 表示外部复制图片或本机截图。 */
	ContentTypeImage ContentType = "image"
	/** ContentTypeColor 表示 HEX、RGB、HSL 或 OKLCH 等色值文本。 */
	ContentTypeColor ContentType = "color"
	/** ContentTypeFile 表示单个或多个本地文件路径。 */
	ContentTypeFile ContentType = "file"
	/** ContentTypeFolder 表示本地目录路径。 */
	ContentTypeFolder ContentType = "folder"
	/** ContentTypeTemplate 表示包含动态占位符变量的模板文本。 */
	ContentTypeTemplate ContentType = "template"
	/** ContentTypeSecret 表示私钥、令牌、证件号等需要自动销毁的敏感凭证。 */
	ContentTypeSecret ContentType = "secret"
)

/**
 * AllContentTypes 返回全部 10 类内容类型的固定有序切片。
 */
func AllContentTypes() []ContentType {
	return []ContentType{
		ContentTypeText,
		ContentTypeRichText,
		ContentTypeCode,
		ContentTypeLink,
		ContentTypeImage,
		ContentTypeColor,
		ContentTypeFile,
		ContentTypeFolder,
		ContentTypeTemplate,
		ContentTypeSecret,
	}
}

/**
 * Valid 判断内容类型是否属于受支持的 10 类枚举之一。
 */
func (t ContentType) Valid() bool {
	switch t {
	case ContentTypeText,
		ContentTypeRichText,
		ContentTypeCode,
		ContentTypeLink,
		ContentTypeImage,
		ContentTypeColor,
		ContentTypeFile,
		ContentTypeFolder,
		ContentTypeTemplate,
		ContentTypeSecret:
		return true
	default:
		return false
	}
}

/**
 * Label 返回内容类型对应的展示名称。，随界面语言变化，不可用于存储或比较
 */
func (t ContentType) Label() string {
	switch t {
	case ContentTypeText:
		return locales.DomainTypeText()
	case ContentTypeRichText:
		return locales.DomainTypeRichText()
	case ContentTypeCode:
		return locales.DomainTypeCode()
	case ContentTypeLink:
		return locales.DomainTypeLink()
	case ContentTypeImage:
		return locales.DomainTypeImage()
	case ContentTypeColor:
		return locales.DomainTypeColor()
	case ContentTypeFile:
		return locales.DomainTypeFile()
	case ContentTypeFolder:
		return locales.DomainTypeFolder()
	case ContentTypeTemplate:
		return locales.DomainTypeTemplate()
	case ContentTypeSecret:
		return locales.DomainTypeSecret()
	default:
		return locales.CommonUnknown()
	}
}

/**
 * SourceType 标识条目的采集来源渠道。
 */
type SourceType string

const (
	/** SourceTypeSystemCopy 表示通过系统剪贴板轮询捕获的记录。 */
	SourceTypeSystemCopy SourceType = "system_copy"
	/** SourceTypeLocalScreenshot 表示由本机截图引擎直接入库的记录。 */
	SourceTypeLocalScreenshot SourceType = "local_screenshot"
)

/**
 * Valid 判断来源类型是否合法。
 */
func (s SourceType) Valid() bool {
	return s == SourceTypeSystemCopy || s == SourceTypeLocalScreenshot
}

/**
 * Label 返回来源类型的展示名称，随界面语言变化，不可用于存储或比较。
 */
func (s SourceType) Label() string {
	switch s {
	case SourceTypeLocalScreenshot:
		return locales.DomainSourceScreenshot()
	case SourceTypeSystemCopy:
		return locales.DomainSourceSystemCopy()
	default:
		return locales.DomainSourceUnknown()
	}
}

/**
 * DockEdge 表示剪切板主面板当前的悬浮或四边吸附停靠位置。
 */
type DockEdge string

const (
	/** DockEdgeCenter 表示默认屏幕居中悬浮态。 */
	DockEdgeCenter DockEdge = "center"
	/** DockEdgeLeft 表示左侧边缘抽屉吸附态。 */
	DockEdgeLeft DockEdge = "left"
	/** DockEdgeRight 表示右侧边缘抽屉吸附态。 */
	DockEdgeRight DockEdge = "right"
	/** DockEdgeTop 表示顶部边缘横向画廊吸附态。 */
	DockEdgeTop DockEdge = "top"
	/** DockEdgeBottom 表示底部边缘横向画廊吸附态。 */
	DockEdgeBottom DockEdge = "bottom"
)

/**
 * Valid 判断停靠位置枚举是否合法。
 */
func (e DockEdge) Valid() bool {
	switch e {
	case DockEdgeCenter, DockEdgeLeft, DockEdgeRight, DockEdgeTop, DockEdgeBottom:
		return true
	default:
		return false
	}
}

/**
 * AppearanceMode 表示应用深浅色外观跟随模式。
 */
type AppearanceMode string

const (
	/** AppearanceModeSystem 表示跟随 macOS 系统浅色或深色外观自动切换。 */
	AppearanceModeSystem AppearanceMode = "system"
	/** AppearanceModeLight 表示强制浅色外观。 */
	AppearanceModeLight AppearanceMode = "light"
	/** AppearanceModeDark 表示强制深色外观。 */
	AppearanceModeDark AppearanceMode = "dark"
)

/**
 * Valid 判断外观模式是否合法。
 */
func (m AppearanceMode) Valid() bool {
	return m == AppearanceModeSystem || m == AppearanceModeLight || m == AppearanceModeDark
}

/**
 * ThemePack 表示语义主题色包选择。
 */
type ThemePack string

const (
	/** ThemePackAmber 表示默认品牌色包（浅色暖玉琥珀与深色烟熏琥珀）。 */
	ThemePackAmber ThemePack = "amber"
	/** ThemePackCool 表示可选清冷色包（浅色冰雾静蓝与深色松墨青灰）。 */
	ThemePackCool ThemePack = "cool"
)

/**
 * Valid 判断主题色包是否合法。
 */
func (p ThemePack) Valid() bool {
	return p == ThemePackAmber || p == ThemePackCool
}

/**
 * PasteMode 表示在剪切板主面板选中条目后的默认粘贴行为。
 */
type PasteMode string

const (
	/** PasteModeDirect 表示隐藏面板并向原前台应用模拟发送粘贴事件。 */
	PasteModeDirect PasteMode = "direct"
	/** PasteModeCopyOnly 表示仅写入系统剪贴板，适用于无辅助功能权限降级场景。 */
	PasteModeCopyOnly PasteMode = "copy_only"
)

/**
 * Valid 判断粘贴模式是否合法。
 */
func (m PasteMode) Valid() bool {
	return m == PasteModeDirect || m == PasteModeCopyOnly
}

/**
 * RetentionCount 表示剪贴板未置顶历史的保留条数上限，0 表示无限制。
 */
type RetentionCount int

const (
	/** RetentionCountUnlimited 表示不限制历史保留条数。 */
	RetentionCountUnlimited RetentionCount = 0
	/** RetentionCount300 表示最多保留 300 条未受保护历史。 */
	RetentionCount300 RetentionCount = 300
	/** RetentionCount1000 表示默认最多保留 1,000 条未受保护历史。 */
	RetentionCount1000 RetentionCount = 1000
	/** RetentionCount5000 表示最多保留 5,000 条未受保护历史。 */
	RetentionCount5000 RetentionCount = 5000
)

/**
 * Valid 判断保留条数上限是否为规范允许档位。
 */
func (c RetentionCount) Valid() bool {
	switch c {
	case RetentionCountUnlimited, RetentionCount300, RetentionCount1000, RetentionCount5000:
		return true
	default:
		return false
	}
}

/**
 * RetentionDays 表示剪贴板未置顶历史的保留天数上限，0 表示永久保留。
 */
type RetentionDays int

const (
	/** RetentionDaysForever 表示永久保留历史记录。 */
	RetentionDaysForever RetentionDays = 0
	/** RetentionDays7 表示保留近 7 天历史记录。 */
	RetentionDays7 RetentionDays = 7
	/** RetentionDays30 表示默认保留近 30 天历史记录。 */
	RetentionDays30 RetentionDays = 30
	/** RetentionDays90 表示保留近 90 天历史记录。 */
	RetentionDays90 RetentionDays = 90
	/** RetentionDays365 表示保留近 1 年历史记录。 */
	RetentionDays365 RetentionDays = 365
)

/**
 * Valid 判断保留天数上限是否为规范允许档位。
 */
func (d RetentionDays) Valid() bool {
	switch d {
	case RetentionDaysForever, RetentionDays7, RetentionDays30, RetentionDays90, RetentionDays365:
		return true
	default:
		return false
	}
}

/**
 * SecretTTLSeconds 表示敏感凭证自动销毁倒计时秒数，0 表示关闭自动销毁。
 */
type SecretTTLSeconds int

const (
	/** SecretTTLDisabled 表示关闭敏感凭证自动销毁。 */
	SecretTTLDisabled SecretTTLSeconds = 0
	/** SecretTTL30 表示 30 秒后自动销毁敏感凭证。 */
	SecretTTL30 SecretTTLSeconds = 30
	/** SecretTTL90 表示默认 90 秒后自动销毁敏感凭证。 */
	SecretTTL90 SecretTTLSeconds = 90
	/** SecretTTL300 表示 5 分钟（300 秒）后自动销毁敏感凭证。 */
	SecretTTL300 SecretTTLSeconds = 300
)

/**
 * Valid 判断敏感凭证销毁时长是否为规范允许档位。
 */
func (s SecretTTLSeconds) Valid() bool {
	switch s {
	case SecretTTLDisabled, SecretTTL30, SecretTTL90, SecretTTL300:
		return true
	default:
		return false
	}
}

/**
 * Duration 将敏感凭证销毁秒数转换为标准时间间隔。
 */
func (s SecretTTLSeconds) Duration() time.Duration {
	if s <= 0 {
		return 0
	}
	return time.Duration(s) * time.Second
}

/**
 * TimeRange 表示历史检索时的时间范围筛选项。
 */
type TimeRange string

const (
	/** TimeRangeAll 表示不限制时间范围。 */
	TimeRangeAll TimeRange = "all"
	/** TimeRangeToday 表示仅筛选今天产生的记录。 */
	TimeRangeToday TimeRange = "today"
	/** TimeRangeLast7Days 表示仅筛选近 7 天内产生的记录。 */
	TimeRangeLast7Days TimeRange = "7d"
	/** TimeRangeLast30Days 表示仅筛选近 30 天内产生的记录。 */
	TimeRangeLast30Days TimeRange = "30d"
)

/**
 * Valid 判断时间筛选范围是否合法。
 */
func (r TimeRange) Valid() bool {
	switch r {
	case "", TimeRangeAll, TimeRangeToday, TimeRangeLast7Days, TimeRangeLast30Days:
		return true
	default:
		return false
	}
}

/**
 * ShortcutAction 标识全局快捷键对应的应用动作键名，对齐 Product.md 7.1 节定义。
 */
type ShortcutAction string

const (
	/** ShortcutCaptureRegion 触发区域截图。 */
	ShortcutCaptureRegion ShortcutAction = "capture_region"
	/** ShortcutCaptureRepeat 触发重复上次区域截图。 */
	ShortcutCaptureRepeat ShortcutAction = "capture_repeat"
	/** ShortcutCaptureScroll 触发滚动长截图。 */
	ShortcutCaptureScroll ShortcutAction = "capture_scroll"
	/** ShortcutCaptureOCR 触发截图并直接离线 OCR。 */
	ShortcutCaptureOCR ShortcutAction = "capture_ocr"
	/** ShortcutTogglePanel 呼出或隐藏剪切板主面板。 */
	ShortcutTogglePanel ShortcutAction = "toggle_panel"
	/** ShortcutDirectPlainPaste 无面板纯文本直贴当前最新项。 */
	ShortcutDirectPlainPaste ShortcutAction = "direct_plain_paste"
	/** ShortcutQuickList 在光标位置呼出极速列表。 */
	ShortcutQuickList ShortcutAction = "quick_list"
	/** ShortcutResetPanel 固定面板或复位回当前屏幕居中。 */
	ShortcutResetPanel ShortcutAction = "reset_panel"
	/** ShortcutPrevPinboard 切换至上一个分组。 */
	ShortcutPrevPinboard ShortcutAction = "prev_pinboard"
	/** ShortcutNextPinboard 切换至下一个分组。 */
	ShortcutNextPinboard ShortcutAction = "next_pinboard"
)

/**
 * AllShortcutActions 返回全部全局快捷键动作的固定有序切片。
 */
func AllShortcutActions() []ShortcutAction {
	return []ShortcutAction{
		ShortcutCaptureRegion,
		ShortcutCaptureRepeat,
		ShortcutCaptureScroll,
		ShortcutCaptureOCR,
		ShortcutTogglePanel,
		ShortcutDirectPlainPaste,
		ShortcutQuickList,
		ShortcutResetPanel,
		ShortcutPrevPinboard,
		ShortcutNextPinboard,
	}
}

/**
 * Valid 判断快捷键动作标识是否合法。
 */
func (a ShortcutAction) Valid() bool {
	switch a {
	case ShortcutCaptureRegion,
		ShortcutCaptureRepeat,
		ShortcutCaptureScroll,
		ShortcutCaptureOCR,
		ShortcutTogglePanel,
		ShortcutDirectPlainPaste,
		ShortcutQuickList,
		ShortcutResetPanel,
		ShortcutPrevPinboard,
		ShortcutNextPinboard:
		return true
	default:
		return false
	}
}

/**
 * Label 返回全局快捷键动作在当前语言下的名称，供设置页与冲突提示统一使用。
 */
func (a ShortcutAction) Label() string {
	switch a {
	case ShortcutCaptureRegion:
		return locales.SettingsKeyCapture()
	case ShortcutCaptureRepeat:
		return locales.SettingsKeyRepeat()
	case ShortcutCaptureScroll:
		return locales.SettingsKeyScroll()
	case ShortcutCaptureOCR:
		return locales.SettingsKeyOCR()
	case ShortcutTogglePanel:
		return locales.SettingsKeyPanel()
	case ShortcutDirectPlainPaste:
		return locales.SettingsKeyPlainPaste()
	case ShortcutQuickList:
		return locales.SettingsKeyQuickList()
	case ShortcutResetPanel:
		return locales.SettingsKeyResetPanel()
	case ShortcutPrevPinboard:
		return locales.SettingsKeyPrevGroup()
	case ShortcutNextPinboard:
		return locales.SettingsKeyNextGroup()
	default:
		return string(a)
	}
}

/**
 * ImageFormat 表示截图自动保存与手动导出支持的图像文件格式。
 */
type ImageFormat string

const (
	/** ImageFormatPNG 表示无损 PNG 图片格式（默认）。 */
	ImageFormatPNG ImageFormat = "png"
	/** ImageFormatJPG 表示有损压缩 JPG 图片格式。 */
	ImageFormatJPG ImageFormat = "jpg"
)

/**
 * Valid 判断截图图片格式是否属于受支持的格式枚举。
 * @returns 合法返回 true，否则返回 false。
 */
func (f ImageFormat) Valid() bool {
	return f == ImageFormatPNG || f == ImageFormatJPG
}

/**
 * Label 返回截图图片格式对应的展示标签。，随界面语言变化，不可用于存储或比较
 * @returns 展示名称。
 */
func (f ImageFormat) Label() string {
	switch f {
	case ImageFormatPNG:
		return locales.DomainImagePNG()
	case ImageFormatJPG:
		return locales.DomainImageJPG()
	default:
		return locales.DomainImageUnknown()
	}
}

/**
 * ManualSaveMode 表示用户在截图画布触发手动保存时的路径选择行为。
 */
type ManualSaveMode string

const (
	/** ManualSaveFixedDir 表示直接写入已配置的固定保存目录。 */
	ManualSaveFixedDir ManualSaveMode = "fixed_dir"
	/** ManualSaveAskEachTime 表示每次手动保存时弹出系统保存对话框（默认）。 */
	ManualSaveAskEachTime ManualSaveMode = "ask_each_time"
)

/**
 * Valid 判断手动保存方式是否属于受支持的枚举值。
 * @returns 合法返回 true，否则返回 false。
 */
func (m ManualSaveMode) Valid() bool {
	return m == ManualSaveFixedDir || m == ManualSaveAskEachTime
}

/**
 * Label 返回手动保存方式对应的展示标签。，随界面语言变化，不可用于存储或比较
 * @returns 展示名称。
 */
func (m ManualSaveMode) Label() string {
	switch m {
	case ManualSaveFixedDir:
		return locales.DomainSaveFixedFolder()
	case ManualSaveAskEachTime:
		return locales.DomainSaveAskEachTime()
	default:
		return locales.DomainSaveUnknown()
	}
}

/**
 * WindowCaptureMode 表示窗口吸附截图时的捕获模式（矩形裁切或独立窗口透明阴影）。
 */
type WindowCaptureMode string

const (
	/** WindowCaptureModeRect 表示按窗口外接矩形裁切当前冻结画面。 */
	WindowCaptureModeRect WindowCaptureMode = "rect"
	/** WindowCaptureModeWindowShadow 表示独立捕获目标窗口并保留原生透明圆角与阴影。 */
	WindowCaptureModeWindowShadow WindowCaptureMode = "window_shadow"
)

/**
 * Valid 判断窗口捕获模式是否合法。
 * @returns 合法返回 true，否则返回 false。
 */
func (m WindowCaptureMode) Valid() bool {
	return m == WindowCaptureModeRect || m == WindowCaptureModeWindowShadow
}

/**
 * Label 返回窗口捕获模式对应的展示标签。，随界面语言变化，不可用于存储或比较
 * @returns 展示名称。
 */
func (m WindowCaptureMode) Label() string {
	switch m {
	case WindowCaptureModeRect:
		return locales.DomainWindowCaptureRect()
	case WindowCaptureModeWindowShadow:
		return locales.DomainWindowCaptureShadow()
	default:
		return locales.DomainWindowCaptureUnknown()
	}
}

/**
 * ScrollCaptureState 表示滚动长截图会话当前的运行状态机阶段。
 */
type ScrollCaptureState string

const (
	/** ScrollCaptureStateIdle 表示尚未开始滚动采集的空闲或框选态。 */
	ScrollCaptureStateIdle ScrollCaptureState = "idle"
	/** ScrollCaptureStateAutoRunning 表示正在自动模拟滚轮抓帧拼接。 */
	ScrollCaptureStateAutoRunning ScrollCaptureState = "auto_running"
	/** ScrollCaptureStateManualRunning 表示缺少辅助功能权限时降级为手动缓慢滚动拼接。 */
	ScrollCaptureStateManualRunning ScrollCaptureState = "manual_running"
	/** ScrollCaptureStatePaused 表示用户主动暂停滚动采集。 */
	ScrollCaptureStatePaused ScrollCaptureState = "paused"
	/** ScrollCaptureStateGapWarning 表示帧重叠匹配中断，等待用户缓慢回滚衔接。 */
	ScrollCaptureStateGapWarning ScrollCaptureState = "gap_warning"
	/** ScrollCaptureStateCompleted 表示拼接完成并等待或已完成输出。 */
	ScrollCaptureStateCompleted ScrollCaptureState = "completed"
	/** ScrollCaptureStateCanceled 表示滚动长截图已被取消。 */
	ScrollCaptureStateCanceled ScrollCaptureState = "canceled"
)

/**
 * Valid 判断滚动长截图状态枚举是否合法。
 * @returns 合法返回 true，否则返回 false。
 */
func (s ScrollCaptureState) Valid() bool {
	switch s {
	case ScrollCaptureStateIdle,
		ScrollCaptureStateAutoRunning,
		ScrollCaptureStateManualRunning,
		ScrollCaptureStatePaused,
		ScrollCaptureStateGapWarning,
		ScrollCaptureStateCompleted,
		ScrollCaptureStateCanceled:
		return true
	default:
		return false
	}
}

/**
 * Label 返回滚动长截图状态对应的展示名称。，随界面语言变化，不可用于存储或比较
 * @returns 展示名称。
 */
func (s ScrollCaptureState) Label() string {
	switch s {
	case ScrollCaptureStateIdle:
		return locales.DomainScrollIdle()
	case ScrollCaptureStateAutoRunning:
		return locales.DomainScrollAuto()
	case ScrollCaptureStateManualRunning:
		return locales.DomainScrollManual()
	case ScrollCaptureStatePaused:
		return locales.DomainScrollPaused()
	case ScrollCaptureStateGapWarning:
		return locales.DomainScrollGap()
	case ScrollCaptureStateCompleted:
		return locales.DomainScrollCompleted()
	case ScrollCaptureStateCanceled:
		return locales.DomainScrollCanceled()
	default:
		return locales.DomainScrollUnknown()
	}
}

const (
	/** BeautifyPresetWarmAmber 表示默认暖玉琥珀柔和渐变美化预设。 */
	BeautifyPresetWarmAmber = "warm_amber"
	/** BeautifyPresetIceMist 表示冰雾浅蓝清冷柔和渐变美化预设。 */
	BeautifyPresetIceMist = "ice_mist"
	/** BeautifyPresetSmokedSlate 表示烟熏岩灰深色沉静美化预设。 */
	BeautifyPresetSmokedSlate = "smoked_slate"
	/** BeautifyPresetPurePaper 表示素雅纸白纯色留白美化预设。 */
	BeautifyPresetPurePaper = "pure_paper"

	/** CollageModeVertical 表示多图纵向拼接长图模式。 */
	CollageModeVertical = "vertical"
	/** CollageModeHorizontal 表示多图横向对比拼接模式。 */
	CollageModeHorizontal = "horizontal"
	/** CollageModeGrid 表示多图宫格排版拼接模式。 */
	CollageModeGrid = "grid"

	/** CollageAlignStart 表示拼图子图靠起始边（左或顶）对齐。 */
	CollageAlignStart = "start"
	/** CollageAlignCenter 表示拼图子图居中对齐（默认）。 */
	CollageAlignCenter = "center"
	/** CollageAlignEnd 表示拼图子图靠末尾边（右或底）对齐。 */
	CollageAlignEnd = "end"
)

/**
 * AllBeautifyPresetIDs 返回全部内置截图美化预设标识的固定有序切片。
 * @returns 内置美化预设 ID 切片。
 */
func AllBeautifyPresetIDs() []string {
	return []string{
		BeautifyPresetWarmAmber,
		BeautifyPresetIceMist,
		BeautifyPresetSmokedSlate,
		BeautifyPresetPurePaper,
	}
}

/**
 * IsValidBeautifyPresetID 判断给定美化预设标识是否属于受支持的内置预设。
 * @param id 候选预设 ID。
 * @returns 合法返回 true，否则返回 false。
 */
func IsValidBeautifyPresetID(id string) bool {
	switch id {
	case BeautifyPresetWarmAmber,
		BeautifyPresetIceMist,
		BeautifyPresetSmokedSlate,
		BeautifyPresetPurePaper:
		return true
	default:
		return false
	}
}

/**
 * IsValidCollageMode 判断给定多图拼接模式是否合法。
 * @param mode 候选拼接模式。
 * @returns 合法返回 true，否则返回 false。
 */
func IsValidCollageMode(mode string) bool {
	switch mode {
	case CollageModeVertical, CollageModeHorizontal, CollageModeGrid:
		return true
	default:
		return false
	}
}

/**
 * IsValidCollageAlign 判断给定拼图对齐方式是否合法。
 * @param align 候选对齐方式。
 * @returns 合法返回 true，否则返回 false。
 */
func IsValidCollageAlign(align string) bool {
	switch align {
	case CollageAlignStart, CollageAlignCenter, CollageAlignEnd:
		return true
	default:
		return false
	}
}

/**
 * PasteQueueOrder 表示顺序粘贴队列的出队顺序策略（先进先出或后进先出）。
 */
type PasteQueueOrder string

const (
	/** PasteQueueOrderFIFO 表示按入队先后顺序依次出队（默认）。 */
	PasteQueueOrderFIFO PasteQueueOrder = "fifo"
	/** PasteQueueOrderLIFO 表示按后进先出倒序依次出队。 */
	PasteQueueOrderLIFO PasteQueueOrder = "lifo"
)

/**
 * Valid 判断顺序粘贴队列出队方向是否合法。
 * @returns 合法返回 true，否则返回 false。
 */
func (o PasteQueueOrder) Valid() bool {
	return o == PasteQueueOrderFIFO || o == PasteQueueOrderLIFO
}

/**
 * Label 返回顺序粘贴队列出队方向对应的展示标签。，随界面语言变化，不可用于存储或比较
 * @returns 展示名称。
 */
func (o PasteQueueOrder) Label() string {
	switch o {
	case PasteQueueOrderFIFO:
		return locales.DomainQueueFIFO()
	case PasteQueueOrderLIFO:
		return locales.DomainQueueLIFO()
	default:
		return locales.DomainQueueUnknown()
	}
}

/**
 * PasteQueueSuffixKey 表示队列每次出队粘贴后可选自动附加发送的键盘按键。
 */
type PasteQueueSuffixKey string

const (
	/** PasteQueueSuffixNone 表示出队粘贴后不附加任何按键（默认）。 */
	PasteQueueSuffixNone PasteQueueSuffixKey = "none"
	/** PasteQueueSuffixTab 表示出队粘贴后自动发送 Tab 键，适配表格横向连续填写。 */
	PasteQueueSuffixTab PasteQueueSuffixKey = "tab"
	/** PasteQueueSuffixEnter 表示出队粘贴后自动发送回车键（↵），适配表单或纵向连续填写。 */
	PasteQueueSuffixEnter PasteQueueSuffixKey = "enter"
)

/**
 * Valid 判断队列附加按键枚举是否合法。
 * @returns 合法返回 true，否则返回 false。
 */
func (k PasteQueueSuffixKey) Valid() bool {
	return k == PasteQueueSuffixNone || k == PasteQueueSuffixTab || k == PasteQueueSuffixEnter
}

/**
 * Label 返回队列附加按键对应的展示标签。，随界面语言变化，不可用于存储或比较
 * @returns 展示名称。
 */
func (k PasteQueueSuffixKey) Label() string {
	switch k {
	case PasteQueueSuffixNone:
		return locales.DomainSuffixNone()
	case PasteQueueSuffixTab:
		return "Tab"
	case PasteQueueSuffixEnter:
		return locales.DomainSuffixReturn()
	default:
		return locales.DomainSuffixUnknown()
	}
}

/**
 * PasteQueueStatus 表示顺序粘贴队列条目的当前流转状态。
 */
type PasteQueueStatus string

const (
	/** PasteQueueStatusPending 表示待出队粘贴状态。 */
	PasteQueueStatusPending PasteQueueStatus = "pending"
	/** PasteQueueStatusDequeued 表示已出队粘贴且支持撤销回退状态。 */
	PasteQueueStatusDequeued PasteQueueStatus = "dequeued"
)

/**
 * Valid 判断队列条目状态是否合法。
 * @returns 合法返回 true，否则返回 false。
 */
func (s PasteQueueStatus) Valid() bool {
	return s == PasteQueueStatusPending || s == PasteQueueStatusDequeued
}

/**
 * QueueSplitDelimiter 表示将单段文本拆分为多条入队时采用的分隔符策略。
 */
type QueueSplitDelimiter string

const (
	/** QueueSplitNewline 表示按换行符（\r\n 或 \n）逐行拆分入队。 */
	QueueSplitNewline QueueSplitDelimiter = "newline"
	/** QueueSplitComma 表示按中英文逗号（, 或 ，）拆分入队。 */
	QueueSplitComma QueueSplitDelimiter = "comma"
	/** QueueSplitTab 表示按制表符（\t）拆分入队。 */
	QueueSplitTab QueueSplitDelimiter = "tab"
)

/**
 * Valid 判断拆分入队分隔符是否合法。
 * @returns 合法返回 true，否则返回 false。
 */
func (d QueueSplitDelimiter) Valid() bool {
	return d == QueueSplitNewline || d == QueueSplitComma || d == QueueSplitTab
}

/**
 * Label 返回拆分入队分隔符对应的展示标签。，随界面语言变化，不可用于存储或比较
 * @returns 展示名称。
 */
func (d QueueSplitDelimiter) Label() string {
	switch d {
	case QueueSplitNewline:
		return locales.DomainSplitNewline()
	case QueueSplitComma:
		return locales.DomainSplitComma()
	case QueueSplitTab:
		return locales.DomainSplitTab()
	default:
		return locales.DomainSplitUnknown()
	}
}

/**
 * RuleMatchMode 表示智能分组规则树多个条件之间的组合逻辑（全部满足或任一满足）。
 */
type RuleMatchMode string

const (
	/** RuleMatchAll 表示规则树内全部条件均须满足（逻辑与 AND）。 */
	RuleMatchAll RuleMatchMode = "all"
	/** RuleMatchAny 表示规则树内满足任意一条条件即可命中（逻辑或 OR）。 */
	RuleMatchAny RuleMatchMode = "any"
)

/**
 * Valid 判断智能分组组合模式是否合法。
 * @returns 合法返回 true，否则返回 false。
 */
func (m RuleMatchMode) Valid() bool {
	return m == RuleMatchAll || m == RuleMatchAny
}

/**
 * Label 返回智能分组组合模式对应的展示名称。，随界面语言变化，不可用于存储或比较
 * @returns 展示名称。
 */
func (m RuleMatchMode) Label() string {
	switch m {
	case RuleMatchAll:
		return locales.DomainRuleMatchAll()
	case RuleMatchAny:
		return locales.DomainRuleMatchAny()
	default:
		return locales.DomainRuleMatchUnknown()
	}
}

/**
 * RuleField 表示智能分组单条规则条件所匹配的剪贴板条目属性字段。
 */
type RuleField string

const (
	/** RuleFieldContentType 表示按内容类型匹配（如 link、code、color）。 */
	RuleFieldContentType RuleField = "content_type"
	/** RuleFieldSourceApp 表示按来源应用名或 Bundle ID 匹配。 */
	RuleFieldSourceApp RuleField = "source_app"
	/** RuleFieldDomain 表示按正文或链接中的主机域名匹配。 */
	RuleFieldDomain RuleField = "domain"
	/** RuleFieldRegex 表示按正则表达式匹配标题或正文。 */
	RuleFieldRegex RuleField = "regex"
	/** RuleFieldCharCount 表示按正文字符数区间匹配。 */
	RuleFieldCharCount RuleField = "char_count"
)

/**
 * Valid 判断智能分组匹配字段枚举是否合法。
 * @returns 合法返回 true，否则返回 false。
 */
func (f RuleField) Valid() bool {
	switch f {
	case RuleFieldContentType,
		RuleFieldSourceApp,
		RuleFieldDomain,
		RuleFieldRegex,
		RuleFieldCharCount:
		return true
	default:
		return false
	}
}

/**
 * Label 返回智能分组匹配字段对应的展示名称。，随界面语言变化，不可用于存储或比较
 * @returns 展示名称。
 */
func (f RuleField) Label() string {
	switch f {
	case RuleFieldContentType:
		return locales.DomainRuleFieldContentType()
	case RuleFieldSourceApp:
		return locales.DomainRuleFieldSourceApp()
	case RuleFieldDomain:
		return locales.DomainRuleFieldDomain()
	case RuleFieldRegex:
		return locales.DomainRuleFieldRegex()
	case RuleFieldCharCount:
		return locales.DomainRuleFieldCharCount()
	default:
		return locales.DomainRuleFieldUnknown()
	}
}

/**
 * RuleOperator 表示智能分组单条规则条件支持的比较运算符。
 */
type RuleOperator string

const (
	/** RuleOpIn 表示属性值属于给定候选集合之一。 */
	RuleOpIn RuleOperator = "in"
	/** RuleOpEq 表示属性值精确匹配目标值（文本类大小写不敏感）。 */
	RuleOpEq RuleOperator = "eq"
	/** RuleOpContains 表示属性值包含目标子串（大小写不敏感）。 */
	RuleOpContains RuleOperator = "contains"
	/** RuleOpMatches 表示属性值匹配给定正则表达式。 */
	RuleOpMatches RuleOperator = "matches"
	/** RuleOpGTE 表示数值大于等于下界。 */
	RuleOpGTE RuleOperator = "gte"
	/** RuleOpLTE 表示数值小于等于上界。 */
	RuleOpLTE RuleOperator = "lte"
	/** RuleOpBetween 表示数值位于闭区间 [Min, Max] 内。 */
	RuleOpBetween RuleOperator = "between"
)

/**
 * Valid 判断智能分组比较运算符枚举是否合法。
 * @returns 合法返回 true，否则返回 false。
 */
func (o RuleOperator) Valid() bool {
	switch o {
	case RuleOpIn,
		RuleOpEq,
		RuleOpContains,
		RuleOpMatches,
		RuleOpGTE,
		RuleOpLTE,
		RuleOpBetween:
		return true
	default:
		return false
	}
}

/**
 * Label 返回智能分组比较运算符对应的展示名称。，随界面语言变化，不可用于存储或比较
 * @returns 展示名称。
 */
func (o RuleOperator) Label() string {
	switch o {
	case RuleOpIn:
		return locales.DomainRuleOpIn()
	case RuleOpEq:
		return locales.DomainRuleOpEquals()
	case RuleOpContains:
		return locales.DomainRuleOpContains()
	case RuleOpMatches:
		return locales.DomainRuleOpMatches()
	case RuleOpGTE:
		return locales.DomainRuleOpAtLeast()
	case RuleOpLTE:
		return locales.DomainRuleOpAtMost()
	case RuleOpBetween:
		return locales.DomainRuleOpBetween()
	default:
		return locales.DomainRuleOpUnknown()
	}
}

/**
 * OCREngine 表示截图与图片离线文字识别所使用的本地引擎后端。
 */
type OCREngine string

const (
	/** OCREngineAppleVision 表示默认零依赖 macOS 原生 Vision 离线识别引擎。 */
	OCREngineAppleVision OCREngine = "apple_vision"
	/** OCREngineLocalONNX 表示按需手动下载并经 SHA-256 校验的本地增强 ONNX 识别引擎。 */
	OCREngineLocalONNX OCREngine = "local_onnx"
)

/**
 * Valid 判断离线 OCR 引擎枚举是否合法。
 * @returns 合法返回 true，否则返回 false。
 */
func (e OCREngine) Valid() bool {
	return e == OCREngineAppleVision || e == OCREngineLocalONNX
}

/**
 * Label 返回离线 OCR 引擎对应的展示名称。，随界面语言变化，不可用于存储或比较
 * @returns 展示名称。
 */
func (e OCREngine) Label() string {
	switch e {
	case OCREngineAppleVision:
		return locales.DomainOCRAppleVision()
	case OCREngineLocalONNX:
		return locales.DomainOCRLocalONNX()
	default:
		return locales.DomainOCRUnknown()
	}
}

/**
 * SyncTransport 表示多设备同步使用的传输方式。
 */
type SyncTransport string

const (
	/** SyncTransportNone 表示未选择传输方式，此时不会产生任何同步流量。 */
	SyncTransportNone SyncTransport = "none"
	/** SyncTransportWebDAV 表示经用户自备的 WebDAV 服务同步。 */
	SyncTransportWebDAV SyncTransport = "webdav"
	/** SyncTransportLAN 表示在局域网内与已配对设备直接同步。 */
	SyncTransportLAN SyncTransport = "lan"
)

/**
 * Valid 判断同步传输方式是否合法。
 */
func (t SyncTransport) Valid() bool {
	return t == SyncTransportNone || t == SyncTransportWebDAV || t == SyncTransportLAN
}

/**
 * InterfaceLanguage 表示界面显示语言，空值表示跟随系统。
 */
type InterfaceLanguage string

const (
	/** InterfaceLanguageSystem 表示跟随系统语言。 */
	InterfaceLanguageSystem InterfaceLanguage = ""
	/** InterfaceLanguageZhHans 表示简体中文。 */
	InterfaceLanguageZhHans InterfaceLanguage = "zh-Hans"
	/** InterfaceLanguageEn 表示英文。 */
	InterfaceLanguageEn InterfaceLanguage = "en"
)

/**
 * Valid 判断界面语言是否为受支持的取值。
 */
func (l InterfaceLanguage) Valid() bool {
	return l == InterfaceLanguageSystem || l == InterfaceLanguageZhHans || l == InterfaceLanguageEn
}
