/**
 * @file internal/app/app_test.go
 * @description AmberClipper Iteration 1 与 Iteration 2 全链路端到端集成测试，
 * 串联真实 SQLite WAL/FTS5 资料库、FakeBridge、FakeCapturer、FakeRecognizer、偏好设置、
 * 隐私拦截与销毁调度、剪贴板监听与粘贴引擎、区域/延时/重复/OCR 截图、像素取色、
 * 桌面贴图与二次标注闭环以及 MyGo ui.NewTester 原生视图校验。
 */
package app

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	mygoui "github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/capture"
	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/pin"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/internal/window"
	"github.com/nishiki4love/AmberClipper/modules/macbridge"
	"github.com/nishiki4love/AmberClipper/modules/maccapture"
	"github.com/nishiki4love/AmberClipper/modules/macvision"
)

/**
 * assertNoUIReactiveLeaks 强制校验 MyGo 原生 UI 无未追踪信号读取与静态副作用。
 */
func assertNoUIReactiveLeaks(t *testing.T, tt *mygoui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("检测到脱离响应式绑定的信号读取 Untracked: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("检测到未追踪信号的静态副作用 StaticEffects: %v", se)
	}
}

/**
 * testUIQueue 模拟 macOS UI 主线程任务队列，使后台协程通过 postToUI 投递的信号更新
 * 全部在测试主协程中串行执行，既还原真实线程模型又保证 -race 下零数据竞态。
 */
type testUIQueue struct {
	ch chan func()
}

/**
 * newTestUIQueue 创建用于端到端测试的 UI 线程投递队列。
 */
func newTestUIQueue() *testUIQueue {
	return &testUIQueue{ch: make(chan func(), 128)}
}

/**
 * Dispatch 返回可注入 amberAppOptions.UIDispatch 的投递函数。
 */
func (q *testUIQueue) Dispatch(fn func()) {
	if fn == nil {
		return
	}
	q.ch <- fn
}

/**
 * Drain 立即排空当前队列中全部待执行的 UI 回调。
 */
func (q *testUIQueue) Drain() {
	for {
		select {
		case fn := <-q.ch:
			fn()
		default:
			return
		}
	}
}

/**
 * WaitUntil 持续在测试主协程中消费 UI 队列直至条件 cond 满足或超时失败。
 */
func (q *testUIQueue) WaitUntil(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		q.Drain()
		if cond() {
			return
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			t.Fatalf("等待条件超时: %s", desc)
		}
		waitStep := remaining
		if waitStep > 10*time.Millisecond {
			waitStep = 10 * time.Millisecond
		}
		select {
		case fn := <-q.ch:
			fn()
		case <-time.After(waitStep):
		}
	}
}

/**
 * fakeOverlayWindow 为 window.NativeWindow 的无头测试替身，记录显隐、毛玻璃材质与销毁状态。
 */
type fakeOverlayWindow struct {
	mu          sync.Mutex
	opts        mygo.WindowOptions
	visible     bool
	destroyed   bool
	protected   bool
	vibrancy    mygo.Vibrancy
	bounds      window.Rect
	inputRegion []mygo.Rectangle
	onClose     []func(bool) bool
	dispatch    func(func())
}

func (w *fakeOverlayWindow) Show() {
	w.mu.Lock()
	w.visible = true
	w.mu.Unlock()
}

func (w *fakeOverlayWindow) ShowInactive() {
	w.mu.Lock()
	w.visible = true
	w.mu.Unlock()
}

func (w *fakeOverlayWindow) Hide() {
	w.mu.Lock()
	w.visible = false
	w.mu.Unlock()
}

func (w *fakeOverlayWindow) Focus() {}

func (w *fakeOverlayWindow) IsVisible() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.visible && !w.destroyed
}

func (w *fakeOverlayWindow) Bounds() window.Rect {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.bounds
}

func (w *fakeOverlayWindow) SetBounds(r window.Rect) {
	w.mu.Lock()
	w.bounds = r
	w.mu.Unlock()
}

func (w *fakeOverlayWindow) SetMinimumSize(_, _ int) {}
func (w *fakeOverlayWindow) SetMaximumSize(_, _ int) {}
func (w *fakeOverlayWindow) SetOpacity(_ float64)    {}

func (w *fakeOverlayWindow) SetContentProtection(v bool) {
	w.mu.Lock()
	w.protected = v
	w.mu.Unlock()
}

/**
 * ContentProtected 返回窗口当前的防截屏状态，含创建选项给出的初始值。
 */
func (w *fakeOverlayWindow) ContentProtected() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.protected
}

func (w *fakeOverlayWindow) SetAlwaysOnTop(_ bool) {}

func (w *fakeOverlayWindow) SetVibrancy(v mygo.Vibrancy) {
	w.mu.Lock()
	w.vibrancy = v
	w.mu.Unlock()
}

func (w *fakeOverlayWindow) SetInputRegion(rects []mygo.Rectangle) {
	w.mu.Lock()
	if rects == nil {
		w.inputRegion = nil
	} else {
		w.inputRegion = append([]mygo.Rectangle(nil), rects...)
	}
	w.mu.Unlock()
}

func (w *fakeOverlayWindow) InputRegion() []mygo.Rectangle {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.inputRegion == nil {
		return nil
	}
	return append([]mygo.Rectangle(nil), w.inputRegion...)
}

func (w *fakeOverlayWindow) OnMove(_ func()) func()   { return func() {} }
func (w *fakeOverlayWindow) OnResize(_ func()) func() { return func() {} }
func (w *fakeOverlayWindow) OnBlur(_ func()) func()   { return func() {} }

func (w *fakeOverlayWindow) OnClose(fn func(bool) bool) func() {
	w.mu.Lock()
	w.onClose = append(w.onClose, fn)
	w.mu.Unlock()
	return func() {}
}

func (w *fakeOverlayWindow) Update(fn func()) {
	if fn == nil {
		return
	}
	if w.dispatch != nil {
		w.dispatch(fn)
		return
	}
	fn()
}

func (w *fakeOverlayWindow) Destroy() {
	w.mu.Lock()
	w.visible = false
	w.destroyed = true
	w.mu.Unlock()
}

/**
 * fakeOverlayFactory 记录所有通过 OverlayWindowFactory 创建的遮罩、倒计时、OCR 与二次标注窗口。
 */
type fakeOverlayFactory struct {
	mu       sync.Mutex
	created  []*fakeOverlayWindow
	dispatch func(func())
}

func (f *fakeOverlayFactory) Factory() window.WindowFactory {
	return func(opts mygo.WindowOptions) window.NativeWindow {
		w := &fakeOverlayWindow{
			opts:      opts,
			protected: opts.ContentProtection,
			vibrancy:  opts.Vibrancy,
			bounds: window.Rect{
				Width:  opts.Width,
				Height: opts.Height,
			},
			dispatch: f.dispatch,
		}
		if opts.Position != nil {
			w.bounds.X = opts.Position.X
			w.bounds.Y = opts.Position.Y
		}
		f.mu.Lock()
		f.created = append(f.created, w)
		f.mu.Unlock()
		return w
	}
}

func (f *fakeOverlayFactory) Count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.created)
}

/**
 * fakePinWindow 为 pin.NativeWindow 的无头测试替身，用于验证桌面贴图创建、跨空间、热更新与销毁。
 */
type fakePinWindow struct {
	mu           sync.Mutex
	opts         mygo.WindowOptions
	visible      bool
	destroyed    bool
	bounds       domain.Rect
	opacity      float64
	clickThrough bool
	acrossSpaces bool
	updateCount  int
	dispatch     func(func())
}

func (w *fakePinWindow) Show() {
	w.mu.Lock()
	w.visible = true
	w.mu.Unlock()
}

func (w *fakePinWindow) ShowInactive() {
	w.mu.Lock()
	w.visible = true
	w.mu.Unlock()
}

func (w *fakePinWindow) Hide() {
	w.mu.Lock()
	w.visible = false
	w.mu.Unlock()
}

func (w *fakePinWindow) Bounds() domain.Rect {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.bounds
}

func (w *fakePinWindow) SetBounds(r domain.Rect) {
	w.mu.Lock()
	w.bounds = r
	w.mu.Unlock()
}

func (w *fakePinWindow) SetOpacity(v float64) {
	w.mu.Lock()
	w.opacity = v
	w.mu.Unlock()
}

func (w *fakePinWindow) SetIgnoreMouseEvents(v bool) {
	w.mu.Lock()
	w.clickThrough = v
	w.mu.Unlock()
}

func (w *fakePinWindow) SetInputRegion(_ []mygo.Rectangle) {}

func (w *fakePinWindow) SetAlwaysOnTop(_ bool) {}

func (w *fakePinWindow) SetVisibleOnAllWorkspaces(v bool) {
	w.mu.Lock()
	w.acrossSpaces = v
	w.mu.Unlock()
}

func (w *fakePinWindow) OnMove(_ func()) func()           { return func() {} }
func (w *fakePinWindow) OnClose(_ func(bool) bool) func() { return func() {} }

func (w *fakePinWindow) Update(fn func()) {
	w.mu.Lock()
	w.updateCount++
	d := w.dispatch
	w.mu.Unlock()
	if fn == nil {
		return
	}
	if d != nil {
		d(fn)
		return
	}
	fn()
}

func (w *fakePinWindow) Destroy() {
	w.mu.Lock()
	w.visible = false
	w.destroyed = true
	w.mu.Unlock()
}

func (w *fakePinWindow) Raw() *mygo.Window { return nil }

func (w *fakePinWindow) AcrossSpaces() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.acrossSpaces
}

/**
 * fakePinFactory 追踪全部创建的桌面贴图替身窗口。
 */
type fakePinFactory struct {
	mu       sync.Mutex
	created  []*fakePinWindow
	dispatch func(func())
}

func (f *fakePinFactory) Factory() pin.WindowFactory {
	return func(opts mygo.WindowOptions) pin.NativeWindow {
		w := &fakePinWindow{
			opts:    opts,
			opacity: opts.Opacity,
			bounds: domain.Rect{
				Width:  float64(opts.Width),
				Height: float64(opts.Height),
			},
			dispatch: f.dispatch,
		}
		if opts.Position != nil {
			w.bounds.X = float64(opts.Position.X)
			w.bounds.Y = float64(opts.Position.Y)
		}
		f.mu.Lock()
		f.created = append(f.created, w)
		f.mu.Unlock()
		return w
	}
}

func (f *fakePinFactory) Latest() *fakePinWindow {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.created) == 0 {
		return nil
	}
	return f.created[len(f.created)-1]
}

// ==================== Iteration 1 完整保留测试 ====================

/**
 * TestAmberAppEndToEndLoop 验证完整 Iteration 1 端到端业务闭环：
 * 1. 临时目录真实 SQLite WAL + FTS5 + 3 个系统预置分组与媒体目录初始化；
 * 2. 剪贴板复制普通文本、代码、链接、色值、敏感凭证与 ConcealedType 密码，验证隐私拦截与分类入库；
 * 3. UI 列表实时刷新、真实 FTS5 全文搜索、空格速览临时显示敏感凭证与退出自动恢复掩码；
 * 4. 回车直接粘贴（已授权 AX）与无 AX 权限自动降级为仅复制并展示按需权限引导；
 * 5. 敏感凭证到期自动销毁与 UI 同步刷新；
 * 6. 严格断言 len(tt.Untracked()) == 0 且 len(tt.StaticEffects()) == 0。
 */
func TestAmberAppEndToEndLoop(t *testing.T) {
	dataDir := t.TempDir()
	fakeBridge := macbridge.NewFakeBridge()
	fakeBridge.SetAccessibility(true)
	fakeCapturer := maccapture.NewFakeCapturer()
	fakeRecognizer := macvision.NewFakeRecognizer()

	var clockMu sync.Mutex
	curTime := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curTime
	}
	advanceClock := func(d time.Duration) {
		clockMu.Lock()
		curTime = curTime.Add(d)
		clockMu.Unlock()
	}

	app, err := newAmberApp(amberAppOptions{
		DataDir:           dataDir,
		Bridge:            fakeBridge,
		Capturer:          fakeCapturer,
		Recognizer:        fakeRecognizer,
		DisablePasteDelay: true,
		Clock:             nowFn,
		UIDispatch:        func(fn func()) { fn() },
		SetOpenAtLogin:    func(bool) error { return nil },
	})
	if err != nil {
		t.Fatalf("初始化 amberApp 失败: %v", err)
	}
	defer app.Close()

	// 1. 验证本地资料库核心目录与预置分组已自动创建。
	for _, rel := range []string{
		"amberclipper.db",
		filepath.Join("media", "originals"),
		filepath.Join("media", "thumbnails"),
		filepath.Join("models", "ocr"),
	} {
		if _, statErr := os.Stat(filepath.Join(dataDir, rel)); statErr != nil {
			t.Fatalf("期望资料库路径 %s 存在，实际检查失败: %v", rel, statErr)
		}
	}
	if boards := app.state.Pinboards.Peek(); len(boards) != 3 {
		t.Fatalf("期望自动加载 3 个预置分组，实际 %d 个: %+v", len(boards), boards)
	}

	// 启动无窗口 UI 视图测试器。
	tt := mygoui.NewTester(amberui.PanelView(app.state), 1080, 780)
	defer tt.Close()

	ctx := context.Background()

	// 2. 模拟外部复制普通文本、代码、链接、色值、敏感凭证与 ConcealedType 密码。
	plainText := "会议纪要：AmberClipper 纯本地离线发布核对清单"
	codeSnippet := "package main\n\nfunc ResolveAmberTheme(dark bool) string {\n\tif dark {\n\t\treturn \"smoked_amber\"\n\t}\n\treturn \"warm_jade_amber\"\n}"
	linkText := "https://developer.apple.com/documentation/vision?lang=zh&utm_source=x&fbclid=track99"
	colorText := "#C98A2C"
	secretPlain := "sk-live-1234567890abcdef7a9f"
	concealedPass := "1PasswordMasterSecret!9988"

	fakeBridge.SimulateTextCopy(plainText, "", "com.apple.Notes", "Notes")
	if ev, pollErr := app.monitor.PollOnce(ctx); pollErr != nil || ev == nil {
		t.Fatalf("采集普通文本失败: ev=%+v err=%v", ev, pollErr)
	}
	advanceClock(time.Second)

	fakeBridge.SimulateTextCopy(codeSnippet, "", "com.microsoft.VSCode", "VSCode")
	if ev, pollErr := app.monitor.PollOnce(ctx); pollErr != nil || ev == nil || ev.Item.ContentType != domain.ContentTypeCode {
		t.Fatalf("采集代码片段失败: ev=%+v err=%v", ev, pollErr)
	}
	advanceClock(time.Second)

	fakeBridge.SimulateTextCopy(linkText, "", "com.apple.Safari", "Safari")
	if ev, pollErr := app.monitor.PollOnce(ctx); pollErr != nil || ev == nil || ev.Item.ContentType != domain.ContentTypeLink {
		t.Fatalf("采集链接失败: ev=%+v err=%v", ev, pollErr)
	}
	advanceClock(time.Second)

	fakeBridge.SimulateTextCopy(colorText, "", "com.figma.Desktop", "Figma")
	if ev, pollErr := app.monitor.PollOnce(ctx); pollErr != nil || ev == nil || ev.Item.ContentType != domain.ContentTypeColor {
		t.Fatalf("采集色值失败: ev=%+v err=%v", ev, pollErr)
	}
	advanceClock(time.Second)

	fakeBridge.SimulateConcealedCopy(concealedPass, "com.1password.1password", "1Password")
	if ev, pollErr := app.monitor.PollOnce(ctx); pollErr != nil || ev != nil {
		t.Fatalf("ConcealedType 敏感密码应被隐私拦截器跳过，实际 ev=%+v err=%v", ev, pollErr)
	}
	advanceClock(time.Second)

	fakeBridge.SimulateTextCopy(secretPlain, "", "com.apple.Terminal", "Terminal")
	evSecret, pollErr := app.monitor.PollOnce(ctx)
	if pollErr != nil || evSecret == nil || evSecret.Item.ContentType != domain.ContentTypeSecret || !evSecret.Item.IsSecret || evSecret.Item.ExpiresAt == nil {
		t.Fatalf("敏感凭证识别与到期时间设置异常: ev=%+v err=%v", evSecret, pollErr)
	}
	app.state.Now.Set(nowFn())

	tt.Advance(16 * time.Millisecond)

	items := app.state.Items.Peek()
	if len(items) != 5 {
		t.Fatalf("期望 UI 列表共有 5 条有效记录（拦截 ConcealedType 后），实际 %d 条", len(items))
	}
	for _, it := range items {
		if strings.Contains(it.ContentText, concealedPass) {
			t.Fatalf("被 ConcealedType 标记的密码泄漏进了历史记录: %+v", it)
		}
	}
	if tt.HasText(secretPlain) {
		t.Fatalf("敏感凭证未点击临时显示前不应暴露明文，当前渲染文本: %q", tt.Texts())
	}

	// 3. 空格速览临时显示敏感凭证（第 0 条即最新复制的敏感凭证）。
	if items[0].ContentType != domain.ContentTypeSecret {
		t.Fatalf("期望首条最新记录为敏感凭证，实际类型: %s", items[0].ContentType)
	}
	tt.Key(0, mygoui.KeySpace)
	if !app.state.QuickLookOpen.Peek() {
		t.Fatalf("按 Space 后应打开空格速览浮窗")
	}
	if tt.HasText(secretPlain) {
		t.Fatalf("打开敏感凭证速览时默认仍须保持星号遮挡")
	}
	if err := tt.Click("临时显示"); err != nil {
		t.Fatalf("点击敏感凭证「临时显示」失败: %v", err)
	}
	if !app.state.IsSecretRevealed(items[0].ID) || !tt.HasText(secretPlain) {
		t.Fatalf("点击「临时显示」后应在速览中展示明文 %q，当前文本: %q", secretPlain, tt.Texts())
	}
	tt.Key(0, mygoui.KeyEscape)
	if app.state.QuickLookOpen.Peek() {
		t.Fatalf("按 Esc 应关闭空格速览")
	}
	if app.state.IsSecretRevealed(items[0].ID) || tt.HasText(secretPlain) {
		t.Fatalf("退出速览后应自动清除敏感凭证临时明文标记")
	}

	// 4. FTS5 真实全文检索：直接打字搜索中文关键词命中普通文本记录。
	tt.Type("发布核对清单")
	tt.Advance(16 * time.Millisecond)
	filtered := app.state.Items.Peek()
	if len(filtered) != 1 || filtered[0].ContentText != plainText {
		t.Fatalf("期望 FTS5 搜索「发布核对清单」精准命中普通文本，实际命中 %d 条: %+v", len(filtered), filtered)
	}

	// 5. 在已授予辅助功能权限时按回车执行直接粘贴。
	fakeBridge.ResetCalls()
	fakeBridge.SetAccessibility(true)
	fakeBridge.SetFrontmostApp(macbridge.AppInfo{Name: "Notes", BundleID: "com.apple.Notes"})
	tt.Key(0, mygoui.KeyEnter)
	if fakeBridge.SimulatePasteCount() != 1 {
		t.Fatalf("已授权 AX 权限时按回车应执行 1 次模拟粘贴，实际 %d 次", fakeBridge.SimulatePasteCount())
	}

	// 6. 撤销辅助功能权限后再次按回车：必须平滑降级为仅复制，不报错，并展示权限引导与降级文案。
	fakeBridge.ResetCalls()
	fakeBridge.SetAccessibility(false)
	tt.Key(0, mygoui.KeyEnter)
	if fakeBridge.SimulatePasteCount() != 0 {
		t.Fatalf("无 AX 权限时不应触发 SimulatePaste，实际触发 %d 次", fakeBridge.SimulatePasteCount())
	}
	if fakeBridge.CallCount("WriteText") != 1 {
		t.Fatalf("无 AX 权限降级为仅复制时仍应将文本写入系统剪贴板，WriteText 次数=%d", fakeBridge.CallCount("WriteText"))
	}
	if app.state.PermissionGuideKind.Peek() != amberui.PermissionGuideAccessibility {
		t.Fatalf("降级后应按需展示辅助功能权限引导，实际: %q", app.state.PermissionGuideKind.Peek())
	}
	if gotToast := app.state.ToastMessage.Peek(); gotToast != clip.AccessibilityDegradedMessage() {
		t.Fatalf("降级提示文案不符，期望 %q，实际 %q", clip.AccessibilityDegradedMessage(), gotToast)
	}

	tt.Key(0, mygoui.KeyEscape)
	if app.state.PermissionGuideKind.Peek() != amberui.PermissionGuideNone {
		t.Fatalf("首次按 Esc 应关闭权限引导")
	}
	tt.Key(0, mygoui.KeyEscape)
	if len(app.state.Items.Peek()) != 5 {
		t.Fatalf("清空搜索后应恢复全部 5 条历史，实际 %d 条", len(app.state.Items.Peek()))
	}

	// 7. 推进时钟 95 秒触发敏感凭证到期销毁，验证数据库与 UI 同步移除该敏感凭证。
	advanceClock(95 * time.Second)
	res, err := app.expiry.PurgeOnce(ctx)
	if err != nil {
		t.Fatalf("执行敏感凭证到期清理失败: %v", err)
	}
	if res.Count != 1 {
		t.Fatalf("期望清理 1 条到期敏感凭证，实际清理 %d 条", res.Count)
	}
	tt.Advance(16 * time.Millisecond)
	if remaining := app.state.Items.Peek(); len(remaining) != 4 {
		t.Fatalf("敏感凭证销毁后 UI 列表应剩余 4 条记录，实际 %d 条", len(remaining))
	}

	assertNoUIReactiveLeaks(t, tt)
}

/**
 * TestAmberAppImageMediaAndSettingsWiring 验证图片落盘与去重、设置单次变更不反转以及快捷键/几何转换。
 */
func TestAmberAppImageMediaAndSettingsWiring(t *testing.T) {
	dataDir := t.TempDir()
	fakeBridge := macbridge.NewFakeBridge()
	fakeCapturer := maccapture.NewFakeCapturer()
	fakeRecognizer := macvision.NewFakeRecognizer()

	var loginCalls []bool
	app, err := newAmberApp(amberAppOptions{
		DataDir:           dataDir,
		Bridge:            fakeBridge,
		Capturer:          fakeCapturer,
		Recognizer:        fakeRecognizer,
		DisablePasteDelay: true,
		UIDispatch:        func(fn func()) { fn() },
		SetOpenAtLogin: func(enabled bool) error {
			loginCalls = append(loginCalls, enabled)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("初始化 amberApp 失败: %v", err)
	}
	defer app.Close()

	// 1. 验证剪贴板图片采集自动调用 MediaStore 落盘原图与缩略图，且重复复制命中去重。
	pngData := makeSamplePNG(t, 40, 24)
	fakeBridge.SimulateImageCopy(pngData, "com.apple.Preview", "Preview")
	ev1, err := app.monitor.PollOnce(context.Background())
	if err != nil || ev1 == nil || ev1.Deduped {
		t.Fatalf("首次采集图片失败: ev=%+v err=%v", ev1, err)
	}
	if ev1.Item.MediaOriginalPath == "" || ev1.Item.MediaThumbPath == "" {
		t.Fatalf("期望图片原图与缩略图均落盘，实际: %+v", ev1.Item)
	}
	if _, statErr := os.Stat(ev1.Item.MediaOriginalPath); statErr != nil {
		t.Fatalf("原图文件不存在: %v", statErr)
	}
	if _, statErr := os.Stat(ev1.Item.MediaThumbPath); statErr != nil {
		t.Fatalf("缩略图文件不存在: %v", statErr)
	}

	fakeBridge.SimulateImageCopy(pngData, "com.apple.Preview", "Preview")
	ev2, err := app.monitor.PollOnce(context.Background())
	if err != nil || ev2 == nil || !ev2.Deduped {
		t.Fatalf("重复复制相同图片应命中去重刷新: ev=%+v err=%v", ev2, err)
	}

	// 2. 验证通过 PanelState.UpdateSettings 切换开机自启只执行一次 mutate，不会发生二次取反。
	app.state.UpdateSettings(func(cfg *domain.AppSettings) {
		cfg.LaunchAtLogin = !cfg.LaunchAtLogin
	})
	if !app.settingsSvc.Current().LaunchAtLogin {
		t.Fatalf("切换开机自启后持久化配置应为 true")
	}
	if len(loginCalls) != 1 || !loginCalls[0] {
		t.Fatalf("期望 SetOpenAtLogin 被准确调用一次且参数为 true，实际: %+v", loginCalls)
	}

	// 3. 验证 Product.md 7.1 全部默认快捷键转换到 MyGo 加速器格式。
	accs := domainShortcutsToWindowAccelerators(domain.DefaultGlobalShortcuts())
	expected := map[window.ShortcutAction]string{
		window.ActionCaptureArea:      "Cmd+Shift+A",
		window.ActionCaptureRepeat:    "Cmd+Shift+D",
		window.ActionCaptureScroll:    "Alt+C",
		window.ActionCaptureOCR:       "Cmd+Shift+T",
		window.ActionPanelToggle:      "Cmd+Shift+V",
		window.ActionPastePlainLatest: "Cmd+Alt+Shift+V",
		window.ActionCursorQuickList:  "Alt+V",
		window.ActionPanelPinOrReset:  `Cmd+\`,
		window.ActionPinboardPrev:     "Cmd+[",
		window.ActionPinboardNext:     "Cmd+]",
	}
	for act, want := range expected {
		if got := accs[act]; got != want {
			t.Fatalf("快捷键 %s 转换不符，期望 %q，实际 %q", act, want, got)
		}
	}

	// 4. 验证窗口几何与 DockSnapshot 往返一致。
	snap := window.DockSnapshot{
		Edge:             window.DockRight,
		DisplayID:        2,
		Bounds:           window.Rect{X: 1060, Y: 40, Width: 380, Height: 820},
		FloatingWidth:    920,
		FloatingHeight:   580,
		SideWidth:        380,
		HorizontalHeight: 340,
		LayoutMode:       window.LayoutDrawerList,
	}
	geom := dockSnapshotToGeometry(snap)
	cfg := domain.DefaultAppSettings()
	cfg.DockEdge = geom.DockEdge
	cfg.WindowGeometry = geom
	restored := geometryToDockSnapshot(cfg)
	if restored.Edge != snap.Edge || restored.DisplayID != snap.DisplayID || restored.SideWidth != snap.SideWidth {
		t.Fatalf("DockSnapshot 往返转换不一致: got=%+v want=%+v", restored, snap)
	}
}

// ==================== Iteration 2 端到端集成测试 ====================

/**
 * TestIteration2PermissionInterceptionAndScrollHint 验证端到端权限静默拦截闭环：
 * 1. 未授予屏幕录制权限时分别触发区域截图、延时截图、重复上次截图与截图直出 OCR；
 * 2. 强制断言均静默拦截并展示 PermissionGuideScreenRecording，不打开空黑捕获遮罩窗或倒计时窗，不调用 CaptureDisplayFrame；
 * 3. 验证滚动长截图展示清晰的 P1 轻提示。
 */
func TestIteration2PermissionInterceptionAndScrollHint(t *testing.T) {
	dataDir := t.TempDir()
	fakeBridge := macbridge.NewFakeBridge()
	fakeCapturer := maccapture.NewFakeCapturer()
	fakeCapturer.SetScreenRecordingPermission(false)
	fakeRecognizer := macvision.NewFakeRecognizer()
	overlays := &fakeOverlayFactory{}

	app, err := newAmberApp(amberAppOptions{
		DataDir:              dataDir,
		Bridge:               fakeBridge,
		Capturer:             fakeCapturer,
		Recognizer:           fakeRecognizer,
		OverlayWindowFactory: overlays.Factory(),
		UIDispatch:           func(fn func()) { fn() },
	})
	if err != nil {
		t.Fatalf("初始化 amberApp 失败: %v", err)
	}
	defer app.Close()

	triggers := []struct {
		name string
		fn   func()
	}{
		{"区域截图", func() { app.state.Actions.OnTriggerScreenshot() }},
		{"滚动长截图", func() { app.state.Actions.OnTriggerScrollCapture() }},
		{"延时截图", func() { app.startDelayedCapture(3) }},
		{"重复上次截图", func() { app.startRepeatLastCapture() }},
		{"截图并离线 OCR", func() {
			app.startRegionCapture(domain.CaptureRequest{
				Mode:       domain.CaptureModeRegion,
				AutoRunOCR: true,
			})
		}},
	}

	for _, tc := range triggers {
		app.state.ClosePermissionGuide()
		tc.fn()
		if got := app.state.PermissionGuideKind.Peek(); got != amberui.PermissionGuideScreenRecording {
			t.Fatalf("%s 未授权时应弹出屏幕录制权限引导，实际=%q", tc.name, got)
		}
		if app.captureOverlayCtrl.IsOpen() || app.scrollOverlayCtrl.IsOpen() || app.countdownCtrl.IsOpen() {
			t.Fatalf("%s 未授权时禁止创建空黑遮罩窗、滚动窗或倒计时窗", tc.name)
		}
	}

	if overlays.Count() != 0 {
		t.Fatalf("未授权屏幕录制时不应创建任何叠加窗实例，实际创建 %d 个", overlays.Count())
	}
	if fakeCapturer.CallCount("CaptureDisplayFrame") != 0 {
		t.Fatalf("未授权屏幕录制时不应调用 CaptureDisplayFrame，实际调用 %d 次", fakeCapturer.CallCount("CaptureDisplayFrame"))
	}

	// 验证权限检测与主动请求回调透传。
	if app.state.Actions.OnCheckScreenRecording() {
		t.Fatalf("未授权时 OnCheckScreenRecording 应返回 false")
	}
	fakeCapturer.SetRequestPermissionResult(true)
	if !app.state.Actions.OnRequestScreenRecording() || !app.state.Actions.OnCheckScreenRecording() {
		t.Fatalf("请求屏幕录制权限通过后 OnCheckScreenRecording 应返回 true")
	}

	// 授权后触发滚动长截图应打开无边框透明叠加窗并应用局部穿透输入区。
	fakeCapturer.SetDisplays([]maccapture.DisplayInfo{
		{
			DisplayID:     "1",
			Label:         "主屏",
			LogicalBounds: maccapture.ScreenRect{X: 0, Y: 0, Width: 1280, Height: 800},
			PixelWidth:    1280,
			PixelHeight:   800,
			ScaleFactor:   1.0,
			IsPrimary:     true,
		},
	})
	app.state.Actions.OnTriggerScrollCapture()
	if !app.scrollOverlayCtrl.IsOpen() {
		t.Fatalf("授权后触发滚动长截图应打开滚动叠加窗")
	}
	if regs := app.scrollOverlayCtrl.InputRegion(); regs != nil {
		t.Fatalf("滚动叠加窗待开始态应保持全窗响应以便拖拽框选，实际 InputRegion=%+v", regs)
	}
	app.closeScrollCapture()
}

/**
 * TestIteration2RegionCaptureAnnotateAutoSaveRepeatAndDelayed 验证完整区域截图、标注合成、
 * 防回环入史、自动落盘、手动保存、重复上次选区复现、外接屏断开越界回退以及延时截图倒计时闭环。
 */
func TestIteration2RegionCaptureAnnotateAutoSaveRepeatAndDelayed(t *testing.T) {
	dataDir := t.TempDir()
	autoSaveDir := filepath.Join(t.TempDir(), "AutoScreenshots")
	manualSavePath := filepath.Join(t.TempDir(), "Manual", "shot.png")

	fakeBridge := macbridge.NewFakeBridge()
	fakeCapturer := maccapture.NewFakeCapturer()
	fakeCapturer.SetScreenRecordingPermission(true)
	fakeCapturer.SetDisplays([]maccapture.DisplayInfo{
		{
			DisplayID:     "1",
			Label:         "主屏 Retina",
			LogicalBounds: maccapture.ScreenRect{X: 0, Y: 0, Width: 800, Height: 600},
			PixelWidth:    1600,
			PixelHeight:   1200,
			ScaleFactor:   2.0,
			IsPrimary:     true,
		},
		{
			DisplayID:     "2",
			Label:         "外接副屏",
			LogicalBounds: maccapture.ScreenRect{X: 800, Y: 0, Width: 640, Height: 480},
			PixelWidth:    640,
			PixelHeight:   480,
			ScaleFactor:   1.0,
		},
	})
	fakeCapturer.SetCursorLocation(maccapture.CursorInfo{X: 200, Y: 200, DisplayID: "1"})
	fakeRecognizer := macvision.NewFakeRecognizer()

	uiq := newTestUIQueue()
	overlays := &fakeOverlayFactory{dispatch: uiq.Dispatch}
	pins := &fakePinFactory{dispatch: uiq.Dispatch}

	saveDialogCalls := 0
	app, err := newAmberApp(amberAppOptions{
		DataDir:               dataDir,
		Bridge:                fakeBridge,
		Capturer:              fakeCapturer,
		Recognizer:            fakeRecognizer,
		OverlayWindowFactory:  overlays.Factory(),
		PinWindowFactory:      pins.Factory(),
		CountdownTickInterval: 5 * time.Millisecond,
		UIDispatch:            uiq.Dispatch,
		SaveDialog: func(_ context.Context, _, _ string, _ domain.ImageFormat) (string, error) {
			saveDialogCalls++
			return manualSavePath, nil
		},
	})
	if err != nil {
		t.Fatalf("初始化 amberApp 失败: %v", err)
	}
	defer app.Close()

	// 开启复制截图后自动保存，并设置自定义保存目录。
	if _, err := app.settingsSvc.Update(context.Background(), func(cfg *domain.AppSettings) {
		cfg.AutoSaveScreenshot = true
		cfg.ScreenshotSaveDir = autoSaveDir
		cfg.ScreenshotFormat = domain.ImageFormatPNG
	}); err != nil {
		t.Fatalf("更新自动保存配置失败: %v", err)
	}
	uiq.Drain()

	// 1. 触发区域截图 -> 打开全屏冻结遮罩 -> 框选并添加矢量矩形与序号标注 -> 按复制完成。
	app.state.Actions.OnTriggerScreenshot()
	if !app.captureOverlayCtrl.IsOpen() {
		t.Fatalf("触发区域截图后应打开多屏捕获叠加窗")
	}
	app.mu.Lock()
	ovState := app.activeOverlayState
	app.mu.Unlock()
	if ovState == nil || ovState.Session == nil {
		t.Fatalf("期望捕获叠加窗持有活跃 CaptureOverlayState 与 Session")
	}

	ovState.Session.SetSelection(domain.Rect{X: 100, Y: 80, Width: 200, Height: 120})
	ovState.Session.Canvas().AddAnnotation(capture.Annotation{
		Type:        capture.ToolRect,
		Bounds:      domain.Rect{X: 12, Y: 12, Width: 80, Height: 50},
		Color:       "#DC2626",
		StrokeWidth: 4,
		Filled:      true,
	})
	ovState.Session.Canvas().AddAnnotation(capture.Annotation{
		Type:   capture.ToolStep,
		Bounds: domain.Rect{X: 110, Y: 30, Width: 28, Height: 28},
		Color:  "#D97706",
	})
	ovState.SyncFromSession()
	ovState.TriggerCopy()
	// 遮罩先于冻结帧弹出：此刻触发的复制会在画面补齐后自动执行。
	uiq.WaitUntil(t, 3*time.Second, "复制后关闭捕获遮罩窗", func() bool { return !app.captureOverlayCtrl.IsOpen() })
	uiq.Drain()

	// 验证主面板刷新且首条记录为 SourceTypeLocalScreenshot（2x Retina 逻辑 200x120 -> 物理 400x240）。
	items := app.state.Items.Peek()
	if len(items) != 1 {
		t.Fatalf("期望主面板刷新出 1 条本机截图记录，实际 %d 条", len(items))
	}
	shot := items[0]
	if shot.SourceType != domain.SourceTypeLocalScreenshot || shot.SourceApp != capture.DefaultSourceApp {
		t.Fatalf("本机截图元信息异常: sourceType=%s sourceApp=%s", shot.SourceType, shot.SourceApp)
	}
	if shot.ImageWidth != 400 || shot.ImageHeight != 240 {
		t.Fatalf("期望 Retina 2x 截图物理尺寸为 400x240，实际 %dx%d", shot.ImageWidth, shot.ImageHeight)
	}
	if _, statErr := os.Stat(shot.MediaOriginalPath); statErr != nil {
		t.Fatalf("截图原图未落盘: %v", statErr)
	}

	// 验证合成图像确实包含红色标注像素（非纯默认背景色）。
	savedBytes, err := os.ReadFile(shot.MediaOriginalPath)
	if err != nil {
		t.Fatalf("读取合成截图原图失败: %v", err)
	}
	decodedShot, err := png.Decode(bytes.NewReader(savedBytes))
	if err != nil {
		t.Fatalf("解码合成截图 PNG 失败: %v", err)
	}
	rVal, gVal, bVal, _ := decodedShot.At(50, 50).RGBA()
	if uint8(rVal>>8) < 180 || uint8(gVal>>8) > 80 || uint8(bVal>>8) > 80 {
		t.Fatalf("期望标注矩形位置 (50,50) 渲染为红色像素，实际 RGB=(%d,%d,%d)", uint8(rVal>>8), uint8(gVal>>8), uint8(bVal>>8))
	}

	// 验证 MarkSelfWrite 防回环：立即轮询剪贴板不得重复入库。
	if ev, pollErr := app.monitor.PollOnce(context.Background()); pollErr != nil || ev != nil {
		t.Fatalf("截图写入剪贴板后已登记防回环，监听轮询不应重复入库: ev=%+v err=%v", ev, pollErr)
	}

	// 验证自动保存目录已落地 .png 文件。
	entries, err := os.ReadDir(autoSaveDir)
	if err != nil || len(entries) != 1 || !strings.HasSuffix(entries[0].Name(), ".png") {
		t.Fatalf("期望自动保存目录生成 1 个 .png 文件，实际 entries=%v err=%v", entries, err)
	}

	// 2. 验证手动保存（S）走 SaveDialog 落盘。
	app.state.Actions.OnTriggerScreenshot()
	app.mu.Lock()
	ovSave := app.activeOverlayState
	app.mu.Unlock()
	ovSave.Session.SetSelection(domain.Rect{X: 50, Y: 50, Width: 100, Height: 80})
	ovSave.TriggerSave()
	uiq.WaitUntil(t, 3*time.Second, "画面定格后执行保存", func() bool { return !app.captureOverlayCtrl.IsOpen() })
	uiq.Drain()
	if saveDialogCalls != 1 {
		t.Fatalf("期望 SaveDialog 被调用 1 次，实际 %d 次", saveDialogCalls)
	}
	if _, statErr := os.Stat(manualSavePath); statErr != nil {
		t.Fatalf("手动保存截图未写入目标路径 %s: %v", manualSavePath, statErr)
	}

	// 3. 验证重复上次区域截图（直接复用原选区出图并写入剪贴板与统一资料库）。
	app.startRepeatLastCapture()
	uiq.Drain()
	if app.captureOverlayCtrl.IsOpen() {
		t.Fatalf("有效上次选区下重复截图应直接出图，不应弹出遮罩")
	}
	if !strings.Contains(app.state.ToastMessage.Peek(), "重复上次区域截图") {
		t.Fatalf("重复截图完成后应提示用户，实际 Toast=%q", app.state.ToastMessage.Peek())
	}

	// 4. 在外接副屏完成一次截图，随后模拟外接副屏断开，再执行重复上次区域截图 -> 应平滑回退至普通区域截图遮罩并 Toast 提示。
	fakeCapturer.SetCursorLocation(maccapture.CursorInfo{X: 900, Y: 120, DisplayID: "2"})
	app.state.Actions.OnTriggerScreenshot()
	app.mu.Lock()
	ovExt := app.activeOverlayState
	app.mu.Unlock()
	ovExt.Session.SetSelection(domain.Rect{X: 850, Y: 40, Width: 180, Height: 120})
	ovExt.TriggerCopy()
	uiq.WaitUntil(t, 3*time.Second, "副屏截图复制完成", func() bool { return !app.captureOverlayCtrl.IsOpen() })
	uiq.Drain()

	// 移除外接副屏 "2"，光标切回主屏 "1"。
	fakeCapturer.SetDisplays([]maccapture.DisplayInfo{
		{
			DisplayID:     "1",
			Label:         "主屏 Retina",
			LogicalBounds: maccapture.ScreenRect{X: 0, Y: 0, Width: 800, Height: 600},
			PixelWidth:    1600,
			PixelHeight:   1200,
			ScaleFactor:   2.0,
			IsPrimary:     true,
		},
	})
	fakeCapturer.SetCursorLocation(maccapture.CursorInfo{X: 200, Y: 200, DisplayID: "1"})
	app.startRepeatLastCapture()
	uiq.Drain()

	if !app.captureOverlayCtrl.IsOpen() {
		t.Fatalf("外接屏断开后重复上次截图应平滑回退打开普通区域截图遮罩")
	}
	if !strings.Contains(app.state.ToastMessage.Peek(), "回退") {
		t.Fatalf("断屏越界回退时应弹出 Toast 提示，实际=%q", app.state.ToastMessage.Peek())
	}
	app.closeCaptureOverlay()

	// 5. 验证延时截图（3 秒）：中途取消不进入截图；自然归零销毁倒计时窗并打开冻结遮罩。
	app.startDelayedCapture(3)
	if !app.countdownCtrl.IsOpen() {
		t.Fatalf("触发延时截图后应立即弹出倒计时胶囊小窗")
	}
	app.cancelDelayedCapture()
	uiq.Drain()
	if app.countdownCtrl.IsOpen() || app.captureOverlayCtrl.IsOpen() {
		t.Fatalf("取消延时截图后应销毁倒计时窗且不打开截图遮罩")
	}

	app.startDelayedCapture(2)
	uiq.WaitUntil(t, 2*time.Second, "延时截图归零后进入区域截图遮罩", func() bool {
		return app.captureOverlayCtrl.IsOpen() && !app.countdownCtrl.IsOpen()
	})
	app.closeCaptureOverlay()
}

/**
 * TestIteration2PixelColorPickerDirectCard 验证截图遮罩放大镜按 Q 像素取色闭环：
 * 采样精确像素色值 -> 防回环写入系统剪贴板 -> 直出标准 domain.ContentTypeColor 色值卡片 -> 刷新主面板列表。
 */
func TestIteration2PixelColorPickerDirectCard(t *testing.T) {
	dataDir := t.TempDir()
	fakeBridge := macbridge.NewFakeBridge()
	fakeCapturer := maccapture.NewFakeCapturer()
	fakeCapturer.SetScreenRecordingPermission(true)

	// 构造 400x300 1x 测试屏并在 (160, 120) 区域绘制标准暖玉琥珀主色 #C98A2C。
	disp := maccapture.DisplayInfo{
		DisplayID:     "1",
		Label:         "色彩验证屏",
		LogicalBounds: maccapture.ScreenRect{X: 0, Y: 0, Width: 400, Height: 300},
		PixelWidth:    400,
		PixelHeight:   300,
		ScaleFactor:   1.0,
		IsPrimary:     true,
	}
	rgba := make([]byte, 400*300*4)
	for y := 0; y < 300; y++ {
		for x := 0; x < 400; x++ {
			off := (y*400 + x) * 4
			rgba[off], rgba[off+1], rgba[off+2], rgba[off+3] = 0x20, 0x20, 0x20, 0xFF
			if x >= 140 && x <= 180 && y >= 100 && y <= 140 {
				rgba[off], rgba[off+1], rgba[off+2], rgba[off+3] = 0xC9, 0x8A, 0x2C, 0xFF
			}
		}
	}
	fakeCapturer.SetDisplays([]maccapture.DisplayInfo{disp})
	fakeCapturer.SetCursorLocation(maccapture.CursorInfo{X: 160, Y: 120, DisplayID: "1"})
	fakeCapturer.SetDisplayFrame("1", maccapture.CapturedDisplay{
		Display:   disp,
		ImageRGBA: rgba,
		Stride:    400 * 4,
	})

	uiq := newTestUIQueue()
	overlays := &fakeOverlayFactory{dispatch: uiq.Dispatch}
	app, err := newAmberApp(amberAppOptions{
		DataDir:              dataDir,
		Bridge:               fakeBridge,
		Capturer:             fakeCapturer,
		Recognizer:           macvision.NewFakeRecognizer(),
		OverlayWindowFactory: overlays.Factory(),
		UIDispatch:           uiq.Dispatch,
	})
	if err != nil {
		t.Fatalf("初始化 amberApp 失败: %v", err)
	}
	defer app.Close()

	app.state.Actions.OnTriggerScreenshot()
	app.mu.Lock()
	ovState := app.activeOverlayState
	app.mu.Unlock()
	if ovState == nil {
		t.Fatalf("期望区域截图遮罩状态已初始化")
	}
	uiq.WaitUntil(t, 3*time.Second, "冻结帧就绪", func() bool { return !ovState.Session.AwaitingFrame() })
	uiq.Drain()

	ttOverlay := mygoui.NewTester(amberui.CaptureOverlayView(ovState), 400, 300)
	defer ttOverlay.Close()

	ttOverlay.MoveTo(mygoui.Point{X: 160, Y: 120})
	ttOverlay.Key(0, mygoui.KeyQ)
	uiq.Drain()

	if app.captureOverlayCtrl.IsOpen() {
		t.Fatalf("放大镜按 Q 取色后应自动退出截图遮罩")
	}
	if ev, pollErr := app.monitor.PollOnce(context.Background()); pollErr != nil || ev != nil {
		t.Fatalf("取色写入剪贴板后应命中防回环不重复采集: ev=%+v err=%v", ev, pollErr)
	}

	items := app.state.Items.Peek()
	if len(items) != 1 {
		t.Fatalf("期望主面板刷新出 1 条标准色值卡片，实际 %d 条", len(items))
	}
	if items[0].ContentType != domain.ContentTypeColor || items[0].ContentText != "#C98A2C" {
		t.Fatalf("期望生成标准色值卡片 #C98A2C，实际 type=%s text=%q", items[0].ContentType, items[0].ContentText)
	}
	if items[0].SourceType != domain.SourceTypeLocalScreenshot {
		t.Fatalf("期望像素取色来源标记为本机截图，实际=%s", items[0].SourceType)
	}

	assertNoUIReactiveLeaks(t, ttOverlay)
}

/**
 * TestIteration2OCRWritebackFTS5AndQRCodes 验证离线 Vision OCR 全闭环：
 * 1. 历史截图触发 OnTriggerOCR -> 后台 goroutine 执行离线识别并回写 SQLite FTS5；
 * 2. 主面板立即呈现「已 OCR」，输入关键词「以文搜图」精准命中该截图卡片；
 * 3. 验证多二维码列表、默认关闭自动打开链接（不触发 OpenURL）、手动点击打开安全链接、拦截危险协议以及「存为纯文本卡片」。
 */
func TestIteration2OCRWritebackFTS5AndQRCodes(t *testing.T) {
	dataDir := t.TempDir()
	fakeBridge := macbridge.NewFakeBridge()
	fakeCapturer := maccapture.NewFakeCapturer()
	fakeCapturer.SetScreenRecordingPermission(true)
	fakeRecognizer := macvision.NewFakeRecognizer()

	const (
		ocrFullText = "琥珀剪贴板离线架构评审 2027\n核心关键字：零遥测离线引擎"
		safeQRURL   = "https://amberclipper.local/release-notes"
		plainQRText = "WIFI:T:WPA;S:AmberStudio;P:offline;;"
		unsafeQRURL = "javascript:alert(42)"
	)
	fakeRecognizer.SetRecognizeResult(macvision.RecognizeResult{
		FullText:   ocrFullText,
		Engine:     macvision.EngineAppleVision,
		DurationMs: 42,
		Blocks: []macvision.TextBlock{
			{
				Text:       "琥珀剪贴板离线架构评审 2027",
				Bounds:     macvision.NormalizedRect{X: 0.05, Y: 0.1, Width: 0.8, Height: 0.12},
				Confidence: 0.99,
			},
			{
				Text:       "核心关键字：零遥测离线引擎",
				Bounds:     macvision.NormalizedRect{X: 0.05, Y: 0.3, Width: 0.8, Height: 0.12},
				Confidence: 0.98,
			},
		},
	})
	fakeRecognizer.SetBarcodes([]macvision.BarcodeItem{
		{Payload: safeQRURL, Symbology: "qr"},
		{Payload: plainQRText, Symbology: "qr"},
		{Payload: unsafeQRURL, Symbology: "qr"},
	})

	uiq := newTestUIQueue()
	overlays := &fakeOverlayFactory{dispatch: uiq.Dispatch}

	app, err := newAmberApp(amberAppOptions{
		DataDir:              dataDir,
		Bridge:               fakeBridge,
		Capturer:             fakeCapturer,
		Recognizer:           fakeRecognizer,
		OverlayWindowFactory: overlays.Factory(),
		UIDispatch:           uiq.Dispatch,
	})
	if err != nil {
		t.Fatalf("初始化 amberApp 失败: %v", err)
	}
	defer app.Close()

	// 先存入一条历史截图记录。
	pngBytes := makeSamplePNG(t, 120, 80)
	fakeBridge.SimulateImageCopy(pngBytes, "com.apple.Preview", "Preview")
	ev, err := app.monitor.PollOnce(context.Background())
	if err != nil || ev == nil {
		t.Fatalf("前置写入历史图片失败: ev=%+v err=%v", ev, err)
	}
	uiq.Drain()
	screenshotItem := ev.Item

	// 确认配置默认关闭二维码自动打开链接。
	if app.settingsSvc.Current().QRCodeAutoOpenURL {
		t.Fatalf("期望 QRCodeAutoOpenURL 默认关闭")
	}

	ttPanel := mygoui.NewTester(amberui.PanelView(app.state), 1080, 780)
	defer ttPanel.Close()

	// 1. 触发 OnTriggerOCR，等待后台离线识别完成并切回 UI 主线程更新。
	fakeBridge.ResetCalls()
	app.state.Actions.OnTriggerOCR(screenshotItem)

	app.mu.Lock()
	ocrState := app.ocrState
	app.mu.Unlock()
	if ocrState == nil {
		t.Fatalf("触发 OnTriggerOCR 后应初始化可复用的 OCRWindowState")
	}

	uiq.WaitUntil(t, 3*time.Second, "后台离线 OCR 识别完成并刷新结果窗", func() bool {
		return !ocrState.Loading.Peek() && ocrState.Analysis.Peek().UpdatedClipID == screenshotItem.ID
	})
	ttPanel.Advance(16 * time.Millisecond)

	// 默认关闭 QRCodeAutoOpenURL，绝不应自动打开任何二维码链接。
	if gotURLs := fakeBridge.OpenedURLs(); len(gotURLs) != 0 {
		t.Fatalf("默认配置下不应自动打开二维码链接，实际打开=%v", gotURLs)
	}

	// 验证主面板立即呈现「已 OCR」，且数据库记录已回写 OCRText。
	if !ttPanel.HasText("已 OCR") {
		t.Fatalf("OCR 回写后主面板图片卡片应立即展示「已 OCR」，当前文本=%v", ttPanel.Texts())
	}

	// 2. 在主面板输入 OCR 关键词执行真实 SQLite FTS5「以文搜图」。
	ttPanel.Type("零遥测离线引擎")
	uiq.Drain()
	ttPanel.Advance(16 * time.Millisecond)

	hits := app.state.Items.Peek()
	if len(hits) != 1 || hits[0].ID != screenshotItem.ID {
		t.Fatalf("期望 FTS5 以文搜图精准命中原截图卡片 ID=%d，实际命中=%+v", screenshotItem.ID, hits)
	}

	// 3. 在 OCR 浮窗视图中验证编辑后复制、安全打开链接、屏蔽危险协议与「存为纯文本卡片」。
	ttOCR := mygoui.NewTester(amberui.OCRWindowView(ocrState), 680, 620)
	defer ttOCR.Close()

	if !ttOCR.HasText("Apple Vision") || !ttOCR.HasText(safeQRURL) || !ttOCR.HasText(plainQRText) {
		t.Fatalf("OCR 浮窗应完整展示引擎信息与二维码结果")
	}
	if _, foundUnsafeBtn := ttOCR.Find("打开链接-" + unsafeQRURL); foundUnsafeBtn {
		t.Fatalf("危险协议二维码不应渲染「打开链接」按钮")
	}
	if err := ttOCR.Click("打开链接-" + safeQRURL); err != nil {
		t.Fatalf("点击合法二维码「打开链接」失败: %v", err)
	}
	uiq.Drain()
	if opened := fakeBridge.OpenedURLs(); len(opened) != 1 || opened[0] != safeQRURL {
		t.Fatalf("期望手动打开安全二维码链接 %q，实际=%v", safeQRURL, opened)
	}

	// 编辑文本并点击「存为纯文本卡片」，验证生成新纯文本记录并刷新主面板列表。
	const editedText = "人工校对后的离线 OCR 纯文本摘要"
	ocrState.EditableText.Set(editedText)
	ttOCR.Frame()
	if err := ttOCR.Click("存为纯文本卡片"); err != nil {
		t.Fatalf("点击「存为纯文本卡片」失败: %v", err)
	}
	uiq.Drain()

	// 清空主面板搜索词并验证存在该纯文本卡片。
	app.state.ClearSearchAndFilters()
	uiq.Drain()
	allItems := app.state.Items.Peek()
	foundSavedCard := false
	for _, it := range allItems {
		if it.ContentType == domain.ContentTypeText && it.ContentText == editedText {
			foundSavedCard = true
			break
		}
	}
	if !foundSavedCard {
		t.Fatalf("点击「存为纯文本卡片」后应在统一资料库与主面板中看到新纯文本记录，当前列表=%+v", allItems)
	}

	// 4. 开启 QRCodeAutoOpenURL 后再次执行截图直出 OCR（⌘⇧T），验证仅自动打开合法 https 链接。
	fakeBridge.ResetCalls()
	if _, err := app.settingsSvc.Update(context.Background(), func(cfg *domain.AppSettings) {
		cfg.QRCodeAutoOpenURL = true
	}); err != nil {
		t.Fatalf("开启 QRCodeAutoOpenURL 失败: %v", err)
	}
	app.startRegionCapture(domain.CaptureRequest{
		Mode:       domain.CaptureModeRegion,
		AutoRunOCR: true,
	})
	app.mu.Lock()
	ovOCR := app.activeOverlayState
	app.mu.Unlock()
	ovOCR.Session.SetSelection(domain.Rect{X: 20, Y: 20, Width: 160, Height: 100})
	ovOCR.TriggerOCR()
	uiq.WaitUntil(t, 3*time.Second, "⌘⇧T 截图直出 OCR 完成", func() bool {
		return !ocrState.Loading.Peek() && len(fakeBridge.OpenedURLs()) == 1
	})
	if opened := fakeBridge.OpenedURLs(); len(opened) != 1 || opened[0] != safeQRURL {
		t.Fatalf("开启自动打开链接后应仅自动打开合法 https 链接，实际=%v", opened)
	}

	assertNoUIReactiveLeaks(t, ttPanel)
	assertNoUIReactiveLeaks(t, ttOCR)
}

/**
 * TestIteration2PinAnnotateSyncAndSettingsLinkage 验证桌面贴图编辑实时同步、历史图片二次标注覆盖/另存
 * 以及 PinAcrossSpaces / OnChooseScreenshotSaveDir / OnOpenDataDir / 主题热切换联动闭环。
 */
func TestIteration2PinAnnotateSyncAndSettingsLinkage(t *testing.T) {
	dataDir := t.TempDir()
	chosenSaveDir := filepath.Join(t.TempDir(), "PickedDir")

	fakeBridge := macbridge.NewFakeBridge()
	fakeCapturer := maccapture.NewFakeCapturer()
	fakeCapturer.SetScreenRecordingPermission(true)
	fakeCapturer.SetAllowNilWindow(true)
	fakeRecognizer := macvision.NewFakeRecognizer()

	overlays := &fakeOverlayFactory{}
	pins := &fakePinFactory{}

	app, err := newAmberApp(amberAppOptions{
		DataDir:              dataDir,
		Bridge:               fakeBridge,
		Capturer:             fakeCapturer,
		Recognizer:           fakeRecognizer,
		OverlayWindowFactory: overlays.Factory(),
		PinWindowFactory:     pins.Factory(),
		OpenDirDialog: func() (string, error) {
			return chosenSaveDir, nil
		},
		UIDispatch: func(fn func()) { fn() },
	})
	if err != nil {
		t.Fatalf("初始化 amberApp 失败: %v", err)
	}
	defer app.Close()

	// 存入一张基础历史图片记录。
	basePNG := makeSamplePNG(t, 120, 80)
	fakeBridge.SimulateImageCopy(basePNG, "com.apple.Preview", "Preview")
	ev, err := app.monitor.PollOnce(context.Background())
	if err != nil || ev == nil {
		t.Fatalf("写入测试图片记录失败: ev=%+v err=%v", ev, err)
	}
	origItem := ev.Item

	// 1. 历史图片触发 OnTriggerPinToScreen -> 创建桌面贴图 -> 二次编辑覆盖原卡片 -> 验证 UpdatePinImage 实时刷新。
	app.state.Actions.OnTriggerPinToScreen(origItem)
	activePins := app.pinMgr.ListPins()
	if len(activePins) != 1 || activePins[0].ClipItemID != origItem.ID {
		t.Fatalf("期望创建 1 个关联原历史卡片的桌面贴图，实际=%+v", activePins)
	}
	pinInfo := activePins[0]
	origPinBytes, ok := app.pinMgr.PinPNGData(pinInfo.PinID)
	if !ok || len(origPinBytes) == 0 {
		t.Fatalf("期望贴图持有原始 PNG 图像数据")
	}

	// 模拟点击贴图悬浮微条「编辑」打开二次标注画布，添加绿色实心矩形后点击「覆盖原卡片」。
	app.openPinSecondaryEditor(pinInfo, origPinBytes)
	app.mu.Lock()
	ed1 := app.editorState
	app.mu.Unlock()
	if ed1 == nil || ed1.Mode != amberui.CaptureModeImageEditor {
		t.Fatalf("期望以 CaptureModeImageEditor 打开贴图二次标注画布")
	}
	ed1.Session.Canvas().AddAnnotation(capture.Annotation{
		Type:        capture.ToolRect,
		Bounds:      domain.Rect{X: 10, Y: 10, Width: 50, Height: 40},
		Color:       "#16A34A",
		StrokeWidth: 3,
		Filled:      true,
	})
	ed1.TriggerOverwrite()

	afterOverwriteBytes, ok := app.pinMgr.PinPNGData(pinInfo.PinID)
	if !ok || bytes.Equal(origPinBytes, afterOverwriteBytes) {
		t.Fatalf("二次编辑覆盖保存后应调用 UpdatePinImage 实时刷新原贴图图像数据")
	}
	if len(app.state.Items.Peek()) != 1 || app.state.Items.Peek()[0].ID != origItem.ID {
		t.Fatalf("覆盖原卡片不应新增重复历史条目，当前列表=%+v", app.state.Items.Peek())
	}

	// 再次从贴图进入编辑，添加蓝色标注后选择「另存为新记录」：同步刷新原贴图并在历史新增记录。
	app.openPinSecondaryEditor(pinInfo, afterOverwriteBytes)
	app.mu.Lock()
	ed2 := app.editorState
	app.mu.Unlock()
	ed2.Session.Canvas().AddAnnotation(capture.Annotation{
		Type:        capture.ToolEllipse,
		Bounds:      domain.Rect{X: 40, Y: 20, Width: 50, Height: 40},
		Color:       "#2563EB",
		StrokeWidth: 3,
		Filled:      true,
	})
	ed2.TriggerSaveAsNew()

	afterSaveAsBytes, _ := app.pinMgr.PinPNGData(pinInfo.PinID)
	if bytes.Equal(afterOverwriteBytes, afterSaveAsBytes) {
		t.Fatalf("另存为新记录时也应同步刷新原贴图内容")
	}
	if len(app.state.Items.Peek()) != 2 {
		t.Fatalf("另存为新记录后历史列表应增长为 2 条，实际 %d 条", len(app.state.Items.Peek()))
	}

	// 验证贴图「复制」具备防回环能力。
	app.handlePinCopy(pinInfo, afterSaveAsBytes)
	if pollEv, pollErr := app.monitor.PollOnce(context.Background()); pollErr != nil || pollEv != nil {
		t.Fatalf("贴图复制写入剪贴板后应命中防回环，实际 ev=%+v err=%v", pollEv, pollErr)
	}

	// 2. 直接对历史卡片触发 OnTriggerAnnotate -> 覆盖原卡片与另存为新记录均工作正常。
	latestItem := app.state.Items.Peek()[0]
	app.state.Actions.OnTriggerAnnotate(latestItem)
	app.mu.Lock()
	edHist := app.editorState
	app.mu.Unlock()
	if edHist == nil || edHist.Mode != amberui.CaptureModeImageEditor {
		t.Fatalf("OnTriggerAnnotate 应打开历史图片二次标注画布")
	}
	edHist.Session.Canvas().AddAnnotation(capture.Annotation{
		Type:   capture.ToolStep,
		Bounds: domain.Rect{X: 20, Y: 20, Width: 24, Height: 24},
		Color:  "#DC2626",
	})
	edHist.TriggerSaveAsNew()
	if len(app.state.Items.Peek()) != 3 {
		t.Fatalf("历史卡片二次标注另存为新记录后应有 3 条记录，实际 %d 条", len(app.state.Items.Peek()))
	}

	// 3. 设置项联动验证：PinAcrossSpaces、OnChooseScreenshotSaveDir、OnOpenDataDir 与主题热切换。
	pinWin := pins.Latest()
	if pinWin == nil || !pinWin.AcrossSpaces() {
		t.Fatalf("贴图默认应遵循 PinAcrossSpaces=true")
	}
	app.state.UpdateSettings(func(cfg *domain.AppSettings) {
		cfg.PinAcrossSpaces = false
	})
	if pinWin.AcrossSpaces() {
		t.Fatalf("关闭 PinAcrossSpaces 后应同步更新活跃贴图跨空间状态为 false")
	}
	if lastAcross, has := fakeCapturer.LastPinAcrossSpaces(); !has || lastAcross {
		t.Fatalf("期望 ConfigurePinWindowSpaces 收到 acrossSpaces=false，实际 has=%v val=%v", has, lastAcross)
	}

	app.state.Actions.OnChooseScreenshotSaveDir()
	if gotDir := app.settingsSvc.Current().ScreenshotSaveDir; gotDir != chosenSaveDir {
		t.Fatalf("选择截图目录后设置应更新为 %q，实际=%q", chosenSaveDir, gotDir)
	}
	if gotUIDir := app.state.Settings.Peek().ScreenshotSaveDir; gotUIDir != chosenSaveDir {
		t.Fatalf("选择截图目录后 UI 响应式设置信号应同步更新为 %q，实际=%q", chosenSaveDir, gotUIDir)
	}

	app.state.Actions.OnOpenDataDir()
	revealed := fakeBridge.RevealedPaths()
	if len(revealed) != 1 || revealed[0] != dataDir {
		t.Fatalf("OnOpenDataDir 应调用 RevealInFinder(%q)，实际=%v", dataDir, revealed)
	}

	// 主题切换同步更新二级浮窗主题信号。
	app.state.ApplyThemePreset(domain.ThemePackCool, true)
	if gotID := app.secondaryTheme.Peek().ID; gotID != "pine_ink_sage" {
		t.Fatalf("切换主题后二级浮窗主题信号应同步为 pine_ink_sage，实际=%q", gotID)
	}
}

/**
 * makeSamplePNG 在内存中构造指定尺寸的合法测试 PNG 字节流。
 */
func makeSamplePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 201, G: 138, B: 44, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("编码测试 PNG 失败: %v", err)
	}
	return buf.Bytes()
}
