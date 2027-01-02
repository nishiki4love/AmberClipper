/**
 * @file internal/ui/template_modal.go
 * @description 动态模板填参实时预览弹窗（F-10）。
 * 自动区分内置变量（{{date}} / {{datetime}} / {{uuid}} / {{clipboard}}，只读实时预览）
 * 与交互占位符（{{input:字段名|默认值}}，自动生成无边框输入框，支持 Tab 切项与 ↵ 直接粘贴提交）。
 */
package ui

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/textlab"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * TemplateFieldKind 区分动态模板占位符的内置求值变量与交互填参字段。
 */
type TemplateFieldKind string

const (
	/** TemplateFieldBuiltin 表示内置自动求值变量（date / datetime / uuid / clipboard）。 */
	TemplateFieldBuiltin TemplateFieldKind = "builtin"
	/** TemplateFieldInput 表示需要用户交互填写的输入字段（{{input:字段名|默认值}}）。 */
	TemplateFieldInput TemplateFieldKind = "input"
)

/**
 * TemplateField 描述动态模板解析出的单个变量项（同名交互字段自动去重联动）。
 */
type TemplateField struct {
	/** Key 为字段唯一键名（如「客户名」「date」）。 */
	Key string
	/** Label 为展示给用户的标签名称。 */
	Label string
	/** DefaultValue 为交互字段预设默认值。 */
	DefaultValue string
	/** Kind 区分内置变量或交互输入字段。 */
	Kind TemplateFieldKind
	/** ResolvedValue 为内置变量当前的求值展示结果。 */
	ResolvedValue string
}

/**
 * TemplateModalActions 定义动态模板填参预览窗与业务渲染/粘贴层之间的回调契约。
 */
type TemplateModalActions struct {
	/** OnRender 可选自定义渲染函数（波次 2B 接入 textlab.RenderTemplate）；为空时使用内置替换实现。 */
	OnRender func(raw string, inputs map[string]string) string
	/** OnPaste 点击「粘贴结果」或按回车提交时触发。 */
	OnPaste func(rendered string)
	/** OnCopy 点击「仅复制」写入剪贴板时触发。 */
	OnCopy func(rendered string)
	/** OnCancel 点击取消、点击遮罩或按 Esc 时触发。 */
	OnCancel func()
	/** OnInput 用户修改任一填参字段时触发，用于登记活跃。 */
	OnInput func()
}

/**
 * TemplateModalState 持有动态模板填参预览窗的全部响应式信号与派生实时预览。
 */
type TemplateModalState struct {
	/** Theme 为语义主题响应式信号。 */
	Theme *ui.Signal[theme.Theme]
	/** Open 控制填参弹窗显隐状态。 */
	Open *ui.Signal[bool]
	/** Title 保存当前模板标题。 */
	Title *ui.Signal[string]
	/** RawTemplate 保存原始动态模板正文。 */
	RawTemplate *ui.Signal[string]
	/** Fields 保存解析后的内置与交互变量列表。 */
	Fields *ui.Signal[[]TemplateField]
	/** InputValues 保存用户在各个交互字段中输入的当前值映射。 */
	InputValues *ui.Signal[map[string]string]
	/** RenderedPreview 为随 RawTemplate、Fields 与 InputValues 自动派生的实时渲染结果。 */
	RenderedPreview *ui.Memo[string]
	/** Actions 为外部渲染与输出回调集合。 */
	Actions TemplateModalActions
}

/**
 * NewTemplateModalState 初始化动态模板填参预览窗状态模型。
 * @param th 语义主题信号（nil 时回退暖玉琥珀）。
 * @param actions 渲染、粘贴、复制与取消回调集合。
 * @returns 初始化完成的 TemplateModalState 指针。
 */
func NewTemplateModalState(th *ui.Signal[theme.Theme], actions TemplateModalActions) *TemplateModalState {
	if th == nil {
		th = ui.NewSignal(theme.WarmJadeAmber)
	}
	rawSig := ui.NewSignal("")
	fieldsSig := ui.NewSignalFunc([]TemplateField{}, nil)
	valuesSig := ui.NewSignalFunc(map[string]string{}, nil)

	st := &TemplateModalState{
		Theme:       th,
		Open:        ui.NewSignal(false),
		Title:       ui.NewSignal(""),
		RawTemplate: rawSig,
		Fields:      fieldsSig,
		InputValues: valuesSig,
		Actions:     actions,
	}
	st.RenderedPreview = ui.NewMemo(func() string {
		raw := rawSig.Get()
		fields := fieldsSig.Get()
		vals := valuesSig.Get()
		if st.Actions.OnRender != nil {
			return st.Actions.OnRender(raw, maps.Clone(vals))
		}
		return RenderTemplatePreviewFallback(raw, fields, vals)
	})
	return st
}

/**
 * OpenTemplate 载入动态模板并初始化交互字段默认值后展示填参弹窗。
 * 若 fields 为空则自动调用 ExtractTemplateFields 解析原始模板。
 * @param title 模板标题。
 * @param raw 原始模板正文。
 * @param fields 预解析变量列表（可传 nil 自动解析）。
 * @param builtins 可选内置变量求值表（如 date / datetime / uuid / clipboard）。
 */
func (st *TemplateModalState) OpenTemplate(title, raw string, fields []TemplateField, builtins map[string]string) {
	if len(fields) == 0 {
		fields = ExtractTemplateFields(raw, builtins)
	} else {
		fields = slices.Clone(fields)
	}
	defaults := make(map[string]string, len(fields))
	for _, f := range fields {
		if f.Kind == TemplateFieldInput {
			defaults[f.Key] = f.DefaultValue
		}
	}
	st.Title.Set(strings.TrimSpace(title))
	st.RawTemplate.Set(raw)
	st.Fields.Set(fields)
	st.InputValues.Set(defaults)
	st.Open.Set(true)
}

/**
 * SetInputValue 更新指定交互字段的当前填参值（不可变副本写入，触发实时预览刷新）。
 * @param key 交互字段键名。
 * @param val 用户输入的新值。
 */
func (st *TemplateModalState) SetInputValue(key, val string) {
	next := maps.Clone(st.InputValues.Peek())
	if next == nil {
		next = make(map[string]string, 1)
	}
	next[key] = val
	st.InputValues.Set(next)
	if st.Actions.OnInput != nil {
		st.Actions.OnInput()
	}
}

/**
 * PasteResult 触发「粘贴结果」回调并关闭弹窗。
 */
func (st *TemplateModalState) PasteResult() {
	rendered := st.RenderedPreview.Peek()
	st.Open.Set(false)
	if st.Actions.OnPaste != nil {
		st.Actions.OnPaste(rendered)
	}
}

/**
 * CopyResult 触发「仅复制」回调并关闭弹窗。
 */
func (st *TemplateModalState) CopyResult() {
	rendered := st.RenderedPreview.Peek()
	st.Open.Set(false)
	if st.Actions.OnCopy != nil {
		st.Actions.OnCopy(rendered)
	}
}

/**
 * Cancel 取消填参并关闭弹窗。
 */
func (st *TemplateModalState) Cancel() {
	st.Open.Set(false)
	if st.Actions.OnCancel != nil {
		st.Actions.OnCancel()
	}
}

/**
 * TemplateModalView 返回独立挂载的动态模板填参预览视图，便于单测或独立二级浮窗使用。
 * @param st 模板填参状态模型。
 * @returns 符合 MyGo 单次构建规范的视图函数。
 */
func TemplateModalView(st *TemplateModalState) func() {
	return func() {
		c := ui.Current()
		c.Root().Style(s.Background(s.Transparent))
		ui.Themed(func() *ui.Theme {
			return st.Theme.Get().ToUITheme()
		}).
			Style(s.Width(s.Fill), s.Height(s.Fill), sansFontAttr(), s.Background(s.Transparent)).
			Children(func() {
				TemplateModalOverlay(st)
			})
	}
}

/**
 * TemplateModalOverlay 在父视图顶层按需渲染动态模板填参实时预览无边框毛玻璃弹窗。
 * @param st 模板填参状态模型。
 */
func TemplateModalOverlay(st *TemplateModalState) {
	ui.Show(st.Open, func() {
		builtinFields := ui.NewMemoFunc(func() []TemplateField {
			all := st.Fields.Get()
			out := make([]TemplateField, 0, len(all))
			for _, f := range all {
				if f.Kind == TemplateFieldBuiltin {
					out = append(out, f)
				}
			}
			return out
		}, nil)

		inputFields := ui.NewMemoFunc(func() []TemplateField {
			all := st.Fields.Get()
			out := make([]TemplateField, 0, len(all))
			for _, f := range all {
				if f.Kind == TemplateFieldInput {
					out = append(out, f)
				}
			}
			return out
		}, nil)

		ui.Overlay(func() {
			ui.Shortcut(0, ui.KeyEscape, func() {
				if st.Open.Peek() {
					st.Cancel()
				}
			})

			ui.Column().
				OnClick(func() {
					st.Cancel()
				}).
				Style(
					s.Position(s.Absolute),
					s.Insets(0),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Padding(24),
					s.Background(func() s.Color {
						t := st.Theme.Get()
						if t.Dark {
							return t.Background.WithAlpha(0.58).ToStyleColor()
						}
						return t.ShadowColor.WithAlpha(0.24).ToStyleColor()
					}),
				).
				Children(func() {
					ui.Column().
						Label(locales.ToolsTemplateLabel).
						OnClick(func() {}).
						Style(
							s.Dynamic(func() s.Attr {
								t := st.Theme.Get()
								return s.Of(
									s.Width(s.Fill),
									s.MaxWidth(540),
									s.MaxHeight(s.Percent(88)),
									s.Background(t.PanelGlass.Over(t.Background).WithAlpha(1).ToStyleColor()),
									s.Radius(t.Radius.XL),
									s.Padding(20),
									s.Gap(14),
									s.Overflow(s.Clip),
								)
							}),
							bindSignalShadow(st.Theme),
						).
						Children(func() {
							// 顶部标题与关闭按钮。
							ui.Row().
								Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).
								Children(func() {
									ui.Row().
										Style(s.Align(s.Center), s.Gap(8)).
										Children(func() {
											renderSVGIcon(IconTemplate, 17, bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.AccentText }))
											ui.Text(func() string {
												if t := strings.TrimSpace(st.Title.Get()); t != "" {
													return t
												}
												return locales.ToolsTemplateTitle()
											}).Style(
												sansFontAttr(),
												s.FontSize(16),
												s.FontWeight(s.Semibold),
												s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
											)
										})

									templateActionButton(st, locales.ToolsTemplateClose, false, func() {
										st.Cancel()
									})
								})

							// 只读内置变量自动求值轻览区（有内置变量时展示）。
							ui.Show(func() bool {
								return len(builtinFields.Get()) > 0
							}, func() {
								ui.Column().
									Label(locales.ToolsTemplateBuiltinsLabel).
									Style(
										s.Width(s.Fill),
										s.Padding(9, 12),
										s.Radius(10),
										s.Gap(4),
										s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
									).
									Children(func() {
										ui.Text(locales.ToolsTemplateBuiltins).Style(
											sansFontAttr(),
											s.FontSize(10.5),
											s.FontWeight(s.Semibold),
											s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
										)
										ui.Row().
											Style(s.Width(s.Fill), s.Wrap(true), s.Gap(8)).
											Children(func() {
												ui.For(builtinFields, func(f TemplateField) string { return f.Key }, func(f TemplateField) {
													bf := f
													ui.Text(fmt.Sprintf("{{%s}} = %s", bf.Key, bf.ResolvedValue)).Style(
														monoFontAttr(),
														s.FontSize(11),
														s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.AccentText })),
													)
												})
											})
									})
							})

							// 动态交互参数无边框表单（支持 Tab 顺次切换与 ↵ 直接提交）。
							ui.Show(func() bool {
								return len(inputFields.Get()) > 0
							}, func() {
								ui.Column().
									Style(s.Width(s.Fill), s.Gap(10)).
									Children(func() {
										firstField := ""
										if list := inputFields.Peek(); len(list) > 0 {
											firstField = list[0].Key
										}
										ui.For(inputFields, func(f TemplateField) string { return f.Key }, func(f TemplateField) {
											field := f
											localDraft := ui.NewSignal(st.InputValues.Peek()[field.Key])
											ui.Column().
												Style(s.Width(s.Fill), s.Gap(4)).
												Children(func() {
													ui.Text(field.Label).Style(
														sansFontAttr(),
														s.FontSize(11.5),
														s.FontWeight(s.Medium),
														s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
													)
													inp := ui.TextInputBase(localDraft).
														Placeholder(func() string { return locales.ToolsTemplateInput(field.Label) }).
														OnChange(func() {
															st.SetInputValue(field.Key, localDraft.Peek())
														}).
														OnSubmit(func() {
															st.SetInputValue(field.Key, localDraft.Peek())
															st.PasteResult()
														})
													el := inp.Element.
														Label(func() string { return locales.ToolsTemplateFieldLabel(field.Key) }).
														Style(
															s.Width(s.Fill),
															s.Padding(7, 11),
															s.Radius(10),
															s.FontSize(12.5),
															s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
															s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
															s.PlaceholderColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
														)
													if field.Key == firstField {
														el.AutoFocus()
													}
												})
										})
									})
							})

							// 实时渲染结果预览区。
							ui.Column().
								Style(
									s.Width(s.Fill),
									s.Padding(12, 14),
									s.Radius(12),
									s.Gap(6),
									s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
								).
								Children(func() {
									ui.Text(locales.ToolsLivePreview).Style(
										sansFontAttr(),
										s.FontSize(11),
										s.FontWeight(s.Semibold),
										s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
									)
									ui.ScrollView().
										Style(s.Width(s.Fill), s.MaxHeight(160)).
										Children(func() {
											ui.Text(st.RenderedPreview).Style(
												s.Width(s.Fill),
												sansFontAttr(),
												s.FontSize(12.5),
												s.LineHeight(1.5),
												s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
											)
										})
								})

							// 底部输出操作栏。
							ui.Row().
								Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).
								Children(func() {
									ui.Text(locales.ToolsTemplateKeyHint).Style(
										monoFontAttr(),
										s.FontSize(10.5),
										s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
									)
									ui.Row().
										Style(s.Align(s.Center), s.Gap(8)).
										Children(func() {
											templateActionButton(st, locales.CommonCancel, false, func() { st.Cancel() })
											templateActionButton(st, locales.ToolsTemplateCopyOnly, false, func() { st.CopyResult() })
											templateActionButton(st, locales.ToolsTemplatePaste, true, func() { st.PasteResult() })
										})
								})
						})
				})
		})
	})
}

func templateActionButton[V ui.StringValue](st *TemplateModalState, text V, primary bool, onClick func()) {
	ui.ButtonBase().
		Label(text).
		OnClick(onClick).
		Style(
			s.Padding(6, 13),
			s.Radius(10),
			s.Cursor(s.CursorPointer),
			s.Background(func() s.Color {
				t := st.Theme.Get()
				if primary {
					return t.FocusedCardBg.ToStyleColor()
				}
				return t.InsetBg.ToStyleColor()
			}),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		).
		Children(func() {
			ui.Text(text).Style(
				sansFontAttr(),
				s.FontSize(12),
				s.FontWeight(func() s.Weight {
					if primary {
						return s.Semibold
					}
					return s.Medium
				}),
				s.TextColor(func() s.Color {
					t := st.Theme.Get()
					if primary {
						return t.AccentText.ToStyleColor()
					}
					return t.TextPrimary.ToStyleColor()
				}),
			)
		})
}

/**
 * OpenFromTextlab 使用 internal/textlab.ParseTemplate 与实时求值上下文解析动态模板并展示填参预览窗。
 * @param title 模板标题。
 * @param raw 原始模板正文。
 * @param evalCtx 时钟、UUID 与当前剪贴板文本上下文。
 */
func (st *TemplateModalState) OpenFromTextlab(title, raw string, evalCtx textlab.TemplateEvalContext) {
	nowFn := evalCtx.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn()
	uuidVal := ""
	if evalCtx.UUIDGen != nil {
		uuidVal = evalCtx.UUIDGen()
	} else {
		uuidVal, _ = textlab.RenderTemplate("{{uuid}}", nil, evalCtx)
	}
	builtins := map[string]string{
		"date":      now.Format("2006-01-02"),
		"datetime":  now.Format("2006-01-02 15:04:05"),
		"uuid":      uuidVal,
		"clipboard": evalCtx.ClipboardText,
	}
	st.OpenTemplate(title, raw, ExtractTemplateFields(raw, builtins), builtins)
}

/**
 * ExtractTemplateFields 委托 internal/textlab.ParseTemplate 解析模板内置变量与交互输入字段，
 * 复用一致的去重与 JSX 抗误判语法，并填充内置变量的只读求值预览。
 * @param raw 原始模板正文。
 * @param builtins 内置变量求值映射表（可为 nil）。
 * @returns 去重后的有序 TemplateField 切片。
 */
func ExtractTemplateFields(raw string, builtins map[string]string) []TemplateField {
	spec := textlab.ParseTemplate(raw)
	out := make([]TemplateField, 0, len(spec.Fields))
	for _, f := range spec.Fields {
		if f.Kind == textlab.TemplateVarBuiltin {
			resolved := builtins[f.Key]
			if resolved == "" {
				resolved = "{{" + f.Key + "}}"
			}
			out = append(out, TemplateField{
				Key:           f.Key,
				Label:         f.Label,
				Kind:          TemplateFieldBuiltin,
				ResolvedValue: resolved,
			})
			continue
		}
		out = append(out, TemplateField{
			Key:          f.Key,
			Label:        f.Label,
			DefaultValue: f.DefaultValue,
			Kind:         TemplateFieldInput,
		})
	}
	return out
}

/**
 * RenderTemplatePreviewFallback 委托 internal/textlab.RenderTemplate 按当前填参值与内置变量快照执行实时渲染预览。
 * @param raw 原始模板正文。
 * @param fields 已解析的内置与交互字段列表。
 * @param values 用户输入的交互字段值表。
 * @returns 替换后的完整文本预览。
 */
func RenderTemplatePreviewFallback(raw string, fields []TemplateField, values map[string]string) string {
	builtinMap := make(map[string]string, len(fields))
	for _, f := range fields {
		if f.Kind == TemplateFieldBuiltin {
			builtinMap[f.Key] = f.ResolvedValue
		}
	}

	evalCtx := textlab.TemplateEvalContext{
		ClipboardText: builtinMap["clipboard"],
	}
	if d, ok := builtinMap["datetime"]; ok && d != "" {
		if parsed, err := time.Parse("2006-01-02 15:04:05", d); err == nil {
			evalCtx.Now = func() time.Time { return parsed }
		}
	} else if d, ok := builtinMap["date"]; ok && d != "" {
		if parsed, err := time.Parse("2006-01-02", d); err == nil {
			evalCtx.Now = func() time.Time { return parsed }
		}
	}
	if u, ok := builtinMap["uuid"]; ok && u != "" {
		evalCtx.UUIDGen = func() string { return u }
	}

	rendered, err := textlab.RenderTemplate(raw, values, evalCtx)
	if err != nil {
		return raw
	}
	return rendered
}
