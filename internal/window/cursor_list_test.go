package window

import (
	"testing"

	"github.com/egoist/mygo"
)

func contains(area, r Rect) bool {
	return r.X >= area.X && r.Y >= area.Y && r.X+r.Width <= area.X+area.Width && r.Y+r.Height <= area.Y+area.Height
}

/**
 * TestComputeCursorListBounds 覆盖默认右下、边角翻转、负坐标副屏与超高内容钳制。
 */
func TestComputeCursorListBounds(t *testing.T) {
	primary, left := testNotchPrimaryScreen(), testExternalLeftScreen()
	screens := []ScreenInfo{primary, left}
	vis := primary.VisibleBounds

	got := ComputeCursorListBounds(Point{X: vis.X + 200, Y: vis.Y + 200}, screens, 320, 300)
	if got.X != vis.X+210 || got.Y != vis.Y+210 {
		t.Fatalf("默认应位于光标右下方: %+v", got)
	}
	corner := Point{X: vis.X + vis.Width - 5, Y: vis.Y + vis.Height - 5}
	got = ComputeCursorListBounds(corner, screens, 320, 300)
	if !contains(vis, got) || got.X+got.Width > corner.X || got.Y+got.Height > corner.Y {
		t.Fatalf("右下角应翻转到光标左上方: %+v", got)
	}
	onLeft := Point{X: left.Bounds.X + 40, Y: left.Bounds.Y + 60}
	if got = ComputeCursorListBounds(onLeft, screens, 320, 300); !contains(left.VisibleBounds, got) {
		t.Fatalf("应落在光标所在副屏: %+v", got)
	}
	if got = ComputeCursorListBounds(corner, screens, 320, 99999); got.Height != vis.Height || !contains(vis, got) {
		t.Fatalf("超高内容应钳制到可见区: %+v", got)
	}
	// 光标在菜单栏内时仍不得遮住菜单栏。
	if got = ComputeCursorListBounds(Point{X: 300, Y: primary.Bounds.Y}, screens, 320, 300); !contains(vis, got) {
		t.Fatalf("不得越出可见区: %+v", got)
	}
}

/**
 * TestCursorListControllerLifecycle 验证窗口复用、失焦隐藏、防录屏与关闭后不再创建。
 */
func TestCursorListControllerLifecycle(t *testing.T) {
	prov := &mockScreenProvider{screens: []ScreenInfo{testNotchPrimaryScreen()}, cursor: Point{X: 300, Y: 300}}
	var wins []*mockNativeWindow
	c := NewCursorListController(CursorListOptions{
		ScreenProvider:    prov,
		ContentProtection: true,
		WindowFactory: func(opts mygo.WindowOptions) NativeWindow {
			if !opts.Panel || !opts.Hidden || !opts.Frameless || !opts.Transparent || !opts.ContentProtection || opts.Vibrancy == "" {
				t.Fatalf("窗口选项不符: %+v", opts)
			}
			w := &mockNativeWindow{}
			wins = append(wins, w)
			return w
		},
	})
	c.Show(200)
	if !c.IsVisible() || len(wins) != 1 || wins[0].bounds.Height != 200 {
		t.Fatalf("首次呼出状态不符: %+v", wins)
	}
	wins[0].onBlur()
	if c.IsVisible() || wins[0].visible {
		t.Fatal("失焦应隐藏")
	}
	prov.cursor = Point{X: 500, Y: 400}
	c.Show(120)
	if len(wins) != 1 || wins[0].bounds.X != 510 || wins[0].bounds.Height != 120 {
		t.Fatalf("再次呼出应复用窗口并跟随光标: %+v", wins[0].bounds)
	}
	c.SetContentProtection(false)
	c.SetVibrancy(mygo.VibrancyHUD)
	if wins[0].contentProtection || wins[0].vibrancy != mygo.VibrancyHUD {
		t.Fatal("防录屏或材质未同步")
	}
	c.Close()
	c.Show(100)
	if !wins[0].destroyed || len(wins) != 1 || c.IsVisible() {
		t.Fatal("关闭后不得再次创建或显示")
	}
}

/**
 * TestShortcutReplaceAll 验证互换键位不误报冲突，且已移除的热键不残留。
 */
func TestShortcutReplaceAll(t *testing.T) {
	backend := newMockShortcutBackend()
	mgr := NewShortcutManager(backend)
	bind := func(action ShortcutAction, acc string) ShortcutBinding {
		return ShortcutBinding{Spec: ShortcutSpec{Action: action, Accelerator: acc}, Handler: func() {}}
	}
	mgr.ReplaceAll([]ShortcutBinding{bind("a", "Cmd+Shift+1"), bind("b", "Cmd+Shift+2"), bind("item:3", "Cmd+Shift+3")})
	for _, st := range mgr.ReplaceAll([]ShortcutBinding{bind("a", "Cmd+Shift+2"), bind("b", "Cmd+Shift+1")}) {
		if !st.Registered || st.Conflict {
			t.Fatalf("互换键位应全部成功: %+v", st)
		}
	}
	if backend.IsRegistered("Cmd+Shift+3") || len(mgr.Statuses()) != 2 {
		t.Fatalf("已移除热键仍有残留: %+v", mgr.Statuses())
	}
}
