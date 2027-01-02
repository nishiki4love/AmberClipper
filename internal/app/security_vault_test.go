/**
 * @file internal/app/security_vault_test.go
 * @description 批次 3（智能分组、私密分组、会议录屏保护与可选 OCR 引擎）应用级端到端集成测试。
 * 全部用例使用真实 SQLite 资料库、FakeBridge 与无头窗口替身，并在测试协程里消费 UI 队列，
 * 因此 -race 可以发现后台线程误写界面状态的问题。
 */
package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/egoist/mygo"
	mygoui "github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/ocr"
	"github.com/nishiki4love/AmberClipper/internal/smartrule"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/internal/vault"
	"github.com/nishiki4love/AmberClipper/internal/window"
	"github.com/nishiki4love/AmberClipper/modules/macbridge"
	"github.com/nishiki4love/AmberClipper/modules/maccapture"
	"github.com/nishiki4love/AmberClipper/modules/macvision"
)

const batch3Wait = 10 * time.Second

/**
 * batch3Env 汇总一次端到端用例需要的应用实例与各系统替身。
 */
type batch3Env struct {
	t        *testing.T
	app      *amberApp
	uiq      *testUIQueue
	overlays *fakeOverlayFactory
	bridge   *macbridge.FakeBridge
	vision   *macvision.FakeRecognizer
	dataDir  string
}

/**
 * newBatch3Env 构造应用。UI 队列容量放大，避免退出时后台任务因无人消费而阻塞。
 */
func newBatch3Env(t *testing.T, mutate func(*amberAppOptions)) *batch3Env {
	t.Helper()
	uiq := &testUIQueue{ch: make(chan func(), 4096)}
	env := &batch3Env{
		t:        t,
		uiq:      uiq,
		overlays: &fakeOverlayFactory{dispatch: uiq.Dispatch},
		bridge:   macbridge.NewFakeBridge(),
		vision:   macvision.NewFakeRecognizer(),
		dataDir:  t.TempDir(),
	}
	env.bridge.SetAccessibility(true)
	opts := amberAppOptions{
		DataDir:              env.dataDir,
		Bridge:               env.bridge,
		Capturer:             maccapture.NewFakeCapturer(),
		Recognizer:           env.vision,
		OverlayWindowFactory: env.overlays.Factory(),
		WindowFactory:        env.overlays.Factory(),
		PinWindowFactory:     (&fakePinFactory{dispatch: uiq.Dispatch}).Factory(),
		ScreenProvider:       fallbackTestScreenProvider{},
		UIDispatch:           uiq.Dispatch,
		DisablePasteDelay:    true,
		SetOpenAtLogin:       func(bool) error { return nil },
		VaultKDF:             vault.KDFParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 2},
		TrayFactory:          func(mygo.TrayOptions) (window.NativeTray, error) { return &fakeBatch3Tray{visible: true}, nil },
		ShortcutBackend:      noopShortcutBackend{},
		SystemAppearance:     lightAppearance{},
		// 用例通过 poll 主动采集，后台轮询只会让结果取决于调度。
		PollInterval: time.Hour,
	}
	if mutate != nil {
		mutate(&opts)
	}
	app, err := newAmberApp(opts)
	if err != nil {
		t.Fatalf("newAmberApp 失败: %v", err)
	}
	env.app = app
	t.Cleanup(app.Close)
	uiq.Drain()
	return env
}

/**
 * startWindows 执行应用真实的启动流程，只有托盘、全局快捷键与窗口工厂是替身。
 */
func (e *batch3Env) startWindows() {
	e.t.Helper()
	e.app.startRuntime()
	e.app.panelCtrl.Show()
	e.uiq.Drain()
}

/**
 * lightAppearance 固定为浅色外观的系统主题替身。
 */
type lightAppearance struct{}

func (lightAppearance) IsDark() bool            { return false }
func (lightAppearance) OnUpdated(func()) func() { return func() {} }

/**
 * noopShortcutBackend 接受全部快捷键注册而不触碰系统。
 */
type noopShortcutBackend struct{}

func (noopShortcutBackend) RegisterWith(string, mygo.GlobalShortcutOptions, func()) error { return nil }
func (noopShortcutBackend) Unregister(string)                                             {}
func (noopShortcutBackend) UnregisterAll()                                                {}
func (noopShortcutBackend) IsRegistered(string) bool                                      { return true }

func (e *batch3Env) wait(desc string, cond func() bool) {
	e.t.Helper()
	e.uiq.WaitUntil(e.t, batch3Wait, desc, cond)
}

/**
 * waitToast 等待提示横幅包含全部指定片段。
 */
func (e *batch3Env) waitToast(parts ...string) {
	e.t.Helper()
	deadline := time.Now().Add(batch3Wait)
	for {
		e.uiq.Drain()
		msg := e.app.state.ToastMessage.Peek()
		if !slices.ContainsFunc(parts, func(p string) bool { return !strings.Contains(msg, p) }) {
			e.app.state.ClearToast()
			return
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("等待提示超时: 期望包含 %q，最后一条提示=%q", parts, msg)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func (e *batch3Env) poll() {
	e.t.Helper()
	if _, err := e.app.monitor.PollOnce(e.app.ctx); err != nil {
		e.t.Fatalf("PollOnce 失败: %v", err)
	}
	e.uiq.Drain()
}

func (e *batch3Env) copyText(text, bundleID, appName string) {
	e.t.Helper()
	e.bridge.SimulateTextCopy(text, "", bundleID, appName)
	e.poll()
}

/**
 * rows 绕过界面直接读取全部未删除条目，包含密文行。
 */
func (e *batch3Env) rows() []domain.ClipItem {
	e.t.Helper()
	res, err := e.app.store.Clips().Search(e.app.ctx, domain.SearchQuery{Limit: 500})
	if err != nil {
		e.t.Fatalf("读取全部条目失败: %v", err)
	}
	return res.Items
}

func (e *batch3Env) row(id int64) domain.ClipItem {
	e.t.Helper()
	it, err := e.app.store.Clips().GetByID(e.app.ctx, id)
	if err != nil {
		e.t.Fatalf("读取条目 %d 失败: %v", id, err)
	}
	return *it
}

func (e *batch3Env) rowByText(text string) domain.ClipItem {
	e.t.Helper()
	rows := e.rows()
	idx := slices.IndexFunc(rows, func(it domain.ClipItem) bool { return it.ContentText == text })
	if idx < 0 {
		e.t.Fatalf("未找到内容为 %q 的条目", text)
	}
	return rows[idx]
}

func (e *batch3Env) board(name string) domain.Pinboard {
	e.t.Helper()
	boards, err := e.app.store.Clips().ListPinboards(e.app.ctx)
	if err != nil {
		e.t.Fatalf("读取分组失败: %v", err)
	}
	idx := slices.IndexFunc(boards, func(b domain.Pinboard) bool { return b.Name == name })
	if idx < 0 {
		return domain.Pinboard{}
	}
	return boards[idx]
}

/**
 * createPrivate 走完界面流程新建私密分组，返回分组与一次性恢复密钥。
 */
func (e *batch3Env) createPrivate(name, passphrase string) (domain.Pinboard, string) {
	e.t.Helper()
	st := e.app.state
	st.PinboardEditor.OpenSpec(amberui.PinboardEditorSpec{Name: name, Mode: amberui.PinboardModeEncrypted})
	st.PinboardEditor.Save()
	if !st.VaultModal.Open.Peek() || st.VaultModal.Mode.Peek() != amberui.VaultModalSetup {
		e.t.Fatalf("新建私密分组应先进入口令设置页")
	}
	if got := e.board(name); got.ID != 0 {
		e.t.Fatalf("口令提交前不应创建分组，实际 id=%d", got.ID)
	}
	st.VaultModal.PassphraseDraft.Set(passphrase)
	st.VaultModal.ConfirmPassphraseDraft.Set(passphrase)
	st.VaultModal.SubmitSetup()
	e.wait("展示「"+name+"」的恢复密钥", func() bool {
		return st.VaultModal.RecoveryKeyDisplay.Peek() != "" && st.VaultModal.VaultName.Peek() == name
	})
	key := st.VaultModal.RecoveryKeyDisplay.Peek()
	st.VaultModal.RecoveryKeyAck.Set(true)
	st.VaultModal.ConfirmRecoveryKeySaved()
	e.uiq.Drain()
	board := e.board(name)
	if !board.IsEncrypted || !e.app.vaultSvc.IsUnlocked(board.ID) {
		e.t.Fatalf("新建完成后分组应为已解锁的私密分组，实际=%+v", board)
	}
	return board, key
}

/**
 * unlock 在已经打开的解锁窗里提交口令。
 */
func (e *batch3Env) unlock(passphrase string) {
	e.t.Helper()
	m := e.app.state.VaultModal
	if !m.Open.Peek() || m.Mode.Peek() != amberui.VaultModalUnlock {
		e.t.Fatalf("解锁窗未打开")
	}
	m.PassphraseDraft.Set(passphrase)
	m.SubmitUnlock()
}

/**
 * sessionKey 取得解锁会话里数据密钥的底层字节切片。测试持有同一块内存，锁定后即可确认它被原地清零。
 */
func (e *batch3Env) sessionKey(boardID int64) []byte {
	e.t.Helper()
	field := reflect.ValueOf(e.app.vaultSvc).Elem().FieldByName("sessions")
	sess := field.MapIndex(reflect.ValueOf(boardID))
	if !sess.IsValid() {
		e.t.Fatalf("分组 %d 没有解锁会话", boardID)
	}
	dek := sess.Elem().FieldByName("dek")
	key := unsafe.Slice((*byte)(dek.UnsafePointer()), dek.Len())
	if len(key) != 32 || !slices.ContainsFunc(key, func(b byte) bool { return b != 0 }) {
		e.t.Fatalf("解锁状态下的数据密钥应为 32 字节非零值，长度=%d", len(key))
	}
	return key
}

func assertZeroed(t *testing.T, key []byte, when string) {
	t.Helper()
	if slices.ContainsFunc(key, func(b byte) bool { return b != 0 }) {
		t.Fatalf("%s后数据密钥未全部清零", when)
	}
}

/**
 * filesContaining 扫描整个数据目录，返回仍含有指定字节序列的文件。
 */
func (e *batch3Env) filesContaining(needles ...[]byte) []string {
	e.t.Helper()
	var hits []string
	files := 0
	err := filepath.WalkDir(e.dataDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files++
		for i, needle := range needles {
			if bytes.Contains(raw, needle) {
				hits = append(hits, fmt.Sprintf("%s (#%d)", strings.TrimPrefix(path, e.dataDir), i))
			}
		}
		return nil
	})
	if err != nil || files == 0 {
		e.t.Fatalf("扫描数据目录失败: files=%d err=%v", files, err)
	}
	return hits
}

func intPtr(n int) *int { return &n }

// ---------- 1. 智能分组 ----------

/**
 * TestBatch3RuleMappingIsLossless 验证编辑器条件行与结构化规则双向转换后命中语义不变。
 * 可直接表达的条件要求字段完全一致，取反的单边字符数用全部边界样本对比命中结果。
 */
func TestBatch3RuleMappingIsLossless(t *testing.T) {
	cases := []struct {
		name  string
		cond  domain.SmartRuleCondition
		exact bool
	}{
		{"类型多值取反", domain.SmartRuleCondition{Field: domain.RuleFieldContentType, Operator: domain.RuleOpIn, Values: []string{"link", "code"}, Negate: true}, true},
		{"应用单值", domain.SmartRuleCondition{Field: domain.RuleFieldSourceApp, Operator: domain.RuleOpEq, Value: "com.apple.Notes"}, true},
		{"应用名含逗号与引号", domain.SmartRuleCondition{Field: domain.RuleFieldSourceApp, Operator: domain.RuleOpIn, Values: []string{`Foo, Inc`, `A "B" C`, "备忘录"}}, true},
		{"应用包含含逗号取反", domain.SmartRuleCondition{Field: domain.RuleFieldSourceApp, Operator: domain.RuleOpContains, Value: "Foo, Inc", Negate: true}, true},
		{"域名多值", domain.SmartRuleCondition{Field: domain.RuleFieldDomain, Operator: domain.RuleOpIn, Values: []string{"github.com", "go.dev"}}, true},
		{"正则含逗号与首尾空格", domain.SmartRuleCondition{Field: domain.RuleFieldRegex, Operator: domain.RuleOpMatches, Value: ` INV-\d{2,6}, `, Negate: true}, true},
		{"字符数范围取反", domain.SmartRuleCondition{Field: domain.RuleFieldCharCount, Operator: domain.RuleOpBetween, Min: intPtr(3), Max: intPtr(7), Negate: true}, true},
		{"字符数下限", domain.SmartRuleCondition{Field: domain.RuleFieldCharCount, Operator: domain.RuleOpGTE, Min: intPtr(5)}, true},
		{"字符数下限取反", domain.SmartRuleCondition{Field: domain.RuleFieldCharCount, Operator: domain.RuleOpGTE, Min: intPtr(5), Negate: true}, false},
		{"字符数上限取反", domain.SmartRuleCondition{Field: domain.RuleFieldCharCount, Operator: domain.RuleOpLTE, Max: intPtr(5), Negate: true}, false},
		{"永不命中", domain.SmartRuleCondition{Field: domain.RuleFieldCharCount, Operator: domain.RuleOpGTE, Min: intPtr(0), Negate: true}, false},
		{"上限为最大整数", domain.SmartRuleCondition{Field: domain.RuleFieldCharCount, Operator: domain.RuleOpLTE, Max: intPtr(math.MaxInt), Negate: true}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			original := domain.SmartRuleGroup{Version: 1, Match: domain.RuleMatchAny, Conditions: []domain.SmartRuleCondition{tc.cond}}
			raw, err := smartrule.MarshalRule(original)
			if err != nil {
				t.Fatalf("测试规则本身不合法: %v", err)
			}
			spec, err := editorSpecForPinboard(domain.Pinboard{ID: 1, Name: "往返", SmartRuleJSON: raw, AutoApplyEnabled: true})
			if err != nil {
				t.Fatalf("规则无法载入编辑器: %v", err)
			}
			// 经过真实编辑器状态再取出草稿，确认界面校验也接受这些取值。
			editor := amberui.NewPinboardEditorState(nil, amberui.PinboardEditorActions{})
			editor.OpenSpec(spec)
			if msg := editor.Validate(); msg != "" {
				t.Fatalf("编辑器拒绝了已有规则: %s（条件=%+v）", msg, spec.Conditions)
			}
			back, err := ruleFromDraft(editor.Draft())
			if err != nil {
				t.Fatalf("草稿无法还原为规则: %v", err)
			}
			if back.Match != domain.RuleMatchAny {
				t.Fatalf("组合方式丢失: %q", back.Match)
			}
			if tc.exact {
				if !reflect.DeepEqual(back.Conditions, original.Conditions) {
					t.Fatalf("条件不一致\n原始=%+v\n往返=%+v", original.Conditions[0], back.Conditions[0])
				}
				return
			}
			want, err := smartrule.CompileRule(original)
			if err != nil {
				t.Fatal(err)
			}
			got, err := smartrule.CompileRule(back)
			if err != nil {
				t.Fatal(err)
			}
			for n := range 12 {
				it := domain.ClipItem{ContentType: domain.ContentTypeText, ContentText: strings.Repeat("字", n), CharCount: n}
				if want.Match(it) != got.Match(it) {
					t.Fatalf("字符数 %d 的命中结果不一致: 原始=%v 往返=%v", n, want.Match(it), got.Match(it))
				}
			}
		})
	}

	if _, err := editorSpecForPinboard(domain.Pinboard{ID: 1, SmartRuleJSON: `{"version":1,"match":"all","conditions":[{"field":"future"}]}`}); err == nil {
		t.Fatal("编辑器无法表达的规则应拒绝打开，避免保存时丢失")
	}
}

/**
 * TestBatch3SmartPinboardPreviewBackfillAndCapture 验证预览、新建回溯、新内容自动归类、规则修改即时生效与系统分组限制。
 */
func TestBatch3SmartPinboardPreviewBackfillAndCapture(t *testing.T) {
	env := newBatch3Env(t, nil)
	app, st := env.app, env.app.state
	for _, text := range []string{
		"https://github.com/egoist/mygo", "https://docs.github.com/zh/actions", "https://go.dev/doc", "普通文字",
	} {
		env.copyText(text, "com.apple.Safari", "Safari")
	}
	// 已在其他分组中的历史不应被回溯搬走。
	manual := domain.Pinboard{Name: "已整理"}
	if err := app.store.Clips().CreatePinboard(app.ctx, &manual); err != nil {
		t.Fatal(err)
	}
	app.reloadAllData()
	// 内置「网页书签」会收走全部链接，先把其中一条移出，构造未归组的历史。
	loose := env.rowByText("https://github.com/egoist/mygo")
	if loose.PinboardID == nil {
		t.Fatal("测试前提不成立，链接应先被内置分组收走")
	}
	st.AssignItemsToPinboard([]domain.ClipItem{loose}, 0)
	env.waitToast("已移出分组")
	kept := env.rowByText("https://docs.github.com/zh/actions")
	st.AssignItemsToPinboard([]domain.ClipItem{kept}, manual.ID)
	env.waitToast("已归入「已整理」")

	// 1. 连续修改条件，只有最后一次的结果可以写回界面。
	st.PinboardEditor.OpenSpec(amberui.PinboardEditorSpec{
		Name: "代码托管", Mode: amberui.PinboardModeSmart, AutoApplyEnabled: true,
		Conditions: []amberui.PinboardRuleCondition{{Field: amberui.SmartRuleFieldDomain, Operator: amberui.SmartRuleOpEquals}},
	})
	row := st.PinboardEditor.Conditions.Peek()[0].RowID
	for _, v := range []string{"go.dev", "go.dev, github.com", "github.com"} {
		st.PinboardEditor.UpdateConditionValue(row, v)
	}
	env.wait("预览命中 2 条", func() bool {
		return !st.PinboardEditor.PreviewLoading.Peek() && st.PinboardEditor.PreviewCount.Peek() == 2
	})
	// 条件变得不完整时不得保留旧数字，也不得被迟到结果覆盖。
	st.PinboardEditor.UpdateConditionValue(row, "go.dev")
	st.PinboardEditor.UpdateConditionValue(row, "")
	time.Sleep(3 * rulePreviewDebounce)
	env.uiq.Drain()
	if got := st.PinboardEditor.PreviewCount.Peek(); got != 0 {
		t.Fatalf("条件为空时预览应为 0，实际=%d", got)
	}
	st.PinboardEditor.UpdateConditionValue(row, "github.com")

	// 2. 保存后只回溯未归组的历史。
	st.PinboardEditor.Save()
	env.waitToast("已新建「代码托管」", "归入 1 条历史", "已在其他分组的记录保持原位")
	smart := env.board("代码托管")
	if got := env.rowByText("https://github.com/egoist/mygo").PinboardID; got == nil || *got != smart.ID {
		t.Fatalf("未归组历史应被回溯归入，实际=%v", got)
	}
	if got := env.row(kept.ID).PinboardID; got == nil || *got != manual.ID {
		t.Fatalf("已手动归组的历史不应被搬走，实际=%v", got)
	}

	// 3. 新复制的内容自动归类；不匹配的与敏感凭证保持未归组。
	env.copyText("https://gist.github.com/demo", "com.apple.Safari", "Safari")
	env.copyText("https://example.org/page", "com.apple.Safari", "Safari")
	if got := env.rowByText("https://gist.github.com/demo").PinboardID; got == nil || *got != smart.ID {
		t.Fatalf("新内容应自动归入智能分组，实际=%v", got)
	}
	if got := env.rowByText("https://example.org/page").PinboardID; got == nil || *got == smart.ID {
		t.Fatalf("不匹配的链接应落入内置分组，实际=%v", got)
	}

	// 4. 编辑已有分组：规则完整还原，保存后缓存立即失效。
	app.state.RequestEditPinboard(smart.ID)
	env.wait("打开编辑器即计算当前命中", func() bool {
		return !st.PinboardEditor.PreviewLoading.Peek() && st.PinboardEditor.PreviewCount.Peek() == 3
	})
	conds := st.PinboardEditor.Conditions.Peek()
	if len(conds) != 1 || conds[0].Value != "github.com" || conds[0].Operator != amberui.SmartRuleOpEquals {
		t.Fatalf("编辑器未还原已保存规则: %+v", conds)
	}
	st.PinboardEditor.UpdateConditionValue(conds[0].RowID, "gitlab.com")
	st.PinboardEditor.Save()
	env.waitToast("已保存分组「代码托管」")
	env.copyText("https://github.com/after-edit", "com.apple.Safari", "Safari")
	env.copyText("https://gitlab.com/after-edit", "com.apple.Safari", "Safari")
	inSmart := func(text string) bool {
		got := env.rowByText(text).PinboardID
		return got != nil && *got == smart.ID
	}
	if inSmart("https://github.com/after-edit") || !inSmart("https://gitlab.com/after-edit") {
		t.Fatal("修改规则后监听器仍在使用旧规则")
	}

	// 5. 无效正则绕过界面校验时由 smartrule 拦下，编辑器保持打开。
	app.handlePinboardSave(amberui.PinboardEditorDraft{
		Name: "坏规则", Mode: amberui.PinboardModeSmart, MatchMode: amberui.SmartRuleMatchAll,
		Conditions: []amberui.PinboardRuleCondition{{Field: amberui.SmartRuleFieldRegex, Operator: amberui.SmartRuleOpMatchesRegex, Value: "("}},
	})
	if env.board("坏规则").ID != 0 || st.PinboardEditor.ValidationError.Peek() == "" || !st.PinboardEditor.Open.Peek() {
		t.Fatal("非法规则不应落库，且应在编辑器内提示")
	}
	st.PinboardEditor.Close()

	// 6. 系统分组允许改规则与颜色，不允许改名和删除。
	boards := st.Pinboards.Peek()
	idx := slices.IndexFunc(boards, func(b domain.Pinboard) bool { return b.IsSystem })
	if idx < 0 {
		t.Fatal("资料库应内置系统分组")
	}
	system := boards[idx]
	app.handlePinboardSave(amberui.PinboardEditorDraft{
		PinboardID: system.ID, Name: "改名", AccentKey: "sage", Mode: amberui.PinboardModeSmart, MatchMode: amberui.SmartRuleMatchAll, AutoApplyEnabled: true,
		Conditions: []amberui.PinboardRuleCondition{{Field: amberui.SmartRuleFieldCharCount, Operator: amberui.SmartRuleOpGTE, Value: "500"}},
	})
	env.waitToast("系统分组名称保持不变")
	got := env.board(system.Name)
	if got.ID != system.ID || got.ColorToken != "sage" || got.SmartRuleJSON == "" || !got.IsSystem {
		t.Fatalf("系统分组的规则与颜色应已更新: %+v", got)
	}
	app.deletePinboardWithItems(system.ID)
	app.deletePinboardKeepItems(system.ID)
	env.waitToast("系统分组不能删除")
	if env.board(system.Name).ID != system.ID {
		t.Fatal("系统分组被删除")
	}

	// 7. 删除普通分组保留历史。
	app.deletePinboardKeepItems(smart.ID)
	env.waitToast("已删除分组「代码托管」", "历史已保留")
	if env.board("代码托管").ID != 0 || env.rowByText("https://gitlab.com/after-edit").PinboardID != nil {
		t.Fatal("分组应删除且条目回到未归组历史")
	}
	env.copyText("https://gitlab.com/after-delete", "com.apple.Safari", "Safari")
	if inSmart("https://gitlab.com/after-delete") {
		t.Fatal("已删除分组的规则仍在生效")
	}
}

// ---------- 2. 会议与录屏自动安全模糊 ----------

/**
 * fakeBatch3Tray 为托盘替身，只用于让 TrayManager 可以在无界面环境中创建。
 */
type fakeBatch3Tray struct{ visible bool }

func (f *fakeBatch3Tray) SetMenu(*mygo.Menu)                      {}
func (f *fakeBatch3Tray) SetVisible(v bool)                       { f.visible = v }
func (f *fakeBatch3Tray) Visible() bool                           { return f.visible }
func (f *fakeBatch3Tray) SetToolTip(string)                       {}
func (f *fakeBatch3Tray) SetTitle(string)                         {}
func (f *fakeBatch3Tray) SetIcon([]byte, bool) error              { return nil }
func (f *fakeBatch3Tray) OnVisibleChange(func(bool)) (off func()) { return func() {} }
func (f *fakeBatch3Tray) Destroy()                                {}

/**
 * TestBatch3MeetingAppProtectsEveryWindow 验证会议应用启停时七类窗口的内容保护、懒创建窗口的初始值、
 * 手动值不被覆盖、托盘只反映手动值，以及守卫关闭后不再监听。
 */
func TestBatch3MeetingAppProtectsEveryWindow(t *testing.T) {
	env := newBatch3Env(t, nil)
	app, st := env.app, env.app.state
	env.startWindows()

	tray, err := window.NewTrayManager(window.TrayOptions{
		Factory: func(mygo.TrayOptions) (window.NativeTray, error) { return &fakeBatch3Tray{visible: true}, nil },
	})
	if err != nil {
		t.Fatalf("创建托盘替身失败: %v", err)
	}
	app.mu.Lock()
	app.trayMgr = tray
	app.mu.Unlock()

	st.UpdateSettings(func(c *domain.AppSettings) { c.ScreenShareAutoBlur = true })
	env.uiq.Drain()

	png := makeSamplePNG(t, 40, 30)
	env.bridge.SimulateImageCopy(png, "com.apple.Preview", "Preview")
	env.poll()
	img := env.rows()[0]
	app.openPreferencesWindow()
	app.openImageViewer([]domain.ClipItem{img}, 0)
	st.Actions.OnEnqueueSplitText("甲,乙", domain.QueueSplitComma)
	env.wait("队列胶囊显现", func() bool { return app.queueCapsuleCtrl.IsVisible() })

	expect := func(stage string, want bool, count int) {
		t.Helper()
		env.overlays.mu.Lock()
		windows := slices.Clone(env.overlays.created)
		env.overlays.mu.Unlock()
		live := 0
		for _, w := range windows {
			w.mu.Lock()
			destroyed, title := w.destroyed, w.opts.Title
			w.mu.Unlock()
			if destroyed {
				continue
			}
			live++
			if w.ContentProtected() != want {
				t.Fatalf("%s：窗口「%s」内容保护应为 %v", stage, title, want)
			}
		}
		if live != count {
			t.Fatalf("%s：应有 %d 个窗口参与校验，实际=%d", stage, count, live)
		}
	}
	// 主面板、队列胶囊、偏好设置窗、看图窗。
	expect("会议开始前", false, 4)

	// 1. 会议应用启动，通知来自后台线程。
	zoom := macbridge.AppInfo{Name: "zoom.us", BundleID: "us.zoom.xos"}
	env.bridge.SetRunningApps([]macbridge.AppInfo{{Name: "Finder", BundleID: "com.apple.finder"}, zoom})
	go env.bridge.EmitWorkspaceChange()
	env.wait("自动安全模糊生效", func() bool { return st.AutoSafeBlur.Peek() && st.SafeBlurEnabled.Peek() })
	expect("会议进行中", true, 4)
	if st.Settings.Peek().SafeBlurEnabled || app.settingsSvc.Current().SafeBlurEnabled || tray.SafeBlurEnabled() {
		t.Fatal("自动模糊不得写入手动设置或托盘勾选")
	}

	// 2. 会议期间才创建的窗口同样受保护：文本工坊、OCR 浮窗、二次标注窗。
	app.openTextWorkshopWindow(domain.ClipItem{ContentType: domain.ContentTypeText, ContentText: "会议纪要"})
	app.triggerOCRClipItem(img)
	app.triggerAnnotateClipItem(img)
	env.wait("三个懒创建窗口就绪", func() bool {
		app.mu.Lock()
		defer app.mu.Unlock()
		return app.workshopWin != nil && app.ocrWin != nil && app.editorWin != nil
	})
	expect("会议期间懒创建", true, 7)

	// 3. 会议期间手动开启，会议结束后仍保持手动值。
	app.handleTraySafeBlurToggle(true)
	env.uiq.Drain()
	if !tray.SafeBlurEnabled() || !app.settingsSvc.Current().SafeBlurEnabled {
		t.Fatal("托盘开启手动安全模糊应写入设置")
	}
	env.bridge.SetRunningApps(nil)
	go env.bridge.EmitWorkspaceChange()
	env.wait("会议结束后自动值归零", func() bool { return !st.AutoSafeBlur.Peek() })
	if !st.SafeBlurEnabled.Peek() || !tray.SafeBlurEnabled() {
		t.Fatal("会议结束不得覆盖手动开启的安全模糊")
	}
	expect("仅手动开启", true, 7)
	app.handleTraySafeBlurToggle(false)
	env.uiq.Drain()
	expect("手动关闭", false, 7)

	// 4. 自动模糊期间托盘再次关闭手动值不会解除保护。
	env.bridge.SetRunningApps([]macbridge.AppInfo{zoom})
	go env.bridge.EmitWorkspaceChange()
	env.wait("第二次会议生效", func() bool { return st.AutoSafeBlur.Peek() })
	app.handleTraySafeBlurToggle(true)
	app.handleTraySafeBlurToggle(false)
	env.uiq.Drain()
	expect("自动生效且手动关闭", true, 7)

	// 5. 名单删除、恢复默认与总开关即时生效。
	list := slices.DeleteFunc(slices.Clone(app.settingsSvc.Current().ScreenShareProcessList), func(s string) bool {
		return strings.Contains(strings.ToLower(s), "zoom")
	})
	st.UpdateSettings(func(c *domain.AppSettings) { c.ScreenShareProcessList = list })
	env.wait("移除名单后解除自动模糊", func() bool { return !st.AutoSafeBlur.Peek() })
	expect("名单已移除会议应用", false, 7)
	st.UpdateSettings(func(c *domain.AppSettings) { c.ScreenShareProcessList = domain.DefaultScreenShareProcessList() })
	env.wait("恢复默认名单后重新生效", func() bool { return st.AutoSafeBlur.Peek() })
	st.UpdateSettings(func(c *domain.AppSettings) { c.ScreenShareAutoBlur = false })
	env.wait("关闭自动检测后解除", func() bool { return !st.AutoSafeBlur.Peek() })
	expect("自动检测关闭", false, 7)

	// 6. 退出时注销系统监听。
	app.Close()
	if n := env.bridge.WorkspaceWatcherCount(); n != 0 {
		t.Fatalf("退出后仍有 %d 个应用启停监听", n)
	}
}

// ---------- 3. 私密分组 ----------

/**
 * TestBatch3PrivatePinboardLeavesNoPlaintext 把已有明文历史移入私密分组，
 * 经过搜索、编辑、粘贴与锁定后扫描整个数据目录，并确认界面无残留、密钥已清零。
 */
func TestBatch3PrivatePinboardLeavesNoPlaintext(t *testing.T) {
	env := newBatch3Env(t, nil)
	app, st := env.app, env.app.state
	env.startWindows()

	const (
		bodyText   = "琥珀保险柜口令卡七号 amber-plain-needle-7731"
		richText   = "加粗合同编号 amber-rich-needle-5520"
		editedText = "修改后的保险柜备注 amber-edited-needle-9042"
		publicText = "可公开的会议地点"
	)
	env.copyText(publicText, "com.apple.Notes", "Notes")
	env.copyText(bodyText, "com.apple.Notes", "Notes")
	env.bridge.SimulateTextCopy(richText, "<b>"+richText+"</b>", "com.apple.Notes", "Notes")
	env.poll()
	png := makeSamplePNG(t, 64, 48)
	env.bridge.SimulateImageCopy(png, "com.example.SecretScanner", "机密扫描仪")
	env.poll()

	rows := env.rows()
	imageIdx := slices.IndexFunc(rows, func(it domain.ClipItem) bool { return it.ContentType == domain.ContentTypeImage })
	image, text, rich := rows[imageIdx], env.rowByText(bodyText), env.rowByText(richText)
	needles := [][]byte{[]byte(bodyText), []byte("amber-plain-needle-7731"), []byte("amber-rich-needle-5520"), []byte("amber-edited-needle-9042"), png}
	if hits := env.filesContaining(needles...); len(hits) == 0 {
		t.Fatal("移入前数据目录应能扫描到明文，否则后面的零明文断言没有意义")
	}

	board, _ := env.createPrivate("保险柜", "correct horse")
	if st.ActivePinboardID.Peek() != board.ID {
		t.Fatal("创建完成后应切换到新分组")
	}
	st.SelectPinboard(0)
	st.OpenQuickLook(text)
	st.AssignItemsToPinboard([]domain.ClipItem{text, rich, image}, board.ID)
	env.waitToast("已将 3 条归入「保险柜」")
	if st.QuickLookOpen.Peek() {
		t.Fatal("移入私密分组后速览仍持有旧明文")
	}

	// 1. 全部历史、全文搜索与来源统计都看不到密文行。
	if got := st.Items.Peek(); len(got) != 1 || got[0].ContentText != publicText {
		t.Fatalf("全部历史应只剩公开条目，实际=%d 条", len(got))
	}
	app.reloadItems(domain.SearchQuery{Keyword: "amber", Limit: 50})
	if got := st.Items.Peek(); len(got) != 0 {
		t.Fatalf("全局搜索不得命中私密内容，实际=%d 条", len(got))
	}
	for _, stat := range st.TopSourceApps.Peek() {
		if strings.Contains(fmt.Sprintf("%+v", stat), "机密扫描仪") {
			t.Fatal("来源统计泄露了私密条目的来源应用")
		}
	}
	app.state.Actions.OnLocateInHistory(env.row(text.ID))
	env.waitToast("私密条目不显示在全部历史中")

	// 2. 解锁态在内存里检索、筛选与分页。
	st.SelectPinboard(board.ID)
	env.wait("私密分组列出 3 条", func() bool { return len(st.Items.Peek()) == 3 && st.Total.Peek() == 3 })
	st.SetTypeFilter(domain.ContentTypeImage)
	if got := st.Items.Peek(); len(got) != 1 || got[0].ID != image.ID {
		t.Fatalf("私密分组的类型筛选未生效，实际=%d 条", len(got))
	}
	st.ClearSearchAndFilters()
	boardID := board.ID
	app.reloadItems(domain.SearchQuery{Keyword: "合同编号", PinboardID: &boardID, Limit: 50})
	if got := st.Items.Peek(); len(got) != 1 || got[0].ID != rich.ID || got[0].RichHTML == "" {
		t.Fatalf("私密分组的关键词检索未命中富文本条目，实际=%+v", got)
	}
	app.reloadItems(domain.SearchQuery{PinboardID: &boardID, Limit: 2})
	app.reloadItems(domain.SearchQuery{PinboardID: &boardID, Limit: 2, Offset: 2})
	ids := map[int64]bool{}
	for _, it := range st.Items.Peek() {
		ids[it.ID] = true
	}
	if len(st.Items.Peek()) != 3 || len(ids) != 3 {
		t.Fatalf("分页应不重不漏，实际=%d 条 / %d 个主键", len(st.Items.Peek()), len(ids))
	}

	// 3. 编辑后重新加密。
	app.refreshItems()
	privateText := itemByID(t, st.Items.Peek(), text.ID)
	app.state.Actions.OnEditSave(privateText, "备注", editedText)
	env.waitToast("已加密保存修改")
	if raw := env.row(text.ID); !raw.IsEncrypted || raw.ContentText != "" || raw.Title == "备注" {
		t.Fatalf("编辑后的数据行必须仍为密文: title=%q text=%q", raw.Title, raw.ContentText)
	}
	if got := itemByID(t, st.Items.Peek(), text.ID); got.ContentText != editedText {
		t.Fatalf("重新读取应得到修改后的内容，实际=%q", got.ContentText)
	}

	// 4. 粘贴文本、富文本与图片后，监听器不得把明文重新收进历史。
	before := len(env.rows())
	for _, id := range []int64{text.ID, rich.ID, image.ID} {
		app.panelCtrl.Show()
		env.uiq.Drain()
		app.state.Actions.OnPaste(itemByID(t, st.Items.Peek(), id), false)
		snap, err := env.bridge.ReadPasteboardSnapshot()
		if err != nil {
			t.Fatal(err)
		}
		switch id {
		case image.ID:
			if !bytes.Equal(snap.ImagePNG, png) {
				t.Fatal("粘贴私密图片应写入解密后的原图")
			}
		case rich.ID:
			if snap.Text != richText || !strings.Contains(snap.HTML, "<b>") {
				t.Fatalf("粘贴私密富文本内容不符: %q", snap.Text)
			}
		default:
			if snap.Text != editedText {
				t.Fatalf("粘贴私密文本内容不符: %q", snap.Text)
			}
		}
		env.poll()
		if got := len(env.rows()); got != before {
			t.Fatalf("粘贴条目 %d 后历史从 %d 条变为 %d 条，私密明文被重新收录", id, before, got)
		}
	}

	// 5. 会产生明文副本或误读密文文件的动作全部拦截，既不崩溃也不改动数据行。
	app.panelCtrl.Show()
	env.uiq.Drain()
	privateImage := itemByID(t, st.Items.Peek(), image.ID)
	staleImage := image // 移入前的旧快照，没有加密标记。
	for name, act := range map[string]func(domain.ClipItem){
		"二次标注": app.triggerAnnotateClipItem,
		"贴图":   app.triggerPinClipItem,
		"识字":   app.triggerOCRClipItem,
		"看图保存": func(it domain.ClipItem) {
			app.saveImageViewerTransform(it, amberui.ImageTransformState{RotationDeg: 90}, true)
		},
		"拼图": func(it domain.ClipItem) {
			app.handleStitchCollage([]domain.ClipItem{it, it}, domain.CollageRequest{}, false)
		},
		"入队":   func(it domain.ClipItem) { app.handleEnqueueItems([]domain.ClipItem{it}) },
		"文本工坊": app.openTextWorkshopWindow,
	} {
		for _, it := range []domain.ClipItem{privateImage, staleImage} {
			st.ClearToast()
			act(it)
			app.bgWG.Wait()
			env.uiq.Drain()
			if got := st.ToastMessage.Peek(); got != "私密条目请先移出私密分组后再使用该功能" {
				t.Fatalf("%s应被拦截，提示=%q", name, got)
			}
		}
	}
	app.handleWorkshopWriteBack(text.ID, "工坊写回的明文")
	app.handleStripZeroWidth(privateText, "清洗后的明文")
	env.uiq.Drain()
	if n := env.vision.CallCount("RecognizeText"); n != 0 {
		t.Fatalf("密文不得送入识别引擎，实际调用 %d 次", n)
	}
	if raw := env.row(text.ID); raw.ContentText != "" || !raw.IsEncrypted {
		t.Fatalf("写回动作把明文写进了密文行: %q", raw.ContentText)
	}
	if got := len(env.rows()); got != before {
		t.Fatalf("被拦截的动作不应新增条目: %d -> %d", before, got)
	}

	// 6. 锁定前打开速览与看图窗，锁定后全部清空，密钥原地清零。
	app.refreshItems()
	app.openImageViewer([]domain.ClipItem{privateImage}, 0)
	st.OpenQuickLook(itemByID(t, st.Items.Peek(), text.ID))
	tt := mygoui.NewTester(amberui.PanelView(st), 1080, 780)
	defer tt.Close()
	tt.Frame()
	if !tt.HasText("amber-edited-needle-9042") {
		t.Fatal("锁定前界面应能看到解密内容，否则残留断言没有意义")
	}
	dek := env.sessionKey(board.ID)
	st.Batch3.Actions.OnLockVaultNow()
	assertZeroed(t, dek, "锁定")
	env.wait("界面进入锁定态", func() bool { return st.ActivePinboardLocked() && len(st.Items.Peek()) == 0 })
	tt.Frame()
	for _, needle := range []string{"amber-edited-needle", "amber-rich-needle", "amber-plain-needle"} {
		if tt.HasText(needle) {
			t.Fatalf("锁定后界面仍显示 %s", needle)
		}
	}
	if st.QuickLookOpen.Peek() || st.QuickLookItem.Peek() != nil {
		t.Fatal("锁定后速览仍持有明文")
	}
	if got := app.viewerState.Items.Peek(); len(got) != 0 {
		t.Fatalf("锁定后看图窗仍持有 %d 个私密条目", len(got))
	}
	if _, err := app.loadEncryptedMedia(privateImage, encryptedMediaOriginal); !errors.Is(err, domain.ErrVaultLocked) {
		t.Fatalf("锁定后不得再解密图片，实际 err=%v", err)
	}
	app.reloadItems(domain.SearchQuery{PinboardID: &boardID, Limit: 50})
	if len(st.Items.Peek()) != 0 {
		t.Fatal("锁定后检索不得返回内容")
	}
	assertNoUIReactiveLeaks(t, tt)

	// 7. 运行中（含 WAL）与退出后各扫描一次整个数据目录。
	if hits := env.filesContaining(needles...); len(hits) > 0 {
		t.Fatalf("移入私密分组后磁盘仍有明文: %v", hits)
	}
	app.Close()
	if hits := env.filesContaining(needles...); len(hits) > 0 {
		t.Fatalf("退出后磁盘仍有明文: %v", hits)
	}
}

func itemByID(t *testing.T, items []domain.ClipItem, id int64) domain.ClipItem {
	t.Helper()
	idx := slices.IndexFunc(items, func(it domain.ClipItem) bool { return it.ID == id })
	if idx < 0 {
		t.Fatalf("列表中没有条目 %d", id)
	}
	return items[idx]
}

/**
 * TestBatch3VaultCreateAbortLeavesNoBoard 验证取消与失败的创建都不会留下未加密的空分组。
 */
func TestBatch3VaultCreateAbortLeavesNoBoard(t *testing.T) {
	env := newBatch3Env(t, nil)
	st := env.app.state

	openSetup := func(name string) {
		st.PinboardEditor.OpenSpec(amberui.PinboardEditorSpec{Name: name, Mode: amberui.PinboardModeEncrypted})
		st.PinboardEditor.Save()
	}
	submit := func(pass string) {
		st.VaultModal.PassphraseDraft.Set(pass)
		st.VaultModal.ConfirmPassphraseDraft.Set(pass)
		st.VaultModal.SubmitSetup()
	}

	// 1. 输入口令前取消。
	openSetup("未提交")
	st.VaultModal.Dismiss()
	if env.board("未提交").ID != 0 {
		t.Fatal("取消口令设置不应留下分组")
	}

	// 2. 派生进行中关闭弹窗，多次尝试覆盖不同的交错时机。
	for i := range 6 {
		name := fmt.Sprintf("中途取消%d", i)
		openSetup(name)
		submit("passphrase-x")
		time.Sleep(time.Duration(i) * 2 * time.Millisecond)
		st.VaultModal.Dismiss()
		env.app.bgWG.Wait()
		env.uiq.Drain()
		got := env.board(name)
		// 关闭与完成同时发生时允许创建成功，但必须是完整的私密分组并且交出了恢复密钥。
		if got.ID != 0 && (!got.IsEncrypted || st.VaultModal.RecoveryKeyDisplay.Peek() == "") {
			t.Fatalf("第 %d 次取消留下了半成品分组: %+v", i, got)
		}
		if got.ID == 0 && st.VaultModal.Open.Peek() {
			t.Fatalf("第 %d 次取消后弹窗被迟到结果重新打开", i)
		}
		if st.VaultModal.Open.Peek() {
			st.VaultModal.RecoveryKeyAck.Set(true)
			st.VaultModal.ConfirmRecoveryKeySaved()
		}
	}

	// 3. 创建失败：同名口令过短由服务层拒绝时也要清理。直接走后台入口绕过界面校验。
	openSetup("创建失败")
	env.app.handleCreateVault("")
	env.wait("失败提示出现", func() bool { return st.VaultModal.ErrorMessage.Peek() != "" })
	if env.board("创建失败").ID != 0 {
		t.Fatal("创建失败后不应留下未加密的空分组")
	}
}

/**
 * TestBatch3LateUnlockNeverHitsAnotherBoard 验证弹窗切换或关闭后迟到的解锁结果不会生效，
 * 退出过程中的解锁也不会把密钥重新装入内存。
 */
func TestBatch3LateUnlockNeverHitsAnotherBoard(t *testing.T) {
	env := newBatch3Env(t, func(o *amberAppOptions) {
		o.VaultKDF = vault.KDFParams{MemoryKiB: 32 * 1024, Iterations: 4, Parallelism: 1}
	})
	app, st := env.app, env.app.state
	first, _ := env.createPrivate("甲", "passphrase-a")
	second, _ := env.createPrivate("乙", "passphrase-b")
	app.lockAllVaults()
	env.uiq.Drain()

	ran := false
	app.openVaultUnlock(first, func() { ran = true })
	env.unlock("passphrase-a")
	app.openVaultUnlock(second, nil)
	app.bgWG.Wait()
	env.uiq.Drain()
	if app.vaultSvc.IsUnlocked(first.ID) || app.vaultSvc.IsUnlocked(second.ID) || ran {
		t.Fatal("切换目标后迟到的解锁结果仍然生效")
	}
	if !st.VaultModal.Open.Peek() || st.VaultModal.PinboardID.Peek() != second.ID || st.VaultModal.Busy.Peek() || st.VaultModal.ErrorMessage.Peek() != "" {
		t.Fatal("迟到结果改动了另一个分组的解锁窗")
	}

	// 口令错误时停留在解锁窗并给出提示，正确后才继续。
	env.unlock("passphrase-a")
	env.wait("口令错误提示", func() bool { return strings.Contains(st.VaultModal.ErrorMessage.Peek(), "口令不正确") })
	env.unlock("passphrase-b")
	env.wait("乙解锁", func() bool { return st.UnlockedPinboards.Peek()[second.ID] && !st.VaultModal.Open.Peek() })

	dek := env.sessionKey(second.ID)
	app.openVaultUnlock(first, nil)
	env.unlock("passphrase-a")
	app.Close()
	assertZeroed(t, dek, "退出")
	if app.vaultSvc.IsUnlocked(first.ID) || app.vaultSvc.IsUnlocked(second.ID) {
		t.Fatal("退出后仍有解锁会话")
	}
}

/**
 * TestBatch3MoveAcrossBoardsAndUnlockContinuation 覆盖四种归组方向、先解锁再继续，
 * 以及敏感凭证进入私密分组后取消销毁倒计时。
 */
func TestBatch3MoveAcrossBoardsAndUnlockContinuation(t *testing.T) {
	env := newBatch3Env(t, nil)
	app, st := env.app, env.app.state
	env.copyText("sk-live-9a8b7c6d5e4f3a2b1c0d7a9f", "com.apple.Terminal", "Terminal")
	secret := env.rows()[0]
	if !secret.IsSecret || secret.ExpiresAt == nil {
		t.Fatalf("测试前提不成立，该内容应识别为会定时销毁的凭证: %+v", secret)
	}
	png := makeSamplePNG(t, 20, 20)
	env.bridge.SimulateImageCopy(png, "com.apple.Preview", "Preview")
	env.poll()
	rows := env.rows()
	image := rows[slices.IndexFunc(rows, func(it domain.ClipItem) bool { return it.ContentType == domain.ContentTypeImage })]

	first, _ := env.createPrivate("甲", "passphrase-a")
	second, _ := env.createPrivate("乙", "passphrase-b")
	app.lockAllVaults()
	env.uiq.Drain()
	st.SelectPinboard(0)
	st.VaultModal.Close()

	// 1. 目标未解锁：先弹窗，取消则什么都不发生。
	st.AssignItemsToPinboard([]domain.ClipItem{secret, image}, first.ID)
	if !st.VaultModal.Open.Peek() || st.VaultModal.PinboardID.Peek() != first.ID {
		t.Fatal("目标私密分组未解锁时应弹出解锁窗")
	}
	st.VaultModal.Dismiss()
	app.bgWG.Wait()
	env.uiq.Drain()
	if env.row(secret.ID).IsEncrypted {
		t.Fatal("取消解锁后仍执行了移动")
	}

	// 2. 解锁成功后自动继续原动作，并说明倒计时已取消。
	st.AssignItemsToPinboard([]domain.ClipItem{secret, image}, first.ID)
	env.unlock("passphrase-a")
	env.waitToast("已将 2 条归入「甲」", "敏感凭证不再定时销毁")
	if raw := env.row(secret.ID); !raw.IsEncrypted || raw.ExpiresAt != nil || *raw.PinboardID != first.ID {
		t.Fatalf("凭证应已加密且不再过期: %+v", raw)
	}
	if n, err := app.store.Clips().PurgeExpiredSecrets(app.ctx, time.Now().Add(365*24*time.Hour)); err != nil || n.Count != 0 {
		t.Fatalf("到期清理不得删除私密分组内的凭证: n=%d err=%v", n.Count, err)
	}

	// 3. 私密到另一私密：第二个分组未解锁时同样先解锁，密文换用新分组的密钥。
	moving := []domain.ClipItem{env.row(secret.ID), env.row(image.ID)}
	st.AssignItemsToPinboard(moving, second.ID)
	env.unlock("passphrase-b")
	env.waitToast("已将 2 条归入「乙」")
	items, err := app.vaultSvc.ListDecryptedItems(app.ctx, second.ID)
	if err != nil || len(items) != 2 {
		t.Fatalf("乙分组应能解密 2 条，实际=%d err=%v", len(items), err)
	}
	if left, err := app.vaultSvc.ListDecryptedItems(app.ctx, first.ID); err != nil || len(left) != 0 {
		t.Fatalf("甲分组应已清空，实际=%d err=%v", len(left), err)
	}
	if got, err := app.loadEncryptedMedia(itemByID(t, items, image.ID), encryptedMediaOriginal); err != nil || !bytes.Equal(got, png) {
		t.Fatalf("跨分组移动后图片无法用新密钥解密: %v", err)
	}

	// 4. 来源锁定时移出也要先解锁，随后还原为可检索的普通条目。
	app.vaultSvc.Lock(second.ID)
	env.uiq.Drain()
	st.AssignItemsToPinboard([]domain.ClipItem{env.row(secret.ID), env.row(image.ID)}, 0)
	env.unlock("passphrase-b")
	env.waitToast("已将 2 条移出分组")
	plain := env.row(secret.ID)
	if plain.IsEncrypted || plain.PinboardID != nil || plain.ContentText != secret.ContentText {
		t.Fatalf("移出私密分组后应还原明文: %+v", plain)
	}
	restored, err := os.ReadFile(env.row(image.ID).MediaOriginalPath)
	if err != nil || !bytes.Equal(restored, png) {
		t.Fatalf("移出后的图片应为可直接读取的原图: %v", err)
	}
}

/**
 * TestBatch3RecoveryKeyIsSingleUse 验证恢复密钥重置口令后立即作废，第二次使用返回 ErrRecoveryKeyUsed。
 */
func TestBatch3RecoveryKeyIsSingleUse(t *testing.T) {
	env := newBatch3Env(t, nil)
	app, st := env.app, env.app.state
	board, oldKey := env.createPrivate("保险柜", "passphrase-old")
	app.lockAllVaults()
	env.uiq.Drain()

	recover := func(key, pass string) {
		app.openVaultUnlock(board, nil)
		m := st.VaultModal
		m.UseRecoveryMode.Set(true)
		m.RecoveryKeyInput.Set(key)
		m.NewPassphraseDraft.Set(pass)
		m.ConfirmPassphraseDraft.Set(pass)
		m.SubmitUnlock()
	}
	recover(oldKey, "passphrase-new")
	env.wait("展示轮换后的新恢复密钥", func() bool { return st.VaultModal.RecoveryKeyDisplay.Peek() != "" })
	newKey := st.VaultModal.RecoveryKeyDisplay.Peek()
	if newKey == oldKey {
		t.Fatal("恢复后必须轮换恢复密钥")
	}
	// 复制恢复密钥不得进入历史。
	before := len(env.rows())
	app.handleCopyRecoveryKey(newKey)
	env.poll()
	if len(env.rows()) != before {
		t.Fatal("恢复密钥被收进了剪贴板历史")
	}
	st.VaultModal.RecoveryKeyAck.Set(true)
	st.VaultModal.ConfirmRecoveryKeySaved()
	app.lockAllVaults()
	env.uiq.Drain()

	recover(oldKey, "passphrase-evil")
	env.wait("提示密钥已作废", func() bool { return strings.Contains(st.VaultModal.ErrorMessage.Peek(), "已使用并作废") })
	if _, err := app.vaultSvc.RecoverWithKey(app.ctx, board.ID, oldKey, []byte("passphrase-evil")); !errors.Is(err, domain.ErrRecoveryKeyUsed) {
		t.Fatalf("二次使用应返回 ErrRecoveryKeyUsed，实际=%v", err)
	}
	if app.vaultSvc.IsUnlocked(board.ID) {
		t.Fatal("作废密钥不得解锁分组")
	}
	app.openVaultUnlock(board, nil)
	env.unlock("passphrase-new")
	env.wait("新口令可用", func() bool { return st.UnlockedPinboards.Peek()[board.ID] })
}

/**
 * TestBatch3AutoLockAppliesToAllVaults 验证自动锁定档位写入全部已有分组、空闲巡检与隐藏面板即锁。
 */
func TestBatch3AutoLockAppliesToAllVaults(t *testing.T) {
	var mu sync.Mutex
	now := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	env := newBatch3Env(t, func(o *amberAppOptions) {
		o.Clock = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
		o.VaultLockCheckInterval = 5 * time.Millisecond
	})
	app, st := env.app, env.app.state
	env.startWindows()
	first, _ := env.createPrivate("甲", "passphrase-a")
	second, _ := env.createPrivate("乙", "passphrase-b")

	stored := func(want int) bool {
		vaults, err := app.store.Vaults().ListVaults(app.ctx)
		if err != nil || len(vaults) != 2 {
			t.Fatalf("应有 2 个加密库，实际=%d err=%v", len(vaults), err)
		}
		return vaults[0].AutoLockAfterSeconds == want && vaults[1].AutoLockAfterSeconds == want
	}
	setAutoLock := func(sec int) {
		st.UpdateSettings(func(c *domain.AppSettings) { c.VaultAutoLockSeconds = sec })
		st.Batch3.Actions.OnSetVaultAutoLock(sec)
		env.wait(fmt.Sprintf("两个加密库的档位均为 %d", sec), func() bool { return stored(sec) })
	}
	setAutoLock(900)
	mu.Lock()
	now = now.Add(10 * time.Minute)
	mu.Unlock()
	time.Sleep(40 * time.Millisecond)
	if !app.vaultSvc.IsUnlocked(first.ID) || !app.vaultSvc.IsUnlocked(second.ID) {
		t.Fatal("未到 15 分钟不应锁定，档位没有作用到已解锁会话")
	}
	mu.Lock()
	now = now.Add(6 * time.Minute)
	mu.Unlock()
	env.wait("空闲超时后全部锁定并同步界面", func() bool {
		return !app.vaultSvc.IsUnlocked(first.ID) && !app.vaultSvc.IsUnlocked(second.ID) && len(st.UnlockedPinboards.Peek()) == 0
	})

	setAutoLock(0)
	app.openVaultUnlock(first, nil)
	env.unlock("passphrase-a")
	env.wait("重新解锁", func() bool { return st.UnlockedPinboards.Peek()[first.ID] })
	dek := env.sessionKey(first.ID)
	app.hidePanelWindow()
	assertZeroed(t, dek, "隐藏主面板")
	env.wait("隐藏后界面同步为锁定", func() bool { return len(st.UnlockedPinboards.Peek()) == 0 })
}

// ---------- 4. OCR 引擎与默认零联网 ----------

/**
 * recordingTransport 记录应用发出的每一次 HTTP 请求，并返回预设内容。
 */
type recordingTransport struct {
	mu       sync.Mutex
	requests []string
	body     func(*http.Request) io.ReadCloser
}

func (r *recordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r.mu.Lock()
	r.requests = append(r.requests, req.URL.String())
	r.mu.Unlock()
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, ContentLength: -1, Body: r.body(req), Request: req}, nil
}

func (r *recordingTransport) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.requests)
}

/**
 * hangingBody 在请求被取消前一直阻塞读取，用于模拟进行中的下载。
 */
type hangingBody struct{ done <-chan struct{} }

func (h hangingBody) Read([]byte) (int, error) { <-h.done; return 0, io.ErrUnexpectedEOF }
func (h hangingBody) Close() error             { return nil }

/**
 * TestBatch3OCREngineHotSwitchAndZeroNetwork 验证默认零联网、回退提示、引擎热切换、
 * 篡改模型拒绝加载、下载取消与删除。
 */
func TestBatch3OCREngineHotSwitchAndZeroNetwork(t *testing.T) {
	weights := bytes.Repeat([]byte("amber-onnx-weights"), 4096)
	sum := sha256.Sum256(weights)
	spec := ocr.ModelSpec{
		ID: domain.DefaultOCRModelID, Name: "测试增强模型", FileName: "model.onnx", Version: "1",
		DownloadURL: "https://models.amberclipper.app/ocr/model.onnx",
		SHA256:      hex.EncodeToString(sum[:]), SizeBytes: int64(len(weights)),
	}
	hang := true
	net := &recordingTransport{}
	net.body = func(req *http.Request) io.ReadCloser {
		if hang {
			return hangingBody{done: req.Context().Done()}
		}
		return io.NopCloser(bytes.NewReader(weights))
	}
	// 应用若绕过注入的客户端直接使用默认传输层，同样会被记录。
	previous := http.DefaultTransport
	http.DefaultTransport = net
	t.Cleanup(func() { http.DefaultTransport = previous })

	onnx := ocr.NewFakeONNXSession()
	onnx.SetResult(macvision.RecognizeResult{FullText: "增强引擎结果", Engine: ocr.EngineLocalONNX})
	env := newBatch3Env(t, func(o *amberAppOptions) {
		o.ModelCatalog = []ocr.ModelSpec{spec}
		o.ModelHTTPClient = &http.Client{Transport: net}
		o.ONNXSession = onnx
	})
	app, st := env.app, env.app.state
	env.startWindows()
	env.vision.SetTextBlocks([]macvision.TextBlock{{Text: "系统引擎结果", Confidence: 0.99}})
	env.bridge.SimulateImageCopy(makeSamplePNG(t, 32, 32), "com.apple.Preview", "Preview")
	env.poll()
	img := env.rows()[0]

	recognize := func() (string, string) {
		t.Helper()
		app.triggerOCRClipItem(img)
		gen := app.ocrReqSeq.Load()
		app.bgWG.Wait()
		env.uiq.Drain()
		if app.ocrReqSeq.Load() != gen || app.ocrState.Loading.Peek() {
			t.Fatal("识别没有完成")
		}
		return env.row(img.ID).OCRText, app.ocrState.FallbackNotice.Peek()
	}

	// 1. 默认引擎：系统识别，无提示，无网络。
	if text, notice := recognize(); text != "系统引擎结果" || notice != "" {
		t.Fatalf("默认应走系统引擎且无回退提示: text=%q notice=%q", text, notice)
	}

	// 2. 切到增强引擎但未下载：自动回退并在浮窗说明，仍不联网。
	selectEngine := func(e domain.OCREngine) {
		st.UpdateSettings(func(c *domain.AppSettings) { c.OCREngine = e })
		env.uiq.Drain()
	}
	selectEngine(domain.OCREngineLocalONNX)
	if text, notice := recognize(); text != "系统引擎结果" || !strings.Contains(notice, "尚未下载") {
		t.Fatalf("未下载模型时应回退并说明原因: text=%q notice=%q", text, notice)
	}
	// 普通使用路径全部走一遍：复制、检索、开关设置、打开设置页、创建私密分组。
	env.copyText("https://github.com/egoist/mygo", "com.apple.Safari", "Safari")
	st.OpenSettings(amberui.SettingsTabGeneral)
	app.openPreferencesWindow()
	env.createPrivate("保险柜", "passphrase-a")
	app.reloadAllData()
	if n := net.Count(); n != 0 || onnx.LoadCount() != 0 {
		t.Fatalf("用户未点下载前应零联网且不加载模型，请求=%d 加载=%d", n, onnx.LoadCount())
	}

	// 3. 用户点击下载后取消：恢复未安装且没有残留文件。
	b3 := st.Batch3
	b3.Actions.OnDownloadModel(spec.ID)
	env.wait("发出唯一一次请求", func() bool { return net.Count() == 1 && b3.OCRModelPhase.Peek() == amberui.OCRModelDownloading })
	b3.Actions.OnCancelDownload(spec.ID)
	env.waitToast("已取消模型下载")
	if got := b3.OCRModelPhase.Peek(); got != amberui.OCRModelNotInstalled {
		t.Fatalf("取消后应回到未安装，实际=%s", got)
	}
	modelDir := filepath.Join(env.dataDir, "models", "ocr", spec.ID)
	if left, _ := os.ReadDir(modelDir); len(left) != 0 {
		t.Fatalf("取消下载后仍有 %d 个残留文件", len(left))
	}

	// 4. 完整下载并热切换到增强引擎，无需重启。
	hang = false
	b3.Actions.OnDownloadModel(spec.ID)
	env.waitToast("增强模型已通过校验")
	if b3.OCRModelPhase.Peek() != amberui.OCRModelReady || net.Count() != 2 {
		t.Fatalf("下载完成状态不符: phase=%s requests=%d", b3.OCRModelPhase.Peek(), net.Count())
	}
	if text, notice := recognize(); text != "增强引擎结果" || notice != "" || onnx.LoadCount() != 1 {
		t.Fatalf("应由增强引擎识别: text=%q notice=%q load=%d", text, notice, onnx.LoadCount())
	}
	selectEngine(domain.OCREngineAppleVision)
	if text, notice := recognize(); text != "系统引擎结果" || notice != "" {
		t.Fatalf("切回系统引擎未生效: text=%q notice=%q", text, notice)
	}

	// 5. 权重文件被篡改：卸载后重新加载必须拒绝，并回退到系统引擎。
	if err := app.onnxSession.Release(); err != nil {
		t.Fatal(err)
	}
	modelPath := filepath.Join(modelDir, spec.FileName)
	if err := os.WriteFile(modelPath, append(slices.Clone(weights), 'x'), 0o600); err != nil {
		t.Fatal(err)
	}
	loads := onnx.LoadCount()
	selectEngine(domain.OCREngineLocalONNX)
	if text, notice := recognize(); text != "系统引擎结果" || !strings.Contains(notice, "SHA-256 校验失败") {
		t.Fatalf("篡改模型应回退并说明: text=%q notice=%q", text, notice)
	}
	if onnx.LoadCount() != loads {
		t.Fatal("校验失败的权重被送进了推理会话")
	}
	if b3.OCRModelPhase.Peek() != amberui.OCRModelFailed {
		t.Fatalf("设置页应显示校验失败，实际=%s", b3.OCRModelPhase.Peek())
	}

	// 6. 删除模型后回到未安装。
	b3.Actions.OnDeleteModel(spec.ID)
	env.waitToast("已删除本地增强模型")
	if _, err := os.Stat(modelPath); !errors.Is(err, fs.ErrNotExist) || b3.OCRModelPhase.Peek() != amberui.OCRModelNotInstalled {
		t.Fatalf("删除模型后文件与状态应同步清除: %v", err)
	}

	// 7. 退出时取消进行中的下载并等待其结束。
	hang = true
	b3.Actions.OnDownloadModel(spec.ID)
	env.wait("第三次请求发出", func() bool { return net.Count() == 3 })
	done := make(chan struct{})
	go func() { app.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(batch3Wait):
		t.Fatal("退出没有取消进行中的下载")
	}
	if left, _ := os.ReadDir(modelDir); len(left) != 0 {
		t.Fatalf("退出后仍有 %d 个下载残留", len(left))
	}
}

/**
 * TestBatch3UnconfiguredModelSourceStaysOffline 验证内置清单未配置发布源时，
 * 界面进入不可用状态，点击下载也不会发出请求。
 */
func TestBatch3UnconfiguredModelSourceStaysOffline(t *testing.T) {
	net := &recordingTransport{body: func(*http.Request) io.ReadCloser { return http.NoBody }}
	env := newBatch3Env(t, func(o *amberAppOptions) { o.ModelHTTPClient = &http.Client{Transport: net} })
	b3 := env.app.state.Batch3
	if got := b3.OCRModelPhase.Peek(); got != amberui.OCRModelUnavailable {
		t.Fatalf("发布源未配置时应为不可用，实际=%s", got)
	}
	b3.Actions.OnDownloadModel(domain.DefaultOCRModelID)
	env.app.bgWG.Wait()
	env.waitToast("发布源尚未配置")
	if b3.OCRModelPhase.Peek() != amberui.OCRModelUnavailable || net.Count() != 0 {
		t.Fatalf("未配置发布源时不应联网: phase=%s requests=%d", b3.OCRModelPhase.Peek(), net.Count())
	}
}

/**
 * TestBatch3PollDuringSelfWriteDefersCapture 验证自身写剪贴板期间的轮询不会抢先收录内容，
 * 也不会推进游标而漏掉随后真正来自用户的复制。
 */
func TestBatch3PollDuringSelfWriteDefersCapture(t *testing.T) {
	env := newBatch3Env(t, nil)
	end := env.app.monitor.BeginSelfWrite()
	env.bridge.SimulateTextCopy("写入进行中的内容", "", "com.apple.Notes", "Notes")
	env.poll()
	if n := len(env.rows()); n != 0 {
		t.Fatalf("自身写入期间不应收录，实际=%d 条", n)
	}
	end()
	env.poll()
	if got := env.rows(); len(got) != 1 || got[0].ContentText != "写入进行中的内容" {
		t.Fatalf("写入结束且未登记为自身内容时应正常收录，实际=%+v", got)
	}
}
