/**
 * @file internal/ui/text_workshop.go
 * @description ⌘T 双栏无边框毛玻璃本地文本工坊视图（F-10）。
 * 严格遵循 DESIGN.md 第 6.1 节双栏无边框毛玻璃结构：
 * 顶栏展示等宽字/词/行统计与零宽字符微光一键清洗条；
 * 左栏提供四大类纯文字分类切换、变换搜索、链式变换与撤销/重置；
 * 右栏集成独立正则查找替换栏（含 i/m 标志、实时命中计数与错误提示）、低饱和 DiffAddBg/DiffDelBg 前后对比与可编辑结果切换；
 * 底栏提供直接粘贴、复制结果、写回原卡片与拆分入队。
 */
package ui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/textlab"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/internal/usertext"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * TextWorkshopCategory 标识文本工坊左栏四大内置变换分类。
 */
type TextWorkshopCategory string

const (
	/** WorkshopCategoryClean 表示清洗与排版分类。 */
	WorkshopCategoryClean TextWorkshopCategory = "clean"
	/** WorkshopCategoryCase 表示大小写与命名规范分类。 */
	WorkshopCategoryCase TextWorkshopCategory = "case"
	/** WorkshopCategoryDev 表示开发格式与编解码分类。 */
	WorkshopCategoryDev TextWorkshopCategory = "dev"
	/** WorkshopCategoryLines 表示行处理与信息提取分类。 */
	WorkshopCategoryLines TextWorkshopCategory = "lines"
)

/**
 * TextWorkshopViewMode 表示文本工坊右栏内容区的展示模式（实时前后对比或自由编辑结果）。
 */
type TextWorkshopViewMode string

const (
	/** WorkshopModeCompare 表示低饱和前后行对比预览态。 */
	WorkshopModeCompare TextWorkshopViewMode = "compare"
	/** WorkshopModeEdit 表示结果正文可直接微调的编辑态。 */
	WorkshopModeEdit TextWorkshopViewMode = "edit"
)

/**
 * TextWorkshopTransform 描述左栏渲染的单条内置文本变换定义。
 */
type TextWorkshopTransform struct {
	/** ID 为变换唯一标识（与 internal/textlab 变换 ID 对齐）。 */
	ID string
	/** Category 为所属四大分类之一。 */
	Category TextWorkshopCategory
	/** Name 为界面展示的简体中文变换名。 */
	Name string
	/** Description 为轻量说明或搜索关键词。 */
	Description string
}

/**
 * TextWorkshopRegexParams 封装正则查找替换栏的输入参数与修饰标志。
 */
type TextWorkshopRegexParams struct {
	Pattern     string
	Replacement string
	IgnoreCase  bool
	Multiline   bool
	ReplaceAll  bool
}

/**
 * TextWorkshopRegexOutput 封装正则查找替换求值结果、命中计数与可读错误提示。
 */
type TextWorkshopRegexOutput struct {
	Result     string
	MatchCount int
	Error      string
}

/**
 * TextWorkshopActions 定义文本工坊与底层 textlab 变换引擎及剪贴板动作的解耦回调契约。
 */
type TextWorkshopActions struct {
	/** OnApplyTransform 按变换 ID 对当前文本执行变换，返回新文本或错误。 */
	OnApplyTransform func(opID, currentText string) (string, error)
	/** OnApplyRegex 按正则参数对当前文本执行查找替换；未注入时使用内置标准库 regexp 求值。 */
	OnApplyRegex func(currentText string, params TextWorkshopRegexParams) TextWorkshopRegexOutput
	/** OnStripZeroWidth 执行零宽字符清洗；未注入时使用内置清洗函数。 */
	OnStripZeroWidth func(text string) string
	/** OnPaste 点击「直接粘贴」输出当前结果时触发。 */
	OnPaste func(text string)
	/** OnCopy 点击「复制结果」或「一键清洗并复制」写入剪贴板时触发。 */
	OnCopy func(text string)
	/** OnWriteBack 点击「写回原卡片」更新对应剪贴板记录时触发，结果不是覆盖原卡片时由上层调用 FailWriteBack 或 WroteBackAsNew。 */
	OnWriteBack func(sourceItemID int64, text string)
	/** OnSplitToQueue 点击「拆分入队」按分隔符（newline/comma/tab）拆入顺序粘贴队列时触发。 */
	OnSplitToQueue func(text string, delimiter string)
	/** OnClose 按 Esc 或点击关闭按钮退出文本工坊时触发。 */
	OnClose func()
}

/**
 * TextWorkshopState 持有 ⌘T 双栏文本工坊的全部响应式信号状态。
 */
type TextWorkshopState struct {
	/** Theme 为语义主题响应式信号。 */
	Theme *ui.Signal[theme.Theme]
	/** SourceItemID 记录带入文本的源剪贴板条目 ID（> 0 时展示「写回原卡片」按钮）。 */
	SourceItemID *ui.Signal[int64]
	/** OriginalText 保存打开文本工坊时的原始文本，用于对比与一键重置。 */
	OriginalText *ui.Signal[string]
	/** CurrentText 保存经过多次变换或编辑后的当前结果文本。 */
	CurrentText *ui.Signal[string]
	/** HistoryStack 保存链式变换前的历史快照切片，支撑「撤销上一步」。 */
	HistoryStack *ui.Signal[[]string]
	/** Transforms 保存可供左栏筛选与点击执行的变换列表。 */
	Transforms *ui.Signal[[]TextWorkshopTransform]
	/** ActiveCategory 记录左栏当前选中的四大分类之一。 */
	ActiveCategory *ui.Signal[TextWorkshopCategory]
	/** SearchQuery 绑定左栏变换过滤搜索框。 */
	SearchQuery *ui.Signal[string]
	/** RegexPattern 绑定正则查找输入框。 */
	RegexPattern *ui.Signal[string]
	/** RegexReplacement 绑定正则替换模板输入框。 */
	RegexReplacement *ui.Signal[string]
	/** RegexIgnoreCase 控制正则是否忽略大小写（i 标志）。 */
	RegexIgnoreCase *ui.Signal[bool]
	/** RegexMultiline 控制正则是否启用多行模式（m 标志）。 */
	RegexMultiline *ui.Signal[bool]
	/** RegexMatchCount 实时记录当前正则在当前文本中的命中次数。 */
	RegexMatchCount *ui.Signal[int]
	/** RegexError 记录正则语法错误提示文案（空串表示合法）。 */
	RegexError *ui.Signal[string]
	/** ViewMode 控制右栏展示实时对比或编辑结果。 */
	ViewMode *ui.Signal[TextWorkshopViewMode]
	/** SplitDelimiter 记录「拆分入队」当前选择的分隔符（newline / comma / tab）。 */
	SplitDelimiter *ui.Signal[string]
	/** ToastMessage 保存轻量无边框状态反馈文案。 */
	ToastMessage *ui.Signal[string]
	/** Actions 为外部变换、正则与输出动作回调集合。 */
	Actions TextWorkshopActions
	/** writeBackFailed 由 FailWriteBack 在 OnWriteBack 执行期间置位。 */
	writeBackFailed bool
}

/**
 * DefaultTextWorkshopTransforms 从纯本地领域包 internal/textlab 加载全部 62 项内置文本变换定义，
 * 完整覆盖清洗排版、大小写命名、开发格式编解码与行处理信息提取四大分类。
 * @returns 完整内置文本变换定义切片。
 */
func DefaultTextWorkshopTransforms() []TextWorkshopTransform {
	ops := textlab.AllTransforms()
	out := make([]TextWorkshopTransform, 0, len(ops))
	for _, op := range ops {
		out = append(out, TextWorkshopTransform{
			ID:          op.ID,
			Category:    mapTextlabCategory(op.Category),
			Name:        op.Name,
			Description: op.Description,
		})
	}
	return out
}

/**
 * workshopTransformText 返回变换在当前界面语言下的名称与说明；调用方自定义的变换原样返回。
 */
func workshopTransformText(t TextWorkshopTransform) (name, description string) {
	if op, ok := textlab.FindTransform(t.ID); ok {
		return op.Name, op.Description
	}
	return t.Name, t.Description
}

/**
 * relocalize 在界面语言切换后清除旧语言的操作提示，并重新生成正则错误说明。
 */
func (st *TextWorkshopState) relocalize() {
	st.ToastMessage.Set("")
	if st.RegexPattern.Peek() == "" && st.RegexError.Peek() != "" {
		st.RegexError.Set(locales.ToolsWorkshopRegexEmpty())
		return
	}
	st.RefreshRegexMatchCount()
}

/**
 * onLanguageSwitch 在视图打开期间切换界面语言后执行 fn，用于已经以字符串形式存入信号的文案。须在视图构建时调用。
 */
func onLanguageSwitch(fn func()) {
	ui.Watch(i18n.Locale, func(_, prev string) {
		// 首次执行发生在视图构建时，此时的提示就是当前语言，需要保留。
		if prev != "" {
			fn()
		}
	})
}

func mapTextlabCategory(cat textlab.TransformCategory) TextWorkshopCategory {
	switch cat {
	case textlab.CategoryCasing:
		return WorkshopCategoryCase
	case textlab.CategoryDevFormat:
		return WorkshopCategoryDev
	case textlab.CategoryLinesExtract:
		return WorkshopCategoryLines
	default:
		return WorkshopCategoryClean
	}
}

/**
 * NewTextWorkshopState 创建 ⌘T 双栏文本工坊响应式状态模型。
 * @param initialText 初始载入文本。
 * @param sourceItemID 源剪贴板条目 ID（无关联卡片时传 0）。
 * @param th 语义主题信号（nil 时回退暖玉琥珀）。
 * @param actions 外部变换与输出动作回调集合。
 * @returns 初始化完成的 TextWorkshopState 指针。
 */
func NewTextWorkshopState(
	initialText string,
	sourceItemID int64,
	th *ui.Signal[theme.Theme],
	actions TextWorkshopActions,
) *TextWorkshopState {
	if th == nil {
		th = ui.NewSignal(theme.WarmJadeAmber)
	}
	return &TextWorkshopState{
		Theme:            th,
		SourceItemID:     ui.NewSignal(sourceItemID),
		OriginalText:     ui.NewSignal(initialText),
		CurrentText:      ui.NewSignal(initialText),
		HistoryStack:     ui.NewSignalFunc([]string{}, nil),
		Transforms:       ui.NewSignalFunc(DefaultTextWorkshopTransforms(), nil),
		ActiveCategory:   ui.NewSignal(WorkshopCategoryClean),
		SearchQuery:      ui.NewSignal(""),
		RegexPattern:     ui.NewSignal(""),
		RegexReplacement: ui.NewSignal(""),
		RegexIgnoreCase:  ui.NewSignal(false),
		RegexMultiline:   ui.NewSignal(true),
		RegexMatchCount:  ui.NewSignal(0),
		RegexError:       ui.NewSignal(""),
		ViewMode:         ui.NewSignal(WorkshopModeCompare),
		SplitDelimiter:   ui.NewSignal("newline"),
		ToastMessage:     ui.NewSignal(""),
		Actions:          actions,
	}
}

/**
 * LoadText 载入新的源文本并重置历史撤销栈与正则错误提示。
 * @param text 新载入文本。
 * @param sourceItemID 关联剪贴板条目 ID。
 */
func (st *TextWorkshopState) LoadText(text string, sourceItemID int64) {
	st.SourceItemID.Set(sourceItemID)
	st.OriginalText.Set(text)
	st.CurrentText.Set(text)
	st.HistoryStack.Set([]string{})
	st.RegexError.Set("")
	st.RegexMatchCount.Set(0)
	st.ToastMessage.Set("")
	st.RefreshRegexMatchCount()
}

/**
 * SetTransforms 替换左栏可用变换列表（供波次 2B 接入完整 textlab.AllTransforms）。
 * @param list 最新变换定义切片。
 */
func (st *TextWorkshopState) SetTransforms(list []TextWorkshopTransform) {
	copied := slices.Clone(list)
	if copied == nil {
		copied = []TextWorkshopTransform{}
	}
	st.Transforms.Set(copied)
}

/**
 * ApplyTransform 对当前文本执行指定 ID 的内置变换，并在内容变更时推入撤销历史栈。
 * @param opID 变换唯一标识。
 */
func (st *TextWorkshopState) ApplyTransform(opID string) {
	cur := st.CurrentText.Peek()
	var next string
	var err error
	if st.Actions.OnApplyTransform != nil {
		next, err = st.Actions.OnApplyTransform(opID, cur)
	} else {
		next, err = applyFallbackWorkshopTransform(opID, cur)
	}
	if err != nil {
		st.ToastMessage.Set(locales.ToolsWorkshopFailed(usertext.Reason(err)))
		return
	}
	if next != cur {
		st.pushHistory(cur)
		st.CurrentText.Set(next)
		st.RefreshRegexMatchCount()
	}
	st.ToastMessage.Set(locales.ToolsWorkshopApplied())
}

/**
 * CleanZeroWidthAndCopy 一键清除当前文本中的全部隐形零宽字符、更新结果并触发复制。
 */
func (st *TextWorkshopState) CleanZeroWidthAndCopy() {
	cur := st.CurrentText.Peek()
	var cleaned string
	if st.Actions.OnStripZeroWidth != nil {
		cleaned = st.Actions.OnStripZeroWidth(cur)
	} else {
		cleaned = StripZeroWidthChars(cur)
	}
	if cleaned != cur {
		st.pushHistory(cur)
		st.CurrentText.Set(cleaned)
		st.RefreshRegexMatchCount()
	}
	if st.Actions.OnCopy != nil {
		st.Actions.OnCopy(cleaned)
	}
	st.ToastMessage.Set(locales.ToolsWorkshopZeroWidthCopied())
}

/**
 * RefreshRegexMatchCount 根据当前正则输入刷新匹配命中数与语法合法性提示，不修改正文。
 */
func (st *TextWorkshopState) RefreshRegexMatchCount() {
	pattern := st.RegexPattern.Peek()
	if pattern == "" {
		st.RegexMatchCount.Set(0)
		st.RegexError.Set("")
		return
	}
	params := TextWorkshopRegexParams{
		Pattern:     pattern,
		Replacement: st.RegexReplacement.Peek(),
		IgnoreCase:  st.RegexIgnoreCase.Peek(),
		Multiline:   st.RegexMultiline.Peek(),
		ReplaceAll:  true,
	}
	out := st.evaluateRegex(st.CurrentText.Peek(), params)
	st.RegexError.Set(out.Error)
	st.RegexMatchCount.Set(out.MatchCount)
}

/**
 * ApplyRegexReplace 执行正则查找替换并将原文本推入撤销栈。
 */
func (st *TextWorkshopState) ApplyRegexReplace() {
	pattern := st.RegexPattern.Peek()
	if pattern == "" {
		st.RegexError.Set(locales.ToolsWorkshopRegexEmpty())
		return
	}
	cur := st.CurrentText.Peek()
	params := TextWorkshopRegexParams{
		Pattern:     pattern,
		Replacement: st.RegexReplacement.Peek(),
		IgnoreCase:  st.RegexIgnoreCase.Peek(),
		Multiline:   st.RegexMultiline.Peek(),
		ReplaceAll:  true,
	}
	out := st.evaluateRegex(cur, params)
	st.RegexError.Set(out.Error)
	st.RegexMatchCount.Set(out.MatchCount)
	if out.Error != "" {
		return
	}
	if out.MatchCount == 0 {
		st.ToastMessage.Set(locales.ToolsWorkshopNoMatch())
		return
	}
	if out.Result != cur {
		st.pushHistory(cur)
		st.CurrentText.Set(out.Result)
	}
	st.ToastMessage.Set(locales.ToolsWorkshopReplaced(out.MatchCount))
}

/**
 * UndoStep 撤销上一步变换，恢复至历史栈顶文本。
 */
func (st *TextWorkshopState) UndoStep() {
	hist := st.HistoryStack.Peek()
	if len(hist) == 0 {
		return
	}
	prev := hist[len(hist)-1]
	nextHist := slices.Clone(hist[:len(hist)-1])
	st.HistoryStack.Set(nextHist)
	st.CurrentText.Set(prev)
	st.RefreshRegexMatchCount()
	st.ToastMessage.Set(locales.ToolsWorkshopUndone())
}

/**
 * ResetOriginal 恢复至最初载入的原文并清空步骤栈。
 */
func (st *TextWorkshopState) ResetOriginal() {
	st.HistoryStack.Set([]string{})
	st.CurrentText.Set(st.OriginalText.Peek())
	st.RefreshRegexMatchCount()
	st.ToastMessage.Set(locales.ToolsWorkshopResetDone())
}

/**
 * PasteResult 触发直接粘贴当前加工结果。
 */
func (st *TextWorkshopState) PasteResult() {
	txt := st.CurrentText.Peek()
	if st.Actions.OnPaste != nil {
		st.Actions.OnPaste(txt)
	}
	st.ToastMessage.Set(locales.ToolsWorkshopPasted())
}

/**
 * CopyResult 触发复制当前加工结果至系统剪贴板。
 */
func (st *TextWorkshopState) CopyResult() {
	txt := st.CurrentText.Peek()
	if st.Actions.OnCopy != nil {
		st.Actions.OnCopy(txt)
	}
	st.ToastMessage.Set(locales.ToolsWorkshopCopied())
}

/**
 * WriteBack 触发将当前加工结果写回原剪贴板卡片。
 */
func (st *TextWorkshopState) WriteBack() {
	id := st.SourceItemID.Peek()
	if id <= 0 {
		return
	}
	txt := st.CurrentText.Peek()
	st.writeBackFailed = false
	st.ToastMessage.Set(locales.ToolsWorkshopWroteBack())
	if st.Actions.OnWriteBack != nil {
		st.Actions.OnWriteBack(id, txt)
	}
	if st.writeBackFailed {
		return
	}
	st.OriginalText.Set(txt)
	st.HistoryStack.Set([]string{})
}

/**
 * FailWriteBack 供上层在 OnWriteBack 中报告写回失败，撤销历史随之保留。
 */
func (st *TextWorkshopState) FailWriteBack(reason string) {
	st.writeBackFailed = true
	st.ToastMessage.Set(reason)
}

/**
 * WroteBackAsNew 供上层在 OnWriteBack 中报告结果已另存为新记录，之后的写回针对新记录。
 */
func (st *TextWorkshopState) WroteBackAsNew(itemID int64, message string) {
	st.SourceItemID.Set(itemID)
	st.ToastMessage.Set(message)
}

/**
 * SplitToQueue 按当前分隔符将结果拆分送入顺序粘贴队列。
 */
func (st *TextWorkshopState) SplitToQueue() {
	txt := st.CurrentText.Peek()
	delim := st.SplitDelimiter.Peek()
	if delim == "" {
		delim = "newline"
	}
	if st.Actions.OnSplitToQueue != nil {
		st.Actions.OnSplitToQueue(txt, delim)
	}
	st.ToastMessage.Set(locales.ToolsWorkshopSplitDone())
}

/**
 * Close 关闭文本工坊窗口。
 */
func (st *TextWorkshopState) Close() {
	if st.Actions.OnClose != nil {
		st.Actions.OnClose()
	}
}

func (st *TextWorkshopState) pushHistory(snapshot string) {
	hist := slices.Clone(st.HistoryStack.Peek())
	hist = append(hist, snapshot)
	if len(hist) > 64 {
		hist = hist[len(hist)-64:]
	}
	st.HistoryStack.Set(hist)
}

func (st *TextWorkshopState) evaluateRegex(input string, params TextWorkshopRegexParams) TextWorkshopRegexOutput {
	if st.Actions.OnApplyRegex != nil {
		return st.Actions.OnApplyRegex(input, params)
	}
	return evalFallbackRegex(input, params)
}

/**
 * TextWorkshopView 构建 ⌘T 双栏无边框毛玻璃文本工坊独立视图。
 * @param st 文本工坊响应式状态模型。
 * @returns 供独立窗口或 ui.NewTester 使用的视图函数。
 */
func TextWorkshopView(st *TextWorkshopState) func() {
	return func() {
		onLanguageSwitch(st.relocalize)
		c := ui.Current()
		c.Root().Style(s.Background(s.Transparent))

		ui.Themed(func() *ui.Theme {
			return st.Theme.Get().ToUITheme()
		}).
			Style(
				s.Width(s.Fill),
				s.Height(s.Fill),
				s.Padding(12),
				sansFontAttr(),
				s.Background(s.Transparent),
			).
			Children(func() {
				ui.Shortcut(0, ui.KeyEscape, func() {
					st.Close()
				})
				ui.Shortcut(ui.Cmd, ui.KeyZ, func() {
					st.UndoStep()
				})

				ui.Column().
					Label(locales.ToolsWorkshopLabel).
					Style(
						s.Dynamic(func() s.Attr {
							t := st.Theme.Get()
							return s.Of(
								s.Width(s.Fill),
								s.Height(s.Fill),
								s.Background(t.PanelGlass.WithAlpha(0.95).ToStyleColor()),
								s.Radius(t.Radius.XL),
								s.Padding(18),
								s.Gap(12),
								s.Overflow(s.Clip),
							)
						}),
						bindSignalShadow(st.Theme),
					).
					Children(func() {
						// 1. 顶栏：隐形拖拽、标题、等宽字/词/行统计与关闭按钮。
						workshopHeaderBar(st)

						// 2. 零宽字符微光一键清洗条（检测到隐形零宽字符时自动浮现）。
						ui.Show(func() bool {
							return CountZeroWidthChars(st.CurrentText.Get()) > 0
						}, func() {
							ui.Row().
								Label(locales.ToolsWorkshopZeroWidthLabel).
								Style(
									s.Width(s.Fill),
									s.Padding(7, 14),
									s.Radius(10),
									s.Align(s.Center),
									s.Justify(s.SpaceBetween),
									s.Gap(10),
									s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.FocusedCardBg })),
								).
								Children(func() {
									ui.Row().
										Style(s.Align(s.Center), s.Gap(6)).
										Children(func() {
											renderSVGIcon(IconSparkles, 15, bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.AccentText }))
											ui.Text(func() string {
												return locales.ToolsWorkshopZeroWidthFound(CountZeroWidthChars(st.CurrentText.Get()))
											}).Style(
												sansFontAttr(),
												s.FontSize(12),
												s.FontWeight(s.Semibold),
												s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.AccentText })),
											)
										})

									workshopPillButton(st, IconSparkles, locales.ToolsWorkshopCleanCopy, true, nil, func() {
										st.CleanZeroWidthAndCopy()
									})
								})
						})

						// 3. 双栏无边框主体（左：四大类变换；右：正则栏 + 实时对比/编辑）。
						ui.Row().
							Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Stretch), s.Gap(14), s.Overflow(s.Clip)).
							Children(func() {
								workshopLeftColumn(st)
								workshopRightColumn(st)
							})

						// 4. 底栏：状态提示与输出动作（直接粘贴 / 复制 / 写回原卡片 / 拆分入队）。
						workshopBottomBar(st)
					})
			})
	}
}

func workshopHeaderBar(st *TextWorkshopState) {
	ui.Row().
		DragWindow().
		Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12)).
		Children(func() {
			ui.Row().
				Style(s.Align(s.Center), s.Gap(8)).
				Children(func() {
					renderSVGIcon(IconWand, 17, bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.AccentText }))
					ui.Text(locales.ToolsWorkshopTitle).Style(
						sansFontAttr(),
						s.FontSize(16),
						s.FontWeight(s.Semibold),
						s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
					)
					workshopMetaDot(st)
					ui.Text(func() string {
						return locales.ToolsWorkshopStats(ComputeWorkshopStats(st.CurrentText.Get()))
					}).Style(
						monoFontAttr(),
						s.FontSize(11.5),
						s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
					)
				})

			workshopGhostButton(st, IconClose, locales.ToolsWorkshopClose, func() {
				st.Close()
			})
		})
}

func workshopLeftColumn(st *TextWorkshopState) {
	filteredTransforms := ui.NewMemoFunc(func() []TextWorkshopTransform {
		all := st.Transforms.Get()
		cat := st.ActiveCategory.Get()
		kw := strings.ToLower(strings.TrimSpace(st.SearchQuery.Get()))
		out := make([]TextWorkshopTransform, 0, len(all))
		for _, op := range all {
			if kw == "" {
				if op.Category != cat {
					continue
				}
			} else {
				name, desc := workshopTransformText(op)
				haystack := strings.ToLower(name + " " + desc + " " + op.ID)
				if !strings.Contains(haystack, kw) {
					continue
				}
			}
			out = append(out, op)
		}
		return out
	}, nil)

	ui.Column().
		Label(locales.ToolsWorkshopTransformsLabel).
		Style(
			s.Width(284),
			s.Height(s.Fill),
			s.Padding(12),
			s.Radius(14),
			s.Gap(10),
			s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		).
		Children(func() {
			// 四大类纯文字切换（无边框胶囊堆砌）。
			categories := []struct {
				cat   TextWorkshopCategory
				label func() string
			}{
				{WorkshopCategoryClean, locales.ToolsWorkshopClean},
				{WorkshopCategoryCase, locales.ToolsWorkshopCase},
				{WorkshopCategoryDev, locales.ToolsWorkshopDev},
				{WorkshopCategoryLines, locales.ToolsWorkshopLines},
			}
			ui.Row().
				Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(4), s.Wrap(true)).
				Children(func() {
					for _, c := range categories {
						entry := c
						active := ui.NewMemo(func() bool {
							return st.ActiveCategory.Get() == entry.cat
						})
						ui.ButtonBase().
							Label(func() string { return locales.ToolsWorkshopCategoryLabel(entry.label()) }).
							OnClick(func() {
								st.ActiveCategory.Set(entry.cat)
							}).
							Style(
								s.Padding(4, 6),
								s.Radius(6),
								s.Cursor(s.CursorPointer),
								s.Background(s.Transparent),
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

			// 无边框变换搜索框。
			searchInp := ui.TextInputBase(st.SearchQuery).
				Placeholder(locales.ToolsWorkshopSearch)
			searchInp.Element.
				Label(locales.ToolsWorkshopSearchLabel).
				Style(
					s.Width(s.Fill),
					s.Padding(6, 10),
					s.Radius(10),
					s.FontSize(12),
					s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.CardDefault })),
					s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
					s.PlaceholderColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
				)

			// 变换列表。
			ui.ScrollView().
				Style(s.Width(s.Fill), s.Grow(1)).
				Children(func() {
					ui.Column().
						Style(s.Width(s.Fill), s.Gap(4)).
						Children(func() {
							ui.For(filteredTransforms, func(op TextWorkshopTransform) string { return op.ID }, func(op TextWorkshopTransform) {
								item := op
								// 行按变换 ID 复用，名称须在绑定里取，切换语言后才会更新。
								name := func() string { name, _ := workshopTransformText(item); return name }
								desc := func() string { _, desc := workshopTransformText(item); return desc }
								ui.ButtonBase().
									Label(name).
									OnClick(func() {
										st.ApplyTransform(item.ID)
									}).
									Style(
										s.Width(s.Fill),
										s.Direction(s.Vertical),
										s.Align(s.Start),
										s.Padding(7, 10),
										s.Radius(10),
										s.Gap(2),
										s.Cursor(s.CursorPointer),
										s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.CardDefault })),
										s.Hover(s.Background(s.Palette.SurfaceHover)),
									).
									Children(func() {
										ui.Text(name).Style(
											sansFontAttr(),
											s.FontSize(12),
											s.FontWeight(s.Medium),
											s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
										)
										if strings.TrimSpace(item.Description) != "" {
											ui.Text(desc).Style(
												sansFontAttr(),
												s.FontSize(10.5),
												s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
											)
										}
									})
							})
						})
				})

			// 左栏底部撤销上一步与重置原文。
			ui.Row().
				Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(6)).
				Children(func() {
					workshopPillButton(st, IconUndo, locales.ToolsWorkshopUndo, false, func() bool {
						return len(st.HistoryStack.Get()) == 0
					}, func() {
						st.UndoStep()
					})
					workshopPillButton(st, nil, locales.ToolsWorkshopReset, false, func() bool {
						return st.CurrentText.Get() == st.OriginalText.Get()
					}, func() {
						st.ResetOriginal()
					})
				})
		})
}

func workshopRightColumn(st *TextWorkshopState) {
	ui.Column().
		Style(s.Grow(1), s.Height(s.Fill), s.Gap(10), s.Overflow(s.Clip)).
		Children(func() {
			// 1. 独立正则查找替换无边框微条。
			workshopRegexBar(st)

			// 2. 对比模式 / 编辑结果切换与变更提示。
			ui.Row().
				Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).
				Children(func() {
					ui.Row().
						Style(s.Align(s.Center), s.Gap(6)).
						Children(func() {
							workshopToggleChip(st, locales.ToolsWorkshopCompare, func() bool {
								return st.ViewMode.Get() == WorkshopModeCompare
							}, func() {
								st.ViewMode.Set(WorkshopModeCompare)
							})
							workshopToggleChip(st, locales.ToolsWorkshopEdit, func() bool {
								return st.ViewMode.Get() == WorkshopModeEdit
							}, func() {
								st.ViewMode.Set(WorkshopModeEdit)
							})
						})

					ui.Text(func() string {
						if st.CurrentText.Get() != st.OriginalText.Get() {
							return locales.ToolsWorkshopChanged()
						}
						return locales.ToolsWorkshopSame()
					}).Style(
						sansFontAttr(),
						s.FontSize(11),
						s.FontWeight(s.Medium),
						s.TextColor(func() s.Color {
							t := st.Theme.Get()
							if st.CurrentText.Get() != st.OriginalText.Get() {
								return t.AccentText.ToStyleColor()
							}
							return t.TextSecondary.ToStyleColor()
						}),
					)
				})

			// 3. 中部实时对比视图或结果编辑框。
			ui.Box().
				Style(
					s.Width(s.Fill),
					s.Grow(1),
					s.Radius(14),
					s.Padding(12),
					s.Overflow(s.Clip),
					s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
				).
				Children(func() {
					ui.Show(func() bool {
						return st.ViewMode.Get() == WorkshopModeCompare
					}, func() {
						workshopComparePreview(st)
					}, func() {
						area := ui.TextAreaBase(st.CurrentText).
							Placeholder(locales.ToolsWorkshopEditPlaceholder).
							OnChange(func() {
								st.RefreshRegexMatchCount()
							})
						area.Element.
							Label(locales.ToolsWorkshopEditLabel).
							Style(
								s.Width(s.Fill),
								s.Height(s.Fill),
								monoFontAttr(),
								s.FontSize(12),
								s.LineHeight(1.5),
								s.Background(s.Transparent),
								s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
								s.PlaceholderColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
							)
					})
				})
		})
}

func workshopRegexBar(st *TextWorkshopState) {
	ui.Column().
		Label(locales.ToolsWorkshopRegexLabel).
		Style(
			s.Width(s.Fill),
			s.Padding(10, 12),
			s.Radius(12),
			s.Gap(8),
			s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		).
		Children(func() {
			ui.Row().
				Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true)).
				Children(func() {
					renderSVGIcon(IconRegex, 15, bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.AccentText }))

					patInp := ui.TextInputBase(st.RegexPattern).
						Placeholder(locales.ToolsWorkshopFindPlaceholder).
						OnChange(func() {
							st.RefreshRegexMatchCount()
						}).
						OnSubmit(func() {
							st.ApplyRegexReplace()
						})
					patInp.Element.
						Label(locales.ToolsWorkshopFindLabel).
						Style(
							s.Grow(1),
							s.MinWidth(130),
							s.Padding(5, 9),
							s.Radius(8),
							monoFontAttr(),
							s.FontSize(12),
							s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.CardDefault })),
							s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
							s.PlaceholderColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
						)

					repInp := ui.TextInputBase(st.RegexReplacement).
						Placeholder(locales.ToolsWorkshopReplacePlaceholder).
						OnSubmit(func() {
							st.ApplyRegexReplace()
						})
					repInp.Element.
						Label(locales.ToolsWorkshopReplaceLabel).
						Style(
							s.Grow(1),
							s.MinWidth(110),
							s.Padding(5, 9),
							s.Radius(8),
							monoFontAttr(),
							s.FontSize(12),
							s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.CardDefault })),
							s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
							s.PlaceholderColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
						)

					workshopToggleChip(st, "i", func() bool {
						return st.RegexIgnoreCase.Get()
					}, func() {
						st.RegexIgnoreCase.Set(!st.RegexIgnoreCase.Peek())
						st.RefreshRegexMatchCount()
					})
					workshopToggleChip(st, "m", func() bool {
						return st.RegexMultiline.Get()
					}, func() {
						st.RegexMultiline.Set(!st.RegexMultiline.Peek())
						st.RefreshRegexMatchCount()
					})

					workshopPillButton(st, nil, locales.ToolsWorkshopReplaceAll, true, nil, func() {
						st.ApplyRegexReplace()
					})
				})

			// 实时命中计数或正则语法错误提示。
			ui.Show(func() bool {
				return strings.TrimSpace(st.RegexError.Get()) != "" || strings.TrimSpace(st.RegexPattern.Get()) != ""
			}, func() {
				ui.Text(func() string {
					if errMsg := strings.TrimSpace(st.RegexError.Get()); errMsg != "" {
						return locales.ToolsWorkshopRegexError(errMsg)
					}
					return locales.ToolsWorkshopMatches(st.RegexMatchCount.Get())
				}).Style(
					monoFontAttr(),
					s.FontSize(11),
					s.FontWeight(s.Medium),
					s.TextColor(func() s.Color {
						t := st.Theme.Get()
						if strings.TrimSpace(st.RegexError.Get()) != "" {
							return t.StatusDanger.ToStyleColor()
						}
						return t.StatusSuccess.ToStyleColor()
					}),
				)
			})
		})
}

type workshopDiffKind uint8

const (
	diffKindSame workshopDiffKind = iota
	diffKindDel
	diffKindAdd
)

type workshopDiffLine struct {
	Key  string
	Kind workshopDiffKind
	Text string
}

func workshopComparePreview(st *TextWorkshopState) {
	diffMemo := ui.NewMemoFunc(func() []workshopDiffLine {
		return computeWorkshopDiffLines(st.OriginalText.Get(), st.CurrentText.Get())
	}, nil)

	ui.ScrollView().
		Style(s.Width(s.Fill), s.Height(s.Fill)).
		Children(func() {
			ui.Column().
				Style(s.Width(s.Fill), s.Gap(3)).
				Children(func() {
					ui.For(diffMemo, func(line workshopDiffLine) string { return line.Key }, func(line workshopDiffLine) {
						entry := line
						ui.Row().
							Style(
								s.Width(s.Fill),
								s.Padding(3, 8),
								s.Radius(6),
								s.Gap(8),
								s.Background(func() s.Color {
									t := st.Theme.Get()
									switch entry.Kind {
									case diffKindAdd:
										return t.DiffAddBg.ToStyleColor()
									case diffKindDel:
										return t.DiffDelBg.ToStyleColor()
									default:
										return s.Transparent
									}
								}),
							).
							Children(func() {
								prefix := " "
								switch entry.Kind {
								case diffKindAdd:
									prefix = "+"
								case diffKindDel:
									prefix = "-"
								}
								ui.Text(prefix).Style(
									monoFontAttr(),
									s.FontSize(11.5),
									s.FontWeight(s.Semibold),
									s.Width(12),
									s.TextColor(func() s.Color {
										t := st.Theme.Get()
										switch entry.Kind {
										case diffKindAdd:
											return t.StatusSuccess.ToStyleColor()
										case diffKindDel:
											return t.StatusDanger.ToStyleColor()
										default:
											return t.TextSubtle.ToStyleColor()
										}
									}),
								)
								ui.Text(entry.Text).Style(
									monoFontAttr(),
									s.FontSize(11.5),
									s.LineHeight(1.45),
									s.Grow(1),
									s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
								)
							})
					})
				})
		})
}

func workshopBottomBar(st *TextWorkshopState) {
	ui.Row().
		Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10), s.Wrap(true)).
		Children(func() {
			// 左区：低视觉权重的拆分入队工具组（分隔符切换 + 轻文字动作）。
			ui.Row().
				Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).
				Children(func() {
					ui.Row().
						Style(
							s.Align(s.Center),
							s.Padding(2),
							s.Radius(8),
							s.Gap(2),
							s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
						).
						Children(func() {
							delims := []struct {
								key   string
								title func() string
							}{
								{key: "newline", title: locales.ToolsWorkshopSplitNewline},
								{key: "comma", title: locales.ToolsWorkshopSplitComma},
								{key: "tab", title: func() string { return "Tab" }},
							}
							for _, d := range delims {
								opt := d
								active := ui.NewMemo(func() bool {
									cur := st.SplitDelimiter.Get()
									if cur == "" {
										cur = "newline"
									}
									return cur == opt.key
								})
								ui.ButtonBase().
									Label(func() string { return locales.ToolsWorkshopSplitLabel(opt.title()) }).
									OnClick(func() {
										st.SplitDelimiter.Set(opt.key)
									}).
									Style(
										s.Padding(4, 7),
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
										ui.Text(opt.title).Style(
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

					workshopGhostButton(st, IconSplit, locales.ToolsWorkshopSplit, func() {
						st.SplitToQueue()
					})
				})

			// 中区：反馈提示或安静的键盘快捷键说明。
			ui.Text(func() string {
				if msg := strings.TrimSpace(st.ToastMessage.Get()); msg != "" {
					return msg
				}
				return locales.ToolsWorkshopKeyHint()
			}).Style(
				sansFontAttr(),
				s.FontSize(11),
				s.TextColor(func() s.Color {
					t := st.Theme.Get()
					if strings.TrimSpace(st.ToastMessage.Get()) != "" {
						return t.AccentText.ToStyleColor()
					}
					return t.TextSecondary.ToStyleColor()
				}),
			)

			// 右区：三级层次输出动作（轻文字写回 / 次级复制 / 主焦点粘贴）。
			ui.Row().
				Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).
				Children(func() {
					ui.Show(func() bool {
						return st.SourceItemID.Get() > 0
					}, func() {
						workshopGhostButton(st, nil, locales.ToolsWorkshopWriteBack, func() {
							st.WriteBack()
						})
					})

					workshopPillButton(st, IconCopy, locales.ToolsWorkshopCopy, false, nil, func() {
						st.CopyResult()
					})

					workshopPillButton(st, nil, locales.ToolsWorkshopPaste, true, nil, func() {
						st.PasteResult()
					})
				})
		})
}

func workshopGhostButton[V ui.StringValue](st *TextWorkshopState, icon *ui.SVG, label V, onClick func()) {
	colorFn := bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary })
	ui.ButtonBase().
		Label(label).
		FocusRing(false).
		OnClick(onClick).
		Style(
			s.Padding(5, 10),
			s.Radius(8),
			s.Gap(4),
			s.Align(s.Center),
			s.Cursor(s.CursorPointer),
			s.Background(s.Transparent),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
			s.FocusVisible(s.Background(s.Palette.SurfaceHover)),
		).
		Children(func() {
			if icon != nil {
				renderSVGIcon(icon, 13, colorFn)
			}
			ui.Text(label).Style(
				sansFontAttr(),
				s.FontSize(12),
				s.FontWeight(s.Medium),
				s.TextColor(colorFn),
			)
		})
}

func workshopPillButton[V ui.StringValue](st *TextWorkshopState, icon *ui.SVG, label V, primary bool, disabled func() bool, onClick func()) {
	colorFn := func() s.Color {
		t := st.Theme.Get()
		if disabled != nil && disabled() {
			return t.TextSubtle.WithAlpha(0.55).ToStyleColor()
		}
		if primary {
			return t.AccentText.ToStyleColor()
		}
		return t.TextPrimary.ToStyleColor()
	}

	btn := ui.ButtonBase().
		Label(label).
		OnClick(onClick).
		Style(
			s.Padding(6, 12),
			s.Radius(10),
			s.Gap(5),
			s.Align(s.Center),
			s.Cursor(s.CursorPointer),
			s.Background(func() s.Color {
				t := st.Theme.Get()
				if disabled != nil && disabled() {
					return s.Transparent
				}
				if primary {
					return t.FocusedCardBg.ToStyleColor()
				}
				return t.InsetBg.ToStyleColor()
			}),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		).
		Children(func() {
			if icon != nil {
				renderSVGIcon(icon, 14, colorFn)
			}
			ui.Text(label).Style(
				sansFontAttr(),
				s.FontSize(12),
				s.FontWeight(func() s.Weight {
					if primary {
						return s.Semibold
					}
					return s.Medium
				}),
				s.TextColor(colorFn),
			)
		})
	if disabled != nil {
		btn.Disabled(disabled)
	}
}

func workshopToggleChip[V ui.StringValue](st *TextWorkshopState, label V, active func() bool, onClick func()) {
	ui.ButtonBase().
		Label(label).
		OnClick(onClick).
		Style(
			s.Padding(4, 9),
			s.Radius(8),
			s.Cursor(s.CursorPointer),
			s.Background(func() s.Color {
				t := st.Theme.Get()
				if active != nil && active() {
					return t.FocusedCardBg.ToStyleColor()
				}
				return t.CardDefault.ToStyleColor()
			}),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		).
		Children(func() {
			ui.Text(label).Style(
				monoFontAttr(),
				s.FontSize(11.5),
				s.FontWeight(func() s.Weight {
					if active != nil && active() {
						return s.Semibold
					}
					return s.Medium
				}),
				s.TextColor(func() s.Color {
					t := st.Theme.Get()
					if active != nil && active() {
						return t.AccentText.ToStyleColor()
					}
					return t.TextSecondary.ToStyleColor()
				}),
			)
		})
}

func workshopMetaDot(st *TextWorkshopState) {
	ui.Text(theme.MetaSeparator).Style(
		s.FontSize(11),
		s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
	)
}

/**
 * CountZeroWidthChars 委托 internal/textlab.DetectZeroWidth 统计字符串中包含的隐形零宽字符个数。
 * @param text 待检测文本。
 * @returns 零宽字符数量。
 */
func CountZeroWidthChars(text string) int {
	return textlab.DetectZeroWidth(text)
}

/**
 * StripZeroWidthChars 委托 internal/textlab.StripZeroWidth 移除文本中的全部隐形零宽字符。
 * @param text 原始文本。
 * @returns 清洗后的纯净文本。
 */
func StripZeroWidthChars(text string) string {
	return textlab.StripZeroWidth(text)
}

/**
 * ComputeWorkshopStats 委托 internal/textlab.ComputeTextStats 统计字符数、词数与行数，供顶栏等宽展示。
 */
func ComputeWorkshopStats(text string) (chars, words, lines int) {
	stats := textlab.ComputeTextStats(text)
	return stats.Chars, stats.Words, stats.Lines
}

func computeWorkshopDiffLines(before, after string) []workshopDiffLine {
	oldLines := strings.Split(strings.ReplaceAll(before, "\r\n", "\n"), "\n")
	newLines := strings.Split(strings.ReplaceAll(after, "\r\n", "\n"), "\n")
	maxLen := max(len(oldLines), len(newLines))
	out := make([]workshopDiffLine, 0, maxLen*2)
	for i := 0; i < maxLen; i++ {
		hasOld := i < len(oldLines)
		hasNew := i < len(newLines)
		switch {
		case hasOld && hasNew && oldLines[i] == newLines[i]:
			out = append(out, workshopDiffLine{
				Key:  fmt.Sprintf("same-%d", i),
				Kind: diffKindSame,
				Text: newLines[i],
			})
		default:
			if hasOld {
				out = append(out, workshopDiffLine{
					Key:  fmt.Sprintf("del-%d", i),
					Kind: diffKindDel,
					Text: oldLines[i],
				})
			}
			if hasNew {
				out = append(out, workshopDiffLine{
					Key:  fmt.Sprintf("add-%d", i),
					Kind: diffKindAdd,
					Text: newLines[i],
				})
			}
		}
	}
	return out
}

func evalFallbackRegex(input string, params TextWorkshopRegexParams) TextWorkshopRegexOutput {
	res, err := textlab.RegexReplace(input, textlab.RegexReplaceRequest{
		Pattern:         params.Pattern,
		Replacement:     params.Replacement,
		CaseInsensitive: params.IgnoreCase,
		Multiline:       params.Multiline,
		ReplaceAll:      params.ReplaceAll,
	})
	if err != nil {
		return TextWorkshopRegexOutput{Result: input, Error: usertext.Reason(err)}
	}
	return TextWorkshopRegexOutput{Result: res.Output, MatchCount: res.MatchCount}
}

func applyFallbackWorkshopTransform(opID, input string) (string, error) {
	return textlab.ApplyTransform(opID, input)
}
