package syncengine

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/** countingTransport 记录全部 HTTP 请求。 */
type countingTransport struct{ requests atomic.Int64 }

func (c *countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	c.requests.Add(1)
	return http.DefaultTransport.RoundTrip(r)
}

/** memorySecrets 为内存钥匙串，测试不触碰系统钥匙串。 */
type memorySecrets struct {
	mu    sync.Mutex
	items map[string][]byte
	calls int
	err   error
}

func (m *memorySecrets) Get(key string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	v, ok := m.items[key]
	if !ok {
		return nil, ErrSecretNotFound
	}
	return bytes.Clone(v), nil
}

func (m *memorySecrets) Set(key string, value []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	if m.err != nil {
		return m.err
	}
	if m.items == nil {
		m.items = map[string][]byte{}
	}
	m.items[key] = bytes.Clone(value)
	return nil
}

func (m *memorySecrets) Delete(key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.items, key)
	return nil
}

func (m *memorySecrets) keys() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for k := range m.items {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func davSettings(s *davServer) func() domain.AppSettings {
	return func() domain.AppSettings {
		out := domain.DefaultAppSettings()
		out.SyncEnabled, out.SyncTransport, out.SyncIncludeImages = true, domain.SyncTransportWebDAV, true
		out.SyncWebDAVURL, out.SyncWebDAVUsername = s.url(), s.user
		return out
	}
}

func davCred(s *davServer) Credentials {
	return Credentials{Passphrase: []byte(testPassphrase), WebDAVPassword: []byte(s.pass)}
}

/**
 * TestDisabledEngineIsSilent 证明未启用时没有任何网络活动，启用一种传输时不触碰另一种，停止后也不再有活动。
 */
func TestDisabledEngineIsSilent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := newDAVServer(t)
	d := newDevice(t, "A")
	d.addText("something to sync")
	settings := domain.DefaultAppSettings()
	httpRT, lan, secrets := &countingTransport{}, &testNetwork{bus: newBus()}, &memorySecrets{}
	idDir := filepath.Join(t.TempDir(), "id")
	clock := newManualClock()
	e := newTestEngine(t, d, Config{
		Settings: func() domain.AppSettings { return settings }, HTTPTransport: httpRT, Network: lan, Secrets: secrets, IdentityDir: idDir, Clock: clock,
	})
	silent := func(what string) {
		t.Helper()
		if httpRT.requests.Load() != 0 || lan.uses() != 0 || secrets.calls != 0 || len(filesContaining(t, filepath.Dir(idDir), "")) != 0 {
			t.Errorf("%s: HTTP %d 次，局域网 %d 次，钥匙串 %d 次", what, httpRT.requests.Load(), lan.uses(), secrets.calls)
		}
	}
	silent("默认设置")
	for name, mutate := range map[string]func(*domain.AppSettings){
		"默认":       func(*domain.AppSettings) {},
		"只选了传输方式":  func(s *domain.AppSettings) { s.SyncTransport = domain.SyncTransportLAN },
		"只填了地址":    func(a *domain.AppSettings) { a.SyncTransport, a.SyncWebDAVURL = domain.SyncTransportWebDAV, s.url() },
		"开关开但没有传输": func(s *domain.AppSettings) { s.SyncEnabled = true },
	} {
		settings = domain.DefaultAppSettings()
		mutate(&settings)
		cred := davCred(s)
		if err := e.Start(ctx, cred); !errors.Is(err, ErrDisabled) {
			t.Errorf("%s: %v", name, err)
		}
		if !bytes.Equal(cred.Passphrase, make([]byte, len(cred.Passphrase))) || !bytes.Equal(cred.WebDAVPassword, make([]byte, len(cred.WebDAVPassword))) {
			t.Errorf("%s: 未使用的凭证应清零", name)
		}
		for _, call := range []error{e.SyncNow(ctx), e.OpenPairing(), e.PairWith("x"), e.ConfirmPairing("x", "000000", true), e.ChangePassphrase(ctx, []byte(testPassphrase))} {
			if !errors.Is(call, ErrNotRunning) {
				t.Errorf("%s: 未启动时应返回 ErrNotRunning: %v", name, call)
			}
		}
		clock.advance(48 * time.Hour)
		silent(name)
	}

	settings = davSettings(s)()
	must(t, e.Start(ctx, davCred(s)))
	must(t, e.SyncNow(ctx))
	if httpRT.requests.Load() == 0 || lan.uses() != 0 {
		t.Errorf("启用 WebDAV 不应使用局域网: %d %d", httpRT.requests.Load(), lan.uses())
	}
	must(t, e.Stop(ctx))
	before := httpRT.requests.Load()
	clock.advance(48 * time.Hour)
	settings = lanSettings("A")()
	must(t, e.Start(ctx, Credentials{}))
	if err := e.SyncNow(ctx); err != nil {
		t.Errorf("没有配对设备时不算错误: %v", err)
	}
	eventually(t, "发送发现报文", func() bool { return lan.sends.Load() > 0 })
	must(t, e.Stop(ctx))
	uses := lan.uses()
	clock.advance(48 * time.Hour)
	time.Sleep(20 * time.Millisecond)
	if httpRT.requests.Load() != before || lan.uses() != uses || lan.dialed.Load() != 0 {
		t.Errorf("停止后仍有网络活动")
	}
	lan.bus.mu.Lock()
	defer lan.bus.mu.Unlock()
	if len(lan.bus.members) != 0 {
		t.Error("停止后发现套接字应关闭")
	}
}

/**
 * TestEngineWebDAVLifecycle 覆盖口令错误、自动循环、状态回调、停止清零与更换口令。
 */
func TestEngineWebDAVLifecycle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := newDAVServer(t)
	a, b := newDevice(t, "A"), newDevice(t, "B")
	clockA := newManualClock()
	ea := newTestEngine(t, a, Config{Settings: davSettings(s), Clock: clockA})
	applied := make(chan Summary, 64)
	eb := newTestEngine(t, b, Config{Settings: davSettings(s), Clock: newManualClock(), OnApplied: func(sum Summary) { applied <- sum }})

	weak := davCred(s)
	weak.Passphrase = []byte("short")
	must(t, ea.Start(ctx, weak))
	wantErr(t, ea.SyncNow(ctx), ErrWeakPassphrase)
	must(t, ea.Stop(ctx))

	var states []State
	var last atomic.Uint64
	var mu sync.Mutex
	unsubscribe := ea.Subscribe(func(st Status) {
		// 回调内重新进入引擎不应死锁，证明触发时没有持锁。
		_ = ea.Status()
		ea.Subscribe(func(Status) {})()
		mu.Lock()
		defer mu.Unlock()
		states = append(states, st.State)
		last.Store(max(last.Load(), st.Revision))
	})
	must(t, ea.Start(ctx, davCred(s)))
	wantErr(t, ea.Start(ctx, davCred(s)), ErrAlreadyRunning)
	a.addText("first")
	must(t, ea.SyncNow(ctx))
	eventually(t, "同步成功后空闲", func() bool {
		st := ea.Status()
		return st.State == StateIdle && st.LastError == nil && !st.LastSyncedAt.IsZero() && last.Load() == st.Revision
	})
	mu.Lock()
	if !slices.Contains(states, StateSyncing) {
		t.Errorf("应收到同步中状态: %v", states)
	}
	mu.Unlock()
	unsubscribe()

	wrong := davCred(s)
	wrong.Passphrase = []byte("wrong passphrase")
	must(t, eb.Start(ctx, wrong))
	wantErr(t, eb.SyncNow(ctx), ErrWrongPassphrase)
	// 启动时的自动一轮可能排在手动同步之后，等它结束再看状态。
	eventually(t, "口令错误后等待用户处理", func() bool {
		st := eb.Status()
		return st.State == StateBlocked && errors.Is(st.LastError, ErrWrongPassphrase)
	})
	if len(b.texts()) != 0 {
		t.Errorf("口令错误时不应收到内容: %q", b.texts())
	}
	must(t, eb.Stop(ctx))
	badPass := davCred(s)
	badPass.WebDAVPassword = []byte("nope")
	must(t, eb.Start(ctx, badPass))
	wantErr(t, eb.SyncNow(ctx), ErrUnauthorized)
	must(t, eb.Stop(ctx))
	must(t, eb.Start(ctx, davCred(s)))
	must(t, eb.SyncNow(ctx))
	b.mustFind("first")
	if sum := <-applied; sum.Downloaded == 0 {
		t.Errorf("内容变化应通知: %+v", sum)
	}
	if devices, err := eb.Devices(ctx); err != nil || len(devices) != 1 || devices[0].ID != a.id {
		t.Errorf("设备列表: %+v %v", devices, err)
	}

	// 自动循环按设置的间隔运行。
	a.addText("periodic")
	eventually(t, "自动同步", func() bool {
		clockA.advance(domain.DefaultSyncIntervalMinutes * time.Minute)
		time.Sleep(5 * time.Millisecond)
		return a.mustFind("periodic").Meta.Dirty == domain.SyncClean
	})

	// 更换口令后，旧密钥的设备停止同步，输入新口令后恢复。
	next := "a brand new passphrase"
	must(t, ea.ChangePassphrase(ctx, []byte(next)))
	a.addText("after change")
	must(t, ea.SyncNow(ctx))
	wantErr(t, eb.SyncNow(ctx), ErrPassphraseRequired)
	if b.find("after change") != nil {
		t.Error("旧密钥不应读到新内容")
	}
	must(t, eb.Stop(ctx))
	must(t, eb.Start(ctx, davCred(s)))
	wantErr(t, eb.SyncNow(ctx), ErrWrongPassphrase)
	must(t, eb.Stop(ctx))
	cred := davCred(s)
	cred.Passphrase = []byte(next)
	must(t, eb.Start(ctx, cred))
	must(t, eb.SyncNow(ctx))
	must(t, ea.SyncNow(ctx))
	if a.state() != b.state() || b.find("after change") == nil {
		t.Errorf("更换口令后未收敛:\n%s", diff(a.state(), b.state()))
	}

	// 停止后全部密钥字节为零。
	eb.mu.Lock()
	dav := eb.run.dav
	eb.mu.Unlock()
	buffers := [][]byte{dav.keys.master, dav.keys.batch, dav.keys.media, dav.keys.names, dav.keys.frame, dav.password, cred.Passphrase, cred.WebDAVPassword}
	if bytes.Equal(buffers[0], make([]byte, groupKeySize)) {
		t.Fatal("前置条件不成立：停止前密钥应有效")
	}
	must(t, eb.Stop(ctx))
	for i, buf := range buffers {
		if len(buf) == 0 || !bytes.Equal(buf, make([]byte, len(buf))) {
			t.Errorf("第 %d 个密钥缓冲区未清零", i)
		}
	}
	if eb.Status().State != StateStopped {
		t.Errorf("停止后的状态: %+v", eb.Status())
	}
	must(t, eb.Stop(ctx))
}

/**
 * TestRemember 验证默认不写钥匙串，选择记住后重启不需要口令，钥匙串失败不影响同步，遗忘后需要重新输入。
 */
func TestRemember(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := newDAVServer(t)
	d := newDevice(t, "A")
	secrets := &memorySecrets{}
	e := newTestEngine(t, d, Config{Settings: davSettings(s), Secrets: secrets, Clock: newManualClock()})
	must(t, e.Start(ctx, davCred(s)))
	must(t, e.SyncNow(ctx))
	must(t, e.Stop(ctx))
	if len(secrets.keys()) != 0 {
		t.Errorf("默认不应保存凭证: %v", secrets.keys())
	}
	wantErr(t, e.Start(ctx, Credentials{WebDAVPassword: []byte(s.pass)}), ErrPassphraseRequired)
	if st := e.Status(); st.State != StateStopped {
		t.Errorf("启动失败后应保持停止: %+v", st)
	}

	cred := davCred(s)
	cred.Remember = true
	must(t, e.Start(ctx, cred))
	must(t, e.SyncNow(ctx))
	must(t, e.Stop(ctx))
	if !slices.Equal(secrets.keys(), []string{secretDAVKey, secretDAVPass}) {
		t.Errorf("应保存组密钥与 WebDAV 密码: %v", secrets.keys())
	}
	for _, v := range secrets.items {
		if bytes.Contains(v, []byte(testPassphrase)) {
			t.Error("同步口令本身不应保存")
		}
	}
	if ok, err := e.HasRemembered(domain.SyncTransportWebDAV); err != nil || !ok {
		t.Errorf("HasRemembered: %v %v", ok, err)
	}
	if ok, err := e.HasRemembered(domain.SyncTransportLAN); err != nil || ok {
		t.Errorf("局域网密钥不应存在: %v %v", ok, err)
	}
	must(t, e.Start(ctx, Credentials{}))
	must(t, e.SyncNow(ctx))
	must(t, e.Stop(ctx))
	must(t, e.ForgetCredentials())
	wantErr(t, e.Start(ctx, Credentials{}), ErrPassphraseRequired)

	secrets.err = errors.New("locked")
	cred = davCred(s)
	cred.Remember = true
	must(t, e.Start(ctx, cred))
	must(t, e.SyncNow(ctx))
	eventually(t, "钥匙串提示", func() bool { return errors.Is(e.Status().Notice, ErrSecretStore) })
}

/**
 * TestRemoteReset 验证服务器上的同步空间消失时不会悄悄新建，用户确认后才重建并重新上传全部内容。
 */
func TestRemoteReset(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := newDAVServer(t)
	a, b := newDevice(t, "A"), newDevice(t, "B")
	a.addText("precious")
	e := newTestEngine(t, a, Config{Settings: davSettings(s), Clock: newManualClock()})
	must(t, e.Start(ctx, davCred(s)))
	must(t, e.SyncNow(ctx))
	s.restore(map[string][]byte{}, map[string]bool{"/": true, "/dav": true})
	wantErr(t, e.SyncNow(ctx), ErrRemoteReset)
	must(t, e.Stop(ctx))
	must(t, e.Start(ctx, davCred(s)))
	wantErr(t, e.SyncNow(ctx), ErrRemoteReset)
	if files, _ := s.snapshot(); len(files) != 0 {
		t.Errorf("未经确认不应写入: %d", len(files))
	}
	must(t, e.Stop(ctx))
	cred := davCred(s)
	cred.ResetRemote = true
	must(t, e.Start(ctx, cred))
	must(t, e.SyncNow(ctx))
	eb := newTestEngine(t, b, Config{Settings: davSettings(s), Clock: newManualClock()})
	must(t, eb.Start(ctx, davCred(s)))
	must(t, eb.SyncNow(ctx))
	b.mustFind("precious")
}

/**
 * TestRecreateRemoteAndPasswordChange 验证重建沿用会话中的登录密码：刚输入过口令时不需要再次提供，
 * 组密钥来自钥匙串时必须提供；单独更换 WebDAV 密码登录成功后写入钥匙串，登录失败时保留原值。
 */
func TestRecreateRemoteAndPasswordChange(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := newDAVServer(t)
	d := newDevice(t, "A")
	d.addText("precious")
	secrets := &memorySecrets{}
	e := newTestEngine(t, d, Config{Settings: davSettings(s), Secrets: secrets, Clock: newManualClock()})
	wantErr(t, e.RecreateRemote(ctx, []byte(testPassphrase)), ErrNotRunning)
	cred := davCred(s)
	cred.Remember = true
	must(t, e.Start(ctx, cred))
	must(t, e.SyncNow(ctx))
	wipe := func() { s.restore(map[string][]byte{}, map[string]bool{"/": true, "/dav": true}) }

	wipe()
	wantErr(t, e.SyncNow(ctx), ErrRemoteReset)
	wantErr(t, e.RecreateRemote(ctx, nil), ErrPassphraseRequired)
	if files, _ := s.snapshot(); len(files) != 0 {
		t.Errorf("没有口令时不应写入: %d", len(files))
	}
	passphrase := []byte("another long passphrase")
	must(t, e.RecreateRemote(ctx, passphrase))
	if bytes.ContainsFunc(passphrase, func(r rune) bool { return r != 0 }) {
		t.Error("口令用完后应清零")
	}
	must(t, e.Stop(ctx))

	// 新会话带着口令启动，遇到空服务器后确认重建，不需要重新输入。
	wipe()
	must(t, e.Start(ctx, davCred(s)))
	wantErr(t, e.SyncNow(ctx), ErrRemoteReset)
	must(t, e.RecreateRemote(ctx, nil))
	must(t, e.Stop(ctx))
	cred = davCred(s)
	cred.Remember = true
	must(t, e.Start(ctx, cred))
	must(t, e.SyncNow(ctx))
	must(t, e.Stop(ctx))

	saved := func() string {
		secrets.mu.Lock()
		defer secrets.mu.Unlock()
		return string(secrets.items[secretDAVPass])
	}
	s.mu.Lock()
	s.pass = "rotated-password"
	s.mu.Unlock()
	must(t, e.Start(ctx, Credentials{WebDAVPassword: []byte("mistyped")}))
	wantErr(t, e.SyncNow(ctx), ErrUnauthorized)
	must(t, e.Stop(ctx))
	if got := saved(); got == "mistyped" {
		t.Error("登录失败的密码不应保存")
	}
	must(t, e.Start(ctx, Credentials{WebDAVPassword: []byte("rotated-password")}))
	must(t, e.SyncNow(ctx))
	eventually(t, "保存新密码", func() bool { return saved() == "rotated-password" })
}

/**
 * TestStopIsBounded 验证服务器无响应时 Stop 仍能及时返回，ctx 到期时也不会无限等待。
 */
func TestStopIsBounded(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := newDAVServer(t)
	hang := make(chan struct{})
	entered := make(chan struct{}, 16)
	blocked := roundTripper(func(r *http.Request) (*http.Response, error) {
		entered <- struct{}{}
		select {
		case <-r.Context().Done():
			return nil, r.Context().Err()
		case <-hang:
			return nil, errors.New("released")
		}
	})
	defer close(hang)
	e := newTestEngine(t, newDevice(t, "A"), Config{Settings: davSettings(s), HTTPTransport: blocked, Clock: newManualClock()})
	must(t, e.Start(ctx, davCred(s)))
	<-entered
	manual := make(chan error, 1)
	go func() { manual <- e.SyncNow(ctx) }()
	start := time.Now()
	stopCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	must(t, e.Stop(stopCtx))
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("停止耗时 %v", took)
	}
	if err := <-manual; err == nil {
		t.Error("停止应中止手动同步")
	}

	// 传输层忽略取消时，Stop 按 ctx 返回，密钥在其退出后才清零。
	release := make(chan struct{})
	stubborn := roundTripper(func(*http.Request) (*http.Response, error) {
		entered <- struct{}{}
		<-release
		return nil, errors.New("late")
	})
	e2 := newTestEngine(t, newDevice(t, "B"), Config{Settings: davSettings(s), HTTPTransport: stubborn, Clock: newManualClock()})
	for len(entered) > 0 {
		<-entered
	}
	cred := davCred(s)
	must(t, e2.Start(ctx, cred))
	<-entered
	short, cancel2 := context.WithTimeout(ctx, 30*time.Millisecond)
	defer cancel2()
	wantErr(t, e2.Stop(short), context.DeadlineExceeded)
	close(release)
	must(t, e2.Stop(ctx))
	if strings.Trim(string(cred.Passphrase), "\x00") != "" {
		t.Error("口令应已清零")
	}
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
