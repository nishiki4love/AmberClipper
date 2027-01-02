/**
 * @file internal/app/window_adapter.go
 * @description MyGo 原生窗口与系统对话框适配器、主题外观同步与通用几何/图标辅助函数。
 */
package app

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/internal/window"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * currentTheme 以线程安全方式解析当前生效的语义主题（融合系统深浅色与面板不透明度设置）。
 * @returns 当前生效的 theme.Theme 实例。
 */
func (a *amberApp) currentTheme() theme.Theme {
	cfg := a.settingsSvc.Current()
	return a.settingsSvc.ResolveTheme(a.systemDark.Load()).ApplyPanelOpacity(cfg.PanelOpacity)
}

/**
 * syncWindowVibrancies 根据当前解析主题的深浅色状态同步刷新主面板、偏好设置窗、OCR 浮窗与二次标注窗的原生毛玻璃材质。
 * @param systemDark 当前系统是否处于深色外观。
 */
func (a *amberApp) syncWindowVibrancies(systemDark bool) {
	a.mu.Lock()
	panel := a.panelCtrl
	prefs := a.prefsWin
	ocrWin := a.ocrWin
	editorWin := a.editorWin
	viewerWin := a.viewerWin
	workshopWin := a.workshopWin
	a.mu.Unlock()

	vib := vibrancyForTheme(a.settingsSvc.ResolveTheme(systemDark).Dark)
	if panel != nil {
		panel.SetVibrancy(vib)
	}
	if prefs != nil {
		prefs.SetVibrancy(vib)
	}
	if ocrWin != nil {
		ocrWin.SetVibrancy(vib)
	}
	if editorWin != nil {
		editorWin.SetVibrancy(vib)
	}
	if viewerWin != nil {
		viewerWin.SetVibrancy(vib)
	}
	if workshopWin != nil {
		workshopWin.SetVibrancy(vib)
	}
	if a.queueCapsuleCtrl != nil {
		a.queueCapsuleCtrl.SetVibrancy(vib)
	}
	a.cursorList.SetVibrancy(vib)
}

/**
 * resolveOverlayWindowFactory 返回用于遮罩、倒计时、OCR 与二次标注窗的窗口工厂（优先使用 OverlayWindowFactory）。
 * @returns 可选的 window.WindowFactory。
 */
func (a *amberApp) resolveOverlayWindowFactory() window.WindowFactory {
	if a.opts.OverlayWindowFactory != nil {
		return a.opts.OverlayWindowFactory
	}
	if a.opts.WindowFactory != nil {
		return a.opts.WindowFactory
	}
	return nil
}

/**
 * createFloatingWindow 使用注入工厂或默认 mygo.NewWindow 创建无边框毛玻璃二级浮窗。
 * 内容保护统一取创建当时的生效值，会议期间才首次打开的窗口同样受保护。
 * @param opts MyGo 窗口选项。
 * @returns 统一的 window.NativeWindow 接口句柄。
 */
func (a *amberApp) createFloatingWindow(opts mygo.WindowOptions) window.NativeWindow {
	opts.ContentProtection = a.effectiveSafeBlur()
	if factory := a.resolveOverlayWindowFactory(); factory != nil {
		return factory(opts)
	}
	return &mygoFloatingWindow{w: mygo.NewWindow(opts)}
}

/**
 * defaultOpenDirDialog 调用 macOS 原生目录选择面板以设置默认截图保存路径。
 * @returns 用户选择的目录绝对路径；取消时返回空字符串与 nil。
 */
func (a *amberApp) defaultOpenDirDialog() (string, error) {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title:             locales.DialogCaptureFolderTitle(),
		DefaultPath:       a.settingsSvc.Current().EffectiveScreenshotSaveDir(),
		ButtonLabel:       locales.CommonChooseFolder(),
		Directory:         true,
		CreateDirectories: true,
	})
	if err != nil {
		return "", err
	}
	if len(paths) == 0 {
		return "", nil
	}
	return strings.TrimSpace(paths[0]), nil
}

/**
 * defaultSaveDialog 调用 macOS 原生保存对话框为手动保存截图选择目标文件路径。
 * @param _ 上下文对象。
 * @param defaultDir 默认目录路径。
 * @param defaultFilename 默认建议文件名。
 * @param format 目标保存图像格式（.png 或 .jpg）。
 * @returns 用户确认的保存路径；取消时返回空字符串与 nil。
 */
func defaultSaveDialog(_ context.Context, defaultDir, defaultFilename string, format domain.ImageFormat) (string, error) {
	ext := "png"
	filterName := locales.DialogPNGImage()
	if format == domain.ImageFormatJPG {
		ext = "jpg"
		filterName = locales.DialogJPEGImage()
	}
	defaultPath := defaultFilename
	if strings.TrimSpace(defaultDir) != "" {
		defaultPath = filepath.Join(defaultDir, defaultFilename)
	}
	chosen, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
		Title:             locales.DialogSaveCaptureTitle(),
		DefaultPath:       defaultPath,
		ButtonLabel:       locales.CommonSave(),
		CreateDirectories: true,
		Filters: []mygo.FileFilter{
			{Name: filterName, Extensions: []string{ext}},
		},
	})
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(chosen), nil
}

/**
 * decodeImageToNRGBA 将 PNG/JPEG/GIF 字节流解码并规范化为标准非预乘 *image.NRGBA 图像。
 * @param data 原始图像字节流。
 * @returns 解码后的 *image.NRGBA 图像与可能的错误。
 */
func decodeImageToNRGBA(data []byte) (*image.NRGBA, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("%w: image data is empty", domain.ErrInvalidArgument)
	}
	decoded, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("amberclipper: 解码图片失败: %w: %w", errImageUnreadable, err)
	}
	b := decoded.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), decoded, b.Min, draw.Src)
	return dst, nil
}

/**
 * clampInt 将整数安全钳位到闭区间 [lo, hi]。
 */
func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

/**
 * firstLineSummary 提取多行文本的首行精简摘要作为卡片标题。
 */
func firstLineSummary(raw, fallback string) string {
	for _, line := range strings.Split(raw, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			runes := []rune(trimmed)
			if len(runes) > 48 {
				return string(runes[:48]) + "…"
			}
			return trimmed
		}
	}
	return fallback
}

/**
 * vibrancyForTheme 根据当前主题深浅色调选择对应的 macOS NSVisualEffectView 毛玻璃材质。
 * @param dark 为 true 时采用深色沉静 HUD 材质，浅色时采用高通透 Popover 材质。
 * @returns 对应的 mygo.Vibrancy 枚举。
 */
func vibrancyForTheme(dark bool) mygo.Vibrancy {
	if dark {
		return mygo.VibrancyHUD
	}
	return mygo.VibrancyPopover
}

/**
 * geometryToDockSnapshot 将领域层持久化的 WindowGeometry 转换为窗口控制器可用的 DockSnapshot。
 * @param cfg 应用偏好设置。
 * @returns 可选的 DockSnapshot 指针。
 */
func geometryToDockSnapshot(cfg domain.AppSettings) *window.DockSnapshot {
	edge := window.DockEdge(cfg.DockEdge)
	if !edge.Valid() {
		edge = window.DockCenter
	}
	g := cfg.WindowGeometry
	var displayID int64
	if strings.TrimSpace(g.DisplayID) != "" {
		if parsed, err := strconv.ParseInt(strings.TrimSpace(g.DisplayID), 10, 64); err == nil {
			displayID = parsed
		}
	}
	return &window.DockSnapshot{
		Edge:      edge,
		DisplayID: displayID,
		Bounds: window.Rect{
			X:      int(g.X),
			Y:      int(g.Y),
			Width:  int(g.Width),
			Height: int(g.Height),
		},
		FloatingWidth:    int(g.Width),
		FloatingHeight:   int(g.Height),
		SideWidth:        int(g.DrawerWidth),
		HorizontalHeight: int(g.GalleryHeight),
		LayoutMode:       window.LayoutModeForEdge(edge),
	}
}

/**
 * dockSnapshotToGeometry 将窗口控制器的 DockSnapshot 转换为可持久化的 domain.WindowGeometry。
 * @param snap 窗口停靠状态快照。
 * @returns 领域层窗口几何结构体。
 */
func dockSnapshotToGeometry(snap window.DockSnapshot) domain.WindowGeometry {
	displayID := ""
	if snap.DisplayID != 0 {
		displayID = strconv.FormatInt(snap.DisplayID, 10)
	}
	return domain.WindowGeometry{
		DockEdge:      domain.DockEdge(snap.Edge),
		X:             float64(snap.Bounds.X),
		Y:             float64(snap.Bounds.Y),
		Width:         float64(snap.FloatingWidth),
		Height:        float64(snap.FloatingHeight),
		DrawerWidth:   float64(snap.SideWidth),
		GalleryHeight: float64(snap.HorizontalHeight),
		DisplayID:     displayID,
	}
}

/**
 * snapPreviewMessage 生成拖动至四边 24px 吸附热区时在主面板顶部展示的提示文案。
 */
func snapPreviewMessage(edge window.DockEdge) string {
	switch edge {
	case window.DockLeft:
		return locales.AppSnapLeft()
	case window.DockRight:
		return locales.AppSnapRight()
	case window.DockTop:
		return locales.AppSnapTop()
	case window.DockBottom:
		return locales.AppSnapBottom()
	default:
		return ""
	}
}

/**
 * firstLinePath 提取多行文件路径正文中的第一条非空路径。
 */
func firstLinePath(raw string) string {
	for _, line := range strings.Split(raw, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return strings.TrimSpace(raw)
}

/**
 * buildTrayIconPNG 在内存中生成 32x32 Retina 单色模板图标 PNG（极简琥珀几何剪贴板轮廓），
 * 供 macOS 菜单栏自动按系统深浅色反色渲染，零外部静态资源依赖。
 * @returns 编码后的 PNG 字节流。
 */
func buildTrayIconPNG() []byte {
	const size = 32
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	ink := color.NRGBA{R: 0, G: 0, B: 0, A: 255}

	fillRect := func(x0, y0, x1, y1 int) {
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				if x >= 0 && x < size && y >= 0 && y < size {
					img.SetNRGBA(x, y, ink)
				}
			}
		}
	}

	fillRect(11, 4, 21, 7)
	fillRect(7, 7, 25, 9)
	fillRect(7, 26, 25, 28)
	fillRect(6, 8, 8, 27)
	fillRect(24, 8, 26, 27)
	fillRect(11, 14, 21, 16)
	fillRect(11, 19, 18, 21)

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil
	}
	return buf.Bytes()
}

/**
 * mygoFloatingWindow 将真实 *mygo.Window 适配为 window.NativeWindow，
 * 供 OCR 浮窗与历史图片二次标注浮窗在生产环境中复用统一窗口生命周期控制。
 */
type mygoFloatingWindow struct {
	w *mygo.Window
}

func (a *mygoFloatingWindow) Show() { a.w.Show() }

func (a *mygoFloatingWindow) ShowInactive() { a.w.ShowInactive() }

func (a *mygoFloatingWindow) Hide() { a.w.Hide() }

func (a *mygoFloatingWindow) Focus() { a.w.Focus() }

func (a *mygoFloatingWindow) IsVisible() bool {
	return a.w.IsVisible()
}

func (a *mygoFloatingWindow) Bounds() window.Rect {
	b := a.w.Bounds()
	return window.Rect{X: b.X, Y: b.Y, Width: b.Width, Height: b.Height}
}

func (a *mygoFloatingWindow) SetBounds(r window.Rect) {
	a.w.SetBounds(mygo.Rectangle{X: r.X, Y: r.Y, Width: r.Width, Height: r.Height})
}

func (a *mygoFloatingWindow) SetMinimumSize(w, h int) { a.w.SetMinimumSize(w, h) }

func (a *mygoFloatingWindow) SetMaximumSize(w, h int) { a.w.SetMaximumSize(w, h) }

func (a *mygoFloatingWindow) SetOpacity(v float64) { a.w.SetOpacity(v) }

func (a *mygoFloatingWindow) SetContentProtection(v bool) { a.w.SetContentProtection(v) }

func (a *mygoFloatingWindow) SetAlwaysOnTop(v bool) { a.w.SetAlwaysOnTop(v) }

func (a *mygoFloatingWindow) SetVibrancy(v mygo.Vibrancy) {
	a.w.SetVibrancy(v)
}

func (a *mygoFloatingWindow) SetInputRegion(rects []mygo.Rectangle) {
	a.w.SetInputRegion(rects)
}

func (a *mygoFloatingWindow) OnMove(fn func()) func() { return a.w.OnMove(fn) }

func (a *mygoFloatingWindow) OnResize(fn func()) func() { return a.w.OnResize(fn) }

func (a *mygoFloatingWindow) OnBlur(fn func()) func() { return a.w.OnBlur(fn) }

func (a *mygoFloatingWindow) Update(fn func()) { a.w.Update(fn) }

func (a *mygoFloatingWindow) SetTitle(title string) { a.w.SetTitle(title) }

func (a *mygoFloatingWindow) Destroy() { a.w.Destroy() }

func (a *mygoFloatingWindow) OnClose(fn func(bool) bool) func() {
	return a.w.OnClose(func(e *mygo.CloseEvent) {
		if fn != nil && fn(e.Quitting) {
			e.PreventDefault()
		}
	})
}
