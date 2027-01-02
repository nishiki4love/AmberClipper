package update

import (
	"strings"
	"testing"
	"time"
)

type fakeBackend struct {
	enabled, auto, silent bool
	checks                int
	last                  time.Time
	available             string
	change                func()
}

func (f *fakeBackend) Enabled() bool                 { return f.enabled }
func (f *fakeBackend) Check()                        { f.checks++ }
func (f *fakeBackend) SetAutomaticChecks(on bool)    { f.auto = on }
func (f *fakeBackend) AutomaticDownloads() bool      { return f.silent }
func (f *fakeBackend) SetAutomaticDownloads(on bool) { f.silent = on }
func (f *fakeBackend) LastCheck() time.Time          { return f.last }
func (f *fakeBackend) AvailableVersion() string      { return f.available }
func (f *fakeBackend) OnChange(fn func()) func()     { f.change = fn; return func() { f.change = nil } }

/**
 * TestOfflineNeverTouchesNetwork 验证未配置更新源时手动与自动检查都不会触发后端检查。
 */
func TestOfflineNeverTouchesNetwork(t *testing.T) {
	f := &fakeBackend{}
	for name, svc := range map[string]*Service{"无后端": NewService(nil), "未启用": NewService(f)} {
		svc.Apply(true)
		started, notice := svc.CheckNow()
		if started || !strings.Contains(notice, "未配置更新源") {
			t.Fatalf("%s：应返回离线说明，started=%v notice=%q", name, started, notice)
		}
		if !strings.Contains(svc.Status(true), "自动检查将在") || strings.Contains(svc.Status(false), "自动检查将在") {
			t.Fatalf("%s：状态说明不符：%q", name, svc.Status(true))
		}
		svc.Watch(func() {})()
	}
	if f.checks != 0 || f.auto {
		t.Fatalf("未启用时不得检查或开启自动检查：%+v", f)
	}
}

/**
 * TestSilentInstallAlwaysDenied 验证启动同步与更新窗口勾选后都会复位静默安装。
 */
func TestSilentInstallAlwaysDenied(t *testing.T) {
	f := &fakeBackend{enabled: true, silent: true}
	svc := NewService(f)
	svc.Apply(true)
	if f.silent || !f.auto {
		t.Fatalf("应关闭静默安装并开启自动检查：%+v", f)
	}
	notified := 0
	off := svc.Watch(func() { notified++ })
	f.silent = true
	f.change()
	if f.silent || notified != 1 {
		t.Fatalf("勾选静默安装后应立即复位：%+v notified=%d", f, notified)
	}
	off()
	svc.Apply(false)
	if f.auto {
		t.Fatal("关闭偏好后应停止自动检查")
	}
}

/**
 * TestStatusAndManualCheck 验证可用状态下的手动检查与说明文案。
 */
func TestStatusAndManualCheck(t *testing.T) {
	f := &fakeBackend{enabled: true}
	svc := NewService(f)
	if got := svc.Status(false); got != "尚未检查过更新" {
		t.Fatalf("初始状态=%q", got)
	}
	if started, notice := svc.CheckNow(); !started || notice != "" || f.checks != 1 {
		t.Fatalf("手动检查未触发：%v %q %d", started, notice, f.checks)
	}
	f.last = time.Date(2027, 1, 1, 9, 30, 0, 0, time.Local)
	if got := svc.Status(false); !strings.Contains(got, "2027-01-01 09:30") {
		t.Fatalf("上次检查状态=%q", got)
	}
	f.available = "0.2.0"
	if got := svc.Status(false); !strings.Contains(got, "0.2.0") {
		t.Fatalf("新版本状态=%q", got)
	}
}
