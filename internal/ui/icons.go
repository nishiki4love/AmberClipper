/**
 * @file internal/ui/icons.go
 * @description AmberClipper 内嵌单色线性矢量图标库（基于 MyGo ui.SVG）。
 * 所有图标统一采用 24×24 viewBox、1.5px 细线条与 currentColor 继承语义，
 * 无需外部静态图标资源文件即可在高分屏下无损渲染并自动跟随四套主题变色。
 */
package ui

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

/**
 * parseLineIcon 将单色细线 SVG 内部路径包裹为标准 24×24 currentColor 矢量图标。
 * @param body SVG 内部几何元素字符串。
 * @returns 编译期解析缓存的 *ui.SVG 实例。
 */
func parseLineIcon(body string) *ui.SVG {
	raw := `<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` + body + `</svg>`
	return ui.MustParseSVG([]byte(raw))
}

/**
 * 全局预解析单色线性矢量图标集合，避免视图渲染期间重复解析 XML。
 */
var (
	/** IconSearch 放大镜搜索图标（胶囊左区 18px）。 */
	IconSearch = parseLineIcon(`<circle cx="11" cy="11" r="6.5"/><path d="M16 16l4.5 4.5"/>`)

	/** IconCropFree 区域截图取景框图标（对应 Material crop_free，17px）。 */
	IconCropFree = parseLineIcon(`<path d="M4 9V6a2 2 0 0 1 2-2h3"/><path d="M15 4h3a2 2 0 0 1 2 2v3"/><path d="M20 15v3a2 2 0 0 1-2 2h-3"/><path d="M9 20H6a2 2 0 0 1-2-2v-3"/>`)

	/** IconUnfoldMore 滚动长截图上下展开图标（对应 Material unfold_more，17px）。 */
	IconUnfoldMore = parseLineIcon(`<path d="M8 9l4-4 4 4"/><path d="M8 15l4 4 4-4"/>`)

	/** IconBlurOn 安全模糊点阵遮罩图标（对应 Material blur_on，17px）。 */
	IconBlurOn = parseLineIcon(`<circle cx="12" cy="12" r="2.2"/><circle cx="6.5" cy="12" r="1.2"/><circle cx="17.5" cy="12" r="1.2"/><circle cx="12" cy="6.5" r="1.2"/><circle cx="12" cy="17.5" r="1.2"/><circle cx="8" cy="8" r="0.9"/><circle cx="16" cy="8" r="0.9"/><circle cx="8" cy="16" r="0.9"/><circle cx="16" cy="16" r="0.9"/>`)

	/** IconFilter 轻量漏斗筛选开关图标（16px）。 */
	IconFilter = parseLineIcon(`<path d="M4 6h16l-6.2 7.2v4.8l-3.6 1.8v-6.6L4 6z"/>`)

	/** IconSettings 偏好设置齿轮图标（16px）。 */
	IconSettings = parseLineIcon(`<circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09a1.65 1.65 0 0 0-1-1.51 1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09a1.65 1.65 0 0 0 1.51-1 1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33h.08a1.65 1.65 0 0 0 .92-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 .92 1.51h.08a1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82v.08a1.65 1.65 0 0 0 1.51.92H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51.92z"/>`)

	/** IconDocument 文件卡片文档线性图标（对应 Material description，18px）。 */
	IconDocument = parseLineIcon(`<path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8z"/><path d="M14 3v5h5"/><path d="M9 13h6"/><path d="M9 17h4"/>`)

	/** IconFolder 文件夹卡片目录线性图标（18px）。 */
	IconFolder = parseLineIcon(`<path d="M3 7a2 2 0 0 1 2-2h4.2l2 2.2H19a2 2 0 0 1 2 2V17a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7z"/>`)

	/** IconTemplate 动态模板花括号线性图标（18px）。 */
	IconTemplate = parseLineIcon(`<path d="M8 5a2 2 0 0 0-2 2v3a2 2 0 0 1-2 2 2 2 0 0 1 2 2v3a2 2 0 0 0 2 2"/><path d="M16 5a2 2 0 0 1 2 2v3a2 2 0 0 0 2 2 2 2 0 0 0-2 2v3a2 2 0 0 1-2 2"/>`)

	/** IconClose 关闭浮窗交叉线性图标（16px）。 */
	IconClose = parseLineIcon(`<path d="M6 6l12 12"/><path d="M18 6L6 18"/>`)

	/** IconPlus 新建线性图标（14px）。 */
	IconPlus = parseLineIcon(`<path d="M12 5v14"/><path d="M5 12h14"/>`)

	/** IconChevronUp 与 IconChevronDown 为排序上移与下移图标（14px）。 */
	IconChevronUp   = parseLineIcon(`<path d="M6 15l6-6 6 6"/>`)
	IconChevronDown = parseLineIcon(`<path d="M6 9l6 6 6-6"/>`)

	/** IconCopy 复制文本/内容线性图标（15px）。 */
	IconCopy = parseLineIcon(`<rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"/>`)

	/** IconOCR 离线文字识别标识线性图标（16px）。 */
	IconOCR = parseLineIcon(`<path d="M4 8V6a2 2 0 0 1 2-2h2"/><path d="M16 4h2a2 2 0 0 1 2 2v2"/><path d="M20 16v2a2 2 0 0 1-2 2h-2"/><path d="M8 20H6a2 2 0 0 1-2-2v-2"/><path d="M8 10h8"/><path d="M8 14h5"/>`)

	/** IconPin 桌面贴图图钉线性图标（15px）。 */
	IconPin = parseLineIcon(`<path d="M14 4l6 6-2 2-2-1-4 4 1 3-2 2-3.5-3.5L4 20l3.5-3.5L4 13l2-2 3 1 4-4-1-2 2-2z"/>`)

	/** IconFlip 翻转/切换格式线性图标（15px）。 */
	IconFlip = parseLineIcon(`<path d="M7 7h11l-3-3"/><path d="M17 17H6l3 3"/>`)

	/** IconUndo 撤销线性图标（15px）。 */
	IconUndo = parseLineIcon(`<path d="M9 14L4 9l5-5"/><path d="M4 9h10.5a5.5 5.5 0 0 1 0 11H11"/>`)

	/** IconRedo 重做线性图标（15px）。 */
	IconRedo = parseLineIcon(`<path d="M15 14l5-5-5-5"/><path d="M20 9H9.5a5.5 5.5 0 0 0 0 11H13"/>`)

	/** IconToolRect 截图标注工具 1：矩形框线性图标。 */
	IconToolRect = parseLineIcon(`<rect x="4" y="6" width="16" height="12" rx="2"/>`)

	/** IconToolEllipse 截图标注工具 2：椭圆线性图标。 */
	IconToolEllipse = parseLineIcon(`<ellipse cx="12" cy="12" rx="8" ry="6"/>`)

	/** IconToolArrow 截图标注工具 3：箭头线性图标。 */
	IconToolArrow = parseLineIcon(`<path d="M5 19L19 5"/><path d="M10 5h9v9"/>`)

	/** IconToolBrush 截图标注工具 4：自由画笔线性图标。 */
	IconToolBrush = parseLineIcon(`<path d="M4 20l4.5-1.2L19 8.3a1.8 1.8 0 0 0 0-2.6l-.7-.7a1.8 1.8 0 0 0-2.6 0L5.2 15.5 4 20z"/>`)

	/** IconToolMosaic 截图标注工具 5：马赛克/安全模糊线性图标。 */
	IconToolMosaic = parseLineIcon(`<rect x="4" y="4" width="6.5" height="6.5" rx="1"/><rect x="13.5" y="4" width="6.5" height="6.5" rx="1"/><rect x="4" y="13.5" width="6.5" height="6.5" rx="1"/><rect x="13.5" y="13.5" width="6.5" height="6.5" rx="1"/>`)

	/** IconToolText 截图标注工具 6：文字标注线性图标。 */
	IconToolText = parseLineIcon(`<path d="M5 6h14"/><path d="M12 6v13"/><path d="M9 19h6"/>`)

	/** IconToolHighlight 截图标注工具 7：荧光高亮笔线性图标。 */
	IconToolHighlight = parseLineIcon(`<path d="M4 17l4 3 10-10-4-4L4 16v1z"/><path d="M4 20h16"/>`)

	/** IconToolStep 截图标注工具 8：序号圆章线性图标。 */
	IconToolStep = parseLineIcon(`<circle cx="12" cy="12" r="8"/><path d="M11 9.5l1.5-1.5v8"/>`)

	/** IconToolEyedropper 截图标注工具 9：吸管取色线性图标。 */
	IconToolEyedropper = parseLineIcon(`<path d="M14.5 5.5l4 4"/><path d="M17.5 3.5a2.1 2.1 0 0 1 3 3L17 10l-4-4 4.5-2.5z"/><path d="M13 6l-7.5 7.5a2 2 0 0 0-.5 1L4 20l5.5-1a2 2 0 0 0 1-.5L18 11"/>`)
)

/**
 * renderSVGIcon 渲染指定尺寸与响应式颜色的单色线性矢量图标。
 * @param svg 预解析的 *ui.SVG 实例。
 * @param size 渲染边长（逻辑像素）。
 * @param colorFn 响应式图标颜色闭包。
 * @returns 构建完成的 ui.Icon 元素。
 */
func renderSVGIcon(svg *ui.SVG, size float32, colorFn func() s.Color) ui.Element {
	return ui.Icon(svg).Style(
		s.Width(size),
		s.Height(size),
		s.Shrink(0),
		s.TextColor(colorFn),
	)
}
