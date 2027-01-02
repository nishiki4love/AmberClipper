package smartrule

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

type cachedBoardRule struct {
	pinboardID int64
	isSystem   bool
	sortOrder  int
	compiled   *CompiledRule
}

/**
 * Engine 管理全部启用自动归类的智能分组预编译规则缓存，
 * 提供高吞吐的首命中评估（EvaluateFirst）、编辑态实时命中预览（PreviewMatches）及存量历史回溯归类（BackfillExisting）。
 */
type Engine struct {
	repo domain.ClipRepository

	mu     sync.RWMutex
	loaded bool
	rules  []cachedBoardRule
	/** generation 在每次 Invalidate 时递增，用来识别加载途中规则已经过期。 */
	generation uint64
}

/**
 * NewEngine 创建绑定本地资料库仓储的智能分组规则评估引擎。
 * @param repo 剪贴板与分组仓储接口。
 * @returns 初始化完成的 Engine 指针。
 */
func NewEngine(repo domain.ClipRepository) *Engine {
	return &Engine{
		repo: repo,
	}
}

/**
 * Invalidate 清空已编译规则缓存；在分组新建、修改、排序或删除后调用以确保热路径即时感知最新规则。
 */
func (e *Engine) Invalidate() {
	e.mu.Lock()
	e.generation++
	e.loaded = false
	e.rules = nil
	e.mu.Unlock()
}

/**
 * Reload 从持久化仓储重新加载并预编译全部启用自动归类且非加密分组的智能规则，自建分组优先并按 SortOrder 升序缓存。
 * 查询期间若发生 Invalidate，本次结果不写入缓存，避免旧规则（例如刚转为私密的分组）被重新缓存。
 * @param ctx 上下文对象。
 * @returns 仓储查询失败时返回错误。
 */
func (e *Engine) Reload(ctx context.Context) error {
	_, err := e.reload(ctx)
	return err
}

/**
 * reload 加载规则并返回本次快照。规则持续变化时最多重试数次，仍不稳定则返回最新快照但不缓存。
 */
func (e *Engine) reload(ctx context.Context) ([]cachedBoardRule, error) {
	if e.repo == nil {
		return nil, nil
	}
	const maxAttempts = 3
	var rules []cachedBoardRule
	for range maxAttempts {
		e.mu.RLock()
		generation := e.generation
		e.mu.RUnlock()

		loaded, err := e.loadRules(ctx)
		if err != nil {
			return nil, err
		}
		rules = loaded

		e.mu.Lock()
		if e.generation == generation {
			e.rules = rules
			e.loaded = true
			e.mu.Unlock()
			return rules, nil
		}
		e.mu.Unlock()
	}
	return rules, nil
}

/**
 * loadRules 查询分组并编译其中可用于自动归类的规则。
 */
func (e *Engine) loadRules(ctx context.Context) ([]cachedBoardRule, error) {
	boards, err := e.repo.ListPinboards(ctx)
	if err != nil {
		return nil, fmt.Errorf("smartrule: reload pinboards: %w", err)
	}

	compiled := make([]cachedBoardRule, 0, len(boards))
	for _, b := range boards {
		// 强制跳过加密私密分组、未启用自动归类以及无规则 JSON 的手动分组。
		if b.IsEncrypted || !b.AutoApplyEnabled || strings.TrimSpace(b.SmartRuleJSON) == "" {
			continue
		}
		parsed, parseErr := ParseAndValidate(b.SmartRuleJSON)
		if parseErr != nil {
			continue
		}
		cr, compileErr := CompileRule(parsed)
		if compileErr != nil {
			continue
		}
		compiled = append(compiled, cachedBoardRule{
			pinboardID: b.ID,
			isSystem:   b.IsSystem,
			sortOrder:  b.SortOrder,
			compiled:   cr,
		})
	}

	// 内置分组的规则很宽（例如收走全部链接）且排在最前，若按排序直接比较，用户自建的精确规则永远轮不到。
	sort.Slice(compiled, func(i, j int) bool {
		if compiled[i].isSystem != compiled[j].isSystem {
			return compiled[j].isSystem
		}
		if compiled[i].sortOrder != compiled[j].sortOrder {
			return compiled[i].sortOrder < compiled[j].sortOrder
		}
		return compiled[i].pinboardID < compiled[j].pinboardID
	})
	return compiled, nil
}

/**
 * EvaluateFirst 先匹配用户自建分组再匹配内置分组，同类按 SortOrder 依次匹配，返回首个命中智能分组的主键 ID。
 * 强制跳过敏感凭证（IsSecret）与已加密记录，避免敏感凭据误归入常规分组绕过 90 秒自动销毁。
 * @param ctx 上下文对象。
 * @param item 待评估的新收录剪贴板记录。
 * @returns 命中时返回 (pinboardID, true)，未命中返回 (0, false)。
 */
func (e *Engine) EvaluateFirst(ctx context.Context, item domain.ClipItem) (int64, bool) {
	if item.IsSecret || item.ContentType == domain.ContentTypeSecret || item.IsEncrypted {
		return 0, false
	}

	e.mu.RLock()
	loaded := e.loaded
	rules := e.rules
	e.mu.RUnlock()

	if !loaded {
		// 直接使用加载结果，避免与并发 Invalidate 之间再次读到空缓存而漏判。
		var err error
		if rules, err = e.reload(ctx); err != nil {
			return 0, false
		}
	}

	for _, r := range rules {
		if r.compiled.Match(item) {
			return r.pinboardID, true
		}
	}
	return 0, false
}

/**
 * PreviewMatches 针对候选记录集合实时预演规则命中数与命中主键切片，供智能分组编辑器实时展示「预计命中 N 条」。
 * @param items 候选历史记录切片。
 * @param rule 待预演的智能分组规则树。
 * @returns 命中条数、命中记录主键切片，规则非法时返回包装 domain.ErrInvalidRule 的错误。
 */
func PreviewMatches(items []domain.ClipItem, rule domain.SmartRuleGroup) (int, []int64, error) {
	compiled, err := CompileRule(rule)
	if err != nil {
		return 0, nil, err
	}
	matchedIDs := make([]int64, 0, 16)
	for _, it := range items {
		if compiled.Match(it) {
			matchedIDs = append(matchedIDs, it.ID)
		}
	}
	return len(matchedIDs), matchedIDs, nil
}

/**
 * PreviewMatchesFromRepo 分页扫描资料库内全部未删除非加密记录，计算给定规则的实时预计命中总数。
 * @param ctx 上下文对象。
 * @param rule 待预演的规则树。
 * @returns 预计命中记录总数与可能的错误。
 */
func (e *Engine) PreviewMatchesFromRepo(ctx context.Context, rule domain.SmartRuleGroup) (int, error) {
	compiled, err := CompileRule(rule)
	if err != nil {
		return 0, err
	}
	if e.repo == nil {
		return 0, nil
	}

	const pageSize = 500
	offset := 0
	matched := 0
	for {
		res, searchErr := e.repo.Search(ctx, domain.SearchQuery{
			ExcludeEncryptedLocked: true,
			Limit:                  pageSize,
			Offset:                 offset,
		})
		if searchErr != nil {
			return 0, fmt.Errorf("smartrule: preview search: %w", searchErr)
		}
		for _, it := range res.Items {
			if compiled.Match(it) {
				matched++
			}
		}
		if !res.HasMore || len(res.Items) == 0 {
			break
		}
		offset += len(res.Items)
	}
	return matched, nil
}

/**
 * BackfillExisting 将规则回溯应用到已有未删除且非加密的存量历史记录。
 * 强制跳过敏感凭证（IsSecret）与已加密记录；当 onlyUnassigned 为 true 时仅归类尚未归入任何分组的记录。
 * @param ctx 上下文对象。
 * @param pinboardID 目标非加密分组 ID。
 * @param rule 生效的智能分组规则树。
 * @param onlyUnassigned 是否仅覆盖尚未归入其他分组的记录。
 * @returns 本次成功归类的条目数及可能的错误。
 */
func (e *Engine) BackfillExisting(ctx context.Context, pinboardID int64, rule domain.SmartRuleGroup, onlyUnassigned bool) (int, error) {
	if e.repo == nil {
		return 0, fmt.Errorf("%w: nil clip repository", domain.ErrInvalidArgument)
	}
	compiled, err := CompileRule(rule)
	if err != nil {
		return 0, err
	}
	board, err := e.repo.GetPinboard(ctx, pinboardID)
	if err != nil {
		return 0, err
	}
	if board.IsEncrypted {
		return 0, fmt.Errorf("%w: encrypted pinboard does not allow smart rule backfill", domain.ErrInvalidArgument)
	}

	const pageSize = 500
	offset := 0
	assigned := 0
	targetID := pinboardID

	for {
		res, searchErr := e.repo.Search(ctx, domain.SearchQuery{
			ExcludeEncryptedLocked: true,
			Limit:                  pageSize,
			Offset:                 offset,
		})
		if searchErr != nil {
			return assigned, fmt.Errorf("smartrule: backfill scan: %w", searchErr)
		}
		for _, it := range res.Items {
			if onlyUnassigned && it.PinboardID != nil {
				continue
			}
			if it.PinboardID != nil && *it.PinboardID == targetID {
				continue
			}
			if !compiled.Match(it) {
				continue
			}
			assignErr := e.repo.AssignPinboard(ctx, it.ID, &targetID)
			if errors.Is(assignErr, domain.ErrEncryptedItemImmutable) || errors.Is(assignErr, domain.ErrNotFound) {
				// 扫描期间条目被移入私密分组或删除，跳过即可，不中断其余归类。
				continue
			}
			if assignErr != nil {
				return assigned, fmt.Errorf("smartrule: backfill assign item %d: %w", it.ID, assignErr)
			}
			assigned++
		}
		if !res.HasMore || len(res.Items) == 0 {
			break
		}
		offset += len(res.Items)
	}
	return assigned, nil
}
