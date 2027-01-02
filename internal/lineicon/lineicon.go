/**
 * @file internal/lineicon/lineicon.go
 * @description 单色细线图标的统一画法，以及主面板与桌面贴图共用的图标。各处只提供几何元素，线宽与端点样式在此统一。
 */
package lineicon

import "github.com/egoist/mygo/ui"

/**
 * New 以统一线宽解析一组 SVG 几何元素。图标应存为包级变量，避免视图渲染期间重复解析。
 * @param body 24×24 画布内的几何元素。
 */
func New(body string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` + body + `</svg>`))
}

var (
	/** Close 关闭。 */
	Close = New(`<path d="M6 6l12 12"/><path d="M18 6L6 18"/>`)
	/** Copy 复制。 */
	Copy = New(`<rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"/>`)
	/** OCR 文字识别与划词。 */
	OCR = New(`<path d="M4 8V6a2 2 0 0 1 2-2h2"/><path d="M16 4h2a2 2 0 0 1 2 2v2"/><path d="M20 16v2a2 2 0 0 1-2 2h-2"/><path d="M8 20H6a2 2 0 0 1-2-2v-2"/><path d="M8 10h8"/><path d="M8 14h5"/>`)
	/** Brush 画笔与编辑。 */
	Brush = New(`<path d="M4 20l4.5-1.2L19 8.3a1.8 1.8 0 0 0 0-2.6l-.7-.7a1.8 1.8 0 0 0-2.6 0L5.2 15.5 4 20z"/>`)
	/** Pointer 鼠标穿透。 */
	Pointer = New(`<path d="M5 4l5.6 15.5 2.6-6.3 6.3-2.6L5 4z"/>`)
)
