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

	"github.com/nishiki4love/AmberClipper/internal/lineicon"
)

/**
 * parseLineIcon 将单色细线 SVG 内部路径包裹为标准 24×24 currentColor 矢量图标。
 * @param body SVG 内部几何元素字符串。
 * @returns 编译期解析缓存的 *ui.SVG 实例。
 */
func parseLineIcon(body string) *ui.SVG {
	return lineicon.New(body)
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
	IconClose = lineicon.Close

	/** IconCopy 复制文本/内容线性图标（15px）。 */
	IconCopy = lineicon.Copy

	/** IconOCR 离线文字识别标识线性图标（16px）。 */
	IconOCR = lineicon.OCR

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
	IconToolBrush = lineicon.Brush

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

	/** IconAutoRedact 画布一键敏感打码线性图标（盾形与脱敏遮蔽格）。 */
	IconAutoRedact = parseLineIcon(`<path d="M12 3l7 3v5c0 4.5-3 8.2-7 10-4-1.8-7-5.5-7-10V6l7-3z"/><path d="M9 10h6"/><path d="M9 13.5h4"/>`)

	/** IconBeautify 本地截图美化线性图标（微圆角画框与精致星芒）。 */
	IconBeautify = parseLineIcon(`<rect x="4" y="6" width="14" height="14" rx="3"/><path d="M18 3v4"/><path d="M16 5h4"/><path d="M8 15l2.5-2.5L13 15l2-2"/>`)

	/** IconWindowShadow 窗口透明阴影捕获切换线性图标（圆角主窗与右下柔和阴影层）。 */
	IconWindowShadow = parseLineIcon(`<rect x="4" y="4" width="13" height="11" rx="2.5"/><path d="M8 19h9.5a2.5 2.5 0 0 0 2.5-2.5V8"/>`)

	/** IconZoomIn 看图预览放大线性图标（放大镜与加号）。 */
	IconZoomIn = parseLineIcon(`<circle cx="11" cy="11" r="6.5"/><path d="M16 16l4.5 4.5"/><path d="M11 8v6"/><path d="M8 11h6"/>`)

	/** IconZoomOut 看图预览缩小线性图标（放大镜与减号）。 */
	IconZoomOut = parseLineIcon(`<circle cx="11" cy="11" r="6.5"/><path d="M16 16l4.5 4.5"/><path d="M8 11h6"/>`)

	/** IconZoomFit 看图预览适配窗口线性图标（四角内收标尺）。 */
	IconZoomFit = parseLineIcon(`<path d="M4 9V5h4"/><path d="M20 9V5h-4"/><path d="M4 15v4h4"/><path d="M20 15v4h-4"/><rect x="8.5" y="8.5" width="7" height="7" rx="1"/>`)

	/** IconRotateCW 看图预览顺时针 90° 旋转线性图标。 */
	IconRotateCW = parseLineIcon(`<path d="M20 11a8 8 0 1 0-2.3 5.6"/><path d="M20 4v7h-7"/>`)

	/** IconRotateCCW 看图预览逆时针 90° 旋转线性图标。 */
	IconRotateCCW = parseLineIcon(`<path d="M4 11a8 8 0 1 1 2.3 5.6"/><path d="M4 4v7h7"/>`)

	/** IconFlipH 看图预览水平翻转线性图标。 */
	IconFlipH = parseLineIcon(`<path d="M12 4v16"/><path d="M9 7L4 12l5 5V7z"/><path d="M15 7l5 5-5 5V7z"/>`)

	/** IconFlipV 看图预览垂直翻转线性图标。 */
	IconFlipV = parseLineIcon(`<path d="M4 12h16"/><path d="M7 9l5-5 5 5H7z"/><path d="M7 15l5 5 5-5H7z"/>`)

	/** IconChevronLeft 向左切换相邻图片线性图标。 */
	IconChevronLeft = parseLineIcon(`<path d="M15 5l-7 7 7 7"/>`)

	/** IconChevronRight 向右切换相邻图片线性图标。 */
	IconChevronRight = parseLineIcon(`<path d="M9 5l7 7-7 7"/>`)

	/** IconCollage 多选图片一键拼图线性图标（现代三格布局）。 */
	IconCollage = parseLineIcon(`<rect x="4" y="4" width="16" height="16" rx="2.5"/><path d="M11 4v16"/><path d="M11 12h9"/>`)

	/** IconPause 暂停滚动长截图与暂停队列线性图标。 */
	IconPause = parseLineIcon(`<path d="M8.5 5.5v13"/><path d="M15.5 5.5v13"/>`)

	/** IconPlay 继续滚动长截图与恢复队列线性图标。 */
	IconPlay = parseLineIcon(`<path d="M7.5 5.5l11 6.5-11 6.5v-13z"/>`)

	/** IconTrash 24 小时回收站与删除线性图标。 */
	IconTrash = parseLineIcon(`<path d="M4 7h16"/><path d="M9 7V4.5A1.5 1.5 0 0 1 10.5 3h3A1.5 1.5 0 0 1 15 4.5V7"/><path d="M6.5 7l1 12.5A2 2 0 0 0 9.5 21h5a2 2 0 0 0 2-1.5L17.5 7"/><path d="M10 11v6"/><path d="M14 11v6"/>`)

	/** IconRestore 从 24 小时回收站恢复记录线性图标。 */
	IconRestore = parseLineIcon(`<path d="M4 12a8 8 0 1 0 2.3-5.6"/><path d="M4 4v5h5"/><path d="M12 8v4l2.8 1.8"/>`)

	/** IconQueue 顺序粘贴队列线性图标（有序条列与队首指示）。 */
	IconQueue = parseLineIcon(`<path d="M9 6h11"/><path d="M9 12h11"/><path d="M9 18h11"/><path d="M4 6h1.5"/><path d="M4 12h1.5"/><path d="M4 18h1.5"/>`)

	/** IconDragHandle 队列列表拖拽排序双列圆点把手线性图标。 */
	IconDragHandle = parseLineIcon(`<circle cx="9" cy="6.5" r="1"/><circle cx="15" cy="6.5" r="1"/><circle cx="9" cy="12" r="1"/><circle cx="15" cy="12" r="1"/><circle cx="9" cy="17.5" r="1"/><circle cx="15" cy="17.5" r="1"/>`)

	/** IconMerge 多项顺序队列合并粘贴线性图标。 */
	IconMerge = parseLineIcon(`<path d="M6 5v4a4 4 0 0 0 4 4h4"/><path d="M18 5v4a4 4 0 0 1-4 4"/><path d="M12 13v6"/><path d="M9 16l3 3 3-3"/>`)

	/** IconSparkles 零宽字符一键清洗与智能变换线性图标。 */
	IconSparkles = parseLineIcon(`<path d="M12 3l1.6 4.4L18 9l-4.4 1.6L12 15l-1.6-4.4L6 9l4.4-1.6L12 3z"/><path d="M18.5 15l.8 2.2 2.2.8-2.2.8-.8 2.2-.8-2.2-2.2-.8 2.2-.8.8-2.2z"/>`)

	/** IconRegex 文本工坊正则表达式查找替换线性图标。 */
	IconRegex = parseLineIcon(`<path d="M15 4v10"/><path d="M10.7 6.5l8.6 5"/><path d="M19.3 6.5l-8.6 5"/><circle cx="6.5" cy="17.5" r="2"/>`)

	/** IconSplit 文本工坊按分隔符拆分入队线性图标。 */
	IconSplit = parseLineIcon(`<path d="M12 19v-6"/><path d="M12 13l-6-6"/><path d="M12 13l6-6"/><path d="M6 11V7h4"/><path d="M14 7h4v4"/>`)

	/** IconWand 文本工坊一键加工魔棒线性图标。 */
	IconWand = parseLineIcon(`<path d="M4 20L15 9"/><path d="M12.5 6.5l5 5"/><path d="M15 3v3"/><path d="M21 9h-3"/><path d="M18.5 4.5l-1.5 1.5"/>`)

	/** IconChevronDown 展开队列胶囊向下尖角线性图标。 */
	IconChevronDown = parseLineIcon(`<path d="M6 9l6 6 6-6"/>`)

	/** IconChevronUp 收起队列胶囊向上尖角线性图标。 */
	IconChevronUp = parseLineIcon(`<path d="M6 15l6-6 6 6"/>`)

	/** IconLock 加密私密分组锁定状态线性图标。 */
	IconLock = parseLineIcon(`<rect x="5" y="11" width="14" height="9" rx="2"/><path d="M8 11V8a4 4 0 0 1 8 0v3"/>`)

	/** IconUnlock 加密私密分组已解锁状态线性图标。 */
	IconUnlock = parseLineIcon(`<rect x="5" y="11" width="14" height="9" rx="2"/><path d="M8 11V8a4 4 0 0 1 7.6-1.7"/>`)

	/** IconKey 恢复密钥与口令管理线性图标。 */
	IconKey = parseLineIcon(`<circle cx="8" cy="12" r="4"/><path d="M12 12h9"/><path d="M18 12v3"/><path d="M21 12v2.5"/>`)

	/** IconShield 会议录屏保护与隐私防护线性图标。 */
	IconShield = parseLineIcon(`<path d="M12 3l7.5 3.2V11c0 4.8-3.2 8.7-7.5 10.2C7.7 19.7 4.5 15.8 4.5 11V6.2L12 3z"/><path d="M9.5 12l1.8 1.8 3.5-3.8"/>`)

	/** IconDownload 离线增强 OCR 模型手动下载线性图标。 */
	IconDownload = parseLineIcon(`<path d="M12 4v11"/><path d="M7.5 11L12 15.5 16.5 11"/><path d="M5 19h14"/>`)

	/** IconCpu 本地 ONNX 推理引擎线性图标。 */
	IconCpu = parseLineIcon(`<rect x="7" y="7" width="10" height="10" rx="2"/><path d="M9.5 4v3M14.5 4v3M9.5 17v3M14.5 17v3M4 9.5h3M4 14.5h3M17 9.5h3M17 14.5h3"/>`)

	/** IconPlus 新增规则条件与名单项线性图标。 */
	IconPlus = parseLineIcon(`<path d="M12 5v14"/><path d="M5 12h14"/>`)

	/** IconCheck 复选框勾选线性图标。 */
	IconCheck = parseLineIcon(`<path d="M5 12.5l4.5 4.5L19 7.5"/>`)

	/** IconCheckCircle 校验通过与就绪状态线性图标。 */
	IconCheckCircle = parseLineIcon(`<circle cx="12" cy="12" r="8.5"/><path d="M8.5 12.2l2.3 2.3 4.8-5"/>`)

	/** IconAlertTriangle 校验失败、风险警示与回退提醒线性图标。 */
	IconAlertTriangle = parseLineIcon(`<path d="M12 4l9 15.5H3L12 4z"/><path d="M12 10v4"/><path d="M12 16.8v.2"/>`)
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
