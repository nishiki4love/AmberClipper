package ui

import (
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/**
 * TestBatch4LateSectionsFollowSignals 验证同步空间、凭证清除、时钟提示、断开提示与「不再跟踪」随状态出现和消失，
 * 没有遗漏绑定的信号。
 */
func TestBatch4LateSectionsFollowSignals(t *testing.T) {
	st := NewPanelState(nil, Actions{})
	tt := mygoui.NewTester(PanelView(st), 944, 656)
	defer tt.Close()
	check := func(text string, want bool) {
		t.Helper()
		tt.Advance(50 * time.Millisecond)
		if tt.HasText(text) != want {
			t.Errorf("「%s」显示=%t，期望 %t", text, !want, want)
		}
	}
	st.LibraryOffline.Set(LibraryOffline{Active: true, Missed: 2})
	check("已有 2 次复制没有保存", true)
	st.LibraryOffline.Set(LibraryOffline{})
	check("现在复制的内容不会保存", false)

	st.OpenSettings(SettingsTabSync)
	check("从钥匙串中清除", false)
	st.Sync.SetPasswordServer("https://dav.example.com:443")
	check("从钥匙串中清除", true)
	check("更换同步口令", false)
	st.Sync.Enabled.Set(true)
	st.Sync.Transport.Set(domain.SyncTransportWebDAV)
	st.Sync.SetCredentialsSaved(true, true)
	check("还没有发现其他设备", true)
	st.Sync.SetSpaceDevices([]SyncSpaceDevice{{DeviceID: "a", Name: "书房"}})
	check("书房", true)
	check("请检查各台设备的日期与时间", false)
	st.Sync.SetStatus(SyncStatus{ClockHeldUntil: time.Now().Add(time.Hour)})
	check("请检查各台设备的日期与时间", true)
	st.Sync.SetStatus(SyncStatus{})
	check("请检查各台设备的日期与时间", false)

	st.OpenSettings(SettingsTabCapture)
	st.StorageMigration.SetRetained([]RetainedLibrary{{Dir: "/a"}})
	check("不再跟踪", false)
	st.StorageMigration.SetRetained([]RetainedLibrary{{Dir: "/a", Offline: true}})
	check("不再跟踪", true)

	if u := tt.Untracked(); len(u) != 0 {
		t.Errorf("存在未绑定的信号读取: %v", u)
	}
	if e := tt.StaticEffects(); len(e) != 0 {
		t.Errorf("存在不再运行的副作用: %v", e)
	}
}
