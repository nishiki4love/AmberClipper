package ui

import (
	"image/color"
	"slices"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/capture"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/i18ntest"
	"github.com/nishiki4love/AmberClipper/internal/ocr"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/internal/window"
)

/** toolViewCase 描述一个工具视图在英文环境下的检查项。 */
type toolViewCase struct {
	name   string
	view   func()
	width  float32
	height float32
	// english 为切换后必须出现的整段文本，allow 为允许保留的用户内容。
	english []string
	allow   []string
	// change 在英文环境下改变数据，changed 为随后必须出现的文本。
	change  func(tt *mygoui.Tester)
	changed []string
	// bar 与 barWidth 检查英文控件没有超出避让计算与输入区所用的宽度。
	bar      string
	barWidth float64
}

/**
 * TestToolViewsSwitchLanguage 验证截图、长截图、看图、拼图、OCR、文本工坊、模板与队列视图在打开期间切换语言：
 * 英文没有残留中文，数量使用正确的单复数，切回中文后所有文本逐字复原。
 */
func TestToolViewsSwitchLanguage(t *testing.T) {
	th := mygoui.NewSignal(theme.WarmJadeAmber)
	now := time.Unix(1700000000, 0)
	shot := func(id int64) domain.ClipItem {
		return domain.ClipItem{ID: id, ContentType: domain.ContentTypeImage, Title: "截图 800×600", SourceType: domain.SourceTypeLocalScreenshot, ImageWidth: 800, ImageHeight: 600, CreatedAt: now}
	}

	hover := makeTestCaptureSession()
	hover.HoverAt(240, 180)
	hoverState := NewCaptureOverlayState(hover, th, CaptureModeRegionOverlay, CaptureOverlayActions{})

	editing := func(mode CaptureOverlayMode, tool capture.ToolType) *CaptureOverlayState {
		sess := makeTestCaptureSession()
		sess.BeginDrag(100, 100)
		sess.UpdateDrag(500, 400)
		sess.EndDrag()
		st := NewCaptureOverlayState(sess, th, mode, CaptureOverlayActions{})
		st.SyncFromSession()
		st.ActiveTool.Set(tool)
		return st
	}
	region := editing(CaptureModeRegionOverlay, capture.ToolRect)
	editor := editing(CaptureModeImageEditor, capture.ToolText)
	beautify := editing(CaptureModeRegionOverlay, capture.ToolSelect)
	beautify.ToggleBeautify()
	beautify.StatusToast.Set("")

	countdown := NewCountdownOverlayState(3, th, nil)

	scroll := NewScrollCaptureUIState(domain.Rect{Width: 1440, Height: 900}, domain.Rect{X: 300, Y: 100, Width: 600, Height: 500}, th, ScrollCaptureActions{})
	scroll.ApplyProgress(domain.ScrollCaptureProgress{State: domain.ScrollCaptureStateManualRunning, FrameCount: 1, TotalHeight: 1280})

	viewer := NewImageViewerState([]domain.ClipItem{shot(1), shot(2)}, 0, th, ImageViewerActions{})
	viewer.SetSourceImage(makeSampleNRGBA(60, 40, color.NRGBA{R: 200, G: 120, B: 40, A: 255}))

	panel := NewPanelState(nil, Actions{})
	panel.SetItems([]domain.ClipItem{shot(1), shot(2)}, 2)
	panel.HandleCardSelect(0, false, false)
	panel.HandleCardSelect(1, true, false)
	panel.OpenCollageModal()

	ocrState := NewOCRWindowState(th, OCRWindowActions{})
	ocrState.SetAnalysis(ocr.AnalysisResult{
		OCR:     domain.OCRResult{FullText: "识别正文", Engine: "apple_vision", Duration: 128 * time.Millisecond},
		QRCodes: []domain.QRCodeItem{{Payload: "https://example.com", IsURL: true}},
	})

	workshop := NewTextWorkshopState("one\u200b two\nthree", 7, th, TextWorkshopActions{})
	workshop.RegexPattern.Set("(")
	workshop.RefreshRegexMatchCount()
	workshop.ToastMessage.Set("旧提示")

	template := NewTemplateModalState(th, TemplateModalActions{})
	template.OpenTemplate("", "{{date}} {{input:Name|Ada}}", nil, map[string]string{"date": "2027-01-02"})

	queueItems := []QueueCapsuleEntry{{ID: 1, Preview: "Ada"}}
	pill := NewQueueCapsuleState(th, QueueCapsuleActions{})
	pill.SetItems(queueItems)
	queue := NewQueueCapsuleState(th, QueueCapsuleActions{})
	queue.SetItems([]QueueCapsuleEntry{{ID: 1}})
	queue.SetExpanded(true)

	cases := []toolViewCase{
		{name: "窗口吸附", view: CaptureOverlayView(hoverState), width: 1000, height: 700, allow: []string{hoverState.HoveredWindowTitle.Peek()}},
		{name: "标注工具栏", view: CaptureOverlayView(region), width: 1000, height: 700,
			english: []string{"Undo", "Redo", "Extract text", "Pin", "Save", "Copy", "Cancel", "Thin", "Outline"}, bar: "Annotation toolbar", barWidth: 990,
			change: func(*mygoui.Tester) { region.ActiveTool.Set(capture.ToolStep) }, changed: []string{"Next number 1"}},
		{name: "二次标注", view: CaptureOverlayView(editor), width: 1000, height: 700,
			english: []string{"Replace original", "Save as new", "Text background"}, bar: "Annotation toolbar", barWidth: 940},
		{name: "截图美化", view: CaptureOverlayView(beautify), width: 1000, height: 700,
			english: []string{"Padding 32", "Corners 12", "Shadow"}},
		{name: "倒计时", view: CountdownOverlayView(countdown), width: window.DefaultCountdownWidthEnglish, height: 48, english: []string{"Capture in 3s", "Cancel"},
			bar: "Delayed capture countdown", barWidth: window.DefaultCountdownWidthEnglish},
		{name: "长截图", view: ScrollCaptureView(scroll), width: 1440, height: 900,
			english: []string{"Live preview", "1280 px · 1 frame", "Manual mode · Scroll slowly to stitch", "Finish and copy"}, bar: "Scrolling capture controls", barWidth: window.ScrollControlBarWidth,
			change: func(*mygoui.Tester) { scroll.FrameCount.Set(2) }, changed: []string{"1280 px · 2 frames"}},
		{name: "看图", view: ImageViewerView(viewer), width: 860, height: 620,
			english: []string{"1/2 · Screenshot · 60×40 px · Fit", "Annotate", "Extract text"},
			change:  func(*mygoui.Tester) { viewer.RotateCW() }, changed: []string{"1/2 · Screenshot · 40×60 px · Fit · Edited", "Rotated clockwise to 90°", "Replace original"}},
		{name: "多选条", view: func() { BatchSelectionBar(panel) }, width: 760, height: 120,
			english: []string{"2 selected · 2 images", "Merge and paste", "Delete selected"}},
		{name: "拼图", view: func() { CollageModalOverlay(panel) }, width: 760, height: 620,
			english: []string{"Make a collage", "2 images", "Vertical · 12 px · Align center", "Combine and copy"}},
		{name: "OCR", view: OCRWindowView(ocrState), width: 620, height: 620, allow: []string{"识别正文"},
			english: []string{"Offline · Apple Vision (built in) · 128 ms", "1 QR code · 1 link · 0 text", "Link", "Open link"}},
		{name: "文本工坊", view: TextWorkshopView(workshop), width: 880, height: 580,
			english: []string{"14 characters · 3 words · 2 lines", "Found 1 invisible zero-width character", "Remove zero-width characters", "⌘Z to undo · Esc to close"},
			change:  func(*mygoui.Tester) { workshop.RegexPattern.Set("one"); workshop.RefreshRegexMatchCount() }, changed: []string{"1 match"}},
		{name: "模板", view: TemplateModalView(template), width: 640, height: 520,
			english: []string{"Fill in template", "Filled in automatically", "Paste result", "Tab next · ↵ paste · Esc cancel"}},
		{name: "队列胶囊", view: QueueCapsuleView(pill), width: 320, height: 44, english: []string{"1 item"},
			change: func(*mygoui.Tester) { pill.SetItems(append(queueItems, QueueCapsuleEntry{ID: 2, Preview: "Bob"})) }, changed: []string{"2 items"}},
		{name: "队列面板", view: QueueCapsuleView(queue), width: 336, height: 400,
			english: []string{"Paste queue · 1 item", "Untitled item", "In order", "Return ↵"},
			change:  func(*mygoui.Tester) { queue.SetItems(nil) }, changed: []string{"Paste queue · 0 items", "The paste queue is empty"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tt := mygoui.NewTester(c.view, c.width, c.height)
			defer tt.Close()
			tt.Frame()
			expect := func(texts []string) {
				t.Helper()
				tt.Frame()
				for _, text := range texts {
					if !tt.HasExactText(text) {
						t.Errorf("缺少 %q，当前为 %q", text, tt.Texts())
					}
				}
			}
			names := func() []string {
				out := tt.Texts()
				for _, a := range tt.AccessAll() {
					out = append(out, a.Name, a.Placeholder)
				}
				// 切换语言会清除旧提示，不参与比较。
				return slices.DeleteFunc(out, func(s string) bool { return s == "旧提示" || s == "⌘Z 撤销上一步 · Esc 关闭工坊" })
			}
			chinese := names()

			i18ntest.Switch(t, tt, "en")
			expect(c.english)
			if c.bar != "" {
				if r, ok := tt.Find(c.bar); !ok || float64(r.W) > c.barWidth {
					t.Errorf("%s 宽 %.0f，超出预留的 %.0f", c.bar, r.W, c.barWidth)
				}
			}
			i18ntest.AssertNoChinese(t, tt, c.allow...)
			tt.SetLocale("zh-Hans")
			tt.Frame()
			if got := names(); !slices.Equal(got, chinese) {
				t.Errorf("切回中文后文本应复原\n之前 %q\n之后 %q", chinese, got)
			}
			if c.change != nil {
				tt.SetLocale("en")
				c.change(tt)
				expect(c.changed)
				i18ntest.AssertNoChinese(t, tt, c.allow...)
			}
			assertStrictReactiveIntegrity(t, tt)
		})
	}
}
