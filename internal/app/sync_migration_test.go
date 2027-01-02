/**
 * @file internal/app/sync_migration_test.go
 * @description 批次 4 应用级端到端测试：默认零网络、双实例经回环 WebDAV 同步、局域网配对、资料库迁移与界面不阻塞、
 * 资料库不可用时的启动分支、邻近上下文与语言切换。
 * 网络只使用回环地址与内存广播，钥匙串一律为内存替身，目录全部来自 t.TempDir()。
 */
package app

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"image/color"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/egoist/mygo"
	mygoui "github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/migration"
	"github.com/nishiki4love/AmberClipper/internal/storage"
	"github.com/nishiki4love/AmberClipper/internal/syncengine"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/internal/window"
	"github.com/nishiki4love/AmberClipper/modules/macbridge"
)

// ---------- 替身 ----------

/** memorySecrets 为内存钥匙串，测试不触碰系统钥匙串。 */
type memorySecrets struct {
	mu    sync.Mutex
	items map[string][]byte
	calls int
}

func (m *memorySecrets) Get(key string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	if v, ok := m.items[key]; ok {
		return bytes.Clone(v), nil
	}
	return nil, syncengine.ErrSecretNotFound
}

func (m *memorySecrets) Set(key string, value []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	if m.items == nil {
		m.items = map[string][]byte{}
	}
	m.items[key] = bytes.Clone(value)
	return nil
}

func (m *memorySecrets) Delete(key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	delete(m.items, key)
	return nil
}

func (m *memorySecrets) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

/** davServer 为只监听回环地址的内存 WebDAV 服务器，记录收到的全部字节与登录密码。 */
type davServer struct {
	*httptest.Server
	mu        sync.Mutex
	files     map[string][]byte
	dirs      map[string]bool
	wire      bytes.Buffer
	passwords map[string]bool
	requests  int
	password  string
	/** down 为 true 时以 503 拒绝全部请求。 */
	down bool
}

const davTestPassword = "webdav-password"

func newDAVServer(t *testing.T) *davServer {
	s := &davServer{
		files: map[string][]byte{}, dirs: map[string]bool{"/": true, "/dav": true},
		passwords: map[string]bool{}, password: davTestPassword,
	}
	s.Server = httptest.NewServer(http.HandlerFunc(s.handle))
	t.Cleanup(s.Close)
	return s
}

func (s *davServer) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests
}

func (s *davServer) set(fn func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn()
}

func (s *davServer) handle(w http.ResponseWriter, r *http.Request) {
	data, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests++
	fmt.Fprintf(&s.wire, "%s %s\n", r.Method, r.URL)
	for k, v := range r.Header {
		if k != "Authorization" {
			fmt.Fprintf(&s.wire, "%s: %v\n", k, v)
		}
	}
	s.wire.Write(data)
	_, pass, _ := r.BasicAuth()
	s.passwords[pass] = true
	name := strings.TrimRight(r.URL.Path, "/")
	_, exists := s.files[name]
	status := http.StatusCreated
	switch {
	case s.down:
		status = http.StatusServiceUnavailable
	case pass != s.password:
		status = http.StatusUnauthorized
	case r.Method == http.MethodGet && exists:
		_, _ = w.Write(s.files[name])
		return
	case r.Method == http.MethodGet:
		status = http.StatusNotFound
	case r.Method == http.MethodPut && !s.dirs[path.Dir(name)]:
		status = http.StatusConflict
	case r.Method == http.MethodPut && exists && r.Header.Get("If-None-Match") == "*":
		status = http.StatusPreconditionFailed
	case r.Method == http.MethodPut:
		s.files[name] = data
	case r.Method == http.MethodDelete:
		delete(s.files, name)
		delete(s.dirs, name)
		status = http.StatusNoContent
	case r.Method == "MKCOL" && s.dirs[name]:
		status = http.StatusMethodNotAllowed
	case r.Method == "MKCOL" && !s.dirs[path.Dir(name)]:
		status = http.StatusConflict
	case r.Method == "MKCOL":
		s.dirs[name] = true
	case r.Method == "MOVE" && exists:
		dst, err := url.Parse(r.Header.Get("Destination"))
		if err != nil {
			status = http.StatusBadRequest
			break
		}
		s.files[strings.TrimRight(dst.Path, "/")] = s.files[name]
		delete(s.files, name)
	case r.Method == "PROPFIND" && s.dirs[name]:
		s.list(w, name)
		return
	default:
		status = http.StatusNotFound
	}
	w.WriteHeader(status)
}

func (s *davServer) list(w http.ResponseWriter, name string) {
	var out bytes.Buffer
	out.WriteString(`<?xml version="1.0"?><D:multistatus xmlns:D="DAV:">`)
	entry := func(p, kind, size string) {
		out.WriteString("<D:response><D:href>")
		_ = xml.EscapeText(&out, []byte(p))
		fmt.Fprintf(&out, "</D:href><D:propstat><D:prop><D:resourcetype>%s</D:resourcetype><D:getcontentlength>%s</D:getcontentlength></D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>", kind, size)
	}
	entry(name+"/", "<D:collection/>", "")
	for d := range s.dirs {
		if path.Dir(d) == name && d != name {
			entry(d+"/", "<D:collection/>", "")
		}
	}
	for f, data := range s.files {
		if path.Dir(f) == name {
			entry(f, "", fmt.Sprint(len(data)))
		}
	}
	out.WriteString("</D:multistatus>")
	w.WriteHeader(http.StatusMultiStatus)
	_, _ = w.Write(out.Bytes())
}

/** fakeNetwork 以内存广播代替 UDP，TCP 只使用回环地址，并统计全部使用次数。 */
type fakeNetwork struct {
	bus  *fakeBus
	uses atomic.Int64
	/** open 为尚未关闭的监听与套接字数量。 */
	open atomic.Int64
}

type fakeBus struct {
	mu      sync.Mutex
	members map[*fakePacketConn]bool
}

type fakePacketConn struct {
	net.PacketConn
	network *fakeNetwork
	in      chan []byte
	closed  chan struct{}
	once    sync.Once
}

func (c *fakePacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	select {
	case data := <-c.in:
		return copy(p, data), &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1}, nil
	case <-c.closed:
		return 0, nil, net.ErrClosed
	}
}

func (c *fakePacketConn) WriteTo(p []byte, _ net.Addr) (int, error) {
	bus := c.network.bus
	bus.mu.Lock()
	defer bus.mu.Unlock()
	for m := range bus.members {
		select {
		case m.in <- bytes.Clone(p):
		default:
		}
	}
	return len(p), nil
}

func (c *fakePacketConn) Close() error {
	c.once.Do(func() {
		close(c.closed)
		c.network.open.Add(-1)
		c.network.bus.mu.Lock()
		delete(c.network.bus.members, c)
		c.network.bus.mu.Unlock()
	})
	return nil
}

type countedListener struct {
	net.Listener
	release func()
}

func (l countedListener) Close() error {
	l.release()
	return l.Listener.Close()
}

func (n *fakeNetwork) Listen() (net.Listener, error) {
	n.uses.Add(1)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	n.open.Add(1)
	return countedListener{l, sync.OnceFunc(func() { n.open.Add(-1) })}, nil
}

func (n *fakeNetwork) ListenBeacon() (net.PacketConn, error) {
	n.uses.Add(1)
	n.open.Add(1)
	c := &fakePacketConn{network: n, in: make(chan []byte, 64), closed: make(chan struct{})}
	n.bus.mu.Lock()
	n.bus.members[c] = true
	n.bus.mu.Unlock()
	return c, nil
}

func (n *fakeNetwork) BroadcastAddrs() []net.Addr {
	n.uses.Add(1)
	return []net.Addr{&net.UDPAddr{IP: net.IPv4bcast, Port: syncengine.DefaultBeaconPort}}
}

func (n *fakeNetwork) DialContext(ctx context.Context, addr string) (net.Conn, error) {
	n.uses.Add(1)
	return (&net.Dialer{}).DialContext(ctx, "tcp4", addr)
}

/** fakePower 允许用例触发唤醒与锁屏事件。 */
type fakePower struct{ resume, lock, unlock func() }

func (p *fakePower) OnResume(fn func()) func()       { p.resume = fn; return func() {} }
func (p *fakePower) OnLockScreen(fn func()) func()   { p.lock = fn; return func() {} }
func (p *fakePower) OnUnlockScreen(fn func()) func() { p.unlock = fn; return func() {} }

/** capturedShortcuts 记录全局快捷键回调，供用例模拟按下。 */
type capturedShortcuts struct {
	noopShortcutBackend
	mu       sync.Mutex
	handlers map[string]func()
}

func (c *capturedShortcuts) RegisterWith(acc string, _ mygo.GlobalShortcutOptions, fn func()) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.handlers[acc] = fn
	return nil
}

// ---------- 环境 ----------

type batch4Env struct {
	*batch3Env
	secrets   *memorySecrets
	power     *fakePower
	network   *fakeNetwork
	shortcuts *capturedShortcuts
	tray      *mygo.Menu
}

func newBatch4Env(t *testing.T, mutate func(*amberAppOptions)) *batch4Env {
	t.Helper()
	env := &batch4Env{
		secrets: &memorySecrets{}, power: &fakePower{},
		network:   &fakeNetwork{bus: &fakeBus{members: map[*fakePacketConn]bool{}}},
		shortcuts: &capturedShortcuts{handlers: map[string]func(){}},
	}
	env.batch3Env = newBatch3Env(t, func(o *amberAppOptions) {
		o.SyncSecrets, o.SyncNetwork, o.PowerEvents, o.ShortcutBackend = env.secrets, env.network, env.power, env.shortcuts
		o.SyncRetryBackoff = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
		o.NetworkFingerprint = func() string { return "test" }
		o.NetworkCheckInterval = 2 * time.Millisecond
		if mutate != nil {
			mutate(o)
		}
	})
	return env
}

/** waitAll 同时消费多个应用的界面队列直到条件成立。 */
func waitAll(t *testing.T, desc string, cond func() bool, envs ...*batch4Env) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		for _, e := range envs {
			e.uiq.Drain()
		}
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			var states []string
			for _, e := range envs {
				states = append(states, fmt.Sprintf("toast=%q status=%+v", e.app.state.ToastMessage.Peek(), e.app.state.Sync.Status.Peek()))
			}
			t.Fatalf("等待超时: %s\n%s", desc, strings.Join(states, "\n"))
		}
		time.Sleep(2 * time.Millisecond)
	}
}

const syncTestPassphrase = "correct horse battery"

/** connect 走设置页的真实动作启用 WebDAV 同步并等待测试结果。 */
func (e *batch4Env) connect(server *davServer, passphrase, password string) bool {
	e.t.Helper()
	y := e.app.state.Sync
	y.Actions.OnToggleEnabled(true)
	y.Actions.OnSelectTransport(domain.SyncTransportWebDAV)
	y.TestPhase.Set(amberui.SyncTestRunning)
	y.Actions.OnSubmitWebDAV(amberui.SyncWebDAVSubmission{
		URL: server.URL + "/dav", Username: "user", Password: password, Passphrase: passphrase, Test: true,
	})
	e.wait("连接测试结束", func() bool { return y.TestPhase.Peek() != amberui.SyncTestRunning })
	return y.TestPhase.Peek() == amberui.SyncTestPassed
}

/** syncRound 依次让各应用同步一轮。 */
func syncRound(t *testing.T, envs ...*batch4Env) {
	t.Helper()
	for _, e := range envs {
		if err := e.app.sync.engine.SyncNow(context.Background()); err != nil {
			t.Fatalf("同步失败: %v", err)
		}
		e.uiq.Drain()
	}
}

func (e *batch4Env) listed(text string) bool {
	return slices.ContainsFunc(e.app.state.Items.Peek(), func(it domain.ClipItem) bool { return it.ContentText == text })
}

// ---------- 1. 同步 ----------

/**
 * TestBatch4DefaultIsSilent 验证默认配置下没有任何连接、监听、广播与钥匙串访问；
 * 随后启用局域网确认计数有效，关闭后全部监听随即释放。
 */
func TestBatch4DefaultIsSilent(t *testing.T) {
	transport := &recordingTransport{}
	env := newBatch4Env(t, func(o *amberAppOptions) {
		o.SyncHTTPTransport = transport
		o.ModelHTTPClient = &http.Client{Transport: transport}
	})
	env.startWindows()
	y := env.app.state.Sync
	y.Actions.OnOpen()
	env.copyText("默认状态下的普通记录", "com.apple.Notes", "Notes")
	env.power.resume()
	env.power.lock()
	env.power.unlock()
	// 只打开总开关而没有选择传输方式，同样不应联网。
	y.Actions.OnToggleEnabled(true)
	time.Sleep(syncRestartDelay + 200*time.Millisecond)
	env.uiq.Drain()
	if n, m, k := transport.Count(), env.network.uses.Load(), env.secrets.count(); n != 0 || m != 0 || k != 0 {
		t.Fatalf("默认配置不应访问网络与钥匙串: http=%d lan=%d keychain=%d", n, m, k)
	}
	if exists(filepath.Join(env.dataDir, "sync_device.pem")) {
		t.Fatal("未启用局域网同步时不应生成设备身份")
	}

	y.Actions.OnSelectTransport(domain.SyncTransportLAN)
	env.wait("局域网同步启动", func() bool { return env.network.open.Load() == 2 && env.network.uses.Load() > 2 })
	if transport.Count() != 0 {
		t.Fatal("局域网同步不应产生 HTTP 请求")
	}
	y.Actions.OnToggleEnabled(false)
	env.wait("关闭后释放监听", func() bool {
		return env.network.open.Load() == 0 && env.app.sync.engine.Status().State == syncengine.StateStopped
	})
}

/** syncMaster 取得引擎内存中的组密钥底层切片，停止后即可确认它被原地清零。 */
func syncMaster(t *testing.T, app *amberApp) []byte {
	t.Helper()
	engine := reflect.ValueOf(app.sync.engine).Elem()
	master := engine.FieldByName("run").Elem().FieldByName("dav").Elem().FieldByName("keys").Elem().FieldByName("master")
	key := unsafe.Slice((*byte)(master.UnsafePointer()), master.Len())
	if len(key) == 0 || !slices.ContainsFunc(key, func(b byte) bool { return b != 0 }) {
		t.Fatal("同步运行时应持有非零组密钥")
	}
	return key
}

/**
 * TestBatch4TwoAppsSyncOverWebDAV 验证两个应用实例经回环 WebDAV 同步：内容与分组到达对方界面、删除传播、
 * 冲突副本可恢复、敏感凭证与私密内容从不出站，以及锁屏与退出清零密钥。
 */
func TestBatch4TwoAppsSyncOverWebDAV(t *testing.T) {
	server := newDAVServer(t)
	a, b := newBatch4Env(t, nil), newBatch4Env(t, nil)
	a.startWindows()
	b.startWindows()

	const shared, doomed, edited = "amber-shared-note-7731", "amber-doomed-note-7732", "amber-edited-note-7733"
	const privateText, secretText = "amber-private-needle-7734", "ghp_1234567890abcdefghijklmnopqrstuvwxyz"
	for _, text := range []string{shared, doomed, edited, privateText, secretText} {
		a.copyText(text, "com.apple.Notes", "Notes")
	}
	if !a.rowByText(secretText).IsSecret {
		t.Fatal("测试样本应被识别为敏感凭证")
	}
	board, _ := a.createPrivate("保险箱", "vault-passphrase")
	a.app.state.AssignItemsToPinboard([]domain.ClipItem{a.rowByText(privateText)}, board.ID)
	a.waitToast("归入「保险箱」")
	a.app.state.PinboardEditor.OpenSpec(amberui.PinboardEditorSpec{Name: "同步分组", Mode: amberui.PinboardModeManual})
	a.app.state.PinboardEditor.Save()
	a.uiq.Drain()

	if !a.connect(server, syncTestPassphrase, davTestPassword) {
		t.Fatalf("A 连接失败: %s", a.app.state.Sync.TestMessage.Peek())
	}
	if b.connect(server, "another wrong passphrase", davTestPassword) || b.listed(shared) {
		t.Fatal("口令错误时不应连接成功，也不应取得内容")
	}
	if !b.connect(server, syncTestPassphrase, davTestPassword) {
		t.Fatalf("B 连接失败: %s", b.app.state.Sync.TestMessage.Peek())
	}
	waitAll(t, "内容出现在 B 的列表", func() bool { return b.listed(shared) && b.listed(doomed) && b.listed(edited) }, a, b)
	if b.board("同步分组").ID == 0 || b.board("保险箱").ID != 0 {
		t.Fatalf("普通分组应同步，私密分组不应出现: A=%+v B=%+v %+v", a.board("同步分组"), b.board("同步分组"), b.board("保险箱"))
	}
	b.wait("B 的界面出现分组", func() bool {
		return slices.ContainsFunc(b.app.state.Pinboards.Peek(), func(p domain.Pinboard) bool { return p.Name == "同步分组" })
	})
	b.wait("凭证保存状态", func() bool { return b.app.state.Sync.PassphraseSaved.Peek() })
	for _, row := range b.rows() {
		if row.IsSecret || row.IsEncrypted || strings.Contains(row.ContentText, "ghp_") || strings.Contains(row.ContentText, "private-needle") {
			t.Fatalf("B 不应收到敏感或私密内容: %+v", row)
		}
	}

	// 删除传播，正在查看的速览随之关闭。
	b.app.state.OpenQuickLook(b.rowByText(doomed))
	a.app.state.Actions.OnDelete(a.rowByText(doomed))
	syncRound(t, a, b)
	waitAll(t, "删除传播到 B", func() bool { return !b.listed(doomed) && !b.app.state.QuickLookOpen.Peek() }, a, b)

	// 两端同时修改同一条记录，落败的版本进入冲突副本，恢复后与胜出版本并存。
	rowA, rowB := a.rowByText(edited), b.rowByText(edited)
	a.app.state.Actions.OnEditSave(rowA, "A 的版本", "amber-version-A")
	b.app.state.Actions.OnEditSave(rowB, "B 的版本", "amber-version-B")
	syncRound(t, a, b, a, b)
	var holder *batch4Env
	waitAll(t, "冲突副本出现", func() bool {
		for _, e := range []*batch4Env{a, b} {
			if len(e.app.state.Sync.Conflicts.Peek()) == 1 {
				holder = e
			}
		}
		return holder != nil
	}, a, b)
	if va, vb := a.row(rowA.ID).ContentText, b.row(rowB.ID).ContentText; va != vb {
		t.Fatalf("同步后两端应一致: A=%q B=%q", va, vb)
	}
	lost := holder.app.state.Sync.Conflicts.Peek()[0]
	holder.app.state.Sync.Actions.OnRestoreConflict(lost.ID)
	holder.waitToast("已把冲突副本恢复")
	holder.wait("恢复的内容回到列表", func() bool {
		return holder.listed("amber-version-A") && holder.listed("amber-version-B") && len(holder.app.state.Sync.Conflicts.Peek()) == 0
	})

	server.mu.Lock()
	wire := bytes.Clone(server.wire.Bytes())
	server.mu.Unlock()
	for _, needle := range []string{
		shared, edited, privateText, secretText, "amber-version", "同步分组", "保险箱", "Notes",
		syncTestPassphrase, davTestPassword, a.dataDir,
	} {
		if bytes.Contains(wire, []byte(needle)) {
			t.Errorf("出站内容中出现明文 %q", needle)
		}
	}
	for name, env := range map[string]*batch4Env{"A": a, "B": b} {
		if hits := env.filesContaining([]byte(syncTestPassphrase), []byte(davTestPassword)); len(hits) > 0 {
			t.Errorf("%s 的资料库中出现同步凭证: %v", name, hits)
		}
	}

	// 锁屏停止同步并清零密钥，解锁后从钥匙串恢复，不需要重新输入。
	key := syncMaster(t, a.app)
	a.power.lock()
	a.wait("锁屏后停止", func() bool { return a.app.sync.engine.Status().State == syncengine.StateStopped })
	// 引擎先报告停止再清零，取得启停锁说明收尾已经完成。
	a.app.sync.opMu.Lock()
	a.app.sync.opMu.Unlock() //nolint:staticcheck // 只用于等待
	assertZeroed(t, key, "锁屏")
	a.power.unlock()
	a.wait("解锁后恢复", func() bool {
		return a.app.state.Sync.Status.Peek().Phase == amberui.SyncPhaseIdle && a.app.sync.engine.Status().State == syncengine.StateIdle
	})
	syncRound(t, a)
	key = syncMaster(t, a.app)
	a.app.Close()
	assertZeroed(t, key, "退出")
}

/**
 * TestBatch4SyncSettingsApplyLive 验证更换服务器时旧密码不会发给新服务器、单独更换密码会保存、
 * 修改设置不需要重新输入口令，关闭后不再联网。
 */
func TestBatch4SyncSettingsApplyLive(t *testing.T) {
	oldServer, newServer := newDAVServer(t), newDAVServer(t)
	env := newBatch4Env(t, nil)
	env.startWindows()
	env.copyText("amber-live-settings", "com.apple.Notes", "Notes")
	if !env.connect(oldServer, syncTestPassphrase, davTestPassword) {
		t.Fatal("首次连接失败")
	}
	newServer.password = "second-password"
	y := env.app.state.Sync
	// 密码留空表示沿用，但沿用的是另一台服务器的密码，必须拒绝。
	if env.connect(newServer, syncTestPassphrase, "") || !strings.Contains(y.TestMessage.Peek(), "重新填写 WebDAV 密码") {
		t.Fatalf("更换服务器时应要求重新填写密码: %s", y.TestMessage.Peek())
	}
	time.Sleep(syncRestartDelay + 100*time.Millisecond)
	if n := newServer.count(); n != 0 {
		t.Fatalf("重新填写密码之前不应访问新服务器: %d 个请求", n)
	}
	// 新服务器上没有同步空间，确认后沿用刚输入的口令与密码重建，不需要再填一遍。
	if env.connect(newServer, syncTestPassphrase, "second-password") || !y.Status.Peek().RemoteMissing {
		t.Fatalf("新服务器没有同步空间时应请用户确认: %s", y.TestMessage.Peek())
	}
	y.Actions.OnRecreateRemote()
	env.waitToast("已重建同步空间")
	newServer.set(func() {
		if newServer.passwords[davTestPassword] {
			t.Error("旧服务器的密码不应发给新服务器")
		}
		newServer.password = "third-password"
	})

	// 口令留空表示沿用钥匙串，只更换密码。
	if !env.connect(newServer, "", "third-password") {
		t.Fatalf("单独更换密码失败: %s", env.app.state.Sync.TestMessage.Peek())
	}
	env.wait("新密码写入钥匙串", func() bool {
		env.secrets.mu.Lock()
		defer env.secrets.mu.Unlock()
		return string(env.secrets.items["sync-webdav-password"]) == "third-password"
	})
	before := newServer.count()
	env.app.state.Sync.Actions.OnSetInterval(5)
	env.wait("修改间隔后重启并同步", func() bool {
		return newServer.count() > before && env.app.sync.engine.Status().State == syncengine.StateIdle
	})
	if got := env.app.state.Sync.Status.Peek(); got.Phase != amberui.SyncPhaseIdle || got.Error != "" {
		t.Fatalf("重启后应恢复正常: %+v", got)
	}

	env.app.state.Sync.Actions.OnToggleEnabled(false)
	env.wait("关闭同步", func() bool { return env.app.sync.engine.Status().State == syncengine.StateStopped })
	// 引擎先报告停止再等待在途请求退出，取得启停锁说明已经全部结束。
	env.app.sync.opMu.Lock()
	before = newServer.count()
	env.app.sync.opMu.Unlock()
	env.power.resume()
	time.Sleep(100 * time.Millisecond)
	if got := newServer.count(); got != before {
		t.Fatalf("关闭后仍有 %d 个请求", got-before)
	}
}

/**
 * TestBatch4SyncRetriesAfterNetworkChange 验证唤醒与网络变化后自动重试；账号被拒时不反复尝试，避免账号被锁定。
 */
func TestBatch4SyncRetriesAfterNetworkChange(t *testing.T) {
	server := newDAVServer(t)
	var fingerprint atomic.Value
	fingerprint.Store("wifi-1")
	env := newBatch4Env(t, func(o *amberAppOptions) {
		o.NetworkFingerprint = func() string { return fingerprint.Load().(string) }
	})
	env.startWindows()
	if !env.connect(server, syncTestPassphrase, davTestPassword) {
		t.Fatal("连接失败")
	}
	status := func() amberui.SyncStatus { return env.app.state.Sync.Status.Peek() }
	// 引擎把重叠的请求排成队列，先等它们全部结束，后面的请求才能确定来自被测的触发源。
	quiet := func() {
		t.Helper()
		last, since := server.count(), time.Now()
		env.wait("同步活动结束", func() bool {
			if n := server.count(); n != last || env.app.sync.engine.Status().State == syncengine.StateSyncing {
				last, since = n, time.Now()
			}
			return time.Since(since) > 150*time.Millisecond
		})
	}
	quiet()
	for _, trigger := range []struct {
		name string
		fire func()
	}{
		{"系统唤醒", func() { env.power.resume() }},
		{"网络变化", func() { fingerprint.Store("wifi-2") }},
	} {
		server.set(func() { server.down = true })
		env.app.state.Sync.Actions.OnSyncNow()
		env.wait("服务器不可用时显示失败", func() bool { return status().Phase == amberui.SyncPhaseFailed && status().Error != "" })
		quiet()
		server.set(func() { server.down = false })
		trigger.fire()
		env.wait(trigger.name+"后恢复", func() bool { return status().Phase == amberui.SyncPhaseIdle })
		quiet()
	}

	server.set(func() { server.password = "changed-elsewhere" })
	env.app.state.Sync.Actions.OnSyncNow()
	env.wait("账号被拒", func() bool {
		return env.app.sync.engine.Status().State == syncengine.StateBlocked && strings.Contains(status().Error, "拒绝登录")
	})
	quiet()
	before := server.count()
	env.power.resume()
	fingerprint.Store("wifi-3")
	time.Sleep(150 * time.Millisecond)
	if got := server.count(); got != before {
		t.Fatalf("账号被拒后不应自动重试，多出 %d 个请求", got-before)
	}
}

/**
 * TestBatch4RecreateRemoteNeedsPassphrase 验证服务器空间消失时提示重建，没有重新填写口令不会执行，填写后恢复上传。
 */
func TestBatch4RecreateRemoteNeedsPassphrase(t *testing.T) {
	server := newDAVServer(t)
	env := newBatch4Env(t, nil)
	env.startWindows()
	env.copyText("amber-recreate", "com.apple.Notes", "Notes")
	if !env.connect(server, syncTestPassphrase, davTestPassword) {
		t.Fatal("连接失败")
	}
	server.set(func() { server.files, server.dirs = map[string][]byte{}, map[string]bool{"/": true, "/dav": true} })
	y := env.app.state.Sync
	y.Actions.OnSyncNow()
	env.wait("提示同步空间消失", func() bool { return y.Status.Peek().RemoteMissing })

	y.Actions.OnRecreateRemote()
	env.wait("没有填写口令时提示", func() bool { return y.FormError.Peek() != "" })
	y.PassphraseDraft.Set("a brand new passphrase")
	y.PassphraseConfirmDraft.Set("a brand new passphrase")
	y.Actions.OnRecreateRemote()
	env.waitToast("已重建同步空间")
	if y.PassphraseDraft.Peek() != "" || y.Status.Peek().RemoteMissing {
		t.Fatal("重建后应清空口令草稿并恢复正常状态")
	}
	server.set(func() {
		if len(server.files) == 0 {
			t.Error("重建后应重新上传内容")
		}
	})
}

/**
 * TestBatch4LANPairingThroughSettings 验证两个应用经设置页动作完成局域网配对与同步，
 * 对方发起时自动呈现配对码，撤销后不再同步。
 */
func TestBatch4LANPairingThroughSettings(t *testing.T) {
	a, b := newBatch4Env(t, nil), newBatch4Env(t, nil)
	b.network.bus = a.network.bus
	a.startWindows()
	b.startWindows()
	a.copyText("amber-lan-note", "com.apple.Notes", "Notes")
	for name, e := range map[string]*batch4Env{"书房": a, "客厅": b} {
		e.app.state.Sync.Actions.OnSetDeviceName(name)
		e.app.state.Sync.Actions.OnSelectTransport(domain.SyncTransportLAN)
		e.app.state.Sync.Actions.OnToggleEnabled(true)
	}
	ya, yb := a.app.state.Sync, b.app.state.Sync
	waitAll(t, "两台设备启动", func() bool {
		return a.app.sync.engine.Status().State != syncengine.StateStopped && b.app.sync.engine.Status().State != syncengine.StateStopped
	}, a, b)
	yb.Actions.OnSetPairingWindow(true)
	var target amberui.SyncDiscoveredDevice
	waitAll(t, "A 发现客厅", func() bool {
		for _, d := range ya.Discovered.Peek() {
			if d.Name == "客厅" {
				target = d
			}
		}
		return target.DeviceID != "" && yb.PairingWindow.Peek()
	}, a, b)

	pair := func() {
		ya.Pairing.Set(amberui.SyncPairing{Phase: amberui.SyncPairingConnecting, DeviceID: target.DeviceID, DeviceName: target.Name})
		ya.Actions.OnStartPairing(target.DeviceID)
		waitAll(t, "两端显示配对码", func() bool {
			return ya.Pairing.Peek().Phase == amberui.SyncPairingCompare && yb.Pairing.Peek().Phase == amberui.SyncPairingCompare
		}, a, b)
	}
	pair()
	pa, pb := ya.Pairing.Peek(), yb.Pairing.Peek()
	if pa.Code != pb.Code || pa.Incoming || !pb.Incoming || pb.DeviceName != "书房" {
		t.Fatalf("配对信息不符: A=%+v B=%+v", pa, pb)
	}
	if !b.app.state.SettingsOpen.Peek() || b.app.state.SettingsTab.Peek() != amberui.SettingsTabSync {
		t.Fatal("收到配对请求时应自动打开同步设置页，否则用户看不到配对码")
	}
	// 拒绝一次后可以重新发起。
	yb.Actions.OnCancelPairing("")
	waitAll(t, "A 显示配对失败", func() bool { return ya.Pairing.Peek().Phase == amberui.SyncPairingFailed }, a, b)
	pair()
	ya.Actions.OnConfirmPairing("")
	yb.Actions.OnConfirmPairing("")
	waitAll(t, "配对完成", func() bool {
		return len(ya.Peers.Peek()) == 1 && len(yb.Peers.Peek()) == 1 && ya.Pairing.Peek().Phase == amberui.SyncPairingNone
	}, a, b)

	yb.Actions.OnSyncNow()
	waitAll(t, "内容到达客厅", func() bool { return b.listed("amber-lan-note") }, a, b)

	ya.Actions.OnRevokePeer(ya.Peers.Peek()[0].DeviceID)
	waitAll(t, "撤销配对", func() bool { return len(ya.Peers.Peek()) == 0 }, a, b)
	a.copyText("amber-after-revoke", "com.apple.Notes", "Notes")
	_ = b.app.sync.engine.SyncNow(context.Background())
	b.uiq.Drain()
	if b.listed("amber-after-revoke") {
		t.Fatal("撤销后不应继续同步")
	}
}

// ---------- 2. 资料库迁移 ----------

/** migrate 在真实弹窗里点击开始，并等待结果页。 */
func (e *batch4Env) migrate(target string) amberui.StorageMigrationPhase {
	e.t.Helper()
	e.beginMigration(target)
	return e.migrationResult()
}

func (e *batch4Env) beginMigration(target string) {
	e.t.Helper()
	m := e.app.state.StorageMigration
	if !m.RequestMigration(target) {
		e.t.Fatal("没有打开确认页")
	}
	tt := mygoui.NewTester(func() { amberui.StorageMigrationOverlay(m) }, 944, 656)
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("开始移动"); err != nil {
		e.t.Fatalf("点击开始移动: %v", err)
	}
	if !m.Running() || !e.app.migrating() {
		e.t.Fatal("点击开始后应立即进入迁移")
	}
}

func (e *batch4Env) migrationResult() amberui.StorageMigrationPhase {
	e.t.Helper()
	m := e.app.state.StorageMigration
	e.wait("迁移结束", func() bool { return !m.Running() })
	return m.Progress.Peek().Phase
}

/**
 * TestBatch4MigrationKeepsEverythingWorking 验证迁移之后采集、检索、私密分组、看图与同步继续工作，
 * 旧数据经确认后移除，重启后仍使用新位置。
 */
func TestBatch4MigrationKeepsEverythingWorking(t *testing.T) {
	server := newDAVServer(t)
	env := newBatch4Env(t, func(o *amberAppOptions) { o.PollInterval = 5 * time.Millisecond })
	app, st := env.app, env.app.state
	oldDir, target := env.dataDir, filepath.Join(t.TempDir(), "新位置", "AmberClipper")
	env.startWindows()

	env.copyText("amber-before-migration", "com.apple.Notes", "Notes")
	plain := env.copyImage(color.NRGBA{R: 200, A: 255}, 40)
	private := env.copyImage(color.NRGBA{B: 200, A: 255}, 52)
	board, _ := env.createPrivate("保险箱", "vault-passphrase")
	st.AssignItemsToPinboard([]domain.ClipItem{private}, board.ID)
	env.waitToast("归入「保险箱」")
	if !env.connect(server, syncTestPassphrase, davTestPassword) {
		t.Fatal("同步连接失败")
	}
	app.openImageViewer([]domain.ClipItem{plain}, 0)
	pin, err := app.pinMgr.PinClipItem(app.ctx, plain, domain.PinWindowOptions{})
	if err != nil {
		t.Fatal(err)
	}
	dek, group := env.sessionKey(board.ID), syncMaster(t, app)
	st.SelectPinboard(0)
	env.uiq.Drain()

	if phase := env.migrate(target); phase != amberui.StorageMigrationDone {
		t.Fatalf("迁移结果=%s 原因=%s", phase, st.StorageMigration.Error.Peek())
	}
	assertZeroed(t, dek, "迁移前锁定私密分组")
	assertZeroed(t, group, "迁移前停止同步")
	if app.store.BaseDir() != target || st.StorageMigration.CurrentDir.Peek() != target {
		t.Fatalf("应使用新位置: store=%s ui=%s", app.store.BaseDir(), st.StorageMigration.CurrentDir.Peek())
	}
	if got := app.modelMgr.ModelsDir(); !strings.HasPrefix(got, target) {
		t.Fatalf("模型目录没有跟随: %s", got)
	}

	// 后台监听自行恢复，不需要用例主动采集。
	env.bridge.SimulateTextCopy("amber-after-migration", "", "com.apple.Notes", "Notes")
	env.wait("迁移后继续采集", func() bool { return env.listed("amber-after-migration") })
	st.Query.Set("before-migration")
	st.TriggerReload()
	env.wait("迁移后全文检索", func() bool { return len(st.Items.Peek()) == 1 && env.listed("amber-before-migration") })
	st.ClearSearchAndFilters()
	env.uiq.Drain()

	// 看图窗与贴图跟到新目录，窗口重新出现。
	viewer := app.viewerState
	shown, ok := viewer.CurrentItem()
	if !ok || !strings.HasPrefix(shown.MediaOriginalPath, target) || !exists(shown.MediaOriginalPath) || !app.viewerWin.IsVisible() {
		t.Fatalf("看图窗路径没有更新: %+v visible=%v", shown, app.viewerWin.IsVisible())
	}
	app.openPinSecondaryEditor(pin, nil)
	if app.editorState == nil {
		t.Fatal("迁移后贴图应能打开二次标注")
	}
	app.closeImageEditorWindow()

	// 私密分组解锁后仍能解密图片。
	st.SelectPinboard(board.ID)
	env.uiq.Drain()
	env.unlock("vault-passphrase")
	env.wait("解锁后看到私密图片", func() bool { return len(st.Items.Peek()) == 1 })
	png, err := app.loadEncryptedMedia(st.Items.Peek()[0], encryptedMediaOriginal)
	if err != nil || !bytes.Equal(png, markedPNG(t, color.NRGBA{B: 200, A: 255}, 52)) {
		t.Fatalf("私密图片解密不一致: err=%v len=%d", err, len(png))
	}
	env.wait("同步恢复", func() bool { return app.sync.engine.Status().State == syncengine.StateIdle })
	syncRound(t, env)

	// 移除旧数据只删除资料库文件，引导文件保留。
	if !exists(filepath.Join(oldDir, storage.DefaultDatabaseFileName)) {
		t.Fatal("移除之前旧数据应保留")
	}
	st.StorageMigration.Actions.OnRemoveOldData(oldDir)
	env.wait("移除旧数据", func() bool { return st.StorageMigration.OldDataRemoved.Peek() })
	if exists(filepath.Join(oldDir, storage.DefaultDatabaseFileName)) || !exists(filepath.Join(oldDir, storage.BootstrapFileName)) {
		t.Fatal("应删除旧数据库并保留引导文件")
	}
	app.openDataDir()
	if got := env.bridge.RevealedPaths(); len(got) == 0 || got[len(got)-1] != target {
		t.Fatalf("访达应打开新位置: %v", got)
	}

	app.Close()
	reopened := newBatch4Env(t, func(o *amberAppOptions) { o.DataDir, o.BootstrapDir = "", oldDir })
	if reopened.app.store.BaseDir() != target {
		t.Fatalf("重启后应使用新位置: %s", reopened.app.store.BaseDir())
	}
	reopened.dataDir = target
	reopened.rowByText("amber-after-migration")
}

/**
 * onUIThread 在用例协程（即测试中的界面线程）执行 fn，超时说明它在等待被冻结的资料库。
 */
func onUIThread(t *testing.T, name string, fn func()) {
	t.Helper()
	watchdog := time.AfterFunc(10*time.Second, func() { panic("界面线程被阻塞: " + name) })
	defer watchdog.Stop()
	start := time.Now()
	fn()
	if took := time.Since(start); took > time.Second {
		t.Errorf("%s 耗时 %v，界面线程不应等待资料库", name, took)
	}
}

/** holdMigration 让迁移在复制阶段暂停，返回等待进入暂停与放行的函数。 */
func holdMigration(phase migration.Phase) (hook func(migration.Progress), entered chan struct{}, release func()) {
	entered, gate := make(chan struct{}), make(chan struct{})
	var once sync.Once
	return func(p migration.Progress) {
		if p.Phase == phase {
			once.Do(func() { close(entered); <-gate })
		}
	}, entered, sync.OnceFunc(func() { close(gate) })
}

/**
 * TestBatch4UINeverWaitsDuringMigration 验证资料库冻结期间，全局快捷键、托盘、窗口移动、设置与贴图动作都立即返回：
 * 动作被忽略并给出提示，窗口位置在结束后补存，会议开始仍立即防截屏。
 */
func TestBatch4UINeverWaitsDuringMigration(t *testing.T) {
	hook, entered, release := holdMigration(migration.PhaseCopy)
	defer release()
	env := newBatch4Env(t, func(o *amberAppOptions) {
		o.OnMigrationProgress = hook
		o.PollInterval = 5 * time.Millisecond
	})
	app, st := env.app, env.app.state
	env.startWindows()
	env.copyText("amber-frozen-row", "com.apple.Notes", "Notes")
	row := env.rowByText("amber-frozen-row")
	pin, err := app.pinMgr.PinClipItem(app.ctx, row, domain.PinWindowOptions{})
	if err != nil {
		t.Fatal(err)
	}
	app.openTextWorkshopWindow(row)
	st.UpdateSettings(func(c *domain.AppSettings) { c.ScreenShareAutoBlur = true })
	env.uiq.Drain()
	savedSettings := app.settingsSvc.Current()

	env.beginMigration(filepath.Join(t.TempDir(), "target"))
	<-entered
	probe, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	if _, err := app.store.Clips().GetByID(probe, row.ID); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("资料库此时应处于冻结状态，否则本用例没有意义: %v", err)
	}
	cancel()
	if app.workshopWin.IsVisible() {
		t.Fatal("迁移弹窗盖不住的窗口应先隐藏")
	}

	env.shortcuts.mu.Lock()
	handlers := env.shortcuts.handlers
	env.shortcuts.mu.Unlock()
	if len(handlers) < 10 {
		t.Fatalf("应注册全部全局快捷键: %d", len(handlers))
	}
	for acc, fn := range handlers {
		app.panelCtrl.Hide()
		onUIThread(t, "快捷键 "+acc, fn)
		onUIThread(t, "消费界面队列", env.uiq.Drain)
		if st.ToastMessage.Peek() != "资料库正在移动，完成后即可继续使用" || !app.panelCtrl.IsVisible() {
			t.Errorf("快捷键 %s 应显示面板并提示: toast=%q", acc, st.ToastMessage.Peek())
		}
		st.ClearToast()
	}
	menu := app.trayMgr.Menu()
	for _, id := range []string{
		window.TrayItemCaptureArea, window.TrayItemCaptureRepeat, window.TrayItemCaptureScroll,
		window.TrayItemOpenClipboard, window.TrayItemPreferences,
	} {
		item := menu.ItemByID(id)
		if item == nil {
			t.Fatalf("托盘缺少 %s", id)
		}
		onUIThread(t, "托盘 "+id, func() { item.Click(item, nil) })
	}
	onUIThread(t, "托盘安全模糊", func() { app.trayMgr.SetSafeBlur(true); app.handleTraySafeBlurToggle(true) })
	if app.trayMgr.SafeBlurEnabled() {
		t.Error("未生效的托盘勾选应恢复")
	}
	onUIThread(t, "修改设置", func() { st.UpdateSettings(func(c *domain.AppSettings) { c.PanelOpacity = 70 }) })
	for name, fn := range map[string]func(){
		"删除":   func() { st.Actions.OnDelete(row) },
		"刷新":   func() { st.Actions.OnReload(st.CurrentSearchQuery()) },
		"同步":   st.Actions.Sync.OnSyncNow,
		"私密锁定": st.Actions.Batch3.OnLockVaultNow,
		"隐藏面板": st.Actions.OnHidePanel,
		"贴图复制": func() { app.handlePinCopy(pin, nil) },
		"贴图编辑": func() { app.openPinSecondaryEditor(pin, nil) },
		"切换标签": func() { st.CyclePinboard(1) },
		"后台刷新": func() { app.postToUI(app.reloadAllData) },
		"消费队列": env.uiq.Drain,
	} {
		onUIThread(t, name, fn)
	}
	env.bridge.SetRunningApps([]macbridge.AppInfo{{Name: "zoom.us", BundleID: "us.zoom.xos"}})
	onUIThread(t, "会议开始", env.bridge.EmitWorkspaceChange)
	if !env.overlays.created[0].ContentProtected() {
		t.Error("迁移期间会议开始也应立即防截屏")
	}
	// 停靠位置须经控制器改变：迁移结束时面板会重新显示，并再次报告控制器里的真实位置。
	onUIThread(t, "移动窗口", func() { app.panelCtrl.SnapToEdge(window.DockLeft) })
	onUIThread(t, "移动后隐藏", app.panelCtrl.Hide)
	// 迁移期间的复制在恢复后补收。
	env.bridge.SimulateTextCopy("amber-copied-while-frozen", "", "com.apple.Notes", "Notes")

	release()
	if phase := env.migrationResult(); phase != amberui.StorageMigrationDone {
		t.Fatalf("迁移结果=%s 原因=%s", phase, st.StorageMigration.Error.Peek())
	}
	env.wait("补收迁移期间的复制", func() bool { return env.listed("amber-copied-while-frozen") })
	cfg := app.settingsSvc.Current()
	if cfg.DockEdge != domain.DockEdge(window.DockLeft) {
		t.Errorf("窗口位置应在结束后补存: %s", cfg.DockEdge)
	}
	if cfg.PanelOpacity != savedSettings.PanelOpacity || cfg.SafeBlurEnabled || env.row(row.ID).DeletedAt != nil {
		t.Error("迁移期间的动作应被忽略，不能在结束后突然生效")
	}
	if !app.workshopWin.IsVisible() || !st.AutoSafeBlur.Peek() {
		t.Error("结束后应恢复窗口并同步会议状态")
	}
	env.app.triggerPinClipItem(row)
	env.waitToast("已创建桌面贴图")
}

/**
 * TestBatch4MigrationFailureChangesNothing 验证校验失败与用户取消都完整回滚，随后一切照常。
 */
func TestBatch4MigrationFailureChangesNothing(t *testing.T) {
	target := filepath.Join(t.TempDir(), "target")
	var onPhase func(migration.Progress)
	env := newBatch4Env(t, func(o *amberAppOptions) {
		o.PollInterval = 5 * time.Millisecond
		o.OnMigrationProgress = func(p migration.Progress) { onPhase(p) }
	})
	env.startWindows()
	env.copyText("amber-survives", "com.apple.Notes", "Notes")
	env.copyImage(color.NRGBA{G: 200, A: 255}, 44)

	damaged := false
	corrupt := func(p migration.Progress) {
		if p.Phase != migration.PhaseVerify || damaged {
			return
		}
		_ = filepath.WalkDir(target, func(path string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.HasSuffix(path, ".png") && !damaged {
				damaged = os.WriteFile(path, []byte("damaged"), 0o600) == nil
			}
			return nil
		})
	}
	canceled := false
	cancel := func(p migration.Progress) {
		if p.Phase == migration.PhaseCopy && !canceled {
			canceled = true
			env.app.state.StorageMigration.Actions.OnCancel()
		}
	}
	for i, tc := range []struct {
		name  string
		hook  func(migration.Progress)
		phase amberui.StorageMigrationPhase
		ran   *bool
	}{
		{"副本损坏", corrupt, amberui.StorageMigrationFailed, &damaged},
		{"用户取消", cancel, amberui.StorageMigrationCanceled, &canceled},
	} {
		onPhase = tc.hook
		if phase := env.migrate(target); phase != tc.phase || !*tc.ran {
			t.Fatalf("%s：结果=%s 原因=%q 已触发=%v", tc.name, phase, env.app.state.StorageMigration.Error.Peek(), *tc.ran)
		}
		if env.app.store.BaseDir() != env.dataDir || exists(filepath.Join(env.dataDir, storage.BootstrapFileName)) {
			t.Fatalf("%s：应继续使用原位置", tc.name)
		}
		if left, _ := os.ReadDir(target); len(left) != 0 {
			t.Fatalf("%s：目标目录应清理干净: %v", tc.name, left)
		}
		text := fmt.Sprintf("amber-after-failure-%d", i)
		env.bridge.SimulateTextCopy(text, "", "com.apple.Notes", "Notes")
		env.wait(tc.name+"之后继续采集", func() bool { return env.listed(text) })
		env.app.state.UpdateSettings(func(c *domain.AppSettings) { c.PanelOpacity = 60 + i })
		if env.app.settingsSvc.Current().PanelOpacity != 60+i {
			t.Fatalf("%s：之后应能修改设置", tc.name)
		}
	}
	if !strings.Contains(migrationErrorText(&migration.SpaceError{Required: 3e9, Available: 5e8}), "3.0 GB") {
		t.Error("空间不足时应说明具体数值")
	}
	leaky := &migration.Failure{Phase: migration.PhaseCopy, Err: &fs.PathError{Op: "open", Path: "media/originals/deadbeef.png", Err: syscall.EIO}}
	if got := migrationLogText(leaky); strings.Contains(got, "deadbeef") || !strings.Contains(got, "copy") || !strings.Contains(got, syscall.EIO.Error()) {
		t.Errorf("日志应保留阶段与系统原因，不含图片文件名: %s", got)
	}
	if got := migrationErrorText(migration.ErrNetworkVolume); !strings.Contains(got, "网络磁盘") {
		t.Errorf("网络磁盘提示不符: %s", got)
	}
}

/**
 * TestBatch4CloseDuringMigrationRollsBack 验证迁移途中退出会等待回滚，重新打开仍是完整的原资料库。
 */
func TestBatch4CloseDuringMigrationRollsBack(t *testing.T) {
	target := filepath.Join(t.TempDir(), "target")
	var app *amberApp
	entered := make(chan struct{})
	var once sync.Once
	env := newBatch4Env(t, func(o *amberAppOptions) {
		o.OnMigrationProgress = func(p migration.Progress) {
			if p.Phase == migration.PhaseCopy {
				once.Do(func() { close(entered) })
				<-app.ctx.Done()
			}
		}
	})
	app = env.app
	env.startWindows()
	env.copyText("amber-close-midway", "com.apple.Notes", "Notes")
	env.beginMigration(target)
	<-entered
	onUIThread(t, "退出应用", app.Close)
	if left, _ := os.ReadDir(target); len(left) != 0 {
		t.Fatalf("退出后目标目录应清理干净: %v", left)
	}
	reopened := newBatch4Env(t, func(o *amberAppOptions) { o.DataDir, o.BootstrapDir = "", env.dataDir })
	if reopened.app.store.BaseDir() != env.dataDir {
		t.Fatalf("应继续使用原位置: %s", reopened.app.store.BaseDir())
	}
	reopened.rowByText("amber-close-midway")
}

/**
 * TestBatch4RestartRequiredCanStillQuit 验证资料库保持冻结、仍有写入在等待时，应用能在限定时间内退出。
 */
func TestBatch4RestartRequiredCanStillQuit(t *testing.T) {
	relaunched := false
	env := newBatch4Env(t, func(o *amberAppOptions) { o.Relaunch = func() { relaunched = true } })
	app := env.app
	env.startWindows()
	if _, err := app.store.Freeze(context.Background()); err != nil {
		t.Fatal(err)
	}
	app.migration.active.Store(true)
	app.migration.restartRequired.Store(true)
	app.state.StorageMigration.RequireRestart()
	app.goBackground(func() { _, _ = app.store.Media().SaveImage(makeSamplePNG(t, 8, 8)) })

	onUIThread(t, "等待重启时的界面动作", func() { app.state.Actions.OnEmptyTrash() })
	app.state.StorageMigration.Actions.OnRestart()
	if !relaunched {
		t.Fatal("应请求重新启动")
	}
	start := time.Now()
	app.Close()
	if took := time.Since(start); took > frozenCloseWait+3*time.Second {
		t.Fatalf("退出耗时 %v", took)
	}
}

/**
 * TestBatch4InterruptedMigrationIsFinishedOnLaunch 验证写入引导文件之后崩溃的迁移，在下次启动时补完收尾并展示结果页，
 * 用户仍可以移除旧数据。用例在提交点保存两处目录的快照，迁移结束后还原快照来模拟崩溃现场。
 */
func TestBatch4InterruptedMigrationIsFinishedOnLaunch(t *testing.T) {
	target := filepath.Join(t.TempDir(), "target")
	snapshots := t.TempDir()
	var dirs [2]string
	env := newBatch4Env(t, func(o *amberAppOptions) {
		dirs = [2]string{o.DataDir, target}
		o.OnMigrationProgress = func(p migration.Progress) {
			if p.Phase != migration.PhaseCommit || p.Cancelable {
				return
			}
			for i, dir := range dirs {
				if err := os.CopyFS(filepath.Join(snapshots, fmt.Sprint(i)), os.DirFS(dir)); err != nil {
					t.Errorf("保存快照: %v", err)
				}
			}
		}
	})
	env.startWindows()
	env.copyText("amber-crash-after-commit", "com.apple.Notes", "Notes")
	if phase := env.migrate(target); phase != amberui.StorageMigrationDone {
		t.Fatalf("迁移结果=%s", phase)
	}
	env.app.Close()
	for i, dir := range dirs {
		if err := errors.Join(os.RemoveAll(dir), os.CopyFS(dir, os.DirFS(filepath.Join(snapshots, fmt.Sprint(i))))); err != nil {
			t.Fatal(err)
		}
	}
	if err := storage.WriteBootstrap(dirs[0], target); err != nil {
		t.Fatal(err)
	}

	again := newBatch4Env(t, func(o *amberAppOptions) { o.DataDir, o.BootstrapDir = "", dirs[0] })
	m := again.app.state.StorageMigration
	again.startWindows()
	again.wait("补完收尾并展示结果", func() bool { return m.Open.Peek() && m.Progress.Peek().Phase == amberui.StorageMigrationDone })
	if again.app.store.BaseDir() != target || m.SourceDir.Peek() != dirs[0] {
		t.Fatalf("结果页信息不符: %s <- %s", m.TargetDir.Peek(), m.SourceDir.Peek())
	}
	m.Actions.OnRemoveOldData(dirs[0])
	again.wait("移除旧数据", m.OldDataRemoved.Peek)
	if exists(filepath.Join(dirs[0], storage.DefaultDatabaseFileName)) {
		t.Fatal("旧数据库应已删除")
	}
	again.rowByText("amber-crash-after-commit")
}

/**
 * TestBatch4ChooseDirPrechecks 验证选择目录后先预检，不可用时直接说明原因，可用时才打开确认页且不留下文件。
 */
func TestBatch4ChooseDirPrechecks(t *testing.T) {
	occupied := t.TempDir()
	other, err := storage.Open(occupied)
	if err != nil {
		t.Fatal(err)
	}
	_ = other.Close()
	chosen := occupied
	env := newBatch4Env(t, func(o *amberAppOptions) {
		o.OpenMigrationDirDialog = func() (string, error) { return chosen, nil }
	})
	env.startWindows()
	m := env.app.state.StorageMigration
	m.Actions.OnChooseDir()
	env.waitToast("已经有一份资料库")
	if m.Open.Peek() {
		t.Fatal("预检未通过时不应打开确认页")
	}
	chosen = filepath.Join(t.TempDir(), "fresh")
	m.Actions.OnChooseDir()
	env.wait("打开确认页", m.Open.Peek)
	if m.TargetDir.Peek() != chosen || exists(chosen) {
		t.Fatal("确认之前不应创建目标目录")
	}
}

// ---------- 3. 启动分支 ----------

/**
 * TestBatch4UnavailableLibraryNeverCreatesEmptyOne 验证配置的资料库不可用时不新建空库，
 * 三个选择分别为：重试后打开原库、临时使用默认位置且不改动引导文件、退出。
 */
func TestBatch4UnavailableLibraryNeverCreatesEmptyOne(t *testing.T) {
	boot := t.TempDir()
	disk := filepath.Join(t.TempDir(), "disk")
	library := filepath.Join(disk, "AmberClipper")
	seed, err := storage.Open(library)
	if err != nil {
		t.Fatal(err)
	}
	item := domain.ClipItem{ContentType: domain.ContentTypeText, ContentText: "amber-on-external-disk", ContentHash: "h1"}
	if err := errors.Join(seed.Clips().Create(context.Background(), &item), seed.Close(), storage.WriteBootstrap(boot, library)); err != nil {
		t.Fatal(err)
	}
	bootstrap, err := os.ReadFile(filepath.Join(boot, storage.BootstrapFileName))
	if err != nil {
		t.Fatal(err)
	}
	unplugged := disk + "-unplugged"
	if err := os.Rename(disk, unplugged); err != nil {
		t.Fatal(err)
	}

	opts := newBatch4Env(t, nil).app.opts
	opts.DataDir, opts.BootstrapDir = "", boot
	untouched := func(stage string) {
		t.Helper()
		entries, _ := os.ReadDir(boot)
		if len(entries) != 1 || exists(disk) {
			t.Fatalf("%s：不应创建任何资料库: %v", stage, entries)
		}
	}

	// 退出。
	asked := 0
	app, err := launchAmberApp(opts, func(p *dataDirProblem) dataDirChoice {
		asked++
		if p.Dir != library || !errors.Is(p, storage.ErrDataDirUnavailable) {
			t.Errorf("问题描述不符: %+v", p)
		}
		msg := dataDirProblemMessage(p)
		if !strings.Contains(msg.Detail, library) || !strings.Contains(msg.Detail, "另一份资料库") || len(msg.Buttons) != 3 || msg.CancelButton != 2 {
			t.Errorf("对话框内容不符: %+v", msg)
		}
		return dataDirQuit
	})
	if app != nil || !errors.Is(err, errLaunchDeclined) || asked != 1 {
		t.Fatalf("选择退出时不应创建应用: %v %v", app, err)
	}
	untouched("选择退出")

	// 重试两次，第二次之前磁盘已接回。
	asked = 0
	app, err = launchAmberApp(opts, func(*dataDirProblem) dataDirChoice {
		if asked++; asked == 2 {
			untouched("第一次重试")
			if err := os.Rename(unplugged, disk); err != nil {
				t.Fatal(err)
			}
		}
		return dataDirRetry
	})
	if err != nil || asked != 2 || app.store.BaseDir() != library {
		t.Fatalf("重试后应打开原资料库: asked=%d err=%v", asked, err)
	}
	if _, err := app.store.Clips().FindByHash(context.Background(), "h1"); err != nil {
		t.Errorf("原有历史应可用: %v", err)
	}
	app.Close()
	if err := os.Rename(disk, unplugged); err != nil {
		t.Fatal(err)
	}

	// 临时使用默认位置。
	app, err = launchAmberApp(opts, func(*dataDirProblem) dataDirChoice { return dataDirUseDefault })
	if err != nil || app.store.BaseDir() != boot {
		t.Fatalf("应打开默认位置: %v", err)
	}
	defer app.Close()
	app.state.StorageMigration.Actions.OnChooseDir()
	if !strings.Contains(app.state.ToastMessage.Peek(), "默认位置") {
		t.Errorf("临时资料库不应允许移动: %q", app.state.ToastMessage.Peek())
	}
	if after, _ := os.ReadFile(filepath.Join(boot, storage.BootstrapFileName)); !bytes.Equal(after, bootstrap) {
		t.Error("选择默认位置不应改动原来的位置设置")
	}

	// 引导文件损坏时同样交给用户决定。
	broken := t.TempDir()
	if err := os.WriteFile(filepath.Join(broken, storage.BootstrapFileName), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	opts.BootstrapDir = broken
	if _, err := newAmberApp(opts); !errors.Is(err, storage.ErrBootstrapCorrupt) {
		t.Errorf("引导文件损坏应报告: %v", err)
	}
	if exists(filepath.Join(broken, storage.DefaultDatabaseFileName)) {
		t.Error("引导文件损坏时不应新建资料库")
	}
}

// ---------- 4. 邻近上下文、复制与语言 ----------

/**
 * TestBatch4NearbyContextInQuickLook 验证图片速览显示同一应用前后两分钟内的记录，
 * 敏感、私密、其他应用与更早的记录不出现，并能按原类型复制。
 */
func TestBatch4NearbyContextInQuickLook(t *testing.T) {
	clock := &manualClock{now: time.Now().Truncate(time.Second)}
	env := newBatch4Env(t, func(o *amberAppOptions) { o.Clock = clock.Now })
	env.startWindows()
	st := env.app.state
	const app, bundle = "Safari", "com.apple.Safari"
	env.copyText("amber-too-early", bundle, app)
	clock.Add(5 * time.Minute)
	env.copyText("amber-related", bundle, app)
	env.copyText("amber-other-app", "com.apple.Notes", "Notes")
	env.copyText("ghp_1234567890abcdefghijklmnopqrstuvwxyz", bundle, app)
	env.copyText("amber-private-related", bundle, app)
	board, _ := env.createPrivate("保险箱", "vault-passphrase")
	st.AssignItemsToPinboard([]domain.ClipItem{env.rowByText("amber-private-related")}, board.ID)
	env.waitToast("归入「保险箱」")
	st.SelectPinboard(0)
	env.uiq.Drain()
	clock.Add(40 * time.Second)
	env.bridge.SimulateImageCopy(markedPNG(t, color.NRGBA{R: 9, A: 255}, 48), bundle, app)
	env.poll()
	rows := env.rows()
	img := rows[slices.IndexFunc(rows, func(it domain.ClipItem) bool { return it.ContentType == domain.ContentTypeImage })]

	st.OpenQuickLook(img)
	env.wait("邻近记录出现", func() bool { return len(st.NearbyContext.Peek()) > 0 })
	got := st.NearbyContext.Peek()
	if len(got) != 1 || got[0].Item.ContentText != "amber-related" || got[0].RelativeLabel() != "复制图片前 40 秒" {
		t.Fatalf("邻近记录不符: %+v", got)
	}
	before := env.bridge.SimulatePasteCount()
	st.CopyItem(nil, got[0].Item)
	snap, err := env.bridge.ReadPasteboardSnapshot()
	if err != nil || snap.Text != "amber-related" || env.bridge.SimulatePasteCount() != before || !env.app.panelCtrl.IsVisible() {
		t.Fatalf("应只复制而不粘贴: %q %v", snap.Text, err)
	}
	env.waitToast("已复制到剪贴板")

	// 查询返回之前已经关闭速览，迟到的结果不应写回。
	st.CloseQuickLook()
	st.OpenQuickLook(img)
	st.CloseQuickLook()
	env.settle()
	if len(st.NearbyContext.Peek()) != 0 {
		t.Fatal("速览关闭后不应保留邻近记录")
	}
}

/**
 * TestBatch4LanguageHook 验证语言偏好先落库再应用，启动时按已保存的偏好应用。
 */
func TestBatch4LanguageHook(t *testing.T) {
	var applied []domain.InterfaceLanguage
	var env *batch4Env
	record := func(lang domain.InterfaceLanguage) {
		if env != nil && env.app.settingsSvc.InterfaceLanguage() != lang {
			t.Errorf("应用 %q 时偏好尚未保存", lang)
		}
		applied = append(applied, lang)
	}
	env = newBatch4Env(t, func(o *amberAppOptions) { o.ApplyLanguage = record })
	env.startWindows()
	env.app.state.Actions.OnChangeLanguage("en")
	env.app.state.Actions.OnChangeLanguage("klingon")
	if want := []domain.InterfaceLanguage{"", "en"}; !slices.Equal(applied, want) {
		t.Fatalf("应用顺序=%q 期望=%q", applied, want)
	}
	env.app.Close()
	dir := env.dataDir
	env, applied = nil, nil
	again := newBatch4Env(t, func(o *amberAppOptions) { o.ApplyLanguage, o.DataDir = record, dir })
	again.startWindows()
	if !slices.Equal(applied, []domain.InterfaceLanguage{"en"}) {
		t.Fatalf("重启后应恢复语言: %q", applied)
	}
}

/**
 * TestBatch4DeclaresLocalNetworkUsage 验证打包配置声明了局域网用途。缺少时 macOS 15 起会直接拦截发现报文。
 */
func TestBatch4DeclaresLocalNetworkUsage(t *testing.T) {
	raw, err := os.ReadFile("../../mygo.json")
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		MacOS struct {
			InfoPlist map[string]string `json:"infoPlist"`
		} `json:"macos"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil || cfg.MacOS.InfoPlist["NSLocalNetworkUsageDescription"] == "" {
		t.Fatalf("缺少局域网用途说明: %v", err)
	}
}
