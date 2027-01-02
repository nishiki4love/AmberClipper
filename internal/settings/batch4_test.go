package settings_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/settings"
	"github.com/nishiki4love/AmberClipper/internal/storage"
)

/**
 * TestBatch4SyncAndLanguageSettings 验证同步与语言设置默认关闭、归一化、持久化，以及凭证不会进入设置表。
 */
func TestBatch4SyncAndLanguageSettings(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer store.Close()
	svc := settings.NewService(store.Settings())
	assertDefaults := func(cfg domain.AppSettings) {
		t.Helper()
		if cfg.SyncEnabled || cfg.SyncActive() || cfg.SyncIncludeImages || cfg.SyncTransport != domain.SyncTransportNone ||
			cfg.SyncWebDAVURL != "" || cfg.SyncWebDAVUsername != "" || cfg.SyncDeviceName != "" ||
			cfg.SyncIntervalMinutes != domain.DefaultSyncIntervalMinutes || cfg.InterfaceLanguage != domain.InterfaceLanguageSystem {
			t.Fatalf("同步默认应全部关闭: %+v", cfg)
		}
	}
	initial, err := svc.Load(ctx)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	assertDefaults(initial)
	var legacy domain.AppSettings
	if err := json.Unmarshal([]byte(`{"panel_opacity":80}`), &legacy); err != nil {
		t.Fatalf("legacy: %v", err)
	}
	assertDefaults(legacy.Normalize())

	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(svc.SetSyncEnabled(ctx, true))
	if svc.Current().SyncActive() {
		t.Errorf("未选择传输方式时不应运行同步")
	}
	check(svc.SetSyncTransport(ctx, domain.SyncTransportWebDAV))
	check(svc.SetSyncIncludeImages(ctx, true))
	check(svc.SetInterfaceLanguage(ctx, domain.InterfaceLanguageEn))
	if url, err := svc.SetSyncWebDAV(ctx, "  HTTPS://dav.example.com/clips ", " me "); err != nil || url != "https://dav.example.com/clips" {
		t.Errorf("url=%q err=%v", url, err)
	}
	for in, want := range map[int]int{0: 15, -3: 15, 5: 5, 99999: 1440} {
		if got, err := svc.SetSyncIntervalMinutes(ctx, in); err != nil || got != want {
			t.Errorf("间隔 %d 归一化为 %d，期望 %d (err=%v)", in, got, want, err)
		}
	}
	if name, err := svc.SetSyncDeviceName(ctx, " "+strings.Repeat("机", 80)); err != nil || name != strings.Repeat("机", 64) {
		t.Errorf("设备名应截断到 64 字符: %d err=%v", len([]rune(name)), err)
	}

	for _, bad := range []string{"https://me:hunter2@dav.example.com/", "https://hunter2@dav.example.com/", "https://dav.example.com/?token=hunter2",
		"ftp://dav.example.com", "dav.example.com", "https://", "https://a b:hunter2@x%zz"} {
		if _, err := svc.SetSyncWebDAV(ctx, bad, "me"); !errors.Is(err, domain.ErrInvalidArgument) || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%q 应被拒绝且错误不含凭证: %v", bad, err)
		}
		// 绕过专用方法整体保存时同样不得落盘。
		if _, err := svc.Update(ctx, func(cfg *domain.AppSettings) { cfg.SyncWebDAVURL = bad }); err != nil {
			t.Fatalf("update: %v", err)
		}
		raw, err := store.Settings().GetRaw(ctx, "app_settings")
		if err != nil || strings.Contains(raw, "hunter2") {
			t.Errorf("凭证进入了设置表: err=%v", err)
		}
	}
	if err := svc.SetSyncTransport(ctx, "smtp"); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Errorf("非法传输方式: %v", err)
	}
	if err := svc.SetInterfaceLanguage(ctx, "fr"); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Errorf("不支持的语言: %v", err)
	}

	reloaded, err := settings.NewService(store.Settings()).Load(ctx)
	if err != nil || !reloaded.SyncActive() || reloaded.SyncTransport != domain.SyncTransportWebDAV || !reloaded.SyncIncludeImages ||
		reloaded.InterfaceLanguage != domain.InterfaceLanguageEn || reloaded.SyncWebDAVUsername != "me" {
		t.Errorf("重启后设置应保留: %+v err=%v", reloaded, err)
	}
	raw, err := json.Marshal(reloaded)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"password", "passphrase", "secret_key", "token"} {
		if strings.Contains(strings.ToLower(string(raw)), `"`+key) || strings.Contains(string(raw), "_"+key+`"`) {
			t.Errorf("设置中出现凭证字段 %q", key)
		}
	}
}
