package smartrule

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/storage"
)

func intPtr(v int) *int { return &v }

/**
 * TestParseAndValidateCompatibilityAndRejection 验证 v1 规则树解析、旧扁平 JSON 向下兼容，
 * 以及非法正则、未知字段、非法运算符与越界字符数范围的严格拒绝。
 */
func TestParseAndValidateCompatibilityAndRejection(t *testing.T) {
	// 1. 兼容旧版扁平规则 JSON。
	legacy, err := ParseAndValidate(`{"content_types":["code","color"]}`)
	if err != nil {
		t.Fatalf("parse legacy rule: %v", err)
	}
	if legacy.Version != 1 || legacy.Match != domain.RuleMatchAll || len(legacy.Conditions) != 1 {
		t.Fatalf("unexpected upgraded legacy rule: %+v", legacy)
	}

	// 2. 非法正则、越界 char_count 与空条件均必须返回 domain.ErrInvalidRule。
	invalidCases := []struct {
		name string
		raw  string
	}{
		{"empty_json", ""},
		{"empty_conditions", `{"version":1,"match":"all","conditions":[]}`},
		{"bad_match_mode", `{"version":1,"match":"xor","conditions":[{"field":"content_type","operator":"eq","value":"text"}]}`},
		{"bad_regex", `{"version":1,"match":"all","conditions":[{"field":"regex","operator":"matches","value":"([unclosed"}]}`},
		{"bad_char_count_range", `{"version":1,"match":"all","conditions":[{"field":"char_count","operator":"between","min":100,"max":10}]}`},
		{"negative_char_count", `{"version":1,"match":"all","conditions":[{"field":"char_count","operator":"gte","min":-1}]}`},
		{"bad_content_type", `{"version":1,"match":"all","conditions":[{"field":"content_type","operator":"in","values":["unknown_type"]}]}`},
		{"incompatible_operator", `{"version":1,"match":"all","conditions":[{"field":"char_count","operator":"contains","value":"10"}]}`},
	}
	for _, tc := range invalidCases {
		if _, parseErr := ParseAndValidate(tc.raw); !errors.Is(parseErr, domain.ErrInvalidRule) {
			t.Errorf("case %s: expected ErrInvalidRule, got %v", tc.name, parseErr)
		}
	}
}

/**
 * TestCompiledRuleAllFieldsAndCombinators 验证 5 类条件字段（内容类型、来源应用、域名含子域名、
 * 正则与字符数范围）、AND/OR 组合逻辑、Negate 取反，以及强制跳过敏感凭证与加密记录。
 */
func TestCompiledRuleAllFieldsAndCombinators(t *testing.T) {
	rule := domain.SmartRuleGroup{
		Version: 1,
		Match:   domain.RuleMatchAll,
		Conditions: []domain.SmartRuleCondition{
			{Field: domain.RuleFieldContentType, Operator: domain.RuleOpIn, Values: []string{"link", "text"}},
			{Field: domain.RuleFieldSourceApp, Operator: domain.RuleOpContains, Value: "Safari"},
			{Field: domain.RuleFieldDomain, Operator: domain.RuleOpEq, Value: "github.com"},
			{Field: domain.RuleFieldRegex, Operator: domain.RuleOpMatches, Value: `pull/\d+`},
			{Field: domain.RuleFieldCharCount, Operator: domain.RuleOpBetween, Min: intPtr(10), Max: intPtr(120)},
		},
	}
	compiled, err := CompileRule(rule)
	if err != nil {
		t.Fatalf("compile rule: %v", err)
	}

	goodItem := domain.ClipItem{
		ID:             1,
		ContentType:    domain.ContentTypeLink,
		ContentText:    "https://docs.github.com/org/repo/pull/42",
		SourceApp:      "Safari",
		SourceBundleID: "com.apple.Safari",
	}
	if !compiled.Match(goodItem) {
		t.Fatalf("expected goodItem to match all 5 conditions")
	}

	// 强制跳过敏感凭证与加密记录。
	secretItem := goodItem
	secretItem.IsSecret = true
	if compiled.Match(secretItem) {
		t.Fatalf("secret item must never match smart rule")
	}
	encItem := goodItem
	encItem.IsEncrypted = true
	if compiled.Match(encItem) {
		t.Fatalf("encrypted item must never match smart rule")
	}

	// 验证 OR 模式与 Negate 取反。
	orRule := domain.SmartRuleGroup{
		Version: 1,
		Match:   domain.RuleMatchAny,
		Conditions: []domain.SmartRuleCondition{
			{Field: domain.RuleFieldSourceApp, Operator: domain.RuleOpEq, Value: "Xcode"},
			{Field: domain.RuleFieldContentType, Operator: domain.RuleOpEq, Value: "text", Negate: true},
		},
	}
	orCompiled, err := CompileRule(orRule)
	if err != nil {
		t.Fatalf("compile OR rule: %v", err)
	}
	if !orCompiled.Match(domain.ClipItem{ContentType: domain.ContentTypeCode, SourceApp: "Notes"}) {
		t.Fatalf("expected negated non-text condition to match in OR mode")
	}
	if orCompiled.Match(domain.ClipItem{ContentType: domain.ContentTypeText, SourceApp: "Notes"}) {
		t.Fatalf("expected text from Notes not to match OR rule")
	}
}

/**
 * TestEnginePriorityInvalidatePreviewBackfillAndConcurrency 验证 Engine 按 SortOrder 优先级匹配、
 * 跳过加密分组与敏感凭证、Invalidate 热刷新、PreviewMatches、BackfillExisting 以及并发竞态安全。
 */
func TestEnginePriorityInvalidatePreviewBackfillAndConcurrency(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	// 创建高优先级自定义智能分组（SortOrder=1 优先于系统分组 SortOrder=2「网页书签」）。
	ghRule := domain.SmartRuleGroup{
		Version: 1,
		Match:   domain.RuleMatchAll,
		Conditions: []domain.SmartRuleCondition{
			{Field: domain.RuleFieldDomain, Operator: domain.RuleOpEq, Value: "github.com"},
		},
	}
	ghRuleJSON, err := MarshalRule(ghRule)
	if err != nil {
		t.Fatalf("marshal gh rule: %v", err)
	}
	ghBoard := &domain.Pinboard{
		Name:             "GitHub 链接",
		ColorToken:       "amber",
		SortOrder:        1,
		SmartRuleJSON:    ghRuleJSON,
		SmartRuleVersion: 1,
		AutoApplyEnabled: true,
	}
	if err := store.Clips().CreatePinboard(ctx, ghBoard); err != nil {
		t.Fatalf("create ghBoard: %v", err)
	}

	// 创建一个加密分组，即便写入规则 JSON 也必须被 Engine 忽略。
	encBoard := &domain.Pinboard{
		Name:             "私密分组",
		ColorToken:       "sage",
		SortOrder:        -1,
		SmartRuleJSON:    ghRuleJSON,
		SmartRuleVersion: 1,
		AutoApplyEnabled: true,
		IsEncrypted:      true,
	}
	if err := store.Clips().CreatePinboard(ctx, encBoard); err != nil {
		t.Fatalf("create encBoard: %v", err)
	}

	engine := NewEngine(store.Clips())

	ghLink := domain.ClipItem{
		ID:          10,
		ContentType: domain.ContentTypeLink,
		ContentText: "https://github.com/egoist/mygo",
		ContentHash: "h-gh-1",
	}
	matchedID, ok := engine.EvaluateFirst(ctx, ghLink)
	if !ok || matchedID != ghBoard.ID {
		t.Fatalf("expected high-priority ghBoard (%d), got (%d, %v)", ghBoard.ID, matchedID, ok)
	}

	// 敏感凭证绝不被归类。
	secretGH := ghLink
	secretGH.IsSecret = true
	if id, matched := engine.EvaluateFirst(ctx, secretGH); matched {
		t.Fatalf("secret item must not be auto-assigned, got board %d", id)
	}

	// 禁用 ghBoard 自动归类并 Invalidate 后，应落到系统分组「网页书签」。
	ghBoard.AutoApplyEnabled = false
	if err := store.Clips().UpdatePinboard(ctx, ghBoard); err != nil {
		t.Fatalf("disable ghBoard: %v", err)
	}
	engine.Invalidate()
	fallbackID, ok := engine.EvaluateFirst(ctx, ghLink)
	if !ok || fallbackID == ghBoard.ID {
		t.Fatalf("expected fallback to system bookmarks after invalidate, got (%d, %v)", fallbackID, ok)
	}

	// PreviewMatches 与 BackfillExisting 测试。
	for i, txt := range []string{
		"https://github.com/a/1",
		"https://github.com/b/2",
		"https://example.com/3",
	} {
		it := &domain.ClipItem{
			ContentType: domain.ContentTypeLink,
			ContentText: txt,
			ContentHash: "bf-" + string(rune('a'+i)),
		}
		if err := store.Clips().Create(ctx, it); err != nil {
			t.Fatalf("seed item %d: %v", i, err)
		}
	}
	previewCnt, err := engine.PreviewMatchesFromRepo(ctx, ghRule)
	if err != nil || previewCnt != 2 {
		t.Fatalf("expected preview count 2, got %d err=%v", previewCnt, err)
	}
	assignedCnt, err := engine.BackfillExisting(ctx, ghBoard.ID, ghRule, true)
	if err != nil || assignedCnt != 2 {
		t.Fatalf("expected backfill count 2, got %d err=%v", assignedCnt, err)
	}

	// 并发评估 + Invalidate 竞态验证。
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				if idx%3 == 0 && j%5 == 0 {
					engine.Invalidate()
				}
				_, _ = engine.EvaluateFirst(ctx, ghLink)
			}
		}(i)
	}
	wg.Wait()
}
