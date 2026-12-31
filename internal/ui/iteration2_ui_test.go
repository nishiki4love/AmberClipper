package ui

import (
	"image"
	"image/color"
	"strings"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/capture"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/ocr"
	"github.com/nishiki4love/AmberClipper/internal/settings"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/modules/maccapture"
)

/**
 * makeTestCaptureSession 构造带确定性像素渐变与测试窗口的交互式截图会话，供遮罩与二次标注测试使用。
 */
func makeTestCaptureSession() *capture.Session {
	const (
		logicalW = 1000.0
		logicalH = 700.0
		scale    = 2.0
		pixelW   = int(logicalW * scale)
		pixelH   = int(logicalH * scale)
	)
	frame := image.NewNRGBA(image.Rect(0, 0, pixelW, pixelH))
	for y := 0; y < pixelH; y++ {
		for x := 0; x < pixelW; x++ {
			frame.SetNRGBA(x, y, color.NRGBA{
				R: uint8((x * 255) / pixelW),
				G: uint8((y * 255) / pixelH),
				B: 168,
				A: 255,
			})
		}
	}
	// 在中心区域填充固定暖琥珀测试块，便于取色断言。
	for y := 600; y < 800; y++ {
		for x := 800; x < 1000; x++ {
			frame.SetNRGBA(x, y, color.NRGBA{R: 0xC9, G: 0x8A, B: 0x2C, A: 0xFF})
		}
	}

	disp := maccapture.DisplayInfo{
		DisplayID:     "disp-main",
		LogicalBounds: maccapture.ScreenRect{X: 0, Y: 0, Width: logicalW, Height: logicalH},
		PixelWidth:    pixelW,
		PixelHeight:   pixelH,
		ScaleFactor:   scale,
		IsPrimary:     true,
	}
	windows := []maccapture.WindowInfo{
		{
			WindowID:  1,
			DisplayID: "disp-main",
			Title:     "Editor",
			Bounds:    maccapture.ScreenRect{X: 120, Y: 80, Width: 560, Height: 420},
			ZOrder:    0,
		},
	}
	return capture.NewSession(disp, frame, windows, nil)
}

/**
 * TestSettingsCaptureTabAndAboutDataDir 验证「截图与保存」分页全部开关与格式切换、
 * 「快捷键与关于」分页中的画布单键速查和打开本地数据目录回调，以及屏幕录制权限请求与重新检测交互。
 */
func TestSettingsCaptureTabAndAboutDataDir(t *testing.T) {
	svc := settings.NewService(settings.NewMemoryRepository(nil))
	chooseDirCalled := false
	openDataDirCalled := false
	requestScreenCalled := false
	checkScreenCalled := false
	screenGranted := false

	state := NewPanelState(svc, Actions{
		OnChooseScreenshotSaveDir: func() {
			chooseDirCalled = true
		},
		OnOpenDataDir: func() {
			openDataDirCalled = true
		},
		OnRequestScreenRecording: func() bool {
			requestScreenCalled = true
			return screenGranted
		},
		OnCheckScreenRecording: func() bool {
			checkScreenCalled = true
			return screenGranted
		},
	})

	tt := mygoui.NewTester(PreferencesView(state), 860, 680)
	defer tt.Close()

	// 1. 切换至「截图与保存」分页并逐项验证开关、格式、保存方式与目录选择回调。
	if err := tt.Click("截图与保存"); err != nil {
		t.Fatalf("切换到「截图与保存」分页失败: %v", err)
	}
	if !tt.HasText("默认关闭以防误跳转") {
		t.Fatalf("二维码自动打开开关应明确提示默认关闭以防误跳转")
	}

	if err := tt.Click("复制截图后自动保存"); err != nil {
		t.Fatalf("切换「复制截图后自动保存」失败: %v", err)
	}
	if !svc.Current().AutoSaveScreenshot {
		t.Fatalf("期望 AutoSaveScreenshot=true")
	}

	if err := tt.Click(".jpg"); err != nil {
		t.Fatalf("切换默认保存格式 .jpg 失败: %v", err)
	}
	if svc.Current().ScreenshotFormat != domain.ImageFormatJPG {
		t.Fatalf("期望 ScreenshotFormat=jpg，实际=%s", svc.Current().ScreenshotFormat)
	}
	if err := tt.Click(".png"); err != nil {
		t.Fatalf("切回默认保存格式 .png 失败: %v", err)
	}
	if svc.Current().ScreenshotFormat != domain.ImageFormatPNG {
		t.Fatalf("期望 ScreenshotFormat=png，实际=%s", svc.Current().ScreenshotFormat)
	}

	if err := tt.Click("选择目录"); err != nil {
		t.Fatalf("点击「选择目录」按钮失败: %v", err)
	}
	if !chooseDirCalled {
		t.Fatalf("点击「选择目录」应触发 Actions.OnChooseScreenshotSaveDir")
	}

	if err := tt.Click("固定目录"); err != nil {
		t.Fatalf("切换手动保存方式「固定目录」失败: %v", err)
	}
	if svc.Current().ManualSaveMode != domain.ManualSaveFixedDir {
		t.Fatalf("期望 ManualSaveMode=fixed_dir，实际=%s", svc.Current().ManualSaveMode)
	}
	if err := tt.Click("每次询问"); err != nil {
		t.Fatalf("切回手动保存方式「每次询问」失败: %v", err)
	}
	if svc.Current().ManualSaveMode != domain.ManualSaveAskEachTime {
		t.Fatalf("期望 ManualSaveMode=ask_each_time，实际=%s", svc.Current().ManualSaveMode)
	}

	if err := tt.Click("截图时自动隐藏主面板"); err != nil {
		t.Fatalf("切换「截图时自动隐藏主面板」失败: %v", err)
	}
	if svc.Current().HidePanelOnCapture {
		t.Fatalf("点击后期望 HidePanelOnCapture=false")
	}

	if err := tt.Click("桌面贴图跨全屏空间显示"); err != nil {
		t.Fatalf("切换「桌面贴图跨全屏空间显示」失败: %v", err)
	}
	if svc.Current().PinAcrossSpaces {
		t.Fatalf("点击后期望 PinAcrossSpaces=false")
	}

	if err := tt.Click("二维码识别后自动打开链接"); err != nil {
		t.Fatalf("切换「二维码识别后自动打开链接」失败: %v", err)
	}
	if !svc.Current().QRCodeAutoOpenURL {
		t.Fatalf("点击后期望 QRCodeAutoOpenURL=true")
	}

	// 2. 切换至「快捷键与关于」分页，验证截图画布单键速查、离线标识与打开数据目录按钮。
	if err := tt.Click("快捷键与关于"); err != nil {
		t.Fatalf("切换到「快捷键与关于」分页失败: %v", err)
	}
	for _, expected := range []string{
		"截图画布单键速查",
		"马赛克/模糊",
		"切换 HEX/RGB",
		"撤销重做",
		"AmberClipper v0.1.0" + theme.MetaSeparator + "纯本地离线" + theme.MetaSeparator + "零遥测",
	} {
		if !tt.HasText(expected) {
			t.Fatalf("快捷键与关于页缺少期望文案 %q", expected)
		}
	}
	// 滚动右侧偏好设置视图至底部「系统权限与关于」区域后再点击「打开本地数据目录」。
	tt.Scroll(mygoui.Point{X: 500, Y: 400}, 0, 400)
	if err := tt.Click("打开本地数据目录"); err != nil {
		t.Fatalf("点击「打开本地数据目录」失败: %v", err)
	}
	if !openDataDirCalled {
		t.Fatalf("点击「打开本地数据目录」应触发 Actions.OnOpenDataDir")
	}

	assertNoReactiveLeaks(t, tt)

	// 3. 验证屏幕录制权限引导的「请求屏幕录制权限」与「重新检测权限」按钮交互。
	state.ShowPermissionGuide(PermissionGuideScreenRecording)
	ttGuide := mygoui.NewTester(PanelView(state), 960, 680)
	defer ttGuide.Close()

	if err := ttGuide.Click("请求屏幕录制权限"); err != nil {
		t.Fatalf("点击「请求屏幕录制权限」失败: %v", err)
	}
	if !requestScreenCalled || state.PermissionGuideKind.Peek() != PermissionGuideScreenRecording {
		t.Fatalf("未授权时点击请求权限应触发回调并保留引导层")
	}

	if err := ttGuide.Click("重新检测权限"); err != nil {
		t.Fatalf("点击「重新检测权限」失败: %v", err)
	}
	if !checkScreenCalled || state.PermissionGuideKind.Peek() != PermissionGuideScreenRecording {
		t.Fatalf("未授权时重新检测权限不应提前关闭引导")
	}

	screenGranted = true
	if err := ttGuide.Click("重新检测权限"); err != nil {
		t.Fatalf("授权后点击「重新检测权限」失败: %v", err)
	}
	if state.PermissionGuideKind.Peek() != PermissionGuideNone {
		t.Fatalf("检测到已授权屏幕录制权限后应自动关闭引导")
	}

	assertNoReactiveLeaks(t, ttGuide)
}

/**
 * TestOCRWindowModalStatesAndQRCodes 验证 OCR 与二维码无边框结果浮窗的加载态、错误态、
 * 编辑后复制、存为纯文本卡片、多二维码分类统计与安全 URL 链接校验以及 Esc 关闭。
 */
func TestOCRWindowModalStatesAndQRCodes(t *testing.T) {
	th := mygoui.NewSignal(theme.WarmJadeAmber)
	var copiedTexts []string
	var savedCards []string
	var openedURLs []string
	closeCount := 0

	st := NewOCRWindowState(th, OCRWindowActions{
		OnCopyText: func(text string) {
			copiedTexts = append(copiedTexts, text)
		},
		OnSaveAsTextCard: func(text string) {
			savedCards = append(savedCards, text)
		},
		OnOpenURL: func(rawURL string) {
			openedURLs = append(openedURLs, rawURL)
		},
		OnClose: func() {
			closeCount++
		},
	})

	tt := mygoui.NewTester(OCRWindowView(st), 680, 620)
	defer tt.Close()

	// 1. 加载态验证。
	st.SetLoading(true)
	tt.Frame()
	if !tt.HasText("正在本地识别") || !tt.HasText("绝不上传任何画面数据") {
		t.Fatalf("加载态应展示离线识别进度提示")
	}

	// 2. 错误态验证。
	st.SetError("图像解码失败")
	tt.Frame()
	if !tt.HasText("图像解码失败") {
		t.Fatalf("错误态应展示结构化错误信息")
	}

	// 3. 写入完整识别结果（含合法 https 链接二维码、纯文本二维码及非法 javascript 协议二维码）。
	const validURL = "https://amberclipper.local/docs"
	const plainQR = "WIFI:T:WPA;S:Studio;P:secret;;"
	const unsafeQR = "javascript:alert(1)"

	st.SetAnalysis(ocr.AnalysisResult{
		OCR: domain.OCRResult{
			FullText: "AmberClipper 离线文字识别第一行\n第二行表格内容",
			Engine:   "apple_vision",
			Duration: 128 * time.Millisecond,
		},
		QRCodes: []domain.QRCodeItem{
			{Payload: validURL, IsURL: true},
			{Payload: plainQR, IsURL: false},
			{Payload: unsafeQR, IsURL: true}, // 模拟异常标记，UI 层二次防护禁止展示打开链接。
		},
	})
	tt.Frame()

	if !tt.HasText("Apple Vision") || !tt.HasText("128 ms") {
		t.Fatalf("头部应展示 Apple Vision 与耗时元信息")
	}
	wantSummary := "二维码 3" + theme.MetaSeparator + "链接 1" + theme.MetaSeparator + "文本 2"
	if !tt.HasText(wantSummary) {
		t.Fatalf("二维码统计行应以中点分隔展示 %q，当前文本: %v", wantSummary, tt.Texts())
	}

	// 4. 编辑识别文本后复制与存为纯文本卡片。
	const edited = "已校对的离线 OCR 文本内容"
	st.EditableText.Set(edited)
	tt.Frame()
	if !tt.HasText("恢复原文") {
		t.Fatalf("修改文本后应出现「恢复原文」轻按钮")
	}

	if err := tt.Click("复制全文"); err != nil {
		t.Fatalf("点击「复制全文」失败: %v", err)
	}
	if err := tt.Click("存为纯文本卡片"); err != nil {
		t.Fatalf("点击「存为纯文本卡片」失败: %v", err)
	}
	if len(copiedTexts) != 1 || copiedTexts[0] != edited {
		t.Fatalf("期望复制编辑后的文本 %q，实际=%v", edited, copiedTexts)
	}
	if len(savedCards) != 1 || savedCards[0] != edited {
		t.Fatalf("期望存为纯文本卡片 %q，实际=%v", edited, savedCards)
	}

	// 5. 多二维码动作校验：仅合法 https 链接展示并触发「打开链接」。
	if err := tt.Click("复制二维码-" + plainQR); err != nil {
		t.Fatalf("点击纯文本二维码复制失败: %v", err)
	}
	if len(copiedTexts) != 2 || copiedTexts[1] != plainQR {
		t.Fatalf("二维码复制回调内容异常: %v", copiedTexts)
	}

	if err := tt.Click("打开链接-" + validURL); err != nil {
		t.Fatalf("点击合法链接二维码「打开链接」失败: %v", err)
	}
	if len(openedURLs) != 1 || openedURLs[0] != validURL {
		t.Fatalf("期望打开合法链接 %q，实际=%v", validURL, openedURLs)
	}
	if _, ok := tt.Find("打开链接-" + plainQR); ok {
		t.Fatalf("纯文本二维码不应展示「打开链接」按钮")
	}
	if _, ok := tt.Find("打开链接-" + unsafeQR); ok {
		t.Fatalf("非 http/https 危险协议二维码严禁展示「打开链接」按钮")
	}

	// 6. 按 Esc 关闭浮窗。
	tt.Key(0, mygoui.KeyEscape)
	if closeCount != 1 {
		t.Fatalf("按 Esc 应触发 OnClose，实际 closeCount=%d", closeCount)
	}

	assertNoReactiveLeaks(t, tt)
}

/**
 * TestCaptureOverlayToolsShortcutsAndModes 验证截图标注遮罩视图（单键 1~9、绘制/撤销/重做/删除、
 * 马赛克与高斯模糊切换、方向键 1px 微调、Shift 切换 HEX/RGB、Q 取色、R 贴图、S 保存、Enter/⌘C 复制、Esc 取消）、
 * 二次标注模式覆盖/另存回调以及延时截图倒计时胶囊。
 */
func TestCaptureOverlayToolsShortcutsAndModes(t *testing.T) {
	sess := makeTestCaptureSession()
	th := mygoui.NewSignal(theme.WarmJadeAmber)

	var (
		copyCount   int
		saveCount   int
		pinCount    int
		ocrCount    int
		cancelCount int
		pickedColor string
		pickedExit  bool
	)

	st := NewCaptureOverlayState(sess, th, CaptureModeRegionOverlay, CaptureOverlayActions{
		OnCopy:   func(_ *capture.Session) { copyCount++ },
		OnSave:   func(_ *capture.Session) { saveCount++ },
		OnPin:    func(_ *capture.Session) { pinCount++ },
		OnOCR:    func(_ *capture.Session) { ocrCount++ },
		OnCancel: func(_ *capture.Session) { cancelCount++ },
		OnPickColor: func(_ *capture.Session, sample capture.MagnifierSample, exitAfter bool) {
			pickedColor = sample.Formatted
			pickedExit = exitAfter
		},
	})

	tt := mygoui.NewTester(CaptureOverlayView(st), 1000, 700)
	defer tt.Close()

	// 1. 悬停触发窗口吸附并拖拽框选进入编辑态。
	tt.MoveTo(mygoui.Point{X: 220, Y: 180})
	if _, ok := sess.HoveredWindow(); !ok {
		t.Fatalf("悬停窗口区域应命中窗口吸附")
	}
	tt.Drag(mygoui.Point{X: 160, Y: 120}, mygoui.Point{X: 620, Y: 440})
	if st.Phase.Peek() != capture.PhaseEditing || !st.HasSelection.Peek() {
		t.Fatalf("框选释放后应进入编辑态，phase=%s hasSel=%v", st.Phase.Peek(), st.HasSelection.Peek())
	}

	// 2. 验证单键 1 至 9 依次切换全部 9 类标注工具。
	toolTests := []struct {
		key  mygoui.Key
		want capture.ToolType
	}{
		{mygoui.Key1, capture.ToolRect},
		{mygoui.Key2, capture.ToolEllipse},
		{mygoui.Key3, capture.ToolArrow},
		{mygoui.Key4, capture.ToolBrush},
		{mygoui.Key5, capture.ToolMosaic},
		{mygoui.Key6, capture.ToolText},
		{mygoui.Key7, capture.ToolHighlight},
		{mygoui.Key8, capture.ToolStep},
		{mygoui.Key9, capture.ToolEyedropper},
	}
	for _, tc := range toolTests {
		tt.Key(0, tc.key)
		if got := st.ActiveTool.Peek(); got != tc.want {
			t.Fatalf("单键切换工具失败，期望 %s，实际 %s", tc.want, got)
		}
	}

	// 3. 验证马赛克与高斯模糊切换及绘制、撤销/重做、删除选中标注。
	tt.Key(0, mygoui.Key5)
	if err := tt.Click("高斯模糊"); err != nil {
		t.Fatalf("点击二级属性条「高斯模糊」失败: %v", err)
	}
	if st.MosaicMode.Peek() != capture.MosaicGaussianBlur {
		t.Fatalf("期望 MosaicMode=gaussian_blur，实际=%s", st.MosaicMode.Peek())
	}
	tt.Drag(mygoui.Point{X: 220, Y: 180}, mygoui.Point{X: 340, Y: 260})
	if len(sess.Canvas().Annotations()) != 1 || sess.Canvas().Annotations()[0].MosaicMode != capture.MosaicGaussianBlur {
		t.Fatalf("拖拽后应新增高斯模糊标注，实际=%+v", sess.Canvas().Annotations())
	}

	// 切换序号工具（8）并点击放置步骤圆章，再测试 ⌘Z 撤销与 ⌘⇧Z 重做及 Delete 删除。
	tt.Key(0, mygoui.Key8)
	tt.ClickAt(mygoui.Point{X: 400, Y: 220})
	if len(sess.Canvas().Annotations()) != 2 {
		t.Fatalf("点击放置步骤圆章后应有 2 条标注，实际=%d", len(sess.Canvas().Annotations()))
	}

	tt.Key(mygoui.Cmd, mygoui.KeyZ)
	if len(sess.Canvas().Annotations()) != 1 || !st.CanRedo.Peek() {
		t.Fatalf("⌘Z 撤销后应剩余 1 条标注且可重做")
	}
	tt.Key(mygoui.Cmd|mygoui.Shift, mygoui.KeyZ)
	if len(sess.Canvas().Annotations()) != 2 {
		t.Fatalf("⌘⇧Z 重做后应恢复 2 条标注")
	}
	tt.Key(0, mygoui.KeyDelete)
	if len(sess.Canvas().Annotations()) != 1 {
		t.Fatalf("Delete 应删除当前选中标注，实际剩余=%d", len(sess.Canvas().Annotations()))
	}

	// 4. 方向键 1px 微调选区位置。
	beforeSel, _ := sess.Selection()
	tt.Key(0, mygoui.KeyRight)
	tt.Key(0, mygoui.KeyDown)
	afterSel, _ := sess.Selection()
	if afterSel.X != beforeSel.X+1 || afterSel.Y != beforeSel.Y+1 {
		t.Fatalf("方向键 1px 微调失败: before=%+v after=%+v", beforeSel, afterSel)
	}

	// 5. Shift 切换放大镜 HEX / RGB 格式并按 Q 执行取色。
	tt.MoveTo(mygoui.Point{X: 450, Y: 350})
	if st.ColorFormat.Peek() != capture.ColorFormatHEX {
		t.Fatalf("默认取色格式应为 HEX")
	}
	tt.CodeDown(mygoui.Shift, mygoui.CodeShiftLeft)
	tt.CodeUp(0, mygoui.CodeShiftLeft)
	if st.ColorFormat.Peek() != capture.ColorFormatRGB {
		t.Fatalf("按 Shift 后取色格式应切换为 RGB，实际=%s", st.ColorFormat.Peek())
	}

	// 6. 验证 R 贴图、S 保存、Enter 与 ⌘C 复制以及 OCR 按钮。
	tt.Key(0, mygoui.KeyR)
	tt.Key(0, mygoui.KeyS)
	tt.Key(0, mygoui.KeyEnter)
	tt.Key(mygoui.Cmd, mygoui.KeyC)
	if err := tt.Click("OCR 提字"); err != nil {
		t.Fatalf("点击「OCR 提字」按钮失败: %v", err)
	}
	if pinCount != 1 || saveCount != 1 || copyCount != 2 || ocrCount != 1 {
		t.Fatalf("输出动作回调次数异常: pin=%d save=%d copy=%d ocr=%d", pinCount, saveCount, copyCount, ocrCount)
	}

	// 切换至吸管工具测试 Q 取色回调。
	tt.Key(0, mygoui.Key9)
	tt.Key(0, mygoui.KeyQ)
	if !strings.HasPrefix(pickedColor, "rgb(") || pickedExit {
		t.Fatalf("吸管模式下按 Q 应返回 RGB 色值且不强制关闭会话，pickedColor=%q exit=%v", pickedColor, pickedExit)
	}

	// 按 Esc 取消关闭会话。
	tt.Key(0, mygoui.KeyEscape)
	if cancelCount != 1 || st.Phase.Peek() != capture.PhaseClosed {
		t.Fatalf("按 Esc 应关闭会话并触发 OnCancel，cancelCount=%d phase=%s", cancelCount, st.Phase.Peek())
	}

	assertNoReactiveLeaks(t, tt)

	// 7. 二次标注模式（CaptureModeImageEditor）：自动全选，验证「覆盖原卡片」「另存为新记录」「贴图」「取消」。
	editSess := makeTestCaptureSession()
	overwriteCount, saveAsNewCount, editPinCount, editCancelCount := 0, 0, 0, 0
	editState := NewCaptureOverlayState(editSess, th, CaptureModeImageEditor, CaptureOverlayActions{
		OnOverwriteOriginal: func(_ *capture.Session) { overwriteCount++ },
		OnSaveAsNew:         func(_ *capture.Session) { saveAsNewCount++ },
		OnPin:               func(_ *capture.Session) { editPinCount++ },
		OnCancel:            func(_ *capture.Session) { editCancelCount++ },
	})

	ttEdit := mygoui.NewTester(CaptureOverlayView(editState), 1000, 700)
	defer ttEdit.Close()

	if editState.Phase.Peek() != capture.PhaseEditing || !editState.HasSelection.Peek() {
		t.Fatalf("二次标注模式应自动固定整图选区并进入编辑态")
	}
	if err := ttEdit.Click("覆盖原卡片"); err != nil {
		t.Fatalf("点击「覆盖原卡片」失败: %v", err)
	}
	if err := ttEdit.Click("另存为新记录"); err != nil {
		t.Fatalf("点击「另存为新记录」失败: %v", err)
	}
	if err := ttEdit.Click("贴图"); err != nil {
		t.Fatalf("二次标注模式点击「贴图」失败: %v", err)
	}
	if err := ttEdit.Click("取消"); err != nil {
		t.Fatalf("二次标注模式点击「取消」失败: %v", err)
	}
	if overwriteCount != 1 || saveAsNewCount != 1 || editPinCount != 1 || editCancelCount != 1 {
		t.Fatalf("二次标注模式回调异常: overwrite=%d saveAsNew=%d pin=%d cancel=%d", overwriteCount, saveAsNewCount, editPinCount, editCancelCount)
	}

	assertNoReactiveLeaks(t, ttEdit)

	// 8. 延时截图倒计时胶囊视图：倒计时文案更新与取消回调。
	countdownCanceled := 0
	cdState := NewCountdownOverlayState(3, th, func() {
		countdownCanceled++
	})
	ttCD := mygoui.NewTester(CountdownOverlayView(cdState), 320, 100)
	defer ttCD.Close()

	if !ttCD.HasText("3 秒后截图") {
		t.Fatalf("倒计时胶囊应展示「3 秒后截图」")
	}
	cdState.SetSeconds(1)
	ttCD.Frame()
	if !ttCD.HasText("1 秒后截图") {
		t.Fatalf("倒计时胶囊应响应更新为「1 秒后截图」")
	}
	if err := ttCD.Click("取消"); err != nil {
		t.Fatalf("点击倒计时胶囊「取消」按钮失败: %v", err)
	}
	ttCD.Key(0, mygoui.KeyEscape)
	if countdownCanceled != 2 {
		t.Fatalf("点击取消按钮与按 Esc 应分别触发取消回调，实际=%d", countdownCanceled)
	}

	assertNoReactiveLeaks(t, ttCD)
}
