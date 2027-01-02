package ui

import (
	"image"
	"image/color"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/capture"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/settings"
	"github.com/nishiki4love/AmberClipper/internal/theme"
)

/**
 * assertStrictReactiveIntegrity 在批次 1 所有新增原生视图测试结尾强制校验：
 * Untracked、StaticEffects 与 OwnedWrites 均为空，杜绝任何响应式信号泄漏。
 */
func assertStrictReactiveIntegrity(t *testing.T, tt *mygoui.Tester) {
	t.Helper()
	assertNoReactiveLeaks(t, tt)
	if ow := tt.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("检测到非预期信号归属写入 OwnedWrites: %v", ow)
	}
}

func makeSampleNRGBA(w, h int, c color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	return img
}

/**
 * TestScrollCaptureViewAndControls 验证滚动长截图实时预览侧边条与底部悬浮控制条的完整状态流转：
 * 待开始 -> 开始滚动 -> 帧数与总高度递增 -> 暂停/继续 -> 帧匹配中断提示 -> 手动滚动降级提示 -> 完成/另存/取消。
 */
func TestScrollCaptureViewAndControls(t *testing.T) {
	var started, paused, resumed, finished, saved, canceled int
	th := mygoui.NewSignal(theme.WarmJadeAmber)
	st := NewScrollCaptureUIState(
		domain.Rect{X: 0, Y: 0, Width: 1200, Height: 800},
		domain.Rect{X: 200, Y: 100, Width: 500, Height: 420},
		th,
		ScrollCaptureActions{
			OnStart: func() {
				started++
			},
			OnPause: func() {
				paused++
			},
			OnResume: func() {
				resumed++
			},
			OnFinishCopy: func() {
				finished++
			},
			OnSavePNG: func() {
				saved++
			},
			OnCancel: func() {
				canceled++
			},
		},
	)

	tt := mygoui.NewTester(ScrollCaptureView(st), 1200, 800)
	defer tt.Close()

	if !tt.HasText("实时预览") || !tt.HasText("开始滚动") {
		t.Fatalf("滚动长截图初始态应显示实时预览与开始滚动按钮，实际 texts=%v", tt.Texts())
	}

	// 验证 Idle 态鼠标框选新滚动区域及 LocalSelectionRect（非响应式 Peek）准确性。
	tt.Drag(mygoui.Point{X: 60, Y: 60}, mygoui.Point{X: 380, Y: 360})
	if localSel := st.LocalSelectionRect(); localSel.X != 60 || localSel.Y != 60 || localSel.Width != 320 || localSel.Height != 300 {
		t.Fatalf("Idle 态拖拽框选应更新选区为 (60,60,320,300)，实际 %+v", localSel)
	}

	if err := tt.Click("开始滚动"); err != nil {
		t.Fatalf("点击「开始滚动」失败: %v", err)
	}
	if started != 1 {
		t.Fatalf("期望 OnStart=1，实际 %d", started)
	}

	// 模拟后台滚动拼接进度回到主线程刷新。
	st.ApplyProgress(domain.ScrollCaptureProgress{
		State:       domain.ScrollCaptureStateAutoRunning,
		FrameCount:  6,
		Width:       1000,
		TotalHeight: 2480,
	})
	st.SetPreviewBitmap(mygoui.NewBitmap(makeSampleNRGBA(80, 160, color.NRGBA{R: 0xC9, G: 0x8A, B: 0x2C, A: 255})))
	tt.Frame()

	if !tt.HasText("2480 px") || !tt.HasText("6 帧") {
		t.Fatalf("侧边预览条应实时显示总高度与帧数，实际 texts=%v", tt.Texts())
	}

	// 暂停 -> 继续。
	if err := tt.Click("暂停滚动"); err != nil {
		t.Fatalf("点击「暂停滚动」失败: %v", err)
	}
	if paused != 1 {
		t.Fatalf("期望 OnPause=1，实际 %d", paused)
	}
	st.ApplyProgress(domain.ScrollCaptureProgress{
		State:       domain.ScrollCaptureStatePaused,
		FrameCount:  6,
		TotalHeight: 2480,
	})
	tt.Frame()
	if err := tt.Click("继续滚动"); err != nil {
		t.Fatalf("点击「继续滚动」失败: %v", err)
	}
	if resumed != 1 {
		t.Fatalf("期望 OnResume=1，实际 %d", resumed)
	}

	// 帧匹配中断提示。
	st.ApplyProgress(domain.ScrollCaptureProgress{
		State:          domain.ScrollCaptureStateGapWarning,
		FrameCount:     7,
		TotalHeight:    2820,
		WarningMessage: "帧匹配中断 · 请缓慢回滚衔接",
	})
	tt.Frame()
	if !tt.HasText("请缓慢回滚衔接") {
		t.Fatalf("帧中断态应提示缓慢回滚衔接，实际 texts=%v", tt.Texts())
	}

	// 无辅助功能权限降级为手动滚动拼接提示。
	st.ApplyProgress(domain.ScrollCaptureProgress{
		State:       domain.ScrollCaptureStateManualRunning,
		FrameCount:  8,
		TotalHeight: 3100,
		ManualMode:  true,
	})
	tt.Frame()
	if !tt.HasText("手动滚动模式") {
		t.Fatalf("降级态应提示手动滚动模式，实际 texts=%v", tt.Texts())
	}

	// 完成态应自动隐藏暂停/继续按钮，仅保留导出与取消动作。
	st.ApplyProgress(domain.ScrollCaptureProgress{
		State:       domain.ScrollCaptureStateCompleted,
		FrameCount:  8,
		TotalHeight: 3100,
	})
	tt.Frame()
	if tt.HasText("暂停滚动") || tt.HasText("继续滚动") {
		t.Fatalf("完成态应隐藏暂停/继续滚动按钮，实际 texts=%v", tt.Texts())
	}

	if err := tt.Click("完成并复制"); err != nil {
		t.Fatalf("点击「完成并复制」失败: %v", err)
	}
	if err := tt.Click("另存为 PNG"); err != nil {
		t.Fatalf("点击「另存为 PNG」失败: %v", err)
	}
	if finished != 1 || saved != 1 {
		t.Fatalf("期望 finished=1 saved=1，实际 %d / %d", finished, saved)
	}

	// Esc 快捷取消。
	tt.Key(0, mygoui.KeyEscape)
	if canceled != 1 {
		t.Fatalf("按 Esc 应触发 OnCancel，实际 %d", canceled)
	}

	assertStrictReactiveIntegrity(t, tt)
}

/**
 * TestImageViewerControlsAndShortcuts 验证独立无边框毛玻璃看图预览窗的全部交互：
 * 放大/缩小/1:1/适配、水平垂直翻转、逆顺时针 90° 旋转、左右切图、保存变换、二次标注/贴图/提字与 Esc 关闭。
 */
func TestImageViewerControlsAndShortcuts(t *testing.T) {
	now := time.Unix(1700000000, 0)
	items := []domain.ClipItem{
		{
			ID:          201,
			ContentType: domain.ContentTypeImage,
			Title:       "首页架构图",
			SourceApp:   "Figma",
			SourceType:  domain.SourceTypeLocalScreenshot,
			ImageWidth:  1200,
			ImageHeight: 800,
			CreatedAt:   now,
		},
		{
			ID:          202,
			ContentType: domain.ContentTypeImage,
			Title:       "暗黑画廊对比",
			SourceApp:   "Safari",
			SourceType:  domain.SourceTypeSystemCopy,
			ImageWidth:  960,
			ImageHeight: 640,
			CreatedAt:   now,
		},
	}

	var annotatedID, pinnedID, ocrID int64
	var savedOverwrite bool
	var savedTransform ImageTransformState
	var saveCount, closeCount int

	th := mygoui.NewSignal(theme.SmokedAmber)
	st := NewImageViewerState(items, 0, th, ImageViewerActions{
		OnAnnotate: func(item domain.ClipItem) { annotatedID = item.ID },
		OnPin:      func(item domain.ClipItem) { pinnedID = item.ID },
		OnOCR:      func(item domain.ClipItem) { ocrID = item.ID },
		OnSaveTransform: func(_ domain.ClipItem, tr ImageTransformState, overwrite bool) {
			saveCount++
			savedTransform = tr
			savedOverwrite = overwrite
		},
		OnClose: func() { closeCount++ },
	})
	st.SetSourceImage(makeSampleNRGBA(60, 40, color.NRGBA{R: 0x3B, G: 0x6E, B: 0x9C, A: 255}))

	tt := mygoui.NewTester(ImageViewerView(st), 860, 620)
	defer tt.Close()

	if !tt.HasText("1/2") || !tt.HasText("适配") {
		t.Fatalf("初始看图窗应显示 1/2 与适配态，实际 texts=%v", tt.Texts())
	}

	// 放大、1:1 与适配切换。
	if err := tt.Click("放大"); err != nil {
		t.Fatalf("点击「放大」失败: %v", err)
	}
	if st.FitMode.Peek() || st.Zoom.Peek() != 1.25 {
		t.Fatalf("放大后应为 125%% 且退出适配态，实际 fit=%v zoom=%.2f", st.FitMode.Peek(), st.Zoom.Peek())
	}
	if err := tt.Click("1:1"); err != nil {
		t.Fatalf("点击「1:1」失败: %v", err)
	}
	if st.Zoom.Peek() != 1.0 || st.FitMode.Peek() {
		t.Fatalf("1:1 后应为 100%% 非适配态")
	}
	if err := tt.Click("适配窗口"); err != nil {
		t.Fatalf("点击「适配窗口」失败: %v", err)
	}
	if !st.FitMode.Peek() {
		t.Fatalf("点击适配窗口后 FitMode 应为 true")
	}

	// 水平翻转、垂直翻转与旋转 90°。
	if err := tt.Click("水平翻转"); err != nil {
		t.Fatalf("点击「水平翻转」失败: %v", err)
	}
	if err := tt.Click("顺时针旋转"); err != nil {
		t.Fatalf("点击「顺时针旋转」失败: %v", err)
	}
	tr := st.Transform.Peek()
	if !tr.FlipH || tr.RotationDeg != 90 {
		t.Fatalf("变换状态不符合预期: %+v", tr)
	}
	// 旋转 90° 后 60x40 预览位图应变为 40x60。
	if bmp := st.DisplayBitmap.Peek(); bmp == nil {
		t.Fatalf("旋转 90° 后显示位图不能为空")
	} else if bw, bh := bmp.Size(); bw != 40 || bh != 60 {
		t.Fatalf("旋转 90° 后显示位图宽高应互换为 40x60，实际为 %dx%d", bw, bh)
	}

	if err := tt.Click("覆盖保存"); err != nil {
		t.Fatalf("点击「覆盖保存」失败: %v", err)
	}
	if saveCount != 1 || !savedOverwrite || savedTransform.RotationDeg != 90 || !savedTransform.FlipH {
		t.Fatalf("覆盖保存回调参数异常: count=%d overwrite=%v tr=%+v", saveCount, savedOverwrite, savedTransform)
	}

	// 校验 +、⌘+、⌘-、⌘0、⌘1 快捷键完整映射。
	tt.Key(mygoui.Shift, mygoui.KeyEqual)
	if st.Zoom.Peek() != 1.25 {
		t.Fatalf("按 + 应放大至 1.25，实际 %.2f", st.Zoom.Peek())
	}
	tt.Key(mygoui.Cmd|mygoui.Shift, mygoui.KeyEqual)
	if st.Zoom.Peek() != 1.50 {
		t.Fatalf("按 ⌘+ 应放大至 1.50，实际 %.2f", st.Zoom.Peek())
	}
	tt.Key(mygoui.Cmd, mygoui.KeyMinus)
	if st.Zoom.Peek() != 1.25 {
		t.Fatalf("按 ⌘- 应缩小至 1.25，实际 %.2f", st.Zoom.Peek())
	}
	tt.Key(mygoui.Cmd, mygoui.Key1)
	if st.FitMode.Peek() || st.Zoom.Peek() != 1.0 {
		t.Fatalf("按 ⌘1 应切为 1:1 原始倍率")
	}
	tt.Key(mygoui.Cmd, mygoui.Key0)
	if !st.FitMode.Peek() {
		t.Fatalf("按 ⌘0 应切为适配窗口")
	}

	// 左右切图（键盘与按钮），且切至无文件新图时立即清空旧像素不残留上一张图片。
	tt.Key(0, mygoui.KeyRight)
	if st.CurrentIndex.Peek() != 1 || !tt.HasText("2/2") {
		t.Fatalf("按右方向键应切至第 2 张图，实际 index=%d texts=%v", st.CurrentIndex.Peek(), tt.Texts())
	}
	if st.SourceImage.Peek() != nil || st.DisplayBitmap.Peek() != nil {
		t.Fatalf("切至无有效路径的新图时必须清空上一张图片像素缓存")
	}
	if err := tt.Click("上一张"); err != nil {
		t.Fatalf("点击「上一张」失败: %v", err)
	}
	if st.CurrentIndex.Peek() != 0 {
		t.Fatalf("点击上一张后应回到索引 0")
	}

	// 顶栏二次标注、贴图、提字与 Esc 关闭。
	if err := tt.Click("二次标注"); err != nil {
		t.Fatalf("点击「二次标注」失败: %v", err)
	}
	if err := tt.Click("贴图"); err != nil {
		t.Fatalf("点击「贴图」失败: %v", err)
	}
	if err := tt.Click("提字"); err != nil {
		t.Fatalf("点击「提字」失败: %v", err)
	}
	if annotatedID != 201 || pinnedID != 201 || ocrID != 201 {
		t.Fatalf("二次加工回调 ID 异常: annotate=%d pin=%d ocr=%d", annotatedID, pinnedID, ocrID)
	}

	tt.Key(0, mygoui.KeyEscape)
	if closeCount != 1 {
		t.Fatalf("按 Esc 应关闭看图窗，实际 closeCount=%d", closeCount)
	}

	assertStrictReactiveIntegrity(t, tt)
}

/**
 * TestPanelMultiSelectAndCollageFlow 验证主面板 ⌘ 多选、⇧ 连选、批量操作条、
 * 多选图片拼图配置浮层（纵向/横向/宫格、间距、对齐、合成并复制/进入标注）与 Esc 逐层退出。
 */
func TestPanelMultiSelectAndCollageFlow(t *testing.T) {
	now := time.Unix(1700000000, 0)
	svc := settings.NewService(settings.NewMemoryRepository(nil))
	var stitchedReq domain.CollageRequest
	var stitchedCount int
	var stitchedOpenEditor bool

	state := NewPanelState(svc, Actions{
		OnStitchCollage: func(items []domain.ClipItem, req domain.CollageRequest, openEditor bool) {
			stitchedCount = len(items)
			stitchedReq = req
			stitchedOpenEditor = openEditor
		},
	})
	state.SetItems([]domain.ClipItem{
		{
			ID:                301,
			ContentType:       domain.ContentTypeImage,
			Title:             "截图一",
			SourceType:        domain.SourceTypeLocalScreenshot,
			MediaOriginalPath: "/tmp/a.png",
			ImageWidth:        800,
			ImageHeight:       500,
			CreatedAt:         now,
		},
		{
			ID:                302,
			ContentType:       domain.ContentTypeImage,
			Title:             "截图二",
			SourceType:        domain.SourceTypeLocalScreenshot,
			MediaOriginalPath: "/tmp/b.png",
			ImageWidth:        800,
			ImageHeight:       500,
			CreatedAt:         now,
		},
		{
			ID:          303,
			ContentType: domain.ContentTypeText,
			Title:       "说明文本",
			ContentText: "测试批量操作",
			SourceApp:   "Notes",
			CreatedAt:   now,
		},
	}, 3)

	tt := mygoui.NewTester(PanelView(state), 980, 720)
	defer tt.Close()

	// 模拟 ⌘ 点击卡片二与卡片一形成双图多选，批量条与「拼图」按钮应出现。
	state.HandleCardSelect(0, false, false)
	state.HandleCardSelect(1, true, false)
	tt.Frame()

	if !tt.HasText("已选 2 项") || !tt.HasText("拼图") {
		t.Fatalf("多选 2 张图片后应展开批量操作条与拼图按钮，实际 texts=%v", tt.Texts())
	}

	// 打开拼图配置浮层并切换为横向对比、24px 间距、起始对齐。
	if err := tt.Click("拼图"); err != nil {
		t.Fatalf("点击「拼图」失败: %v", err)
	}
	if !state.CollageOpen.Peek() || !tt.HasText("多选图片拼图") {
		t.Fatalf("点击拼图应打开拼图配置浮层")
	}
	if err := tt.Click("横向对比"); err != nil {
		t.Fatalf("切换横向对比失败: %v", err)
	}
	if err := tt.Click("24 px"); err != nil {
		t.Fatalf("切换 24 px 间距失败: %v", err)
	}
	if err := tt.Click("起始对齐"); err != nil {
		t.Fatalf("切换起始对齐失败: %v", err)
	}

	// Esc 应先关闭拼图浮层，保留多选；再次 Esc 清空多选。
	tt.Key(0, mygoui.KeyEscape)
	if state.CollageOpen.Peek() {
		t.Fatalf("首次按 Esc 应关闭拼图配置浮层")
	}
	if len(state.MultiSelected.Peek()) != 2 {
		t.Fatalf("关闭拼图浮层后多选状态应先保留，实际 len=%d", len(state.MultiSelected.Peek()))
	}

	// 重新打开并触发「合成并复制」。
	if err := tt.Click("拼图"); err != nil {
		t.Fatalf("重新点击「拼图」失败: %v", err)
	}
	if err := tt.Click("合成并复制"); err != nil {
		t.Fatalf("点击「合成并复制」失败: %v", err)
	}
	if stitchedCount != 2 || stitchedOpenEditor {
		t.Fatalf("拼图回调计数或模式异常: count=%d openEditor=%v", stitchedCount, stitchedOpenEditor)
	}
	if stitchedReq.Settings.Mode != domain.CollageModeHorizontal ||
		stitchedReq.Settings.Spacing != 24 ||
		stitchedReq.Settings.Align != domain.CollageAlignStart {
		t.Fatalf("拼图回调配置未同步: %+v", stitchedReq.Settings)
	}
	if len(state.MultiSelected.Peek()) != 0 {
		t.Fatalf("拼图完成后应自动清空多选状态")
	}

	// 校验 ⇧ 区间连选（索引 0 到 2 共 3 项）后按 Esc 清空。
	state.HandleCardSelect(0, false, false)
	state.HandleCardSelect(2, false, true)
	tt.Frame()
	if len(state.MultiSelected.Peek()) != 3 {
		t.Fatalf("⇧ 区间连选应选中 3 项，实际 %d", len(state.MultiSelected.Peek()))
	}
	tt.Key(0, mygoui.KeyEscape)
	if len(state.MultiSelected.Peek()) != 0 {
		t.Fatalf("按 Esc 应清空多选状态")
	}

	assertStrictReactiveIntegrity(t, tt)
}

/**
 * TestCaptureOverlayWindowShadowAutoRedactAndBeautify 验证画布波次 1B 新增交互：
 * 悬停窗口吸附空格切换窗口阴影、工具栏敏感打码回调、截图美化 4 预设与留白/圆角/投影调节。
 */
func TestCaptureOverlayWindowShadowAutoRedactAndBeautify(t *testing.T) {
	sess := makeTestCaptureSession()
	// 移动悬停命中预设 Editor 窗口以展示窗口阴影切换胶囊提示。
	sess.HoverAt(240, 180)

	var toggledModes []domain.WindowCaptureMode
	var redactCalls int
	var switchScrollCalls int
	var lastBeautify domain.BeautifySettings

	th := mygoui.NewSignal(theme.WarmJadeAmber)
	st := NewCaptureOverlayState(sess, th, CaptureModeRegionOverlay, CaptureOverlayActions{
		OnToggleWindowShadow: func(_ *capture.Session, mode domain.WindowCaptureMode) {
			toggledModes = append(toggledModes, mode)
		},
		OnAutoRedact: func(_ *capture.Session) {
			redactCalls++
		},
		OnBeautifyChange: func(cfg domain.BeautifySettings) {
			lastBeautify = cfg
		},
		OnSwitchToScrollCapture: func(_ *capture.Session) {
			switchScrollCalls++
		},
	})

	tt := mygoui.NewTester(CaptureOverlayView(st), 1000, 700)
	defer tt.Close()

	if !tt.HasText("矩形裁切") || !tt.HasText("空格切换") {
		t.Fatalf("窗口悬停吸附态应展示窗口阴影切换胶囊提示，实际 texts=%v", tt.Texts())
	}

	// 按空格切换至窗口透明阴影模式。
	tt.Key(0, mygoui.KeySpace)
	if st.WindowCaptureMode.Peek() != domain.WindowCaptureModeWindowShadow {
		t.Fatalf("按空格后应切为窗口透明阴影模式，实际=%s", st.WindowCaptureMode.Peek())
	}
	if len(toggledModes) != 1 || toggledModes[0] != domain.WindowCaptureModeWindowShadow {
		t.Fatalf("OnToggleWindowShadow 回调异常: %+v", toggledModes)
	}

	// 确认选区进入编辑态，验证「敏感打码」与「截图美化」工具栏控件。
	sess.SetSelection(domain.Rect{X: 120, Y: 80, Width: 560, Height: 420})
	st.SyncFromSession()
	tt.Frame()

	if err := tt.Click("敏感打码"); err != nil {
		t.Fatalf("点击「敏感打码」失败: %v", err)
	}
	if redactCalls != 1 || !st.AutoRedacting.Peek() {
		t.Fatalf("点击敏感打码后应触发回调并进入执行态: calls=%d active=%v", redactCalls, st.AutoRedacting.Peek())
	}
	st.SetAutoRedactDone(3, "")
	tt.Frame()
	if st.AutoRedacting.Peek() || !tt.HasText("已打码 3 处敏感信息") {
		t.Fatalf("敏感打码完成后应展示提示，实际 texts=%v", tt.Texts())
	}

	if err := tt.Click("截图美化"); err != nil {
		t.Fatalf("点击「截图美化」开关失败: %v", err)
	}
	if !st.BeautifySettings.Peek().Enabled || !tt.HasText("冰雾浅蓝") {
		t.Fatalf("开启截图美化后应展开二级美化属性条，实际 texts=%v", tt.Texts())
	}

	// 验证画布实时美化预览像素随预设切换即时生效（在选区左上留白区域采样像素对比预设起点色）。
	if err := tt.Click("画布美化-烟熏岩灰"); err != nil {
		t.Fatalf("切换画布美化预设「烟熏岩灰」失败: %v", err)
	}
	darkImg := tt.Image()
	darkPx := darkImg.RGBAAt(130, 90)
	if darkPx.R > 80 || darkPx.G > 80 || darkPx.B > 90 {
		t.Fatalf("烟熏岩灰实时预览留白区应呈现暗岩灰色，实际 RGB=(%d,%d,%d)", darkPx.R, darkPx.G, darkPx.B)
	}

	if err := tt.Click("画布美化-冰雾浅蓝"); err != nil {
		t.Fatalf("切换画布美化预设「冰雾浅蓝」失败: %v", err)
	}
	iceImg := tt.Image()
	icePx := iceImg.RGBAAt(130, 90)
	if icePx.R < 180 || icePx.G < 200 || icePx.B < 220 {
		t.Fatalf("冰雾浅蓝实时预览留白区应呈现浅冰蓝色，实际 RGB=(%d,%d,%d)", icePx.R, icePx.G, icePx.B)
	}

	if err := tt.Click("留白 48"); err != nil {
		t.Fatalf("切换美化留白 48 失败: %v", err)
	}
	if err := tt.Click("圆角 16"); err != nil {
		t.Fatalf("切换美化圆角 16 失败: %v", err)
	}
	if err := tt.Click("自然投影"); err != nil {
		t.Fatalf("切换美化自然投影失败: %v", err)
	}

	if lastBeautify.PresetID != domain.BeautifyPresetIceMist ||
		lastBeautify.Padding != 48 ||
		lastBeautify.CornerRadius != 16 ||
		lastBeautify.ShadowEnabled {
		t.Fatalf("画布美化最终配置异常: %+v", lastBeautify)
	}

	// 验证区域截图工具栏「长截图」转入按钮触发 OnSwitchToScrollCapture 回调。
	if err := tt.Click("长截图"); err != nil {
		t.Fatalf("点击区域截图工具栏「长截图」失败: %v", err)
	}
	if switchScrollCalls != 1 {
		t.Fatalf("期望 OnSwitchToScrollCapture=1，实际 %d", switchScrollCalls)
	}

	assertStrictReactiveIntegrity(t, tt)
}

/**
 * TestSettingsCaptureTabBatch1Preferences 验证偏好设置「截图与保存」分页新增的
 * 默认窗口透明阴影捕获开关与本地截图美化默认偏好持久化交互。
 */
func TestSettingsCaptureTabBatch1Preferences(t *testing.T) {
	svc := settings.NewService(settings.NewMemoryRepository(nil))
	state := NewPanelState(svc, Actions{})

	tt := mygoui.NewTester(PreferencesView(state), 860, 1060)
	defer tt.Close()

	if err := tt.Click("截图与保存"); err != nil {
		t.Fatalf("切至「截图与保存」分页失败: %v", err)
	}

	if err := tt.Click("默认窗口透明阴影捕获"); err != nil {
		t.Fatalf("切换默认窗口透明阴影捕获失败: %v", err)
	}
	if !svc.Current().DefaultWindowShadowCapture {
		t.Fatalf("期望 DefaultWindowShadowCapture=true")
	}

	if err := tt.Click("默认开启截图美化"); err != nil {
		t.Fatalf("切换默认开启截图美化失败: %v", err)
	}
	if err := tt.Click("美化预设-烟熏岩灰"); err != nil {
		t.Fatalf("选择美化预设「烟熏岩灰」失败: %v", err)
	}
	if err := tt.Click("内边距 48"); err != nil {
		t.Fatalf("选择内边距 48 失败: %v", err)
	}
	if err := tt.Click("圆角 16"); err != nil {
		t.Fatalf("选择圆角 16 失败: %v", err)
	}

	got := svc.Current().Beautify
	if !got.Enabled || got.PresetID != domain.BeautifyPresetSmokedSlate || got.Padding != 48 || got.CornerRadius != 16 {
		t.Fatalf("偏好设置美化配置未正确持久化: %+v", got)
	}

	assertStrictReactiveIntegrity(t, tt)
}
