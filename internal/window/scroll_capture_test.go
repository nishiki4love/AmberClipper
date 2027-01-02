package window

import (
	"testing"

	"github.com/egoist/mygo"
	"github.com/nishiki4love/AmberClipper/modules/maccapture"
)

type mockScrollNativeWindow struct {
	*overlayMockWindow
	inputRegions [][]mygo.Rectangle
}

func (m *mockScrollNativeWindow) SetInputRegion(rects []mygo.Rectangle) {
	if rects == nil {
		m.inputRegions = append(m.inputRegions, nil)
		return
	}
	copied := make([]mygo.Rectangle, len(rects))
	copy(copied, rects)
	m.inputRegions = append(m.inputRegions, copied)
}

func TestComputeScrollHUDLayout(t *testing.T) {
	// 1. 常规居中选区：预览侧边条位于右侧，控制条位于下方。
	layout := ComputeScrollHUDLayout(1440, 900, Rect{X: 300, Y: 140, Width: 520, Height: 460}, 411)
	if layout.PreviewOnLeft {
		t.Fatalf("右侧空间充足时预览侧边条应位于右侧")
	}
	if layout.ControlAbove {
		t.Fatalf("底侧空间充足时控制条应位于选区下方")
	}
	if layout.PreviewStrip.Width != ScrollPreviewStripWidth {
		t.Fatalf("预览侧边条宽度应为 %d，实际为 %d", ScrollPreviewStripWidth, layout.PreviewStrip.Width)
	}
	if layout.PreviewStrip.X != 300+520+ScrollHUDGap {
		t.Fatalf("预览侧边条 X=%d 不符合预期", layout.PreviewStrip.X)
	}
	if layout.ControlBar.Y != 140+460+ScrollHUDGap {
		t.Fatalf("控制条 Y=%d 不符合预期", layout.ControlBar.Y)
	}

	// 2. 贴近屏幕右下角选区：预览侧边条自动左翻，控制条自动上翻。
	edgeLayout := ComputeScrollHUDLayout(1440, 900, Rect{X: 920, Y: 520, Width: 480, Height: 360}, 411)
	if !edgeLayout.PreviewOnLeft {
		t.Fatalf("右侧空间不足时预览侧边条应自动翻转至选区左侧")
	}
	if !edgeLayout.ControlAbove {
		t.Fatalf("底侧空间不足时控制条应自动翻转至选区上方")
	}
	if edgeLayout.PreviewStrip.X < ScrollHUDSafeMargin || edgeLayout.ControlBar.Y < ScrollHUDSafeMargin {
		t.Fatalf("翻转后 HUD 越界: %+v", edgeLayout)
	}
}

func TestScrollCaptureOverlayControllerLifecycleAndInputRegion(t *testing.T) {
	var createdOpts []mygo.WindowOptions
	var lastWin *mockScrollNativeWindow
	closedCount := 0

	ctrl := NewScrollCaptureOverlayController(ScrollCaptureOverlayOptions{
		WindowFactory: func(opts mygo.WindowOptions) NativeWindow {
			createdOpts = append(createdOpts, opts)
			w := &mockScrollNativeWindow{
				overlayMockWindow: &overlayMockWindow{opts: opts},
			}
			lastWin = w
			return w
		},
		OnClosed: func() {
			closedCount++
		},
	})

	disp := maccapture.DisplayInfo{
		DisplayID:     "main",
		LogicalBounds: maccapture.ScreenRect{X: 0, Y: 0, Width: 1440, Height: 900},
		ScaleFactor:   2.0,
		IsPrimary:     true,
	}

	if err := ctrl.OpenForDisplay(disp, nil); err != nil {
		t.Fatalf("打开滚动长截图叠加窗失败: %v", err)
	}
	if !ctrl.IsOpen() {
		t.Fatalf("期望叠加窗处于打开状态")
	}
	if len(createdOpts) != 1 {
		t.Fatalf("期望创建 1 个窗口，实际 %d", len(createdOpts))
	}
	opts := createdOpts[0]
	if !opts.Frameless || !opts.Transparent || !opts.AlwaysOnTop || !opts.ContentProtection || opts.FullScreen || !opts.Panel {
		t.Fatalf("滚动叠加窗关键选项不合规: %+v", opts)
	}

	layout := ComputeScrollHUDLayout(1440, 900, Rect{X: 240, Y: 120, Width: 560, Height: 480}, 411)
	ctrl.ApplyCaptureInputRegion(layout)
	if len(lastWin.inputRegions) != 1 || len(lastWin.inputRegions[0]) != 2 {
		t.Fatalf("期望通过 SetInputRegion 下发 2 个响应矩形（预览条+控制条），实际: %+v", lastWin.inputRegions)
	}
	if lastWin.inputRegions[0][0].Width != layout.PreviewStrip.Width || lastWin.inputRegions[0][1].Height != layout.ControlBar.Height {
		t.Fatalf("下发输入区尺寸与 HUD 布局不一致: got=%+v layout=%+v", lastWin.inputRegions[0], layout)
	}
	if gotRegion := ctrl.InputRegion(); len(gotRegion) != 2 {
		t.Fatalf("控制器应记录 2 个输入矩形，实际 %d", len(gotRegion))
	}

	ctrl.ClearInputRegion()
	if len(lastWin.inputRegions) != 2 || lastWin.inputRegions[1] != nil {
		t.Fatalf("ClearInputRegion 应传入 nil 恢复全窗口输入，实际: %+v", lastWin.inputRegions)
	}

	ctrl.Close()
	if ctrl.IsOpen() || closedCount != 1 {
		t.Fatalf("关闭后状态或回调异常: open=%v closedCount=%d", ctrl.IsOpen(), closedCount)
	}
}

func TestNewImageViewerOptions(t *testing.T) {
	opts := NewImageViewerOptions("", mygo.VibrancyHUD, nil)
	if !opts.Frameless || !opts.Transparent || !opts.AlwaysOnTop || opts.FullScreen {
		t.Fatalf("看图窗基础无边框置顶属性不符合规范: %+v", opts)
	}
	if opts.CornerRadius != DefaultFloatingSheetCornerRadius {
		t.Fatalf("看图窗圆角应为 %d，实际 %d", DefaultFloatingSheetCornerRadius, opts.CornerRadius)
	}
	if opts.Width != DefaultImageViewerWidth || opts.Height != DefaultImageViewerHeight {
		t.Fatalf("看图窗默认尺寸异常: %dx%d", opts.Width, opts.Height)
	}
	if opts.MinWidth != DefaultImageViewerMinWidth || opts.MinHeight != DefaultImageViewerMinHeight {
		t.Fatalf("看图窗最小尺寸保护异常: %dx%d", opts.MinWidth, opts.MinHeight)
	}
}
