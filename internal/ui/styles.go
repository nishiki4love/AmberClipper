package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * bindThemeColor 创建响应式颜色读取闭包，确保所有组件严格跟随四套语义主题热切换而无硬编码色值。
 * @param state 主面板状态模型。
 * @param pick 从当前 Theme 中提取目标 RGBA 的选择器。
 * @returns 供 style.Background / style.TextColor 等属性使用的动态颜色函数。
 */
func bindThemeColor(state *PanelState, pick func(theme.Theme) theme.RGBA) func() s.Color {
	return func() s.Color {
		return pick(state.Theme.Get()).ToStyleColor()
	}
}

/**
 * backdropScrimColor 返回统一的柔雾模态遮罩色，充分弱化底层卡片文字噪点以突出浮窗主体。
 */
func backdropScrimColor(t theme.Theme) s.Color {
	if t.Dark {
		return theme.NewRGBA(8, 10, 14, 0.78).ToStyleColor()
	}
	return t.TextSecondary.WithAlpha(0.12).Over(t.Background).WithAlpha(0.84).ToStyleColor()
}

/**
 * modalSurfaceColor 返回模态浮窗本体的高不透明度主题底色，暗色模式下微抬升以无边框清晰分离遮罩。
 */
func modalSurfaceColor(t theme.Theme) s.Color {
	if t.Dark {
		return t.CardHover.Over(t.Background).WithAlpha(1).ToStyleColor()
	}
	return t.PanelGlass.Over(t.Background).WithAlpha(1).ToStyleColor()
}

/**
 * bindBackdropScrim 返回从当前语义主题派生的柔雾遮罩底色，杜绝硬编码颜色值。
 * @param state 主面板状态模型。
 * @returns 供浮层背景使用的动态颜色函数。
 */
func bindBackdropScrim(state *PanelState) func() s.Color {
	return func() s.Color {
		return backdropScrimColor(state.Theme.Get())
	}
}

/**
 * sansFontAttr 返回 macOS 原生无衬线中英文排版字体属性（PingFang SC / SF Pro Text）。
 * @returns 供元素 .Style(...) 使用的字体族属性。
 */
func sansFontAttr() s.Attr {
	return s.Font(theme.NativeSansFontStack)
}

/**
 * monoFontAttr 返回 macOS 原生等宽数值与代码字体属性（SF Mono / Menlo）。
 * 用于卡片序号、快捷键提示、色值 HEX/OKLCH、代码块、域名、密钥掩码与文件路径。
 * @returns 供元素 .Style(...) 使用的等宽字体族属性。
 */
func monoFontAttr() s.Attr {
	return s.Font(theme.NativeMonoFontStack)
}

/**
 * bindCapsuleShadow 生成上方独立搜滤胶囊条的极轻环境漫反射阴影（对齐 DESIGN.md 2.2 节与 Stitch 设计稿）。
 * @param state 主面板状态模型。
 * @returns 动态 BoxShadow 属性绑定。
 */
func bindCapsuleShadow(state *PanelState) s.Attr {
	return s.Dynamic(func() s.Attr {
		t := state.Theme.Get()
		if t.Dark {
			return s.Shadow(s.BoxShadow{
				X:     0,
				Y:     14,
				Blur:  38,
				Color: t.CapsuleShadowColor.ToStyleColor(),
			})
		}
		return s.Shadow(s.BoxShadow{
			X:     0,
			Y:     12,
			Blur:  36,
			Color: t.CapsuleShadowColor.ToStyleColor(),
		})
	})
}

/**
 * bindPanelShadow 生成符合 DESIGN.md 2.2 节的极轻环境漫反射悬浮阴影，拒绝厚重纯黑轮廓。
 * @param state 主面板状态模型。
 * @returns 动态 BoxShadow 属性绑定。
 */
func bindPanelShadow(state *PanelState) s.Attr {
	return s.Dynamic(func() s.Attr {
		t := state.Theme.Get()
		if t.Dark {
			return s.Shadow(s.BoxShadow{
				X:     0,
				Y:     24,
				Blur:  64,
				Color: t.ShadowColor.ToStyleColor(),
			})
		}
		return s.Shadow(s.BoxShadow{
			X:     0,
			Y:     20,
			Blur:  56,
			Color: t.ShadowColor.ToStyleColor(),
		})
	})
}

/**
 * borderlessActionButton 创建彻底无边框的轻文字交互按钮，悬停时仅浮现极轻半透明底色。
 * @param state 主面板状态模型。
 * @param text 按钮展示文案，传入函数时随界面语言更新。
 * @param accent 为 true 时着主题主焦点色，否则着次级文本色。
 * @param onClick 点击回调。
 * @returns 构建完成的无边框按钮元素。
 */
func borderlessActionButton[V ui.StringValue](state *PanelState, text V, accent bool, onClick func()) ui.Element {
	return ui.ButtonBase().
		Label(text).
		OnClick(onClick).
		Style(
			s.Padding(4, 8),
			s.Radius(8),
			s.Cursor(s.CursorPointer),
			s.Background(s.Transparent),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
			s.Pressed(s.Background(s.Palette.SurfacePressed)),
		).
		Children(func() {
			ui.Text(text).Style(
				s.FontSize(12),
				s.FontWeight(s.Medium),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA {
					if accent {
						return t.AccentText
					}
					return t.TextSecondary
				})),
			)
		})
}

/**
 * borderlessPillButton 创建无边框扁平微光底按钮，用于弹窗内主操作与设置分段选项。
 * @param state 主面板状态模型。
 * @param text 按钮展示文案，传入函数时随界面语言更新。
 * @param active 动态判断按钮是否处于选中激活态，传 nil 表示非切换式按钮。
 * @param onClick 点击回调。
 * @returns 构建完成的按钮元素。
 */
func borderlessPillButton[V ui.StringValue](state *PanelState, text V, active func() bool, onClick func()) ui.Element {
	return ui.ButtonBase().
		Label(text).
		OnClick(onClick).
		Style(
			s.Padding(6, 12),
			s.Radius(10),
			s.Cursor(s.CursorPointer),
			s.Background(func() s.Color {
				t := state.Theme.Get()
				if active != nil && active() {
					return t.FocusedCardBg.ToStyleColor()
				}
				return t.InsetBg.ToStyleColor()
			}),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		).
		Children(func() {
			ui.Text(text).Style(
				s.FontSize(12),
				s.FontWeight(func() s.Weight {
					if active != nil && active() {
						return s.Semibold
					}
					return s.Medium
				}),
				s.TextColor(func() s.Color {
					t := state.Theme.Get()
					if active != nil && active() {
						return t.AccentText.ToStyleColor()
					}
					return t.TextPrimary.ToStyleColor()
				}),
			)
		})
}

/**
 * borderlessIconButton 创建 28×28 圆形无边框单色线性 SVG 图标按钮。
 * 悬停仅浮现极低透明度圆底，激活态采用主题微光圆底与 AccentText 着色。
 * @param state 主面板状态模型。
 * @param icon 预解析单色线性 *ui.SVG 图标。
 * @param iconSize 图标渲染边长（逻辑像素，常规 16–18）。
 * @param label 无障碍名称与测试定位标识。
 * @param active 动态判断是否激活，可为 nil。
 * @param onClick 点击回调。
 * @returns 构建完成的图标按钮元素。
 */
func borderlessIconButton[V ui.StringValue](state *PanelState, icon *ui.SVG, iconSize float32, label V, active func() bool, onClick func()) ui.Element {
	if iconSize <= 0 {
		iconSize = 17
	}
	return ui.ButtonBase().
		Label(label).
		OnClick(onClick).
		Style(
			s.Width(28),
			s.Height(28),
			s.Radius(14),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Cursor(s.CursorPointer),
			s.Background(func() s.Color {
				t := state.Theme.Get()
				if active != nil && active() {
					return t.FocusedCardBg.ToStyleColor()
				}
				return s.Transparent
			}),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		).
		Children(func() {
			renderSVGIcon(icon, iconSize, func() s.Color {
				t := state.Theme.Get()
				if active != nil && active() {
					return t.AccentText.ToStyleColor()
				}
				return t.TextSecondary.ToStyleColor()
			})
		})
}

/**
 * metaDot 渲染 DESIGN.md 统一规定的中点分隔符（" · "）。
 * @param state 主面板状态模型。
 */
func metaDot(state *PanelState) {
	ui.Text(theme.MetaSeparator).Style(
		s.FontSize(11),
		s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
	)
}

/** compactWindowWidth 为切换到窄窗布局的内容宽度，介于 380 抽屉态与 944 居中态之间。 */
const compactWindowWidth = 560

/**
 * compactWindow 响应式判断当前窗口是否过窄，浮层据此改为换行或上下排布。须在视图中调用。
 */
func compactWindow() *ui.Memo[bool] {
	size := ui.Current().Size()
	return ui.NewMemo(func() bool { return size.Get().Width < compactWindowWidth })
}

/**
 * displayItemTitle 返回条目的规范展示标题，为空时按正文或内容类型生成兜底标题，不可读的加密条目显示锁定文案。
 * @param item 剪贴板记录。
 * @returns 单行展示标题。
 */
func displayItemTitle(item domain.ClipItem) string {
	if t := item.DisplayTitle(); t != "" {
		return t
	}
	if txt := firstNonEmptyLine(item.ContentText); txt != "" {
		return truncateRunes(txt, 42)
	}
	if item.IsEncrypted {
		return locales.PanelItemLocked()
	}
	return item.ContentType.Label()
}

/**
 * panelItemTitle 在 displayItemTitle 之上结合解锁状态：已解锁分组里没有标题的图片显示类型名，避免误报锁定。
 */
func panelItemTitle(item domain.ClipItem, locked bool) string {
	if isLockedItem(item) && !locked {
		return item.ContentType.Label()
	}
	return displayItemTitle(item)
}

/**
 * displaySourceName 返回卡片顶部元信息左侧展示的来源名称。
 * 本机截图优先展示“本机截图”，其余优先展示来源应用名。
 * @param item 剪贴板记录。
 * @returns 来源名称文案。
 */
func displaySourceName(item domain.ClipItem) string {
	if item.SourceType == domain.SourceTypeLocalScreenshot {
		return domain.SourceTypeLocalScreenshot.Label()
	}
	if app := strings.TrimSpace(item.SourceApp); app != "" {
		return app
	}
	return item.SourceType.Label()
}

/**
 * formatByteSize 将字节数格式化为紧凑人类可读字符串（如 4.2 KB）。
 * @param n 字节数。
 * @returns 格式化容量文本。
 */
func formatByteSize(n int64) string {
	if n <= 0 {
		return "0 B"
	}
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case n >= gb:
		return fmt.Sprintf("%.1f GB", float64(n)/float64(gb))
	case n >= mb:
		return fmt.Sprintf("%.1f MB", float64(n)/float64(mb))
	case n >= kb:
		return fmt.Sprintf("%.1f KB", float64(n)/float64(kb))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

/**
 * countTextLines 计算文本非零行数，至少返回 1（非空文本）。
 * @param text 待统计文本。
 * @returns 文本总行数。
 */
func countTextLines(text string) int {
	trimmed := strings.TrimRight(text, "\r\n")
	if trimmed == "" {
		return 0
	}
	return strings.Count(trimmed, "\n") + 1
}

/**
 * previewLines 提取文本前 maxLines 行并按每行最大字符数安全截断，供卡片内嵌预览使用。
 * @param text 原始多行文本。
 * @param maxLines 最多保留行数。
 * @param maxLineRunes 单行最大字符数。
 * @returns 裁剪后的预览字符串。
 */
func previewLines(text string, maxLines, maxLineRunes int) string {
	if strings.TrimSpace(text) == "" {
		return ""
	}
	raw := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	out := make([]string, 0, min(len(raw), maxLines))
	for _, line := range raw {
		if len(out) >= maxLines {
			break
		}
		out = append(out, truncateRunes(line, maxLineRunes))
	}
	return strings.Join(out, "\n")
}

/**
 * firstNonEmptyLine 返回文本首个非空行。
 */
func firstNonEmptyLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

/**
 * truncateRunes 按 Unicode 字符数截断字符串并附加省略号。
 */
func truncateRunes(str string, limit int) string {
	if limit <= 0 || utf8.RuneCountInString(str) <= limit {
		return str
	}
	runes := []rune(str)
	return string(runes[:limit]) + "…"
}

/**
 * splitItemPaths 拆分文件或文件夹条目中的按行路径切片。
 */
func splitItemPaths(text string) []string {
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

/**
 * isImageFilePath 判断本地文件路径是否属于常见图片格式，用于按需呈现“转为图片本体粘贴”动作。
 * @param p 文件路径。
 * @returns 属于常见图片后缀时返回 true。
 */
func isImageFilePath(p string) bool {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(p)))
	switch ext {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".heic", ".bmp", ".tiff", ".tif":
		return true
	default:
		return false
	}
}

/**
 * shortenDisplayPath 将用户主目录前缀替换为 ~ 以便在卡片中紧凑呈现。
 */
func shortenDisplayPath(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" && strings.HasPrefix(trimmed, home) {
		return "~" + strings.TrimPrefix(trimmed, home)
	}
	return trimmed
}

/**
 * effectiveCharCount 返回条目的字符总数，优先使用已统计字段并兼容手工构造测试数据。
 */
func effectiveCharCount(item domain.ClipItem) int {
	if item.CharCount > 0 {
		return item.CharCount
	}
	return utf8.RuneCountInString(item.ContentText)
}

/**
 * signalCheckbox 渲染无边框复选框。主题把边框色置为透明，框架自带样式在未勾选时完全不可见，
 * 因此用一块中性底色标出勾选位。
 * @param th 语义主题信号。
 * @param checked 勾选状态信号。
 * @param label 右侧文案，同时作为无障碍名称。
 * @param onChange 勾选变化后的回调。Element.OnClick 会整体替换点击处理，链式追加会让复选框失去切换能力，
 *                 因此切换与回调在同一个处理器里完成。
 */
func signalCheckbox[V ui.StringValue](th *ui.Signal[theme.Theme], checked *ui.Signal[bool], label V, onChange func()) ui.Element {
	return ui.CheckboxBase(checked).
		Label(label).
		OnClick(func() {
			checked.Set(!checked.Peek())
			onChange()
		}).
		Style(
			s.Direction(s.Horizontal),
			s.Align(s.Center),
			s.Gap(8),
			s.Radius(6),
			s.Cursor(s.CursorPointer),
		).
		Children(func() {
			ui.Row().
				Style(
					s.Width(16),
					s.Height(16),
					s.Shrink(0),
					s.Radius(5),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Background(func() s.Color {
						t := th.Get()
						if checked.Get() {
							return t.AccentSwatch.ToStyleColor()
						}
						return t.TextSecondary.WithAlpha(0.28).ToStyleColor()
					}),
				).
				Children(func() {
					ui.Show(checked, func() {
						renderSVGIcon(IconCheck, 12, bindSignalThemeColor(th, func(t theme.Theme) theme.RGBA { return t.AccentSwatchText }))
					})
				})
			ui.Text(label).Style(
				sansFontAttr(),
				s.FontSize(12.5),
				s.TextColor(bindSignalThemeColor(th, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)
		})
}

/**
 * metaLineLimit 返回列表次级说明的行数上限。英文较长，窄栏里允许折成两行，以免时间与状态被省略；中文保持单行。
 */
func metaLineLimit() int {
	if strings.HasPrefix(i18n.Locale(), "zh") {
		return 1
	}
	return 2
}
