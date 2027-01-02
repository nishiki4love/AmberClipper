/**
 * @file internal/ui/pinboard_editor.go
 * @description 无边框毛玻璃智能分组规则编辑器（宽 580px，F-05）。
 * 支持手动分组、智能规则分组与加密私密分组三种模式切换；
 * 智能规则模式支持全部满足（AND）/ 任一满足（OR）组合逻辑与动态条件行
 * （内容类型、来源应用、域名、正则含实时合法性校验提示、字符数范围），
 * 并提供异步预计命中计数展示、保存/取消与删除分组双选项确认拦截。
 * 严格遵循 DESIGN.md 无边框毛玻璃规范与 MyGo 单次视图构建原则。
 */
package ui

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * PinboardEditorMode 描述分组的业务类型模式（手动 / 智能规则 / 加密私密）。
 */
type PinboardEditorMode string

const (
	/** PinboardModeManual 表示用户手动归类的普通分组。 */
	PinboardModeManual PinboardEditorMode = "manual"
	/** PinboardModeSmart 表示按结构化条件自动归类的智能分组。 */
	PinboardModeSmart PinboardEditorMode = "smart"
	/** PinboardModeEncrypted 表示需口令解锁的本地加密私密分组。 */
	PinboardModeEncrypted PinboardEditorMode = "encrypted"
)

/**
 * SmartRuleMatchMode 描述多条规则条件之间的逻辑组合方式。
 */
type SmartRuleMatchMode string

const (
	/** SmartRuleMatchAll 表示全部条件同时满足（AND）。 */
	SmartRuleMatchAll SmartRuleMatchMode = "all"
	/** SmartRuleMatchAny 表示任意一条条件满足（OR）。 */
	SmartRuleMatchAny SmartRuleMatchMode = "any"
)

/**
 * SmartRuleFieldKind 描述单条智能规则匹配的目标字段类型。
 */
type SmartRuleFieldKind string

const (
	/** SmartRuleFieldContentType 按剪贴板内容类型匹配。 */
	SmartRuleFieldContentType SmartRuleFieldKind = "content_type"
	/** SmartRuleFieldSourceApp 按来源应用名称或 Bundle ID 匹配。 */
	SmartRuleFieldSourceApp SmartRuleFieldKind = "source_app"
	/** SmartRuleFieldDomain 按链接域名匹配。 */
	SmartRuleFieldDomain SmartRuleFieldKind = "domain"
	/** SmartRuleFieldRegex 按正则表达式匹配正文与标题。 */
	SmartRuleFieldRegex SmartRuleFieldKind = "regex"
	/** SmartRuleFieldCharCount 按正文字符数范围匹配。 */
	SmartRuleFieldCharCount SmartRuleFieldKind = "char_count"
)

/**
 * SmartRuleOpKind 描述单条规则条件的比较操作符。
 */
type SmartRuleOpKind string

const (
	/** SmartRuleOpEquals 精确相等。 */
	SmartRuleOpEquals SmartRuleOpKind = "equals"
	/** SmartRuleOpContains 包含子串。 */
	SmartRuleOpContains SmartRuleOpKind = "contains"
	/** SmartRuleOpNotContains 不包含子串。 */
	SmartRuleOpNotContains SmartRuleOpKind = "not_contains"
	/** SmartRuleOpMatchesRegex 匹配正则表达式。 */
	SmartRuleOpMatchesRegex SmartRuleOpKind = "matches"
	/** SmartRuleOpGTE 大于等于（用于字符数范围）。 */
	SmartRuleOpGTE SmartRuleOpKind = "gte"
	/** SmartRuleOpLTE 小于等于（用于字符数范围）。 */
	SmartRuleOpLTE SmartRuleOpKind = "lte"
	/** SmartRuleOpNotEquals 不等于任何一个候选值。 */
	SmartRuleOpNotEquals SmartRuleOpKind = "not_equals"
	/** SmartRuleOpNotMatches 不匹配正则表达式。 */
	SmartRuleOpNotMatches SmartRuleOpKind = "not_matches"
	/** SmartRuleOpBetween 处于闭区间内（用于字符数范围，值形如 10-200）。 */
	SmartRuleOpBetween SmartRuleOpKind = "between"
	/** SmartRuleOpNotBetween 处于闭区间外（用于字符数范围，值形如 10-200）。 */
	SmartRuleOpNotBetween SmartRuleOpKind = "not_between"
)

/**
 * PinboardRuleCondition 表示规则编辑器中的单条动态条件行。
 */
type PinboardRuleCondition struct {
	/** RowID 为稳定行标识，供 ui.For 精确复用行节点。 */
	RowID int64
	/** Field 为匹配字段类型。 */
	Field SmartRuleFieldKind
	/** Operator 为比较操作符。 */
	Operator SmartRuleOpKind
	/**
	 * Value 为输入匹配值（内容类型枚举、应用名、域名、正则或数字字符串）。
	 * 操作符为「等于」「不等于」时可用中英文逗号分隔多个值，用 SplitRuleValues 与 JoinRuleValues 互转，
	 * 值本身含逗号时用英文双引号包裹。「介于」「不介于」的值由 ParseRuleCharRange 解析。
	 * 应用与域名的「包含」类操作只接受单个值，同样支持双引号写法；正则原样保留。
	 */
	Value string
}

/**
 * PinboardEditorSpec 描述打开智能分组规则编辑器时的初始数据快照。
 */
type PinboardEditorSpec struct {
	/** PinboardID 为 0 时表示新建分组，大于 0 时表示编辑已有分组。 */
	PinboardID int64
	/** Name 为初始分组名称。 */
	Name string
	/** AccentKey 为克制主题色点标识（如 "amber" / "sage" / "indigo" / "slate" / "rose"）。 */
	AccentKey string
	/** Mode 为分组类型（手动 / 智能规则 / 加密私密）。 */
	Mode PinboardEditorMode
	/** MatchMode 为条件逻辑组合方式（all / any）。 */
	MatchMode SmartRuleMatchMode
	/** AutoApplyEnabled 控制新收录的非敏感内容是否自动套用该规则。 */
	AutoApplyEnabled bool
	/** Conditions 为初始条件行列表。 */
	Conditions []PinboardRuleCondition
	/** IsSystem 表示内置系统分组，不提供删除入口。 */
	IsSystem bool
	/** PreviewCount 为初始预计命中条数。 */
	PreviewCount int
}

/**
 * PinboardEditorDraft 为点击保存时向领域层输出的完整分组配置草稿。
 */
type PinboardEditorDraft struct {
	/** PinboardID 为目标分组 ID（新建时为 0）。 */
	PinboardID int64
	/** Name 为去除首尾空白后的分组名称。 */
	Name string
	/** AccentKey 为所选主题色点标识。 */
	AccentKey string
	/** Mode 为分组模式。 */
	Mode PinboardEditorMode
	/** MatchMode 为条件组合逻辑。 */
	MatchMode SmartRuleMatchMode
	/** AutoApplyEnabled 为自动归类开关。 */
	AutoApplyEnabled bool
	/** Conditions 为当前有效条件列表副本。 */
	Conditions []PinboardRuleCondition
}

/**
 * PinboardEditorActions 定义智能分组规则编辑器向业务层抛出的回调集合。
 */
type PinboardEditorActions struct {
	/** OnPreviewChange 在规则变更后触发异步预计命中计算（返回前可将 PreviewLoading 置为 true）。 */
	OnPreviewChange func(draft PinboardEditorDraft)
	/** OnSave 点击保存且校验通过后触发；新建私密分组时由上层建组并打开 VaultModal 设置口令。 */
	OnSave func(draft PinboardEditorDraft)
	/** OnDeletePinboardOnly 用户确认「仅删分组保留历史」时触发；私密分组须先解密还原为普通历史。 */
	OnDeletePinboardOnly func(pinboardID int64)
	/** OnDeleteWithItems 用户确认连同记录删除时触发：普通分组移入回收站，私密分组永久删除且不进回收站。 */
	OnDeleteWithItems func(pinboardID int64)
	/** OnCancel 点击取消或按 Esc 关闭编辑器时触发。 */
	OnCancel func()
}

/**
 * PinboardAccentOption 定义编辑器内克制低饱和色点选项。
 */
type PinboardAccentOption struct {
	Key   string
	Label func() string
	Color theme.RGBA
}

/**
 * pinboardAccentOptions 返回 5 枚克制低饱和分组色点（遵循 DESIGN.md 去霓虹规范）。
 */
func pinboardAccentOptions() []PinboardAccentOption {
	return []PinboardAccentOption{
		{Key: "amber", Label: locales.PinboardAccentAmber, Color: theme.RGB(0xB8, 0x7D, 0x28)},
		{Key: "sage", Label: locales.PinboardAccentSage, Color: theme.RGB(0x4D, 0x7C, 0x66)},
		{Key: "indigo", Label: locales.PinboardAccentIndigo, Color: theme.RGB(0x4A, 0x6F, 0xA5)},
		{Key: "slate", Label: locales.PinboardAccentSlate, Color: theme.RGB(0x5A, 0x6B, 0x73)},
		{Key: "clay", Label: locales.PinboardAccentClay, Color: theme.RGB(0xA6, 0x60, 0x52)},
	}
}

/**
 * pinboardAccentColor 按已保存的色点键返回对应颜色，未知键返回 false。
 */
func pinboardAccentColor(key string) (theme.RGBA, bool) {
	for _, opt := range pinboardAccentOptions() {
		if opt.Key == key {
			return opt.Color, true
		}
	}
	return theme.RGBA{}, false
}

/**
 * PinboardEditorState 持有无边框智能分组规则编辑器的全部响应式信号状态。
 */
type PinboardEditorState struct {
	/** Theme 为语义主题响应式信号。 */
	Theme *ui.Signal[theme.Theme]
	/** Open 控制规则编辑器浮层显隐。 */
	Open *ui.Signal[bool]
	/** PinboardID 为当前编辑分组 ID（0 表示新建）。 */
	PinboardID *ui.Signal[int64]
	/** Name 绑定分组名称无边框输入框。 */
	Name *ui.Signal[string]
	/** AccentKey 保存当前选中的克制色点键。 */
	AccentKey *ui.Signal[string]
	/** Mode 保存分组类型（手动 / 智能规则 / 加密私密）。 */
	Mode *ui.Signal[PinboardEditorMode]
	/** MatchMode 保存组合逻辑（all / any）。 */
	MatchMode *ui.Signal[SmartRuleMatchMode]
	/** AutoApplyEnabled 控制是否自动归类新收录内容。 */
	AutoApplyEnabled *ui.Signal[bool]
	/** Conditions 保存动态条件行列表。 */
	Conditions *ui.Signal[[]PinboardRuleCondition]
	/** PreviewCount 保存异步预计命中的历史记录条数。 */
	PreviewCount *ui.Signal[int]
	/** PreviewLoading 指示是否正在计算预计命中条数。 */
	PreviewLoading *ui.Signal[bool]
	/** ValidationError 保存保存前校验失败时的中文提示。 */
	ValidationError *ui.Signal[string]
	/** Confirm 为删除分组双选项二次确认弹窗状态。 */
	Confirm *ConfirmDialogState
	/** IsSystem 标记当前编辑的是内置系统分组。 */
	IsSystem *ui.Signal[bool]
	/** Actions 为编辑器外部回调集合。 */
	Actions PinboardEditorActions

	/** savedMode 为打开时分组已落库的类型，新建时为空；类型切换限制与删除文案以它为准。 */
	savedMode *ui.Signal[PinboardEditorMode]
	/** onEscape 由主面板注入，让 Esc 按全局浮层顺序逐层退出；独立使用时为空。 */
	onEscape  func() bool
	nextRowID int64
	/** validation 让 ValidationError 中由编辑器写入的提示随界面语言更新。 */
	validation liveText
	/**
	 * storedName 与 shownName 为打开时分组的库内名称与展示名称。系统分组在英文界面显示译名，
	 * 用户没有改动时 Draft 仍返回库内名称，避免保存规则顺带改名。
	 */
	storedName, shownName string
}

/**
 * NewPinboardEditorState 初始化智能分组规则编辑器状态模型。
 * @param th 语义主题信号（nil 时回退默认暖玉琥珀）。
 * @param actions 规则预览、保存、删除与取消回调集合。
 * @returns 初始化完成的 PinboardEditorState 指针。
 */
func NewPinboardEditorState(th *ui.Signal[theme.Theme], actions PinboardEditorActions) *PinboardEditorState {
	if th == nil {
		th = ui.NewSignal(theme.WarmJadeAmber)
	}
	return &PinboardEditorState{
		Theme:            th,
		Open:             ui.NewSignal(false),
		PinboardID:       ui.NewSignal[int64](0),
		Name:             ui.NewSignal(""),
		AccentKey:        ui.NewSignal("amber"),
		Mode:             ui.NewSignal(PinboardModeSmart),
		MatchMode:        ui.NewSignal(SmartRuleMatchAll),
		AutoApplyEnabled: ui.NewSignal(true),
		Conditions:       ui.NewSignalFunc([]PinboardRuleCondition{}, nil),
		PreviewCount:     ui.NewSignal(0),
		PreviewLoading:   ui.NewSignal(false),
		ValidationError:  ui.NewSignal(""),
		Confirm:          NewConfirmDialogState(th),
		IsSystem:         ui.NewSignal(false),
		Actions:          actions,
		savedMode:        ui.NewSignal(PinboardEditorMode("")),
		nextRowID:        1,
	}
}

/**
 * OpenSpec 载入目标分组配置并打开规则编辑器弹窗。
 * @param spec 分组初始化快照。
 */
func (st *PinboardEditorState) OpenSpec(spec PinboardEditorSpec) {
	mode := spec.Mode
	if mode != PinboardModeManual && mode != PinboardModeEncrypted {
		mode = PinboardModeSmart
	}
	match := spec.MatchMode
	if match != SmartRuleMatchAny {
		match = SmartRuleMatchAll
	}
	accent := strings.TrimSpace(spec.AccentKey)
	if accent == "" {
		accent = "amber"
	}

	conds := make([]PinboardRuleCondition, 0, len(spec.Conditions))
	for _, c := range spec.Conditions {
		row := c
		if row.RowID <= 0 {
			row.RowID = st.allocRowID()
		} else if row.RowID >= st.nextRowID {
			st.nextRowID = row.RowID + 1
		}
		if row.Operator == "" {
			row.Operator = defaultRuleOpForField(row.Field)
		}
		conds = append(conds, row)
	}
	if len(conds) == 0 && mode == PinboardModeSmart {
		conds = append(conds, PinboardRuleCondition{
			RowID:    st.allocRowID(),
			Field:    SmartRuleFieldSourceApp,
			Operator: SmartRuleOpContains,
			Value:    "",
		})
	}

	saved := PinboardEditorMode("")
	if spec.PinboardID > 0 {
		saved = mode
	}
	st.savedMode.Set(saved)
	st.IsSystem.Set(spec.IsSystem)
	st.PinboardID.Set(spec.PinboardID)
	st.storedName = spec.Name
	st.shownName = domain.Pinboard{Name: spec.Name, IsSystem: spec.IsSystem}.DisplayName()
	st.Name.Set(st.shownName)
	st.AccentKey.Set(accent)
	st.Mode.Set(mode)
	st.MatchMode.Set(match)
	st.AutoApplyEnabled.Set(spec.AutoApplyEnabled)
	st.Conditions.Set(conds)
	st.PreviewCount.Set(max(0, spec.PreviewCount))
	st.PreviewLoading.Set(false)
	st.ValidationError.Set("")
	st.Confirm.Close()
	st.Open.Set(true)
}

/**
 * allocRowID 分配递增的稳定条件行标识。
 */
func (st *PinboardEditorState) allocRowID() int64 {
	id := st.nextRowID
	st.nextRowID++
	return id
}

/**
 * Close 关闭规则编辑器与内部确认弹窗。
 */
func (st *PinboardEditorState) Close() {
	st.Confirm.Close()
	st.Open.Set(false)
}

/**
 * Cancel 关闭编辑器并触发 OnCancel 回调。
 */
func (st *PinboardEditorState) Cancel() {
	st.Close()
	if st.Actions.OnCancel != nil {
		st.Actions.OnCancel()
	}
}

/**
 * HandleEscape 处理 Esc：先取消内部删除确认，再关闭编辑器。
 * @returns 编辑器或其确认框打开时返回 true。
 */
func (st *PinboardEditorState) HandleEscape() bool {
	if st.Confirm.Open.Peek() {
		st.Confirm.Cancel()
		return true
	}
	if !st.Open.Peek() {
		return false
	}
	st.Cancel()
	return true
}

/**
 * SetMode 切换分组类型。已有分组与私密类型之间不能互转：转出会让密文失去归属，
 * 转入则需要先设置口令并重加密组内记录，编辑器都无法保证。
 */
func (st *PinboardEditorState) SetMode(mode PinboardEditorMode) {
	saved := st.savedMode.Peek()
	if saved != "" && mode != saved {
		if saved == PinboardModeEncrypted {
			st.validation.set(st.ValidationError, locales.PinboardTypeLocked)
			return
		}
		if mode == PinboardModeEncrypted {
			st.validation.set(st.ValidationError, locales.PinboardCannotBecomePrivate)
			return
		}
	}
	st.Mode.Set(mode)
	st.ValidationError.Set("")
	if mode == PinboardModeSmart && len(st.Conditions.Peek()) == 0 {
		st.AddCondition()
		return
	}
	st.notifyPreviewChange()
}

/**
 * SetPreviewResult 供异步预览任务回到 UI 线程后写入最新预计命中条数。
 * @param count 预计匹配的历史条目数量。
 */
func (st *PinboardEditorState) SetPreviewResult(count int) {
	st.PreviewLoading.Set(false)
	st.PreviewCount.Set(max(0, count))
}

/**
 * AddCondition 新增一条默认规则条件行并触发预览刷新。
 */
func (st *PinboardEditorState) AddCondition() {
	cur := slices.Clone(st.Conditions.Peek())
	cur = append(cur, PinboardRuleCondition{
		RowID:    st.allocRowID(),
		Field:    SmartRuleFieldContentType,
		Operator: SmartRuleOpEquals,
		Value:    "link",
	})
	st.Conditions.Set(cur)
	st.ValidationError.Set("")
	st.notifyPreviewChange()
}

/**
 * RemoveCondition 按稳定 RowID 移除指定条件行并触发预览刷新。
 */
func (st *PinboardEditorState) RemoveCondition(rowID int64) {
	cur := st.Conditions.Peek()
	next := make([]PinboardRuleCondition, 0, len(cur))
	for _, c := range cur {
		if c.RowID != rowID {
			next = append(next, c)
		}
	}
	st.Conditions.Set(next)
	st.ValidationError.Set("")
	st.notifyPreviewChange()
}

/**
 * UpdateConditionField 切换指定条件行的字段类型并自动重置为该字段合理默认操作符。
 */
func (st *PinboardEditorState) UpdateConditionField(rowID int64, field SmartRuleFieldKind) {
	st.mutateCondition(rowID, func(c *PinboardRuleCondition) {
		if (c.Field == SmartRuleFieldContentType) != (field == SmartRuleFieldContentType) {
			// 类型的值是选项标识，与自由输入互不通用，带过去只会得到一条无效条件。
			c.Value = ""
		}
		c.Field = field
		c.Operator = defaultRuleOpForField(field)
	})
}

/**
 * UpdateConditionOperator 更新指定条件行的比较操作符。
 */
func (st *PinboardEditorState) UpdateConditionOperator(rowID int64, op SmartRuleOpKind) {
	st.mutateCondition(rowID, func(c *PinboardRuleCondition) {
		c.Operator = op
	})
}

/**
 * UpdateConditionValue 更新指定条件行的匹配值文本。
 */
func (st *PinboardEditorState) UpdateConditionValue(rowID int64, value string) {
	st.mutateCondition(rowID, func(c *PinboardRuleCondition) {
		c.Value = value
	})
}

func (st *PinboardEditorState) mutateCondition(rowID int64, fn func(*PinboardRuleCondition)) {
	cur := slices.Clone(st.Conditions.Peek())
	changed := false
	for i := range cur {
		if cur[i].RowID == rowID {
			fn(&cur[i])
			changed = true
			break
		}
	}
	if !changed {
		return
	}
	st.Conditions.Set(cur)
	st.ValidationError.Set("")
	st.notifyPreviewChange()
}

/**
 * Draft 生成当前表单的只读快照副本。
 */
func (st *PinboardEditorState) Draft() PinboardEditorDraft {
	name := strings.TrimSpace(st.Name.Peek())
	if st.IsSystem.Peek() && name == strings.TrimSpace(st.shownName) {
		name = strings.TrimSpace(st.storedName)
	}
	return PinboardEditorDraft{
		PinboardID:       st.PinboardID.Peek(),
		Name:             name,
		AccentKey:        st.AccentKey.Peek(),
		Mode:             st.Mode.Peek(),
		MatchMode:        st.MatchMode.Peek(),
		AutoApplyEnabled: st.AutoApplyEnabled.Peek(),
		Conditions:       slices.Clone(st.Conditions.Peek()),
	}
}

func (st *PinboardEditorState) notifyPreviewChange() {
	if st.Actions.OnPreviewChange == nil || st.Mode.Peek() != PinboardModeSmart {
		return
	}
	st.PreviewLoading.Set(true)
	st.Actions.OnPreviewChange(st.Draft())
}

/**
 * Validate 校验分组名称与智能规则条件合法性（正则编译、字符数非负整数与非空条件值）。
 * @returns 可直接展示给用户的简体中文错误信息，通过时返回空字符串。
 */
func (st *PinboardEditorState) Validate() string {
	name := strings.TrimSpace(st.Name.Peek())
	if name == "" {
		return locales.PinboardNameRequired()
	}
	if st.Mode.Peek() != PinboardModeSmart {
		return ""
	}
	conds := st.Conditions.Peek()
	if len(conds) == 0 {
		return locales.PinboardConditionRequired()
	}
	for idx, c := range conds {
		if msg := validateRuleCondition(c); msg != "" {
			return locales.PinboardConditionProblem(idx+1, msg)
		}
	}
	return ""
}

/**
 * Save 执行完整校验，通过后关闭编辑器并触发 OnSave 回调。
 */
func (st *PinboardEditorState) Save() {
	if st.Validate() != "" {
		st.validation.set(st.ValidationError, st.Validate)
		return
	}
	draft := st.Draft()
	st.ValidationError.Set("")
	st.Open.Set(false)
	if st.Actions.OnSave != nil {
		st.Actions.OnSave(draft)
	}
}

/**
 * RequestDelete 弹出删组双选项二次确认框，文案按分组已落库的类型区分；内置系统分组不可删除。
 */
func (st *PinboardEditorState) RequestDelete() {
	id := st.PinboardID.Peek()
	if id <= 0 || st.IsSystem.Peek() {
		return
	}
	typed, private := strings.TrimSpace(st.Name.Peek()), st.savedMode.Peek() == PinboardModeEncrypted
	st.Confirm.ShowLive(func() ConfirmDialogSpec {
		name := typed
		if name == "" {
			name = locales.PinboardThisGroup()
		}
		spec := ConfirmDialogSpec{
			Title:          locales.PinboardDeleteTitle(name),
			Message:        locales.PinboardDeleteMessage(),
			ConfirmLabel:   locales.PinboardDeleteWithItems(),
			ConfirmDanger:  true,
			SecondaryLabel: locales.PinboardDeleteKeepItems(),
			CancelLabel:    locales.CommonCancel(),
			OnConfirm: func() {
				st.Open.Set(false)
				if st.Actions.OnDeleteWithItems != nil {
					st.Actions.OnDeleteWithItems(id)
				}
			},
			OnSecondary: func() {
				st.Open.Set(false)
				if st.Actions.OnDeletePinboardOnly != nil {
					st.Actions.OnDeletePinboardOnly(id)
				}
			},
		}
		if private {
			spec.Title = locales.PinboardDeletePrivateTitle(name)
			spec.Message = locales.PinboardDeletePrivateMessage()
			spec.ConfirmLabel = locales.PinboardDeletePrivateWithItems()
		}
		return spec
	})
}

/**
 * PinboardEditorOverlay 以模态毛玻璃浮层方式挂载智能分组规则编辑器。
 * @param st 编辑器状态模型。
 */
func PinboardEditorOverlay(st *PinboardEditorState) {
	ui.Show(st.Open, func() {
		ui.Overlay(func() {
			ui.Column().
				OnClick(func() {
					if st.Confirm.Open.Peek() {
						return
					}
					st.Cancel()
				}).
				Modal().
				Style(
					s.Position(s.Absolute),
					s.Insets(0),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Padding(20),
					s.Background(bindSignalBackdropScrim(st.Theme)),
				).
				Children(func() {
					renderPinboardEditorCard(st)
				})
		})
	})
	ConfirmDialogOverlay(st.Confirm)
}

/**
 * PinboardEditorView 返回独立渲染智能分组规则编辑器的视图函数（供 ui.NewTester 或独立窗使用）。
 * @param st 编辑器状态模型。
 */
func PinboardEditorView(st *PinboardEditorState) func() {
	return func() {
		c := ui.Current()
		c.Root().Style(s.Background(s.Transparent))

		ui.Themed(func() *ui.Theme {
			return st.Theme.Get().ToUITheme()
		}).
			Style(
				s.Width(s.Fill),
				s.Height(s.Fill),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Padding(16),
				sansFontAttr(),
				s.Background(s.Transparent),
			).
			Children(func() {
				renderPinboardEditorCard(st)
				ConfirmDialogOverlay(st.Confirm)
			})
	}
}

/**
 * renderPinboardEditorCard 渲染宽 580px 的无边框毛玻璃分组规则编辑卡片主体。
 */
func renderPinboardEditorCard(st *PinboardEditorState) {
	ui.Shortcut(0, ui.KeyEscape, func() {
		if st.onEscape != nil {
			st.onEscape()
			return
		}
		st.HandleEscape()
	})

	ui.Column().
		Label(locales.PinboardEditorLabel).
		OnClick(func() {}).
		Style(
			s.Dynamic(func() s.Attr {
				t := st.Theme.Get()
				return s.Of(
					s.Width(580),
					s.MaxWidth(s.Fill),
					s.MaxHeight(640),
					s.Padding(22),
					s.Gap(14),
					s.Radius(t.Radius.XL),
					s.Overflow(s.Clip),
					s.Background(t.PanelGlass.WithAlpha(0.96).ToStyleColor()),
				)
			}),
			bindSignalShadow(st.Theme),
		).
		Children(func() {
			// 1. 顶部标题与关闭入口。
			ui.Row().
				Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12)).
				Children(func() {
					ui.Row().
						Style(s.Align(s.Center), s.Gap(8)).
						Children(func() {
							renderSVGIcon(IconFilter, 16, bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.AccentText }))
							ui.Text(func() string {
								if st.PinboardID.Get() > 0 {
									return locales.PinboardEditTitle()
								}
								return locales.PinboardNewTitle()
							}).Style(
								sansFontAttr(),
								s.FontSize(16),
								s.FontWeight(s.Semibold),
								s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
							)
						})

					ui.ButtonBase().
						Label(locales.PinboardCloseEditor).
						OnClick(func() { st.Cancel() }).
						Style(
							s.Width(28),
							s.Height(28),
							s.Radius(8),
							s.Align(s.Center),
							s.Justify(s.Center),
							s.Cursor(s.CursorPointer),
							s.Background(s.Transparent),
							s.Hover(s.Background(s.Palette.SurfaceHover)),
						).
						Children(func() {
							renderSVGIcon(IconClose, 15, bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary }))
						})
				})

			// 2. 分组名称无框输入与克制主题色点选择行。
			ui.ScrollView().
				Style(s.Width(s.Fill), s.Grow(1)).
				Children(func() {
					ui.Column().
						Style(s.Width(s.Fill), s.Gap(14)).
						Children(func() {
							ui.Column().
								Style(
									s.Width(s.Fill),
									s.Padding(12, 14),
									s.Radius(14),
									s.Gap(10),
									s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
								).
								Children(func() {
									ui.Text(locales.PinboardNameSection).Style(
										sansFontAttr(),
										s.FontSize(11.5),
										s.FontWeight(s.Medium),
										s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
									)
									nameInp := ui.TextInputBase(st.Name).Placeholder(locales.PinboardNamePlaceholder)
									nameInp.Element.
										Label(locales.PinboardNameInput).
										AutoFocus().
										Style(
											s.Width(s.Fill),
											s.Padding(8, 12),
											s.Radius(10),
											s.FontSize(13),
											s.FontWeight(s.Medium),
											s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.CardDefault })),
											s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
											s.PlaceholderColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
										)

									ui.Row().
										Style(s.Align(s.Center), s.Gap(10), s.Wrap(true)).
										Children(func() {
											for _, opt := range pinboardAccentOptions() {
												item := opt
												active := ui.NewMemo(func() bool {
													return st.AccentKey.Get() == item.Key
												})
												ui.ButtonBase().
													Label(func() string { return locales.PinboardAccentOption(item.Label()) }).
													OnClick(func() {
														st.AccentKey.Set(item.Key)
													}).
													Style(
														s.Padding(4, 10),
														s.Radius(9999),
														s.Gap(6),
														s.Align(s.Center),
														s.Cursor(s.CursorPointer),
														s.Background(func() s.Color {
															if active.Get() {
																return st.Theme.Get().FocusedCardBg.ToStyleColor()
															}
															return s.Transparent
														}),
														s.Hover(s.Background(s.Palette.SurfaceHover)),
													).
													Children(func() {
														ui.Box().Style(
															s.Width(10),
															s.Height(10),
															s.Radius(5),
															s.Background(item.Color.ToStyleColor()),
														)
														ui.Text(item.Label).Style(
															sansFontAttr(),
															s.FontSize(11.5),
															s.TextColor(func() s.Color {
																t := st.Theme.Get()
																if active.Get() {
																	return t.AccentText.ToStyleColor()
																}
																return t.TextSecondary.ToStyleColor()
															}),
														)
													})
											}
										})
								})

							// 3. 模式分段切换（手动 / 智能规则 / 加密私密）；已有私密分组类型固定，不再展示。
							ui.Show(func() bool {
								return st.savedMode.Get() != PinboardModeEncrypted
							}, func() {
								ui.Row().
									Style(
										s.Width(s.Fill),
										s.Padding(4),
										s.Radius(12),
										s.Gap(4),
										s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
									).
									Children(func() {
										modes := []struct {
											val   PinboardEditorMode
											label func() string
										}{
											{PinboardModeManual, locales.PinboardModeManual},
											{PinboardModeSmart, locales.PinboardModeSmart},
											{PinboardModeEncrypted, locales.PinboardModePrivate},
										}
										for _, m := range modes {
											entry := m
											active := ui.NewMemo(func() bool {
												return st.Mode.Get() == entry.val
											})
											ui.ButtonBase().
												Label(func() string { return locales.PinboardModeOption(entry.label()) }).
												OnClick(func() {
													st.SetMode(entry.val)
												}).
												Style(
													s.Grow(1),
													s.Padding(7, 10),
													s.Radius(9),
													s.Align(s.Center),
													s.Justify(s.Center),
													s.Cursor(s.CursorPointer),
													s.Background(func() s.Color {
														if active.Get() {
															return st.Theme.Get().FocusedCardBg.ToStyleColor()
														}
														return s.Transparent
													}),
													s.Hover(s.Background(s.Palette.SurfaceHover)),
												).
												Children(func() {
													ui.Text(entry.label).Style(
														sansFontAttr(),
														s.FontSize(12),
														s.FontWeight(func() s.Weight {
															if active.Get() {
																return s.Semibold
															}
															return s.Medium
														}),
														s.TextColor(func() s.Color {
															t := st.Theme.Get()
															if active.Get() {
																return t.AccentText.ToStyleColor()
															}
															return t.TextSecondary.ToStyleColor()
														}),
													)
												})
										}
									})
							})

							// 4. 根据模式动态呈现规则编排区或模式说明。
							ui.Show(func() bool {
								return st.Mode.Get() == PinboardModeSmart
							}, func() {
								renderSmartRuleBuilder(st)
							}, func() {
								ui.Row().
									Style(
										s.Width(s.Fill),
										s.Padding(14),
										s.Radius(14),
										s.Align(s.Center),
										s.Gap(10),
										s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
									).
									Children(func() {
										ui.Show(func() bool {
											return st.Mode.Get() == PinboardModeEncrypted
										}, func() {
											renderSVGIcon(IconLock, 16, bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.AccentText }))
										}, func() {
											renderSVGIcon(IconFolder, 16, bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary }))
										})
										ui.Text(func() string {
											if st.Mode.Get() == PinboardModeEncrypted {
												if st.savedMode.Get() == PinboardModeEncrypted {
													return locales.PinboardPrivateFixed()
												}
												return locales.PinboardPrivateNew()
											}
											return locales.PinboardManualAbout()
										}).Style(
											sansFontAttr(),
											s.FontSize(12),
											s.LineHeight(1.45),
											s.Grow(1),
											s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
										)
									})
							})
						})
				})

			// 校验错误固定在滚动区之外、保存按钮上方：条件较多时滚动区末尾看不见，点保存会像没有反应。
			ui.Show(func() bool {
				return strings.TrimSpace(st.ValidationError.Get()) != ""
			}, func() {
				ui.Row().
					Style(
						s.Width(s.Fill),
						s.Padding(8, 12),
						s.Radius(10),
						s.Align(s.Center),
						s.Gap(8),
						s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.DiffDelBg })),
					).
					Children(func() {
						renderSVGIcon(IconAlertTriangle, 14, bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.StatusDanger }))
						ui.Text(func() string { return st.validation.text(st.ValidationError) }).Style(
							sansFontAttr(),
							s.FontSize(12),
							s.FontWeight(s.Medium),
							s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.StatusDanger })),
						)
					})
			})

			// 5. 底部操作栏：左侧删组按钮（编辑态），右侧取消与保存。
			ui.Row().
				Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.Wrap(true)).
				Children(func() {
					ui.Show(func() bool {
						return st.PinboardID.Get() > 0 && !st.IsSystem.Get()
					}, func() {
						ui.ButtonBase().
							Label(locales.PinboardDelete).
							OnClick(func() { st.RequestDelete() }).
							Style(
								s.Padding(7, 12),
								s.Radius(10),
								s.Cursor(s.CursorPointer),
								s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.DiffDelBg })),
								s.Hover(s.Background(s.Palette.SurfaceHover)),
							).
							Children(func() {
								ui.Text(locales.PinboardDelete).Style(
									sansFontAttr(),
									s.FontSize(12),
									s.FontWeight(s.Semibold),
									s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.StatusDanger })),
								)
							})
					}, func() {
						ui.Box()
					})

					ui.Row().
						Style(s.Align(s.Center), s.Gap(8)).
						Children(func() {
							signalPillButton(st.Theme, locales.CommonCancel, false, func() { st.Cancel() })
							signalPillButton(st.Theme, locales.PinboardSave, true, func() { st.Save() })
						})
				})
		})
}

/**
 * renderSmartRuleBuilder 渲染 AND/OR 组合逻辑切换、预计命中计数与动态条件行列表。
 */
func renderSmartRuleBuilder(st *PinboardEditorState) {
	ui.Column().
		Style(
			s.Width(s.Fill),
			s.Padding(12, 14),
			s.Radius(14),
			s.Gap(10),
			s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		).
		Children(func() {
			// 顶部：匹配模式切换 + 异步预计命中计数。
			ui.Row().
				Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.Wrap(true)).
				Children(func() {
					ui.Row().
						Style(s.Align(s.Center), s.Gap(4)).
						Children(func() {
							matchChip(st, locales.PinboardMatchAll, SmartRuleMatchAll)
							matchChip(st, locales.PinboardMatchAny, SmartRuleMatchAny)
						})

					ui.Row().
						Style(s.Align(s.Center), s.Gap(6)).
						Children(func() {
							ui.Show(st.PreviewLoading, func() {
								ui.Spinner().Style(s.FontSize(11))
							})
							ui.Text(func() string {
								if st.PreviewLoading.Get() {
									return locales.PinboardCounting()
								}
								return locales.PinboardMatchCount(st.PreviewCount.Get())
							}).Style(
								monoFontAttr(),
								s.FontSize(11.5),
								s.FontWeight(s.Semibold),
								s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.AccentText })),
							)
						})
				})

			// 自动应用开关。
			ui.Row().
				Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).
				Children(func() {
					ui.Text(locales.PinboardAutoApplyAbout).Style(
						sansFontAttr(),
						s.FontSize(11.5),
						s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
					)
					signalCheckbox(st.Theme, st.AutoApplyEnabled, locales.PinboardAutoApply, st.notifyPreviewChange)
				})

			// 动态条件行列表（ui.For 按稳定 RowID 渲染）。
			ui.Column().
				Style(s.Width(s.Fill), s.Gap(8)).
				Children(func() {
					ui.For(st.Conditions, func(c PinboardRuleCondition) int64 { return c.RowID }, func(cond PinboardRuleCondition) {
						renderRuleConditionRow(st, cond.RowID)
					})
				})

			// 添加条件按钮。
			ui.Row().
				Style(s.Width(s.Fill), s.Justify(s.Start)).
				Children(func() {
					ui.ButtonBase().
						Label(locales.PinboardAddCondition).
						OnClick(func() { st.AddCondition() }).
						Style(
							s.Padding(6, 12),
							s.Radius(10),
							s.Gap(5),
							s.Align(s.Center),
							s.Cursor(s.CursorPointer),
							s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.CardDefault })),
							s.Hover(s.Background(s.Palette.SurfaceHover)),
						).
						Children(func() {
							renderSVGIcon(IconPlus, 13, bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.AccentText }))
							ui.Text(locales.PinboardAddCondition).Style(
								sansFontAttr(),
								s.FontSize(12),
								s.FontWeight(s.Medium),
								s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.AccentText })),
							)
						})
				})
		})
}

func matchChip(st *PinboardEditorState, label func() string, mode SmartRuleMatchMode) {
	active := ui.NewMemo(func() bool {
		return st.MatchMode.Get() == mode
	})
	ui.ButtonBase().
		Label(label).
		OnClick(func() {
			st.MatchMode.Set(mode)
			st.notifyPreviewChange()
		}).
		Style(
			s.Padding(4, 10),
			s.Radius(8),
			s.Cursor(s.CursorPointer),
			s.Background(func() s.Color {
				if active.Get() {
					return st.Theme.Get().FocusedCardBg.ToStyleColor()
				}
				return s.Transparent
			}),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		).
		Children(func() {
			ui.Text(label).Style(
				sansFontAttr(),
				s.FontSize(11.5),
				s.FontWeight(func() s.Weight {
					if active.Get() {
						return s.Semibold
					}
					return s.Regular
				}),
				s.TextColor(func() s.Color {
					t := st.Theme.Get()
					if active.Get() {
						return t.AccentText.ToStyleColor()
					}
					return t.TextSecondary.ToStyleColor()
				}),
			)
		})
}

/**
 * renderRuleConditionRow 渲染单条动态规则条件行：字段切换、操作符切换、值输入（含正则/数值实时合法性提示）与删除按钮。
 */
func renderRuleConditionRow(st *PinboardEditorState, rowID int64) {
	condMemo := ui.NewMemoFunc(func() PinboardRuleCondition {
		for _, c := range st.Conditions.Get() {
			if c.RowID == rowID {
				return c
			}
		}
		return PinboardRuleCondition{RowID: rowID, Field: SmartRuleFieldSourceApp, Operator: SmartRuleOpContains}
	}, nil)

	rowErrMemo := ui.NewMemo(func() string {
		c := condMemo.Get()
		if strings.TrimSpace(c.Value) == "" {
			return ""
		}
		return validateRuleCondition(c)
	})

	ui.Column().
		Style(
			s.Width(s.Fill),
			s.Padding(8, 10),
			s.Radius(10),
			s.Gap(6),
			s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.CardDefault })),
		).
		Children(func() {
			// 字段切换栏 + 操作符按钮 + 删除行。
			ui.Row().
				Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(6)).
				Children(func() {
					ui.Row().
						Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(4), s.Wrap(true)).
						Children(func() {
							fields := []struct {
								kind  SmartRuleFieldKind
								label func() string
							}{
								{SmartRuleFieldContentType, locales.PinboardFieldType},
								{SmartRuleFieldSourceApp, locales.PinboardFieldSourceApp},
								{SmartRuleFieldDomain, locales.PinboardFieldDomain},
								{SmartRuleFieldRegex, locales.PinboardFieldRegex},
								{SmartRuleFieldCharCount, locales.PinboardFieldCharCount},
							}
							for _, f := range fields {
								entry := f
								active := ui.NewMemo(func() bool {
									return condMemo.Get().Field == entry.kind
								})
								ui.ButtonBase().
									Label(func() string { return locales.PinboardConditionField(int(rowID), entry.label()) }).
									OnClick(func() {
										st.UpdateConditionField(rowID, entry.kind)
									}).
									Style(
										s.Padding(3, 7),
										s.Radius(6),
										s.Cursor(s.CursorPointer),
										s.Background(func() s.Color {
											if active.Get() {
												return st.Theme.Get().FocusedCardBg.ToStyleColor()
											}
											return s.Transparent
										}),
										s.Hover(s.Background(s.Palette.SurfaceHover)),
									).
									Children(func() {
										ui.Text(entry.label).Style(
											sansFontAttr(),
											s.FontSize(11),
											s.FontWeight(func() s.Weight {
												if active.Get() {
													return s.Semibold
												}
												return s.Regular
											}),
											s.TextColor(func() s.Color {
												t := st.Theme.Get()
												if active.Get() {
													return t.AccentText.ToStyleColor()
												}
												return t.TextSecondary.ToStyleColor()
											}),
										)
									})
							}
						})

					ui.ButtonBase().
						Label(func() string { return locales.PinboardRemoveCondition(int(rowID)) }).
						OnClick(func() {
							st.RemoveCondition(rowID)
						}).
						Style(
							s.Width(24),
							s.Height(24),
							s.Radius(6),
							s.Align(s.Center),
							s.Justify(s.Center),
							s.Cursor(s.CursorPointer),
							s.Background(s.Transparent),
							s.Hover(s.Background(s.Palette.SurfaceHover)),
						).
						Children(func() {
							renderSVGIcon(IconClose, 12, bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSubtle }))
						})
				})

			// 操作符轮换与匹配值：类型为多选项，其余字段为无框输入。
			ui.Row().
				Style(s.Width(s.Fill), s.Align(s.Start), s.Gap(8)).
				Children(func() {
					ui.ButtonBase().
						Label(func() string { return locales.PinboardConditionOperator(int(rowID)) }).
						OnClick(func() {
							cur := condMemo.Peek()
							next := cycleRuleOp(cur.Field, cur.Operator)
							st.UpdateConditionOperator(rowID, next)
						}).
						Style(
							s.Padding(6, 10),
							s.Radius(8),
							s.Shrink(0),
							s.Cursor(s.CursorPointer),
							s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
							s.Hover(s.Background(s.Palette.SurfaceHover)),
						).
						Children(func() {
							ui.Text(func() string {
								return ruleOpLabel(condMemo.Get().Operator)
							}).Style(
								sansFontAttr(),
								s.FontSize(11.5),
								s.FontWeight(s.Medium),
								s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.AccentText })),
							)
						})

					ui.Show(func() bool { return condMemo.Get().Field == SmartRuleFieldContentType }, func() {
						renderRuleTypeOptions(st, rowID, condMemo)
					}, func() {
						// 草稿在切回文本类字段时重新取值，切换字段后不会留着上一个字段的内容。
						valSig := ui.NewSignal(condMemo.Peek().Value)
						inp := ui.TextInputBase(valSig).
							Placeholder(func() string {
								cur := condMemo.Get()
								return ruleValuePlaceholder(cur.Field, cur.Operator)
							}).
							OnChange(func() {
								st.UpdateConditionValue(rowID, valSig.Peek())
							})
						inp.Element.
							Label(func() string { return locales.PinboardConditionValue(int(rowID)) }).
							Style(
								s.Grow(1),
								s.Padding(6, 10),
								s.Radius(8),
								s.FontSize(12),
								s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
								s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
								s.PlaceholderColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
							)
					})
				})

			// 实时正则 / 字符数范围合法性提示。
			ui.Show(func() bool {
				return rowErrMemo.Get() != ""
			}, func() {
				ui.Text(rowErrMemo).Style(
					sansFontAttr(),
					s.FontSize(11),
					s.FontWeight(s.Medium),
					s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.StatusDanger })),
				)
			})
		})
}

/**
 * ruleSelectableTypes 列出可用于规则的内容类型。敏感凭证不参与自动归类，因此不提供。
 */
var ruleSelectableTypes = []domain.ContentType{
	domain.ContentTypeText, domain.ContentTypeRichText, domain.ContentTypeCode,
	domain.ContentTypeLink, domain.ContentTypeImage, domain.ContentTypeColor,
	domain.ContentTypeFile, domain.ContentTypeFolder, domain.ContentTypeTemplate,
}

/**
 * ruleHasType 判断条件值中是否已选中指定类型。
 */
func ruleHasType(value string, ct domain.ContentType) bool {
	return slices.ContainsFunc(SplitRuleValues(value), func(v string) bool { return strings.EqualFold(v, string(ct)) })
}

/**
 * ToggleConditionType 切换类型条件中的一个选项。保存的仍是逗号分隔的类型标识，按固定顺序排列，
 * 同一组选择总是得到相同文本；旧规则中无法识别的标识在第一次改动时移除。
 */
func (st *PinboardEditorState) ToggleConditionType(rowID int64, ct domain.ContentType) {
	st.mutateCondition(rowID, func(c *PinboardRuleCondition) {
		selected := make([]string, 0, len(ruleSelectableTypes))
		for _, option := range ruleSelectableTypes {
			if ruleHasType(c.Value, option) != (option == ct) {
				selected = append(selected, string(option))
			}
		}
		c.Value = JoinRuleValues(selected)
	})
}

/**
 * renderRuleTypeOptions 渲染可多选的内容类型选项，命中任意一个即算匹配。
 * 选中态用底色与字重表示，不插入勾号：连续点选时后面的选项不会移位。
 */
func renderRuleTypeOptions(st *PinboardEditorState, rowID int64, cond *ui.Memo[PinboardRuleCondition]) {
	ui.Row().
		Label(func() string { return locales.PinboardConditionTypes(int(rowID)) }).
		Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Gap(4), s.Wrap(true)).
		Children(func() {
			for _, ct := range ruleSelectableTypes {
				selected := ui.NewMemo(func() bool { return ruleHasType(cond.Get().Value, ct) })
				ui.ButtonBase().
					Label(func() string { return locales.PinboardConditionType(int(rowID), ct.Label()) }).
					Role(ui.RoleCheckBox).
					Checked(selected).
					OnClick(func() { st.ToggleConditionType(rowID, ct) }).
					Style(
						s.Padding(6, 9),
						s.Radius(8),
						s.Gap(4),
						s.Align(s.Center),
						s.Cursor(s.CursorPointer),
						s.Background(func() s.Color {
							t := st.Theme.Get()
							if selected.Get() {
								return t.AccentSwatch.WithAlpha(0.16).ToStyleColor()
							}
							return t.InsetBg.ToStyleColor()
						}),
						s.Hover(s.Background(s.Palette.SurfaceHover)),
					).
					Children(func() {
						ui.Text(ct.Label).Style(
							sansFontAttr(),
							s.FontSize(11.5),
							s.FontWeight(func() s.Weight {
								if selected.Get() {
									return s.Semibold
								}
								return s.Regular
							}),
							s.TextColor(func() s.Color {
								t := st.Theme.Get()
								if selected.Get() {
									return t.AccentText.ToStyleColor()
								}
								return t.TextSecondary.ToStyleColor()
							}),
						)
					})
			}
		})
}

func defaultRuleOpForField(field SmartRuleFieldKind) SmartRuleOpKind {
	switch field {
	case SmartRuleFieldContentType:
		return SmartRuleOpEquals
	case SmartRuleFieldRegex:
		return SmartRuleOpMatchesRegex
	case SmartRuleFieldCharCount:
		return SmartRuleOpGTE
	default:
		return SmartRuleOpContains
	}
}

func cycleRuleOp(field SmartRuleFieldKind, cur SmartRuleOpKind) SmartRuleOpKind {
	var ops []SmartRuleOpKind
	switch field {
	case SmartRuleFieldContentType:
		ops = []SmartRuleOpKind{SmartRuleOpEquals, SmartRuleOpNotEquals}
	case SmartRuleFieldRegex:
		ops = []SmartRuleOpKind{SmartRuleOpMatchesRegex, SmartRuleOpNotMatches, SmartRuleOpContains, SmartRuleOpNotContains}
	case SmartRuleFieldCharCount:
		ops = []SmartRuleOpKind{SmartRuleOpGTE, SmartRuleOpLTE, SmartRuleOpBetween, SmartRuleOpNotBetween}
	default:
		ops = []SmartRuleOpKind{
			SmartRuleOpContains, SmartRuleOpNotContains, SmartRuleOpEquals, SmartRuleOpNotEquals,
			SmartRuleOpMatchesRegex, SmartRuleOpNotMatches,
		}
	}
	for i, op := range ops {
		if op == cur {
			return ops[(i+1)%len(ops)]
		}
	}
	return ops[0]
}

func ruleOpLabel(op SmartRuleOpKind) string {
	switch op {
	case SmartRuleOpEquals:
		return locales.PinboardOpEquals()
	case SmartRuleOpNotContains:
		return locales.PinboardOpNotContains()
	case SmartRuleOpMatchesRegex:
		return locales.PinboardOpMatches()
	case SmartRuleOpGTE:
		return locales.PinboardOpAtLeast()
	case SmartRuleOpLTE:
		return locales.PinboardOpAtMost()
	case SmartRuleOpNotEquals:
		return locales.PinboardOpNotEquals()
	case SmartRuleOpNotMatches:
		return locales.PinboardOpNotMatches()
	case SmartRuleOpBetween:
		return locales.PinboardOpBetween()
	case SmartRuleOpNotBetween:
		return locales.PinboardOpNotBetween()
	default:
		return locales.PinboardOpContains()
	}
}

/**
 * ruleAllowsMultiValue 判断条件值是否按逗号拆成多个候选值。仅「等于」与「不等于」对应规则引擎的 in 语义。
 */
func ruleAllowsMultiValue(field SmartRuleFieldKind, op SmartRuleOpKind) bool {
	if op != SmartRuleOpEquals && op != SmartRuleOpNotEquals {
		return false
	}
	switch field {
	case SmartRuleFieldContentType, SmartRuleFieldSourceApp, SmartRuleFieldDomain:
		return true
	default:
		return false
	}
}

/**
 * SplitRuleValues 把条件值按中英文逗号拆成去空白、去重（忽略大小写）的候选值，保持书写顺序。
 * 以英文双引号开头的值到配对引号为止视为整体，内部的逗号不拆分，连续两个双引号表示一个引号字符。
 * 引号没有配对时按普通文本处理，避免输入到一半时吞掉后面的值。
 * @param value 编辑器中的条件值文本。
 * @returns 非空候选值切片，全为空白时长度为 0。
 */
func SplitRuleValues(value string) []string {
	out := make([]string, 0, 4)
	add := func(part string) {
		part = strings.TrimSpace(part)
		if part == "" || slices.ContainsFunc(out, func(seen string) bool { return strings.EqualFold(seen, part) }) {
			return
		}
		out = append(out, part)
	}
	rest := value
	for rest != "" {
		if quoted, tail, ok := cutQuotedRuleValue(rest); ok {
			add(quoted)
			rest = tail
			continue
		}
		end := strings.IndexAny(rest, ",，")
		if end < 0 {
			add(rest)
			break
		}
		add(rest[:end])
		_, size := utf8.DecodeRuneInString(rest[end:])
		rest = rest[end+size:]
	}
	return out
}

/**
 * cutQuotedRuleValue 从文本开头取出一个双引号包裹的值，并跳过其后的分隔逗号。
 * @returns 去引号的值、剩余文本，以及开头是否确实是一个完整的引号值。
 */
func cutQuotedRuleValue(text string) (value, tail string, ok bool) {
	body, found := strings.CutPrefix(strings.TrimLeft(text, " \t"), `"`)
	if !found {
		return "", "", false
	}
	var sb strings.Builder
	for i := 0; i < len(body); i++ {
		if body[i] != '"' {
			sb.WriteByte(body[i])
			continue
		}
		if i+1 < len(body) && body[i+1] == '"' {
			sb.WriteByte('"')
			i++
			continue
		}
		tail = strings.TrimLeft(body[i+1:], " \t")
		if tail == "" {
			return sb.String(), "", true
		}
		for _, sep := range []string{",", "，"} {
			if after, cut := strings.CutPrefix(tail, sep); cut {
				return sb.String(), after, true
			}
		}
		return "", "", false
	}
	return "", "", false
}

/**
 * JoinRuleValues 把候选值合并为编辑器展示文本，与 SplitRuleValues 互逆。
 */
func JoinRuleValues(values []string) string {
	parts := make([]string, len(values))
	for i, v := range values {
		if strings.ContainsAny(v, ",，") || strings.HasPrefix(strings.TrimSpace(v), `"`) {
			v = `"` + strings.ReplaceAll(v, `"`, `""`) + `"`
		}
		parts[i] = v
	}
	return strings.Join(parts, ", ")
}

var ruleCharRangePattern = regexp.MustCompile(`^(\d+)\s*(?:-|~|至)\s*(\d+)$`)

/**
 * ParseRuleCharRange 解析「介于」条件的字符数闭区间，接受 10-200、10~200 与 10 至 200。
 * @returns 下限、上限，以及格式与大小关系是否合法。
 */
func ParseRuleCharRange(value string) (lower, upper int, ok bool) {
	m := ruleCharRangePattern.FindStringSubmatch(strings.TrimSpace(value))
	if m == nil {
		return 0, 0, false
	}
	lower, errLower := strconv.Atoi(m[1])
	upper, errUpper := strconv.Atoi(m[2])
	return lower, upper, errLower == nil && errUpper == nil && lower <= upper
}

/**
 * FormatRuleCharRange 生成「介于」条件的编辑器文本，与 ParseRuleCharRange 互逆。
 */
func FormatRuleCharRange(lower, upper int) string {
	return fmt.Sprintf("%d-%d", lower, upper)
}

func ruleValuePlaceholder(field SmartRuleFieldKind, op SmartRuleOpKind) string {
	multi := ruleAllowsMultiValue(field, op)
	switch field {
	case SmartRuleFieldSourceApp:
		if multi {
			return locales.PinboardExampleApps()
		}
		if op == SmartRuleOpMatchesRegex || op == SmartRuleOpNotMatches {
			return locales.PinboardExample("^com\\.apple\\.")
		}
		return locales.PinboardExample("Safari")
	case SmartRuleFieldDomain:
		if multi {
			return locales.PinboardExampleDomains()
		}
		if op == SmartRuleOpMatchesRegex || op == SmartRuleOpNotMatches {
			return locales.PinboardExample("(^|\\.)github\\.(com|io)$")
		}
		return locales.PinboardExample("github.com")
	case SmartRuleFieldRegex:
		if op == SmartRuleOpContains || op == SmartRuleOpNotContains {
			return locales.PinboardExample(locales.PinboardExampleKeyword())
		}
		return locales.PinboardExample("^SELECT\\s+.+FROM\\s+")
	case SmartRuleFieldCharCount:
		if op == SmartRuleOpBetween || op == SmartRuleOpNotBetween {
			return locales.PinboardRangePlaceholder()
		}
		return locales.PinboardNumberPlaceholder()
	default:
		return locales.PinboardValuePlaceholder()
	}
}

func validateRuleCondition(c PinboardRuleCondition) string {
	val := strings.TrimSpace(c.Value)
	if val == "" && c.Field == SmartRuleFieldContentType {
		return locales.PinboardProblemNoType()
	}
	if val == "" {
		return locales.PinboardProblemNoValue()
	}
	if ruleAllowsMultiValue(c.Field, c.Operator) {
		values := SplitRuleValues(val)
		if len(values) == 0 {
			return locales.PinboardProblemNoValue()
		}
		if c.Field == SmartRuleFieldContentType {
			for _, v := range values {
				ct := domain.ContentType(strings.ToLower(v))
				if ct == domain.ContentTypeSecret {
					return locales.PinboardProblemSecretType()
				}
				if !ct.Valid() {
					return locales.PinboardProblemUnknownType(v)
				}
			}
		}
		return ""
	}
	if c.Operator == SmartRuleOpMatchesRegex || c.Operator == SmartRuleOpNotMatches {
		if _, err := regexp.Compile(c.Value); err != nil {
			return locales.PinboardProblemRegex(err.Error())
		}
		return ""
	}
	switch c.Field {
	case SmartRuleFieldSourceApp, SmartRuleFieldDomain:
		switch len(SplitRuleValues(val)) {
		case 0:
			return locales.PinboardProblemNoValue()
		case 1:
		default:
			return locales.PinboardProblemSingleValue(ruleOpLabel(c.Operator))
		}
	case SmartRuleFieldCharCount:
		if c.Operator == SmartRuleOpBetween || c.Operator == SmartRuleOpNotBetween {
			if _, _, ok := ParseRuleCharRange(val); !ok {
				return locales.PinboardProblemRange()
			}
			return ""
		}
		n, err := strconv.Atoi(val)
		if err != nil || n < 0 {
			return locales.PinboardProblemNumber()
		}
	}
	return ""
}
