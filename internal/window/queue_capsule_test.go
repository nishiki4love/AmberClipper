package window

import (
	"testing"

	"github.com/egoist/mygo"
)

func TestComputeQueueCapsuleBounds(t *testing.T) {
	wa := Rect{X: 0, Y: 28, Width: 1440, Height: 820}

	// 右侧收起态：宽 320 高 44，距右边与底边 16px。
	rightCol := ComputeQueueCapsuleBounds(wa, QueueAnchorRight, false)
	if rightCol.Width != QueueCapsuleCollapsedWidth || rightCol.Height != QueueCapsuleCollapsedHeight {
		t.Fatalf("收起态尺寸异常: %+v", rightCol)
	}
	if rightCol.Right() != wa.Right()-QueueCapsuleEdgeMargin || rightCol.Bottom() != wa.Bottom()-QueueCapsuleEdgeMargin {
		t.Fatalf("右侧收起态贴边留白异常: %+v", rightCol)
	}

	// 右侧展开态：宽 336 高 400，仍贴靠右底边 16px。
	rightExp := ComputeQueueCapsuleBounds(wa, QueueAnchorRight, true)
	if rightExp.Width != QueueCapsuleExpandedWidth || rightExp.Height != QueueCapsuleExpandedHeight {
		t.Fatalf("展开态尺寸异常: %+v", rightExp)
	}
	if rightExp.Right() != wa.Right()-QueueCapsuleEdgeMargin || rightExp.Bottom() != wa.Bottom()-QueueCapsuleEdgeMargin {
		t.Fatalf("右侧展开态贴边留白异常: %+v", rightExp)
	}

	// 底部展开态：水平居中，距底边 16px。
	bottomExp := ComputeQueueCapsuleBounds(wa, QueueAnchorBottom, true)
	if bottomExp.X != wa.X+(wa.Width-bottomExp.Width)/2 || bottomExp.Bottom() != wa.Bottom()-QueueCapsuleEdgeMargin {
		t.Fatalf("底部停靠居中定位异常: %+v", bottomExp)
	}

	// 极小工作区安全钳制，绝不溢出工作区。
	tiny := Rect{X: 100, Y: 50, Width: 260, Height: 220}
	clamped := ComputeQueueCapsuleBounds(tiny, QueueAnchorRight, true)
	if clamped.Width > tiny.Width-QueueCapsuleEdgeMargin*2 || clamped.Height > tiny.Height-QueueCapsuleEdgeMargin*2 {
		t.Fatalf("极小屏应钳制尺寸避免越界: %+v", clamped)
	}
}

func TestQueueCapsuleControllerLifecycleAndOptions(t *testing.T) {
	primary := ScreenInfo{
		DisplayID:     1,
		Bounds:        Rect{X: 0, Y: 0, Width: 1440, Height: 900},
		VisibleBounds: Rect{X: 0, Y: 28, Width: 1440, Height: 820},
		ScaleFactor:   2.0,
		IsPrimary:     true,
	}
	sp := &mockScreenProvider{
		screens: []ScreenInfo{primary},
		cursor:  Point{X: 400, Y: 400},
	}

	var createdOpts []mygo.WindowOptions
	var mockWin *overlayMockWindow
	hideHits := 0

	ctrl := NewQueueCapsuleController(QueueCapsuleOptions{
		Anchor:            QueueAnchorRight,
		ContentProtection: true,
		ScreenProvider:    sp,
		WindowFactory: func(opts mygo.WindowOptions) NativeWindow {
			createdOpts = append(createdOpts, opts)
			mockWin = &overlayMockWindow{opts: opts}
			return mockWin
		},
		OnClosed: func() {
			hideHits++
		},
	})
	defer ctrl.Destroy()

	opts := ctrl.WindowOptions()
	if !opts.Frameless || !opts.Transparent || !opts.AlwaysOnTop || !opts.Panel || !opts.ContentProtection || opts.FullScreen {
		t.Fatalf("队列胶囊窗口关键参数不合规: %+v", opts)
	}
	if opts.CornerRadius != QueueCapsuleCornerRadius {
		t.Fatalf("队列胶囊圆角应为 %d，实际 %d", QueueCapsuleCornerRadius, opts.CornerRadius)
	}

	// Show 应走 ShowInactive 不抢占焦点。
	b := ctrl.Show()
	if !ctrl.IsVisible() || len(createdOpts) != 1 || mockWin.showInactiveCount != 1 || mockWin.showCount != 0 {
		t.Fatalf("Show 应非激活弹出: vis=%v showInactive=%d show=%d", ctrl.IsVisible(), mockWin.showInactiveCount, mockWin.showCount)
	}
	if b.Width != QueueCapsuleCollapsedWidth || b.Height != QueueCapsuleCollapsedHeight {
		t.Fatalf("默认应为收起态尺寸: %+v", b)
	}

	// 切换展开态与底边停靠。
	expBounds := ctrl.SetExpanded(true)
	if !ctrl.IsExpanded() || expBounds.Width != QueueCapsuleExpandedWidth || expBounds.Height != QueueCapsuleExpandedHeight {
		t.Fatalf("展开态尺寸切换异常: %+v", expBounds)
	}
	botBounds := ctrl.SetAnchor(QueueAnchorBottom)
	if botBounds.X != primary.VisibleBounds.X+(primary.VisibleBounds.Width-botBounds.Width)/2 {
		t.Fatalf("切换底边停靠应水平居中: %+v", botBounds)
	}

	ctrl.SetContentProtection(false)
	ctrl.SetVibrancy(mygo.VibrancyHUD)
	ctrl.Hide()
	if ctrl.IsVisible() || hideHits != 1 {
		t.Fatalf("Hide 状态或回调异常: vis=%v hideHits=%d", ctrl.IsVisible(), hideHits)
	}
}

func TestNewTextWorkshopOptions(t *testing.T) {
	opts := NewTextWorkshopOptions("", mygo.VibrancyPopover, nil)
	if !opts.Frameless || !opts.Transparent || !opts.AlwaysOnTop || opts.FullScreen {
		t.Fatalf("文本工坊窗口基础属性不符合无边框毛玻璃规范: %+v", opts)
	}
	if opts.CornerRadius != DefaultFloatingSheetCornerRadius {
		t.Fatalf("文本工坊圆角应为 %d，实际 %d", DefaultFloatingSheetCornerRadius, opts.CornerRadius)
	}
	if opts.Width != DefaultTextWorkshopWidth || opts.Height != DefaultTextWorkshopHeight {
		t.Fatalf("文本工坊默认尺寸异常: %dx%d", opts.Width, opts.Height)
	}
	if opts.MinWidth != DefaultTextWorkshopMinWidth || opts.MinHeight != DefaultTextWorkshopMinHeight {
		t.Fatalf("文本工坊最小尺寸保护异常: %dx%d", opts.MinWidth, opts.MinHeight)
	}
}
