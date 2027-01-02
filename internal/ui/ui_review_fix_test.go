package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/theme"
)

/**
 * TestUIReviewDefaultGridNoSeventhCardPeek 验证 944×656 默认窗口下 3×2 卡片完整可见，
 * 且第 7 张卡片顶边不会在底栏上方露出残影。
 */
func TestUIReviewDefaultGridNoSeventhCardPeek(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	items := sampleClipItems(now)
	state := NewPanelState(nil, Actions{})
	state.Now.Set(now)
	state.SetItems(items, len(items))
	state.SetPinboards(samplePinboards())

	tt := mygoui.NewTester(PanelView(state), 944, 656)
	defer tt.Close()
	tt.Advance(time.Second)

	footer, ok := tt.Find("↵")
	if !ok {
		t.Fatal("未找到底栏快捷键提示")
	}
	card6Label := fmt.Sprintf("卡片-%d-%s", items[5].ID, displayItemTitle(items[5]))
	card6, ok := tt.Find(card6Label)
	if !ok {
		t.Fatalf("未找到第 6 张卡片: %s", card6Label)
	}
	if card6.Y+card6.H > footer.Y-15 {
		t.Fatalf("第 6 张卡片底边 (%.1f) 与底栏 (%.1f) 间距不足，存在裁切风险", card6.Y+card6.H, footer.Y)
	}

	// 检查第 7 张卡片是否被滚动容器完整裁切在可视区之外（无 6px 残影）。
	card7Label := fmt.Sprintf("卡片-%d-%s", items[6].ID, displayItemTitle(items[6]))
	for _, a := range tt.AccessAll() {
		if a.Name == card7Label && a.Bounds.H > 0.5 && a.Bounds.Y < footer.Y-15 {
			t.Fatalf("默认态第 7 张卡片在底栏上方露出残影: bounds=%+v unclipped=%+v footerY=%.1f", a.Bounds, a.UnclippedBounds, footer.Y)
		}
	}

	assertNoReactiveLeaks(t, tt)
}

/**
 * TestUIReviewFilterAndToastNoBottomCardClip 验证在固定 944×656 窗口下展开筛选条并弹出 Toast 时，
 * 第 4 至 6 张卡片底边均保持在底栏上方，不被向下挤压裁切。
 */
func TestUIReviewFilterAndToastNoBottomCardClip(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	items := sampleClipItems(now)
	state := NewPanelState(nil, Actions{})
	state.Now.Set(now)
	state.SetItems(items, len(items))
	state.SetPinboards(samplePinboards())
	state.SetTopSourceApps([]domain.SourceAppStat{
		{SourceApp: "VSCode", Count: 12},
		{SourceApp: "Figma", Count: 7},
	})

	tt := mygoui.NewTester(PanelView(state), 944, 656)
	defer tt.Close()

	state.ToggleFilterBar()
	state.ShowToast("请先授予「屏幕录制」权限以启用截图、取色与离线 OCR")
	tt.Advance(time.Second)

	footer, ok := tt.Find("↵")
	if !ok {
		t.Fatal("未找到底栏快捷键提示")
	}
	for i := 3; i < 6; i++ {
		lbl := fmt.Sprintf("卡片-%d-%s", items[i].ID, displayItemTitle(items[i]))
		r, found := tt.Find(lbl)
		if !found {
			t.Fatalf("展开筛选条后未找到第 %d 张卡片: %s", i+1, lbl)
		}
		if r.Y+r.H > footer.Y-12 {
			t.Fatalf("展开筛选条与 Toast 后第 %d 张卡片底边 %.1f 越过底栏安全线 %.1f", i+1, r.Y+r.H, footer.Y-12)
		}
	}

	assertNoReactiveLeaks(t, tt)
}

/**
 * TestUIReviewSettingsGeneralAndShortcuts 验证偏好设置通用页首屏可见语言选项、不暴露 SMAppService，
 * 且快捷键页标签宽裕零截断。
 */
func TestUIReviewSettingsGeneralAndShortcuts(t *testing.T) {
	state := NewPanelState(nil, Actions{})
	tt := mygoui.NewTester(PanelView(state), 944, 656)
	defer tt.Close()

	state.OpenSettings(SettingsTabGeneral)
	tt.Advance(time.Second)

	allText := strings.Join(tt.Texts(), "\n")
	if strings.Contains(allText, "SMAppService") {
		t.Fatalf("偏好设置通用页不应暴露底层框架名 SMAppService: %s", allText)
	}

	// 验证「界面语言」标题与 3 个选项按钮均完整落在 656px 首屏内。
	for _, lbl := range []string{"界面语言", "跟随系统语言", "简体中文", "English"} {
		r, ok := tt.Find(lbl)
		if !ok {
			t.Fatalf("通用页首屏缺少「%s」", lbl)
		}
		if r.Y+r.H > 600 {
			t.Fatalf("通用页「%s」底边 %.1f 超出设置窗可视底边", lbl, r.Y+r.H)
		}
	}

	// 切换「快捷键与关于」，校验长名称标签宽度充足，不会被双列窄槽截断。
	if err := tt.Click("快捷键与关于"); err != nil {
		t.Fatalf("切换快捷键分页失败: %v", err)
	}
	tt.Advance(time.Second)

	for _, lbl := range []string{"重复上次区域截图", "无面板纯文本直贴"} {
		r, ok := tt.Find(lbl)
		if !ok {
			t.Fatalf("快捷键页缺少「%s」", lbl)
		}
		if r.W < 96 {
			t.Fatalf("快捷键标签「%s」宽度过窄 (%.1f)，可能被截断", lbl, r.W)
		}
	}

	assertNoReactiveLeaks(t, tt)
}

/**
 * TestUIReviewTextWorkshopLayoutAndControls 验证文本工坊 880×580 下底栏全部按钮与左栏变换可见可点。
 */
func TestUIReviewTextWorkshopLayoutAndControls(t *testing.T) {
	th := mygoui.NewSignal(theme.WarmJadeAmber)
	st := NewTextWorkshopState("欢迎登录 AmberClipper\nalex@studio.design\n间距 24px", 42, th, TextWorkshopActions{})
	tt := mygoui.NewTester(TextWorkshopView(st), 880, 580)
	defer tt.Close()
	tt.Advance(time.Second)

	for _, lbl := range []string{"拆分-换行", "拆分-逗号", "拆分-Tab", "拆分入队", "写回原卡片", "复制结果", "直接粘贴", "关闭工坊"} {
		r, ok := tt.Find(lbl)
		if !ok {
			t.Fatalf("文本工坊缺少按钮「%s」", lbl)
		}
		if r.W <= 0 || r.H <= 0 || r.X < 0 || r.Y < 0 || r.X+r.W > 880 || r.Y+r.H > 580 {
			t.Fatalf("文本工坊按钮「%s」越界: %+v", lbl, r)
		}
	}
	assertNoReactiveLeaks(t, tt)
}
