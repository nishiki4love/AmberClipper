/**
 * @file internal/pin/service.go
 * @description 桌面悬浮贴图引擎核心管理器，完整实现 domain.PinService 接口，
 * 支持多实例贴图生命周期、实时图像热更新、等比缩放、8 向边角热区缩放、不透明度调节、鼠标穿透与跨空间控制。
 */
package pin

import (
	"bytes"
	"context"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/theme"
)

// 编译期接口一致性校验，确保 *Manager 完整实现 domain.PinService。
var _ domain.PinService = (*Manager)(nil)

/**
 * Options 定义创建贴图引擎 Manager 时的全部依赖注入与回调钩子。
 */
type Options struct {
	/** OnEdit 在用户点击贴图悬浮微条「编辑」按钮时触发，用于载入矢量标注画布并在保存后调用 UpdatePinImage。 */
	OnEdit func(info domain.PinWindowInfo, pngData []byte)
	/** OnCopy 在用户点击贴图悬浮微条「复制」按钮时触发。 */
	OnCopy func(info domain.PinWindowInfo, pngData []byte)
	/** OnClosed 在贴图窗口关闭并移除多实例表后触发。 */
	OnClosed func(info domain.PinWindowInfo)
	/** ThemeProvider 返回当前语义主题 Token；留空时默认使用 WarmJadeAmber。 */
	ThemeProvider func() theme.Theme
	/** WindowFactory 隔离底层 *mygo.Window 创建过程；生产环境留空默认创建无边框置顶 Panel 窗口。 */
	WindowFactory WindowFactory
	/** SpacesConfigurator 可选跨全屏空间配置回调，用于解耦 macOS 原生 maccapture 模块。 */
	SpacesConfigurator SpacesConfigurator
	/** DefaultAcrossSpaces 指定新建贴图默认是否跨全屏桌面空间显示；为 nil 时默认开启（true）。 */
	DefaultAcrossSpaces *bool
	/** ZoomHintDuration 指定左上角缩放百分比提示自动隐藏的等待时长；小于等于 0 时使用 900ms。 */
	ZoomHintDuration time.Duration
	/** Now 返回当前时钟，供测试注入确定性时间；留空默认使用 time.Now。 */
	Now func() time.Time
}

/**
 * pinInstance 保存单个活跃贴图窗口的运行时状态、图像快照与资源清理句柄。
 */
type pinInstance struct {
	info         domain.PinWindowInfo
	title        string
	contentText  string
	sourceApp    string
	pngData      []byte
	baseWidth    float64
	baseHeight   float64
	scale        float64
	acrossSpaces bool

	win            NativeWindow
	viewState      *PinViewState
	cleanups       []func()
	hintGen        uint64
	hintTimer      *time.Timer
	applyingBounds atomic.Int32
}

/**
 * Manager 管理全部活跃的桌面悬浮贴图窗口，实现并发安全的多实例增删改查与原生窗口联动。
 * 所有原生窗口调用与外部用户回调均严格在释放内部互斥锁后执行，避免同步事件回调重入引发死锁。
 */
type Manager struct {
	mu                 sync.Mutex
	opts               Options
	factory            WindowFactory
	spacesConfigurator SpacesConfigurator
	acrossSpaces       bool
	zoomHintDuration   time.Duration
	now                func() time.Time

	seq   atomic.Uint64
	pins  map[string]*pinInstance
	order []string
}

/**
 * NewManager 构造桌面悬浮贴图管理器实例。
 * @param opts 管理器依赖配置与事件钩子。
 * @returns 初始化完成的 *Manager 实例。
 */
func NewManager(opts Options) *Manager {
	factory := opts.WindowFactory
	if factory == nil {
		factory = defaultWindowFactory
	}
	acrossSpaces := true
	if opts.DefaultAcrossSpaces != nil {
		acrossSpaces = *opts.DefaultAcrossSpaces
	}
	hintDuration := opts.ZoomHintDuration
	if hintDuration <= 0 {
		hintDuration = DefaultZoomHintDuration
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	return &Manager{
		opts:               opts,
		factory:            factory,
		spacesConfigurator: opts.SpacesConfigurator,
		acrossSpaces:       acrossSpaces,
		zoomHintDuration:   hintDuration,
		now:                nowFn,
		pins:               make(map[string]*pinInstance),
	}
}

/**
 * PinImage 将原始 PNG 或受支持的位图字节数据贴到桌面生成无边框置顶悬浮窗。
 * 校验图像合法性后解码为 *ui.Bitmap，并依据 opts 配置初始边界、透明度、鼠标穿透与跨空间属性。
 * @param ctx 上下文，支持取消检查。
 * @param pngData 原始图像字节流（PNG/JPEG/GIF）。
 * @param opts 贴图窗口初始化选项。
 * @returns 创建成功后的贴图窗口状态快照，或参数/解码错误。
 */
func (m *Manager) PinImage(ctx context.Context, pngData []byte, opts domain.PinWindowOptions) (domain.PinWindowInfo, error) {
	if err := checkContext(ctx); err != nil {
		return domain.PinWindowInfo{}, err
	}
	return m.createImagePin(0, "", "", pngData, opts)
}

/**
 * PinClipItem 将统一资料库中的剪贴板条目贴到桌面。
 * 图片条目优先读取 MediaOriginalPath 磁盘原图并关联 ClipItemID；
 * 文本、代码、色值、链接与模板等非图片条目则以简洁无边框毛玻璃便利贴形式呈现。
 * @param ctx 上下文，支持取消检查。
 * @param item 待贴图的剪贴板记录。
 * @param opts 贴图窗口初始化选项。
 * @returns 创建成功后的贴图窗口状态快照，或加载/参数错误。
 */
func (m *Manager) PinClipItem(ctx context.Context, item domain.ClipItem, opts domain.PinWindowOptions) (domain.PinWindowInfo, error) {
	if err := checkContext(ctx); err != nil {
		return domain.PinWindowInfo{}, err
	}

	title := strings.TrimSpace(opts.Title)
	if title == "" {
		title = strings.TrimSpace(item.Title)
	}
	sourceApp := strings.TrimSpace(item.SourceApp)
	if sourceApp == "" && item.SourceType == domain.SourceTypeLocalScreenshot {
		sourceApp = item.SourceType.Label()
	}

	// 图片条目或显式带有原图路径的条目优先读取磁盘原图并构建图片贴图。
	if item.ContentType == domain.ContentTypeImage || strings.TrimSpace(item.MediaOriginalPath) != "" {
		imgPath := strings.TrimSpace(item.MediaOriginalPath)
		if imgPath == "" {
			imgPath = strings.TrimSpace(item.MediaThumbPath)
		}
		if imgPath == "" {
			return domain.PinWindowInfo{}, fmt.Errorf("pin: image clip item %d missing media path: %w", item.ID, domain.ErrInvalidArgument)
		}
		raw, err := os.ReadFile(imgPath)
		if err != nil {
			return domain.PinWindowInfo{}, fmt.Errorf("pin: read clip image %q: %w", imgPath, err)
		}
		if title == "" {
			title = "图片贴图"
		}
		opts.Title = title
		return m.createImagePin(item.ID, title, sourceApp, raw, opts)
	}

	// 文本、代码、色值、链接与模板等非图片条目构建无边框便利贴卡片。
	contentType := item.ContentType
	if !contentType.Valid() {
		contentType = domain.ContentTypeText
	}
	contentText := item.ContentText
	if strings.TrimSpace(contentText) == "" && title == "" {
		return domain.PinWindowInfo{}, fmt.Errorf("pin: clip item %d has empty content: %w", item.ID, domain.ErrInvalidArgument)
	}
	if title == "" {
		title = firstLineTitle(contentText, contentType.Label())
	}
	opts.Title = title

	baseW, baseH := defaultCardBaseSize(contentType)
	return m.createCardPin(item.ID, contentType, title, contentText, sourceApp, baseW, baseH, opts)
}

/**
 * UpdatePinImage 在二次矢量标注保存后实时刷新指定贴图窗口的图像数据。
 * 解码并验证新图像合法性，保留贴图当前缩放比例与左上角位置，通过 Window.Update 切回 UI 主线程更新位图与尺寸。
 * @param ctx 上下文，支持取消检查。
 * @param pinID 目标贴图标识。
 * @param pngData 新的 PNG 或受支持图像字节流。
 * @returns 贴图不存在或图像字节非法时返回错误。
 */
func (m *Manager) UpdatePinImage(ctx context.Context, pinID string, pngData []byte) error {
	if err := checkContext(ctx); err != nil {
		return err
	}
	decoded, copiedBytes, err := decodePinImage(pngData)
	if err != nil {
		return err
	}

	b := decoded.Bounds()
	newBaseW := float64(b.Dx())
	newBaseH := float64(b.Dy())
	bmp := ui.NewBitmap(decoded)

	m.mu.Lock()
	inst, ok := m.pins[pinID]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("pin: %q: %w", pinID, domain.ErrNotFound)
	}
	inst.pngData = copiedBytes
	inst.baseWidth = newBaseW
	inst.baseHeight = newBaseH
	inst.info.ContentType = domain.ContentTypeImage
	inst.info.Bounds.Width = newBaseW * inst.scale
	inst.info.Bounds.Height = newBaseH * inst.scale
	newBounds := inst.info.Bounds
	win := inst.win
	vs := inst.viewState
	m.mu.Unlock()

	applyBoundsWithoutLoop(inst, win, newBounds)
	if win != nil {
		win.Update(func() {
			vs.ContentType.Set(domain.ContentTypeImage)
			vs.Bitmap.Set(bmp)
		})
	}
	return nil
}

/**
 * SetClickThrough 切换指定贴图窗口的鼠标穿透对照模式，并同步更新原生窗口事件忽略属性与视图状态。
 * @param ctx 上下文，支持取消检查。
 * @param pinID 目标贴图标识。
 * @param enabled true 开启鼠标穿透，false 恢复正常鼠标交互。
 * @returns 贴图不存在时返回 domain.ErrNotFound。
 */
func (m *Manager) SetClickThrough(ctx context.Context, pinID string, enabled bool) error {
	if err := checkContext(ctx); err != nil {
		return err
	}

	m.mu.Lock()
	inst, ok := m.pins[pinID]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("pin: %q: %w", pinID, domain.ErrNotFound)
	}
	inst.info.ClickThrough = enabled
	win := inst.win
	vs := inst.viewState
	m.mu.Unlock()

	if win != nil {
		win.SetIgnoreMouseEvents(enabled)
		win.Update(func() {
			vs.ClickThrough.Set(enabled)
		})
	}
	return nil
}

/**
 * SetOpacity 调节指定贴图窗口的不透明度，自动钳制在 [0.10, 1.00] 区间并同步原生窗口。
 * @param ctx 上下文，支持取消检查。
 * @param pinID 目标贴图标识。
 * @param opacity 目标不透明度。
 * @returns 贴图不存在时返回 domain.ErrNotFound。
 */
func (m *Manager) SetOpacity(ctx context.Context, pinID string, opacity float64) error {
	if err := checkContext(ctx); err != nil {
		return err
	}
	_, err := m.setOpacityInternal(pinID, opacity)
	return err
}

/**
 * ClosePin 销毁指定贴图原生窗口、停止未到期的缩放提示定时器并从多实例表中移除。
 * @param ctx 上下文，支持取消检查。
 * @param pinID 目标贴图标识。
 * @returns 贴图不存在时返回 domain.ErrNotFound。
 */
func (m *Manager) ClosePin(ctx context.Context, pinID string) error {
	if err := checkContext(ctx); err != nil {
		return err
	}

	inst, ok := m.detachPin(pinID)
	if !ok {
		return fmt.Errorf("pin: %q: %w", pinID, domain.ErrNotFound)
	}
	m.destroyDetachedPin(inst, true)
	return nil
}

/**
 * ListPins 按创建顺序返回当前全部活跃桌面贴图的状态快照切片。
 * @returns 稳定有序的 PinWindowInfo 切片。
 */
func (m *Manager) ListPins() []domain.PinWindowInfo {
	m.mu.Lock()
	defer m.mu.Unlock()

	out := make([]domain.PinWindowInfo, 0, len(m.order))
	for _, id := range m.order {
		if inst, ok := m.pins[id]; ok {
			out = append(out, inst.info)
		}
	}
	return out
}

/**
 * SetScale 将指定贴图窗口按原始基准尺寸等比缩放至目标倍率（严格限制在 20% 至 400%），
 * 同步更新窗口宽高并在左上角短暂展示缩放百分比提示，约 900ms 后切回 UI 主线程自动隐藏。
 * @param pinID 目标贴图标识。
 * @param scale 目标缩放倍率。
 * @returns 实际生效的钳制后缩放倍率及可能错误。
 */
func (m *Manager) SetScale(pinID string, scale float64) (float64, error) {
	clamped := ClampScale(scale)

	m.mu.Lock()
	inst, ok := m.pins[pinID]
	if !ok {
		m.mu.Unlock()
		return 0, fmt.Errorf("pin: %q: %w", pinID, domain.ErrNotFound)
	}
	inst.scale = clamped
	inst.info.Bounds.Width = inst.baseWidth * clamped
	inst.info.Bounds.Height = inst.baseHeight * clamped
	newBounds := inst.info.Bounds
	win := inst.win
	vs := inst.viewState
	hintText := FormatScalePercent(clamped)
	inst.hintGen++
	gen := inst.hintGen
	if inst.hintTimer != nil {
		inst.hintTimer.Stop()
		inst.hintTimer = nil
	}
	m.mu.Unlock()

	applyBoundsWithoutLoop(inst, win, newBounds)
	if win != nil {
		win.Update(func() {
			vs.Scale.Set(clamped)
			vs.ZoomHint.Set(hintText)
		})
	}
	m.armZoomHintTimer(pinID, gen)
	return clamped, nil
}

/**
 * ZoomByWheel 响应普通鼠标滚轮事件对贴图进行连续等比缩放（单步约 10%，范围 20% 至 400%）。
 * @param pinID 目标贴图标识。
 * @param deltaY 滚轮垂直滚动增量（正值放大，负值缩小）。
 * @returns 更新后的实际缩放倍率及可能错误。
 */
func (m *Manager) ZoomByWheel(pinID string, deltaY float32) (float64, error) {
	m.mu.Lock()
	inst, ok := m.pins[pinID]
	if !ok {
		m.mu.Unlock()
		return 0, fmt.Errorf("pin: %q: %w", pinID, domain.ErrNotFound)
	}
	curScale := inst.scale
	m.mu.Unlock()

	dir := wheelDirection(deltaY)
	if dir == 0 {
		return curScale, nil
	}
	nextScale := math.Round((curScale+float64(dir)*ZoomWheelStep)*100) / 100
	return m.SetScale(pinID, nextScale)
}

/**
 * AdjustOpacityByWheel 响应按住 Option（⌥）键配合滚轮的微调手势（单步 0.05，范围 0.10 至 1.00）。
 * @param pinID 目标贴图标识。
 * @param deltaY 滚轮垂直滚动增量（正值提高不透明度，负值降低不透明度）。
 * @returns 实际生效的不透明度值及可能错误。
 */
func (m *Manager) AdjustOpacityByWheel(pinID string, deltaY float32) (float64, error) {
	m.mu.Lock()
	inst, ok := m.pins[pinID]
	if !ok {
		m.mu.Unlock()
		return 0, fmt.Errorf("pin: %q: %w", pinID, domain.ErrNotFound)
	}
	curOpacity := inst.info.Opacity
	m.mu.Unlock()

	dir := wheelDirection(deltaY)
	if dir == 0 {
		return curOpacity, nil
	}
	nextOpacity := math.Round((curOpacity+float64(dir)*OpacityWheelStep)*100) / 100
	return m.setOpacityInternal(pinID, nextOpacity)
}

/**
 * UpdateBoundsFromResize 响应四边与四角共 8 个隐藏热区的拖拽缩放，严格维持原始宽高比与 20%~400% 倍率边界。
 * @param pinID 目标贴图标识。
 * @param handle 当前命中的 8 向缩放热区。
 * @param dx 水平方向拖拽位移（DIPs）。
 * @param dy 垂直方向拖拽位移（DIPs）。
 * @returns 计算并下发后的新窗口边界矩形及可能错误。
 */
func (m *Manager) UpdateBoundsFromResize(pinID string, handle ResizeHandle, dx, dy float64) (domain.Rect, error) {
	if !handle.Valid() {
		return domain.Rect{}, fmt.Errorf("pin: invalid resize handle %q: %w", handle, domain.ErrInvalidArgument)
	}

	m.mu.Lock()
	inst, ok := m.pins[pinID]
	if !ok {
		m.mu.Unlock()
		return domain.Rect{}, fmt.Errorf("pin: %q: %w", pinID, domain.ErrNotFound)
	}
	newBounds, newScale := ComputeProportionalResize(inst.info.Bounds, inst.baseWidth, inst.baseHeight, handle, dx, dy)
	inst.info.Bounds = newBounds
	inst.scale = newScale
	win := inst.win
	vs := inst.viewState
	hintText := FormatScalePercent(newScale)
	inst.hintGen++
	gen := inst.hintGen
	if inst.hintTimer != nil {
		inst.hintTimer.Stop()
		inst.hintTimer = nil
	}
	m.mu.Unlock()

	applyBoundsWithoutLoop(inst, win, newBounds)
	if win != nil {
		win.Update(func() {
			vs.Scale.Set(newScale)
			vs.ZoomHint.Set(hintText)
		})
	}
	m.armZoomHintTimer(pinID, gen)
	return newBounds, nil
}

/**
 * SetAcrossSpaces 更新全部活跃贴图以及后续新建贴图的跨全屏桌面空间配置。
 * 优先调用外部注入的 SpacesConfigurator（解耦原生 maccapture 模块），并同步调用原生窗口跨空间接口。
 * @param across true 表示跨所有全屏桌面空间展示，false 仅限当前桌面空间。
 */
func (m *Manager) SetAcrossSpaces(across bool) {
	m.mu.Lock()
	m.acrossSpaces = across
	targets := make([]*pinInstance, 0, len(m.order))
	for _, id := range m.order {
		if inst, ok := m.pins[id]; ok {
			inst.acrossSpaces = across
			targets = append(targets, inst)
		}
	}
	configurator := m.spacesConfigurator
	m.mu.Unlock()

	for _, inst := range targets {
		applyAcrossSpaces(inst.win, across, configurator)
	}
}

/**
 * CloseAll 批量销毁全部活跃贴图窗口并释放定时器与回调监听，供应用退出或一键清空贴图时调用。
 */
func (m *Manager) CloseAll() {
	m.mu.Lock()
	detached := make([]*pinInstance, 0, len(m.order))
	for _, id := range m.order {
		if inst, ok := m.pins[id]; ok {
			stopHintTimerLocked(inst)
			detached = append(detached, inst)
		}
	}
	m.pins = make(map[string]*pinInstance)
	m.order = nil
	m.mu.Unlock()

	for _, inst := range detached {
		m.destroyDetachedPin(inst, true)
	}
}

/**
 * PinPNGData 返回指定活跃贴图当前持有的图像字节副本，供外部导出或测试验证。
 * @param pinID 目标贴图标识。
 * @returns 图像字节副本以及贴图是否存在。
 */
func (m *Manager) PinPNGData(pinID string) ([]byte, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	inst, ok := m.pins[pinID]
	if !ok {
		return nil, false
	}
	return slices.Clone(inst.pngData), true
}

/**
 * ScaleOf 返回指定活跃贴图当前的等比缩放倍率，便于外部状态同步与单元测试断言。
 * @param pinID 目标贴图标识。
 * @returns 当前缩放倍率以及贴图是否存在。
 */
func (m *Manager) ScaleOf(pinID string) (float64, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	inst, ok := m.pins[pinID]
	if !ok {
		return 0, false
	}
	return inst.scale, true
}

/**
 * RefreshTheme 将最新主题 Token 推送至所有活跃贴图窗口的 UI 线程，实现四套主题热切换。
 * @param t 新生效的语义主题。
 */
func (m *Manager) RefreshTheme(t theme.Theme) {
	m.mu.Lock()
	targets := make([]*pinInstance, 0, len(m.order))
	for _, id := range m.order {
		if inst, ok := m.pins[id]; ok {
			targets = append(targets, inst)
		}
	}
	m.mu.Unlock()

	for _, inst := range targets {
		if inst.win != nil {
			vs := inst.viewState
			inst.win.Update(func() {
				vs.Theme.Set(t)
			})
		}
	}
}

// ---------- 内部创建与生命周期辅助方法 ----------

/**
 * createImagePin 解码图片并创建图片类桌面贴图窗口。
 */
func (m *Manager) createImagePin(clipItemID int64, title, sourceApp string, pngData []byte, opts domain.PinWindowOptions) (domain.PinWindowInfo, error) {
	decoded, copiedBytes, err := decodePinImage(pngData)
	if err != nil {
		return domain.PinWindowInfo{}, err
	}

	b := decoded.Bounds()
	baseW := float64(b.Dx())
	baseH := float64(b.Dy())
	bmp := ui.NewBitmap(decoded)

	if strings.TrimSpace(title) == "" {
		title = strings.TrimSpace(opts.Title)
	}
	if title == "" {
		title = "贴图"
	}

	return m.spawnPin(pinSpawnSpec{
		clipItemID:  clipItemID,
		contentType: domain.ContentTypeImage,
		title:       title,
		sourceApp:   sourceApp,
		pngData:     copiedBytes,
		bitmap:      bmp,
		baseWidth:   baseW,
		baseHeight:  baseH,
		opts:        opts,
	})
}

/**
 * createCardPin 创建文本、代码、色值、链接等非图片便利贴窗口。
 */
func (m *Manager) createCardPin(clipItemID int64, contentType domain.ContentType, title, contentText, sourceApp string, baseW, baseH float64, opts domain.PinWindowOptions) (domain.PinWindowInfo, error) {
	return m.spawnPin(pinSpawnSpec{
		clipItemID:  clipItemID,
		contentType: contentType,
		title:       title,
		contentText: contentText,
		sourceApp:   sourceApp,
		baseWidth:   baseW,
		baseHeight:  baseH,
		opts:        opts,
	})
}

type pinSpawnSpec struct {
	clipItemID  int64
	contentType domain.ContentType
	title       string
	contentText string
	sourceApp   string
	pngData     []byte
	bitmap      ui.ImageSource
	baseWidth   float64
	baseHeight  float64
	opts        domain.PinWindowOptions
}

/**
 * spawnPin 统一完成贴图标识分配、初始尺寸与透明度归一化、原生窗口创建、事件挂载与实例表注册。
 */
func (m *Manager) spawnPin(spec pinSpawnSpec) (domain.PinWindowInfo, error) {
	pinID := fmt.Sprintf("pin-%d", m.seq.Add(1))

	opacity := DefaultOpacity
	if spec.opts.Opacity != 0 {
		opacity = ClampOpacity(spec.opts.Opacity)
	}

	bounds, scale := resolveInitialBounds(spec.baseWidth, spec.baseHeight, spec.opts.InitialBounds)

	m.mu.Lock()
	across := m.acrossSpaces
	if spec.opts.ShowAcrossSpaces {
		across = true
	}
	factory := m.factory
	configurator := m.spacesConfigurator
	createdAt := m.now()
	hintDuration := m.zoomHintDuration
	m.mu.Unlock()

	curTheme := m.resolveTheme()
	viewState := NewPinViewState(PinViewInit{
		PinID:        pinID,
		ContentType:  spec.contentType,
		Title:        spec.title,
		ContentText:  spec.contentText,
		SourceApp:    spec.sourceApp,
		Bitmap:       spec.bitmap,
		Scale:        scale,
		Opacity:      opacity,
		ClickThrough: spec.opts.EnableClickThrough,
		Theme:        curTheme,
	})

	viewActions := PinViewActions{
		ZoomHintDuration: hintDuration,
		OnEdit: func() {
			m.triggerEdit(pinID)
		},
		OnCopy: func() {
			m.triggerCopy(pinID)
		},
		OnClose: func() {
			_ = m.ClosePin(context.Background(), pinID)
		},
		OnWheelZoom: func(deltaY float32) (float64, bool) {
			next, err := m.ZoomByWheel(pinID, deltaY)
			if err != nil {
				return 0, false
			}
			return next, true
		},
		OnWheelOpacity: func(deltaY float32) (float64, bool) {
			next, err := m.AdjustOpacityByWheel(pinID, deltaY)
			if err != nil {
				return 0, false
			}
			return next, true
		},
		OnResizeDrag: func(handle ResizeHandle, dx, dy float64) {
			_, _ = m.UpdateBoundsFromResize(pinID, handle, dx, dy)
		},
	}

	winOpts := buildPinWindowOptions(spec.title, bounds, opacity, spec.opts.EnableClickThrough, ui.View(PinView(viewState, viewActions)))
	win := factory(winOpts)

	inst := &pinInstance{
		info: domain.PinWindowInfo{
			PinID:        pinID,
			ClipItemID:   spec.clipItemID,
			ContentType:  spec.contentType,
			Bounds:       bounds,
			Opacity:      opacity,
			ClickThrough: spec.opts.EnableClickThrough,
			CreatedAt:    createdAt,
		},
		title:        spec.title,
		contentText:  spec.contentText,
		sourceApp:    spec.sourceApp,
		pngData:      spec.pngData,
		baseWidth:    spec.baseWidth,
		baseHeight:   spec.baseHeight,
		scale:        scale,
		acrossSpaces: across,
		win:          win,
		viewState:    viewState,
	}

	// 先注册到实例表，再绑定原生回调与显示窗口，确保回调触发时能查到实例。
	m.mu.Lock()
	m.pins[pinID] = inst
	m.order = append(m.order, pinID)
	m.mu.Unlock()

	var cleanups []func()
	if win != nil {
		if off := win.OnMove(func() {
			m.handleNativeMove(pinID)
		}); off != nil {
			cleanups = append(cleanups, off)
		}
		if off := win.OnClose(func(quitting bool) bool {
			m.handleNativeClose(pinID)
			return false
		}); off != nil {
			cleanups = append(cleanups, off)
		}
	}

	if len(cleanups) > 0 {
		m.mu.Lock()
		if cur, exists := m.pins[pinID]; exists && cur == inst {
			cur.cleanups = append(cur.cleanups, cleanups...)
		} else {
			m.mu.Unlock()
			for _, off := range cleanups {
				off()
			}
			return inst.info, nil
		}
		m.mu.Unlock()
	}

	if win != nil {
		if spec.opts.EnableClickThrough {
			win.SetIgnoreMouseEvents(true)
		}
		win.SetOpacity(opacity)
		applyAcrossSpaces(win, across, configurator)
		win.Show()
	}

	m.mu.Lock()
	snapshot := inst.info
	m.mu.Unlock()
	return snapshot, nil
}

/**
 * setOpacityInternal 更新并下发不透明度，返回钳制后的实际值。
 */
func (m *Manager) setOpacityInternal(pinID string, opacity float64) (float64, error) {
	clamped := ClampOpacity(opacity)

	m.mu.Lock()
	inst, ok := m.pins[pinID]
	if !ok {
		m.mu.Unlock()
		return 0, fmt.Errorf("pin: %q: %w", pinID, domain.ErrNotFound)
	}
	inst.info.Opacity = clamped
	win := inst.win
	vs := inst.viewState
	m.mu.Unlock()

	if win != nil {
		win.SetOpacity(clamped)
		win.Update(func() {
			vs.Opacity.Set(clamped)
		})
	}
	return clamped, nil
}

/**
 * armZoomHintTimer 在缩放提示已提交至 UI 线程后启动自动隐藏计时器。
 * 仅当贴图仍活跃且代际号仍等于 gen 时才挂载新定时器，防止关闭后或更新被覆盖后误清零。
 * 到期回调严格通过 Window.Update 切回 UI 主线程清空 ZoomHint，绝不在后台协程直接写 ui.Signal。
 */
func (m *Manager) armZoomHintTimer(pinID string, gen uint64) {
	m.mu.Lock()
	inst, ok := m.pins[pinID]
	if !ok || inst.hintGen != gen {
		m.mu.Unlock()
		return
	}
	if inst.hintTimer != nil {
		inst.hintTimer.Stop()
	}
	inst.hintTimer = time.AfterFunc(m.zoomHintDuration, func() {
		m.clearZoomHintIfCurrent(pinID, gen)
	})
	m.mu.Unlock()
}

/**
 * clearZoomHintIfCurrent 校验提示代际未过期后，通过 Window.Update 在 UI 主线程清空缩放提示。
 */
func (m *Manager) clearZoomHintIfCurrent(pinID string, gen uint64) {
	m.mu.Lock()
	inst, ok := m.pins[pinID]
	if !ok || inst.hintGen != gen {
		m.mu.Unlock()
		return
	}
	inst.hintTimer = nil
	win := inst.win
	vs := inst.viewState
	m.mu.Unlock()

	if win != nil {
		win.Update(func() {
			vs.ZoomHint.Set("")
		})
	}
}

/**
 * handleNativeMove 在用户拖动窗口移动后同步原生位置坐标至内存快照，避免后续缩放时回跳。
 */
func (m *Manager) handleNativeMove(pinID string) {
	m.mu.Lock()
	inst, ok := m.pins[pinID]
	if !ok || inst.applyingBounds.Load() > 0 {
		m.mu.Unlock()
		return
	}
	win := inst.win
	m.mu.Unlock()

	if win == nil {
		return
	}
	latest := win.Bounds()

	m.mu.Lock()
	if cur, exists := m.pins[pinID]; exists && cur == inst && cur.applyingBounds.Load() == 0 {
		cur.info.Bounds.X = latest.X
		cur.info.Bounds.Y = latest.Y
	}
	m.mu.Unlock()
}

/**
 * handleNativeClose 处理系统侧触发的窗口关闭，幂等清理实例表并回调 OnClosed。
 */
func (m *Manager) handleNativeClose(pinID string) {
	inst, ok := m.detachPin(pinID)
	if !ok {
		return
	}
	m.destroyDetachedPin(inst, false)
}

/**
 * detachPin 从多实例表中原子摘除指定贴图并停止其后台定时器。
 */
func (m *Manager) detachPin(pinID string) (*pinInstance, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	inst, ok := m.pins[pinID]
	if !ok {
		return nil, false
	}
	stopHintTimerLocked(inst)
	delete(m.pins, pinID)
	m.order = slices.DeleteFunc(m.order, func(id string) bool { return id == pinID })
	return inst, true
}

/**
 * destroyDetachedPin 在无锁环境下解绑事件、销毁原生窗口并触发 OnClosed 回调。
 */
func (m *Manager) destroyDetachedPin(inst *pinInstance, destroyWindow bool) {
	for _, off := range inst.cleanups {
		if off != nil {
			off()
		}
	}
	inst.cleanups = nil

	if destroyWindow && inst.win != nil {
		inst.win.Destroy()
	}
	if m.opts.OnClosed != nil {
		m.opts.OnClosed(inst.info)
	}
}

/**
 * triggerEdit 在锁外触发 OnEdit 回调，传递不可变信息快照与图像字节副本。
 */
func (m *Manager) triggerEdit(pinID string) {
	if m.opts.OnEdit == nil {
		return
	}
	m.mu.Lock()
	inst, ok := m.pins[pinID]
	if !ok {
		m.mu.Unlock()
		return
	}
	info := inst.info
	pngCopy := slices.Clone(inst.pngData)
	m.mu.Unlock()

	m.opts.OnEdit(info, pngCopy)
}

/**
 * triggerCopy 在锁外触发 OnCopy 回调，传递不可变信息快照与图像或文本字节副本。
 */
func (m *Manager) triggerCopy(pinID string) {
	if m.opts.OnCopy == nil {
		return
	}
	m.mu.Lock()
	inst, ok := m.pins[pinID]
	if !ok {
		m.mu.Unlock()
		return
	}
	info := inst.info
	payload := slices.Clone(inst.pngData)
	if len(payload) == 0 && inst.contentText != "" {
		payload = []byte(inst.contentText)
	}
	m.mu.Unlock()

	m.opts.OnCopy(info, payload)
}

/**
 * resolveTheme 从 ThemeProvider 读取当前主题，未注入时回退至默认浅色主题暖玉琥珀。
 */
func (m *Manager) resolveTheme() theme.Theme {
	if m.opts.ThemeProvider != nil {
		return m.opts.ThemeProvider()
	}
	return theme.WarmJadeAmber
}

/**
 * buildPinWindowOptions 构造符合 DESIGN.md 6.1 节规范的无边框置顶贴图窗口参数。
 */
func buildPinWindowOptions(title string, bounds domain.Rect, opacity float64, clickThrough bool, content mygo.Content) mygo.WindowOptions {
	opts := mygo.WindowOptions{
		Title:             title,
		Width:             max(int(math.Round(bounds.Width)), 1),
		Height:            max(int(math.Round(bounds.Height)), 1),
		Hidden:            true,
		Frameless:         true,
		Transparent:       true,
		AlwaysOnTop:       true,
		CornerRadius:      DefaultCornerRadius,
		Opacity:           opacity,
		IgnoreMouseEvents: clickThrough,
		Panel:             true,
		SkipTaskbar:       true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		DisableShadow:     false,
		Content:           content,
	}
	if bounds.X != 0 || bounds.Y != 0 {
		opts.Position = &mygo.Point{
			X: int(math.Round(bounds.X)),
			Y: int(math.Round(bounds.Y)),
		}
	}
	return opts
}

/**
 * applyBoundsWithoutLoop 在无锁状态下向原生窗口下发边界，并通过原子计数器屏蔽同步 OnMove 回环。
 */
func applyBoundsWithoutLoop(inst *pinInstance, win NativeWindow, r domain.Rect) {
	if win == nil {
		return
	}
	inst.applyingBounds.Add(1)
	defer inst.applyingBounds.Add(-1)
	win.SetBounds(r)
}

/**
 * applyAcrossSpaces 对单个原生窗口应用跨全屏空间配置。
 */
func applyAcrossSpaces(win NativeWindow, across bool, configurator SpacesConfigurator) {
	if win == nil {
		return
	}
	if configurator != nil {
		_ = configurator(win.Raw(), across)
	}
	win.SetVisibleOnAllWorkspaces(across)
}

/**
 * stopHintTimerLocked 停止并清理缩放提示计时器（调用方须持有 m.mu）。
 */
func stopHintTimerLocked(inst *pinInstance) {
	inst.hintGen++
	if inst.hintTimer != nil {
		inst.hintTimer.Stop()
		inst.hintTimer = nil
	}
}

/**
 * decodePinImage 验证并解码 PNG/JPEG/GIF 字节流，确保返回合法非零尺寸图像与独立字节副本。
 */
func decodePinImage(raw []byte) (image.Image, []byte, error) {
	if len(raw) == 0 {
		return nil, nil, fmt.Errorf("pin: empty image data: %w", domain.ErrInvalidArgument)
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, nil, fmt.Errorf("pin: decode image failed (%w): %w", err, domain.ErrInvalidArgument)
	}
	b := img.Bounds()
	if b.Dx() <= 0 || b.Dy() <= 0 {
		return nil, nil, fmt.Errorf("pin: invalid image dimensions %dx%d: %w", b.Dx(), b.Dy(), domain.ErrInvalidArgument)
	}
	return img, slices.Clone(raw), nil
}

/**
 * resolveInitialBounds 计算贴图初始窗口矩形与缩放倍率，尊重用户传入的位置或目标尺寸。
 */
func resolveInitialBounds(baseW, baseH float64, initial *domain.Rect) (domain.Rect, float64) {
	if initial == nil {
		return domain.Rect{
			X:      0,
			Y:      0,
			Width:  baseW,
			Height: baseH,
		}, DefaultScale
	}
	scale := DefaultScale
	if initial.Width > 0 && baseW > 0 {
		scale = ClampScale(initial.Width / baseW)
	} else if initial.Height > 0 && baseH > 0 {
		scale = ClampScale(initial.Height / baseH)
	}
	return domain.Rect{
		X:      initial.X,
		Y:      initial.Y,
		Width:  baseW * scale,
		Height: baseH * scale,
	}, scale
}

/**
 * defaultCardBaseSize 为非图片便利贴卡片返回符合可读性与桌面呼吸感的默认基准尺寸。
 */
func defaultCardBaseSize(t domain.ContentType) (float64, float64) {
	if t == domain.ContentTypeColor {
		return DefaultColorPinWidth, DefaultColorPinHeight
	}
	return DefaultTextPinWidth, DefaultTextPinHeight
}

/**
 * firstLineTitle 从文本正文提取首个非空行作为便利贴兜底标题。
 */
func firstLineTitle(text, fallback string) string {
	for _, line := range strings.Split(text, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			runes := []rune(trimmed)
			if len(runes) > 36 {
				return string(runes[:36]) + "…"
			}
			return trimmed
		}
	}
	return fallback
}

/**
 * checkContext 统一检查调用上下文是否已取消或超时。
 */
func checkContext(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}
