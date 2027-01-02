package settings

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/theme"
)

/**
 * TestServiceLoadSaveAndSubscribe 验证空仓储回退默认值、持久化读写以及订阅通知与取消订阅逻辑。
 */
func TestServiceLoadSaveAndSubscribe(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryRepository(nil)
	svc := NewService(repo)

	loaded, err := svc.Load(ctx)
	if err != nil {
		t.Fatalf("空仓储加载不应报错: %v", err)
	}
	if loaded.ThemePack != domain.ThemePackAmber || loaded.RetentionCount != domain.RetentionCount1000 {
		t.Fatalf("空仓储加载应回退默认值: %+v", loaded)
	}

	var received []domain.AppSettings
	unsub := svc.Subscribe(func(cfg domain.AppSettings) {
		received = append(received, cfg)
	})

	updated, err := svc.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.ThemePack = domain.ThemePackCool
		cfg.AppearanceMode = domain.AppearanceModeDark
		cfg.PanelOpacity = 75
		cfg.SafeBlurEnabled = true
	})
	if err != nil {
		t.Fatalf("Update 失败: %v", err)
	}
	if repo.SaveCount() != 1 {
		t.Fatalf("期望保存次数为 1，实际为 %d", repo.SaveCount())
	}
	if len(received) != 1 || received[0].ThemePack != domain.ThemePackCool || received[0].PanelOpacity != 75 {
		t.Fatalf("订阅者未收到预期变更通知: %+v", received)
	}
	if !updated.SafeBlurEnabled {
		t.Error("SafeBlurEnabled 应更新为 true")
	}

	// 验证取消订阅后不再收到后续通知。
	unsub()
	if _, err := svc.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.HideStatusBarIcon = true
	}); err != nil {
		t.Fatalf("第二次 Update 失败: %v", err)
	}
	if len(received) != 1 {
		t.Fatalf("取消订阅后不应再收到回调，实际收到 %d 次", len(received))
	}

	// 验证重新从仓储加载能恢复最新持久化状态。
	svc2 := NewService(repo)
	reloaded, err := svc2.Load(ctx)
	if err != nil {
		t.Fatalf("重新加载失败: %v", err)
	}
	if reloaded.ThemePack != domain.ThemePackCool || !reloaded.HideStatusBarIcon {
		t.Fatalf("持久化恢复结果与预期不符: %+v", reloaded)
	}
}

/**
 * TestServiceResolveTheme 验证设置服务对四套主题与不透明度联动解析的准确性。
 */
func TestServiceResolveTheme(t *testing.T) {
	ctx := context.Background()
	svc := NewService(NewMemoryRepository(nil))

	if got := svc.ResolveTheme(false); got.ID != theme.WarmJadeAmber.ID {
		t.Fatalf("默认浅色应为 WarmJadeAmber，实际为 %s", got.ID)
	}
	if got := svc.ResolveTheme(true); got.ID != theme.SmokedAmber.ID {
		t.Fatalf("默认深色应为 SmokedAmber，实际为 %s", got.ID)
	}

	if _, err := svc.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.ThemePack = domain.ThemePackCool
		cfg.AppearanceMode = domain.AppearanceModeSystem
	}); err != nil {
		t.Fatalf("切换主题色包失败: %v", err)
	}
	if got := svc.ResolveTheme(false); got.ID != theme.IceMistIndigo.ID {
		t.Fatalf("清冷浅色应为 IceMistIndigo，实际为 %s", got.ID)
	}
	if got := svc.ResolveTheme(true); got.ID != theme.PineInkSage.ID {
		t.Fatalf("清冷深色应为 PineInkSage，实际为 %s", got.ID)
	}
}

/**
 * TestBundleListsManagement 验证隐私忽略名单与强制纯文本目标应用名单的增删查与重置能力。
 */
func TestBundleListsManagement(t *testing.T) {
	ctx := context.Background()
	svc := NewService(NewMemoryRepository(nil))

	// 默认密码管理器名单应自动命中 1Password 与系统钥匙串。
	if !svc.IsBundleIgnored("com.1password.1password") || !svc.IsBundleIgnored("COM.APPLE.KEYCHAINACCESS") {
		t.Error("默认密码管理器忽略名单应包含 1Password 与系统钥匙串")
	}
	if err := svc.AddIgnoredBundleID(ctx, "com.example.VaultApp"); err != nil {
		t.Fatalf("新增忽略应用失败: %v", err)
	}
	if !svc.IsBundleIgnored("com.example.vaultapp") {
		t.Error("新增忽略应用应支持大小写不敏感匹配")
	}
	if err := svc.RemoveIgnoredBundleID(ctx, "COM.EXAMPLE.VAULTAPP"); err != nil {
		t.Fatalf("移除忽略应用失败: %v", err)
	}
	if svc.IsBundleIgnored("com.example.VaultApp") {
		t.Error("移除后不应再命中忽略名单")
	}
	if err := svc.AddIgnoredBundleID(ctx, "   "); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Errorf("空白 Bundle ID 应返回 ErrInvalidArgument，实际为 %v", err)
	}

	// 验证强制纯文本名单与全局纯文本开关联动。
	if !svc.ShouldForcePlainText("com.apple.Terminal") {
		t.Error("默认强制纯文本名单应命中系统终端")
	}
	if svc.ShouldForcePlainText("com.apple.Notes") {
		t.Error("未加入名单的应用在默认关闭全局纯文本时不应强制纯文本")
	}
	if err := svc.AddForcePlainTextBundle(ctx, "com.apple.Notes"); err != nil {
		t.Fatalf("新增强制纯文本应用失败: %v", err)
	}
	if !svc.ShouldForcePlainText("com.apple.notes") {
		t.Error("加入名单后应命中强制纯文本规则")
	}
	if err := svc.RemoveForcePlainTextBundle(ctx, "com.apple.Notes"); err != nil {
		t.Fatalf("移除强制纯文本应用失败: %v", err)
	}
	if _, err := svc.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.DefaultPlainText = true
	}); err != nil {
		t.Fatalf("开启默认纯文本开关失败: %v", err)
	}
	if !svc.ShouldForcePlainText("com.any.App") {
		t.Error("开启 DefaultPlainText 后任意应用均应返回纯文本策略")
	}
}

/**
 * TestShortcutsConflictDetectionAndReset 验证快捷键归一化、冲突检测拒绝与一键恢复默认。
 */
func TestShortcutsConflictDetectionAndReset(t *testing.T) {
	ctx := context.Background()
	svc := NewService(NewMemoryRepository(nil))

	// 验证默认快捷键表本身无冲突。
	if conflicts := DetectAllShortcutConflicts(svc.Current().GlobalShortcuts); len(conflicts) != 0 {
		t.Fatalf("默认快捷键表不应存在冲突: %+v", conflicts)
	}

	// 验证不同写法归一化结果一致。
	if got := NormalizeShortcut("shift+cmd+a"); got != "⌘⇧A" {
		t.Fatalf("归一化结果应为 ⌘⇧A，实际为 %q", got)
	}
	if got := NormalizeShortcut("⌥⇧⌘v"); got != "⌘⌥⇧V" {
		t.Fatalf("归一化结果应为 ⌘⌥⇧V，实际为 %q", got)
	}

	// 将重复截图快捷键改成与区域截图冲突的 "cmd+shift+a"，必须触发冲突检测。
	conflict, ok := DetectShortcutConflict(svc.Current().GlobalShortcuts, domain.ShortcutCaptureRepeat, "cmd+shift+a")
	if !ok || conflict.ConflictWith != domain.ShortcutCaptureRegion {
		t.Fatalf("应检测到与 capture_region 冲突，实际为 (%+v, %v)", conflict, ok)
	}

	err := svc.SetShortcut(ctx, domain.ShortcutCaptureRepeat, "cmd+shift+a")
	if !errors.Is(err, domain.ErrDuplicateShortcut) {
		t.Fatalf("冲突快捷键应返回 ErrDuplicateShortcut，实际为 %v", err)
	}

	// 修改为无冲突键位后应成功持久化。
	if err := svc.SetShortcut(ctx, domain.ShortcutCaptureRepeat, "cmd+shift+r"); err != nil {
		t.Fatalf("设置无冲突快捷键失败: %v", err)
	}
	if got := svc.ShortcutFor(domain.ShortcutCaptureRepeat); got != "⌘⇧R" {
		t.Fatalf("期望归一化后存储为 ⌘⇧R，实际为 %q", got)
	}

	// 一键恢复默认快捷键。
	if err := svc.ResetShortcuts(ctx); err != nil {
		t.Fatalf("恢复默认快捷键失败: %v", err)
	}
	if got := svc.ShortcutFor(domain.ShortcutCaptureRepeat); got != "⌘⇧D" {
		t.Fatalf("恢复默认后应回到 ⌘⇧D，实际为 %q", got)
	}
}

/**
 * TestServiceRepositoryErrorAndConcurrency 验证仓储写入报错回滚与并发访问安全性。
 */
func TestServiceRepositoryErrorAndConcurrency(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryRepository(nil)
	svc := NewService(repo)

	sentinel := errors.New("disk full")
	repo.SetErrors(nil, sentinel)
	if _, err := svc.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.PanelOpacity = 60
	}); !errors.Is(err, sentinel) {
		t.Fatalf("仓储报错时应原样向上返回错误，实际为 %v", err)
	}
	if svc.Current().PanelOpacity != domain.DefaultPanelOpacity {
		t.Error("持久化失败时内存状态不应被污染")
	}

	repo.SetErrors(nil, nil)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			unsub := svc.Subscribe(func(domain.AppSettings) {})
			defer unsub()
			_ = svc.Current()
			_ = svc.ResolveTheme(true)
			_ = svc.IsBundleIgnored("com.1password.1password")
			_, _ = svc.Update(ctx, func(cfg *domain.AppSettings) {
				cfg.PanelOpacity = 80
			})
		}()
	}
	wg.Wait()
}

/**
 * TestConcurrentDistinctUpdatesNoLostUpdate 验证并发修改不同设置字段时不会发生后写覆盖丢写，
 * 同时验证订阅回调内重入读写不会产生死锁。
 */
func TestConcurrentDistinctUpdatesNoLostUpdate(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryRepository(nil)
	svc := NewService(repo)

	reentrantReadOK := make(chan struct{}, 1)
	unsub := svc.Subscribe(func(cfg domain.AppSettings) {
		_ = svc.Current()
		select {
		case reentrantReadOK <- struct{}{}:
		default:
		}
	})
	defer unsub()

	start := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan error, 5)

	wg.Add(5)
	go func() {
		defer wg.Done()
		<-start
		_, err := svc.Update(ctx, func(cfg *domain.AppSettings) {
			cfg.SafeBlurEnabled = true
		})
		errCh <- err
	}()
	go func() {
		defer wg.Done()
		<-start
		_, err := svc.Update(ctx, func(cfg *domain.AppSettings) {
			cfg.WindowGeometry.X = 128
			cfg.WindowGeometry.Y = 256
			cfg.DockEdge = domain.DockEdgeRight
			cfg.WindowGeometry.DockEdge = domain.DockEdgeRight
		})
		errCh <- err
	}()
	go func() {
		defer wg.Done()
		<-start
		_, err := svc.Update(ctx, func(cfg *domain.AppSettings) {
			cfg.PanelOpacity = 72
		})
		errCh <- err
	}()
	go func() {
		defer wg.Done()
		<-start
		errCh <- svc.AddIgnoredBundleID(ctx, "com.concurrent.Vault")
	}()
	go func() {
		defer wg.Done()
		<-start
		errCh <- svc.SetShortcut(ctx, domain.ShortcutCaptureRepeat, "cmd+shift+r")
	}()

	close(start)
	wg.Wait()
	close(errCh)

	for err := range errCh {
		if err != nil {
			t.Fatalf("并发更新不同字段不应失败: %v", err)
		}
	}

	got := svc.Current()
	if !got.SafeBlurEnabled {
		t.Error("并发更新后 SafeBlurEnabled 丢失")
	}
	if got.WindowGeometry.X != 128 || got.WindowGeometry.Y != 256 || got.DockEdge != domain.DockEdgeRight {
		t.Errorf("并发更新后 WindowGeometry/DockEdge 丢失: %+v", got.WindowGeometry)
	}
	if got.PanelOpacity != 72 {
		t.Errorf("并发更新后 PanelOpacity 丢失，期望 72，实际 %d", got.PanelOpacity)
	}
	if !svc.IsBundleIgnored("com.concurrent.Vault") {
		t.Error("并发更新后新增忽略应用丢失")
	}
	if svc.ShortcutFor(domain.ShortcutCaptureRepeat) != "⌘⇧R" {
		t.Errorf("并发更新后快捷键丢失，期望 ⌘⇧R，实际 %q", svc.ShortcutFor(domain.ShortcutCaptureRepeat))
	}
	select {
	case <-reentrantReadOK:
	default:
		t.Error("订阅回调未正常触发")
	}
}

/**
 * jsonSettingsRepo 模拟 SQLite SettingsRepository 的 JSON 编解码行为（使用 var loaded domain.AppSettings + json.Unmarshal），
 * 用于端到端验证旧版配置 JSON 在 settings.Service 层的加载与保存兼容性。
 */
type jsonSettingsRepo struct {
	mu  sync.RWMutex
	raw []byte
}

/**
 * LoadSettings 按与 storage.SettingsRepository 一致的反序列化路径读取并归一化配置。
 */
func (r *jsonSettingsRepo) LoadSettings(_ context.Context) (domain.AppSettings, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(r.raw) == 0 {
		return domain.AppSettings{}, domain.ErrNotFound
	}
	var loaded domain.AppSettings
	if err := json.Unmarshal(r.raw, &loaded); err != nil {
		return domain.AppSettings{}, err
	}
	return loaded.Normalize(), nil
}

/**
 * SaveSettings 归一化并将完整配置编码为 JSON 保存。
 */
func (r *jsonSettingsRepo) SaveSettings(_ context.Context, settings domain.AppSettings) error {
	payload, err := json.Marshal(settings.Normalize())
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.raw = payload
	r.mu.Unlock()
	return nil
}

/**
 * TestServiceLegacyJSONRepositoryCompatibility 验证 settings.Service 通过 JSON 仓储加载一轮旧配置时，
 * 默认 true 字段自动补齐且用户显式关闭后重启可准确恢复 false。
 */
func TestServiceLegacyJSONRepositoryCompatibility(t *testing.T) {
	ctx := context.Background()
	repo := &jsonSettingsRepo{
		raw: []byte(`{
			"theme_pack": "amber",
			"appearance_mode": "light",
			"panel_opacity": 82,
			"edge_snap_enabled": false,
			"ignored_bundle_ids": ["com.1password.1password"]
		}`),
	}

	svc := NewService(repo)
	loaded, err := svc.Load(ctx)
	if err != nil {
		t.Fatalf("加载旧版 JSON 配置失败: %v", err)
	}
	if loaded.EdgeSnapEnabled {
		t.Error("旧版 JSON 中显式的 edge_snap_enabled=false 应保留")
	}
	if !loaded.PinAcrossSpaces || !loaded.HidePanelOnCapture {
		t.Errorf("旧版 JSON 缺失的默认 true 项应自动补齐: pin=%v hide=%v",
			loaded.PinAcrossSpaces, loaded.HidePanelOnCapture)
	}
	if loaded.ScreenshotFormat != domain.ImageFormatPNG || loaded.ManualSaveMode != domain.ManualSaveAskEachTime {
		t.Errorf("旧版 JSON 缺失的截图保存枚举应补齐默认值: format=%q mode=%q",
			loaded.ScreenshotFormat, loaded.ManualSaveMode)
	}

	// 用户显式修改二期配置（含关闭默认 true 开关）并持久化，再通过全新 Service 实例重载验证。
	_, err = svc.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.AutoSaveScreenshot = true
		cfg.ScreenshotFormat = domain.ImageFormatJPG
		cfg.ScreenshotSaveDir = "  /tmp/amber-shots  "
		cfg.ManualSaveMode = domain.ManualSaveFixedDir
		cfg.PinAcrossSpaces = false
		cfg.QRCodeAutoOpenURL = true
		cfg.HidePanelOnCapture = false
	})
	if err != nil {
		t.Fatalf("更新二期配置失败: %v", err)
	}

	svc2 := NewService(repo)
	reloaded, err := svc2.Load(ctx)
	if err != nil {
		t.Fatalf("重载更新后的 JSON 配置失败: %v", err)
	}
	if !reloaded.AutoSaveScreenshot || reloaded.ScreenshotFormat != domain.ImageFormatJPG ||
		reloaded.ScreenshotSaveDir != "/tmp/amber-shots" || reloaded.ManualSaveMode != domain.ManualSaveFixedDir ||
		reloaded.PinAcrossSpaces || !reloaded.QRCodeAutoOpenURL || reloaded.HidePanelOnCapture {
		t.Errorf("重载后的二期配置与预期不符: %+v", reloaded)
	}
}

/**
 * TestServiceIteration2CaptureHelpers 验证截图默认保存目录回退与上次区域选区读写的校验及深拷贝隔离。
 */
func TestServiceIteration2CaptureHelpers(t *testing.T) {
	ctx := context.Background()
	svc := NewService(NewMemoryRepository(nil))

	if got := svc.EffectiveScreenshotSaveDir(); got != domain.DefaultScreenshotSaveDir() {
		t.Errorf("默认保存目录回退值不符: got=%q want=%q", got, domain.DefaultScreenshotSaveDir())
	}
	if svc.LastCaptureRegion() != nil {
		t.Error("初始 LastCaptureRegion 应为 nil")
	}

	// 写入非法选区应拒绝并保持原状态不变。
	if err := svc.SetLastCaptureRegion(ctx, &domain.LastCaptureRegion{
		DisplayID: "main",
		Region:    domain.Rect{X: 0, Y: 0, Width: 0, Height: 120},
	}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("非法选区应返回 ErrInvalidArgument，实际为 %v", err)
	}
	if svc.LastCaptureRegion() != nil {
		t.Error("非法写入失败后 LastCaptureRegion 仍应为 nil")
	}

	// 写入合法选区并验证调用方与返回值的深拷贝隔离。
	input := &domain.LastCaptureRegion{
		DisplayID: "  display-1  ",
		Region:    domain.Rect{X: 24, Y: 48, Width: 500, Height: 300},
	}
	if err := svc.SetLastCaptureRegion(ctx, input); err != nil {
		t.Fatalf("保存合法 LastCaptureRegion 失败: %v", err)
	}
	input.DisplayID = "mutated-input"
	input.Region.Width = 1

	got := svc.LastCaptureRegion()
	if got == nil || got.DisplayID != "display-1" || got.Region.Width != 500 || got.Region.Height != 300 {
		t.Fatalf("读取到的 LastCaptureRegion 异常: %+v", got)
	}
	got.DisplayID = "mutated-output"
	if again := svc.LastCaptureRegion(); again == nil || again.DisplayID != "display-1" {
		t.Fatalf("LastCaptureRegion 返回值必须与内部状态隔离: %+v", again)
	}

	// 传入 nil 清空上次截图区域记录。
	if err := svc.SetLastCaptureRegion(ctx, nil); err != nil {
		t.Fatalf("清空 LastCaptureRegion 失败: %v", err)
	}
	if svc.LastCaptureRegion() != nil {
		t.Error("清空后 LastCaptureRegion 应为 nil")
	}

	// 更新自定义保存目录后应返回清洗后的目录。
	if _, err := svc.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.ScreenshotSaveDir = "  /Users/demo/Shots  "
	}); err != nil {
		t.Fatalf("更新 ScreenshotSaveDir 失败: %v", err)
	}
	if gotDir := svc.EffectiveScreenshotSaveDir(); gotDir != "/Users/demo/Shots" {
		t.Errorf("期望自定义目录 /Users/demo/Shots，实际为 %q", gotDir)
	}
}

/**
 * TestServiceBatch1BeautifyCollageAndWindowShadow 验证批次 1 新增配置在 settings.Service 层的
 * 默认初始化、异常边界归一化、持久化与旧版 JSON 仓储向后兼容加载。
 */
func TestServiceBatch1BeautifyCollageAndWindowShadow(t *testing.T) {
	ctx := context.Background()
	repo := &jsonSettingsRepo{
		raw: []byte(`{
			"theme_pack": "amber",
			"appearance_mode": "system",
			"panel_opacity": 88
		}`),
	}

	svc := NewService(repo)
	loaded, err := svc.Load(ctx)
	if err != nil {
		t.Fatalf("从旧版 JSON 加载批次 1 默认配置失败: %v", err)
	}
	if loaded.DefaultWindowShadowCapture || svc.DefaultWindowShadowCapture() {
		t.Error("旧版 JSON 缺省 DefaultWindowShadowCapture 应为 false")
	}
	defBeautify := svc.BeautifySettings()
	if defBeautify.Enabled || defBeautify.PresetID != domain.BeautifyPresetWarmAmber ||
		defBeautify.Padding != 32 || defBeautify.CornerRadius != 12 || !defBeautify.ShadowEnabled {
		t.Errorf("旧版 JSON 缺省 BeautifySettings 不符合预期: %+v", defBeautify)
	}
	defCollage := svc.CollageSettings()
	if defCollage.Mode != domain.CollageModeVertical || defCollage.Spacing != 12 ||
		defCollage.Padding != 16 || defCollage.Align != domain.CollageAlignCenter ||
		defCollage.BackgroundHex != "#FAF8F4" {
		t.Errorf("旧版 JSON 缺省 CollageSettings 不符合预期: %+v", defCollage)
	}

	// 验证异常参数写入时自动执行边界归一化并落盘。
	if err := svc.SetDefaultWindowShadowCapture(ctx, true); err != nil {
		t.Fatalf("SetDefaultWindowShadowCapture 失败: %v", err)
	}
	savedBeautify, err := svc.SetBeautifySettings(ctx, domain.BeautifySettings{
		Enabled:       true,
		PresetID:      "unknown_preset",
		Padding:       999,
		CornerRadius:  -20,
		ShadowEnabled: false,
	})
	if err != nil {
		t.Fatalf("SetBeautifySettings 失败: %v", err)
	}
	if !savedBeautify.Enabled || savedBeautify.PresetID != domain.DefaultBeautifyPresetID ||
		savedBeautify.Padding != domain.MaxBeautifyPadding ||
		savedBeautify.CornerRadius != domain.MinBeautifyCornerRadius ||
		savedBeautify.ShadowEnabled {
		t.Errorf("BeautifySettings 边界归一化结果异常: %+v", savedBeautify)
	}

	savedCollage, err := svc.SetCollageSettings(ctx, domain.CollageSettings{
		Mode:          "bad_mode",
		Spacing:       -5,
		Padding:       500,
		Align:         "bad_align",
		BackgroundHex: "#202a30",
	})
	if err != nil {
		t.Fatalf("SetCollageSettings 失败: %v", err)
	}
	if savedCollage.Mode != domain.DefaultCollageMode ||
		savedCollage.Spacing != domain.MinCollageSpacing ||
		savedCollage.Padding != domain.MaxCollagePadding ||
		savedCollage.Align != domain.DefaultCollageAlign ||
		savedCollage.BackgroundHex != "#202A30" {
		t.Errorf("CollageSettings 边界归一化结果异常: %+v", savedCollage)
	}

	// 重新创建 Service 实例验证 JSON 持久化闭环恢复（含 ShadowEnabled=false）。
	svc2 := NewService(repo)
	if _, err := svc2.Load(ctx); err != nil {
		t.Fatalf("重载批次 1 配置失败: %v", err)
	}
	if !svc2.DefaultWindowShadowCapture() {
		t.Error("重载后 DefaultWindowShadowCapture 应为 true")
	}
	if got := svc2.BeautifySettings(); got != savedBeautify {
		t.Errorf("重载后 BeautifySettings 不一致: got=%+v want=%+v", got, savedBeautify)
	}
	if got := svc2.CollageSettings(); got != savedCollage {
		t.Errorf("重载后 CollageSettings 不一致: got=%+v want=%+v", got, savedCollage)
	}
}

/**
 * TestServiceBatch2TrashAndPasteQueueSettings 验证批次 2 回收站保留小时数与顺序粘贴队列配置的
 * 默认读取、越界归一化、持久化与旧版 JSON 重载兼容性。
 */
func TestServiceBatch2TrashAndPasteQueueSettings(t *testing.T) {
	ctx := context.Background()
	repo := &jsonSettingsRepo{
		raw: []byte(`{"theme_pack":"cool","panel_opacity":84}`),
	}

	svc := NewService(repo)
	if _, err := svc.Load(ctx); err != nil {
		t.Fatalf("加载旧版 JSON 失败: %v", err)
	}
	if got := svc.TrashRetentionHours(); got != 24 {
		t.Fatalf("旧版 JSON 缺省 TrashRetentionHours 应为 24，实际=%d", got)
	}
	defPQ := svc.PasteQueueSettings()
	if defPQ.Order != domain.PasteQueueOrderFIFO || defPQ.SuffixKey != domain.PasteQueueSuffixNone || defPQ.MergeSeparator != "\n" {
		t.Fatalf("旧版 JSON 缺省 PasteQueueSettings 异常: %+v", defPQ)
	}

	// 验证越界归一化与持久化。
	hours, err := svc.SetTrashRetentionHours(ctx, 500)
	if err != nil {
		t.Fatalf("SetTrashRetentionHours 失败: %v", err)
	}
	if hours != domain.MaxTrashRetentionHours {
		t.Fatalf("超大保留小时数应钳制为 %d，实际=%d", domain.MaxTrashRetentionHours, hours)
	}

	savedPQ, err := svc.SetPasteQueueSettings(ctx, domain.PasteQueueSettings{
		Order:          domain.PasteQueueOrder("invalid"),
		SuffixKey:      domain.PasteQueueSuffixTab,
		AutoEnqueue:    true,
		Paused:         true,
		MergeSeparator: " | ",
	})
	if err != nil {
		t.Fatalf("SetPasteQueueSettings 失败: %v", err)
	}
	if savedPQ.Order != domain.PasteQueueOrderFIFO || savedPQ.SuffixKey != domain.PasteQueueSuffixTab ||
		!savedPQ.AutoEnqueue || !savedPQ.Paused || savedPQ.MergeSeparator != " | " {
		t.Fatalf("PasteQueueSettings 归一化保存结果异常: %+v", savedPQ)
	}

	// 重建 Service 验证 JSON 持久化恢复。
	svc2 := NewService(repo)
	if _, err := svc2.Load(ctx); err != nil {
		t.Fatalf("重载配置失败: %v", err)
	}
	if svc2.TrashRetentionHours() != domain.MaxTrashRetentionHours {
		t.Fatalf("重载后 TrashRetentionHours 不符: %d", svc2.TrashRetentionHours())
	}
	if got := svc2.PasteQueueSettings(); got != savedPQ {
		t.Fatalf("重载后 PasteQueueSettings 不符: got=%+v want=%+v", got, savedPQ)
	}
}
