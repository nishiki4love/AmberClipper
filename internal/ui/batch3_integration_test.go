/**
 * @file internal/ui/batch3_integration_test.go
 * @description 批次 3 集成测试：在完整 PanelView 内验证分组编辑器、私密分组弹窗、归组入口、
 * 加密条目守卫、自动与手动安全模糊合成，以及锁定后明文的清除。
 */
package ui

import (
	"bytes"
	"image/color"
	"image/png"
	"slices"
	"strings"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/internal/window"
	"github.com/nishiki4love/AmberClipper/locales"
)

const testVaultID = int64(3)

/**
 * newBatch3Panel 渲染完整主面板，并在测试结束时校验响应式完整性。
 */
func newBatch3Panel(t *testing.T, actions Actions, items ...domain.ClipItem) (*PanelState, *mygoui.Tester) {
	t.Helper()
	st := NewPanelState(nil, actions)
	now := time.Unix(1_700_000_000, 0)
	st.Now.Set(now)
	st.SetPinboards(previewPinboards())
	if len(items) == 0 {
		items = previewItemsForTheme(now, "#C98A2C", "香槟琥珀主色阶", false)
	}
	st.SetItems(items, len(items))
	tt := mygoui.NewTester(PanelView(st), 944, 656)
	tt.Frame()
	t.Cleanup(func() {
		assertStrictReactiveIntegrity(t, tt)
		tt.Close()
	})
	return st, tt
}

/**
 * vaultItem 构造私密分组内的条目，标题为空时表示上层未能解密。
 */
func vaultItem(id int64, ct domain.ContentType, title, content string) domain.ClipItem {
	board := testVaultID
	return domain.ClipItem{
		ID: id, ContentType: ct, Title: title, ContentText: content, SourceApp: "备忘录",
		IsEncrypted: true, MediaEncrypted: ct == domain.ContentTypeImage, PinboardID: &board,
	}
}

func mustClick(t *testing.T, tt *mygoui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatalf("点击「%s」失败: %v，当前文本=%v", label, err, tt.Texts())
	}
	tt.Frame()
}

func rectCenter(t *testing.T, tt *mygoui.Tester, label string) mygoui.Point {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("未找到「%s」", label)
	}
	return mygoui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2}
}

/**
 * waitFor 推进帧直到异步解码结果回到界面。
 */
func waitFor(t *testing.T, tt *mygoui.Tester, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("等待超时: %s", what)
		}
		time.Sleep(2 * time.Millisecond)
		tt.Frame()
	}
}

func encodeTestPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, makeSampleNRGBA(24, 16, color.NRGBA{R: 200, G: 120, B: 40, A: 255})); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

/**
 * TestVaultPassphraseInputNeverLeaksToPanel 验证在口令框录入数字、空格与各类快捷键时，
 * 列表不会粘贴、速览或切组，且字符原样进入口令草稿。
 */
func TestVaultPassphraseInputNeverLeaksToPanel(t *testing.T) {
	pastes := 0
	var unlocked string
	st, tt := newBatch3Panel(t, Actions{
		OnPaste: func(domain.ClipItem, bool) { pastes++ },
		Vault:   VaultModalActions{OnUnlock: func(pass string) { unlocked = pass }},
	})
	st.VaultModal.OpenForPinboard(VaultModalUnlock, domain.Pinboard{ID: testVaultID, Name: "私密加密", IsEncrypted: true})
	tt.Frame()
	if !tt.Focused("解锁口令输入") {
		t.Fatalf("弹窗打开后焦点应落在口令框")
	}

	selected := st.SelectedIndex.Peek()
	for _, key := range []mygoui.Key{mygoui.Key1, mygoui.Key2, mygoui.Key3, mygoui.KeySpace, mygoui.Key4} {
		tt.Key(0, key)
		tt.Type(map[mygoui.Key]string{mygoui.Key1: "1", mygoui.Key2: "2", mygoui.Key3: "3", mygoui.KeySpace: " ", mygoui.Key4: "4"}[key])
	}
	for _, key := range []mygoui.Key{mygoui.Key1, mygoui.Key2, mygoui.KeyBracketLeft, mygoui.KeyBracketRight, mygoui.KeyT} {
		tt.Key(mygoui.Cmd, key)
		tt.Key(mygoui.Cmd|mygoui.Shift, key)
	}
	for _, key := range []mygoui.Key{mygoui.KeyLeft, mygoui.KeyRight, mygoui.KeyUp, mygoui.KeyDown} {
		tt.Key(0, key)
	}
	tt.Frame()

	if got := st.VaultModal.PassphraseDraft.Peek(); got != "123 4" {
		t.Fatalf("口令应原样录入，实际=%q", got)
	}
	tt.Key(0, mygoui.KeyEnter)
	tt.Frame()
	if unlocked != "123 4" {
		t.Fatalf("回车应提交口令，实际=%q", unlocked)
	}
	if pastes != 0 || st.QuickLookOpen.Peek() || st.ActivePinboardID.Peek() != 0 || st.SelectedIndex.Peek() != selected || st.Query.Peek() != "" {
		t.Fatalf("口令框按键泄漏到主面板: pastes=%d quicklook=%v board=%d index=%d query=%q",
			pastes, st.QuickLookOpen.Peek(), st.ActivePinboardID.Peek(), st.SelectedIndex.Peek(), st.Query.Peek())
	}
	if tt.HasText("123 4") {
		t.Fatalf("口令不得明文显示")
	}
}

/**
 * TestOverlaysBlockPanelShortcuts 验证各浮层打开时，即使焦点不在输入框，列表快捷键也不生效；
 * 速览浏览态保留回车粘贴。
 */
func TestOverlaysBlockPanelShortcuts(t *testing.T) {
	pastes := 0
	st, tt := newBatch3Panel(t, Actions{OnPaste: func(domain.ClipItem, bool) { pastes++ }})
	openers := map[string]func(){
		"设置":    func() { st.OpenSettings(SettingsTabPrivacy) },
		"分组编辑器": func() { st.RequestNewPinboard() },
		"私密管理":  func() { st.VaultModal.OpenMode(VaultModalManage, "私密加密") },
		"权限引导":  func() { st.ShowPermissionGuide(PermissionGuideAccessibility) },
		"二次确认":  func() { st.ConfirmDialog.Show(ConfirmDialogSpec{Title: "确认", ConfirmLabel: "继续"}) },
	}
	for name, open := range openers {
		open()
		tt.Frame()
		if !st.HasOpenOverlay() {
			t.Fatalf("%s 打开后 HasOpenOverlay 应为 true", name)
		}
		for _, key := range []mygoui.Key{mygoui.Key2, mygoui.KeyBracketRight} {
			tt.Key(mygoui.Cmd, key)
		}
		tt.Key(0, mygoui.KeyDown)
		if pastes != 0 || st.ActivePinboardID.Peek() != 0 || st.SelectedIndex.Peek() != 0 || st.QuickLookOpen.Peek() {
			t.Fatalf("%s 打开时快捷键泄漏: pastes=%d board=%d index=%d", name, pastes, st.ActivePinboardID.Peek(), st.SelectedIndex.Peek())
		}
		// 模态层已拦下窗口快捷键，状态层的守卫须独立成立，供搜索框按键与后续入口复用。
		if st.CanOperateHistory() || st.handlePasteKey(false) || st.handleQuickLookKey() || pastes != 0 {
			t.Fatalf("%s 打开时状态守卫失效", name)
		}
		tt.Key(0, mygoui.KeyEscape)
		tt.Frame()
		if st.HasOpenOverlay() {
			t.Fatalf("Esc 应关闭%s", name)
		}
	}

	st.OpenQuickLook(st.Items.Peek()[1])
	tt.Frame()
	tt.Key(0, mygoui.KeyEnter)
	if pastes != 1 {
		t.Fatalf("速览浏览态回车应粘贴 1 次，实际=%d", pastes)
	}
}

/**
 * TestRecoveryKeyPageResistsDismissal 验证恢复密钥未确认保存前，Esc 与关闭按钮都不能关掉弹窗。
 */
func TestRecoveryKeyPageResistsDismissal(t *testing.T) {
	saved := 0
	st, tt := newBatch3Panel(t, Actions{Vault: VaultModalActions{OnRecoveryKeySaved: func() { saved++ }}})
	st.VaultModal.OpenMode(VaultModalSetup, "私密加密")
	st.VaultModal.ShowRecoveryKey("AMBR-7K2M-9QXD-4TWN")
	tt.Frame()

	tt.Key(0, mygoui.KeyEscape)
	tt.Frame()
	tt.ClickAt(mygoui.Point{X: 8, Y: 640})
	tt.Frame()
	if !st.VaultModal.Open.Peek() || !tt.HasText("AMBR-7K2M-9QXD-4TWN") {
		t.Fatalf("未确认保存时不得关闭恢复密钥页")
	}
	mustClick(t, tt, "我已离线保存恢复密钥")
	if !st.VaultModal.RecoveryKeyAck.Peek() {
		t.Fatalf("勾选未生效")
	}
	mustClick(t, tt, "完成并进入私密分组")
	if st.VaultModal.Open.Peek() || saved != 1 || st.VaultModal.RecoveryKeyDisplay.Peek() != "" {
		t.Fatalf("确认后应关闭弹窗并清掉密钥，saved=%d key=%q", saved, st.VaultModal.RecoveryKeyDisplay.Peek())
	}
}

/**
 * TestPinboardTabsFollowRenameAndLockState 验证标签随重命名刷新，拥挤时不会挤掉右侧按钮或撑高胶囊。
 */
func TestPinboardTabsFollowRenameAndLockState(t *testing.T) {
	var edited domain.Pinboard
	st, tt := newBatch3Panel(t, Actions{OnEditPinboard: func(b domain.Pinboard) { edited = b }})
	before, _ := tt.Find("搜滤胶囊条")

	boards := previewPinboards()
	boards[0].Name = "每日模板"
	st.SetPinboards(boards)
	tt.Frame()
	if !tt.HasExactText("每日模板") || tt.HasExactText("常用片段") {
		t.Fatalf("重命名后标签未刷新: %v", tt.Texts())
	}

	st.SetPinboards(crowdedPinboards())
	st.SelectPinboard(13)
	tt.Advance(time.Second)
	after, _ := tt.Find("搜滤胶囊条")
	if after.H != before.H {
		t.Fatalf("分组增多后胶囊高度变化: %v -> %v", before.H, after.H)
	}
	for _, label := range []string{"编辑当前分组", "新建分组", "偏好设置"} {
		r, ok := tt.Find(label)
		if !ok || r.X < after.X || r.X+r.W > after.X+after.W {
			t.Fatalf("「%s」被挤出胶囊: %v，胶囊=%v", label, r, after)
		}
	}
	area, _ := tt.Find("分组标签区")
	if r, ok := tt.Find("客户反馈"); !ok || r.X < area.X-7 || r.X+r.W > area.X+area.W+7 {
		t.Fatalf("激活的末尾标签应滚入视野: %v，标签区=%v", r, area)
	}

	mustClick(t, tt, "编辑当前分组")
	if edited.ID != 13 {
		t.Fatalf("编辑入口应传出当前分组，实际=%+v", edited)
	}
	if err := tt.RightClick("客户反馈"); err != nil {
		t.Fatal(err)
	}
	edited = domain.Pinboard{}
	if err := tt.ChooseMenuItem("编辑分组"); err != nil || edited.ID != 13 {
		t.Fatalf("标签右键菜单应提供编辑入口: err=%v edited=%+v", err, edited)
	}
	mustClick(t, tt, "新建分组")
	if !st.PinboardEditor.Open.Peek() || st.PinboardEditor.PinboardID.Peek() != 0 {
		t.Fatalf("新建分组应打开空白编辑器")
	}
}

/**
 * TestAssignEntriesMenuBatchAndDrag 验证右键菜单、多选条与拖拽三条归组路径，以及拖拽后单击仍然有效。
 */
func TestAssignEntriesMenuBatchAndDrag(t *testing.T) {
	type call struct {
		ids   []int64
		board int64
	}
	var calls []call
	pastes := 0
	st, tt := newBatch3Panel(t, Actions{
		OnPaste: func(domain.ClipItem, bool) { pastes++ },
		OnAssignPinboard: func(items []domain.ClipItem, board int64) {
			c := call{board: board}
			for _, it := range items {
				c.ids = append(c.ids, it.ID)
			}
			calls = append(calls, c)
		},
	})
	expect := func(what string, board int64, ids ...int64) {
		t.Helper()
		if len(calls) != 1 || calls[0].board != board || !slices.Equal(calls[0].ids, ids) {
			t.Fatalf("%s 归组参数不符: %+v", what, calls)
		}
		calls = nil
	}

	if err := tt.RightClick("卡片-202-香槟琥珀主色阶"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("归入分组", "代码与色值"); err != nil {
		t.Fatalf("右键归组失败: %v 菜单=%v", err, tt.Menu())
	}
	expect("右键菜单", 2, 202)

	from, to := rectCenter(t, tt, "卡片-203-OCR 队列防抖 Hook"), rectCenter(t, tt, "常用片段")
	tt.Drag(from, to)
	tt.Frame()
	expect("拖拽", 1, 203)
	if st.SelectedIndex.Peek() != 0 || len(st.SelectedIDs.Peek()) != 0 {
		t.Fatalf("拖拽不应改变选中态: index=%d ids=%v", st.SelectedIndex.Peek(), st.SelectedIDs.Peek())
	}
	tt.ClickAt(from)
	tt.Frame()
	if st.SelectedIndex.Peek() != 2 {
		t.Fatalf("拖拽之后单击应正常选中，实际 index=%d", st.SelectedIndex.Peek())
	}

	st.HandleCardSelect(0, false, false)
	st.HandleCardSelect(1, true, false)
	tt.Frame()
	mustClick(t, tt, "归入分组")
	if err := tt.ChooseMenuItem("常用片段"); err != nil {
		t.Fatal(err)
	}
	expect("多选条", 1, 201, 202)
	if len(st.SelectedIDs.Peek()) != 0 {
		t.Fatalf("批量归组后应清空多选")
	}

	// 已归组条目可以移出，拖到全部历史等价于移出分组。
	items := slices.Clone(st.Items.Peek())
	board := int64(2)
	items[1].PinboardID = &board
	st.SetItems(items, len(items))
	tt.Frame()
	st.OpenQuickLook(items[1])
	tt.Frame()
	mustClick(t, tt, "归入分组")
	if err := tt.ChooseMenuItem("移出分组"); err != nil {
		t.Fatal(err)
	}
	expect("速览移出", 0, 202)
	st.CloseQuickLook()
	tt.Frame()
	tt.Drag(rectCenter(t, tt, "卡片-202-香槟琥珀主色阶"), rectCenter(t, tt, "全部历史"))
	expect("拖到全部历史", 0, 202)
	if pastes != 0 {
		t.Fatalf("归组流程不应触发粘贴")
	}
}

/**
 * TestLockedPinboardSelectionAndPurge 验证进入锁定分组不展示条目并请求解锁，解锁后可加载，
 * 再次锁定时列表、速览、多选与搜索词全部清空。
 */
func TestLockedPinboardSelectionAndPurge(t *testing.T) {
	var asked []int64
	reloads := 0
	st, tt := newBatch3Panel(t, Actions{
		OnLockedPinboardSelected: func(b domain.Pinboard) { asked = append(asked, b.ID) },
		OnReload:                 func(domain.SearchQuery) { reloads++ },
	})
	mustClick(t, tt, "私密加密")
	if st.ActivePinboardID.Peek() != testVaultID || len(st.Items.Peek()) != 0 || !slices.Equal(asked, []int64{testVaultID}) {
		t.Fatalf("进入锁定分组异常: board=%d items=%d asked=%v", st.ActivePinboardID.Peek(), len(st.Items.Peek()), asked)
	}
	if reloads != 0 {
		t.Fatalf("锁定分组不应触发加载，实际=%d", reloads)
	}
	if _, ok := tt.Find("私密分组锁定占位"); !ok {
		t.Fatalf("应显示锁定占位")
	}
	mustClick(t, tt, "解锁私密分组")
	if len(asked) != 2 {
		t.Fatalf("占位按钮应再次请求解锁，实际=%v", asked)
	}

	// 迟到的加载结果在锁定期间不得进入列表。
	secret := vaultItem(401, domain.ContentTypeText, "银行备忘", "保险箱密码 8842")
	st.SetItems([]domain.ClipItem{secret}, 1)
	tt.Frame()
	if len(st.Items.Peek()) != 0 || tt.HasText("银行备忘") {
		t.Fatalf("锁定期间不得展示条目")
	}

	st.SetPinboardUnlocked(testVaultID, true)
	st.SetItems([]domain.ClipItem{secret, vaultItem(402, domain.ContentTypeText, "备用", "第二条")}, 2)
	tt.Frame()
	if !tt.HasText("银行备忘") || tt.HasText(locales.PanelItemLocked()) {
		t.Fatalf("解锁后应展示明文: %v", tt.Texts())
	}
	st.HandleCardSelect(0, false, false)
	st.HandleCardSelect(1, true, false)
	st.OpenQuickLook(secret)
	st.QuickLookDraftContent.Set("保险箱密码 8842")
	st.Query.Set("保险箱")
	tt.Frame()

	st.SetPinboardUnlocked(testVaultID, false)
	tt.Frame()
	if len(st.Items.Peek()) != 0 || st.QuickLookOpen.Peek() || st.QuickLookItem.Peek() != nil ||
		st.QuickLookDraftContent.Peek() != "" || len(st.SelectedIDs.Peek()) != 0 || st.Query.Peek() != "" {
		t.Fatalf("锁定后仍有残留: items=%d quicklook=%v draft=%q selected=%v query=%q", len(st.Items.Peek()),
			st.QuickLookOpen.Peek(), st.QuickLookDraftContent.Peek(), st.SelectedIDs.Peek(), st.Query.Peek())
	}
	for _, text := range tt.Texts() {
		if strings.Contains(text, "8842") || strings.Contains(text, "银行备忘") {
			t.Fatalf("界面残留明文: %q", text)
		}
	}
}

/**
 * TestEncryptedItemsBlockPlaintextExports 验证加密条目隐藏并拦截会写出明文的动作，粘贴保留，锁定条目不可粘贴。
 */
func TestEncryptedItemsBlockPlaintextExports(t *testing.T) {
	leaks, pastes := 0, 0
	leak := func(domain.ClipItem) { leaks++ }
	st, tt := newBatch3Panel(t, Actions{
		OnPaste: func(domain.ClipItem, bool) { pastes++ }, OnTriggerAnnotate: leak, OnTriggerPinToScreen: leak, OnTriggerOCR: leak,
		OnAddToQueue: func([]domain.ClipItem) { leaks++ },
	}, vaultItem(501, domain.ContentTypeText, "银行备忘", "保险箱密码 8842"), vaultItem(502, domain.ContentTypeImage, "", ""), vaultItem(503, domain.ContentTypeText, "", ""))

	if !tt.HasText(locales.PanelItemLocked()) {
		t.Fatalf("无明文的加密条目应显示锁定文案: %v", tt.Texts())
	}
	for _, label := range []string{"标注", "贴图", "提字"} {
		if tt.HasExactText(label) {
			t.Fatalf("加密图片不应显示「%s」", label)
		}
	}

	// 底栏常驻「文本工坊」提示，以打开速览前后的数量差判断速览内是否多出入口。
	countWorkshop := func() (n int) {
		for _, text := range tt.Texts() {
			if text == "文本工坊" {
				n++
			}
		}
		return n
	}
	footerWorkshop := countWorkshop()
	st.OpenQuickLook(st.Items.Peek()[0])
	tt.Frame()
	for _, label := range []string{"贴到桌面", "加入队列"} {
		if _, ok := tt.Find(label); ok {
			t.Fatalf("加密条目速览不应提供「%s」", label)
		}
	}
	if got := countWorkshop(); got != footerWorkshop {
		t.Fatalf("加密条目速览不应提供「文本工坊」")
	}
	if _, ok := tt.Find("编辑内容"); !ok {
		t.Fatalf("已解密条目应保留编辑入口")
	}
	st.CloseQuickLook()
	tt.Frame()

	blocked := map[string]func(){
		"队列快捷键": func() { tt.Key(mygoui.Cmd|mygoui.Shift, mygoui.KeyC) },
		"工坊快捷键": func() { tt.Key(mygoui.Cmd, mygoui.KeyT) },
		"标注":    func() { st.AnnotateItem(st.Items.Peek()[1]) },
		"贴图":    func() { st.PinItemToScreen(st.Items.Peek()[1]) },
		"提字":    func() { st.RecognizeItemText(st.Items.Peek()[1]) },
		"批量入队": func() {
			st.HandleCardSelect(0, false, false)
			st.HandleCardSelect(1, true, false)
			st.EnqueueSelectedItems()
			st.ClearMultiSelect()
		},
	}
	for name, run := range blocked {
		st.ClearToast()
		run()
		tt.Frame()
		if leaks != 0 || st.ToastMessage.Peek() != locales.PanelPrivateActionBlocked() {
			t.Fatalf("%s 应被拦截: leaks=%d toast=%q", name, leaks, st.ToastMessage.Peek())
		}
	}

	st.PasteAtIndex(0, false)
	if pastes != 1 {
		t.Fatalf("已解密条目应可粘贴，实际=%d", pastes)
	}
	st.PasteAtIndex(2, false)
	if pastes != 1 {
		t.Fatalf("锁定条目不应触发粘贴")
	}
}

/**
 * TestEncryptedThumbnailDropsLateDecode 验证加密缩略图经回调在内存解码，锁定之后才返回的解码结果不会写回缓存。
 */
func TestEncryptedThumbnailDropsLateDecode(t *testing.T) {
	data := encodeTestPNG(t)
	entered := make(chan string, 8)
	release := make(chan struct{})
	st, tt := newBatch3Panel(t, Actions{OnLoadEncryptedMedia: func(_ domain.ClipItem, role string) ([]byte, error) {
		entered <- role
		<-release
		return data, nil
	}})
	st.SetPinboardUnlocked(testVaultID, true)
	img := vaultItem(601, domain.ContentTypeImage, "护照扫描件", "")
	img.MediaThumbPath = "/nonexistent/should-not-be-read.enc"
	st.SetItems([]domain.ClipItem{img}, 1)
	tt.Frame()
	if role := <-entered; role != "thumb" {
		t.Fatalf("卡片应请求缩略图，实际 role=%s", role)
	}
	key := secureThumbKey{601, encryptedRoleThumb, cardThumbnailMaxSide}
	cached := func() *mygoui.Bitmap {
		bmp, _ := st.secureThumbs.begin(testVaultID, key)
		return bmp
	}

	st.SetPinboardUnlocked(testVaultID, false)
	tt.Frame()
	close(release)
	for range 30 {
		time.Sleep(2 * time.Millisecond)
		tt.Frame()
	}
	if cached() != nil {
		t.Fatalf("锁定后完成的解码不得写回缓存")
	}
	if !tt.HasText(locales.PanelItemLocked()) || tt.HasText("护照扫描件") {
		t.Fatalf("全部历史中的该条目应切为锁定占位: %v", tt.Texts())
	}

	st.SetPinboardUnlocked(testVaultID, true)
	st.SetItems([]domain.ClipItem{img}, 1)
	tt.Frame()
	waitFor(t, tt, "重新解锁后加载缩略图", func() bool { return cached() != nil })
	st.SetPinboardUnlocked(testVaultID, false)
	if cached() != nil {
		t.Fatalf("锁定时应清空已有位图")
	}
}

/**
 * TestSecureThumbCacheRejectsStaleEpoch 验证锁定发生在解码完成与写回之间时，旧纪元的写入被拒绝且不影响其他分组。
 */
func TestSecureThumbCacheRejectsStaleEpoch(t *testing.T) {
	cache := newSecureThumbCache()
	bmp := mygoui.NewBitmap(makeSampleNRGBA(2, 2, color.NRGBA{A: 255}))
	key, other := secureThumbKey{1, encryptedRoleThumb, 64}, secureThumbKey{2, encryptedRoleThumb, 64}
	_, epoch := cache.begin(testVaultID, key)
	_, otherEpoch := cache.begin(9, other)
	if !cache.put(9, otherEpoch, other, bmp) {
		t.Fatalf("有效纪元应可写入")
	}
	cache.purge(testVaultID)
	if cache.put(testVaultID, epoch, key, bmp) || cache.current(testVaultID, epoch) {
		t.Fatalf("锁定前启动的解码不得写回")
	}
	if got, _ := cache.begin(testVaultID, key); got != nil {
		t.Fatalf("缓存残留位图")
	}
	if got, _ := cache.begin(9, other); got != bmp {
		t.Fatalf("其他分组的缓存不应受影响")
	}
}

/**
 * TestImageViewerEncryptedReadOnlyAndClear 验证看图窗可看加密原图、只读，并能在锁定时清空与关闭。
 */
func TestImageViewerEncryptedReadOnlyAndClear(t *testing.T) {
	data := encodeTestPNG(t)
	closed, saved := 0, 0
	img := vaultItem(701, domain.ContentTypeImage, "", "")
	viewer := NewImageViewerState([]domain.ClipItem{img}, 0, nil, ImageViewerActions{
		OnClose:         func() { closed++ },
		OnSaveTransform: func(domain.ClipItem, ImageTransformState, bool) { saved++ },
		OnLoadEncryptedMedia: func(it domain.ClipItem, role string) ([]byte, error) {
			if it.ID != 701 || role != "original" {
				t.Errorf("加载参数不符: id=%d role=%s", it.ID, role)
			}
			return data, nil
		},
	})
	tt := mygoui.NewTester(ImageViewerView(viewer), 760, 560)
	defer tt.Close()
	tt.Frame()
	waitFor(t, tt, "加载加密原图", func() bool { return viewer.DisplayBitmap.Peek() != nil })
	if w, h := viewer.DisplayBitmap.Peek().Size(); w != 24 || h != 16 {
		t.Fatalf("原图尺寸不符: %d×%d", w, h)
	}
	viewer.RotateCW()
	tt.Frame()
	for _, label := range []string{"二次标注", "贴图", "提字", "覆盖保存", "另存新卡"} {
		if _, ok := tt.Find(label); ok {
			t.Fatalf("加密图片不应提供「%s」", label)
		}
	}
	viewer.SaveTransform(true)
	if saved != 0 || viewer.ToastMessage.Peek() != locales.PanelPrivateActionBlocked() {
		t.Fatalf("加密图片不得保存变换")
	}

	viewer.ClearEncrypted(99)
	if len(viewer.Items.Peek()) != 1 || closed != 0 {
		t.Fatalf("锁定其他分组不应影响当前图片")
	}
	viewer.ClearEncrypted(testVaultID)
	tt.Frame()
	if len(viewer.Items.Peek()) != 0 || viewer.SourceImage.Peek() != nil || viewer.DisplayBitmap.Peek() != nil || closed != 1 {
		t.Fatalf("锁定后应清空像素并关闭窗口: items=%d closed=%d", len(viewer.Items.Peek()), closed)
	}
	assertStrictReactiveIntegrity(t, tt)
}

/**
 * TestSafeBlurManualAutoCombination 验证手动值与自动值四种组合，以及两者互不覆盖。
 */
func TestSafeBlurManualAutoCombination(t *testing.T) {
	st, tt := newBatch3Panel(t, Actions{})
	for _, manual := range []bool{false, true} {
		for _, auto := range []bool{false, true} {
			st.UpdateSettings(func(c *domain.AppSettings) { c.SafeBlurEnabled = manual })
			st.SetAutoSafeBlur(auto, []string{"zoom.us"})
			tt.Frame()
			if got := st.SafeBlurEnabled.Peek(); got != (manual || auto) {
				t.Fatalf("manual=%v auto=%v 生效值=%v", manual, auto, got)
			}
			if st.Settings.Peek().SafeBlurEnabled != manual {
				t.Fatalf("自动模糊不得改写手动设置")
			}
			if hidden := !tt.HasExactText("OCR 队列防抖 Hook"); hidden != (manual || auto) {
				t.Fatalf("manual=%v auto=%v 卡片遮挡状态=%v", manual, auto, hidden)
			}
			// 无关设置变更与外部同步都不能冲掉自动值。
			st.UpdateSettings(func(c *domain.AppSettings) { c.VaultAutoLockSeconds = 900 })
			st.SyncFromSettings(st.Settings.Peek())
			if got := st.SafeBlurEnabled.Peek(); got != (manual || auto) {
				t.Fatalf("设置同步后生效值被覆盖: manual=%v auto=%v got=%v", manual, auto, got)
			}
		}
	}

	// 此刻手动与自动都开启，关闭手动值后仍保持模糊并说明原因。
	st.ToggleSafeBlur()
	if st.Settings.Peek().SafeBlurEnabled || !st.SafeBlurEnabled.Peek() || st.ToastMessage.Peek() != "会议或录屏期间保持自动模糊" {
		t.Fatalf("自动生效期间关闭手动值异常: manual=%v effective=%v toast=%q",
			st.Settings.Peek().SafeBlurEnabled, st.SafeBlurEnabled.Peek(), st.ToastMessage.Peek())
	}
	if st.Batch3.ActiveMeetingProcess.Peek() != "zoom.us" {
		t.Fatalf("设置页应同步命中应用")
	}
	st.SetAutoSafeBlur(false, nil)
	if st.SafeBlurEnabled.Peek() || st.Batch3.ActiveMeetingProcess.Peek() != "" {
		t.Fatalf("会议结束后应解除模糊")
	}
}

/**
 * TestSettingsBatch3SyncAndUnavailableModel 验证偏好快照同步到设置页、0 秒档位文案与模型源未配置的提示。
 */
func TestSettingsBatch3SyncAndUnavailableModel(t *testing.T) {
	st, tt := newBatch3Panel(t, Actions{})
	cfg := st.Settings.Peek().Clone()
	cfg.ScreenShareAutoBlur = true
	cfg.ScreenShareProcessList = []string{"自建会议客户端"}
	cfg.VaultAutoLockSeconds = 900
	cfg.OCREngine = domain.OCREngine(OCREngineChoiceONNX)
	st.SyncFromSettings(cfg)
	if !st.Batch3.ScreenShareAutoBlur.Peek() || !slices.Equal(st.Batch3.MeetingProcessList.Peek(), cfg.ScreenShareProcessList) ||
		st.Batch3.VaultAutoLockSeconds.Peek() != 900 || st.VaultModal.AutoLockSeconds.Peek() != 900 || st.Batch3.SelectedOCREngine.Peek() != OCREngineChoiceONNX {
		t.Fatalf("批次 3 设置信号未同步")
	}
	if !slices.Equal(DefaultMeetingProcessList(), domain.DefaultScreenShareProcessList()) {
		t.Fatalf("默认会议名单应与 domain 一致")
	}

	st.OpenSettings(SettingsTabPrivacy)
	tt.Frame()
	tt.Scroll(mygoui.Point{X: 560, Y: 400}, 0, 4000)
	mustClick(t, tt, "隐藏面板即锁")
	if got := st.Settings.Peek().VaultAutoLockSeconds; got != 0 {
		t.Fatalf("隐藏面板即锁应保存 0 秒，实际=%d", got)
	}

	st.Batch3.SetOCRModelProgress(OCRModelUnavailable, 0, "")
	st.SettingsTab.Set(SettingsTabCapture)
	tt.Frame()
	if !tt.HasText("模型发布源尚未配置，当前使用系统 Apple Vision") {
		t.Fatalf("应说明模型源未配置: %v", tt.Texts())
	}
	if _, ok := tt.Find("下载增强模型"); ok {
		t.Fatalf("模型源未配置时不应显示下载按钮")
	}
}

/**
 * TestPinboardEditorInPanelEncryptedAndSystemRules 验证多值条件往返、系统分组无删除入口，
 * 以及私密分组的删除文案与类型锁定。
 */
func TestPinboardEditorInPanelEncryptedAndSystemRules(t *testing.T) {
	var saved []PinboardEditorDraft
	var removed []int64
	st, tt := newBatch3Panel(t, Actions{PinboardEditor: PinboardEditorActions{
		OnSave:            func(d PinboardEditorDraft) { saved = append(saved, d) },
		OnDeleteWithItems: func(id int64) { removed = append(removed, id) },
	}})

	st.PinboardEditor.OpenSpec(PinboardEditorSpec{PinboardID: 2, Name: "代码与色值", Mode: PinboardModeSmart, IsSystem: true,
		Conditions: []PinboardRuleCondition{{Field: SmartRuleFieldContentType, Operator: SmartRuleOpEquals, Value: JoinRuleValues([]string{"code", "color"})}}})
	tt.Frame()
	if _, ok := tt.Find("删除分组"); ok {
		t.Fatalf("内置系统分组不应显示删除入口")
	}
	mustClick(t, tt, "自动归类")
	if !st.PinboardEditor.AutoApplyEnabled.Peek() {
		t.Fatalf("自动归类复选框应可切换")
	}
	mustClick(t, tt, "保存分组")
	if len(saved) != 1 || !slices.Equal(SplitRuleValues(saved[0].Conditions[0].Value), []string{"code", "color"}) {
		t.Fatalf("多值条件未能往返: %+v", saved)
	}
	if got := SplitRuleValues(" code，color , , link "); !slices.Equal(got, []string{"code", "color", "link"}) {
		t.Fatalf("中英文逗号拆分不符: %v", got)
	}

	st.PinboardEditor.OpenSpec(PinboardEditorSpec{PinboardID: testVaultID, Name: "私密加密", Mode: PinboardModeEncrypted})
	tt.Frame()
	if _, ok := tt.Find("手动分组"); ok {
		t.Fatalf("已有私密分组不应显示类型切换")
	}
	st.PinboardEditor.SetMode(PinboardModeManual)
	if st.PinboardEditor.Mode.Peek() != PinboardModeEncrypted {
		t.Fatalf("已有私密分组不得切换类型")
	}
	mustClick(t, tt, "删除分组")
	if !tt.HasText("密钥随分组销毁") || !tt.HasText("先解密组内记录") || tt.HasText("回收站") {
		t.Fatalf("私密分组删除文案不符: %v", tt.Texts())
	}
	tt.Key(0, mygoui.KeyEscape)
	tt.Frame()
	if st.PinboardEditor.Confirm.Open.Peek() || !st.PinboardEditor.Open.Peek() {
		t.Fatalf("Esc 应只关闭删除确认")
	}
	mustClick(t, tt, "删除分组")
	mustClick(t, tt, "连同记录删除")
	if !slices.Equal(removed, []int64{testVaultID}) || st.PinboardEditor.Open.Peek() {
		t.Fatalf("删除回调不符: %v", removed)
	}
}

/**
 * TestTrashShowsLockedCopyForEncrypted 验证回收站中的加密条目不显示明文，恢复照常。
 */
func TestTrashShowsLockedCopyForEncrypted(t *testing.T) {
	var restored []int64
	st, tt := newBatch3Panel(t, Actions{})
	st.TrashState.Actions.OnRestore = func(it domain.ClipItem) { restored = append(restored, it.ID) }
	deletedAt := st.Now.Peek().Add(-time.Hour)
	item := vaultItem(801, domain.ContentTypeText, "银行备忘", "保险箱密码 8842")
	item.DeletedAt = &deletedAt
	st.TrashState.SetItems([]domain.ClipItem{item})
	st.OpenTrashView()
	tt.Frame()
	if !tt.HasText(locales.PanelItemLocked()) || tt.HasText("银行备忘") || tt.HasText("8842") {
		t.Fatalf("回收站不得显示加密条目明文: %v", tt.Texts())
	}
	st.TrashState.RestoreItem(item)
	if !slices.Equal(restored, []int64{801}) || strings.Contains(st.ToastMessage.Peek(), "银行备忘") {
		t.Fatalf("恢复异常: restored=%v toast=%q", restored, st.ToastMessage.Peek())
	}
}

/**
 * TestBatch3ControlsContrastAcrossThemes 验证新控件用到的前景与底色组合在四套主题下均达到 AA 对比度。
 * 半透明底色先叠到所在层级，再计算对比度。
 */
func TestBatch3ControlsContrastAcrossThemes(t *testing.T) {
	for _, th := range theme.AllThemes() {
		capsule := th.CapsuleGlass.Over(th.Background)
		panel := th.PanelGlass.Over(th.Background)
		cardBase := th.CardDefault.Over(panel)
		dialog := th.PanelGlass.WithAlpha(0.96).Over(th.Background)
		pairs := []struct {
			name   string
			fg, bg theme.RGBA
		}{
			{"分组标签", th.TextSecondary, capsule},
			{"激活分组标签", th.AccentText, capsule},
			{"拖拽落点标签", th.AccentText, th.FocusedCardBg.Over(capsule)},
			{"锁定占位标题", th.TextPrimary, panel},
			{"锁定占位说明", th.TextSecondary, panel},
			{"解锁按钮", th.AccentText, th.FocusedCardBg.Over(panel)},
			{"锁定卡片占位", th.TextSecondary, th.InsetBg.Over(cardBase)},
			{"口令占位文案", th.TextSecondary, th.InsetBg.Over(dialog)},
			{"口令输入文字", th.TextPrimary, th.InsetBg.Over(dialog)},
			{"修改口令占位文案", th.TextSecondary, th.CardDefault.Over(th.InsetBg.Over(dialog))},
			{"复选框勾选", th.AccentSwatchText, th.AccentSwatch},
			{"危险按钮", th.StatusDanger, th.DiffDelBg.Over(dialog)},
		}
		for _, p := range pairs {
			if ratio := theme.ContrastRatio(p.fg, p.bg); ratio < theme.MinContrastAA {
				t.Errorf("主题 %s「%s」对比度 %.2f 低于 %.1f", th.ID, p.name, ratio, theme.MinContrastAA)
			}
		}
	}
}

/**
 * TestBatch3OverlaysRenderAcrossThemesAndLayouts 在四套主题与三种布局下渲染新浮层，确认卡片完整落在窗口内。
 */
func TestBatch3OverlaysRenderAcrossThemesAndLayouts(t *testing.T) {
	st, tt := newBatch3Panel(t, Actions{})
	for _, edge := range []window.DockEdge{window.DockCenter, window.DockBottom, window.DockRight} {
		st.SetDockEdge(edge)
		for _, dark := range []bool{false, true} {
			for _, pack := range []domain.ThemePack{domain.ThemePackAmber, domain.ThemePackCool} {
				st.ApplyThemePreset(pack, dark)
				st.VaultModal.OpenMode(VaultModalUnlock, "私密加密")
				tt.Frame()
				r, ok := tt.Find("解锁口令输入")
				if !ok || r.W < 120 || r.X < 0 || r.X+r.W > 944 {
					t.Fatalf("布局 %v 下口令框异常: %v", edge, r)
				}
				st.VaultModal.Dismiss()
				tt.Frame()
			}
		}
	}
}
