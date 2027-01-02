package capture

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/privacy"
	"github.com/nishiki4love/AmberClipper/modules/macbridge"
	"github.com/nishiki4love/AmberClipper/modules/maccapture"
)

/**
 * fakeOCRService 用于单测注入可控的离线文本块定位结果，验证画布本地一键敏感打码闭环。
 */
type fakeOCRService struct {
	result domain.OCRResult
	err    error
}

func (f *fakeOCRService) RecognizeImage(_ context.Context, _ []byte, _ []string) (domain.OCRResult, error) {
	if f.err != nil {
		return domain.OCRResult{}, f.err
	}
	return f.result, nil
}

func (f *fakeOCRService) DetectQRCodes(_ context.Context, _ []byte) ([]domain.QRCodeItem, error) {
	return nil, nil
}

/**
 * makeTexturedScrollDocument 构造带丰富伪随机纹理（文字行块、条纹与唯一行特征）的虚拟长文档图像，
 * 用于确定性测试粘性头尾检测、垂直重叠匹配与中断回滚续接。
 */
func makeTexturedScrollDocument(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		// 每 14 行构成一条特征鲜明的模拟文本行（含不同相位的高对比度块），保证垂直互相关单峰尖锐。
		lineID := y / 14
		lineMod := y % 14
		for x := range w {
			r, g, b := uint8(248), uint8(246), uint8(240)
			if lineMod >= 3 && lineMod <= 10 {
				hash := (lineID*131 + (x/6)*37 + lineMod*17) & 0xFF
				if hash < 110 {
					r = uint8(35 + (lineID*29+x)%140)
					g = uint8(45 + (lineID*53+y)%130)
					b = uint8(60 + (lineID*71+x+y)%150)
				}
			}
			off := img.PixOffset(x, y)
			img.Pix[off] = r
			img.Pix[off+1] = g
			img.Pix[off+2] = b
			img.Pix[off+3] = 0xFF
		}
	}
	return img
}

/**
 * composeViewportWithSticky 模拟包含固定顶栏、固定底栏与右侧滚动条的屏幕局部视口帧。
 */
func composeViewportWithSticky(doc *image.NRGBA, viewH, offsetY, stickyTop, stickyBottom, stickyRight int) *image.NRGBA {
	w := doc.Bounds().Dx()
	out := image.NewNRGBA(image.Rect(0, 0, w, viewH))
	dynH := viewH - stickyTop - stickyBottom

	for y := range viewH {
		for x := range w {
			var c color.NRGBA
			switch {
			case y < stickyTop:
				// 固定顶部导航栏（浅暖灰）。
				c = color.NRGBA{R: 235, G: 229, B: 220, A: 255}
			case y >= viewH-stickyBottom:
				// 固定底部状态栏。
				c = color.NRGBA{R: 226, G: 222, B: 215, A: 255}
			case x >= w-stickyRight:
				// 右侧静止滚动条槽。
				c = color.NRGBA{R: 212, G: 210, B: 206, A: 255}
			default:
				srcY := offsetY + (y - stickyTop)
				if srcY < 0 {
					srcY = 0
				}
				if srcY >= doc.Bounds().Dy() {
					srcY = doc.Bounds().Dy() - 1
				}
				c = doc.NRGBAAt(x, srcY)
			}
			out.SetNRGBA(x, y, c)
		}
	}
	_ = dynH
	return out
}

/**
 * TestScrollStitcherStickyBandsGapRecoveryAndMaxHeight 验证滚动拼接器的粘性头尾排除、
 * 精匹配累加高度、帧匹配中断保留与回滚续接以及高度熔断保护。
 */
func TestScrollStitcherStickyBandsGapRecoveryAndMaxHeight(t *testing.T) {
	const (
		w            = 240
		viewH        = 180
		stickyTop    = 20
		stickyBottom = 16
		stickyRight  = 8
		dynH         = viewH - stickyTop - stickyBottom // 144
		docH         = 420
	)
	doc := makeTexturedScrollDocument(w, docH)
	stitcher := NewScrollStitcher(DefaultScrollMaxHeightPx)

	// 第 0 帧：offset=0。
	f0 := composeViewportWithSticky(doc, viewH, 0, stickyTop, stickyBottom, stickyRight)
	r0, err := stitcher.AppendFrame(f0)
	if err != nil || r0.Status != StitchStatusInitialized || r0.TotalHeight != viewH {
		t.Fatalf("首帧初始化异常: res=%+v err=%v", r0, err)
	}

	// 第 1 帧：向下滚动 60px，应准确识别粘性顶栏/底栏/滚动条并追加 60 行。
	f1 := composeViewportWithSticky(doc, viewH, 60, stickyTop, stickyBottom, stickyRight)
	r1, err := stitcher.AppendFrame(f1)
	if err != nil || r1.Status != StitchStatusAppended {
		t.Fatalf("第 1 帧拼接失败: res=%+v err=%v", r1, err)
	}
	if r1.AddedRows != 60 || r1.NCC < ScrollMatchMinNCC || r1.MAD > ScrollMatchMaxMAD {
		t.Fatalf("第 1 帧重叠位移或置信度异常: %+v", r1)
	}
	stTop, stBottom, stRight := stitcher.StickyBands()
	if stTop != stickyTop || stBottom != stickyBottom || stRight < stickyRight {
		t.Fatalf("粘性头尾与滚动条检测异常: got=(%d,%d,%d) want=(%d,%d,>=%d)", stTop, stBottom, stRight, stickyTop, stickyBottom, stickyRight)
	}

	// 第 2 帧：无变化应返回 StitchStatusStatic。
	rStatic, err := stitcher.AppendFrame(f1)
	if err != nil || rStatic.Status != StitchStatusStatic {
		t.Fatalf("静止帧应返回 StitchStatusStatic: res=%+v err=%v", rStatic, err)
	}

	// 第 3 帧：故意跨越 200px（远超动态带高度 144px，零重叠）触发帧匹配中断告警，保留已拼接高度。
	heightBeforeGap := stitcher.TotalHeight()
	fJump := composeViewportWithSticky(doc, viewH, 260, stickyTop, stickyBottom, stickyRight)
	rGap, err := stitcher.AppendFrame(fJump)
	if err != nil || rGap.Status != StitchStatusGap {
		t.Fatalf("跳帧应触发 StitchStatusGap: res=%+v err=%v", rGap, err)
	}
	if stitcher.TotalHeight() != heightBeforeGap {
		t.Fatalf("帧中断时必须保留已拼接高度: got=%d want=%d", stitcher.TotalHeight(), heightBeforeGap)
	}

	// 第 4 帧：缓慢回滚至 offset=120（与上一次锚点 offset=60 存在 84px 重叠），应自动恢复拼接。
	fRecover := composeViewportWithSticky(doc, viewH, 120, stickyTop, stickyBottom, stickyRight)
	rRec, err := stitcher.AppendFrame(fRecover)
	if err != nil || rRec.Status != StitchStatusRecovered || rRec.AddedRows != 60 {
		t.Fatalf("回滚衔接应返回 StitchStatusRecovered 并追加 60 行: res=%+v err=%v", rRec, err)
	}

	// 验证最终合成长图总高 = stickyTop(20) + 初始dynH(144) + 60 + 60 + stickyBottom(16) = 300。
	finalImg := stitcher.BuildFinalImage()
	if finalImg == nil || finalImg.Bounds().Dx() != w || finalImg.Bounds().Dy() != 300 {
		t.Fatalf("最终长图尺寸异常: got=%v want=%dx300", finalImg.Bounds(), w)
	}

	// 实时预览缩略图宽度不超过 ScrollPreviewMaxWidthPx。
	preview := stitcher.BuildPreviewImage(ScrollPreviewMaxWidthPx)
	if preview == nil || preview.Bounds().Dx() > ScrollPreviewMaxWidthPx || preview.Bounds().Dy() <= 0 {
		t.Fatalf("实时预览图尺寸异常: %v", preview.Bounds())
	}

	// 验证高度熔断上限。
	capped := NewScrollStitcher(210)
	_, _ = capped.AppendFrame(f0)
	rCap, err := capped.AppendFrame(f1)
	if err != nil || rCap.Status != StitchStatusMaxHeightReached || capped.TotalHeight() != 210 {
		t.Fatalf("高度熔断未生效: res=%+v totalH=%d err=%v", rCap, capped.TotalHeight(), err)
	}
}

/**
 * TestScrollSessionAutoManualAndCommitFlow 验证 ScrollSession 自动滚屏触底入库、
 * 原前台来源保留、无辅助功能权限手动降级以及暂停/继续与另存 PNG 闭环。
 */
func TestScrollSessionAutoManualAndCommitFlow(t *testing.T) {
	env := newTestEnv(t)
	env.bridge.SetAccessibility(true)
	env.bridge.SetFrontmostApp(macbridge.AppInfo{
		Name:     "Safari",
		BundleID: "com.apple.Safari",
	})

	// 在 1x 副屏（DisplayID="2"）上绑定 240x360 虚拟长图，选区 240x160。
	doc := makeTexturedScrollDocument(240, 360)
	env.capturer.SetVirtualScrollCanvas("2", doc, 0)
	env.bridge.SetOnScrollWheel(func(_, _ float64, deltaYPixels int32) {
		// 滚轮负增量对应内容向下滚动（视口偏移递增）。
		env.capturer.AdvanceVirtualScroll("2", int(-deltaYPixels))
	})

	svc := NewService(ServiceOptions{
		Capturer:   env.capturer,
		Bridge:     env.bridge,
		Repo:       env.store.Clips(),
		Settings:   env.settings,
		SelfWrite:  env.monitor,
		MediaSaver: env.mediaFn,
	})

	var (
		mu         sync.Mutex
		progStates []domain.ScrollCaptureState
		completed  bool
	)
	sess, err := svc.NewScrollSession(domain.ScrollCaptureOptions{
		DisplayID: "2",
		Region:    domain.Rect{X: 1500, Y: 100, Width: 240, Height: 160},
		MaxHeight: DefaultScrollMaxHeightPx,
		Callbacks: domain.ScrollCaptureCallbacks{
			OnProgress: func(p domain.ScrollCaptureProgress) {
				mu.Lock()
				progStates = append(progStates, p.State)
				mu.Unlock()
			},
			OnComplete: func(_ domain.CaptureResult) {
				mu.Lock()
				completed = true
				mu.Unlock()
			},
		},
	})
	if err != nil {
		t.Fatalf("NewScrollSession 失败: %v", err)
	}
	sess.SetTimings(10*time.Millisecond, -60)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := sess.StartAuto(ctx); err != nil {
		t.Fatalf("StartAuto 失败: %v", err)
	}
	sess.Wait()

	if sess.State() != domain.ScrollCaptureStateCompleted {
		t.Fatalf("自动触底后状态应为 Completed，实际为 %s", sess.State())
	}
	// 自动触底退出循环后必须立即关闭原生 RegionGrabber 句柄，无需等待用户导出或取消。
	if gotCloses := env.capturer.CallCount("RegionGrabber.Close"); gotCloses != 1 {
		t.Fatalf("自动触底退出后应立即释放 RegionGrabber（期望 Close=1，实际=%d）", gotCloses)
	}
	if prev := sess.PreviewImage(); prev == nil || prev.Bounds().Dx() > ScrollPreviewMaxWidthPx {
		t.Fatalf("PreviewImage 无效: %v", prev)
	}

	res, err := sess.FinishAndCommit(ctx)
	if err != nil {
		t.Fatalf("FinishAndCommit 失败: %v", err)
	}
	// 导出完成不应重复触发 Close。
	if gotCloses := env.capturer.CallCount("RegionGrabber.Close"); gotCloses != 1 {
		t.Fatalf("FinishAndCommit 后 RegionGrabber.Close 次数应保持为 1，实际=%d", gotCloses)
	}
	if res.Width != 240 || res.Height != 360 || len(res.ImagePNG) == 0 {
		t.Fatalf("长截图最终输出尺寸异常: %dx%d png=%d", res.Width, res.Height, len(res.ImagePNG))
	}

	// 验证统一资料库已入史且保留原前台应用来源（Safari）与本机截图类型。
	searchRes, err := env.store.Clips().Search(ctx, domain.SearchQuery{Limit: 10})
	if err != nil || len(searchRes.Items) != 1 {
		t.Fatalf("长截图应入统一资料库 1 条记录: err=%v count=%d", err, len(searchRes.Items))
	}
	item := searchRes.Items[0]
	if item.SourceType != domain.SourceTypeLocalScreenshot || item.SourceApp != "Safari" || item.SourceBundleID != "com.apple.Safari" {
		t.Fatalf("长截图应保留真实原前台来源并标记本机截图: %+v", item)
	}

	mu.Lock()
	if !completed || len(progStates) < 2 {
		t.Fatalf("进度与完成回调未触发: completed=%v states=%v", completed, progStates)
	}
	mu.Unlock()

	// 验证无辅助功能权限时 StartAuto 平滑降级为手动模式，并测试 Pause/Resume 与 SavePNG。
	env.bridge.SetAccessibility(false)
	env.capturer.SetVirtualScrollOffset("2", 0)
	manualSess, err := svc.NewScrollSession(domain.ScrollCaptureOptions{
		DisplayID: "2",
		Region:    domain.Rect{X: 1500, Y: 100, Width: 240, Height: 160},
	})
	if err != nil {
		t.Fatalf("创建手动降级 ScrollSession 失败: %v", err)
	}
	manualSess.SetTimings(10*time.Millisecond, -60)
	if err := manualSess.StartAuto(ctx); err != nil {
		t.Fatalf("无 AX 权限调用 StartAuto 不应报错，应降级手动模式: %v", err)
	}
	if !manualSess.ManualMode() || manualSess.State() != domain.ScrollCaptureStateManualRunning {
		t.Fatalf("无 AX 权限应降级为 ManualRunning: manual=%v state=%s", manualSess.ManualMode(), manualSess.State())
	}

	manualSess.Pause()
	if manualSess.State() != domain.ScrollCaptureStatePaused {
		t.Fatalf("Pause 后状态应为 Paused，实际为 %s", manualSess.State())
	}
	manualSess.Resume()
	if manualSess.State() != domain.ScrollCaptureStateManualRunning {
		t.Fatalf("Resume 后状态应恢复 ManualRunning，实际为 %s", manualSess.State())
	}

	// 模拟用户手动向下滚动两步并等待拼接。
	env.capturer.AdvanceVirtualScroll("2", 60)
	time.Sleep(35 * time.Millisecond)
	env.capturer.AdvanceVirtualScroll("2", 60)
	time.Sleep(35 * time.Millisecond)

	outPNG := filepath.Join(t.TempDir(), "scroll_manual.png")
	savedPath, err := manualSess.SavePNG(ctx, outPNG)
	if err != nil || savedPath != outPNG {
		t.Fatalf("SavePNG 失败: path=%q err=%v", savedPath, err)
	}
	raw, err := os.ReadFile(savedPath)
	if err != nil {
		t.Fatalf("读取保存的长截图 PNG 失败: %v", err)
	}
	decoded, err := png.Decode(bytes.NewReader(raw))
	if err != nil || decoded.Bounds().Dy() < 220 {
		t.Fatalf("手动滚动拼接保存的 PNG 高度异常: err=%v bounds=%v", err, decoded.Bounds())
	}
}

/**
 * TestWindowShadowCaptureModeAndFallback 验证窗口吸附空格切换透明阴影模式、
 * 手动调尺寸自动回退矩形裁切、保留 Alpha 阴影以及 ErrWindowCaptureFallback 平滑回退。
 */
func TestWindowShadowCaptureModeAndFallback(t *testing.T) {
	env := newTestEnv(t)
	if err := env.settings.SetDefaultWindowShadowCapture(context.Background(), true); err != nil {
		t.Fatalf("设置默认窗口阴影偏好失败: %v", err)
	}

	env.capturer.SetWindows([]maccapture.WindowInfo{
		{
			WindowID:  701,
			DisplayID: "2",
			Title:     "Main Window",
			OwnerName: "Finder",
			BundleID:  "com.apple.finder",
			Bounds:    maccapture.ScreenRect{X: 1500, Y: 100, Width: 200, Height: 140},
			ZOrder:    0,
		},
	})
	env.capturer.SetCursorLocation(maccapture.CursorInfo{X: 1560, Y: 150, DisplayID: "2"})

	svc := NewService(ServiceOptions{
		Capturer:   env.capturer,
		Bridge:     env.bridge,
		Repo:       env.store.Clips(),
		Settings:   env.settings,
		SelfWrite:  env.monitor,
		MediaSaver: env.mediaFn,
	})

	sess, err := svc.PrepareSession(context.Background(), domain.CaptureRequest{
		Mode:             domain.CaptureModeRegion,
		PreferredDisplay: "2",
	})
	if err != nil {
		t.Fatalf("PrepareSession 失败: %v", err)
	}
	defer sess.Close()

	// 初始模式应跟随 DefaultWindowShadowCapture=true。
	if sess.WindowMode() != domain.WindowCaptureModeWindowShadow {
		t.Fatalf("初始窗口模式应为 WindowCaptureModeWindowShadow，实际为 %s", sess.WindowMode())
	}

	// 未悬停窗口时按空格不应切换。
	if _, toggled := sess.ToggleWindowShadowMode(); toggled {
		t.Fatalf("未悬停命中窗口时不应允许切换窗口阴影模式")
	}

	// 悬停命中窗口后可按空格在窗口阴影与矩形裁切间来回切换。
	win, hit := sess.HoverAt(1560, 150)
	if !hit || win.WindowID != 701 {
		t.Fatalf("应命中窗口 701: hit=%v win=%+v", hit, win)
	}
	mode1, ok1 := sess.ToggleWindowShadowMode()
	if !ok1 || mode1 != domain.WindowCaptureModeRect {
		t.Fatalf("首次空格应切换为矩形裁切: ok=%v mode=%s", ok1, mode1)
	}
	mode2, ok2 := sess.ToggleWindowShadowMode()
	if !ok2 || mode2 != domain.WindowCaptureModeWindowShadow {
		t.Fatalf("再次空格应切回窗口阴影: ok=%v mode=%s", ok2, mode2)
	}

	// 确认窗口后触发真实窗口阴影捕获，应保留全透明外角与半透明软阴影。
	sess.SetSelection(ScreenRectToDomainRect(win.Bounds))
	shadowImg, usedShadow, err := svc.CaptureWindowWithShadow(context.Background(), sess, win.WindowID)
	if err != nil || !usedShadow || shadowImg == nil {
		t.Fatalf("CaptureWindowWithShadow 失败: usedShadow=%v err=%v", usedShadow, err)
	}
	if !sess.HasWindowShadowCapture() || shadowImg.NRGBAAt(0, 0).A != 0 {
		t.Fatalf("透明阴影窗口外角 Alpha 应为 0: hasShadow=%v cornerA=%d", sess.HasWindowShadowCapture(), shadowImg.NRGBAAt(0, 0).A)
	}

	// 人工微调选区尺寸时应自动回退矩形裁切模式。
	sess.ResizeSelection(HandleRight, -10, 0)
	if sess.WindowMode() != domain.WindowCaptureModeRect || sess.HasWindowShadowCapture() {
		t.Fatalf("人工调整选区后应自动回退为矩形裁切模式")
	}

	// 当原生层返回 ErrWindowCaptureFallback 时应平滑回退矩形裁切且不报错。
	env.capturer.SetError("CaptureWindowImage", maccapture.ErrWindowCaptureFallback)
	fallbackImg, usedShadow2, err := svc.CaptureWindowWithShadow(context.Background(), sess, win.WindowID)
	if err != nil || usedShadow2 || fallbackImg == nil {
		t.Fatalf("ErrWindowCaptureFallback 时应平滑回退矩形裁切: usedShadow=%v err=%v", usedShadow2, err)
	}
	env.capturer.SetError("CaptureWindowImage", nil)
}

/**
 * TestAutoRedactSubSpanAndSingleUndoBatch 验证本地一键敏感打码的字符子区间定位精度、
 * 独立对象可单独编辑删除以及一次 Undo 整批撤回语义。
 */
func TestAutoRedactSubSpanAndSingleUndoBatch(t *testing.T) {
	display := maccapture.DisplayInfo{
		DisplayID:     "2",
		LogicalBounds: maccapture.ScreenRect{X: 0, Y: 0, Width: 400, Height: 200},
		PixelWidth:    400,
		PixelHeight:   200,
		ScaleFactor:   1.0,
	}
	baseFrame := makeCheckerboardNRGBA(400, 200, 2, color.NRGBA{R: 250, G: 250, B: 250, A: 255}, color.NRGBA{R: 20, G: 20, B: 20, A: 255})
	sess := NewSession(display, baseFrame, nil, nil)
	sess.SetSelection(domain.Rect{X: 0, Y: 0, Width: 400, Height: 200})

	// 文本块包含普通前缀 + 手机号 + 邮箱，以及第二行 API 密钥。
	ocrSvc := &fakeOCRService{
		result: domain.OCRResult{
			Blocks: []domain.OCRTextBlock{
				{
					Text:   "联系方式：13812345678 邮箱 alice@example.com",
					Bounds: domain.Rect{X: 0.05, Y: 0.15, Width: 0.85, Height: 0.10},
				},
				{
					Text:   "KEY=sk-live-Abc1234567890xyz",
					Bounds: domain.Rect{X: 0.05, Y: 0.45, Width: 0.65, Height: 0.10},
				},
			},
		},
	}

	res, err := AutoRedactSession(context.Background(), ocrSvc, sess, privacy.DefaultRedactionOptions(), MosaicPixelate)
	if err != nil {
		t.Fatalf("AutoRedactSession 失败: %v", err)
	}
	if res.BlocksScanned != 2 || len(res.Annotations) != 3 || len(res.Matches) != 3 {
		t.Fatalf("应命中 3 处敏感信息（手机号/邮箱/API密钥），实际 blocks=%d anns=%d matches=%d",
			res.BlocksScanned, len(res.Annotations), len(res.Matches))
	}

	// 校验每个生成的打码块均为独立 ToolMosaic、带 auto_redact 标签且子区间未盲目遮挡整行前缀。
	firstBlockX := 0.05 * 400.0
	for i, ann := range res.Annotations {
		if ann.Type != ToolMosaic || ann.Tag != AnnotationTagAutoRedact || ann.ID == "" {
			t.Fatalf("第 %d 个打码块属性异常: %+v", i, ann)
		}
		if ann.Bounds.X <= firstBlockX+5 {
			t.Fatalf("第 %d 个打码块未做子区间定位（直接从行首开始）: %+v", i, ann.Bounds)
		}
	}

	// 校验每个打码块可单独选中与修改（切换高斯模糊），随后单独删除其一，其余保留。
	targetID := res.Annotations[0].ID
	updated, ok := sess.Canvas().UpdateAnnotation(targetID, func(a *Annotation) {
		a.MosaicMode = MosaicGaussianBlur
	})
	if !ok || updated.MosaicMode != MosaicGaussianBlur {
		t.Fatalf("打码块应支持单独编辑模糊模式: ok=%v ann=%+v", ok, updated)
	}
	// 先撤销单块编辑，再验证一次 Undo 整批撤回全部 3 个一键打码块。
	if !sess.Canvas().Undo() {
		t.Fatalf("应撤销单块编辑")
	}
	if len(sess.Canvas().Annotations()) != 3 {
		t.Fatalf("撤销单块编辑后应仍保留 3 个打码块")
	}
	if !sess.Canvas().Undo() {
		t.Fatalf("应支持一次 Undo 整批撤回一键敏感打码")
	}
	if len(sess.Canvas().Annotations()) != 0 {
		t.Fatalf("单次 Undo 应清空整批打码对象，实际剩余 %d", len(sess.Canvas().Annotations()))
	}
	if !sess.Canvas().Redo() || len(sess.Canvas().Annotations()) != 3 {
		t.Fatalf("Redo 应恢复整批 3 个打码对象")
	}

	// 合成验证：打码区内高频棋盘格被真实抹平，未打码底部区域保持原样。
	out, err := sess.CompositeSelection(nil)
	if err != nil {
		t.Fatalf("CompositeSelection 失败: %v", err)
	}
	// 底部未打码区域 (10, 180) 与 (12, 180) 仍保留黑白棋盘反差。
	cA := out.NRGBAAt(10, 180)
	cB := out.NRGBAAt(12, 180)
	if cA.R == cB.R {
		t.Fatalf("未打码区域不应被误修改: cA=%v cB=%v", cA, cB)
	}
}

/**
 * TestApplyBeautifyPresetsAndSessionIntegration 验证四套本地美化预设、圆角投影与 Session 渲染管线集成。
 */
func TestApplyBeautifyPresetsAndSessionIntegration(t *testing.T) {
	fg := makeUniformNRGBA(80, 60, color.NRGBA{R: 30, G: 110, B: 210, A: 255})

	// 关闭美化时保持原始尺寸。
	disabledCfg := domain.DefaultBeautifySettings()
	disabledCfg.Enabled = false
	plain, err := ApplyBeautify(fg, disabledCfg, 1.0)
	if err != nil || plain.Bounds().Dx() != 80 || plain.Bounds().Dy() != 60 {
		t.Fatalf("关闭美化应保持原始尺寸: err=%v bounds=%v", err, plain.Bounds())
	}

	// 遍历全部 4 套预设验证尺寸扩展、渐变/纯色特征、微圆角与自然投影。
	for _, presetID := range domain.AllBeautifyPresetIDs() {
		cfg := domain.BeautifySettings{
			Enabled:       true,
			PresetID:      presetID,
			Padding:       24,
			CornerRadius:  12,
			ShadowEnabled: true,
		}
		out, err := ApplyBeautify(fg, cfg, 1.0)
		if err != nil {
			t.Fatalf("预设 %s 美化失败: %v", presetID, err)
		}
		if out.Bounds().Dx() != 80+48 || out.Bounds().Dy() != 60+48 {
			t.Fatalf("预设 %s 输出尺寸不匹配: %v", presetID, out.Bounds())
		}
		// 中心点应保留前景蓝色。
		center := out.NRGBAAt(out.Bounds().Dx()/2, out.Bounds().Dy()/2)
		if center.R != 30 || center.G != 110 || center.B != 210 {
			t.Fatalf("预设 %s 中心前景颜色异常: %+v", presetID, center)
		}
		// 前景左上外角 (24, 24) 被微圆角裁切，应不再是纯前景蓝色。
		fgCorner := out.NRGBAAt(24, 24)
		if fgCorner.R == 30 && fgCorner.G == 110 && fgCorner.B == 210 {
			t.Fatalf("预设 %s 前景左上圆角未被抗锯齿裁切", presetID)
		}

		topLeft := out.NRGBAAt(0, 0)
		bottomRight := out.NRGBAAt(out.Bounds().Dx()-1, out.Bounds().Dy()-1)
		if presetID == domain.BeautifyPresetPurePaper {
			if topLeft != bottomRight {
				t.Fatalf("pure_paper 纯色预设四角应一致: tl=%+v br=%+v", topLeft, bottomRight)
			}
		} else {
			if topLeft == bottomRight {
				t.Fatalf("渐变预设 %s 左上与右下角应存在平滑渐变色差", presetID)
			}
		}
	}

	// 验证 Session 集成 Beautify 后 CompositeSelection 自动应用美化。
	disp := maccapture.DisplayInfo{
		DisplayID:     "2",
		LogicalBounds: maccapture.ScreenRect{X: 0, Y: 0, Width: 80, Height: 60},
		PixelWidth:    80,
		PixelHeight:   60,
		ScaleFactor:   1.0,
	}
	sess := NewSession(disp, fg, nil, nil)
	sess.SetSelection(domain.Rect{X: 0, Y: 0, Width: 80, Height: 60})
	sess.SetBeautifySettings(domain.BeautifySettings{
		Enabled:       true,
		PresetID:      domain.BeautifyPresetIceMist,
		Padding:       16,
		CornerRadius:  10,
		ShadowEnabled: true,
	})
	beautified, err := sess.CompositeSelection(nil)
	if err != nil || beautified.Bounds().Dx() != 112 || beautified.Bounds().Dy() != 92 {
		t.Fatalf("Session 美化合成尺寸异常: err=%v bounds=%v", err, beautified.Bounds())
	}
}

/**
 * TestImageLosslessTransforms 验证顺/逆时针 90 度旋转与水平/垂直翻转的无损对称性与精确像素坐标映射。
 */
func TestImageLosslessTransforms(t *testing.T) {
	// 构造 3x2 不对称像素图，每个像素拥有唯一 RGBA 值。
	src := image.NewNRGBA(image.Rect(0, 0, 3, 2))
	for y := range 2 {
		for x := range 3 {
			src.SetNRGBA(x, y, color.NRGBA{R: uint8(10 + x*50), G: uint8(20 + y*80), B: uint8(x*10 + y), A: 255})
		}
	}

	cw := Rotate90CW(src)
	if cw.Bounds().Dx() != 2 || cw.Bounds().Dy() != 3 {
		t.Fatalf("Rotate90CW 尺寸应为 2x3，实际为 %v", cw.Bounds())
	}
	// 原左上 (0,0) 顺时针 90 度后应位于右上 (1,0)。
	if cw.NRGBAAt(1, 0) != src.NRGBAAt(0, 0) {
		t.Fatalf("Rotate90CW 坐标映射错误: got=%v want=%v", cw.NRGBAAt(1, 0), src.NRGBAAt(0, 0))
	}

	// 顺时针旋转 4 次应完全还原。
	cur := src
	for range 4 {
		cur = Rotate90CW(cur)
	}
	if !bytes.Equal(cur.Pix, src.Pix) {
		t.Fatalf("Rotate90CW 旋转 4 次未完全还原")
	}

	// 顺时针 + 逆时针应完全还原。
	back := Rotate90CCW(cw)
	if !bytes.Equal(back.Pix, src.Pix) {
		t.Fatalf("Rotate90CW + Rotate90CCW 未完全还原")
	}

	// 水平翻转精确映射与二次翻转还原。
	fh := FlipHorizontal(src)
	if fh.NRGBAAt(2, 0) != src.NRGBAAt(0, 0) || !bytes.Equal(FlipHorizontal(fh).Pix, src.Pix) {
		t.Fatalf("FlipHorizontal 映射或还原异常")
	}

	// 垂直翻转精确映射与二次翻转还原。
	fv := FlipVertical(src)
	if fv.NRGBAAt(0, 1) != src.NRGBAAt(0, 0) || !bytes.Equal(FlipVertical(fv).Pix, src.Pix) {
		t.Fatalf("FlipVertical 映射或还原异常")
	}
}

/**
 * TestCollageLayoutsAndServiceIntegration 验证纵向/横向/宫格拼图、对齐底色、单边上限保护以及自动入史闭环。
 */
func TestCollageLayoutsAndServiceIntegration(t *testing.T) {
	imgA := makeUniformNRGBA(100, 60, color.NRGBA{R: 220, G: 80, B: 60, A: 255})
	imgB := makeUniformNRGBA(60, 80, color.NRGBA{R: 60, G: 160, B: 220, A: 255})
	imgC := makeUniformNRGBA(80, 50, color.NRGBA{R: 80, G: 190, B: 110, A: 255})

	// 1. 纵向长图（间距 10、外边距 12、居中对齐）。
	vOut, err := BuildCollageImage([]*image.NRGBA{imgA, imgB}, domain.CollageRequest{
		Settings: domain.CollageSettings{
			Mode:          domain.CollageModeVertical,
			Spacing:       10,
			Padding:       12,
			Align:         domain.CollageAlignCenter,
			BackgroundHex: "#FAF8F4",
		},
	})
	if err != nil {
		t.Fatalf("纵向拼图失败: %v", err)
	}
	if vOut.Bounds().Dx() != 100+24 || vOut.Bounds().Dy() != 60+80+10+24 {
		t.Fatalf("纵向拼图尺寸异常: %v", vOut.Bounds())
	}
	// 第二张窄图居中放置，其中心像素应为蓝色，最左侧 padding 内仍为背景色。
	if bg := vOut.NRGBAAt(0, 0); bg.R != 0xFA || bg.G != 0xF8 || bg.B != 0xF4 {
		t.Fatalf("纵向拼图背景色异常: %+v", bg)
	}
	if mid := vOut.NRGBAAt(vOut.Bounds().Dx()/2, 12+60+10+40); mid.B != 220 {
		t.Fatalf("纵向拼图第二张图未居中对齐: %+v", mid)
	}

	// 2. 横向对比（底部对齐）。
	hOut, err := BuildCollageImage([]*image.NRGBA{imgA, imgB}, domain.CollageRequest{
		Settings: domain.CollageSettings{
			Mode:          domain.CollageModeHorizontal,
			Spacing:       8,
			Padding:       10,
			Align:         domain.CollageAlignEnd,
			BackgroundHex: "#FFFFFF",
		},
	})
	if err != nil {
		t.Fatalf("横向拼图失败: %v", err)
	}
	if hOut.Bounds().Dx() != 100+60+8+20 || hOut.Bounds().Dy() != 80+20 {
		t.Fatalf("横向拼图尺寸异常: %v", hOut.Bounds())
	}

	// 3. 宫格拼接（3 张图自动 2 列 -> 2x2 单元格）。
	gOut, err := BuildCollageImage([]*image.NRGBA{imgA, imgB, imgC}, domain.CollageRequest{
		Settings: domain.CollageSettings{
			Mode:          domain.CollageModeGrid,
			Spacing:       10,
			Padding:       10,
			Align:         domain.CollageAlignCenter,
			BackgroundHex: "#F0EEE9",
		},
	})
	if err != nil {
		t.Fatalf("宫格拼图失败: %v", err)
	}
	if gOut.Bounds().Dx() != 100*2+10+20 || gOut.Bounds().Dy() != 80*2+10+20 {
		t.Fatalf("宫格拼图尺寸异常: %v", gOut.Bounds())
	}

	// 4. 单边 16,384 px 防 OOM 缩放钳制：2 张 10,000x40 纵向拼接应自动等比缩放到高度 <= 16384。
	if scale := computeCollageGlobalScale(20000, 1000); math.Abs(scale-float64(MaxCollageOutputEdge)/20000.0) > 1e-6 {
		t.Fatalf("超限缩放系数计算异常: %.6f", scale)
	}

	// 5. Service.StitchCollage 与 TransformClipImage 端到端入库测试。
	env := newTestEnv(t)
	svc := NewService(ServiceOptions{
		Capturer:   env.capturer,
		Bridge:     env.bridge,
		Repo:       env.store.Clips(),
		Settings:   env.settings,
		SelfWrite:  env.monitor,
		MediaSaver: env.mediaFn,
	})

	ctx := context.Background()
	c1, err := svc.CommitToClipboard(ctx, imgA, domain.Rect{}, "", CommitSaveOptions{})
	if err != nil {
		t.Fatalf("写入图片 1 失败: %v", err)
	}
	c2, err := svc.CommitToClipboard(ctx, imgB, domain.Rect{}, "", CommitSaveOptions{})
	if err != nil {
		t.Fatalf("写入图片 2 失败: %v", err)
	}

	collageRes, collageItem, err := svc.StitchCollage(ctx, []domain.ClipItem{c1.Item, c2.Item}, domain.CollageRequest{
		Settings:          domain.DefaultCollageSettings(),
		AutoSaveToHistory: true,
	})
	if err != nil || collageItem == nil || collageItem.ID <= 0 || collageRes.SourceCount != 2 {
		t.Fatalf("StitchCollage 失败: res=%+v item=%+v err=%v", collageRes, collageItem, err)
	}
	if collageRes.Width <= 0 || collageRes.Height <= 0 || len(collageRes.ImagePNG) == 0 {
		t.Fatalf("StitchCollage 输出图像无效: %+v", collageRes)
	}

	// 验证 TransformClipImage 顺时针旋转并覆盖保存。
	rotatedItem, err := svc.TransformClipImage(ctx, c1.Item, TransformRotate90CW, true)
	if err != nil {
		t.Fatalf("TransformClipImage 失败: %v", err)
	}
	if rotatedItem.ImageWidth != 60 || rotatedItem.ImageHeight != 100 || rotatedItem.ID != c1.Item.ID {
		t.Fatalf("旋转后尺寸或覆盖 ID 异常: %+v", rotatedItem)
	}

	// 不足 2 张图片应返回 ErrInvalidArgument。
	if _, _, err := svc.StitchCollage(ctx, []domain.ClipItem{c1.Item}, domain.CollageRequest{}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("单张图片拼图应返回 ErrInvalidArgument，实际为 %v", err)
	}
}
