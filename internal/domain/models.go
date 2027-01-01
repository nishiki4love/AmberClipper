package domain

import (
	"bytes"
	"encoding/json"
	"maps"
	"math"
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
)

/**
 * ClipItem 表示统一本地资料库中的单条剪贴板或截图记录。
 * 该结构体完整映射 SQLite `clip_items` 表字段，同时服务于一、二期检索、贴图与 OCR 联动。
 */
type ClipItem struct {
	ID                int64       `json:"id"`
	ContentType       ContentType `json:"content_type"`
	Title             string      `json:"title"`
	ContentText       string      `json:"content_text"`
	RichHTML          string      `json:"rich_html,omitempty"`
	ContentHash       string      `json:"content_hash"`
	SourceApp         string      `json:"source_app"`
	SourceBundleID    string      `json:"source_bundle_id"`
	SourceType        SourceType  `json:"source_type"`
	MediaOriginalPath string      `json:"media_original_path,omitempty"`
	MediaThumbPath    string      `json:"media_thumb_path,omitempty"`
	ImageWidth        int         `json:"image_width,omitempty"`
	ImageHeight       int         `json:"image_height,omitempty"`
	ByteSize          int64       `json:"byte_size"`
	CharCount         int         `json:"char_count"`
	OCRText           string      `json:"ocr_text,omitempty"`
	IsPinned          bool        `json:"is_pinned"`
	PinboardID        *int64      `json:"pinboard_id,omitempty"`
	IsSecret          bool        `json:"is_secret"`
	ExpiresAt         *time.Time  `json:"expires_at,omitempty"`
	DeletedAt         *time.Time  `json:"deleted_at,omitempty"`
	CreatedAt         time.Time   `json:"created_at"`
	LastCopiedAt      time.Time   `json:"last_copied_at"`
}

/**
 * IsDeleted 判断条目当前是否处于 24 小时软删除回收站状态。
 */
func (c ClipItem) IsDeleted() bool {
	return c.DeletedAt != nil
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
	ID            int64     `json:"id"`
	Name          string    `json:"name"`
	ColorToken    string    `json:"color_token"`
	SortOrder     int       `json:"sort_order"`
	IsSystem      bool      `json:"is_system"`
	SmartRuleJSON string    `json:"smart_rule_json,omitempty"`
	IsEncrypted   bool      `json:"is_encrypted"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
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
 * AppSettings 表示应用全部持久化偏好设置。
 * 所有切片、映射与指针字段在读写与跨组件传递时应使用 Clone 以避免原地并发修改。
 */
type AppSettings struct {
	ThemePack             ThemePack                 `json:"theme_pack"`
	AppearanceMode        AppearanceMode            `json:"appearance_mode"`
	PanelOpacity          int                       `json:"panel_opacity"`
	RetentionCount        RetentionCount            `json:"retention_count"`
	RetentionDays         RetentionDays             `json:"retention_days"`
	PasteMode             PasteMode                 `json:"paste_mode"`
	DefaultPlainText      bool                      `json:"default_plain_text"`
	ForcePlainTextBundles []string                  `json:"force_plain_text_bundles"`
	EdgeSnapEnabled       bool                      `json:"edge_snap_enabled"`
	DockEdge              DockEdge                  `json:"dock_edge"`
	WindowGeometry        WindowGeometry            `json:"window_geometry"`
	IgnoredBundleIDs      []string                  `json:"ignored_bundle_ids"`
	SecretTTLSeconds      SecretTTLSeconds          `json:"secret_ttl_seconds"`
	HideStatusBarIcon     bool                      `json:"hide_status_bar_icon"`
	LaunchAtLogin         bool                      `json:"launch_at_login"`
	SafeBlurEnabled       bool                      `json:"safe_blur_enabled"`
	GlobalShortcuts       map[ShortcutAction]string `json:"global_shortcuts"`
	AutoSaveScreenshot    bool                      `json:"auto_save_screenshot"`
	ScreenshotFormat      ImageFormat               `json:"screenshot_format"`
	ScreenshotSaveDir     string                    `json:"screenshot_save_dir"`
	ManualSaveMode        ManualSaveMode            `json:"manual_save_mode"`
	PinAcrossSpaces       bool                      `json:"pin_across_spaces"`
	QRCodeAutoOpenURL     bool                      `json:"qr_code_auto_open_url"`
	HidePanelOnCapture    bool                      `json:"hide_panel_on_capture"`
	LastCaptureRegion     *LastCaptureRegion        `json:"last_capture_region,omitempty"`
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
		IgnoredBundleIDs:   DefaultIgnoredBundleIDs(),
		SecretTTLSeconds:   SecretTTL90,
		HideStatusBarIcon:  false,
		LaunchAtLogin:      false,
		SafeBlurEnabled:    false,
		GlobalShortcuts:    DefaultGlobalShortcuts(),
		AutoSaveScreenshot: false,
		ScreenshotFormat:   ImageFormatPNG,
		ScreenshotSaveDir:  "",
		ManualSaveMode:     ManualSaveAskEachTime,
		PinAcrossSpaces:    true,
		QRCodeAutoOpenURL:  false,
		HidePanelOnCapture: true,
		LastCaptureRegion:  nil,
		QuickPasteModifier: QuickPasteModifierCommand,
		CanvasShortcuts:    DefaultCanvasShortcuts(),
		ItemShortcuts:      []ItemShortcut{},
		AutoCheckUpdates:   false,
	}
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

	out.IgnoredBundleIDs = normalizeBundleList(out.IgnoredBundleIDs)
	out.ForcePlainTextBundles = normalizeBundleList(out.ForcePlainTextBundles)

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
	Keyword        string        `json:"keyword,omitempty"`
	ContentTypes   []ContentType `json:"content_types,omitempty"`
	PinboardID     *int64        `json:"pinboard_id,omitempty"`
	TimeRange      TimeRange     `json:"time_range,omitempty"`
	SourceApp      string        `json:"source_app,omitempty"`
	IncludeDeleted bool          `json:"include_deleted,omitempty"`
	Limit          int           `json:"limit,omitempty"`
	Offset         int           `json:"offset,omitempty"`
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
