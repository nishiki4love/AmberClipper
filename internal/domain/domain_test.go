package domain

import (
	"encoding/json"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

/**
 * TestEnumsValidity 校验全部跨模块核心枚举的合法值、非法值与中文展示标签。
 */
func TestEnumsValidity(t *testing.T) {
	types := AllContentTypes()
	if len(types) != 10 {
		t.Fatalf("期望 10 类内容类型，实际得到 %d", len(types))
	}
	for _, ct := range types {
		if !ct.Valid() {
			t.Errorf("内容类型 %q 应合法", ct)
		}
		if ct.Label() == "" || ct.Label() == "未知" {
			t.Errorf("内容类型 %q 缺少有效中文标签", ct)
		}
	}
	if ContentType("invalid").Valid() {
		t.Error("未知内容类型不应通过校验")
	}

	if !SourceTypeSystemCopy.Valid() || !SourceTypeLocalScreenshot.Valid() || SourceType("other").Valid() {
		t.Error("SourceType 校验结果不符合预期")
	}
	if SourceTypeLocalScreenshot.Label() != "本机截图" {
		t.Errorf("本机截图标签应为 本机截图，实际为 %q", SourceTypeLocalScreenshot.Label())
	}

	for _, edge := range []DockEdge{DockEdgeCenter, DockEdgeLeft, DockEdgeRight, DockEdgeTop, DockEdgeBottom} {
		if !edge.Valid() {
			t.Errorf("DockEdge %q 应合法", edge)
		}
	}
	if DockEdge("diagonal").Valid() {
		t.Error("非法 DockEdge 不应通过校验")
	}

	if !AppearanceModeSystem.Valid() || !AppearanceModeLight.Valid() || !AppearanceModeDark.Valid() || AppearanceMode("auto").Valid() {
		t.Error("AppearanceMode 校验结果不符合预期")
	}
	if !ThemePackAmber.Valid() || !ThemePackCool.Valid() || ThemePack("neon").Valid() {
		t.Error("ThemePack 校验结果不符合预期")
	}
	if !PasteModeDirect.Valid() || !PasteModeCopyOnly.Valid() || PasteMode("type").Valid() {
		t.Error("PasteMode 校验结果不符合预期")
	}

	for _, rc := range []RetentionCount{RetentionCountUnlimited, RetentionCount300, RetentionCount1000, RetentionCount5000} {
		if !rc.Valid() {
			t.Errorf("RetentionCount %d 应合法", rc)
		}
	}
	if RetentionCount(250).Valid() {
		t.Error("非法 RetentionCount 不应通过校验")
	}

	for _, rd := range []RetentionDays{RetentionDaysForever, RetentionDays7, RetentionDays30, RetentionDays90, RetentionDays365} {
		if !rd.Valid() {
			t.Errorf("RetentionDays %d 应合法", rd)
		}
	}
	if RetentionDays(15).Valid() {
		t.Error("非法 RetentionDays 不应通过校验")
	}

	for _, ttl := range []SecretTTLSeconds{SecretTTLDisabled, SecretTTL30, SecretTTL90, SecretTTL300} {
		if !ttl.Valid() {
			t.Errorf("SecretTTLSeconds %d 应合法", ttl)
		}
	}
	if SecretTTL90.Duration() != 90*time.Second || SecretTTLDisabled.Duration() != 0 {
		t.Error("SecretTTLSeconds.Duration 转换结果不符合预期")
	}

	for _, tr := range []TimeRange{"", TimeRangeAll, TimeRangeToday, TimeRangeLast7Days, TimeRangeLast30Days} {
		if !tr.Valid() {
			t.Errorf("TimeRange %q 应合法", tr)
		}
	}
	if len(AllShortcutActions()) != 10 {
		t.Fatalf("期望 10 个全局快捷键动作，实际得到 %d", len(AllShortcutActions()))
	}

	if !ImageFormatPNG.Valid() || !ImageFormatJPG.Valid() || ImageFormat("webp").Valid() {
		t.Error("ImageFormat 校验结果不符合预期")
	}
	if ImageFormatPNG.Label() != "PNG 无损" || ImageFormatJPG.Label() != "JPG 压缩" || ImageFormat("webp").Label() != "未知格式" {
		t.Errorf("ImageFormat 中文标签不符合预期: png=%q jpg=%q invalid=%q",
			ImageFormatPNG.Label(), ImageFormatJPG.Label(), ImageFormat("webp").Label())
	}

	if !ManualSaveFixedDir.Valid() || !ManualSaveAskEachTime.Valid() || ManualSaveMode("auto").Valid() {
		t.Error("ManualSaveMode 校验结果不符合预期")
	}
	if ManualSaveFixedDir.Label() != "固定目录" || ManualSaveAskEachTime.Label() != "每次弹窗" || ManualSaveMode("auto").Label() != "未知方式" {
		t.Errorf("ManualSaveMode 中文标签不符合预期: fixed=%q ask=%q invalid=%q",
			ManualSaveFixedDir.Label(), ManualSaveAskEachTime.Label(), ManualSaveMode("auto").Label())
	}
}

/**
 * TestLastCaptureRegionValidity 校验上次截图区域选区在常规、多屏负坐标、零尺寸及非有限数值下的有效性判断。
 */
func TestLastCaptureRegionValidity(t *testing.T) {
	validCases := []LastCaptureRegion{
		{DisplayID: "display-1", Region: Rect{X: 100, Y: 200, Width: 320, Height: 180}},
		{DisplayID: "display-left", Region: Rect{X: -1280, Y: -40, Width: 1, Height: 1}},
	}
	for _, tc := range validCases {
		if !tc.Valid() {
			t.Errorf("期望选区 %+v 合法", tc)
		}
	}

	invalidCases := []LastCaptureRegion{
		{DisplayID: "zero-w", Region: Rect{X: 0, Y: 0, Width: 0, Height: 100}},
		{DisplayID: "zero-h", Region: Rect{X: 0, Y: 0, Width: 100, Height: 0}},
		{DisplayID: "neg-w", Region: Rect{X: 0, Y: 0, Width: -10, Height: 100}},
		{DisplayID: "neg-h", Region: Rect{X: 0, Y: 0, Width: 100, Height: -5}},
		{DisplayID: "nan", Region: Rect{X: 0, Y: 0, Width: math.NaN(), Height: 100}},
		{DisplayID: "inf", Region: Rect{X: 0, Y: 0, Width: 100, Height: math.Inf(1)}},
	}
	for _, tc := range invalidCases {
		if tc.Valid() {
			t.Errorf("期望选区 %+v 非法", tc)
		}
	}
}

/**
 * TestClipItemHelpers 校验 ClipItem 的软删除、过期与保护状态判断方法。
 */
func TestClipItemHelpers(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	past := now.Add(-1 * time.Second)
	future := now.Add(30 * time.Second)
	boardID := int64(2)

	item := ClipItem{ID: 1, ContentType: ContentTypeText}
	if item.IsDeleted() || item.IsExpired(now) || item.IsProtected() {
		t.Error("默认普通条目不应处于删除、过期或受保护状态")
	}

	item.DeletedAt = &now
	if !item.IsDeleted() {
		t.Error("设置 DeletedAt 后 IsDeleted 应为 true")
	}

	item.ExpiresAt = &future
	if item.IsExpired(now) {
		t.Error("未到过期时间时 IsExpired 应为 false")
	}
	item.ExpiresAt = &past
	if !item.IsExpired(now) {
		t.Error("超过过期时间时 IsExpired 应为 true")
	}

	item.IsPinned = true
	if !item.IsProtected() {
		t.Error("已置顶条目应受保护")
	}
	item.IsPinned = false
	item.PinboardID = &boardID
	if !item.IsProtected() {
		t.Error("已归入分组条目应受保护")
	}
}

/**
 * TestDefaultAppSettingsAndNormalize 验证默认配置符合 Product.md 规范，且 Normalize 与 Clone 行为安全可靠。
 */
func TestDefaultAppSettingsAndNormalize(t *testing.T) {
	defaults := DefaultAppSettings()
	if defaults.ThemePack != ThemePackAmber {
		t.Errorf("默认主题包应为 amber，实际为 %q", defaults.ThemePack)
	}
	if defaults.AppearanceMode != AppearanceModeSystem {
		t.Errorf("默认外观模式应为 system，实际为 %q", defaults.AppearanceMode)
	}
	if defaults.PanelOpacity < MinPanelOpacity || defaults.PanelOpacity > MaxPanelOpacity {
		t.Errorf("默认不透明度 %d 超出 50~100 范围", defaults.PanelOpacity)
	}
	if defaults.RetentionCount != RetentionCount1000 {
		t.Errorf("默认条数上限应为 1000，实际为 %d", defaults.RetentionCount)
	}
	if defaults.RetentionDays != RetentionDays30 {
		t.Errorf("默认保留天数应为 30，实际为 %d", defaults.RetentionDays)
	}
	if defaults.PasteMode != PasteModeDirect {
		t.Errorf("默认粘贴模式应为 direct，实际为 %q", defaults.PasteMode)
	}
	if defaults.SecretTTLSeconds != SecretTTL90 {
		t.Errorf("默认敏感凭证销毁秒数应为 90，实际为 %d", defaults.SecretTTLSeconds)
	}
	if len(defaults.IgnoredBundleIDs) == 0 || len(defaults.ForcePlainTextBundles) == 0 {
		t.Error("默认忽略名单与强制纯文本名单不应为空")
	}
	if defaults.GlobalShortcuts[ShortcutTogglePanel] != "⌘⇧V" || defaults.GlobalShortcuts[ShortcutDirectPlainPaste] != "⌘⌥⇧V" {
		t.Errorf("默认快捷键与 Product.md 7.1 不一致: %+v", defaults.GlobalShortcuts)
	}

	cloned := defaults.Clone()
	cloned.IgnoredBundleIDs[0] = "com.mutated.app"
	cloned.GlobalShortcuts[ShortcutTogglePanel] = "⌘K"
	if defaults.IgnoredBundleIDs[0] == "com.mutated.app" || defaults.GlobalShortcuts[ShortcutTogglePanel] == "⌘K" {
		t.Error("Clone 必须深拷贝切片与映射，避免污染原对象")
	}

	dirty := AppSettings{
		ThemePack:        ThemePack("unknown"),
		AppearanceMode:   AppearanceMode("unknown"),
		PanelOpacity:     20,
		RetentionCount:   RetentionCount(999),
		RetentionDays:    RetentionDays(999),
		PasteMode:        PasteMode("bad"),
		DockEdge:         DockEdge("bad"),
		SecretTTLSeconds: SecretTTLSeconds(12),
		IgnoredBundleIDs: []string{"  com.1password.1password ", "COM.1PASSWORD.1PASSWORD", ""},
		GlobalShortcuts: map[ShortcutAction]string{
			ShortcutTogglePanel:       "⌘⇧K",
			ShortcutAction("invalid"): "⌘X",
		},
	}
	norm := dirty.Normalize()
	if norm.ThemePack != ThemePackAmber || norm.AppearanceMode != AppearanceModeSystem {
		t.Errorf("非法主题设置未回退默认值: %+v", norm)
	}
	if norm.PanelOpacity != MinPanelOpacity {
		t.Errorf("过低不透明度应钳制为 %d，实际为 %d", MinPanelOpacity, norm.PanelOpacity)
	}
	if len(norm.IgnoredBundleIDs) != 1 || norm.IgnoredBundleIDs[0] != "com.1password.1password" {
		t.Errorf("忽略名单未按大小写不敏感去重: %+v", norm.IgnoredBundleIDs)
	}
	if norm.GlobalShortcuts[ShortcutTogglePanel] != "⌘⇧K" {
		t.Errorf("合法自定义快捷键应保留，实际为 %q", norm.GlobalShortcuts[ShortcutTogglePanel])
	}
	if norm.GlobalShortcuts[ShortcutCaptureRegion] != "⌘⇧A" {
		t.Errorf("缺失的快捷键应自动补齐默认值，实际为 %q", norm.GlobalShortcuts[ShortcutCaptureRegion])
	}
	if _, exists := norm.GlobalShortcuts[ShortcutAction("invalid")]; exists {
		t.Error("非法快捷键动作键不应保留")
	}
}

/**
 * TestIteration2AppSettingsDefaultsCloneAndNormalize 验证二期新增配置项默认值、深拷贝隔离与归一化清理规则。
 */
func TestIteration2AppSettingsDefaultsCloneAndNormalize(t *testing.T) {
	defaults := DefaultAppSettings()
	if defaults.AutoSaveScreenshot {
		t.Error("AutoSaveScreenshot 默认应为 false")
	}
	if defaults.ScreenshotFormat != ImageFormatPNG {
		t.Errorf("ScreenshotFormat 默认应为 png，实际为 %q", defaults.ScreenshotFormat)
	}
	if defaults.ScreenshotSaveDir != "" {
		t.Errorf("ScreenshotSaveDir 默认应为空字符串，实际为 %q", defaults.ScreenshotSaveDir)
	}
	if defaults.ManualSaveMode != ManualSaveAskEachTime {
		t.Errorf("ManualSaveMode 默认应为 ask_each_time，实际为 %q", defaults.ManualSaveMode)
	}
	if !defaults.PinAcrossSpaces {
		t.Error("PinAcrossSpaces 默认应为 true")
	}
	if defaults.QRCodeAutoOpenURL {
		t.Error("QRCodeAutoOpenURL 默认应为 false")
	}
	if !defaults.HidePanelOnCapture {
		t.Error("HidePanelOnCapture 默认应为 true")
	}
	if defaults.LastCaptureRegion != nil {
		t.Errorf("LastCaptureRegion 默认应为 nil，实际为 %+v", defaults.LastCaptureRegion)
	}

	expectedSuffix := filepath.Join("Pictures", "AmberClipper")
	if defDir := DefaultScreenshotSaveDir(); !strings.HasSuffix(defDir, expectedSuffix) {
		t.Errorf("DefaultScreenshotSaveDir 应以 %q 结尾，实际为 %q", expectedSuffix, defDir)
	}
	if got := defaults.EffectiveScreenshotSaveDir(); got != DefaultScreenshotSaveDir() {
		t.Errorf("未配置目录时应回退默认目录 %q，实际为 %q", DefaultScreenshotSaveDir(), got)
	}

	// 验证 Clone 对 LastCaptureRegion 指针进行深拷贝隔离。
	defaults.LastCaptureRegion = &LastCaptureRegion{
		DisplayID: "main",
		Region:    Rect{X: 12, Y: 34, Width: 400, Height: 300},
	}
	cloned := defaults.Clone()
	cloned.LastCaptureRegion.DisplayID = "mutated"
	cloned.LastCaptureRegion.Region.Width = 999
	if defaults.LastCaptureRegion.DisplayID != "main" || defaults.LastCaptureRegion.Region.Width != 400 {
		t.Errorf("Clone 必须深拷贝 LastCaptureRegion，原对象已被污染: %+v", defaults.LastCaptureRegion)
	}

	// 验证 Normalize 对非法枚举、路径空白与非法/合法上次选区的处理。
	dirty := DefaultAppSettings()
	dirty.ScreenshotFormat = ImageFormat("bmp")
	dirty.ManualSaveMode = ManualSaveMode("unknown")
	dirty.ScreenshotSaveDir = "   /tmp/AmberShots  "
	dirty.LastCaptureRegion = &LastCaptureRegion{
		DisplayID: "  display-2  ",
		Region:    Rect{X: 10, Y: 20, Width: 200, Height: 120},
	}
	norm := dirty.Normalize()
	if norm.ScreenshotFormat != ImageFormatPNG {
		t.Errorf("非法 ScreenshotFormat 应回退为 png，实际为 %q", norm.ScreenshotFormat)
	}
	if norm.ManualSaveMode != ManualSaveAskEachTime {
		t.Errorf("非法 ManualSaveMode 应回退为 ask_each_time，实际为 %q", norm.ManualSaveMode)
	}
	if norm.ScreenshotSaveDir != "/tmp/AmberShots" || norm.EffectiveScreenshotSaveDir() != "/tmp/AmberShots" {
		t.Errorf("ScreenshotSaveDir 应清理首尾空白，实际为 %q", norm.ScreenshotSaveDir)
	}
	if norm.LastCaptureRegion == nil || norm.LastCaptureRegion.DisplayID != "display-2" {
		t.Errorf("合法 LastCaptureRegion 应保留并清理 DisplayID 空白，实际为 %+v", norm.LastCaptureRegion)
	}

	// 非法宽高选区在归一化后应重置为 nil。
	dirty.LastCaptureRegion = &LastCaptureRegion{
		DisplayID: "display-2",
		Region:    Rect{X: 10, Y: 20, Width: 0, Height: 120},
	}
	normInvalidRegion := dirty.Normalize()
	if normInvalidRegion.LastCaptureRegion != nil {
		t.Errorf("宽高非法的 LastCaptureRegion 归一化后应为 nil，实际为 %+v", normInvalidRegion.LastCaptureRegion)
	}
}

/**
 * TestAppSettingsLegacyJSONCompatibility 验证一轮旧版配置 JSON 在反序列化与归一化后，
 * 缺省的默认 true 布尔项与新增枚举均自动补齐合理默认值，且显式保存的 false 不会被误覆盖。
 */
func TestAppSettingsLegacyJSONCompatibility(t *testing.T) {
	// 模拟 Iteration 1 持久化的旧 JSON（不包含任何二期字段，且显式关闭 EdgeSnapEnabled 并清空忽略名单）。
	legacyJSON := `{
		"theme_pack": "cool",
		"appearance_mode": "dark",
		"panel_opacity": 74,
		"retention_count": 5000,
		"retention_days": 90,
		"paste_mode": "copy_only",
		"default_plain_text": true,
		"force_plain_text_bundles": ["com.apple.Terminal"],
		"edge_snap_enabled": false,
		"dock_edge": "right",
		"window_geometry": {
			"dock_edge": "right",
			"x": 100,
			"y": 40,
			"width": 380,
			"height": 800,
			"drawer_width": 410,
			"gallery_height": 340
		},
		"ignored_bundle_ids": [],
		"secret_ttl_seconds": 300,
		"hide_status_bar_icon": true,
		"launch_at_login": true,
		"safe_blur_enabled": true,
		"global_shortcuts": {
			"toggle_panel": "⌘⇧K"
		}
	}`

	var loaded AppSettings
	if err := json.Unmarshal([]byte(legacyJSON), &loaded); err != nil {
		t.Fatalf("反序列化旧版 JSON 失败: %v", err)
	}
	norm := loaded.Normalize()

	// 验证一轮字段精确恢复。
	if norm.ThemePack != ThemePackCool || norm.AppearanceMode != AppearanceModeDark || norm.PanelOpacity != 74 {
		t.Errorf("旧版主题与不透明度字段恢复异常: %+v", norm)
	}
	if norm.EdgeSnapEnabled {
		t.Error("旧版 JSON 中显式保存的 edge_snap_enabled=false 不应被覆盖为 true")
	}
	if len(norm.IgnoredBundleIDs) != 0 {
		t.Errorf("旧版 JSON 中显式清空的 ignored_bundle_ids=[] 应保留为空，实际为 %+v", norm.IgnoredBundleIDs)
	}
	if norm.GlobalShortcuts[ShortcutTogglePanel] != "⌘⇧K" || norm.GlobalShortcuts[ShortcutCaptureRegion] != "⌘⇧A" {
		t.Errorf("旧版快捷键合并结果异常: %+v", norm.GlobalShortcuts)
	}

	// 验证二期缺省字段补齐合理默认值（特别是默认 true 的两项）。
	if norm.AutoSaveScreenshot {
		t.Error("旧版 JSON 缺省 AutoSaveScreenshot 应为 false")
	}
	if norm.ScreenshotFormat != ImageFormatPNG {
		t.Errorf("旧版 JSON 缺省 ScreenshotFormat 应为 png，实际为 %q", norm.ScreenshotFormat)
	}
	if norm.ScreenshotSaveDir != "" {
		t.Errorf("旧版 JSON 缺省 ScreenshotSaveDir 应为空，实际为 %q", norm.ScreenshotSaveDir)
	}
	if norm.ManualSaveMode != ManualSaveAskEachTime {
		t.Errorf("旧版 JSON 缺省 ManualSaveMode 应为 ask_each_time，实际为 %q", norm.ManualSaveMode)
	}
	if !norm.PinAcrossSpaces {
		t.Error("旧版 JSON 缺省 PinAcrossSpaces 必须保留默认 true")
	}
	if norm.QRCodeAutoOpenURL {
		t.Error("旧版 JSON 缺省 QRCodeAutoOpenURL 应为 false")
	}
	if !norm.HidePanelOnCapture {
		t.Error("旧版 JSON 缺省 HidePanelOnCapture 必须保留默认 true")
	}
	if norm.LastCaptureRegion != nil {
		t.Errorf("旧版 JSON 缺省 LastCaptureRegion 应为 nil，实际为 %+v", norm.LastCaptureRegion)
	}

	// 验证新版 JSON 显式关闭默认 true 字段时，false 必须被忠实保留。
	explicitJSON := `{
		"auto_save_screenshot": true,
		"screenshot_format": "jpg",
		"screenshot_save_dir": "  /Users/demo/Pictures/Custom  ",
		"manual_save_mode": "fixed_dir",
		"pin_across_spaces": false,
		"qr_code_auto_open_url": true,
		"hide_panel_on_capture": false,
		"last_capture_region": {
			"display_id": "  display-main  ",
			"region": {"x": -120, "y": 60, "width": 640, "height": 360}
		}
	}`
	var explicit AppSettings
	if err := json.Unmarshal([]byte(explicitJSON), &explicit); err != nil {
		t.Fatalf("反序列化新版 JSON 失败: %v", err)
	}
	explicitNorm := explicit.Normalize()
	if !explicitNorm.AutoSaveScreenshot || explicitNorm.ScreenshotFormat != ImageFormatJPG || explicitNorm.ManualSaveMode != ManualSaveFixedDir {
		t.Errorf("新版截图保存配置反序列化异常: %+v", explicitNorm)
	}
	if explicitNorm.ScreenshotSaveDir != "/Users/demo/Pictures/Custom" {
		t.Errorf("ScreenshotSaveDir 未正确去空白: %q", explicitNorm.ScreenshotSaveDir)
	}
	if explicitNorm.PinAcrossSpaces || explicitNorm.HidePanelOnCapture {
		t.Errorf("显式关闭的 pin_across_spaces 与 hide_panel_on_capture 必须保留为 false: %+v", explicitNorm)
	}
	if !explicitNorm.QRCodeAutoOpenURL {
		t.Error("显式开启的 qr_code_auto_open_url 应为 true")
	}
	if explicitNorm.LastCaptureRegion == nil ||
		explicitNorm.LastCaptureRegion.DisplayID != "display-main" ||
		explicitNorm.LastCaptureRegion.Region.X != -120 ||
		explicitNorm.LastCaptureRegion.Region.Width != 640 {
		t.Errorf("LastCaptureRegion 反序列化结果异常: %+v", explicitNorm.LastCaptureRegion)
	}

	// 验证 JSON null 不覆盖已有配置且不报错，非法 JSON 正常报错。
	kept := DefaultAppSettings()
	kept.ThemePack = ThemePackCool
	if err := json.Unmarshal([]byte("null"), &kept); err != nil {
		t.Fatalf("反序列化 null 不应报错: %v", err)
	}
	if kept.ThemePack != ThemePackCool {
		t.Errorf("反序列化 null 不应修改现有配置，实际 ThemePack=%q", kept.ThemePack)
	}
	if err := json.Unmarshal([]byte("{bad-json"), &kept); err == nil {
		t.Error("非法 JSON 应返回解析错误")
	}
}

/**
 * TestBatch1EnumsBeautifyAndCollageSettings 验证批次 1 新增枚举、本地美化与拼图配置的默认值、
 * 边界归一化以及旧版或局部 JSON 反序列化向后兼容行为。
 */
func TestBatch1EnumsBeautifyAndCollageSettings(t *testing.T) {
	if !WindowCaptureModeRect.Valid() || !WindowCaptureModeWindowShadow.Valid() || WindowCaptureMode("other").Valid() {
		t.Error("WindowCaptureMode 校验结果不符合预期")
	}
	if WindowCaptureModeRect.Label() != "矩形裁切" || WindowCaptureModeWindowShadow.Label() != "窗口透明阴影" {
		t.Errorf("WindowCaptureMode 标签不符合预期: rect=%q shadow=%q",
			WindowCaptureModeRect.Label(), WindowCaptureModeWindowShadow.Label())
	}

	scrollStates := []ScrollCaptureState{
		ScrollCaptureStateIdle,
		ScrollCaptureStateAutoRunning,
		ScrollCaptureStateManualRunning,
		ScrollCaptureStatePaused,
		ScrollCaptureStateGapWarning,
		ScrollCaptureStateCompleted,
		ScrollCaptureStateCanceled,
	}
	for _, st := range scrollStates {
		if !st.Valid() || st.Label() == "" || st.Label() == "未知状态" {
			t.Errorf("ScrollCaptureState %q 校验或标签异常: %q", st, st.Label())
		}
	}
	if ScrollCaptureState("unknown").Valid() {
		t.Error("非法 ScrollCaptureState 不应通过校验")
	}

	if presets := AllBeautifyPresetIDs(); len(presets) != 4 {
		t.Fatalf("期望 4 套美化预设，实际得到 %d", len(presets))
	}
	for _, pid := range AllBeautifyPresetIDs() {
		if !IsValidBeautifyPresetID(pid) {
			t.Errorf("内置美化预设 %q 应合法", pid)
		}
	}
	if IsValidBeautifyPresetID("neon_glow") {
		t.Error("非法美化预设不应通过校验")
	}

	// 验证默认配置精确对齐批次 1 契约。
	defaults := DefaultAppSettings()
	if defaults.DefaultWindowShadowCapture {
		t.Error("DefaultWindowShadowCapture 默认应为 false")
	}
	if defaults.Beautify.Enabled ||
		defaults.Beautify.PresetID != BeautifyPresetWarmAmber ||
		defaults.Beautify.Padding != 32 ||
		defaults.Beautify.CornerRadius != 12 ||
		!defaults.Beautify.ShadowEnabled {
		t.Errorf("默认 BeautifySettings 不符合规范: %+v", defaults.Beautify)
	}
	if defaults.Collage.Mode != CollageModeVertical ||
		defaults.Collage.Spacing != 12 ||
		defaults.Collage.Padding != 16 ||
		defaults.Collage.Align != CollageAlignCenter ||
		defaults.Collage.BackgroundHex != "#FAF8F4" {
		t.Errorf("默认 CollageSettings 不符合规范: %+v", defaults.Collage)
	}

	// 验证非法值与越界值归一化。
	dirty := DefaultAppSettings()
	dirty.Beautify = BeautifySettings{
		Enabled:       true,
		PresetID:      "invalid_preset",
		Padding:       -10,
		CornerRadius:  999,
		ShadowEnabled: false,
	}
	dirty.Collage = CollageSettings{
		Mode:          "diagonal",
		Spacing:       500,
		Padding:       -8,
		Align:         "justify",
		BackgroundHex: "not-a-color",
	}
	norm := dirty.Normalize()
	if norm.Beautify.PresetID != DefaultBeautifyPresetID ||
		norm.Beautify.Padding != MinBeautifyPadding ||
		norm.Beautify.CornerRadius != MaxBeautifyCornerRadius ||
		!norm.Beautify.Enabled ||
		norm.Beautify.ShadowEnabled {
		t.Errorf("BeautifySettings 归一化结果不符合预期: %+v", norm.Beautify)
	}
	if norm.Collage.Mode != DefaultCollageMode ||
		norm.Collage.Spacing != MaxCollageSpacing ||
		norm.Collage.Padding != MinCollagePadding ||
		norm.Collage.Align != DefaultCollageAlign ||
		norm.Collage.BackgroundHex != DefaultCollageBackgroundHex {
		t.Errorf("CollageSettings 归一化结果不符合预期: %+v", norm.Collage)
	}

	// 验证合法大小写与规范化色值保留。
	clean := DefaultAppSettings()
	clean.Beautify.PresetID = "  ICE_MIST "
	clean.Beautify.Padding = 240
	clean.Beautify.CornerRadius = -5
	clean.Collage.Mode = " Grid "
	clean.Collage.Align = " Start "
	clean.Collage.BackgroundHex = " #1a2b3c "
	cleanNorm := clean.Normalize()
	if cleanNorm.Beautify.PresetID != BeautifyPresetIceMist ||
		cleanNorm.Beautify.Padding != MaxBeautifyPadding ||
		cleanNorm.Beautify.CornerRadius != MinBeautifyCornerRadius {
		t.Errorf("BeautifySettings 合法大小写与钳制异常: %+v", cleanNorm.Beautify)
	}
	if cleanNorm.Collage.Mode != CollageModeGrid ||
		cleanNorm.Collage.Align != CollageAlignStart ||
		cleanNorm.Collage.BackgroundHex != "#1A2B3C" {
		t.Errorf("CollageSettings 合法大小写与色值规范化异常: %+v", cleanNorm.Collage)
	}

	// 验证局部 JSON 反序列化：缺省 shadow_enabled 保持 true，显式关闭 false 与 0 值忠实保留。
	partialJSON := `{
		"default_window_shadow_capture": true,
		"beautify": {"enabled": true},
		"collage": {"mode": "horizontal"}
	}`
	var partial AppSettings
	if err := json.Unmarshal([]byte(partialJSON), &partial); err != nil {
		t.Fatalf("反序列化局部批次 1 JSON 失败: %v", err)
	}
	if !partial.DefaultWindowShadowCapture {
		t.Error("default_window_shadow_capture 应反序列化为 true")
	}
	if !partial.Beautify.Enabled || !partial.Beautify.ShadowEnabled ||
		partial.Beautify.PresetID != DefaultBeautifyPresetID || partial.Beautify.Padding != DefaultBeautifyPadding {
		t.Errorf("局部 beautify JSON 应保留缺省默认值: %+v", partial.Beautify)
	}
	if partial.Collage.Mode != CollageModeHorizontal || partial.Collage.Spacing != DefaultCollageSpacing ||
		partial.Collage.BackgroundHex != DefaultCollageBackgroundHex {
		t.Errorf("局部 collage JSON 应保留缺省默认值: %+v", partial.Collage)
	}

	explicitFalseJSON := `{
		"beautify": {"enabled": false, "shadow_enabled": false, "padding": 0, "corner_radius": 0},
		"collage": {"spacing": 0, "padding": 0}
	}`
	var explicit AppSettings
	if err := json.Unmarshal([]byte(explicitFalseJSON), &explicit); err != nil {
		t.Fatalf("反序列化显式零值 JSON 失败: %v", err)
	}
	if explicit.Beautify.ShadowEnabled || explicit.Beautify.Padding != 0 || explicit.Beautify.CornerRadius != 0 {
		t.Errorf("显式关闭的 shadow_enabled=false 与 0 像素值应忠实保留: %+v", explicit.Beautify)
	}
	if explicit.Collage.Spacing != 0 || explicit.Collage.Padding != 0 {
		t.Errorf("显式设置的拼图 0 间距与 0 内边距应忠实保留: %+v", explicit.Collage)
	}
}

/**
 * TestBatch2TrashAndPasteQueueModels 验证批次 2 新增枚举、回收站保留时长与顺序粘贴队列配置的
 * 默认值、边界归一化以及旧版 JSON 反序列化向后兼容行为。
 */
func TestBatch2TrashAndPasteQueueModels(t *testing.T) {
	if !PasteQueueOrderFIFO.Valid() || !PasteQueueOrderLIFO.Valid() || PasteQueueOrder("random").Valid() {
		t.Error("PasteQueueOrder 校验不符合预期")
	}
	if PasteQueueOrderFIFO.Label() == "" || PasteQueueOrderLIFO.Label() == "" {
		t.Error("PasteQueueOrder 缺少中文标签")
	}
	for _, k := range []PasteQueueSuffixKey{PasteQueueSuffixNone, PasteQueueSuffixTab, PasteQueueSuffixEnter} {
		if !k.Valid() || k.Label() == "" || k.Label() == "未知按键" {
			t.Errorf("PasteQueueSuffixKey %q 校验或标签异常", k)
		}
	}
	if PasteQueueSuffixKey("esc").Valid() {
		t.Error("非法 PasteQueueSuffixKey 不应通过校验")
	}
	if !PasteQueueStatusPending.Valid() || !PasteQueueStatusDequeued.Valid() || PasteQueueStatus("done").Valid() {
		t.Error("PasteQueueStatus 校验不符合预期")
	}
	for _, d := range []QueueSplitDelimiter{QueueSplitNewline, QueueSplitComma, QueueSplitTab} {
		if !d.Valid() || d.Label() == "" || d.Label() == "未知分隔符" {
			t.Errorf("QueueSplitDelimiter %q 校验或标签异常", d)
		}
	}
	if QueueSplitDelimiter("space").Valid() {
		t.Error("非法 QueueSplitDelimiter 不应通过校验")
	}

	defaults := DefaultAppSettings()
	if defaults.TrashRetentionHours != DefaultTrashRetentionHours {
		t.Errorf("默认回收站保留时长应为 24 小时，实际=%d", defaults.TrashRetentionHours)
	}
	if defaults.PasteQueue.Order != PasteQueueOrderFIFO ||
		defaults.PasteQueue.SuffixKey != PasteQueueSuffixNone ||
		defaults.PasteQueue.AutoEnqueue ||
		defaults.PasteQueue.Paused ||
		defaults.PasteQueue.MergeSeparator != "\n" {
		t.Errorf("默认 PasteQueueSettings 不符合规范: %+v", defaults.PasteQueue)
	}

	dirty := DefaultAppSettings()
	dirty.TrashRetentionHours = -5
	dirty.PasteQueue = PasteQueueSettings{
		Order:          PasteQueueOrder("bad"),
		SuffixKey:      PasteQueueSuffixKey("bad"),
		AutoEnqueue:    true,
		Paused:         true,
		MergeSeparator: ", ",
	}
	norm := dirty.Normalize()
	if norm.TrashRetentionHours != DefaultTrashRetentionHours {
		t.Errorf("非正回收站小时数应回退默认 24，实际=%d", norm.TrashRetentionHours)
	}
	if norm.PasteQueue.Order != PasteQueueOrderFIFO || norm.PasteQueue.SuffixKey != PasteQueueSuffixNone ||
		!norm.PasteQueue.AutoEnqueue || !norm.PasteQueue.Paused || norm.PasteQueue.MergeSeparator != ", " {
		t.Errorf("PasteQueueSettings 归一化异常: %+v", norm.PasteQueue)
	}

	dirty.TrashRetentionHours = 999
	if got := dirty.Normalize().TrashRetentionHours; got != MaxTrashRetentionHours {
		t.Errorf("超大回收站小时数应钳制为 %d，实际=%d", MaxTrashRetentionHours, got)
	}

	// 旧版 JSON 缺省 paste_queue 与 trash_retention_hours 自动补默认；显式空 merge_separator 保留。
	var legacy AppSettings
	if err := json.Unmarshal([]byte(`{"theme_pack":"amber"}`), &legacy); err != nil {
		t.Fatalf("反序列化旧版 JSON 失败: %v", err)
	}
	if legacy.TrashRetentionHours != 24 || legacy.PasteQueue.MergeSeparator != "\n" {
		t.Errorf("旧版 JSON 缺省批次 2 字段未补齐默认: hours=%d pq=%+v", legacy.TrashRetentionHours, legacy.PasteQueue)
	}

	var explicit AppSettings
	if err := json.Unmarshal([]byte(`{"trash_retention_hours":48,"paste_queue":{"order":"lifo","suffix_key":"tab","auto_enqueue":true,"merge_separator":""}}`), &explicit); err != nil {
		t.Fatalf("反序列化批次 2 JSON 失败: %v", err)
	}
	if explicit.TrashRetentionHours != 48 || explicit.PasteQueue.Order != PasteQueueOrderLIFO ||
		explicit.PasteQueue.SuffixKey != PasteQueueSuffixTab || !explicit.PasteQueue.AutoEnqueue ||
		explicit.PasteQueue.MergeSeparator != "" {
		t.Errorf("显式批次 2 配置反序列化不符: hours=%d pq=%+v", explicit.TrashRetentionHours, explicit.PasteQueue)
	}
}
