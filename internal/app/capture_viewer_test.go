/**
 * @file internal/app/capture_viewer_test.go
 * @description 批次 1（P1 截图、画布、看图与多选拼图）应用级全链路端到端集成测试，
 * 覆盖滚动长截图（自动与无 AX 降级 + 局部输入穿透 + 入史与导出）、窗口透明阴影捕获与回退、
 * 画布本地一键敏感打码、本地截图美化偏好持久化、独立无边框看图窗旋转翻转保存以及多选拼图预览与入史。
 */
package app

import (
	"context"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/capture"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/modules/macbridge"
	"github.com/nishiki4love/AmberClipper/modules/maccapture"
	"github.com/nishiki4love/AmberClipper/modules/macvision"
)

/**
 * makeTestSolidNRGBA 构造纯色 *image.NRGBA 测试图像。
 */
func makeTestSolidNRGBA(w, h int, c color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	return img
}

/**
 * makePatternedScrollCanvas 构造带多色水平纹理条纹的虚拟长图画布，确保帧重叠匹配特征清晰确定。
 */
func makePatternedScrollCanvas(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		band := y / 18
		for x := 0; x < w; x++ {
			r := uint8((band*53 + x*3 + y*5) % 251)
			g := uint8((band*97 + y*11 + (x/8)*17) % 251)
			b := uint8((band*29 + x*7 + (y/4)*13) % 251)
			img.SetNRGBA(x, y, color.NRGBA{R: r, G: g, B: b, A: 255})
		}
	}
	return img
}

/**
 * TestBatch1ScrollCaptureFullLifecycle 验证 F-03 滚动长截图全链路：
 * 打开透明叠加窗 -> 局部输入区穿透 -> 自动滚动抓帧拼接 -> 暂停/继续 -> 完成并复制入史，
 * 以及缺少辅助功能权限时的手动降级模式与另存为 PNG。
 */
func TestBatch1ScrollCaptureFullLifecycle(t *testing.T) {
	dataDir := t.TempDir()
	savePath := filepath.Join(t.TempDir(), "long_scroll.png")

	fakeBridge := macbridge.NewFakeBridge()
	fakeBridge.SetAccessibility(true)
	fakeBridge.SetFrontmostApp(macbridge.AppInfo{
		Name:     "Safari",
		BundleID: "com.apple.Safari",
	})

	fakeCapturer := maccapture.NewFakeCapturer()
	fakeCapturer.SetScreenRecordingPermission(true)
	fakeCapturer.SetDisplays([]maccapture.DisplayInfo{
		{
			DisplayID:     "1",
			Label:         "主屏",
			LogicalBounds: maccapture.ScreenRect{X: 0, Y: 0, Width: 1000, Height: 700},
			PixelWidth:    1000,
			PixelHeight:   700,
			ScaleFactor:   1.0,
			IsPrimary:     true,
		},
	})
	canvas := makePatternedScrollCanvas(1000, 1400)
	fakeCapturer.SetVirtualScrollCanvas("1", canvas, 0)
	fakeBridge.SetOnScrollWheel(func(_, _ float64, deltaY int32) {
		step := int(-deltaY)
		if step <= 0 {
			step = 140
		}
		fakeCapturer.AdvanceVirtualScroll("1", step)
	})

	uiQueue := newTestUIQueue()
	overlays := &fakeOverlayFactory{dispatch: uiQueue.Dispatch}
	app, err := newAmberApp(amberAppOptions{
		DataDir:              dataDir,
		Bridge:               fakeBridge,
		Capturer:             fakeCapturer,
		Recognizer:           macvision.NewFakeRecognizer(),
		OverlayWindowFactory: overlays.Factory(),
		UIDispatch:           uiQueue.Dispatch,
		DisablePasteDelay:    true,
		SaveDialog: func(_ context.Context, _, _ string, _ domain.ImageFormat) (string, error) {
			return savePath, nil
		},
	})
	if err != nil {
		t.Fatalf("newAmberApp 失败: %v", err)
	}
	defer app.Close()

	// 1. 触发滚动长截图打开透明叠加窗：待开始态全窗可拖拽框选（未穿透），点击开始滚动后才穿透选区。
	app.state.Actions.OnTriggerScrollCapture()
	if !app.scrollOverlayCtrl.IsOpen() {
		t.Fatalf("滚动长截图叠加窗未打开")
	}
	if regs := app.scrollOverlayCtrl.InputRegion(); regs != nil {
		t.Fatalf("待开始态不应过早设置局部穿透输入区，实际=%+v", regs)
	}

	// 2. 启动自动滚动采集，校验进入采集态后应用 2 块局部穿透输入区并推进至多帧拼接增长。
	app.mu.Lock()
	scrollUI := app.scrollUIState
	app.mu.Unlock()
	if scrollUI == nil {
		t.Fatalf("scrollUIState 不应为空")
	}
	scrollUI.Start()
	if regs := app.scrollOverlayCtrl.InputRegion(); len(regs) != 2 {
		t.Fatalf("点击开始滚动进入采集态后应设置 2 块局部穿透输入区（侧边条与控制条），实际=%d", len(regs))
	}

	sess := app.activeScrollSession()
	if sess == nil {
		t.Fatalf("点击开始滚动后应创建 ScrollSession")
	}
	sess.SetTimings(12*time.Millisecond, -120)

	uiQueue.WaitUntil(t, 2*time.Second, "滚动长截图拼接高度超过单屏选区", func() bool {
		return scrollUI.FrameCount.Peek() >= 2 && scrollUI.TotalHeight.Peek() > 500
	})

	// 3. 验证暂停与继续滚动切换。
	scrollUI.TogglePause()
	if sess.State() != domain.ScrollCaptureStatePaused {
		t.Fatalf("暂停后状态应为 paused，实际=%s", sess.State())
	}
	scrollUI.TogglePause()
	if sess.State() != domain.ScrollCaptureStateAutoRunning {
		t.Fatalf("继续后状态应恢复 auto_running，实际=%s", sess.State())
	}

	// 4. 完成并复制入史。
	scrollUI.FinishCopy()
	uiQueue.Drain()
	if app.scrollOverlayCtrl.IsOpen() {
		t.Fatalf("完成并复制后应关闭滚动叠加窗")
	}

	items := app.state.Items.Peek()
	if len(items) == 0 || items[0].ContentType != domain.ContentTypeImage {
		t.Fatalf("滚动长截图完成后应写入统一资料库图片条目，实际=%+v", items)
	}
	if items[0].SourceType != domain.SourceTypeLocalScreenshot || items[0].SourceBundleID != "com.apple.Safari" {
		t.Fatalf("滚动长截图应保留本机截图类型与原前台应用来源，实际 type=%s bundle=%q",
			items[0].SourceType, items[0].SourceBundleID)
	}
	if items[0].ImageHeight <= 500 {
		t.Fatalf("拼接后的长图高度应大于单帧高度，实际=%d", items[0].ImageHeight)
	}

	// 5. 验证无辅助功能权限时平滑降级为手动缓慢滚动模式，并测试另存为 PNG。
	fakeBridge.SetAccessibility(false)
	fakeCapturer.SetVirtualScrollOffset("1", 0)
	app.state.Actions.OnTriggerScrollCapture()
	app.mu.Lock()
	manualUI := app.scrollUIState
	app.mu.Unlock()
	manualUI.Start()
	uiQueue.Drain()

	manualSess := app.activeScrollSession()
	if manualSess == nil || !manualSess.ManualMode() || manualSess.State() != domain.ScrollCaptureStateManualRunning {
		t.Fatalf("无辅助功能权限时应降级为手动滚动模式，manual=%v state=%v",
			manualSess != nil && manualSess.ManualMode(), manualSess.State())
	}
	manualUI.SavePNG()
	uiQueue.Drain()
	if _, statErr := os.Stat(savePath); statErr != nil {
		t.Fatalf("滚动长截图另存为 PNG 失败: %v", statErr)
	}

	// 6. 验证从区域截图工具栏「长截图」按钮带当前选区无缝转入滚动长截图叠加窗。
	app.startRegionCapture(domain.CaptureRequest{Mode: domain.CaptureModeRegion})
	app.mu.Lock()
	regionSt := app.activeOverlayState
	app.mu.Unlock()
	if regionSt == nil || regionSt.Session == nil {
		t.Fatalf("区域截图遮罩状态未创建")
	}
	customSel := domain.Rect{X: 120, Y: 90, Width: 460, Height: 380}
	regionSt.Session.SetSelection(customSel)
	regionSt.SyncFromSession()
	if regionSt.Actions.OnSwitchToScrollCapture == nil {
		t.Fatalf("区域截图应接通 OnSwitchToScrollCapture 回调")
	}
	regionSt.Actions.OnSwitchToScrollCapture(regionSt.Session)
	if app.captureOverlayCtrl.IsOpen() {
		t.Fatalf("转入滚动长截图后应关闭原区域冻结遮罩")
	}
	if !app.scrollOverlayCtrl.IsOpen() {
		t.Fatalf("转入后应立即打开滚动长截图叠加窗")
	}
	if regs := app.scrollOverlayCtrl.InputRegion(); regs != nil {
		t.Fatalf("转入滚动长截图待开始态应保持全窗可调整选区，实际=%+v", regs)
	}
	app.mu.Lock()
	switchedUI := app.scrollUIState
	app.mu.Unlock()
	if switchedUI == nil || switchedUI.Selection.Peek() != customSel {
		t.Fatalf("转入滚动长截图应保留原选区 %+v，实际=%+v", customSel, switchedUI.Selection.Peek())
	}
	app.closeScrollCapture()
}

/**
 * TestBatch1WindowShadowAutoRedactAndBeautifyWiring 验证批次 1 截图画布三项进阶能力接线：
 * 1. 默认窗口透明阴影配置初始化、空格切换与合成输出保留原生透明阴影；
 * 2. 本地一键敏感打码异步执行并写入可撤销马赛克块；
 * 3. 本地截图美化预设变更实时同步至 Session 并持久化到 settings.Service。
 */
func TestBatch1WindowShadowAutoRedactAndBeautifyWiring(t *testing.T) {
	dataDir := t.TempDir()
	fakeBridge := macbridge.NewFakeBridge()
	fakeCapturer := maccapture.NewFakeCapturer()
	fakeCapturer.SetScreenRecordingPermission(true)
	disp := maccapture.DisplayInfo{
		DisplayID:     "1",
		Label:         "主屏",
		LogicalBounds: maccapture.ScreenRect{X: 0, Y: 0, Width: 800, Height: 600},
		PixelWidth:    800,
		PixelHeight:   600,
		ScaleFactor:   1.0,
		IsPrimary:     true,
	}
	fakeCapturer.SetDisplays([]maccapture.DisplayInfo{disp})
	fakeCapturer.SetWindows([]maccapture.WindowInfo{
		{
			WindowID:  901,
			DisplayID: "1",
			Title:     "终端",
			OwnerName: "Terminal",
			BundleID:  "com.apple.Terminal",
			Bounds:    maccapture.ScreenRect{X: 100, Y: 80, Width: 420, Height: 300},
			ZOrder:    0,
		},
	})
	bgImg := makeTestSolidNRGBA(800, 600, color.NRGBA{R: 245, G: 243, B: 238, A: 255})
	fakeCapturer.SetDisplayFrame("1", maccapture.CapturedDisplay{
		Display:   disp,
		ImageRGBA: bgImg.Pix,
		Stride:    bgImg.Stride,
	})

	fakeRecognizer := macvision.NewFakeRecognizer()
	fakeRecognizer.SetRecognizeResult(macvision.RecognizeResult{
		FullText: "联系邮箱 dev@amber.app 手机 13812345678",
		Blocks: []macvision.TextBlock{
			{
				Text:       "联系邮箱 dev@amber.app 手机 13812345678",
				Bounds:     macvision.NormalizedRect{X: 0.1, Y: 0.2, Width: 0.8, Height: 0.12},
				Confidence: 0.99,
			},
		},
		Engine: macvision.EngineAppleVision,
	})

	uiQueue := newTestUIQueue()
	overlays := &fakeOverlayFactory{dispatch: uiQueue.Dispatch}
	app, err := newAmberApp(amberAppOptions{
		DataDir:              dataDir,
		Bridge:               fakeBridge,
		Capturer:             fakeCapturer,
		Recognizer:           fakeRecognizer,
		OverlayWindowFactory: overlays.Factory(),
		UIDispatch:           uiQueue.Dispatch,
		DisablePasteDelay:    true,
	})
	if err != nil {
		t.Fatalf("newAmberApp 失败: %v", err)
	}
	defer app.Close()

	// 先在设置中开启默认窗口透明阴影捕获，验证打开截图遮罩时自动继承。
	if err := app.settingsSvc.SetDefaultWindowShadowCapture(app.ctx, true); err != nil {
		t.Fatalf("SetDefaultWindowShadowCapture 失败: %v", err)
	}

	app.startRegionCapture(domain.CaptureRequest{Mode: domain.CaptureModeRegion})
	app.mu.Lock()
	overlaySt := app.activeOverlayState
	app.mu.Unlock()
	if overlaySt == nil || overlaySt.Session == nil {
		t.Fatalf("区域截图遮罩状态未创建")
	}
	if overlaySt.WindowCaptureMode.Peek() != domain.WindowCaptureModeWindowShadow ||
		overlaySt.Session.WindowMode() != domain.WindowCaptureModeWindowShadow {
		t.Fatalf("遮罩应继承默认窗口透明阴影模式，实际 ui=%s sess=%s",
			overlaySt.WindowCaptureMode.Peek(), overlaySt.Session.WindowMode())
	}

	// 遮罩先于画面弹出，窗口列表与冻结帧一并到达后才能吸附。
	uiQueue.WaitUntil(t, 3*time.Second, "画面定格", func() bool { return !overlaySt.Session.AwaitingFrame() })

	// 悬停命中窗口后模拟确认吸附选区。
	if _, ok := overlaySt.Session.HoverAt(200, 180); !ok {
		t.Fatalf("光标 (200,180) 应命中测试窗口 901")
	}
	overlaySt.Session.BeginDrag(200, 180)
	if _, ok := overlaySt.Session.EndDrag(); !ok {
		t.Fatalf("原地点击吸附窗口应确认选区进入编辑态")
	}
	overlaySt.SyncFromSession()

	// 触发画布本地一键敏感打码，等待后台 OCR 与敏感规则回写 2 个马赛克块。
	overlaySt.TriggerAutoRedact()
	uiQueue.WaitUntil(t, 2*time.Second, "敏感打码完成写入马赛克", func() bool {
		return !overlaySt.AutoRedacting.Peek() && overlaySt.AutoRedactedCount.Peek() == 2
	})
	if got := len(overlaySt.Session.Canvas().Annotations()); got != 2 {
		t.Fatalf("敏感打码应生成 2 个独立矢量马赛克对象，实际=%d", got)
	}
	if !overlaySt.CanUndo.Peek() {
		t.Fatalf("敏感打码写入后应支持 ⌘Z 一键撤销")
	}

	// 修改本地截图美化预设并校验持久化至 settingsSvc。
	overlaySt.SetBeautifyPreset(domain.BeautifyPresetIceMist)
	overlaySt.SetBeautifyPadding(40)
	uiQueue.Drain()
	savedBeautify := app.settingsSvc.BeautifySettings()
	if !savedBeautify.Enabled || savedBeautify.PresetID != domain.BeautifyPresetIceMist || savedBeautify.Padding != 40 {
		t.Fatalf("画布美化设置未持久化至 settingsSvc: %+v", savedBeautify)
	}
	if sessBeautify := overlaySt.Session.BeautifySettings(); sessBeautify.PresetID != domain.BeautifyPresetIceMist {
		t.Fatalf("Session 未同步最新美化预设: %+v", sessBeautify)
	}

	// 执行复制输出：ensureWindowShadowReady 补齐窗口透明阴影抓帧，并叠加美化输出入史。
	overlaySt.Actions.OnCopy(overlaySt.Session)
	uiQueue.Drain()
	if fakeCapturer.CallCount("CaptureWindowImage") == 0 {
		t.Fatalf("窗口阴影模式提交时应调用 CaptureWindowImage")
	}
	items := app.state.Items.Peek()
	if len(items) == 0 || items[0].ContentType != domain.ContentTypeImage {
		t.Fatalf("截图复制后应写入图片历史记录，实际=%+v", items)
	}
	// 带 40px 美化留白后输出尺寸应显著大于原窗口。
	if items[0].ImageWidth <= 420 || items[0].ImageHeight <= 300 {
		t.Fatalf("启用美化后成图尺寸应包含留白边距，实际=%dx%d", items[0].ImageWidth, items[0].ImageHeight)
	}
}

/**
 * TestBatch1ImageViewerTransformAndMultiCollage 验证批次 1 独立看图窗与多选一键拼图全链路：
 * 1. 双击/动作打开看图窗，执行组合翻转与顺时针 90° 旋转并覆盖保存；
 * 2. 多选 2 张历史图片生成拼图缩略预览并执行一键拼图合成入史与持久化拼图偏好。
 */
func TestBatch1ImageViewerTransformAndMultiCollage(t *testing.T) {
	dataDir := t.TempDir()
	fakeBridge := macbridge.NewFakeBridge()
	fakeCapturer := maccapture.NewFakeCapturer()
	fakeCapturer.SetScreenRecordingPermission(true)

	uiQueue := newTestUIQueue()
	overlays := &fakeOverlayFactory{dispatch: uiQueue.Dispatch}
	app, err := newAmberApp(amberAppOptions{
		DataDir:              dataDir,
		Bridge:               fakeBridge,
		Capturer:             fakeCapturer,
		Recognizer:           macvision.NewFakeRecognizer(),
		OverlayWindowFactory: overlays.Factory(),
		UIDispatch:           uiQueue.Dispatch,
		DisablePasteDelay:    true,
	})
	if err != nil {
		t.Fatalf("newAmberApp 失败: %v", err)
	}
	defer app.Close()

	// 先落盘 2 张不同尺寸与颜色的历史图片。
	imgA := makeTestSolidNRGBA(120, 60, color.NRGBA{R: 220, G: 140, B: 40, A: 255})
	imgB := makeTestSolidNRGBA(100, 80, color.NRGBA{R: 60, G: 130, B: 200, A: 255})
	resA, err := app.captureSvc.CommitToClipboard(app.ctx, imgA, domain.Rect{Width: 120, Height: 60}, "1", capture.CommitSaveOptions{Title: "图 A"})
	if err != nil {
		t.Fatalf("写入图 A 失败: %v", err)
	}
	resB, err := app.captureSvc.CommitToClipboard(app.ctx, imgB, domain.Rect{Width: 100, Height: 80}, "1", capture.CommitSaveOptions{Title: "图 B"})
	if err != nil {
		t.Fatalf("写入图 B 失败: %v", err)
	}
	app.reloadAllData()

	// 1. 打开独立无边框看图窗并执行旋转 90° + 水平翻转覆盖保存（120x60 -> 60x120）。
	app.state.Actions.OnOpenImageViewer([]domain.ClipItem{resA.Item, resB.Item}, 0)
	app.mu.Lock()
	viewerSt := app.viewerState
	viewerWin := app.viewerWin
	app.mu.Unlock()
	if viewerSt == nil || viewerWin == nil || !viewerWin.IsVisible() {
		t.Fatalf("独立看图窗未正常创建并显示")
	}

	viewerSt.ToggleFlipH()
	viewerSt.RotateCW()
	viewerSt.SaveTransform(true)

	uiQueue.WaitUntil(t, 2*time.Second, "看图窗变换保存完成并刷新原图尺寸", func() bool {
		updated, getErr := app.store.Clips().GetByID(app.ctx, resA.Item.ID)
		return getErr == nil && updated.ImageWidth == 60 && updated.ImageHeight == 120
	})

	// 2. 多选 2 张历史图片生成拼图缩略预览。
	latestA, err := app.store.Clips().GetByID(app.ctx, resA.Item.ID)
	if err != nil {
		t.Fatalf("读取更新后的图 A 失败: %v", err)
	}
	collageCfg := domain.CollageSettings{
		Mode:          domain.CollageModeHorizontal,
		Spacing:       20,
		Padding:       16,
		Align:         domain.CollageAlignCenter,
		BackgroundHex: "#FAF8F4",
	}
	previewBmp, err := app.state.Actions.OnBuildCollagePreview([]domain.ClipItem{*latestA, resB.Item}, collageCfg)
	if err != nil || previewBmp == nil {
		t.Fatalf("生成拼图缩略预览失败: bmp=%v err=%v", previewBmp, err)
	}

	// 3. 执行多选一键拼图合成并进入二次标注态，验证自动入史、尺寸精确与配置持久化。
	prevCount := len(app.state.Items.Peek())
	app.state.Actions.OnStitchCollage([]domain.ClipItem{*latestA, resB.Item}, domain.CollageRequest{
		Settings:          collageCfg,
		AutoSaveToHistory: true,
	}, true)

	uiQueue.WaitUntil(t, 2*time.Second, "一键拼图合成完成入史并打开二次标注窗", func() bool {
		return len(app.state.Items.Peek()) == prevCount+1 && app.editorWin != nil
	})

	newest := app.state.Items.Peek()[0]
	// 横向拼接: width = 60 + 100 + spacing(20) + padding(16)*2 = 212; height = max(120, 80) + 32 = 152。
	if newest.ImageWidth != 212 || newest.ImageHeight != 152 {
		t.Fatalf("横向拼图合成尺寸不符合预期: got=%dx%d want=212x152", newest.ImageWidth, newest.ImageHeight)
	}
	if !strings.Contains(newest.Title, "拼图") {
		t.Fatalf("拼图历史条目应带拼图标题，实际=%q", newest.Title)
	}
	if savedCollage := app.settingsSvc.CollageSettings(); savedCollage.Mode != domain.CollageModeHorizontal || savedCollage.Spacing != 20 {
		t.Fatalf("拼图偏好未持久化至 settingsSvc: %+v", savedCollage)
	}
}
