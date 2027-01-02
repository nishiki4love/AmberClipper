/**
 * @file internal/window/layout_test.go
 * @description 窗口吸附状态机、PanelController、TrayManager 与 ShortcutManager 的无 GUI 单元测试。
 */
package window

import (
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo"
)

/**
 * 构造典型的 1440×900 异形刘海 Retina 主屏（可见区避让顶部 38px 菜单栏与底部 52px 程序坞）。
 */
func testNotchPrimaryScreen() ScreenInfo {
	return ScreenInfo{
		DisplayID:     1,
		Name:          "Built-in Retina Display",
		Bounds:        Rect{X: 0, Y: 0, Width: 1440, Height: 900},
		VisibleBounds: Rect{X: 0, Y: 38, Width: 1440, Height: 810},
		ScaleFactor:   2.0,
		IsPrimary:     true,
	}
}

/**
 * 构造位于主屏右侧的 1920×1080 普通外接副屏（ScaleFactor = 1.0）。
 */
func testExternalRightScreen() ScreenInfo {
	return ScreenInfo{
		DisplayID:     2,
		Name:          "External 1080p",
		Bounds:        Rect{X: 1440, Y: 0, Width: 1920, Height: 1080},
		VisibleBounds: Rect{X: 1440, Y: 25, Width: 1920, Height: 1055},
		ScaleFactor:   1.0,
		IsPrimary:     false,
	}
}

/**
 * 构造位于主屏左侧的负坐标 2560×1440 外接副屏。
 */
func testExternalLeftScreen() ScreenInfo {
	return ScreenInfo{
		DisplayID:     3,
		Name:          "External 1440p Left",
		Bounds:        Rect{X: -2560, Y: 0, Width: 2560, Height: 1440},
		VisibleBounds: Rect{X: -2560, Y: 25, Width: 2560, Height: 1415},
		ScaleFactor:   2.0,
		IsPrimary:     false,
	}
}

func TestCenteredBoundsAndMinMaxClamping(t *testing.T) {
	t.Run("标准1440屏默认居中完整承载双件悬浮与3x2网格", func(t *testing.T) {
		screen := testNotchPrimaryScreen()
		sm := NewDockStateMachine(DefaultDockConfig(), []ScreenInfo{screen})
		st := sm.State()

		if st.Edge != DockCenter {
			t.Fatalf("期望初始停靠边为 center，实际为 %q", st.Edge)
		}
		if st.LayoutMode != LayoutGrid3x2 {
			t.Fatalf("期望居中排版模式为 grid_3x2，实际为 %q", st.LayoutMode)
		}
		// 1440×810 可见区下按期望尺寸 944×656 保障双件悬浮与 3×2 六卡网格零裁切。
		if st.Bounds.Width != DefaultCenterPreferredWidth {
			t.Fatalf("期望 1440 屏默认宽 %d，实际为 %d", DefaultCenterPreferredWidth, st.Bounds.Width)
		}
		if st.Bounds.Height != DefaultCenterPreferredHeight {
			t.Fatalf("期望可见高 810 屏默认高 %d，实际为 %d", DefaultCenterPreferredHeight, st.Bounds.Height)
		}
		expectedX := screen.VisibleBounds.X + (screen.VisibleBounds.Width-st.Bounds.Width)/2
		expectedY := screen.VisibleBounds.Y + (screen.VisibleBounds.Height-st.Bounds.Height)/2
		if st.Bounds.X != expectedX || st.Bounds.Y != expectedY {
			t.Fatalf("期望居中坐标 (%d,%d)，实际为 (%d,%d)", expectedX, expectedY, st.Bounds.X, st.Bounds.Y)
		}
	})

	t.Run("MacBookAir1470屏居中与底坞尺寸零裁切", func(t *testing.T) {
		air := ScreenInfo{
			DisplayID:     9,
			Bounds:        Rect{X: 0, Y: 0, Width: 1470, Height: 956},
			VisibleBounds: Rect{X: 0, Y: 67, Width: 1470, Height: 856},
			ScaleFactor:   2.0,
			IsPrimary:     true,
		}
		sm := NewDockStateMachine(DefaultDockConfig(), []ScreenInfo{air})
		b := sm.Bounds()
		if b.Width != 944 || b.Height != 656 {
			t.Fatalf("期望 1470×856 屏默认居中尺寸 944×656，实际为 %dx%d", b.Width, b.Height)
		}
		docked := sm.SnapToEdge(DockBottom, air.DisplayID)
		if docked.Bounds.Height != DefaultHorizontalHeight {
			t.Fatalf("期望底坞默认高 %d，实际为 %d", DefaultHorizontalHeight, docked.Bounds.Height)
		}
	})

	t.Run("超宽4K屏与16寸屏默认居中保持944x656标准尺寸", func(t *testing.T) {
		big := ScreenInfo{
			DisplayID:     10,
			Bounds:        Rect{X: 0, Y: 0, Width: 3840, Height: 2160},
			VisibleBounds: Rect{X: 0, Y: 25, Width: 3840, Height: 2100},
			ScaleFactor:   2.0,
			IsPrimary:     true,
		}
		sm := NewDockStateMachine(DefaultDockConfig(), []ScreenInfo{big})
		b := sm.Bounds()
		if b.Width != DefaultCenterPreferredWidth {
			t.Fatalf("期望默认居中保持标准宽 %d，实际为 %d", DefaultCenterPreferredWidth, b.Width)
		}
		if b.Height != DefaultCenterPreferredHeight {
			t.Fatalf("期望默认居中保持标准高 %d，实际为 %d", DefaultCenterPreferredHeight, b.Height)
		}

		mbp16 := ScreenInfo{
			DisplayID:     14,
			Bounds:        Rect{X: 0, Y: 0, Width: 1728, Height: 1117},
			VisibleBounds: Rect{X: 0, Y: 37, Width: 1728, Height: 1000},
			ScaleFactor:   2.0,
			IsPrimary:     true,
		}
		sm16 := NewDockStateMachine(DefaultDockConfig(), []ScreenInfo{mbp16})
		b16 := sm16.Bounds()
		if b16.Width != DefaultCenterPreferredWidth || b16.Height != DefaultCenterPreferredHeight {
			t.Fatalf("16 寸屏默认居中期望 %dx%d，实际为 %dx%d", DefaultCenterPreferredWidth, DefaultCenterPreferredHeight, b16.Width, b16.Height)
		}

		// 手动缩放仍允许放大并受 MaxWidth / MaxHeight 限制。
		resized := sm.Resize(Rect{X: 100, Y: 100, Width: 1600, Height: 1200})
		if resized.Bounds.Width != DefaultCenterMaxWidth || resized.Bounds.Height != DefaultCenterMaxHeight {
			t.Fatalf("手动放大期望受限于 %dx%d，实际为 %dx%d", DefaultCenterMaxWidth, DefaultCenterMaxHeight, resized.Bounds.Width, resized.Bounds.Height)
		}
	})

	t.Run("小屏按可见区钳制且手动缩放受MinWidth与MinHeight保护", func(t *testing.T) {
		small := ScreenInfo{
			DisplayID:     11,
			Bounds:        Rect{X: 0, Y: 0, Width: 1024, Height: 700},
			VisibleBounds: Rect{X: 0, Y: 24, Width: 1024, Height: 640},
			ScaleFactor:   1.0,
			IsPrimary:     true,
		}
		sm := NewDockStateMachine(DefaultDockConfig(), []ScreenInfo{small})
		b := sm.Bounds()
		if b.Width != DefaultCenterPreferredWidth {
			t.Fatalf("期望 1024 宽屏居中宽 %d，实际为 %d", DefaultCenterPreferredWidth, b.Width)
		}
		if b.Height != small.VisibleBounds.Height {
			t.Fatalf("期望 640 可见高屏钳制至工作区高 %d，实际为 %d", small.VisibleBounds.Height, b.Height)
		}
		resized := sm.Resize(Rect{X: 100, Y: 40, Width: 500, Height: 300})
		if resized.Bounds.Width != DefaultCenterMinWidth || resized.Bounds.Height != DefaultCenterMinHeight {
			t.Fatalf("手动缩小期望受限于 %dx%d，实际为 %dx%d", DefaultCenterMinWidth, DefaultCenterMinHeight, resized.Bounds.Width, resized.Bounds.Height)
		}
	})

	t.Run("极窄屏不溢出屏幕可见区", func(t *testing.T) {
		tiny := ScreenInfo{
			DisplayID:     12,
			VisibleBounds: Rect{X: 0, Y: 20, Width: 600, Height: 420},
			ScaleFactor:   1.0,
			IsPrimary:     true,
		}
		sm := NewDockStateMachine(DefaultDockConfig(), []ScreenInfo{tiny})
		b := sm.Bounds()
		if b.Width > tiny.VisibleBounds.Width || b.Height > tiny.VisibleBounds.Height {
			t.Fatalf("极窄屏居中窗口越界：%#v 超出 %#v", b, tiny.VisibleBounds)
		}
	})
}

func TestFourEdgeSnapDetectionAndPreview(t *testing.T) {
	screen := testNotchPrimaryScreen()
	wa := screen.VisibleBounds
	sm := NewDockStateMachine(DefaultDockConfig(), []ScreenInfo{screen})

	cases := []struct {
		name           string
		nearBounds     Rect
		farBounds      Rect
		expectedEdge   DockEdge
		expectedLayout PanelLayoutMode
		checkTarget    func(t *testing.T, target Rect)
	}{
		{
			name:           "左边缘24px触发吸附与25px不触发",
			nearBounds:     Rect{X: wa.X + 24, Y: wa.Y + 120, Width: 864, Height: 502},
			farBounds:      Rect{X: wa.X + 25, Y: wa.Y + 120, Width: 864, Height: 502},
			expectedEdge:   DockLeft,
			expectedLayout: LayoutDrawerList,
			checkTarget: func(t *testing.T, target Rect) {
				if target.Width != DefaultSideWidth {
					t.Fatalf("左吸附宽期望 %d，实际 %d", DefaultSideWidth, target.Width)
				}
				if target.Height != wa.Height-DefaultSideMargin*2 {
					t.Fatalf("左吸附高期望 %d，实际 %d", wa.Height-DefaultSideMargin*2, target.Height)
				}
				if target.X != wa.X+DefaultSideEdgeInset {
					t.Fatalf("左吸附 X 期望 %d，实际 %d", wa.X+DefaultSideEdgeInset, target.X)
				}
			},
		},
		{
			name:           "右边缘24px触发吸附与25px不触发",
			nearBounds:     Rect{X: wa.Right() - 24 - 864, Y: wa.Y + 120, Width: 864, Height: 502},
			farBounds:      Rect{X: wa.Right() - 25 - 864, Y: wa.Y + 120, Width: 864, Height: 502},
			expectedEdge:   DockRight,
			expectedLayout: LayoutDrawerList,
			checkTarget: func(t *testing.T, target Rect) {
				if target.Width != DefaultSideWidth {
					t.Fatalf("右吸附宽期望 %d，实际 %d", DefaultSideWidth, target.Width)
				}
				if target.Right() != wa.Right()-DefaultSideEdgeInset {
					t.Fatalf("右吸附右边界期望 %d，实际 %d", wa.Right()-DefaultSideEdgeInset, target.Right())
				}
			},
		},
		{
			name:           "上边缘24px触发吸附与25px不触发",
			nearBounds:     Rect{X: wa.X + 240, Y: wa.Y + 24, Width: 864, Height: 502},
			farBounds:      Rect{X: wa.X + 240, Y: wa.Y + 25, Width: 864, Height: 502},
			expectedEdge:   DockTop,
			expectedLayout: LayoutGallery5,
			checkTarget: func(t *testing.T, target Rect) {
				if target.Height != DefaultHorizontalHeight {
					t.Fatalf("上吸附高期望 %d，实际 %d", DefaultHorizontalHeight, target.Height)
				}
				if target.Width != wa.Width-DefaultHorizontalMargin*2 {
					t.Fatalf("上吸附宽期望 %d，实际 %d", wa.Width-DefaultHorizontalMargin*2, target.Width)
				}
				if target.Y != wa.Y+DefaultHorizontalEdgeGap {
					t.Fatalf("上吸附 Y 期望 %d，实际 %d", wa.Y+DefaultHorizontalEdgeGap, target.Y)
				}
			},
		},
		{
			name:           "下边缘24px触发吸附与25px不触发",
			nearBounds:     Rect{X: wa.X + 240, Y: wa.Bottom() - 24 - 502, Width: 864, Height: 502},
			farBounds:      Rect{X: wa.X + 240, Y: wa.Bottom() - 25 - 502, Width: 864, Height: 502},
			expectedEdge:   DockBottom,
			expectedLayout: LayoutGallery5,
			checkTarget: func(t *testing.T, target Rect) {
				if target.Height != DefaultHorizontalHeight {
					t.Fatalf("下吸附高期望 %d，实际 %d", DefaultHorizontalHeight, target.Height)
				}
				if target.Bottom() != wa.Bottom()-DefaultHorizontalEdgeGap {
					t.Fatalf("下吸附底边期望 %d，实际 %d", wa.Bottom()-DefaultHorizontalEdgeGap, target.Bottom())
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			previewFar := sm.DetectSnap(tc.farBounds, nil)
			if previewFar.Active {
				t.Fatalf("距边缘 25px 不应触发吸附预览，实际触发了 %q", previewFar.Edge)
			}

			previewNear := sm.DetectSnap(tc.nearBounds, nil)
			if !previewNear.Active {
				t.Fatalf("距边缘 24px 应当触发吸附预览")
			}
			if previewNear.Edge != tc.expectedEdge {
				t.Fatalf("期望吸附边 %q，实际 %q", tc.expectedEdge, previewNear.Edge)
			}
			if previewNear.LayoutMode != tc.expectedLayout {
				t.Fatalf("期望布局模式 %q，实际 %q", tc.expectedLayout, previewNear.LayoutMode)
			}
			tc.checkTarget(t, previewNear.TargetBounds)

			// 模拟松手提交吸附。
			snap := sm.OnDragEnd(tc.nearBounds, nil)
			if snap.Edge != tc.expectedEdge || snap.LayoutMode != tc.expectedLayout {
				t.Fatalf("松手后状态不匹配：edge=%q layout=%q", snap.Edge, snap.LayoutMode)
			}
			if snap.Bounds != previewNear.TargetBounds {
				t.Fatalf("松手后窗口边界 %#v 与预览框 %#v 不一致", snap.Bounds, previewNear.TargetBounds)
			}
			// 复原居中进入下一子用例。
			sm.ResetToCenter(nil)
		})
	}
}

func TestDetachThresholdAndRestoreFloatingSize(t *testing.T) {
	screen := testNotchPrimaryScreen()
	sm := NewDockStateMachine(DefaultDockConfig(), []ScreenInfo{screen})

	// 先自定义一个记忆的悬浮尺寸（940x560）。
	custom := sm.Resize(Rect{X: 250, Y: 140, Width: 940, Height: 560})
	if custom.FloatingWidth != 940 || custom.FloatingHeight != 560 {
		t.Fatalf("未能记忆自定义悬浮尺寸：got %dx%d", custom.FloatingWidth, custom.FloatingHeight)
	}

	// 测试四边吸附后的 32px 脱离阈值。
	edges := []struct {
		edge       DockEdge
		stayRect   func(b Rect) Rect
		detachRect func(b Rect) Rect
	}{
		{
			edge: DockLeft,
			stayRect: func(b Rect) Rect {
				b.X += 32
				return b
			},
			detachRect: func(b Rect) Rect {
				b.X += 33
				return b
			},
		},
		{
			edge: DockRight,
			stayRect: func(b Rect) Rect {
				b.X -= 32
				return b
			},
			detachRect: func(b Rect) Rect {
				b.X -= 33
				return b
			},
		},
		{
			edge: DockTop,
			stayRect: func(b Rect) Rect {
				b.Y += 32
				return b
			},
			detachRect: func(b Rect) Rect {
				b.Y += 33
				return b
			},
		},
		{
			edge: DockBottom,
			stayRect: func(b Rect) Rect {
				b.Y -= 32
				return b
			},
			detachRect: func(b Rect) Rect {
				b.Y -= 33
				return b
			},
		},
	}

	for _, tc := range edges {
		t.Run("脱离阈值_"+string(tc.edge), func(t *testing.T) {
			docked := sm.SnapToEdge(tc.edge, screen.DisplayID)
			if docked.Edge != tc.edge {
				t.Fatalf("期望吸附到 %q，实际 %q", tc.edge, docked.Edge)
			}

			// 拖离正好 32px：仍在阈值内，不解除吸附。
			_, detached := sm.OnDragMove(tc.stayRect(docked.Bounds), nil)
			if detached || sm.Edge() != tc.edge {
				t.Fatalf("拖离 32px 不应解除吸附：detached=%v edge=%q", detached, sm.Edge())
			}
			// 32px 内松手应弹回贴边原位。
			snappedBack := sm.OnDragEnd(tc.stayRect(docked.Bounds), nil)
			if snappedBack.Edge != tc.edge || snappedBack.Bounds != docked.Bounds {
				t.Fatalf("32px 内松手应贴回原边：got edge=%q bounds=%#v", snappedBack.Edge, snappedBack.Bounds)
			}

			// 拖离 33px（> 32px）：解除吸附并恢复记忆的 940x560 悬浮尺寸与 grid_3x2 布局。
			_, detached = sm.OnDragMove(tc.detachRect(docked.Bounds), nil)
			if !detached {
				t.Fatalf("拖离 33px 应当解除吸附")
			}
			st := sm.State()
			if st.Edge != DockCenter || st.LayoutMode != LayoutGrid3x2 {
				t.Fatalf("解除吸附后期望 center + grid_3x2，实际 %q + %q", st.Edge, st.LayoutMode)
			}
			if st.Bounds.Width != 940 || st.Bounds.Height != 560 {
				t.Fatalf("解除吸附后期望恢复记忆悬浮尺寸 940x560，实际 %dx%d", st.Bounds.Width, st.Bounds.Height)
			}
		})
	}
}

func TestDockedResizeBoundsClamping(t *testing.T) {
	screen := testNotchPrimaryScreen()
	sm := NewDockStateMachine(DefaultDockConfig(), []ScreenInfo{screen})

	sm.SnapToEdge(DockLeft, screen.DisplayID)
	r1 := sm.Resize(Rect{X: 16, Y: 54, Width: 200, Height: 700})
	if r1.Bounds.Width != DefaultSideMinWidth {
		t.Fatalf("左吸附最小宽度应裁剪至 %d，实际 %d", DefaultSideMinWidth, r1.Bounds.Width)
	}
	r2 := sm.Resize(Rect{X: 16, Y: 54, Width: 800, Height: 700})
	if r2.Bounds.Width != DefaultSideMaxWidth {
		t.Fatalf("左吸附最大宽度应裁剪至 %d，实际 %d", DefaultSideMaxWidth, r2.Bounds.Width)
	}

	sm.SnapToEdge(DockBottom, screen.DisplayID)
	r3 := sm.Resize(Rect{X: 16, Y: 500, Width: 1408, Height: 120})
	if r3.Bounds.Height != DefaultHorizontalMinH {
		t.Fatalf("下吸附最小高度应裁剪至 %d，实际 %d", DefaultHorizontalMinH, r3.Bounds.Height)
	}
	r4 := sm.Resize(Rect{X: 16, Y: 200, Width: 1408, Height: 700})
	if r4.Bounds.Height != DefaultHorizontalMaxH {
		t.Fatalf("下吸附最大高度应裁剪至 %d，实际 %d", DefaultHorizontalMaxH, r4.Bounds.Height)
	}
}

func TestDualScreenRetinaSwitchingAndResetToCenter(t *testing.T) {
	primary := testNotchPrimaryScreen()
	right := testExternalRightScreen()
	left := testExternalLeftScreen()

	sm := NewDockStateMachine(DefaultDockConfig(), []ScreenInfo{primary, right, left})

	// 1. 验证 Retina 2x 与普通 1x 屏幕物理像素换算。
	physPrimary := primary.ToPhysicalRect(Rect{X: 100, Y: 50, Width: 380, Height: 778})
	if physPrimary.Width != 760 || physPrimary.Height != 1556 {
		t.Fatalf("Retina 2x 物理换算错误：%#v", physPrimary)
	}
	physRight := right.ToPhysicalRect(Rect{X: 1500, Y: 50, Width: 380, Height: 778})
	if physRight.Width != 380 || physRight.Height != 778 {
		t.Fatalf("1x 屏物理换算错误：%#v", physRight)
	}

	// 2. 从主屏跨屏拖动至右侧 1080p 副屏右边缘 10px 处并松手吸附。
	cursorOnRight := Point{X: right.VisibleBounds.Right() - 10, Y: 300}
	dragRight := Rect{X: right.VisibleBounds.Right() - 10 - 864, Y: 200, Width: 864, Height: 502}
	preview, _ := sm.OnDragMove(dragRight, &cursorOnRight)
	if !preview.Active || preview.DisplayID != right.DisplayID || preview.Edge != DockRight {
		t.Fatalf("跨屏拖动到副屏右侧应命中副屏右吸附，实际 %#v", preview)
	}
	committed := sm.OnDragEnd(dragRight, &cursorOnRight)
	if committed.DisplayID != right.DisplayID || committed.Edge != DockRight || committed.LayoutMode != LayoutDrawerList {
		t.Fatalf("副屏右吸附提交状态错误：%#v", committed)
	}

	// 3. 光标移至左侧负坐标副屏后按 ⌘\ / 双击复位居中。
	cursorOnLeft := Point{X: -1200, Y: 500}
	reset := sm.ResetToCenter(&cursorOnLeft)
	if reset.DisplayID != left.DisplayID || reset.Edge != DockCenter || reset.LayoutMode != LayoutGrid3x2 {
		t.Fatalf("复位居中未跟随左侧负坐标副屏：%#v", reset)
	}
	if reset.Bounds.X >= 0 {
		t.Fatalf("负坐标副屏居中 X 应当小于 0，实际 %d", reset.Bounds.X)
	}
	if reset.Bounds.Width != DefaultCenterPreferredWidth {
		t.Fatalf("2560 副屏复位居中宽度应保持标准宽 %d，实际 %d", DefaultCenterPreferredWidth, reset.Bounds.Width)
	}
}

func TestReconcileScreensOnExternalMonitorDisconnectAndOutOfBounds(t *testing.T) {
	primary := testNotchPrimaryScreen()
	right := testExternalRightScreen()

	t.Run("外接屏断开后自动复位至主屏居中", func(t *testing.T) {
		sm := NewDockStateMachine(DefaultDockConfig(), []ScreenInfo{primary, right})
		sm.SnapToEdge(DockBottom, right.DisplayID)
		if sm.DisplayID() != right.DisplayID || sm.Edge() != DockBottom {
			t.Fatalf("前置条件失败：未能停靠在外接屏底部")
		}

		// 外接屏断开，仅剩主屏。
		snap, changed := sm.ReconcileScreens([]ScreenInfo{primary})
		if !changed {
			t.Fatalf("外接屏断开后 ReconcileScreens 应报告 changed=true")
		}
		if snap.DisplayID != primary.DisplayID || snap.Edge != DockCenter || snap.LayoutMode != LayoutGrid3x2 {
			t.Fatalf("外接屏断开后应复位主屏居中，实际 %#v", snap)
		}
		expected := sm.DefaultCenteredBounds(primary)
		if snap.Bounds != expected {
			t.Fatalf("期望复位坐标 %#v，实际 %#v", expected, snap.Bounds)
		}
	})

	t.Run("记忆坐标完全越出所有屏幕时复位主屏居中", func(t *testing.T) {
		sm := NewDockStateMachine(DefaultDockConfig(), []ScreenInfo{primary})
		stale := DockSnapshot{
			Edge:           DockCenter,
			DisplayID:      primary.DisplayID,
			Bounds:         Rect{X: 4800, Y: 2400, Width: 900, Height: 520},
			FloatingWidth:  900,
			FloatingHeight: 520,
		}
		snap, changed := sm.RestoreSnapshot(stale)
		if !changed {
			t.Fatalf("越界快照恢复时应触发自动复位")
		}
		if snap.DisplayID != primary.DisplayID || snap.Edge != DockCenter {
			t.Fatalf("越界快照应复位主屏居中，实际 %#v", snap)
		}
		if snap.Bounds.IntersectArea(primary.VisibleBounds) <= 0 {
			t.Fatalf("复位后窗口应位于主屏可见区内，实际 %#v", snap.Bounds)
		}
	})
}

// ---------- 控制器、托盘与快捷键无 GUI 单元测试 ----------

type mockNativeWindow struct {
	opts              mygo.WindowOptions
	visible           bool
	bounds            Rect
	minW, minH        int
	maxW, maxH        int
	opacity           float64
	contentProtection bool
	alwaysOnTop       bool
	vibrancy          mygo.Vibrancy
	destroyed         bool
	showCount         int
	hideCount         int
	syncDelegates     bool

	onMove   func()
	onResize func()
	onBlur   func()
	onClose  func(quitting bool) bool
}

func (m *mockNativeWindow) Show()         { m.visible = true; m.showCount++ }
func (m *mockNativeWindow) ShowInactive() { m.visible = true }
func (m *mockNativeWindow) Hide() {
	m.visible = false
	m.hideCount++
	if m.syncDelegates && m.onBlur != nil {
		m.onBlur()
	}
}
func (m *mockNativeWindow) Focus() {}
func (m *mockNativeWindow) IsVisible() bool {
	return m.visible
}
func (m *mockNativeWindow) Bounds() Rect { return m.bounds }
func (m *mockNativeWindow) SetBounds(r Rect) {
	m.bounds = r
	if m.syncDelegates {
		if m.onMove != nil {
			m.onMove()
		}
		if m.onResize != nil {
			m.onResize()
		}
	}
}
func (m *mockNativeWindow) SetMinimumSize(w, h int)     { m.minW, m.minH = w, h }
func (m *mockNativeWindow) SetMaximumSize(w, h int)     { m.maxW, m.maxH = w, h }
func (m *mockNativeWindow) SetOpacity(v float64)        { m.opacity = v }
func (m *mockNativeWindow) SetContentProtection(v bool) { m.contentProtection = v }
func (m *mockNativeWindow) SetAlwaysOnTop(v bool)       { m.alwaysOnTop = v }
func (m *mockNativeWindow) SetVibrancy(v mygo.Vibrancy) { m.vibrancy = v }
func (m *mockNativeWindow) OnMove(fn func()) func()     { m.onMove = fn; return func() { m.onMove = nil } }
func (m *mockNativeWindow) OnResize(fn func()) func() {
	m.onResize = fn
	return func() { m.onResize = nil }
}
func (m *mockNativeWindow) OnBlur(fn func()) func() { m.onBlur = fn; return func() { m.onBlur = nil } }
func (m *mockNativeWindow) OnClose(fn func(bool) bool) func() {
	m.onClose = fn
	return func() { m.onClose = nil }
}
func (m *mockNativeWindow) Update(fn func()) { fn() }
func (m *mockNativeWindow) Destroy()         { m.destroyed = true; m.visible = false }

type mockScreenProvider struct {
	screens   []ScreenInfo
	cursor    Point
	onChanged func()
}

func (p *mockScreenProvider) Screens() []ScreenInfo { return cloneScreens(p.screens) }
func (p *mockScreenProvider) CursorPoint() Point    { return p.cursor }
func (p *mockScreenProvider) OnDisplaysChanged(fn func()) func() {
	p.onChanged = fn
	return func() { p.onChanged = nil }
}

type mockFocusRestorer struct {
	captured int
	restored int
}

func (f *mockFocusRestorer) CaptureFrontmostApp() { f.captured++ }
func (f *mockFocusRestorer) RestoreFrontmostApp() { f.restored++ }

func TestPanelControllerLifecycleDockingAndProtection(t *testing.T) {
	primary := testNotchPrimaryScreen()
	right := testExternalRightScreen()
	screenProv := &mockScreenProvider{
		screens: []ScreenInfo{primary, right},
		cursor:  Point{X: 400, Y: 300},
	}
	focus := &mockFocusRestorer{}

	var createdWin *mockNativeWindow
	var lastPreview SnapPreview
	var stateEvents []DockSnapshot

	ctrl := NewPanelController(PanelOptions{
		WindowFactory: func(opts mygo.WindowOptions) NativeWindow {
			createdWin = &mockNativeWindow{
				opts:              opts,
				bounds:            Rect{X: opts.Position.X, Y: opts.Position.Y, Width: opts.Width, Height: opts.Height},
				opacity:           opts.Opacity,
				contentProtection: opts.ContentProtection,
				alwaysOnTop:       opts.AlwaysOnTop,
				vibrancy:          opts.Vibrancy,
			}
			return createdWin
		},
		ScreenProvider: screenProv,
		FocusRestorer:  focus,
		OnSnapPreview: func(p SnapPreview) {
			lastPreview = p
		},
		OnStateChange: func(snap DockSnapshot) {
			stateEvents = append(stateEvents, snap)
		},
	})
	defer ctrl.Destroy()

	// 校验 WindowOptions 真实 MyGo 字段。
	wOpts := ctrl.WindowOptions()
	if !wOpts.Panel || !wOpts.Frameless || !wOpts.Transparent || !wOpts.AlwaysOnTop || !wOpts.ContentProtection {
		t.Fatalf("Panel 窗口关键标志位不符合要求：%#v", wOpts)
	}
	if wOpts.Vibrancy != mygo.VibrancyPopover {
		t.Fatalf("默认毛玻璃材质期望 VibrancyPopover，实际 %q", wOpts.Vibrancy)
	}
	if wOpts.CornerRadius != 20 {
		t.Fatalf("默认圆角期望 20，实际 %d", wOpts.CornerRadius)
	}

	// 预热创建隐藏窗，再热呼出。
	ctrl.WarmUp()
	if createdWin == nil || createdWin.visible {
		t.Fatalf("WarmUp 应以隐藏态创建窗口")
	}

	ctrl.Show()
	if !ctrl.IsVisible() || !createdWin.visible || focus.captured != 1 {
		t.Fatalf("Show 后状态异常：visible=%v captured=%d", ctrl.IsVisible(), focus.captured)
	}

	// 拖动靠近右侧边缘并松手，检查预览与窗口边界实时联动。
	preview := ctrl.HandleDragMove(Rect{X: primary.VisibleBounds.Right() - 12 - 864, Y: 100, Width: 864, Height: 502}, &Point{X: 1430, Y: 200})
	if !preview.Active || preview.Edge != DockRight || !lastPreview.Active {
		t.Fatalf("拖动贴近右边缘应触发预览框：%#v", preview)
	}
	snapped := ctrl.HandleDragEnd(Rect{X: primary.VisibleBounds.Right() - 12 - 864, Y: 100, Width: 864, Height: 502}, &Point{X: 1430, Y: 200})
	if snapped.Edge != DockRight || createdWin.bounds != snapped.Bounds {
		t.Fatalf("松手后原生窗口边界未同步：%#v vs %#v", createdWin.bounds, snapped.Bounds)
	}

	// 固定态失焦不隐藏；取消固定后失焦自动隐藏并恢复原前台焦点。
	ctrl.SetPinned(true)
	createdWin.onBlur()
	if !ctrl.IsVisible() {
		t.Fatalf("固定状态下失焦不应隐藏主面板")
	}
	ctrl.SetPinned(false)
	createdWin.onBlur()
	if ctrl.IsVisible() || focus.restored != 1 {
		t.Fatalf("未固定态失焦应隐藏面板并归还前台焦点：visible=%v restored=%d", ctrl.IsVisible(), focus.restored)
	}

	// 关闭按钮在非退出时拦截并转为隐藏，应用退出时放行关闭。
	ctrl.Show()
	if prevented := createdWin.onClose(false); !prevented || ctrl.IsVisible() {
		t.Fatalf("普通关闭应拦截并改为隐藏面板")
	}
	if prevented := createdWin.onClose(true); prevented {
		t.Fatalf("应用退出时不应拦截窗口关闭")
	}

	// 防录屏开关与不透明度裁剪。
	ctrl.SetContentProtection(false)
	if ctrl.ContentProtection() || createdWin.contentProtection {
		t.Fatalf("防录屏开关关闭失败")
	}
	ctrl.SetContentProtection(true)
	if !ctrl.ContentProtection() || !createdWin.contentProtection {
		t.Fatalf("防录屏开关重新开启失败")
	}
	if got := ctrl.SetOpacity(0.2); got != MinPanelOpacity || createdWin.opacity != MinPanelOpacity {
		t.Fatalf("不透明度下限裁剪失败：got=%v", got)
	}

	// 切到副屏后模拟外接屏断开，触发 OnDisplaysChanged 自动复位主屏居中。
	screenProv.cursor = Point{X: 2000, Y: 400}
	ctrl.ResetToCenter()
	if ctrl.State().DisplayID != right.DisplayID {
		t.Fatalf("ResetToCenter 应切到光标所在副屏")
	}
	screenProv.screens = []ScreenInfo{primary}
	screenProv.onChanged()
	if ctrl.State().DisplayID != primary.DisplayID || ctrl.State().Edge != DockCenter {
		t.Fatalf("外接屏断开后未自动复位至主屏居中：%#v", ctrl.State())
	}
	if len(stateEvents) == 0 {
		t.Fatalf("应收到状态变更回调")
	}
}

type mockNativeTray struct {
	opts                mygo.TrayOptions
	visible             bool
	destroyed           bool
	syncVisibleCallback bool
	onVisibleChange     func(bool)
}

func (t *mockNativeTray) SetMenu(m *mygo.Menu) { t.opts.Menu = m }
func (t *mockNativeTray) SetVisible(v bool) {
	t.visible = v
	if t.syncVisibleCallback && t.onVisibleChange != nil {
		t.onVisibleChange(v)
	}
}
func (t *mockNativeTray) Visible() bool                           { return t.visible }
func (t *mockNativeTray) SetToolTip(tip string)                   { t.opts.ToolTip = tip }
func (t *mockNativeTray) SetTitle(title string)                   { t.opts.Title = title }
func (t *mockNativeTray) SetIcon(png []byte, template bool) error { return nil }
func (t *mockNativeTray) OnVisibleChange(fn func(bool)) func() {
	t.onVisibleChange = fn
	return func() { t.onVisibleChange = nil }
}
func (t *mockNativeTray) Destroy() { t.destroyed = true }

func TestTrayManagerMenuStructureAndVisibilityToggle(t *testing.T) {
	var rawTray *mockNativeTray
	var areaCount, repeatCount, scrollCount, openCount, prefCount, updateCount, quitCount int
	var delaySeconds []int
	var safeBlurStates []bool
	var visEvents []bool

	tm, err := NewTrayManager(TrayOptions{
		Actions: TrayActions{
			OnCaptureArea:       func() { areaCount++ },
			OnCaptureDelayed:    func(s int) { delaySeconds = append(delaySeconds, s) },
			OnCaptureRepeat:     func() { repeatCount++ },
			OnCaptureScroll:     func() { scrollCount++ },
			OnOpenClipboard:     func() { openCount++ },
			OnToggleSafeBlur:    func(v bool) { safeBlurStates = append(safeBlurStates, v) },
			OnOpenPreferences:   func() { prefCount++ },
			OnCheckUpdates:      func() { updateCount++ },
			OnQuit:              func() { quitCount++ },
			OnVisibilityChanged: func(v bool) { visEvents = append(visEvents, v) },
		},
		Factory: func(opts mygo.TrayOptions) (NativeTray, error) {
			rawTray = &mockNativeTray{opts: opts, visible: true, syncVisibleCallback: true}
			return rawTray, nil
		},
	})
	if err != nil {
		t.Fatalf("NewTrayManager 失败：%v", err)
	}
	defer tm.Destroy()

	menu := tm.Menu()
	requiredIDs := []string{
		TrayItemCaptureArea,
		TrayItemCaptureDelayed,
		TrayItemCaptureDelay3s,
		TrayItemCaptureDelay5s,
		TrayItemCaptureRepeat,
		TrayItemCaptureScroll,
		TrayItemOpenClipboard,
		TrayItemSafeBlur,
		TrayItemPreferences,
		TrayItemCheckUpdates,
		TrayItemQuit,
	}
	for _, id := range requiredIDs {
		if menu.ItemByID(id) == nil {
			t.Fatalf("托盘菜单缺少必需项 %q", id)
		}
	}

	// 逐项触发菜单回调并断言钩子接通。
	menu.ItemByID(TrayItemCaptureArea).Click(menu.ItemByID(TrayItemCaptureArea), nil)
	menu.ItemByID(TrayItemCaptureDelay3s).Click(menu.ItemByID(TrayItemCaptureDelay3s), nil)
	menu.ItemByID(TrayItemCaptureDelay5s).Click(menu.ItemByID(TrayItemCaptureDelay5s), nil)
	menu.ItemByID(TrayItemCaptureRepeat).Click(menu.ItemByID(TrayItemCaptureRepeat), nil)
	menu.ItemByID(TrayItemCaptureScroll).Click(menu.ItemByID(TrayItemCaptureScroll), nil)
	menu.ItemByID(TrayItemOpenClipboard).Click(menu.ItemByID(TrayItemOpenClipboard), nil)
	menu.ItemByID(TrayItemPreferences).Click(menu.ItemByID(TrayItemPreferences), nil)
	menu.ItemByID(TrayItemCheckUpdates).Click(menu.ItemByID(TrayItemCheckUpdates), nil)
	menu.ItemByID(TrayItemQuit).Click(menu.ItemByID(TrayItemQuit), nil)

	if areaCount != 1 || repeatCount != 1 || scrollCount != 1 || openCount != 1 || prefCount != 1 || updateCount != 1 || quitCount != 1 {
		t.Fatalf("托盘动作回调次数异常：area=%d repeat=%d scroll=%d open=%d pref=%d update=%d quit=%d",
			areaCount, repeatCount, scrollCount, openCount, prefCount, updateCount, quitCount)
	}
	if len(delaySeconds) != 2 || delaySeconds[0] != 3 || delaySeconds[1] != 5 {
		t.Fatalf("延时截图子菜单参数异常：%v", delaySeconds)
	}

	// 校验安全模糊勾选开关与外部同步。
	tm.SetSafeBlur(true)
	if !tm.SafeBlurEnabled() || !menu.ItemByID(TrayItemSafeBlur).IsChecked() {
		t.Fatalf("SetSafeBlur(true) 未同步菜单勾选状态")
	}
	safeItem := menu.ItemByID(TrayItemSafeBlur)
	safeItem.SetChecked(false)
	safeItem.Click(safeItem, nil)
	if tm.SafeBlurEnabled() || len(safeBlurStates) != 1 || safeBlurStates[0] {
		t.Fatalf("安全模糊点击切换状态异常：enabled=%v events=%v", tm.SafeBlurEnabled(), safeBlurStates)
	}

	// 校验“隐藏状态栏图标”切换与提示文案。
	notice := HideStatusIconNotice("⌘⇧V")
	if !strings.Contains(notice, "⌘⇧V") {
		t.Fatalf("隐藏状态栏提示应包含呼出快捷键：%q", notice)
	}
	tm.SetHidden(true)
	if !tm.IsHidden() || rawTray.visible {
		t.Fatalf("隐藏状态栏图标失败")
	}
	tm.SetHidden(false)
	if tm.IsHidden() || !rawTray.visible {
		t.Fatalf("恢复状态栏图标失败")
	}
	if len(visEvents) < 2 {
		t.Fatalf("期望触发显隐变更回调，实际 %v", visEvents)
	}

	// 校验动态刷新快捷键显示。
	tm.UpdateAccelerators(map[ShortcutAction]string{
		ActionPanelToggle: "Cmd+Alt+V",
	})
	if got := menu.ItemByID(TrayItemOpenClipboard).Accelerator; got != "Cmd+Alt+V" {
		t.Fatalf("更新托盘快捷键失败：got %q", got)
	}
}

type mockShortcutBackend struct {
	registered map[string]func()
	external   map[string]bool
}

func newMockShortcutBackend() *mockShortcutBackend {
	return &mockShortcutBackend{
		registered: make(map[string]func()),
		external:   make(map[string]bool),
	}
}

func (b *mockShortcutBackend) RegisterWith(acc string, _ mygo.GlobalShortcutOptions, fn func()) error {
	norm := normalizeAccelerator(acc)
	if b.external[norm] {
		return errors.New("mygo: cannot register shortcut " + acc + ", it may be used by another application (-9878)")
	}
	if _, exists := b.registered[norm]; exists {
		return errors.New("mygo: shortcut " + acc + " is already registered")
	}
	b.registered[norm] = fn
	return nil
}

func (b *mockShortcutBackend) Unregister(acc string) {
	delete(b.registered, normalizeAccelerator(acc))
}

func (b *mockShortcutBackend) UnregisterAll() {
	b.registered = make(map[string]func())
}

func (b *mockShortcutBackend) IsRegistered(acc string) bool {
	_, ok := b.registered[normalizeAccelerator(acc)]
	return ok
}

func TestShortcutManagerDefaultsAndConflicts(t *testing.T) {
	backend := newMockShortcutBackend()
	// 模拟外部应用已占用了 Alt+C（滚动长截图）。
	backend.external[normalizeAccelerator("Alt+C")] = true

	sm := NewShortcutManager(backend)
	var toggleHits int
	results := sm.RegisterDefaults(map[ShortcutAction]func(){
		ActionPanelToggle: func() { toggleHits++ },
	})

	if len(results) != 11 {
		t.Fatalf("默认全局快捷键应为 11 项（含贴图鼠标穿透解绑热键），实际 %d", len(results))
	}
	if _, ok := backend.registered[normalizeAccelerator("Cmd+Alt+Shift+P")]; !ok {
		t.Fatalf("贴图鼠标穿透解绑热键 Cmd+Alt+Shift+P 未成功注册")
	}

	conflicts := sm.Conflicts()
	if len(conflicts) != 1 || conflicts[0].Action != ActionCaptureScroll {
		t.Fatalf("期望仅滚动长截图出现系统占用冲突，实际 %#v", conflicts)
	}

	// 验证已成功注册的快捷键回调可以触发。
	if fn := backend.registered[normalizeAccelerator("Cmd+Shift+V")]; fn == nil {
		t.Fatalf("Cmd+Shift+V 未成功注册")
	} else {
		fn()
	}
	if toggleHits != 1 {
		t.Fatalf("期望触发主面板切换回调 1 次，实际 %d", toggleHits)
	}

	// 验证应用内键位冲突检测（大小写与 Command/Cmd 别名归一）。
	dup := sm.UpdateBinding(ActionCaptureScroll, "command+shift+v")
	if dup.Registered || !dup.Conflict || dup.ConflictWith != ActionPanelToggle {
		t.Fatalf("应用内键位冲突检测失败：%#v", dup)
	}

	// 改绑为未占用键位应成功。
	okRes := sm.UpdateBinding(ActionCaptureScroll, "Cmd+Alt+C")
	if !okRes.Registered || okRes.Conflict {
		t.Fatalf("改绑未冲突键位应当成功：%#v", okRes)
	}
	if len(sm.Conflicts()) != 0 {
		t.Fatalf("解决冲突后冲突列表应为空，实际 %#v", sm.Conflicts())
	}

	// 解除外部占用后一键恢复默认，确认原回调仍被保留。
	delete(backend.external, normalizeAccelerator("Alt+C"))
	resetResults := sm.ResetDefaults()
	if len(resetResults) != 11 || len(sm.Conflicts()) != 0 {
		t.Fatalf("恢复默认快捷键失败：len=%d conflicts=%#v", len(resetResults), sm.Conflicts())
	}
	backend.registered[normalizeAccelerator("Cmd+Shift+V")]()
	if toggleHits != 2 {
		t.Fatalf("恢复默认快捷键后原回调未保留：toggleHits=%d", toggleHits)
	}
}

func TestPanelControllerSyncDelegateReentrancyNoDeadlock(t *testing.T) {
	primary := testNotchPrimaryScreen()
	right := testExternalRightScreen()
	screenProv := &mockScreenProvider{
		screens: []ScreenInfo{primary, right},
		cursor:  Point{X: 300, Y: 300},
	}

	var rawWin *mockNativeWindow
	ctrl := NewPanelController(PanelOptions{
		WindowFactory: func(opts mygo.WindowOptions) NativeWindow {
			rawWin = &mockNativeWindow{
				opts:              opts,
				bounds:            Rect{X: opts.Position.X, Y: opts.Position.Y, Width: opts.Width, Height: opts.Height},
				opacity:           opts.Opacity,
				contentProtection: opts.ContentProtection,
				alwaysOnTop:       opts.AlwaysOnTop,
				vibrancy:          opts.Vibrancy,
				syncDelegates:     true,
			}
			return rawWin
		},
		ScreenProvider: screenProv,
	})
	defer ctrl.Destroy()

	// 1. Show 内部调用 SetBounds（同步触发 onMove/onResize），不得死锁。
	ctrl.Show()
	if !ctrl.IsVisible() {
		t.Fatalf("同步 delegate 模式下 Show 应成功显示")
	}

	// 2. SnapToEdge -> 同步触发 SetBounds -> onMove/onResize。
	snapLeft := ctrl.SnapToEdge(DockLeft)
	if snapLeft.Edge != DockLeft || rawWin.bounds != snapLeft.Bounds {
		t.Fatalf("同步 delegate 模式下 SnapToEdge 失败：%#v", snapLeft)
	}

	// 3. HandleDragMove 超过 32px 触发脱离并恢复悬浮尺寸 -> 同步触发 SetBounds -> onMove/onResize。
	detachedBounds := snapLeft.Bounds
	detachedBounds.X += 40
	ctrl.HandleDragMove(detachedBounds, &Point{X: 500, Y: 300})
	if ctrl.State().Edge != DockCenter {
		t.Fatalf("同步 delegate 模式下脱离吸附未切换为 center")
	}

	// 4. HandleDragEnd 贴靠底部 -> 同步触发 SetBounds -> onMove/onResize。
	nearBottom := Rect{X: 200, Y: primary.VisibleBounds.Bottom() - 10 - 502, Width: 864, Height: 502}
	snapBottom := ctrl.HandleDragEnd(nearBottom, &Point{X: 500, Y: primary.VisibleBounds.Bottom() - 10})
	if snapBottom.Edge != DockBottom {
		t.Fatalf("同步 delegate 模式下 HandleDragEnd 贴底失败：%#v", snapBottom)
	}

	// 5. 原生 resize 传回超界尺寸 -> handleNativeResize 内部裁剪并调用 SetBounds（同步重入）。
	rawWin.bounds = Rect{X: 16, Y: 100, Width: 1408, Height: 100}
	rawWin.onResize()
	if rawWin.bounds.Height != DefaultHorizontalMinH {
		t.Fatalf("同步 delegate 模式下 handleNativeResize 裁剪失败：%#v", rawWin.bounds)
	}

	// 6. 切到副屏再模拟断屏 ReconcileDisplays -> 同步触发 SetBounds。
	screenProv.cursor = Point{X: 2000, Y: 300}
	ctrl.ResetToCenter()
	if ctrl.State().DisplayID != right.DisplayID {
		t.Fatalf("同步 delegate 模式下 ResetToCenter 未切到副屏")
	}
	screenProv.screens = []ScreenInfo{primary}
	_, changed := ctrl.ReconcileDisplays()
	if !changed || ctrl.State().DisplayID != primary.DisplayID {
		t.Fatalf("同步 delegate 模式下 ReconcileDisplays 复位主屏失败")
	}

	// 7. Hide 同步触发 onBlur -> handleNativeBlur，不得死锁。
	ctrl.Hide()
	if ctrl.IsVisible() {
		t.Fatalf("同步 delegate 模式下 Hide 应成功隐藏")
	}
}

func TestTrayManagerVisibilityChangeDedup(t *testing.T) {
	var rawTray *mockNativeTray
	var events []bool

	tm, err := NewTrayManager(TrayOptions{
		Actions: TrayActions{
			OnVisibilityChanged: func(visible bool) {
				events = append(events, visible)
			},
		},
		Factory: func(opts mygo.TrayOptions) (NativeTray, error) {
			rawTray = &mockNativeTray{opts: opts, visible: true, syncVisibleCallback: true}
			return rawTray, nil
		},
	})
	if err != nil {
		t.Fatalf("NewTrayManager 失败：%v", err)
	}
	defer tm.Destroy()

	// 模拟底层 SetVisible 同步触发 OnVisibleChange 的场景：先改 mock 让其同步回调。
	origOnVis := rawTray.onVisibleChange
	if origOnVis == nil {
		t.Fatalf("托盘未注册 OnVisibleChange 回调")
	}

	// SetHidden(true) 后再模拟原生同步回调 false，合计仅应收到 1 次 false。
	tm.SetHidden(true)
	origOnVis(false)
	if len(events) != 1 || events[0] != false {
		t.Fatalf("隐藏状态栏图标回调重复或异常：%v", events)
	}

	// 重复调用 SetHidden(true) 不应再派发回调。
	tm.SetHidden(true)
	if len(events) != 1 {
		t.Fatalf("状态未变时不应重复派发回调：%v", events)
	}

	// 模拟用户按住 ⌘ 拖回或外部原生恢复显示：仅原生事件也应正确同步并触发 1 次 true。
	origOnVis(true)
	if tm.IsHidden() || len(events) != 2 || events[1] != true {
		t.Fatalf("原生显隐变更未正确同步：%v hidden=%v", events, tm.IsHidden())
	}
}

func TestPanelControllerSetExtraHeight(t *testing.T) {
	primary := testNotchPrimaryScreen()
	var mockWin *mockNativeWindow
	ctrl := NewPanelController(PanelOptions{
		WindowFactory: func(opts mygo.WindowOptions) NativeWindow {
			mockWin = &mockNativeWindow{bounds: Rect{
				X: opts.Position.X, Y: opts.Position.Y, Width: opts.Width, Height: opts.Height,
			}}
			return mockWin
		},
		ScreenProvider: &mockScreenProvider{
			screens: []ScreenInfo{primary},
			cursor:  Point{X: 400, Y: 400},
		},
	})
	defer ctrl.Destroy()

	initSnap := ctrl.Show()
	baseH := initSnap.Bounds.Height
	if mockWin.Bounds().Height != baseH {
		t.Fatalf("初始窗口高度应为 %d，实际 %d", baseH, mockWin.Bounds().Height)
	}

	// 展开二次筛选条增加 46px 高度，不污染持久化的 FloatingHeight。
	ctrl.SetExtraHeight(46)
	if got := mockWin.Bounds().Height; got != baseH+46 {
		t.Fatalf("居中态 SetExtraHeight(46) 后窗口高度应为 %d，实际 %d", baseH+46, got)
	}
	if ctrl.State().FloatingHeight != baseH {
		t.Fatalf("SetExtraHeight 不应污染持久化的 FloatingHeight，期望 %d 实际 %d", baseH, ctrl.State().FloatingHeight)
	}
	if mockWin.Bounds().Bottom() > primary.VisibleBounds.Bottom() {
		t.Fatalf("增高后窗口底边 %d 超出可见工作区底边 %d", mockWin.Bounds().Bottom(), primary.VisibleBounds.Bottom())
	}

	// 模拟用户手动缩放，回写状态机时应扣除临时 extraHeight。
	mockWin.bounds.Height = baseH + 46 + 20
	ctrl.handleNativeResize()
	if ctrl.State().FloatingHeight != baseH+20 {
		t.Fatalf("附加高度期间手动缩放后 FloatingHeight 期望 %d，实际 %d", baseH+20, ctrl.State().FloatingHeight)
	}

	// 收起二次筛选条精确还原。
	ctrl.SetExtraHeight(0)
	if got := mockWin.Bounds().Height; got != baseH+20 {
		t.Fatalf("收起后窗口高度应还原为 %d，实际 %d", baseH+20, got)
	}

	// 贴边吸附态不应用 extraHeight。
	docked := ctrl.SnapToEdge(DockRight)
	dockH := mockWin.Bounds().Height
	ctrl.SetExtraHeight(46)
	if mockWin.Bounds().Height != dockH || docked.Edge != DockRight {
		t.Fatalf("贴边吸附态不应受 SetExtraHeight 影响，期望 %d 实际 %d", dockH, mockWin.Bounds().Height)
	}
}
