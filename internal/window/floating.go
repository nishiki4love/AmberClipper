/**
 * @file internal/window/floating.go
 * @description 无边框毛玻璃二级浮窗配置辅助函数。
 * 统一 OCR/二维码结果浮窗、空格速览扩展浮窗与历史图片二次标注窗口的圆角、毛玻璃材质与置顶无边框参数，
 * 严格遵循 DESIGN.md 第 2、4、6 节无边框毛玻璃设计规范。
 */
package window

import (
	"github.com/egoist/mygo"

	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * 二级毛玻璃浮窗默认视觉与尺寸常量（对齐 DESIGN.md 第 4.3 与 6.1 节 rounded-xl: 20px）。
 */
const (
	/** 默认二级浮窗圆角半径（DIP）。 */
	DefaultFloatingSheetCornerRadius = 20
	/** 默认二级浮窗宽度（对齐 DESIGN.md 第 6.1 节 w-[640px]）。 */
	DefaultFloatingSheetWidth = 640
	/** 默认二级浮窗高度。 */
	DefaultFloatingSheetHeight = 480
	/** 默认二级浮窗毛玻璃材质。 */
	DefaultFloatingSheetVibrancy = mygo.VibrancyPopover
	/** 默认二级浮窗标题。 */
	DefaultFloatingSheetTitle = "AmberClipper"
	/** 独立无边框看图预览窗默认宽度（DIP）。 */
	DefaultImageViewerWidth = 860
	/** 独立无边框看图预览窗默认高度（DIP）。 */
	DefaultImageViewerHeight = 620
	/** 独立无边框看图预览窗最小宽度（DIP）。 */
	DefaultImageViewerMinWidth = 600
	/** 独立无边框看图预览窗最小高度（DIP）。 */
	DefaultImageViewerMinHeight = 440
	/** ⌘T 双栏文本工坊窗口默认宽度（DIP）。 */
	DefaultTextWorkshopWidth = 880
	/** ⌘T 双栏文本工坊窗口默认高度（DIP）。 */
	DefaultTextWorkshopHeight = 580
	/** ⌘T 双栏文本工坊窗口最小宽度（DIP）。 */
	DefaultTextWorkshopMinWidth = 720
	/** ⌘T 双栏文本工坊窗口最小高度（DIP）。 */
	DefaultTextWorkshopMinHeight = 480
)

/**
 * NewFloatingSheetOptions 构造统一视觉规范的无边框毛玻璃二级浮窗参数。
 * 适用于离线 OCR/二维码结果浮窗与历史图片二次标注窗口：
 * 采用彻底无边框（Frameless）、透明底、置顶（AlwaysOnTop）、16px 大圆角及原生毛玻璃材质，
 * 并禁用系统全屏空间切换，对传入的尺寸与最小尺寸执行安全下限保护。
 * @param {string} title 窗口标题（用于辅助功能与系统窗口列表标识，留空使用默认值）。
 * @param {int} width 初始窗口宽度（DIP，小于等于 0 时使用默认宽度 640）。
 * @param {int} height 初始窗口高度（DIP，小于等于 0 时使用默认高度 480）。
 * @param {int} minW 最小可缩放宽度（DIP，小于 0 时归零）。
 * @param {int} minH 最小可缩放高度（DIP，小于 0 时归零）。
 * @param {mygo.Vibrancy} vibrancy 毛玻璃材质枚举（为空时回退至 VibrancyPopover）。
 * @param {mygo.Content} content 浮窗原生 UI 视图内容。
 * @returns {mygo.WindowOptions} 符合 AmberClipper 设计系统的二级浮窗创建参数。
 */
func NewFloatingSheetOptions(
	title string,
	width, height, minW, minH int,
	vibrancy mygo.Vibrancy,
	content mygo.Content,
) mygo.WindowOptions {
	if title == "" {
		title = DefaultFloatingSheetTitle
	}
	if width <= 0 {
		width = DefaultFloatingSheetWidth
	}
	if height <= 0 {
		height = DefaultFloatingSheetHeight
	}
	if minW < 0 {
		minW = 0
	}
	if minH < 0 {
		minH = 0
	}
	if minW > 0 && width < minW {
		width = minW
	}
	if minH > 0 && height < minH {
		height = minH
	}
	if vibrancy == mygo.VibrancyNone {
		vibrancy = DefaultFloatingSheetVibrancy
	}

	return mygo.WindowOptions{
		Title:             title,
		Width:             width,
		Height:            height,
		MinWidth:          minW,
		MinHeight:         minH,
		Frameless:         true,
		Transparent:       true,
		Vibrancy:          vibrancy,
		CornerRadius:      DefaultFloatingSheetCornerRadius,
		AlwaysOnTop:       true,
		DisableFullScreen: true,
		FullScreen:        false,
		Content:           content,
	}
}

/**
 * NewImageViewerOptions 构造独立无边框毛玻璃看图预览窗的 MyGo 窗口选项。
 * 复用二级毛玻璃浮窗 20px 圆角与置顶无边框规范，并提供适合看图、缩放与二次标注的默认与最小尺寸保护。
 * @param {string} title 窗口标题（留空默认使用「图片预览」）。
 * @param {mygo.Vibrancy} vibrancy 原生毛玻璃材质枚举。
 * @param {mygo.Content} content 看图窗原生 UI 视图内容。
 * @returns {mygo.WindowOptions} 构建独立看图预览窗所需的完整 MyGo 参数。
 */
func NewImageViewerOptions(
	title string,
	vibrancy mygo.Vibrancy,
	content mygo.Content,
) mygo.WindowOptions {
	if title == "" {
		title = locales.ToolsWindowViewer()
	}
	return NewFloatingSheetOptions(
		title,
		DefaultImageViewerWidth,
		DefaultImageViewerHeight,
		DefaultImageViewerMinWidth,
		DefaultImageViewerMinHeight,
		vibrancy,
		content,
	)
}

/**
 * NewTextWorkshopOptions 构造 ⌘T 双栏无边框毛玻璃文本工坊独立窗口的 MyGo 窗口选项。
 * 默认尺寸 880×580、最小尺寸 720×480、20px 圆角与原生毛玻璃材质，对齐 DESIGN.md 第 6.1 节规范。
 * @param {string} title 窗口标题（留空默认使用「AmberClipper 文本工坊」）。
 * @param {mygo.Vibrancy} vibrancy 原生毛玻璃材质枚举。
 * @param {mygo.Content} content 文本工坊原生 UI 视图内容。
 * @returns {mygo.WindowOptions} 构建文本工坊独立窗口所需的完整 MyGo 参数。
 */
func NewTextWorkshopOptions(
	title string,
	vibrancy mygo.Vibrancy,
	content mygo.Content,
) mygo.WindowOptions {
	if title == "" {
		title = locales.ToolsWindowWorkshop()
	}
	return NewFloatingSheetOptions(
		title,
		DefaultTextWorkshopWidth,
		DefaultTextWorkshopHeight,
		DefaultTextWorkshopMinWidth,
		DefaultTextWorkshopMinHeight,
		vibrancy,
		content,
	)
}
