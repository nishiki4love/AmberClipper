package settings_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/settings"
	"github.com/nishiki4love/AmberClipper/internal/storage"
)

/**
 * TestBatch3SettingsReadWriteAndNormalization 验证批次 3 新增全部设置字段的默认值、
 * 旧版 JSON 向后兼容反序列化、增删恢复会议进程名单及边界归一化持久化。
 */
func TestBatch3SettingsReadWriteAndNormalization(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	svc := settings.NewService(store.Settings())
	initial, err := svc.Load(ctx)
	if err != nil {
		t.Fatalf("load defaults: %v", err)
	}
	if !initial.SmartRuleAutoAssign {
		t.Fatalf("expected SmartRuleAutoAssign default true")
	}
	if initial.ScreenShareAutoBlur {
		t.Fatalf("expected ScreenShareAutoBlur default false")
	}
	if len(initial.ScreenShareProcessList) == 0 {
		t.Fatalf("expected non-empty default ScreenShareProcessList")
	}
	if initial.VaultAutoLockSeconds != domain.DefaultVaultAutoLockSeconds {
		t.Fatalf("expected VaultAutoLockSeconds=%d, got %d", domain.DefaultVaultAutoLockSeconds, initial.VaultAutoLockSeconds)
	}
	if initial.OCREngine != domain.OCREngineAppleVision || initial.OCRModelID != domain.DefaultOCRModelID {
		t.Fatalf("unexpected OCR defaults: engine=%q model=%q", initial.OCREngine, initial.OCRModelID)
	}

	// 旧版配置 JSON（缺失批次 3 全部新字段）反序列化时必须无损补齐安全默认值。
	var legacy domain.AppSettings
	if err := json.Unmarshal([]byte(`{"theme_pack":"cool","panel_opacity":80}`), &legacy); err != nil {
		t.Fatalf("unmarshal legacy json: %v", err)
	}
	legacy = legacy.Normalize()
	if !legacy.SmartRuleAutoAssign || len(legacy.ScreenShareProcessList) == 0 || legacy.VaultAutoLockSeconds != 300 || legacy.OCREngine != domain.OCREngineAppleVision {
		t.Fatalf("legacy settings normalization failed: %+v", legacy)
	}

	// 测试各项 Setter 与边界归一化。
	if err := svc.SetSmartRuleAutoAssign(ctx, false); err != nil {
		t.Fatalf("SetSmartRuleAutoAssign: %v", err)
	}
	if svc.SmartRuleAutoAssign() {
		t.Fatalf("expected SmartRuleAutoAssign false")
	}

	if err := svc.SetScreenShareAutoBlur(ctx, true); err != nil {
		t.Fatalf("SetScreenShareAutoBlur: %v", err)
	}
	if !svc.ScreenShareAutoBlur() {
		t.Fatalf("expected ScreenShareAutoBlur true")
	}

	if err := svc.AddScreenShareProcess(ctx, "CustomMeetApp"); err != nil {
		t.Fatalf("AddScreenShareProcess: %v", err)
	}
	if err := svc.AddScreenShareProcess(ctx, "custommeetapp"); err != nil {
		t.Fatalf("duplicate case-insensitive AddScreenShareProcess: %v", err)
	}
	if err := svc.AddScreenShareProcess(ctx, "   "); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for empty process name, got %v", err)
	}
	if err := svc.RemoveScreenShareProcess(ctx, "zoom.us"); err != nil {
		t.Fatalf("RemoveScreenShareProcess: %v", err)
	}
	if err := svc.ResetScreenShareProcessList(ctx); err != nil {
		t.Fatalf("ResetScreenShareProcessList: %v", err)
	}
	if len(svc.ScreenShareProcessList()) != len(domain.DefaultScreenShareProcessList()) {
		t.Fatalf("expected reset process list length %d, got %d", len(domain.DefaultScreenShareProcessList()), len(svc.ScreenShareProcessList()))
	}

	// VaultAutoLockSeconds 支持 0（隐藏即锁），负数回退 300，超上限钳制 3600。
	if sec, err := svc.SetVaultAutoLockSeconds(ctx, 0); err != nil || sec != 0 {
		t.Fatalf("expected 0 seconds allowed, got %d err=%v", sec, err)
	}
	if sec, err := svc.SetVaultAutoLockSeconds(ctx, -10); err != nil || sec != domain.DefaultVaultAutoLockSeconds {
		t.Fatalf("expected negative fallback 300, got %d err=%v", sec, err)
	}
	if sec, err := svc.SetVaultAutoLockSeconds(ctx, 99999); err != nil || sec != domain.MaxVaultAutoLockSeconds {
		t.Fatalf("expected upper clamp 3600, got %d err=%v", sec, err)
	}

	// OCR 引擎与模型读写及非法枚举拦截。
	if _, err := svc.SetOCREngine(ctx, domain.OCREngine("invalid")); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for invalid OCR engine, got %v", err)
	}
	if eng, err := svc.SetOCREngine(ctx, domain.OCREngineLocalONNX); err != nil || eng != domain.OCREngineLocalONNX {
		t.Fatalf("SetOCREngine failed: eng=%q err=%v", eng, err)
	}
	if id, err := svc.SetOCRModelID(ctx, "pp-ocr-v5-custom"); err != nil || id != "pp-ocr-v5-custom" {
		t.Fatalf("SetOCRModelID failed: id=%q err=%v", id, err)
	}

	// 重建 Service 验证重启后全部字段持久化无损恢复。
	svc2 := settings.NewService(store.Settings())
	reloaded, err := svc2.Load(ctx)
	if err != nil {
		t.Fatalf("reload settings: %v", err)
	}
	if reloaded.SmartRuleAutoAssign || !reloaded.ScreenShareAutoBlur || reloaded.VaultAutoLockSeconds != domain.MaxVaultAutoLockSeconds || reloaded.OCREngine != domain.OCREngineLocalONNX || reloaded.OCRModelID != "pp-ocr-v5-custom" {
		t.Fatalf("persisted batch3 settings mismatch: %+v", reloaded)
	}
}
