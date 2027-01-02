package ui

import (
	"fmt"
	"image/color"
	"slices"
	"testing"

	mygoui "github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/capture"
	"github.com/nishiki4love/AmberClipper/internal/i18ntest"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/locales"
	"github.com/nishiki4love/AmberClipper/modules/maccapture"
)

/** toolbarOverlay 打开一块指定尺寸的画布并框选区域，返回状态与视图。 */
func toolbarOverlay(mode CaptureOverlayMode, w, h, x0, y0, x1, y1 float64) (*CaptureOverlayState, func()) {
	disp := maccapture.DisplayInfo{DisplayID: "d", ScaleFactor: 1, PixelWidth: int(w), PixelHeight: int(h),
		LogicalBounds: maccapture.ScreenRect{X: 300, Y: -40, Width: w, Height: h}}
	sess := capture.NewSession(disp, makeSampleNRGBA(64, 40, color.NRGBA{R: 220, G: 220, B: 220, A: 255}), nil, nil)
	sess.BeginDrag(300+x0, -40+y0)
	sess.UpdateDrag(300+x1, -40+y1)
	sess.EndDrag()
	st := NewCaptureOverlayState(sess, mygoui.NewSignal(theme.WarmJadeAmber), mode, CaptureOverlayActions{})
	st.SyncFromSession()
	return st, CaptureOverlayView(st)
}

/**
 * TestCaptureToolbarStaysOnScreen 验证选区停在任何位置时，主工具栏与属性条的全部按钮都完整留在屏幕内、互不重叠，
 * 并且工具栏不遮挡放得下工具栏的选区。
 */
func TestCaptureToolbarStaysOnScreen(t *testing.T) {
	selections := []struct {
		name           string
		x0, y0, x1, y1 float64 // 相对画布尺寸的比例
		outside        bool
	}{
		{"左上", 0.01, 0.02, 0.2, 0.3, true},
		{"居中", 0.3, 0.3, 0.6, 0.6, true},
		{"右侧", 0.64, 0.2, 0.97, 0.5, true},
		{"右下", 0.8, 0.6, 0.995, 0.99, true},
		{"底部只差属性条", 0.1, 0.5, 0.5, 0.9, true},
		{"全屏", 0, 0, 1, 1, false},
	}
	for _, mode := range []CaptureOverlayMode{CaptureModeRegionOverlay, CaptureModeImageEditor} {
		for _, size := range [][2]float64{{1440, 900}, {1280, 800}, {1024, 768}, {680, 480}} {
			for _, sel := range selections {
				w, h := size[0], size[1]
				st, view := toolbarOverlay(mode, w, h, sel.x0*w, sel.y0*h, sel.x1*w, sel.y1*h)
				tt := mygoui.NewTester(view, float32(w), float32(h))
				for _, lang := range []string{"zh-Hans", "en"} {
					i18ntest.Switch(t, tt, lang)
					var home mygoui.Rect
					for _, tool := range []capture.ToolType{capture.ToolSelect, capture.ToolRect, capture.ToolText, capture.ToolMosaic, "beautify"} {
						st.BeautifyBarOpen.Set(tool == "beautify")
						st.ActiveTool.Set(tool)
						if tool == "beautify" {
							st.ActiveTool.Set(capture.ToolSelect)
						}
						tt.Frame()
						label := fmt.Sprintf("%s %s %.0f×%.0f %s %s", mode, lang, w, h, sel.name, tool)
						main := assertToolbarButtons(t, tt, label, float32(w), float32(h))
						if tool == capture.ToolSelect {
							home = main
						}
						if w >= 1280 && main.H > 50 {
							t.Errorf("%s: 宽度足够时应为单行，实际 %v", label, main)
						}
						if main.X != home.X || main.W != home.W {
							t.Errorf("%s: 展开属性条后主工具栏横向移动 %v -> %v", label, home, main)
						}
						if bottom := float32(sel.y1 * h); sel.outside && main.H < 50 && main.Y < bottom && main.Y+main.H > float32(sel.y0*h) {
							t.Errorf("%s: 工具栏 %v 遮挡选区", label, main)
						}
					}
				}
				tt.Close()
			}
		}
	}
}

/** assertToolbarButtons 检查全部按钮完整可见、可点，且两两不重叠，返回主工具栏的位置。 */
func assertToolbarButtons(t *testing.T, tt *mygoui.Tester, label string, w, h float32) mygoui.Rect {
	t.Helper()
	var bar mygoui.Rect
	var buttons []mygoui.AccessInfo
	for _, a := range tt.AccessAll() {
		switch {
		case a.Name == locales.ToolsCaptureToolbarLabel():
			bar = a.UnclippedBounds
		case a.Role == mygoui.RoleButton || a.Role == mygoui.RoleTextField:
			buttons = append(buttons, a)
		}
	}
	if bar.W == 0 || len(buttons) < 15 {
		t.Fatalf("%s: 工具栏 %v，按钮 %d 个", label, bar, len(buttons))
	}
	for i, a := range buttons {
		b := a.UnclippedBounds
		if b.X < 0 || b.Y < 0 || b.X+b.W > w || b.Y+b.H > h || a.Bounds.W < b.W-1 || a.Bounds.H < b.H-1 {
			t.Errorf("%s: %q 位于 %v，超出画布", label, a.Name, b)
		}
		if slices.ContainsFunc(buttons[:i], func(o mygoui.AccessInfo) bool {
			r := o.UnclippedBounds
			return b.X < r.X+r.W && r.X < b.X+b.W && b.Y < r.Y+r.H && r.Y < b.Y+b.H
		}) {
			t.Errorf("%s: %q 与其他按钮重叠", label, a.Name)
		}
	}
	return bar
}
