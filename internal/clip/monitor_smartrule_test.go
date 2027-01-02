package clip_test

import (
	"context"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/settings"
	"github.com/nishiki4love/AmberClipper/internal/smartrule"
	"github.com/nishiki4love/AmberClipper/internal/storage"
	"github.com/nishiki4love/AmberClipper/modules/macbridge"
)

/**
 * TestMonitorSmartRuleAutoAssignAndToggle 验证剪贴板监听引擎接入 smartrule.Engine 后：
 * 1. 新收录普通内容按自定义智能分组规则自动归类；
 * 2. 敏感凭证强制跳过不归类；
 * 3. 关闭 SmartRuleAutoAssign 总开关后停止自动归类。
 */
func TestMonitorSmartRuleAutoAssignAndToggle(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	settingsSvc := settings.NewService(store.Settings())
	_, _ = settingsSvc.Load(ctx)

	ruleJSON, err := smartrule.MarshalRule(domain.SmartRuleGroup{
		Version: 1,
		Match:   domain.RuleMatchAll,
		Conditions: []domain.SmartRuleCondition{
			{Field: domain.RuleFieldSourceApp, Operator: domain.RuleOpEq, Value: "Xcode"},
			{Field: domain.RuleFieldRegex, Operator: domain.RuleOpMatches, Value: `TICKET-\d+`},
		},
	})
	if err != nil {
		t.Fatalf("marshal rule: %v", err)
	}
	ticketBoard := &domain.Pinboard{
		Name:             "研发工单",
		ColorToken:       "amber",
		SortOrder:        0,
		SmartRuleJSON:    ruleJSON,
		SmartRuleVersion: 1,
		AutoApplyEnabled: true,
	}
	if err := store.Clips().CreatePinboard(ctx, ticketBoard); err != nil {
		t.Fatalf("create ticket board: %v", err)
	}

	engine := smartrule.NewEngine(store.Clips())
	fakeBridge := macbridge.NewFakeBridge()
	monitor := clip.NewMonitor(clip.MonitorOptions{
		Bridge:     fakeBridge,
		Repo:       store.Clips(),
		Settings:   settingsSvc,
		SmartRules: engine,
		Clock:      func() time.Time { return time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC) },
	})

	// 1. 命中智能分组规则的普通文本自动归入「研发工单」。
	fakeBridge.SimulateTextCopy("修复 TICKET-1024 布局闪烁问题", "", "com.apple.dt.Xcode", "Xcode")
	ev, err := monitor.PollOnce(ctx)
	if err != nil || ev == nil {
		t.Fatalf("PollOnce matched text failed: ev=%+v err=%v", ev, err)
	}
	if ev.Item.PinboardID == nil || *ev.Item.PinboardID != ticketBoard.ID {
		t.Fatalf("expected auto-assigned to ticketBoard %d, got %v", ticketBoard.ID, ev.Item.PinboardID)
	}

	// 2. 敏感凭证即便来自 Xcode 且包含匹配正则也必须强制跳过不归类。
	fakeBridge.SimulateTextCopy("TICKET-9999 sk-live-9a8b7c6d5e4f3a2b1c0d7a9f", "", "com.apple.dt.Xcode", "Xcode")
	evSecret, err := monitor.PollOnce(ctx)
	if err != nil || evSecret == nil {
		t.Fatalf("PollOnce secret failed: ev=%+v err=%v", evSecret, err)
	}
	if !evSecret.Item.IsSecret || evSecret.Item.PinboardID != nil {
		t.Fatalf("secret item must not be auto-assigned: isSecret=%v pinboard=%v", evSecret.Item.IsSecret, evSecret.Item.PinboardID)
	}

	// 3. 关闭 SmartRuleAutoAssign 后，新收录不再自动归入智能分组。
	if err := settingsSvc.SetSmartRuleAutoAssign(ctx, false); err != nil {
		t.Fatalf("disable SmartRuleAutoAssign: %v", err)
	}
	fakeBridge.SimulateTextCopy("修复 TICKET-2048 缓存失效", "", "com.apple.dt.Xcode", "Xcode")
	evOff, err := monitor.PollOnce(ctx)
	if err != nil || evOff == nil {
		t.Fatalf("PollOnce with auto assign disabled failed: ev=%+v err=%v", evOff, err)
	}
	if evOff.Item.PinboardID != nil {
		t.Fatalf("expected no auto-assignment when disabled, got pinboard=%d", *evOff.Item.PinboardID)
	}
}
