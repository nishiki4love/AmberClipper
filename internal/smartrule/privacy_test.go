package smartrule

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/storage"
)

/** hookRepo 在 ListPinboards 取得结果之后、返回之前执行一次回调，用于制造确定的交错。 */
type hookRepo struct {
	domain.ClipRepository
	afterList func()
}

func (r *hookRepo) ListPinboards(ctx context.Context) ([]domain.Pinboard, error) {
	boards, err := r.ClipRepository.ListPinboards(ctx)
	if run := r.afterList; run != nil {
		r.afterList = nil
		run()
	}
	return boards, err
}

func textRuleBoard(t *testing.T, repo domain.ClipRepository, name string) *domain.Pinboard {
	t.Helper()
	raw, err := MarshalRule(domain.SmartRuleGroup{
		Match:      domain.RuleMatchAny,
		Conditions: []domain.SmartRuleCondition{{Field: domain.RuleFieldContentType, Operator: domain.RuleOpEq, Value: "link", Negate: true}},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	board := &domain.Pinboard{Name: name, SmartRuleJSON: raw, SmartRuleVersion: 1, AutoApplyEnabled: true, SortOrder: -1}
	if err := repo.CreatePinboard(context.Background(), board); err != nil {
		t.Fatalf("create board: %v", err)
	}
	return board
}

func sealBoard(t *testing.T, store *storage.Store, boardID int64) {
	t.Helper()
	if err := store.Vaults().CreateVault(context.Background(), &domain.EncryptedVaultMeta{
		PinboardID: boardID, KDFSalt: []byte{1}, WrappedDEK: []byte{1}, VerifierCiphertext: []byte{1},
		RecoveryKeyHash: []byte{1}, RecoveryWrappedDEK: []byte{1},
	}); err != nil {
		t.Fatalf("create vault: %v", err)
	}
}

/**
 * TestInvalidateDuringLoadIsNotLost 验证规则加载途中分组转为私密并触发 Invalidate 时，
 * 旧快照不会写回缓存，内容也不会归入该私密分组。
 */
func TestInvalidateDuringLoadIsNotLost(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	repo := &hookRepo{ClipRepository: store.Clips()}
	board := textRuleBoard(t, repo, "即将私密")
	engine := NewEngine(repo)
	item := domain.ClipItem{ContentType: domain.ContentTypeText, ContentText: "hello"}

	repo.afterList = func() {
		sealBoard(t, store, board.ID)
		engine.Invalidate()
	}
	if id, ok := engine.EvaluateFirst(ctx, item); ok {
		t.Fatalf("加载途中转为私密的分组 %d 仍被命中", id)
	}
	if id, ok := engine.EvaluateFirst(ctx, item); ok {
		t.Fatalf("过期规则被缓存，命中 %d", id)
	}

	next := textRuleBoard(t, repo, "新分组")
	if _, ok := engine.EvaluateFirst(ctx, item); ok {
		t.Fatalf("未 Invalidate 前应使用缓存")
	}
	engine.Invalidate()
	if id, ok := engine.EvaluateFirst(ctx, item); !ok || id != next.ID {
		t.Fatalf("Invalidate 后应命中新分组: %d %v", id, ok)
	}
}

/**
 * TestSensitiveAndEncryptedNeverAssigned 验证即使规则为宽松取反匹配，
 * 敏感凭证、密文条目与私密分组也不会参与自动归类或历史回溯。
 */
func TestSensitiveAndEncryptedNeverAssigned(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	board := textRuleBoard(t, store.Clips(), "全收")
	engine := NewEngine(store.Clips())
	for name, item := range map[string]domain.ClipItem{
		"敏感标记": {ContentType: domain.ContentTypeText, IsSecret: true, ContentText: "x"},
		"敏感类型": {ContentType: domain.ContentTypeSecret, ContentText: "x"},
		"密文条目": {ContentType: domain.ContentTypeText, IsEncrypted: true},
	} {
		if id, ok := engine.EvaluateFirst(ctx, item); ok {
			t.Errorf("%s 被归入 %d", name, id)
		}
	}

	secret := &domain.ClipItem{ContentType: domain.ContentTypeSecret, IsSecret: true, ContentText: "sk", ContentHash: "s"}
	plain := &domain.ClipItem{ContentType: domain.ContentTypeText, ContentText: "ok", ContentHash: "p"}
	for _, it := range []*domain.ClipItem{secret, plain} {
		if err := store.Clips().Create(ctx, it); err != nil {
			t.Fatalf("create: %v", err)
		}
	}
	rule, _ := ParseAndValidate(board.SmartRuleJSON)
	if n, err := engine.BackfillExisting(ctx, board.ID, rule, false); err != nil || n != 1 {
		t.Fatalf("回溯应只归类普通条目: n=%d err=%v", n, err)
	}
	if got, _ := store.Clips().GetByID(ctx, secret.ID); got.PinboardID != nil {
		t.Errorf("敏感凭证被回溯归类")
	}
	vaultBoard := textRuleBoard(t, store.Clips(), "私密")
	sealBoard(t, store, vaultBoard.ID)
	if _, err := engine.BackfillExisting(ctx, vaultBoard.ID, rule, false); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Errorf("私密分组不允许回溯归类，实际 %v", err)
	}
}

/**
 * TestRegexLengthLimit 验证三类支持正则的字段都限制表达式长度，边界值可用、超出一字节即拒绝。
 */
func TestRegexLengthLimit(t *testing.T) {
	for _, field := range []domain.RuleField{domain.RuleFieldRegex, domain.RuleFieldSourceApp, domain.RuleFieldDomain} {
		build := func(n int) domain.SmartRuleGroup {
			return domain.SmartRuleGroup{Match: domain.RuleMatchAll, Conditions: []domain.SmartRuleCondition{
				{Field: field, Operator: domain.RuleOpMatches, Value: strings.Repeat("a", n)},
			}}
		}
		if err := Validate(build(maxRegexLength)); err != nil {
			t.Errorf("%s: 边界长度应允许: %v", field, err)
		}
		if err := Validate(build(maxRegexLength + 1)); !errors.Is(err, domain.ErrInvalidRule) {
			t.Errorf("%s: 超长正则应拒绝: %v", field, err)
		}
	}
}
