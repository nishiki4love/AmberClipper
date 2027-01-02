package privacy

import (
	"context"
	"slices"
	"sync"
	"testing"

	"github.com/nishiki4love/AmberClipper/modules/macbridge"
)

/**
 * TestScreenShareGuardLifecycleAndManualPriority 验证：
 * 1. 基于 WatchWorkspaceApps 零轮询感知会议软件启动与退出；
 * 2. manualSafeBlur 与 autoSafeBlur 严格隔离，会议退出绝不覆盖用户手动开启的安全模糊；
 * 3. 自定义名单增删、恢复默认名单以及 Close 后监听句柄完全释放。
 */
func TestScreenShareGuardLifecycleAndManualPriority(t *testing.T) {
	fake := macbridge.NewFakeBridge()
	fake.SetRunningApps([]macbridge.AppInfo{
		{Name: "Finder", BundleID: "com.apple.finder"},
		{Name: "Safari", BundleID: "com.apple.Safari"},
	})

	var mu sync.Mutex
	var events []ScreenShareState
	guard := NewScreenShareGuard(ScreenShareGuardOptions{
		Bridge:             fake,
		InitialAutoEnabled: true,
		InitialManualBlur:  false,
		OnStateChange: func(st ScreenShareState) {
			mu.Lock()
			events = append(events, st)
			mu.Unlock()
		},
	})

	if err := guard.Start(context.Background()); err != nil {
		t.Fatalf("ScreenShareGuard.Start 失败: %v", err)
	}
	if fake.WorkspaceWatcherCount() != 1 {
		t.Fatalf("Start 后应注册 1 个工作区监听句柄，实际 %d", fake.WorkspaceWatcherCount())
	}

	// 初始无会议软件，安全模糊关闭。
	st := guard.State()
	if st.AutoSafeBlur || st.EffectiveSafeBlur || len(st.DetectedApps) != 0 {
		t.Fatalf("无会议应用时不应触发自动模糊: %+v", st)
	}

	// 1. 模拟启动 Zoom 会议软件并触发工作区通知，应立即自动开启模糊。
	fake.SetRunningApps([]macbridge.AppInfo{
		{Name: "Finder", BundleID: "com.apple.finder"},
		{Name: "zoom.us", BundleID: "us.zoom.xos"},
	})
	fake.EmitWorkspaceChange()

	st = guard.State()
	if !st.AutoSafeBlur || !st.EffectiveSafeBlur || !slices.Equal(st.DetectedApps, []string{"zoom.us"}) {
		t.Fatalf("启动 Zoom 后应自动开启模糊: %+v", st)
	}

	// 2. 会议期间用户手动开启安全模糊；随后 Zoom 退出，有效模糊状态必须继续保持开启。
	guard.SetManualSafeBlur(true)
	fake.SetRunningApps([]macbridge.AppInfo{
		{Name: "Finder", BundleID: "com.apple.finder"},
	})
	fake.EmitWorkspaceChange()

	st = guard.State()
	if st.AutoSafeBlur {
		t.Fatalf("Zoom 退出后 AutoSafeBlur 应归零: %+v", st)
	}
	if !st.ManualSafeBlur || !st.EffectiveSafeBlur {
		t.Fatalf("Zoom 退出绝不能覆盖用户手动开启的 ManualSafeBlur: %+v", st)
	}

	// 3. 用户关闭手动模糊后，整体模糊恢复关闭。
	st = guard.SetManualSafeBlur(false)
	if st.EffectiveSafeBlur {
		t.Fatalf("手动与自动模糊均关闭时 EffectiveSafeBlur 应为 false: %+v", st)
	}

	// 4. 自定义名单新增进程名（含子串匹配），随后恢复默认名单。
	fake.SetRunningApps([]macbridge.AppInfo{
		{Name: "MyRecorder Pro", BundleID: "com.example.recorder"},
	})
	guard.SetProcessList([]string{"com.example.recorder"})
	st = guard.State()
	if !st.AutoSafeBlur || !st.EffectiveSafeBlur {
		t.Fatalf("自定义名单应命中 com.example.recorder: %+v", st)
	}
	guard.ResetProcessList()
	st = guard.State()
	if st.AutoSafeBlur || len(st.ProcessList) != len(DefaultScreenShareBundleIDs()) {
		t.Fatalf("ResetProcessList 后应恢复内置名单且不再命中自定义应用: %+v", st)
	}

	// 5. 关闭自动检测开关后即使会议应用在运行也不再自动模糊。
	fake.SetRunningApps([]macbridge.AppInfo{
		{Name: "OBS", BundleID: "com.obsproject.obs-studio"},
	})
	fake.EmitWorkspaceChange()
	if !guard.State().AutoSafeBlur {
		t.Fatalf("自动检测开启时 OBS 应触发模糊")
	}
	st = guard.SetAutoEnabled(false)
	if st.AutoSafeBlur || st.EffectiveSafeBlur {
		t.Fatalf("关闭自动检测后应清除 AutoSafeBlur: %+v", st)
	}

	// 6. Close 后立即释放底层监听句柄且不再响应通知。
	if err := guard.Close(); err != nil {
		t.Fatalf("guard.Close 失败: %v", err)
	}
	if fake.WorkspaceWatcherCount() != 0 {
		t.Fatalf("Close 后监听句柄应归零，实际 %d", fake.WorkspaceWatcherCount())
	}

	mu.Lock()
	if len(events) < 4 {
		t.Fatalf("期望至少收到 4 次状态变更回调，实际 %d", len(events))
	}
	mu.Unlock()
}

/**
 * gatedBridge 让每次应用枚举停在返回之前，由测试决定各次扫描的完成顺序。
 */
type gatedBridge struct {
	*macbridge.FakeBridge
	scans chan chan struct{}
}

func (g gatedBridge) RunningApps() ([]macbridge.AppInfo, error) {
	apps, err := g.FakeBridge.RunningApps()
	release := make(chan struct{})
	g.scans <- release
	<-release
	return apps, err
}

/**
 * TestScreenShareGuardDiscardsStaleScans 验证扫描期间关闭开关、更换名单或关闭守卫后，迟到的结果不会重新打开自动模糊；
 * 两次扫描交错完成时以较晚开始的结果为准。
 */
func TestScreenShareGuardDiscardsStaleScans(t *testing.T) {
	zoom := []macbridge.AppInfo{{Name: "zoom.us", BundleID: "us.zoom.xos"}}
	setup := func() (gatedBridge, *ScreenShareGuard, func() (release func())) {
		bridge := gatedBridge{macbridge.NewFakeBridge(), make(chan chan struct{})}
		bridge.SetRunningApps(zoom)
		guard := NewScreenShareGuard(ScreenShareGuardOptions{Bridge: bridge, InitialAutoEnabled: true})
		start := func() func() {
			done := make(chan struct{})
			go func() { guard.EvaluateNow(); close(done) }()
			gate := <-bridge.scans
			return func() { close(gate); <-done }
		}
		return bridge, guard, start
	}

	_, guard, start := setup()
	finish := start()
	guard.SetAutoEnabled(false)
	finish()
	if st := guard.State(); st.EffectiveSafeBlur || len(st.DetectedApps) != 0 {
		t.Fatalf("开关关闭后迟到的扫描重新打开了自动模糊: %+v", st)
	}

	bridge, guard, start := setup()
	finish = start()
	listDone := make(chan struct{})
	go func() { guard.SetProcessList([]string{"只匹配别的应用"}); close(listDone) }()
	close(<-bridge.scans)
	<-listDone
	finish()
	if st := guard.State(); st.EffectiveSafeBlur {
		t.Fatalf("按旧名单得出的结果覆盖了新名单: %+v", st)
	}

	bridge, guard, start = setup()
	older := start()
	bridge.SetRunningApps(nil)
	newer := start()
	newer()
	older()
	if st := guard.State(); st.EffectiveSafeBlur {
		t.Fatalf("较早开始的扫描后到时覆盖了新结果: %+v", st)
	}

	_, guard, start = setup()
	finish = start()
	if err := guard.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	finish()
	if guard.State().EffectiveSafeBlur {
		t.Fatal("守卫关闭后不应再更新状态")
	}
	if st := func() ScreenShareState {
		_, g, begin := setup()
		begin()()
		return g.State()
	}(); !st.EffectiveSafeBlur {
		t.Fatal("正常完成的扫描应生效，否则上面的断言没有意义")
	}
}
