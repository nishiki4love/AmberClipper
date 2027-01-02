package ui

import (
	"testing"

	mygoui "github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/i18ntest"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/internal/window"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * TestScrollControlsInsideInputRegion 验证采集期间接收点击的区域完整覆盖控制条的每个按钮。
 * 区域之外的点击会穿透到下方窗口，按钮露出一截就会有一截点不到。
 */
func TestScrollControlsInsideInputRegion(t *testing.T) {
	display := domain.Rect{X: 100, Y: 50, Width: 1280, Height: 800}
	for name, sel := range map[string]domain.Rect{
		"居中": {X: 400, Y: 150, Width: 600, Height: 400},
		"左缘": {X: 100, Y: 150, Width: 200, Height: 400},
		"右下": {X: 1180, Y: 450, Width: 200, Height: 400},
	} {
		var region *window.ScrollHUDLayout
		st := NewScrollCaptureUIState(display, sel, mygoui.NewSignal(theme.WarmJadeAmber), ScrollCaptureActions{
			OnHUDLayout: func(l window.ScrollHUDLayout) { region = &l },
		})
		tt := mygoui.NewTester(ScrollCaptureView(st), 1280, 800)
		tt.Frame()
		if region != nil {
			t.Fatalf("%s: 待开始时应由整个叠加窗接收点击", name)
		}
		check := func(step string) {
			t.Helper()
			tt.Frame()
			if region == nil {
				t.Fatalf("%s %s: 没有通知点击区域", name, step)
			}
			if *region != st.HUDLayout() {
				t.Errorf("%s %s: 通知的区域 %+v 与界面布局 %+v 不一致", name, step, *region, st.HUDLayout())
			}
			bar, ok := tt.Find(locales.ToolsScrollBarLabel())
			r := region.ControlBar
			if !ok || bar.X < float32(r.X)-0.5 || bar.X+bar.W > float32(r.X+r.Width)+0.5 {
				t.Errorf("%s %s: 控制条 %v 超出点击区域 %+v", name, step, bar, r)
			}
			buttons := 0
			for _, a := range tt.AccessAll() {
				if a.Role != mygoui.RoleButton {
					continue
				}
				buttons++
				b := a.UnclippedBounds
				if b.X < float32(r.X) || b.X+b.W > float32(r.X+r.Width) || b.Y < float32(r.Y) || b.Y+b.H > float32(r.Y+r.Height) || b.X < 0 || b.X+b.W > 1280 {
					t.Errorf("%s %s: %q 位于 %v，超出点击区域 %+v", name, step, a.Name, b, r)
				}
			}
			if buttons < 3 {
				t.Errorf("%s %s: 只找到 %d 个按钮", name, step, buttons)
			}
		}
		st.State.Set(domain.ScrollCaptureStateManualRunning)
		check("采集")
		i18ntest.Switch(t, tt, "en")
		check("英文采集")
		st.State.Set(domain.ScrollCaptureStatePaused)
		check("英文暂停")
		tt.SetLocale("zh-Hans")
		check("切回中文")
		st.State.Set(domain.ScrollCaptureStateCompleted)
		check("完成")
		assertStrictReactiveIntegrity(t, tt)
		tt.Close()
	}
}
