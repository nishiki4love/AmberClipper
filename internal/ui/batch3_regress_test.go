/**
 * @file internal/ui/batch3_regress_test.go
 * @description 批次 3 独立审查发现的界面回归测试：窄窗与矮窗下的可达性、错误提示可见性、
 * 恢复密钥复制反馈、分组标记色、回收站切换与多选卡片对比度。
 */
package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/internal/window"
)

/**
 * longPinboardName 含连续拉丁字母，无法靠换行收窄。
 */
const longPinboardName = "一个名字特别特别特别特别长的私密分组名称用于测试截断与换行ABCDEFGHIJKLMNOPQRSTUVWXYZ"

func resizePanel(st *PanelState, tt *mygoui.Tester, w, h float32, edge window.DockEdge) {
	tt.Resize(w, h)
	st.SetDockEdge(edge)
	tt.Advance(time.Second)
}

/**
 * scrollUntilClickable 在指定位置滚动，直到控件可以被鼠标点中。
 */
func scrollUntilClickable(t *testing.T, tt *mygoui.Tester, at mygoui.Point, label string) {
	t.Helper()
	var err error
	for range 80 {
		if err = tt.Click(label); err == nil {
			tt.Frame()
			return
		}
		tt.Scroll(at, 0, 30)
		tt.Advance(50 * time.Millisecond)
	}
	r, _ := tt.Find(label)
	t.Fatalf("滚动后仍点不到「%s」: %v rect=%v", label, err, r)
}

/**
 * TestRecoveryKeyCopyReportsRealResult 验证复制恢复密钥的提示以实际写入结果为准。
 */
func TestRecoveryKeyCopyReportsRealResult(t *testing.T) {
	const failed = "复制失败，请手动抄录恢复密钥"
	var st *PanelState
	copied := ""
	st, tt := newBatch3Panel(t, Actions{Vault: VaultModalActions{OnCopyRecoveryKey: func(key string) {
		copied = key
		st.VaultModal.ToastMessage.Set(failed)
	}}})
	st.VaultModal.OpenMode(VaultModalSetup, "私密")
	st.VaultModal.ShowRecoveryKey("AAAA-BBBB")
	tt.Frame()
	mustClick(t, tt, "复制恢复密钥")
	if copied != "AAAA-BBBB" || !tt.HasText(failed) || tt.HasText("已复制恢复密钥") {
		t.Fatalf("复制失败的提示被覆盖: %q", st.VaultModal.ToastMessage.Peek())
	}

	st.Actions.Vault.OnCopyRecoveryKey = nil
	mustClick(t, tt, "复制恢复密钥")
	if msg := st.VaultModal.ToastMessage.Peek(); strings.Contains(msg, "已复制") {
		t.Fatalf("没有写入剪贴板时不应提示已复制: %q", msg)
	}
}

/**
 * TestPinboardEditorErrorIsAlwaysVisible 验证各种窗口高度与条件数量下，保存失败的原因都完整显示在保存按钮上方。
 */
func TestPinboardEditorErrorIsAlwaysVisible(t *testing.T) {
	for _, h := range []float32{656, 460, 320} {
		for _, conds := range []int{1, 3} {
			t.Run(fmt.Sprintf("h=%.0f conds=%d", h, conds), func(t *testing.T) {
				saves := 0
				st, tt := newBatch3Panel(t, Actions{PinboardEditor: PinboardEditorActions{OnSave: func(PinboardEditorDraft) { saves++ }}})
				if h < 656 {
					resizePanel(st, tt, 1224, h, window.DockBottom)
				}
				st.RequestNewPinboard()
				tt.Frame()
				tt.Type("发票")
				st.PinboardEditor.SetMode(PinboardModeSmart)
				for range conds - 1 {
					st.PinboardEditor.AddCondition()
				}
				st.PinboardEditor.UpdateConditionValue(st.PinboardEditor.Conditions.Peek()[0].RowID, "")
				tt.Advance(time.Second)
				mustClick(t, tt, "保存分组")
				tt.Advance(time.Second)
				msg := st.PinboardEditor.ValidationError.Peek()
				errRect, ok := tt.Find(msg)
				save, _ := tt.Find("保存分组")
				card, _ := tt.Find("智能分组规则编辑器")
				if saves != 0 || msg == "" || !ok {
					t.Fatalf("前提：应校验失败并给出原因 saves=%d err=%q", saves, msg)
				}
				if errRect.Y < card.Y || errRect.Y+errRect.H > save.Y || save.Y+save.H > card.Y+card.H {
					t.Fatalf("错误提示或保存按钮不可见: err=%v save=%v card=%v", errRect, save, card)
				}
				// 上层落库失败时回填的错误走同一位置。
				st.PinboardEditor.ValidationError.Set("该分组已被删除，无法保存")
				tt.Advance(time.Second)
				if r, _ := tt.Find("该分组已被删除，无法保存"); r.Y < card.Y || r.Y+r.H > save.Y {
					t.Fatalf("上层回填的错误不可见: %v", r)
				}
			})
		}
	}
}

/**
 * TestVaultManageReachableInShortDock 验证底坞压到最矮时，改口令按钮可以滚动到达，错误提示完整留在卡片内。
 */
func TestVaultManageReachableInShortDock(t *testing.T) {
	for _, h := range []float32{540, 460, 400, 320} {
		t.Run(fmt.Sprintf("h=%.0f", h), func(t *testing.T) {
			st, tt := newBatch3Panel(t, Actions{})
			resizePanel(st, tt, 1224, h, window.DockBottom)
			st.VaultModal.OpenMode(VaultModalManage, "私密加密")
			tt.Advance(time.Second)
			if err := tt.Focus("当前口令输入"); err != nil {
				t.Fatalf("聚焦: %v", err)
			}
			tt.Type("old")
			scrollUntilClickable(t, tt, mygoui.Point{X: 612, Y: h / 2}, "更新口令")
			tt.Advance(time.Second)
			msg := st.VaultModal.ErrorMessage.Peek()
			r, ok := tt.Find(msg)
			card, _ := tt.Find("私密分组安全弹窗")
			if msg == "" || !ok {
				t.Fatal("前提：口令过短应给出错误")
			}
			if r.Y < card.Y || r.Y+r.H > card.Y+card.H || card.Y < 0 || card.Y+card.H > h {
				t.Fatalf("错误提示被裁切: err=%v card=%v", r, card)
			}
		})
	}
}

/**
 * TestDrawerQuickLookActionsReachable 验证 380 宽抽屉态速览的全部动作都在窗口内且可以点击。
 */
func TestDrawerQuickLookActionsReachable(t *testing.T) {
	deleted := 0
	st, tt := newBatch3Panel(t, Actions{OnDelete: func(domain.ClipItem) { deleted++ }})
	resizePanel(st, tt, 380, 800, window.DockRight)
	item := st.Items.Peek()[2]
	st.OpenQuickLook(item)
	tt.Advance(time.Second)
	for _, label := range []string{"贴到桌面", "归入分组", "置顶切换", "删除记录", "关闭速览"} {
		if r, ok := tt.Find(label); !ok || r.X < 0 || r.X+r.W > 380 {
			t.Errorf("「%s」超出窗口: %v ok=%v", label, r, ok)
		}
	}
	mustClick(t, tt, "关闭速览")
	if st.QuickLookOpen.Peek() {
		t.Fatal("关闭按钮没有生效")
	}
	st.OpenQuickLook(item)
	tt.Advance(time.Second)
	mustClick(t, tt, "删除记录")
	if deleted != 1 {
		t.Fatal("删除按钮没有生效")
	}
}

/**
 * TestDrawerSettingsReachable 验证抽屉态设置页导航与会议名单全部可用，宽窗仍保持左侧导航。
 */
func TestDrawerSettingsReachable(t *testing.T) {
	st, tt := newBatch3Panel(t, Actions{})
	st.OpenSettings(SettingsTabPrivacy)
	tt.Advance(time.Second)
	nav, _ := tt.Find("通用")
	last, _ := tt.Find("快捷键与关于")
	if nav.X != last.X || last.Y <= nav.Y {
		t.Fatalf("宽窗导航应为左侧竖列: %v %v", nav, last)
	}

	resizePanel(st, tt, 380, 800, window.DockRight)
	for _, tab := range []string{"通用", "截图与保存", "剪切板与外观", "快捷键与关于", "隐私与安全"} {
		mustClick(t, tt, tab)
	}
	at := mygoui.Point{X: 190, Y: 500}
	scrollUntilClickable(t, tt, at, "会议进程输入")
	input, _ := tt.Find("会议进程输入")
	title, _ := tt.Find("屏幕共享或录屏时自动开启安全模糊")
	if input.W < 160 || title.H > 60 {
		t.Fatalf("输入框过窄或标题被压成竖排: input=%v title=%v", input, title)
	}
	tt.Type("MeetNow")
	scrollUntilClickable(t, tt, at, "添加进程")
	if got := st.Batch3.MeetingProcessList.Peek(); got[0] != "MeetNow" {
		t.Fatalf("添加进程未生效: %v", got)
	}
	scrollUntilClickable(t, tt, at, "恢复默认名单")
	if got := st.Batch3.MeetingProcessList.Peek(); got[0] == "MeetNow" {
		t.Fatal("恢复默认名单未生效")
	}
}

/**
 * TestLongVaultNameKeepsCloseButton 验证超长分组名不会把私密弹窗的关闭按钮挤出卡片。
 */
func TestLongVaultNameKeepsCloseButton(t *testing.T) {
	for _, w := range []float32{944, 380} {
		st, tt := newBatch3Panel(t, Actions{})
		if w < 944 {
			resizePanel(st, tt, w, 800, window.DockRight)
		}
		st.VaultModal.OpenForPinboard(VaultModalUnlock, domain.Pinboard{ID: testVaultID, Name: longPinboardName, IsEncrypted: true})
		tt.Advance(time.Second)
		card, _ := tt.Find("私密分组安全弹窗")
		btn, ok := tt.Find("关闭私密弹窗")
		if !ok || btn.X+btn.W > card.X+card.W {
			t.Fatalf("w=%.0f 关闭按钮超出卡片: btn=%v card=%v", w, btn, card)
		}
		mustClick(t, tt, "关闭私密弹窗")
		if st.VaultModal.Open.Peek() {
			t.Fatalf("w=%.0f 弹窗未关闭", w)
		}
	}
}

/**
 * TestTabClickLeavesTrash 验证在回收站点击分组标签会回到历史视图，私密分组则展示锁定占位。
 */
func TestTabClickLeavesTrash(t *testing.T) {
	st, tt := newBatch3Panel(t, Actions{OnLockedPinboardSelected: func(domain.Pinboard) {}})
	for _, tab := range []string{"常用片段", "全部历史", "私密加密"} {
		st.OpenTrashView()
		tt.Frame()
		mustClick(t, tt, tab)
		if st.ViewMode.Peek() != PanelViewHistory {
			t.Fatalf("点击「%s」后仍停在回收站", tab)
		}
	}
	if !tt.HasText("私密内容已锁定") && !st.ActivePinboardLocked() {
		t.Fatal("切到锁定的私密分组应展示锁定占位")
	}
}

/**
 * TestPinboardAccentIsVisibleOnTab 验证分组的标记色显示在标签上，修改后原地更新，未知颜色不显示。
 */
func TestPinboardAccentIsVisibleOnTab(t *testing.T) {
	st, tt := newBatch3Panel(t, Actions{})
	dotColor := func() [3]uint8 {
		t.Helper()
		tt.Advance(time.Second)
		r, ok := tt.Find("标记色-项目")
		if !ok {
			t.Fatal("标签上没有标记色")
		}
		px := tt.Image().RGBAAt(int(r.X+r.W/2), int(r.Y+r.H/2))
		return [3]uint8{px.R, px.G, px.B}
	}
	for _, opt := range pinboardAccentOptions() {
		st.SetPinboards([]domain.Pinboard{{ID: 1, Name: "项目", ColorToken: opt.Key}})
		if got, want := dotColor(), [3]uint8{opt.Color.R, opt.Color.G, opt.Color.B}; got != want {
			t.Errorf("%s: 标签色点=%v，期望 %v", opt.Key, got, want)
		}
	}
	st.SetPinboards([]domain.Pinboard{{ID: 1, Name: "项目", ColorToken: "unknown"}})
	tt.Frame()
	if _, ok := tt.Find("标记色-项目"); ok {
		t.Error("未知颜色不应显示色点")
	}
}

/**
 * TestMultiSelectedCardContrast 从渲染结果取多选卡片底色，验证四套主题下卡片内全部语义文字达到 4.5:1，
 * 且多选卡片与普通卡片仍可区分。
 */
func TestMultiSelectedCardContrast(t *testing.T) {
	for _, preset := range theme.AllThemes() {
		st, tt := newBatch3Panel(t, Actions{})
		st.ApplyThemePreset(preset.Pack, preset.Dark)
		st.HandleCardSelect(0, false, false)
		st.HandleCardSelect(4, true, false)
		tt.Advance(time.Second)
		cur := st.Theme.Peek()
		cardBg := func(idx int) theme.RGBA {
			t.Helper()
			it := st.Items.Peek()[idx]
			r, ok := tt.Find(fmt.Sprintf("卡片-%d-%s", it.ID, displayItemTitle(it)))
			if !ok {
				t.Fatalf("未找到第 %d 张卡片", idx+1)
			}
			px := tt.Image().RGBAAt(int(r.X+r.W/2), int(r.Y+6))
			a := float64(px.A) / 255
			un := func(v uint8) uint8 { return uint8(min(255, float64(v)/a+0.5)) }
			return theme.NewRGBA(un(px.R), un(px.G), un(px.B), a).Over(cur.Background)
		}
		multi, plain := cardBg(4), cardBg(5)
		for name, fg := range map[string]theme.RGBA{
			"主文本": cur.TextPrimary, "次级": cur.TextSecondary, "弱提示": cur.TextSubtle, "焦点": cur.AccentText,
			"成功": cur.StatusSuccess, "信息": cur.StatusInfo, "危险": cur.StatusDanger,
		} {
			if ratio := theme.ContrastRatio(fg, multi); ratio < theme.MinContrastAA {
				t.Errorf("%s 多选卡片上的%s文字对比度 %.2f", cur.Name, name, ratio)
			}
		}
		if multi == plain {
			t.Errorf("%s 多选卡片与普通卡片底色相同", cur.Name)
		}
	}
}

/**
 * TestPrivateEditingReportsActivity 验证只有编辑私密条目时才登记活跃，打开、退出编辑与普通条目都不触发。
 */
func TestPrivateEditingReportsActivity(t *testing.T) {
	var touched []int64
	st, tt := newBatch3Panel(t, Actions{OnPrivateActivity: func(id int64) { touched = append(touched, id) }})
	edit := func(item domain.ClipItem) int {
		t.Helper()
		st.OpenQuickLook(item)
		st.EnterQuickLookEdit()
		tt.Frame()
		if err := tt.Focus("速览正文输入"); err != nil {
			t.Fatalf("聚焦: %v", err)
		}
		before := len(touched)
		tt.Type("字")
		tt.Frame()
		n := len(touched) - before
		st.CloseQuickLook()
		tt.Frame()
		return n
	}
	if n := edit(domain.ClipItem{ID: 900, ContentType: domain.ContentTypeText, Title: "普通", ContentText: "a"}); n != 0 || len(touched) != 0 {
		t.Fatalf("普通条目不应登记活跃: %v", touched)
	}
	st.SetPinboardUnlocked(testVaultID, true)
	if n := edit(vaultItem(901, domain.ContentTypeText, "私密", "b")); n == 0 || touched[0] != testVaultID {
		t.Fatalf("编辑私密条目应登记活跃: %v", touched)
	}
	after := len(touched)
	st.QuickLookDraftContent.Set("关闭后的赋值")
	tt.Frame()
	if len(touched) != after {
		t.Fatal("退出编辑后不应继续登记")
	}
}
