package domain

import "time"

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
 * Label 返回内容类型对应的简体中文展示名称。
 */
func (t ContentType) Label() string {
	switch t {
	case ContentTypeText:
		return "文本"
	case ContentTypeRichText:
		return "富文本"
	case ContentTypeCode:
		return "代码"
	case ContentTypeLink:
		return "链接"
	case ContentTypeImage:
		return "图片"
	case ContentTypeColor:
		return "色值"
	case ContentTypeFile:
		return "文件"
	case ContentTypeFolder:
		return "文件夹"
	case ContentTypeTemplate:
		return "模板"
	case ContentTypeSecret:
		return "敏感凭证"
	default:
		return "未知"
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
 * Label 返回来源类型的简体中文展示名称。
 */
func (s SourceType) Label() string {
	switch s {
	case SourceTypeLocalScreenshot:
		return "本机截图"
	case SourceTypeSystemCopy:
		return "系统复制"
	default:
		return "未知来源"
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
 * Label 返回全局快捷键动作的简体中文名称，供设置页与冲突提示统一使用。
 */
func (a ShortcutAction) Label() string {
	switch a {
	case ShortcutCaptureRegion:
		return "区域截图"
	case ShortcutCaptureRepeat:
		return "重复上次区域截图"
	case ShortcutCaptureScroll:
		return "滚动长截图"
	case ShortcutCaptureOCR:
		return "截图并离线 OCR"
	case ShortcutTogglePanel:
		return "呼出 / 隐藏主面板"
	case ShortcutDirectPlainPaste:
		return "无面板纯文本直贴"
	case ShortcutQuickList:
		return "光标极速列表"
	case ShortcutResetPanel:
		return "复位面板居中"
	case ShortcutPrevPinboard:
		return "上一个分组"
	case ShortcutNextPinboard:
		return "下一个分组"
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
 * Label 返回截图图片格式对应的简体中文展示标签。
 * @returns 中文展示名称。
 */
func (f ImageFormat) Label() string {
	switch f {
	case ImageFormatPNG:
		return "PNG 无损"
	case ImageFormatJPG:
		return "JPG 压缩"
	default:
		return "未知格式"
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
 * Label 返回手动保存方式对应的简体中文展示标签。
 * @returns 中文展示名称。
 */
func (m ManualSaveMode) Label() string {
	switch m {
	case ManualSaveFixedDir:
		return "固定目录"
	case ManualSaveAskEachTime:
		return "每次弹窗"
	default:
		return "未知方式"
	}
}
