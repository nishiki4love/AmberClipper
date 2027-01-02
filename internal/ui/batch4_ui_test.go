/**
 * @file internal/ui/batch4_ui_test.go
 * @description 批次 4 界面测试：邻近记录侧边提示、同步分页、资料库迁移弹窗、界面语言、
 * 默认分组完整显示与规则类型多选。全部在完整 PanelView 内以点击和按键驱动。
 */
package ui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/settings"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/internal/window"
)

var batch4Now = time.Unix(1_700_000_000, 0)

func quickLookWidth(t *testing.T, tt *mygoui.Tester) float32 {
	t.Helper()
	r, ok := tt.Find("空格速览")
	if !ok {
		t.Fatal("速览没有打开")
	}
	return r.W
}

/**
 * TestQuickLookWidensOnlyWithNearbyContext 验证有关联记录才加宽到 840，无记录时每一帧都保持 640，
 * 关联记录可以点开、复制并返回原图。
 */
func TestQuickLookWidensOnlyWithNearbyContext(t *testing.T) {
	var loads []int64
	var copied []int64
	var generation uint64
	var st *PanelState
	st, tt := newBatch3Panel(t, Actions{
		OnLoadNearbyContext: func(item domain.ClipItem) {
			loads = append(loads, item.ID)
			generation = st.NearbyContextGeneration()
		},
		OnCopyItem: func(item domain.ClipItem) { copied = append(copied, item.ID) },
	})
	image := st.Items.Peek()[0]
	tt.Key(0, mygoui.KeySpace)
	for range 5 {
		tt.Frame()
		if w := quickLookWidth(t, tt); w != 640 {
			t.Fatalf("查询期间宽度应保持 640，实际 %.0f", w)
		}
	}
	if !slices.Equal(loads, []int64{image.ID}) {
		t.Fatalf("应只为图片查询一次: %v", loads)
	}
	if !st.SetNearbyContext(generation, nil) {
		t.Fatal("当前代次的空结果应被接受")
	}
	tt.Frame()
	if w := quickLookWidth(t, tt); w != 640 || tt.HasText("相关记录") {
		t.Fatalf("没有邻近记录时不应变宽或出现提示: %.0f", w)
	}

	st.SetNearbyContext(generation, sampleNearbyEntries(batch4Now))
	tt.Frame()
	side, ok := tt.Find("邻近记录侧边提示")
	if w := quickLookWidth(t, tt); w != 840 || !ok || side.W != 212 {
		t.Fatalf("有邻近记录时应为 840 宽并展开 212 侧边提示: w=%.0f side=%v", w, side)
	}
	look, _ := tt.Find("空格速览")
	if side.Y < look.Y || side.Y+side.H > look.Y+look.H || side.X+side.W > look.X+look.W {
		t.Fatalf("侧边提示超出速览: side=%v look=%v", side, look)
	}
	for _, want := range []string{"截图前 12 秒", "Safari · 文本", "登录页主按钮与输入框的间距统一为 24px", "前后 2 分钟内有 5 条相关记录"} {
		if !tt.HasText(want) {
			t.Errorf("侧边提示缺少「%s」", want)
		}
	}

	mustClick(t, tt, "复制关联记录 401")
	if !slices.Equal(copied, []int64{401}) || st.QuickLookItem.Peek().ID != image.ID {
		t.Fatalf("复制不应切换速览: copied=%v cur=%d", copied, st.QuickLookItem.Peek().ID)
	}
	mustClick(t, tt, "查看关联记录 401：截图前 12 秒，文本")
	if st.QuickLookItem.Peek().ID != 401 || quickLookWidth(t, tt) != 840 || len(loads) != 1 {
		t.Fatalf("应在同一速览内打开关联记录且不重新查询: %+v loads=%v", st.QuickLookItem.Peek(), loads)
	}
	mustClick(t, tt, "查看关联记录 402：截图后 20 秒，链接")
	mustClick(t, tt, "返回原图")
	if st.QuickLookItem.Peek().ID != image.ID || tt.HasText("返回原图") {
		t.Fatal("连续查看后仍应直接回到原图")
	}

	mustClick(t, tt, "查看关联记录 401：截图前 12 秒，文本")
	tt.Key(0, mygoui.KeyEscape)
	tt.Frame()
	if !st.QuickLookOpen.Peek() || st.QuickLookItem.Peek().ID != image.ID {
		t.Fatal("查看关联记录时 Esc 应先返回原图")
	}
	tt.Key(0, mygoui.KeyEscape)
	tt.Frame()
	if st.QuickLookOpen.Peek() || len(st.NearbyContext.Peek()) != 0 {
		t.Fatal("再次 Esc 应关闭速览并清空关联记录")
	}

	// 文本条目不查询，也不会沿用上一张图片的结果。
	st.OpenQuickLook(st.Items.Peek()[2])
	tt.Frame()
	if len(loads) != 1 || quickLookWidth(t, tt) != 640 {
		t.Fatalf("文本速览不应查询关联记录: %v", loads)
	}
}

/**
 * TestNearbyContextDropsStaleResults 验证换条目、关闭再打开与移入私密分组之后，旧查询的结果都不会写回界面。
 */
func TestNearbyContextDropsStaleResults(t *testing.T) {
	var gens []uint64
	var st *PanelState
	st, tt := newBatch3Panel(t, Actions{OnLoadNearbyContext: func(domain.ClipItem) { gens = append(gens, st.NearbyContextGeneration()) }})
	entries := sampleNearbyEntries(batch4Now)
	image := st.Items.Peek()[0]

	st.OpenQuickLook(image)
	st.CloseQuickLook()
	if st.SetNearbyContext(gens[0], entries) {
		t.Fatal("速览关闭后结果应被丢弃")
	}
	st.OpenQuickLook(image)
	if st.SetNearbyContext(gens[0], entries) || len(st.NearbyContext.Peek()) != 0 {
		t.Fatal("同一图片重新打开后，上一次查询的结果应被丢弃")
	}
	// 查询途中有条目移入私密分组：旧结果仍带着它的明文。
	st.ForgetItems([]int64{401})
	if st.SetNearbyContext(gens[1], entries) {
		t.Fatal("条目移入私密分组后，在途结果应被丢弃")
	}
	if len(gens) != 3 || !st.SetNearbyContext(gens[2], entries) {
		t.Fatalf("应重新查询一次: %v", gens)
	}
	st.ForgetItems([]int64{402})
	tt.Frame()
	if tt.HasText("developer.apple.com/design") || len(st.NearbyContext.Peek()) != 4 {
		t.Fatal("已展示的关联记录移入私密分组后应立即撤下")
	}
	st.OpenNearbyItem(st.NearbyContext.Peek()[0].Item)
	st.ForgetItems([]int64{image.ID})
	tt.Frame()
	if len(st.NearbyContext.Peek()) != 0 || tt.HasText("返回原图") {
		t.Fatal("原图移入私密分组后，关联列表与返回入口都应清除")
	}

	private := entries[0]
	private.Item.IsEncrypted = true
	st.OpenQuickLook(image)
	st.SetNearbyContext(gens[len(gens)-1], []clip.ContextEntry{private})
	if len(st.NearbyContext.Peek()) != 0 {
		t.Fatal("私密条目不应进入关联列表")
	}
}

/**
 * TestNearbyContextRespectsSafeBlur 验证安全模糊期间侧边提示与点开后的正文都被遮挡，关闭后恢复。
 */
func TestNearbyContextRespectsSafeBlur(t *testing.T) {
	st, tt := newBatch3Panel(t, Actions{})
	st.OpenQuickLook(st.Items.Peek()[0])
	st.SetNearbyContext(st.NearbyContextGeneration(), sampleNearbyEntries(batch4Now))
	st.SetAutoSafeBlur(true, []string{"zoom.us"})
	tt.Frame()
	secretText := "登录页主按钮与输入框的间距"
	if tt.HasText(secretText) || !tt.HasText("安全模糊保护中，内容已遮挡") || !tt.HasText("截图前 12 秒") {
		t.Fatalf("安全模糊时应遮挡摘要并保留时间: %v", tt.Texts())
	}
	mustClick(t, tt, "查看关联记录 401：截图前 12 秒，文本")
	if tt.HasText(secretText) || tt.HasText("登录页文案") {
		t.Fatal("点开后的正文与标题也应遮挡")
	}
	st.SetAutoSafeBlur(false, nil)
	tt.Frame()
	if !tt.HasText(secretText) {
		t.Fatal("解除安全模糊后应恢复显示")
	}
}

/**
 * TestNearbyContextFoldsInDrawer 验证抽屉态改为默认收起的折叠区，展开后的动作都在窗口内。
 */
func TestNearbyContextFoldsInDrawer(t *testing.T) {
	st, tt := newBatch3Panel(t, Actions{})
	resizePanel(st, tt, 380, 800, window.DockRight)
	st.OpenQuickLook(st.Items.Peek()[0])
	tt.Advance(time.Second)
	before := quickLookWidth(t, tt)
	st.SetNearbyContext(st.NearbyContextGeneration(), sampleNearbyEntries(batch4Now))
	tt.Advance(time.Second)
	if _, ok := tt.Find("邻近记录侧边提示"); ok || quickLookWidth(t, tt) != before || tt.HasText("截图前 12 秒") {
		t.Fatal("窄窗不应出现侧边提示，折叠区应默认收起")
	}
	at := mygoui.Point{X: 190, Y: 400}
	scrollUntilClickable(t, tt, at, "前后 2 分钟内有 5 条相关记录")
	scrollUntilClickable(t, tt, at, "查看关联记录 401：截图前 12 秒，文本")
	if r, ok := tt.Find("返回原图"); !ok || r.X < 0 || r.X+r.W > 380 {
		t.Fatalf("抽屉态应能返回原图: %v", r)
	}
	mustClick(t, tt, "返回原图")
}

/**
 * TestDefaultPinboardsFitInCapsule 验证居中态下默认分组完整显示：未选分组时含私密分组共五个标签，
 * 选中内置分组并出现编辑按钮时四个标签仍然完整。
 */
func TestDefaultPinboardsFitInCapsule(t *testing.T) {
	st, tt := newBatch3Panel(t, Actions{})
	check := func(names ...string) {
		t.Helper()
		tt.Advance(time.Second)
		area, _ := tt.Find("分组标签区")
		for _, name := range names {
			// 标签左右各有 6px 内边距以负外边距抵消，比较的是文字范围。
			r, ok := tt.Find(name)
			if !ok || r.X+6 < area.X || r.X+r.W-6 > area.X+area.W+0.5 {
				t.Errorf("「%s」没有完整显示: %v，标签区=%v", name, r, area)
			}
		}
	}
	st.SetPinboards(defaultPinboards())
	check("全部历史", "常用片段", "网页书签", "代码与色值", "私密加密")
	st.SetPinboards(defaultPinboards()[:3])
	for _, id := range []int64{1, 2, 3} {
		st.SelectPinboard(id)
		check("全部历史", "常用片段", "网页书签", "代码与色值")
	}
	if input, _ := tt.Find("搜索剪贴板"); input.W < 190 {
		t.Errorf("搜索框过窄，占位文案会被截断: %v", input)
	}
}

/**
 * TestRuleTypeConditionIsMultiSelect 验证类型条件以中文选项多选，保存值仍为英文标识，切换字段会清掉不通用的值。
 */
func TestRuleTypeConditionIsMultiSelect(t *testing.T) {
	var saved PinboardEditorDraft
	st, tt := newBatch3Panel(t, Actions{PinboardEditor: PinboardEditorActions{OnSave: func(d PinboardEditorDraft) { saved = d }}})
	editor := st.PinboardEditor
	editor.OpenSpec(PinboardEditorSpec{
		PinboardID: 2, Name: "代码", Mode: PinboardModeSmart,
		Conditions: []PinboardRuleCondition{{RowID: 1, Field: SmartRuleFieldContentType, Operator: SmartRuleOpEquals, Value: "color, Code"}},
	})
	tt.Advance(time.Second)
	if _, ok := tt.Find("条件1-值输入"); ok {
		t.Fatal("类型条件不应再要求手动输入")
	}
	if !tt.Checked("条件1-类型-代码") || !tt.Checked("条件1-类型-色值") || tt.Checked("条件1-类型-链接") {
		t.Fatal("已有规则的选中状态不正确")
	}
	if tt.HasText("敏感凭证类型") {
		t.Fatal("不应提供敏感凭证选项")
	}
	mustClick(t, tt, "条件1-类型-链接")
	mustClick(t, tt, "条件1-类型-色值")
	if got := editor.Conditions.Peek()[0].Value; got != "code, link" {
		t.Fatalf("保存格式应为固定顺序的英文标识，实际 %q", got)
	}
	mustClick(t, tt, "条件1-类型-链接")
	mustClick(t, tt, "条件1-类型-代码")
	mustClick(t, tt, "保存分组")
	if !editor.Open.Peek() || !tt.HasText("至少需要选择一种类型") {
		t.Fatalf("没有选中类型时不应保存: %q", editor.ValidationError.Peek())
	}
	mustClick(t, tt, "条件1-类型-图片")
	mustClick(t, tt, "条件1-字段-来源应用")
	if got := editor.Conditions.Peek()[0].Value; got != "" {
		t.Fatalf("换成来源应用后不应保留类型标识: %q", got)
	}
	if err := tt.Focus("条件1-值输入"); err != nil {
		t.Fatal(err)
	}
	tt.Type("Safari")
	mustClick(t, tt, "条件1-字段-类型")
	mustClick(t, tt, "条件1-类型-模板")
	mustClick(t, tt, "保存分组")
	if editor.Open.Peek() || len(saved.Conditions) != 1 || saved.Conditions[0].Value != "template" {
		t.Fatalf("保存结果异常: %+v", saved)
	}
}

/**
 * TestInterfaceLanguageSelection 验证语言切换写入偏好并以语言标签通知上层，重复点击不重复触发。
 */
func TestInterfaceLanguageSelection(t *testing.T) {
	var tags []string
	st, tt := newBatch3Panel(t, Actions{OnChangeLanguage: func(tag string) { tags = append(tags, tag) }})
	st.OpenSettings(SettingsTabGeneral)
	tt.Advance(time.Second)
	at := mygoui.Point{X: 560, Y: 400}
	for _, label := range []string{"English", "English", "简体中文", "跟随系统语言"} {
		scrollUntilClickable(t, tt, at, label)
	}
	if !slices.Equal(tags, []string{"en", "zh-Hans", ""}) {
		t.Fatalf("语言标签异常: %q", tags)
	}
	if st.Settings.Peek().InterfaceLanguage != domain.InterfaceLanguageSystem {
		t.Fatalf("偏好未保存: %q", st.Settings.Peek().InterfaceLanguage)
	}
}

func openSyncTab(t *testing.T, st *PanelState, tt *mygoui.Tester) {
	t.Helper()
	st.OpenSettings(SettingsTabSync)
	tt.Advance(time.Second)
}

/**
 * TestSyncTabIsOffByDefault 验证同步默认关闭、不展示联网入口，并说明不会联网与永不同步的内容。
 */
func TestSyncTabIsOffByDefault(t *testing.T) {
	calls := 0
	count := func() { calls++ }
	st, tt := newBatch3Panel(t, Actions{Sync: SyncSettingsActions{
		OnSyncNow: count, OnRefreshDevices: count, OnSetPairingWindow: func(bool) { calls++ },
		OnSubmitWebDAV: func(SyncWebDAVSubmission) { calls++ }, OnToggleEnabled: func(bool) { calls++ },
	}})
	openSyncTab(t, st, tt)
	if !tt.HasText("不会为同步建立任何网络连接") || !tt.HasText("敏感凭证与私密分组永不同步") {
		t.Fatalf("缺少默认关闭与同步范围说明: %v", tt.Texts())
	}
	for _, label := range []string{"立即同步", "保存并测试连接", "重新搜索设备", "允许其他设备配对"} {
		if _, ok := tt.Find(label); ok {
			t.Errorf("关闭时不应出现「%s」", label)
		}
	}
	if calls != 0 || st.Settings.Peek().SyncEnabled {
		t.Fatalf("仅打开分页不应触发任何动作: %d", calls)
	}
	mustClick(t, tt, "已关闭")
	if calls != 1 || !st.Settings.Peek().SyncEnabled || st.Settings.Peek().SyncActive() {
		t.Fatal("开启后尚未选择传输方式，不应视为可以同步")
	}
	if _, ok := tt.Find("立即同步"); ok {
		t.Fatal("选定传输方式之前不应出现立即同步")
	}
}

/**
 * TestSyncWebDAVSubmission 验证 WebDAV 表单的校验、凭证只出现在回调里、提交后草稿清空，以及设置表中没有凭证。
 */
func TestSyncWebDAVSubmission(t *testing.T) {
	const password, passphrase = "dav-password-7", "correct horse battery"
	svc := settings.NewService(settings.NewMemoryRepository(nil))
	var got []SyncWebDAVSubmission
	st := NewPanelState(svc, Actions{Sync: SyncSettingsActions{OnSubmitWebDAV: func(c SyncWebDAVSubmission) { got = append(got, c) }}})
	tt := mygoui.NewTester(PanelView(st), 944, 656)
	t.Cleanup(func() { assertStrictReactiveIntegrity(t, tt); tt.Close() })
	openSyncTab(t, st, tt)
	mustClick(t, tt, "已关闭")
	mustClick(t, tt, "WebDAV 服务器")
	at := mygoui.Point{X: 560, Y: 400}
	fill := func(label, text string) {
		t.Helper()
		scrollUntilClickable(t, tt, at, label+"输入")
		tt.Key(mygoui.Cmd, mygoui.KeyA)
		tt.Type(text)
	}
	submit := func(label string) {
		t.Helper()
		tt.Scroll(at, 0, -4000)
		tt.Advance(time.Second)
		scrollUntilClickable(t, tt, at, label)
	}
	expectError := func(want string) {
		t.Helper()
		if len(got) != 0 || !strings.Contains(st.Sync.FormError.Peek(), want) {
			t.Fatalf("期望提示含「%s」且不提交，实际 %q，提交 %d 次", want, st.Sync.FormError.Peek(), len(got))
		}
	}
	submit("保存配置")
	expectError("请填写 WebDAV 服务器地址")
	tt.Scroll(at, 0, -4000)
	fill("服务器地址", "https://user:pw@dav.example.com/")
	submit("保存配置")
	expectError("不要在地址中包含账号或密码")
	tt.Scroll(at, 0, -4000)
	fill("服务器地址", "http://dav.example.com/")
	fill("WebDAV 用户名", "demo")
	fill("WebDAV 密码", password)
	fill("同步口令", "short")
	submit("保存配置")
	expectError("至少需要 8 个字符")
	tt.Scroll(at, 0, -4000)
	fill("同步口令", passphrase)
	submit("保存配置")
	expectError("不一致")
	tt.Scroll(at, 0, -4000)
	fill("确认同步口令", passphrase)
	submit("保存配置")
	expectError("必须使用 https")
	tt.Scroll(at, 0, -4000)
	fill("服务器地址", "https://dav.example.com/sync")
	submit("保存并测试连接")

	want := SyncWebDAVSubmission{URL: "https://dav.example.com/sync", Username: "demo", Password: password, Passphrase: passphrase, Test: true}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("提交内容异常: %d 次", len(got))
	}
	for name, sig := range map[string]*mygoui.Signal[string]{"密码": st.Sync.PasswordDraft, "口令": st.Sync.PassphraseDraft, "确认口令": st.Sync.PassphraseConfirmDraft} {
		if sig.Peek() != "" {
			t.Errorf("提交后%s草稿没有清空", name)
		}
	}
	if s := fmt.Sprintf("%+v %v", got[0], got); strings.Contains(s, password) || strings.Contains(s, passphrase) {
		t.Fatal("打印提交内容时泄漏了凭证")
	}
	if dump := fmt.Sprintf("%#v", svc.Current()); !strings.Contains(dump, "https://dav.example.com/sync") || strings.Contains(dump, password) || strings.Contains(dump, passphrase) {
		t.Fatal("设置中应只有地址与用户名，没有凭证")
	}

	// 测试进行中不能重复提交，失败原因展示在表单内，已保存凭证后可以留空。
	tt.Frame()
	if !tt.HasText("正在保存配置并测试连接") || st.Sync.submitWebDAV(false) || len(got) != 1 {
		t.Fatal("测试进行中不应重复提交")
	}
	st.Sync.SetCredentialsSaved(true, true)
	st.Sync.SetTestResult(false, "服务器拒绝了用户名或密码")
	tt.Frame()
	if !tt.HasText("服务器拒绝了用户名或密码") {
		t.Fatal("测试失败原因没有展示")
	}
	if !st.Sync.submitWebDAV(true) || got[1].Password != "" || got[1].Passphrase != "" {
		t.Fatal("凭证已保存时应允许留空，并以空值表示沿用")
	}
	st.Sync.SetTestResult(true, "")
	tt.Frame()
	if !tt.HasText("连接成功") {
		t.Fatal("测试成功没有反馈")
	}
}

/**
 * TestSyncSecretDraftsAreCleared 验证离开分页、关闭设置与隐藏面板都会清空没有提交的凭证草稿。
 */
func TestSyncSecretDraftsAreCleared(t *testing.T) {
	st, tt := newBatch3Panel(t, Actions{})
	for name, leave := range map[string]func(){
		"切换分页": func() { st.SettingsTab.Set(SettingsTabGeneral) },
		"关闭设置": st.CloseSettings,
		"隐藏面板": st.HidePanel,
	} {
		openSyncTab(t, st, tt)
		st.Sync.PasswordDraft.Set("p")
		st.Sync.PassphraseDraft.Set("q")
		st.Sync.PassphraseConfirmDraft.Set("q")
		leave()
		tt.Frame()
		if st.Sync.PasswordDraft.Peek()+st.Sync.PassphraseDraft.Peek()+st.Sync.PassphraseConfirmDraft.Peek() != "" {
			t.Errorf("%s后凭证草稿仍在内存里", name)
		}
	}
}

/**
 * TestSyncLANPairingAndRevoke 验证配对须先看到有效配对码才能确认、取消会通知上层、撤销需要二次确认。
 */
func TestSyncLANPairingAndRevoke(t *testing.T) {
	var log []string
	rec := func(name string) func(string) { return func(id string) { log = append(log, name+":"+id) } }
	st, tt := newBatch3Panel(t, Actions{Sync: SyncSettingsActions{
		OnStartPairing: rec("start"), OnConfirmPairing: rec("confirm"), OnCancelPairing: rec("cancel"), OnRevokePeer: rec("revoke"),
	}})
	st.UpdateSettings(func(c *domain.AppSettings) { c.SyncEnabled, c.SyncTransport = true, domain.SyncTransportLAN })
	st.Sync.SetDiscovered([]SyncDiscoveredDevice{{DeviceID: "d1", Name: "工作室", Address: "192.168.1.2"}})
	st.Sync.SetPeers([]domain.SyncPeer{{DeviceID: "p1", Name: "笔记本"}})
	openSyncTab(t, st, tt)
	at := mygoui.Point{X: 560, Y: 400}
	top := func() { tt.Scroll(at, 0, -4000); tt.Advance(time.Second) }

	scrollUntilClickable(t, tt, at, "与 工作室 配对")
	if _, ok := tt.Find("两端一致，确认配对"); ok {
		t.Fatal("没有配对码之前不应出现确认按钮")
	}
	st.Sync.SetPairing(SyncPairing{Phase: SyncPairingCompare, DeviceID: "d1", DeviceName: "工作室", Code: "12a456"})
	tt.Frame()
	if st.Sync.Pairing.Peek().Phase != SyncPairingFailed {
		t.Fatal("无效配对码不应进入核对")
	}
	st.Sync.SetPairing(SyncPairing{Phase: SyncPairingCompare, DeviceID: "d1", DeviceName: "工作室", Code: "048213"})
	tt.Frame()
	if !tt.HasExactText("048 213") || !tt.HasText("两端完全一致才可以确认") {
		t.Fatalf("配对码或核对说明缺失: %v", tt.Texts())
	}
	top()
	scrollUntilClickable(t, tt, at, "两端一致，确认配对")
	if st.Sync.Pairing.Peek().Phase != SyncPairingWaiting || !tt.HasText("正在等待「工作室」确认") {
		t.Fatal("本机确认后应等待对方")
	}
	top()
	scrollUntilClickable(t, tt, at, "取消配对")
	scrollUntilClickable(t, tt, at, "撤销与 笔记本 的配对")
	if slices.Contains(log, "revoke:p1") || !st.ConfirmDialog.Open.Peek() {
		t.Fatal("撤销需要二次确认")
	}
	mustClick(t, tt, "撤销配对")
	if want := []string{"start:d1", "confirm:d1", "cancel:d1", "revoke:p1"}; !slices.Equal(log, want) {
		t.Fatalf("回调顺序 = %v，期望 %v", log, want)
	}
}

/**
 * TestSyncStatusAndConflicts 验证立即同步、状态与错误展示、冲突副本的遮挡、恢复与二次确认删除。
 */
func TestSyncStatusAndConflicts(t *testing.T) {
	var syncs, reloads int
	var restored, dismissed []int64
	st, tt := newBatch3Panel(t, Actions{Sync: SyncSettingsActions{
		OnSyncNow: func() { syncs++ }, OnReloadConflicts: func() { reloads++ },
		OnRestoreConflict: func(id int64) { restored = append(restored, id) }, OnDismissConflict: func(id int64) { dismissed = append(dismissed, id) },
	}})
	sampleSyncState(st, domain.SyncTransportWebDAV)
	st.Sync.SetStatus(SyncStatus{Phase: SyncPhaseIdle})
	openSyncTab(t, st, tt)
	at := mygoui.Point{X: 560, Y: 400}
	scrollUntilClickable(t, tt, at, "立即同步")
	st.Sync.syncNow()
	if syncs != 1 || !tt.HasText("正在同步…") {
		t.Fatalf("同步进行中不应重复触发: %d", syncs)
	}
	done := time.Date(2027, 1, 1, 9, 5, 0, 0, time.Local)
	st.Sync.SetStatus(SyncStatus{Phase: SyncPhaseFailed, LastSyncedAt: done, Uploaded: 3, Downloaded: 4, Error: "服务器空间不足"})
	tt.Frame()
	if !tt.HasText("上次同步 2027-01-01 09:05 · 上传 3 条 · 下载 4 条") || !tt.HasText("服务器空间不足") {
		t.Fatalf("状态或错误没有展示: %v", tt.Texts())
	}

	const body = "另一台设备上改过的会议纪要"
	if !tt.HasText(body) {
		t.Fatal("冲突副本没有展示")
	}
	st.SetAutoSafeBlur(true, nil)
	tt.Frame()
	if tt.HasText(body) {
		t.Fatal("安全模糊时冲突副本内容应遮挡")
	}
	st.SetAutoSafeBlur(false, nil)
	scrollUntilClickable(t, tt, at, "恢复冲突副本 9")
	scrollUntilClickable(t, tt, at, "删除冲突副本 9")
	if len(dismissed) != 0 {
		t.Fatal("删除冲突副本需要二次确认")
	}
	mustClick(t, tt, "删除副本")
	if !slices.Equal(restored, []int64{9}) || !slices.Equal(dismissed, []int64{9}) {
		t.Fatalf("冲突副本回调异常: %v %v", restored, dismissed)
	}

	secret := domain.SyncConflict{ID: 10, Item: domain.ClipItem{IsSecret: true, ContentText: "x"}}
	st.Sync.SetConflicts([]domain.SyncConflict{secret})
	if len(st.Sync.Conflicts.Peek()) != 0 {
		t.Fatal("敏感内容不应进入冲突列表")
	}
	sampleSyncState(st, domain.SyncTransportWebDAV)
	st.ForgetItems([]int64{1})
	if len(st.Sync.Conflicts.Peek()) != 0 || reloads != 1 {
		t.Fatal("条目移入私密分组后应清空冲突副本并重新加载")
	}
}

/**
 * TestStorageMigrationLocksPanel 验证迁移进行中 Esc、快捷键与点击都无法触达主面板，提交点后不能取消。
 */
func TestStorageMigrationLocksPanel(t *testing.T) {
	var started []string
	var canceled, pastes, reloads, shots int
	st, tt := newBatch3Panel(t, Actions{
		OnPaste: func(domain.ClipItem, bool) { pastes++ }, OnReload: func(domain.SearchQuery) { reloads++ }, OnTriggerScreenshot: func() { shots++ },
		StorageMigration: StorageMigrationActions{OnStart: func(dir string) { started = append(started, dir) }, OnCancel: func() { canceled++ }},
	})
	m := st.StorageMigration
	m.SetLocation("/data/old", "/data/old")
	if m.RequestMigration("/data/old/") || m.RequestMigration(" ") {
		t.Fatal("目标与当前位置相同时不应打开确认页")
	}
	m.RequestMigration("/Volumes/disk/new")
	tt.Frame()
	tt.Key(0, mygoui.KeyEscape)
	tt.Frame()
	if m.Open.Peek() || len(started) != 0 {
		t.Fatal("确认页应能用 Esc 取消")
	}
	st.OpenQuickLook(st.Items.Peek()[0])
	m.RequestMigration("/Volumes/disk/new")
	tt.Frame()
	mustClick(t, tt, "开始移动")
	if !slices.Equal(started, []string{"/Volumes/disk/new"}) || st.QuickLookOpen.Peek() {
		t.Fatalf("开始后应收起其他浮层: %v", started)
	}

	reloads = 0
	m.SetProgress(StorageMigrationProgress{Phase: StorageMigrationCopy, FilesDone: 1, FilesTotal: 4, BytesDone: 50, BytesTotal: 100, CurrentFile: "media/a.png", Cancelable: true})
	tt.Advance(time.Second)
	for _, want := range []string{"正在复制资料库文件", "30%", "已处理 1 个文件，共 4 个", "media/a.png"} {
		if !tt.HasText(want) {
			t.Errorf("进度缺少「%s」: %v", want, tt.Texts())
		}
	}
	for _, key := range []mygoui.Key{mygoui.KeyEscape, mygoui.KeyEnter, mygoui.KeySpace, mygoui.Key1, mygoui.KeyRight} {
		tt.Key(0, key)
	}
	for _, key := range []mygoui.Key{mygoui.Key1, mygoui.KeyBracketRight, mygoui.KeyF, mygoui.KeyT} {
		tt.Key(mygoui.Cmd, key)
	}
	tt.Type("abc")
	tt.ClickAt(mygoui.Point{X: 5, Y: 5})
	if r, ok := tt.Find("区域截图"); ok {
		tt.ClickAt(mygoui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
	}
	st.CyclePinboard(1)
	tt.Frame()
	if !m.Running() || pastes+reloads+shots != 0 || st.Query.Peek() != "" || st.QuickLookOpen.Peek() || st.SelectedIndex.Peek() != 0 || st.ActivePinboardID.Peek() != 0 {
		t.Fatalf("迁移期间操作泄漏到主面板: paste=%d reload=%d shot=%d query=%q", pastes, reloads, shots, st.Query.Peek())
	}

	m.SetProgress(StorageMigrationProgress{Phase: StorageMigrationVerify, BytesTotal: 100, Cancelable: true})
	tt.Advance(time.Second)
	if !tt.HasText("62%") {
		t.Fatalf("换到校验阶段后进度不应倒退: %v", tt.Texts())
	}
	m.SetProgress(StorageMigrationProgress{Phase: StorageMigrationCommit, Cancelable: true})
	tt.Advance(time.Second)
	_ = tt.Click("取消移动")
	m.requestCancel()
	if canceled != 0 || !tt.HasText("此时不能取消") {
		t.Fatalf("提交点之后不应再允许取消: %d %v", canceled, tt.Texts())
	}

	m.Canceled()
	m.SetProgress(StorageMigrationProgress{Phase: StorageMigrationCopy})
	tt.Advance(time.Second)
	if m.Running() || !tt.HasText("已取消移动资料库") {
		t.Fatal("迟到的进度不应让结果页退回进行中")
	}
	tt.Key(0, mygoui.KeyEscape)
	tt.Frame()
	if m.Open.Peek() || m.CurrentDir.Peek() != "/data/old" {
		t.Fatal("结果页应可关闭，当前位置保持不变")
	}
}

/**
 * TestStorageMigrationCancelOnce 验证取消只通知一次，等待期间按钮禁用并给出反馈。
 */
func TestStorageMigrationCancelOnce(t *testing.T) {
	canceled := 0
	st, tt := newBatch3Panel(t, Actions{StorageMigration: StorageMigrationActions{OnStart: func(string) {}, OnCancel: func() { canceled++ }}})
	st.StorageMigration.SetLocation("/a", "/a")
	st.StorageMigration.RequestMigration("/b")
	tt.Frame()
	mustClick(t, tt, "开始移动")
	mustClick(t, tt, "取消移动")
	_ = tt.Click("取消移动")
	if canceled != 1 || !tt.HasText("正在取消，请稍候") || !st.StorageMigration.Running() {
		t.Fatalf("取消应只请求一次并等待上层停下: %d", canceled)
	}
}

/**
 * TestStorageMigrationResults 验证失败说明、成功后的路径与访达入口、旧数据二次确认，以及需要重启时保持锁定。
 */
func TestStorageMigrationResults(t *testing.T) {
	var revealed, removed []string
	restarts := 0
	st, tt := newBatch3Panel(t, Actions{StorageMigration: StorageMigrationActions{
		OnStart: func(string) {}, OnRevealDir: func(d string) { revealed = append(revealed, d) },
		OnRemoveOldData: func(d string) { removed = append(removed, d) }, OnRestart: func() { restarts++ },
	}})
	m := st.StorageMigration
	begin := func() {
		t.Helper()
		m.SetLocation("/data/old", "/data/default")
		m.RequestMigration("/data/new")
		tt.Frame()
		mustClick(t, tt, "开始移动")
	}
	begin()
	m.Fail("目标磁盘已断开")
	tt.Frame()
	if !tt.HasText("目标磁盘已断开") || !tt.HasText("原资料库未受影响") {
		t.Fatalf("失败页缺少原因或说明: %v", tt.Texts())
	}
	mustClick(t, tt, "关闭")

	begin()
	m.Succeed("", "有 1 个符号链接没有移动")
	tt.Frame()
	if !tt.HasExactText("/data/old") || !tt.HasExactText("/data/new") || !tt.HasText("符号链接") || m.CurrentDir.Peek() != "/data/new" {
		t.Fatalf("成功页缺少新旧路径: %v", tt.Texts())
	}
	mustClick(t, tt, "在访达中显示")
	mustClick(t, tt, "移除旧数据")
	tt.Key(0, mygoui.KeyEscape)
	tt.Frame()
	if len(removed) != 0 || st.ConfirmDialog.Open.Peek() || !m.Open.Peek() {
		t.Fatal("Esc 应只取消二次确认，保留结果页")
	}
	mustClick(t, tt, "移除旧数据")
	mustClick(t, tt, "永久删除旧数据")
	if !slices.Equal(revealed, []string{"/data/new"}) || !slices.Equal(removed, []string{"/data/old"}) {
		t.Fatalf("回调路径异常: %v %v", revealed, removed)
	}
	tt.Key(0, mygoui.KeyEscape)
	if !m.Open.Peek() {
		t.Fatal("移除旧数据期间不应关闭结果页")
	}
	m.SetOldDataRemoved(2, "")
	tt.Frame()
	if _, ok := tt.Find("移除旧数据"); ok || !tt.HasText("其中 2 个文件在移动之后有改动") {
		t.Fatal("移除完成后应说明保留的文件并撤下按钮")
	}
	mustClick(t, tt, "完成")

	begin()
	m.RequireRestart()
	tt.Frame()
	tt.Key(0, mygoui.KeyEscape)
	tt.Frame()
	if !m.Running() {
		t.Fatal("需要重启时资料库仍冻结，弹窗应保持锁定")
	}
	mustClick(t, tt, "立即重新启动")
	if restarts != 1 {
		t.Fatal("重启入口没有生效")
	}
}

/**
 * TestStorageLocationSettings 验证资料库位置的路径、选择与恢复默认，默认位置下不显示恢复入口。
 */
func TestStorageLocationSettings(t *testing.T) {
	chosen := 0
	st, tt := newBatch3Panel(t, Actions{StorageMigration: StorageMigrationActions{OnChooseDir: func() { chosen++ }}})
	st.StorageMigration.SetLocation("/data/default", "/data/default")
	st.OpenSettings(SettingsTabCapture)
	tt.Advance(time.Second)
	at := mygoui.Point{X: 560, Y: 400}
	scrollUntilClickable(t, tt, at, "选择新位置")
	if _, ok := tt.Find("恢复默认位置"); ok || chosen != 1 || !tt.HasText("当前使用默认位置") {
		t.Fatal("默认位置下不应提供恢复入口")
	}
	st.StorageMigration.SetLocation("/Volumes/disk/lib", "/data/default")
	tt.Frame()
	scrollUntilClickable(t, tt, at, "恢复默认位置")
	if m := st.StorageMigration; !m.Open.Peek() || m.TargetDir.Peek() != "/data/default" || m.SourceDir.Peek() != "/Volumes/disk/lib" {
		t.Fatal("恢复默认位置应走同一套迁移确认")
	}
}

/**
 * TestPreferencesWindowShowsMigrationLock 验证独立设置窗口同样显示迁移锁定弹窗。
 */
func TestPreferencesWindowShowsMigrationLock(t *testing.T) {
	st := NewPanelState(nil, Actions{StorageMigration: StorageMigrationActions{OnStart: func(string) {}}})
	st.SettingsTab.Set(SettingsTabSync)
	tt := mygoui.NewTester(PreferencesView(st), 780, 540)
	t.Cleanup(func() { assertStrictReactiveIntegrity(t, tt); tt.Close() })
	tt.Frame()
	st.StorageMigration.SetLocation("/a", "/a")
	st.StorageMigration.RequestMigration("/b")
	tt.Frame()
	mustClick(t, tt, "开始移动")
	tt.Key(0, mygoui.KeyEscape)
	_ = tt.Click("已关闭")
	tt.Frame()
	if !st.StorageMigration.Running() || st.Settings.Peek().SyncEnabled {
		t.Fatal("设置窗口在迁移期间应同样锁定")
	}
}

/**
 * TestBatch4OverlaysFitAllLayouts 验证迁移弹窗与同步分页在居中、抽屉与最矮底坞下都留在窗口内，底部按钮可以点到。
 */
func TestBatch4OverlaysFitAllLayouts(t *testing.T) {
	for _, lay := range []struct {
		w, h float32
		edge window.DockEdge
	}{{944, 656, window.DockCenter}, {380, 800, window.DockRight}, {1224, 320, window.DockBottom}} {
		st, tt := newBatch3Panel(t, Actions{})
		resizePanel(st, tt, lay.w, lay.h, lay.edge)
		st.StorageMigration.SetLocation("/Users/demo/Library/Application Support/AmberClipper", "/x")
		st.StorageMigration.RequestMigration("/Volumes/" + strings.Repeat("LongDirectoryName", 8))
		st.StorageMigration.Succeed("", "")
		tt.Advance(time.Second)
		card, _ := tt.Find("资料库迁移弹窗")
		if card.X < 0 || card.Y < 0 || card.X+card.W > lay.w || card.Y+card.H > lay.h {
			t.Errorf("%.0fx%.0f 迁移弹窗超出窗口: %v", lay.w, lay.h, card)
		}
		mustClick(t, tt, "完成")
		sampleSyncState(st, domain.SyncTransportLAN)
		openSyncTab(t, st, tt)
		scrollUntilClickable(t, tt, mygoui.Point{X: lay.w * 0.55, Y: lay.h * 0.7}, "两端一致，确认配对")
	}
}

/**
 * TestBatch4ContrastAcrossThemes 验证新控件的前景与底色组合在四套主题下均达到 4.5:1，半透明底色先叠到所在层级。
 */
func TestBatch4ContrastAcrossThemes(t *testing.T) {
	for _, th := range theme.AllThemes() {
		dialog := th.PanelGlass.WithAlpha(0.95).Over(th.Background)
		inset := th.InsetBg.Over(dialog)
		card := th.CardDefault.Over(inset)
		focused := th.FocusedCardBg.Over(dialog)
		for _, p := range []struct {
			name   string
			fg, bg theme.RGBA
		}{
			{"侧边提示标题", th.TextSecondary, dialog},
			{"关联记录时间", th.AccentText, inset}, {"关联记录来源", th.TextSecondary, inset}, {"关联记录摘要", th.TextPrimary, inset},
			{"当前关联记录时间", th.AccentText, focused}, {"当前关联记录来源", th.TextSecondary, focused},
			{"输入框占位文案", th.TextSecondary, card}, {"配对码", th.AccentText, card}, {"列表次级说明", th.TextSecondary, card},
			{"主动作按钮", th.AccentText, th.AccentSwatch.WithAlpha(0.16).Over(inset)}, {"卡片内主动作按钮", th.AccentText, th.AccentSwatch.WithAlpha(0.16).Over(card)},
			{"次动作按钮", th.TextPrimary, th.TextSecondary.WithAlpha(0.10).Over(card)},
			{"禁用按钮", th.TextSecondary, th.TextSecondary.WithAlpha(0.10).Over(inset)}, {"卡片内禁用按钮", th.TextSecondary, th.TextSecondary.WithAlpha(0.10).Over(card)},
			{"错误提示", th.StatusDanger, th.DiffDelBg.Over(inset)}, {"卡片内错误提示", th.StatusDanger, th.DiffDelBg.Over(card)}, {"删除文字按钮", th.StatusDanger, card},
			{"连接成功", th.StatusSuccess, inset}, {"迁移取消按钮禁用态", th.TextSubtle, inset}, {"迁移危险按钮", th.StatusDanger, th.DiffDelBg.Over(dialog)},
			{"类型选项", th.TextSecondary, th.InsetBg.Over(card)}, {"选中的类型选项", th.AccentText, th.AccentSwatch.WithAlpha(0.16).Over(card)},
		} {
			if ratio := theme.ContrastRatio(p.fg, p.bg); ratio < theme.MinContrastAA {
				t.Errorf("主题 %s「%s」对比度 %.2f 低于 %.1f", th.ID, p.name, ratio, theme.MinContrastAA)
			}
		}
	}
}
