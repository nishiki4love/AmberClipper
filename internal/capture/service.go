package capture

import (
	"context"
	"errors"
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/settings"
	"github.com/nishiki4love/AmberClipper/modules/macbridge"
	"github.com/nishiki4love/AmberClipper/modules/maccapture"
)

const (
	/** DefaultSourceApp 为本机截图与取色入库记录的固定来源应用名称。 */
	DefaultSourceApp = "AmberClipper"
	/** DefaultSourceBundleID 为本机截图与取色入库记录的固定 Bundle 标识符。 */
	DefaultSourceBundleID = "com.amberclipper.app"
)

var (
	/** ErrScrollCaptureNotEnabled 表示滚动长截图属于 P1 阶段功能，当前版本暂未启用。 */
	ErrScrollCaptureNotEnabled = errors.New("capture: 滚动长截图属于 P1 阶段功能，当前版本暂未启用")
	/** ErrSaveCanceled 表示用户在系统保存对话框中取消了手动保存。 */
	ErrSaveCanceled = errors.New("capture: user canceled save dialog")
)

/**
 * SaveDialogFunc 为手动保存路径选择对话框的注入点（对应 ManualSaveAskEachTime）。
 * 返回空路径且 err 为 nil 时视为用户主动取消保存。
 */
type SaveDialogFunc func(ctx context.Context, defaultDir, defaultFilename string, format domain.ImageFormat) (string, error)

/**
 * RegionInteractionFunc 为区域截图交互叠加层的注入点，负责驱动 Session 完成框选与标注并返回合成结果。
 */
type RegionInteractionFunc func(ctx context.Context, session *Session, req domain.CaptureRequest) (*image.NRGBA, domain.Rect, error)

/**
 * CommitSaveOptions 控制 CommitToClipboard 的自动落盘行为覆盖参数。
 */
type CommitSaveOptions struct {
	/** AutoSave 为非 nil 时显式覆盖全局 AutoSaveScreenshot 设置。 */
	AutoSave *bool
	/** Format 指定自动保存图像格式（.png 或 .jpg）；为空时跟随设置默认 PNG。 */
	Format domain.ImageFormat
	/** AutoSaveDirectory 指定自动保存目录；为空时采用 settings.EffectiveScreenshotSaveDir()。 */
	AutoSaveDirectory string
}

/**
 * CommitResult 封装截图提交至剪贴板、统一资料库及可选自动落盘后的完整结果。
 */
type CommitResult struct {
	/** Item 为写入统一本地资料库后的剪贴板记录。 */
	Item domain.ClipItem
	/** Deduped 指示本次 UpsertByHash 是否命中了内容去重。 */
	Deduped bool
	/** ImagePNG 为写入系统剪贴板的 PNG 字节流。 */
	ImagePNG []byte
	/** Width 为输出图像物理像素宽度。 */
	Width int
	/** Height 为输出图像物理像素高度。 */
	Height int
	/** SavedPath 为开启自动保存时的本地落盘文件路径。 */
	SavedPath string
	/** CapturedAt 为提交完成的时间戳。 */
	CapturedAt time.Time
}

/**
 * ServiceOptions 配置截图领域服务所需的原生能力、剪贴板防回环、仓储与生命周期回调。
 */
type ServiceOptions struct {
	/** Capturer 为 macOS 原生屏幕捕获器接口（测试时可注入 FakeCapturer）。 */
	Capturer maccapture.Capturer
	/** Bridge 为 macOS 原生系统桥接（用于 WriteImagePNG 与 WriteText）。 */
	Bridge macbridge.Bridge
	/** Repo 为统一本地资料库仓储。 */
	Repo domain.ClipRepository
	/** Settings 为偏好设置服务（读写上次选区、自动保存、保存目录与格式等）。 */
	Settings *settings.Service
	/** SelfWrite 为剪贴板监听引擎的防回环登记器。 */
	SelfWrite clip.SelfWriteRecorder
	/** MediaSaver 为图片落盘与缩略图生成注入回调。 */
	MediaSaver clip.MediaSaver
	/** TextRasterizer 为可选离线文字光栅化器（默认自动桥接 Capturer.RenderTextRGBA）。 */
	TextRasterizer TextRasterizer
	/** SaveDialog 为手动保存（ManualSaveAskEachTime）的系统保存弹窗注入回调。 */
	SaveDialog SaveDialogFunc
	/** InteractSession 为交互式选区与标注流程回调；为空时自动按 OverrideRegion 或全屏出图。 */
	InteractSession RegionInteractionFunc
	/** HideMainPanel 为截图前自动隐藏主面板的可选回调。 */
	HideMainPanel func()
	/** RestoreMainPanel 为截图结束或取消后恢复主面板的可选回调。 */
	RestoreMainPanel func()
	/** OnPermissionDenied 为未授予屏幕录制权限静默拦截时触发的引导回调。 */
	OnPermissionDenied func()
	/** OnCountdownTick 为延时截图倒计时每秒触发的剩余秒数回调。 */
	OnCountdownTick func(remainingSeconds int)
	/** OnRepeatFallback 为重复上次选区因显示器断开或越界回退区域截图时的提示回调。 */
	OnRepeatFallback func(reason string)
	/** Clock 为可注入时钟函数，默认使用 time.Now。 */
	Clock func() time.Time
	/** TickInterval 为延时倒计时单步间隔，默认 1 秒（单元测试可注入短周期加速验证）。 */
	TickInterval time.Duration
}

/**
 * Service 实现 domain.CaptureService 与 ColorCommitter 契约，
 * 编排权限静默前置检测、多屏并发冻结、延时倒计时、重复选区容错、离线合成与统一入史。
 */
type Service struct {
	capturer           maccapture.Capturer
	bridge             macbridge.Bridge
	repo               domain.ClipRepository
	settings           *settings.Service
	selfWrite          clip.SelfWriteRecorder
	mediaSaver         clip.MediaSaver
	rasterizer         TextRasterizer
	saveDialog         SaveDialogFunc
	interactSession    RegionInteractionFunc
	hideMainPanel      func()
	restoreMainPanel   func()
	onPermissionDenied func()
	onCountdownTick    func(int)
	onRepeatFallback   func(string)
	clock              func() time.Time
	tickInterval       time.Duration

	mu                sync.RWMutex
	lastRegion        *domain.LastCaptureRegion
	colorPinboardID   int64
	colorPinboardInit bool
}

/** 编译期断言 Service 完整实现 domain.CaptureService 与 ColorCommitter 接口。 */
var (
	_ domain.CaptureService = (*Service)(nil)
	_ ColorCommitter        = (*Service)(nil)
)

/**
 * NewService 创建并初始化屏幕捕获与标注编排领域服务实例。
 * @param opts 服务依赖与回调配置。
 * @returns 初始化完成的 Service 指针。
 */
func NewService(opts ServiceOptions) *Service {
	clock := opts.Clock
	if clock == nil {
		clock = time.Now
	}
	tick := opts.TickInterval
	if tick <= 0 {
		tick = time.Second
	}
	rasterizer := opts.TextRasterizer
	if rasterizer == nil && opts.Capturer != nil {
		rasterizer = NewCapturerTextRasterizer(opts.Capturer)
	}
	return &Service{
		capturer:           opts.Capturer,
		bridge:             opts.Bridge,
		repo:               opts.Repo,
		settings:           opts.Settings,
		selfWrite:          opts.SelfWrite,
		mediaSaver:         opts.MediaSaver,
		rasterizer:         rasterizer,
		saveDialog:         opts.SaveDialog,
		interactSession:    opts.InteractSession,
		hideMainPanel:      opts.HideMainPanel,
		restoreMainPanel:   opts.RestoreMainPanel,
		onPermissionDenied: opts.OnPermissionDenied,
		onCountdownTick:    opts.OnCountdownTick,
		onRepeatFallback:   opts.OnRepeatFallback,
		clock:              clock,
		tickInterval:       tick,
	}
}

/**
 * PrepareSession 完成区域截图准备并等待冻结帧就绪，适用于不需要先行弹出遮罩的流程。
 * @param ctx 支持取消与超时的上下文。
 * @param req 捕获请求选项。
 * @returns 已冻结画面的交互式 Session 指针及可能的错误。
 */
func (s *Service) PrepareSession(ctx context.Context, req domain.CaptureRequest) (*Session, error) {
	sess, freeze, err := s.BeginSession(ctx, req)
	if err != nil {
		return nil, err
	}
	if err := freeze(); err != nil {
		return nil, err
	}
	return sess, nil
}

/**
 * BeginSession 立即返回可供遮罩绑定的会话，并把耗时的抓帧交给返回的 freeze 函数：
 * 1. 静默检测屏幕录制权限（未授权直接回调引导并返回 ErrPermissionDenied，绝不抓帧）；
 * 2. 按偏好设置自动隐藏主面板；
 * 3. 查询光标所在活跃显示器；
 * 4. freeze 并发抓取冻结帧与可见窗口 Z-Order 并补齐到会话。
 * 系统截屏服务空闲后首次响应可达数百毫秒，拆开后遮罩弹出不再受其影响。
 * @param ctx 支持取消与超时的上下文。
 * @param req 捕获请求选项。
 * @returns 等待画面的会话、可在后台协程调用一次的抓帧函数，以及可能的错误。
 */
func (s *Service) BeginSession(ctx context.Context, req domain.CaptureRequest) (*Session, func() error, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if err := s.ensureScreenRecordingPermission(); err != nil {
		return nil, nil, err
	}

	if s.shouldHideMainPanel(req) && s.hideMainPanel != nil {
		s.hideMainPanel()
	}

	displays, err := s.capturer.ListDisplays()
	if err != nil {
		return nil, nil, err
	}
	if len(displays) == 0 {
		return nil, nil, maccapture.ErrDisplayNotFound
	}

	targetDisplay, err := s.resolveTargetDisplay(displays, req.PreferredDisplay)
	if err != nil {
		return nil, nil, err
	}
	sess := newPendingSession(targetDisplay, s)
	return sess, func() error { return s.freezeSession(ctx, sess, targetDisplay) }, nil
}

/** freezeSession 并发抓取冻结帧与窗口列表，并补齐到会话。 */
func (s *Service) freezeSession(ctx context.Context, sess *Session, targetDisplay maccapture.DisplayInfo) error {
	var (
		windows []maccapture.WindowInfo
		wg      sync.WaitGroup
	)
	wg.Go(func() {
		// 窗口枚举失败时降级为空列表，不阻塞用户手动自由框选。
		if list, listErr := s.capturer.ListVisibleWindows(targetDisplay.DisplayID); listErr == nil {
			windows = list
		}
	})
	captured, err := maccapture.CaptureFrame(ctx, s.capturer, targetDisplay.DisplayID)
	wg.Wait()
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	frame, err := DecodeCapturedFrame(captured)
	if err != nil {
		return err
	}
	if captured.Display.DisplayID == "" {
		captured.Display = targetDisplay
	}
	return sess.attachFrame(captured.Display, frame, windows)
}

/**
 * CaptureRegion 启动多屏区域与窗口吸附截图流程，并将最终合成结果写入剪贴板、历史记录与可选本地目录。
 * @param ctx 上下文对象。
 * @param req 捕获请求选项（可传入 OverrideRegion 跳过交互直接裁切）。
 * @returns 截图结果与可能的错误。
 */
func (s *Service) CaptureRegion(ctx context.Context, req domain.CaptureRequest) (domain.CaptureResult, error) {
	session, err := s.PrepareSession(ctx, req)
	if err != nil {
		return domain.CaptureResult{}, err
	}
	hidPanel := s.shouldHideMainPanel(req) && s.hideMainPanel != nil
	defer func() {
		session.Close()
		if hidPanel && s.restoreMainPanel != nil {
			s.restoreMainPanel()
		}
	}()

	display := session.Display()
	var (
		finalImg    *image.NRGBA
		finalRegion domain.Rect
	)

	switch {
	case req.OverrideRegion != nil:
		finalRegion = session.SetSelection(*req.OverrideRegion)
		if finalRegion.Width <= 0 || finalRegion.Height <= 0 {
			return domain.CaptureResult{}, fmt.Errorf("%w: override region outside display bounds", domain.ErrInvalidArgument)
		}
		finalImg, err = session.CompositeSelection(s.rasterizer)
		if err != nil {
			return domain.CaptureResult{}, err
		}
	case s.interactSession != nil:
		finalImg, finalRegion, err = s.interactSession(ctx, session, req)
		if err != nil {
			return domain.CaptureResult{}, err
		}
		if finalRegion.Width <= 0 || finalRegion.Height <= 0 {
			if sel, ok := session.Selection(); ok {
				finalRegion = sel
			}
		}
		if finalImg == nil {
			if finalRegion.Width > 0 && finalRegion.Height > 0 {
				session.SetSelection(finalRegion)
			}
			finalImg, err = session.CompositeSelection(s.rasterizer)
			if err != nil {
				return domain.CaptureResult{}, err
			}
		}
	default:
		finalRegion = ScreenRectToDomainRect(display.LogicalBounds)
		session.SetSelection(finalRegion)
		finalImg, err = session.CompositeSelection(s.rasterizer)
		if err != nil {
			return domain.CaptureResult{}, err
		}
	}

	committed, err := s.CommitToClipboard(ctx, finalImg, finalRegion, display.DisplayID, CommitSaveOptions{
		AutoSaveDirectory: req.AutoSaveDirectory,
	})
	if err != nil {
		return domain.CaptureResult{}, err
	}

	return domain.CaptureResult{
		ImagePNG:   committed.ImagePNG,
		Width:      committed.Width,
		Height:     committed.Height,
		Region:     finalRegion,
		DisplayID:  display.DisplayID,
		SavedPath:  committed.SavedPath,
		CapturedAt: committed.CapturedAt,
	}, nil
}

/**
 * CaptureDelayed 按指定延时倒计时（如 3 秒或 5 秒）后进入区域截图；
 * 每秒触发 OnCountdownTick(remaining)，支持 ctx 中途取消立即中止且不触发抓帧。
 * @param ctx 支持取消的上下文。
 * @param delay 倒计时总时长（<= 0 时自动回退 req.Delay 或按 req.Mode 推导）。
 * @param req 捕获请求参数。
 * @returns 截图结果与可能的错误。
 */
func (s *Service) CaptureDelayed(ctx context.Context, delay time.Duration, req domain.CaptureRequest) (domain.CaptureResult, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return domain.CaptureResult{}, err
		}
	}
	if err := s.ensureScreenRecordingPermission(); err != nil {
		return domain.CaptureResult{}, err
	}

	effectiveDelay := delay
	if effectiveDelay <= 0 {
		switch {
		case req.Delay > 0:
			effectiveDelay = req.Delay
		case req.Mode == domain.CaptureModeDelay3s:
			effectiveDelay = 3 * time.Second
		case req.Mode == domain.CaptureModeDelay5s:
			effectiveDelay = 5 * time.Second
		}
	}

	if effectiveDelay > 0 {
		totalSeconds := int(math.Ceil(effectiveDelay.Seconds()))
		if totalSeconds <= 0 {
			totalSeconds = 1
		}
		stepDur := s.tickInterval
		if stepDur == time.Second && effectiveDelay < time.Second {
			stepDur = effectiveDelay
		}

		for remaining := totalSeconds; remaining > 0; remaining-- {
			if s.onCountdownTick != nil {
				s.onCountdownTick(remaining)
			}
			timer := time.NewTimer(stepDur)
			select {
			case <-ctx.Done():
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				return domain.CaptureResult{}, ctx.Err()
			case <-timer.C:
			}
		}
		if s.onCountdownTick != nil {
			s.onCountdownTick(0)
		}
	}

	return s.CaptureRegion(ctx, req)
}

/**
 * RepeatLastCapture 复用上一次成功的区域截图坐标直接抓帧裁切并入史。
 * 若尚无记录、目标外接显示器已断开或选区坐标越界，触发 OnRepeatFallback 并平滑回退至 CaptureRegion。
 * @param ctx 上下文对象。
 * @returns 截图结果与可能的错误。
 */
func (s *Service) RepeatLastCapture(ctx context.Context) (domain.CaptureResult, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return domain.CaptureResult{}, err
		}
	}
	if err := s.ensureScreenRecordingPermission(); err != nil {
		return domain.CaptureResult{}, err
	}

	last := s.loadLastCaptureRegion()
	if last == nil || !last.Valid() {
		return s.fallbackRepeatToRegion(ctx, "尚未记录上次截图选区，已切换为普通区域截图")
	}

	displays, err := s.capturer.ListDisplays()
	if err != nil {
		return domain.CaptureResult{}, err
	}
	if len(displays) == 0 {
		return domain.CaptureResult{}, maccapture.ErrDisplayNotFound
	}

	var (
		targetDisplay maccapture.DisplayInfo
		foundDisplay  bool
	)
	if strings.TrimSpace(last.DisplayID) != "" {
		for _, d := range displays {
			if d.DisplayID == last.DisplayID {
				targetDisplay = d
				foundDisplay = true
				break
			}
		}
		if !foundDisplay {
			return s.fallbackRepeatToRegion(ctx, "上次截图所在显示器已断开，已回退为普通区域截图")
		}
	} else {
		for _, d := range displays {
			if RectWithinBounds(last.Region, ScreenRectToDomainRect(d.LogicalBounds)) {
				targetDisplay = d
				foundDisplay = true
				break
			}
		}
		if !foundDisplay {
			return s.fallbackRepeatToRegion(ctx, "上次截图选区超出当前活跃显示器范围，已回退为普通区域截图")
		}
	}

	if !RectWithinBounds(last.Region, ScreenRectToDomainRect(targetDisplay.LogicalBounds)) {
		return s.fallbackRepeatToRegion(ctx, "上次截图选区超出当前显示器边界，已回退为普通区域截图")
	}

	if s.shouldHideMainPanel(domain.CaptureRequest{Mode: domain.CaptureModeRepeatLast}) && s.hideMainPanel != nil {
		s.hideMainPanel()
		if s.restoreMainPanel != nil {
			defer s.restoreMainPanel()
		}
	}

	captured, err := maccapture.CaptureFrame(ctx, s.capturer, targetDisplay.DisplayID)
	if err != nil {
		return domain.CaptureResult{}, err
	}
	frame, err := DecodeCapturedFrame(captured)
	if err != nil {
		return domain.CaptureResult{}, err
	}
	if captured.Display.DisplayID == "" {
		captured.Display = targetDisplay
	}

	cropPx := LogicalRectToPixelCrop(captured.Display, last.Region)
	scaleX, _ := DisplayScale(captured.Display)
	cropped, err := CompositeImage(frame, cropPx, nil, scaleX, nil)
	if err != nil {
		return domain.CaptureResult{}, err
	}

	committed, err := s.CommitToClipboard(ctx, cropped, last.Region, targetDisplay.DisplayID, CommitSaveOptions{})
	if err != nil {
		return domain.CaptureResult{}, err
	}

	return domain.CaptureResult{
		ImagePNG:   committed.ImagePNG,
		Width:      committed.Width,
		Height:     committed.Height,
		Region:     last.Region,
		DisplayID:  targetDisplay.DisplayID,
		SavedPath:  committed.SavedPath,
		CapturedAt: committed.CapturedAt,
	}, nil
}

/**
 * StartScrollCapture 为 P1 滚动长截图预留入口，在当前版本返回明确未启用提示错误。
 * @param ctx 上下文对象。
 * @param req 捕获请求参数。
 * @returns 恒返回 ErrScrollCaptureNotEnabled。
 */
func (s *Service) StartScrollCapture(ctx context.Context, req domain.CaptureRequest) (domain.CaptureResult, error) {
	return domain.CaptureResult{}, ErrScrollCaptureNotEnabled
}

/**
 * LastRegion 返回最近一次成功区域截图的逻辑选区坐标，尚无记录时返回 false。
 * @returns 上次选区矩形及是否存在记录。
 */
func (s *Service) LastRegion() (domain.Rect, bool) {
	last := s.loadLastCaptureRegion()
	if last == nil || !last.Valid() {
		return domain.Rect{}, false
	}
	return last.Region, true
}

/**
 * CommitToClipboard 执行截图统一输出闭环：
 * 1. 无损编码 PNG 并计算内容哈希；
 * 2. 登记防回环并写入系统剪贴板；
 * 3. 调用 MediaSaver 落盘原图/缩略图并经 repo.UpsertByHash 存入统一资料库（标记本机截图与 AmberClipper 来源）；
 * 4. 若 AutoSaveScreenshot 开启则按目标格式自动落盘到 EffectiveScreenshotSaveDir()；
 * 5. 持久化 LastCaptureRegion 供重复上次选区使用。
 * @param ctx 上下文对象。
 * @param img 最终合成的图像对象。
 * @param region 本次截图对应的逻辑选区（宽高有效时持久化记录）。
 * @param displayID 本次截图所在显示器 ID。
 * @param saveOpt 可选自动保存覆盖参数。
 * @returns 提交结果与可能的错误。
 */
func (s *Service) CommitToClipboard(ctx context.Context, img image.Image, region domain.Rect, displayID string, saveOpt CommitSaveOptions) (CommitResult, error) {
	if img == nil {
		return CommitResult{}, fmt.Errorf("%w: image is nil", domain.ErrInvalidArgument)
	}
	pngBytes, err := EncodeImage(img, domain.ImageFormatPNG)
	if err != nil {
		return CommitResult{}, err
	}

	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	contentHash := clip.ComputeContentHash(domain.ContentTypeImage, "", "", pngBytes, nil)

	// 先按哈希预登记防回环，写入剪贴板后再补登精确 changeCount，消除后台轮询竞态窗口。
	if s.selfWrite != nil {
		s.selfWrite.MarkSelfWrite(0, contentHash)
	}
	if s.bridge != nil {
		if err := s.bridge.WriteImagePNG(pngBytes); err != nil {
			return CommitResult{}, err
		}
		if s.selfWrite != nil {
			s.selfWrite.MarkSelfWrite(s.bridge.PasteboardChangeCount(), contentHash)
		}
	}

	now := s.clock()
	item := domain.ClipItem{
		ContentType:    domain.ContentTypeImage,
		Title:          fmt.Sprintf("截图 %d×%d", w, h),
		ContentHash:    contentHash,
		SourceApp:      DefaultSourceApp,
		SourceBundleID: DefaultSourceBundleID,
		SourceType:     domain.SourceTypeLocalScreenshot,
		ImageWidth:     w,
		ImageHeight:    h,
		ByteSize:       int64(len(pngBytes)),
		CreatedAt:      now,
		LastCopiedAt:   now,
	}

	if s.mediaSaver != nil {
		saved, err := s.mediaSaver(ctx, pngBytes, contentHash)
		if err != nil {
			return CommitResult{}, err
		}
		item.MediaOriginalPath = saved.OriginalPath
		item.MediaThumbPath = saved.ThumbPath
		if saved.Width > 0 {
			item.ImageWidth = saved.Width
		}
		if saved.Height > 0 {
			item.ImageHeight = saved.Height
		}
		if saved.ByteSize > 0 {
			item.ByteSize = saved.ByteSize
		}
	}

	var deduped bool
	if s.repo != nil {
		deduped, err = s.repo.UpsertByHash(ctx, &item)
		if err != nil {
			return CommitResult{}, err
		}
	}

	var savedPath string
	if s.shouldAutoSave(saveOpt) {
		format := s.resolveImageFormat(saveOpt.Format)
		dir := strings.TrimSpace(saveOpt.AutoSaveDirectory)
		if dir == "" {
			dir = s.effectiveSaveDir()
		}
		targetPath := buildUniqueScreenshotPath(dir, format, now)
		savedPath, err = s.writeImageFile(img, format, targetPath)
		if err != nil {
			return CommitResult{}, err
		}
	}

	if region.Width > 0 && region.Height > 0 {
		s.saveLastCaptureRegion(ctx, &domain.LastCaptureRegion{
			DisplayID: strings.TrimSpace(displayID),
			Region:    NormalizeRect(region),
		})
	}

	return CommitResult{
		Item:       item,
		Deduped:    deduped,
		ImagePNG:   pngBytes,
		Width:      w,
		Height:     h,
		SavedPath:  savedPath,
		CapturedAt: now,
	}, nil
}

/**
 * SaveToFile 将截图按指定格式写入本地磁盘：
 * 若 explicitPath 非空则直接写该路径；否则依据 ManualSaveMode 写入固定目录或调用 SaveDialog 询问路径。
 * @param ctx 上下文对象。
 * @param img 待保存图像。
 * @param format 目标图像格式（.png 或 .jpg；为空时沿用设置）。
 * @param explicitPath 可选显式目标文件路径。
 * @returns 实际写入的本地文件路径及可能的错误。
 */
func (s *Service) SaveToFile(ctx context.Context, img image.Image, format domain.ImageFormat, explicitPath string) (string, error) {
	if img == nil {
		return "", fmt.Errorf("%w: image is nil", domain.ErrInvalidArgument)
	}
	target := strings.TrimSpace(explicitPath)
	if format == "" && target != "" {
		switch strings.ToLower(filepath.Ext(target)) {
		case ".jpg", ".jpeg":
			format = domain.ImageFormatJPG
		case ".png":
			format = domain.ImageFormatPNG
		}
	}
	effFormat := s.resolveImageFormat(format)

	if target == "" {
		dir := s.effectiveSaveDir()
		defaultName := buildDefaultScreenshotFilename(effFormat, s.clock())

		manualMode := domain.ManualSaveAskEachTime
		if s.settings != nil {
			manualMode = s.settings.Current().ManualSaveMode
		}
		if manualMode == domain.ManualSaveAskEachTime && s.saveDialog != nil {
			chosen, err := s.saveDialog(ctx, dir, defaultName, effFormat)
			if err != nil {
				return "", err
			}
			chosen = strings.TrimSpace(chosen)
			if chosen == "" {
				return "", ErrSaveCanceled
			}
			target = chosen
		} else {
			target = buildUniqueScreenshotPath(dir, effFormat, s.clock())
		}
	}

	return s.writeImageFile(img, effFormat, target)
}

/**
 * CommitEditedClipItem 处理历史图片二次标注保存，支持「覆盖原卡片」或「另存为新记录」。
 * @param ctx 上下文对象。
 * @param original 被二次编辑的原始剪贴板图片卡片。
 * @param img 二次标注合成后的新图像。
 * @param overwrite 为 true 时保留原 ID、置顶与分组元数据原地覆盖；为 false 时生成全新历史记录。
 * @returns 落库后的最新 ClipItem 与可能的错误。
 */
func (s *Service) CommitEditedClipItem(ctx context.Context, original domain.ClipItem, img image.Image, overwrite bool) (domain.ClipItem, error) {
	if img == nil {
		return domain.ClipItem{}, fmt.Errorf("%w: edited image is nil", domain.ErrInvalidArgument)
	}
	if overwrite && original.ID <= 0 {
		return domain.ClipItem{}, fmt.Errorf("%w: original clip item id is required for overwrite", domain.ErrInvalidArgument)
	}

	pngBytes, err := EncodeImage(img, domain.ImageFormatPNG)
	if err != nil {
		return domain.ClipItem{}, err
	}
	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	contentHash := clip.ComputeContentHash(domain.ContentTypeImage, "", "", pngBytes, nil)
	now := s.clock()

	var savedMedia clip.SavedMedia
	if s.mediaSaver != nil {
		savedMedia, err = s.mediaSaver(ctx, pngBytes, contentHash)
		if err != nil {
			return domain.ClipItem{}, err
		}
	}

	if overwrite {
		updated := original
		updated.ContentType = domain.ContentTypeImage
		updated.ContentHash = contentHash
		updated.ImageWidth = w
		updated.ImageHeight = h
		updated.ByteSize = int64(len(pngBytes))
		updated.LastCopiedAt = now
		if strings.TrimSpace(updated.Title) == "" {
			updated.Title = fmt.Sprintf("截图 %d×%d", w, h)
		}
		if s.mediaSaver != nil {
			updated.MediaOriginalPath = savedMedia.OriginalPath
			updated.MediaThumbPath = savedMedia.ThumbPath
			if savedMedia.Width > 0 {
				updated.ImageWidth = savedMedia.Width
			}
			if savedMedia.Height > 0 {
				updated.ImageHeight = savedMedia.Height
			}
			if savedMedia.ByteSize > 0 {
				updated.ByteSize = savedMedia.ByteSize
			}
		}
		if s.repo != nil {
			if err := s.repo.Update(ctx, &updated); err != nil {
				return domain.ClipItem{}, err
			}
		}
		return updated, nil
	}

	title := fmt.Sprintf("截图 %d×%d", w, h)
	if origTitle := strings.TrimSpace(original.Title); origTitle != "" {
		title = origTitle + "（已标注）"
	}
	newItem := domain.ClipItem{
		ContentType:    domain.ContentTypeImage,
		Title:          title,
		ContentHash:    contentHash,
		SourceApp:      DefaultSourceApp,
		SourceBundleID: DefaultSourceBundleID,
		SourceType:     domain.SourceTypeLocalScreenshot,
		ImageWidth:     w,
		ImageHeight:    h,
		ByteSize:       int64(len(pngBytes)),
		CreatedAt:      now,
		LastCopiedAt:   now,
	}
	if s.mediaSaver != nil {
		newItem.MediaOriginalPath = savedMedia.OriginalPath
		newItem.MediaThumbPath = savedMedia.ThumbPath
		if savedMedia.Width > 0 {
			newItem.ImageWidth = savedMedia.Width
		}
		if savedMedia.Height > 0 {
			newItem.ImageHeight = savedMedia.Height
		}
		if savedMedia.ByteSize > 0 {
			newItem.ByteSize = savedMedia.ByteSize
		}
	}
	if s.repo != nil {
		if _, err := s.repo.UpsertByHash(ctx, &newItem); err != nil {
			return domain.ClipItem{}, err
		}
	}
	return newItem, nil
}

/**
 * CommitPickedColor 将放大镜（按 Q）或画布吸管（按 9）采集的色值写入系统剪贴板（含防回环），
 * 并立即存入统一资料库生成标准 domain.ContentTypeColor 色值卡片。
 * @param ctx 上下文对象。
 * @param colorText 合法的色值文本（支持 HEX、RGB、HSL 或 OKLCH）。
 * @returns 入库后的色值 ClipItem 与可能的错误。
 */
func (s *Service) CommitPickedColor(ctx context.Context, colorText string) (domain.ClipItem, error) {
	parsed, err := clip.ParseColor(colorText)
	if err != nil {
		return domain.ClipItem{}, fmt.Errorf("%w: %v", domain.ErrInvalidArgument, err)
	}

	trimmed := strings.TrimSpace(colorText)
	displayText := trimmed
	switch parsed.SourceFormat {
	case "hex":
		displayText = parsed.Hex()
	case "rgb", "rgba":
		displayText = parsed.RGBString()
	}

	contentHash := clip.ComputeContentHash(domain.ContentTypeColor, displayText, "", nil, nil)
	if s.selfWrite != nil {
		s.selfWrite.MarkSelfWrite(0, contentHash)
	}
	if s.bridge != nil {
		if err := s.bridge.WriteText(displayText, "", false); err != nil {
			return domain.ClipItem{}, err
		}
		if s.selfWrite != nil {
			s.selfWrite.MarkSelfWrite(s.bridge.PasteboardChangeCount(), contentHash)
		}
	}

	now := s.clock()
	item := domain.ClipItem{
		ContentType:    domain.ContentTypeColor,
		Title:          parsed.Hex(),
		ContentText:    displayText,
		ContentHash:    contentHash,
		SourceApp:      DefaultSourceApp,
		SourceBundleID: DefaultSourceBundleID,
		SourceType:     domain.SourceTypeLocalScreenshot,
		ByteSize:       int64(len(displayText)),
		CharCount:      utf8.RuneCountInString(displayText),
		CreatedAt:      now,
		LastCopiedAt:   now,
	}

	if s.repo != nil {
		if boardID, ok := s.resolveColorPinboardID(ctx); ok {
			idCopy := boardID
			item.PinboardID = &idCopy
		}
		if _, err := s.repo.UpsertByHash(ctx, &item); err != nil {
			return domain.ClipItem{}, err
		}
	}

	return item, nil
}

func (s *Service) ensureScreenRecordingPermission() error {
	if s.capturer == nil {
		return fmt.Errorf("%w: capturer is nil", domain.ErrInvalidArgument)
	}
	if !s.capturer.CheckScreenRecordingPermission() {
		if s.onPermissionDenied != nil {
			s.onPermissionDenied()
		}
		return maccapture.ErrPermissionDenied
	}
	return nil
}

func (s *Service) shouldHideMainPanel(req domain.CaptureRequest) bool {
	if req.HideMainPanel {
		return true
	}
	if s.settings != nil {
		return s.settings.Current().HidePanelOnCapture
	}
	return true
}

func (s *Service) resolveTargetDisplay(displays []maccapture.DisplayInfo, preferredID string) (maccapture.DisplayInfo, error) {
	if id := strings.TrimSpace(preferredID); id != "" {
		for _, d := range displays {
			if d.DisplayID == id {
				return d, nil
			}
		}
		return maccapture.DisplayInfo{}, maccapture.ErrDisplayNotFound
	}

	if cursor, err := s.capturer.CursorLocation(); err == nil {
		if cid := strings.TrimSpace(cursor.DisplayID); cid != "" {
			for _, d := range displays {
				if d.DisplayID == cid {
					return d, nil
				}
			}
		}
		for _, d := range displays {
			b := d.LogicalBounds
			if cursor.X >= b.X && cursor.X < b.X+b.Width && cursor.Y >= b.Y && cursor.Y < b.Y+b.Height {
				return d, nil
			}
		}
	}

	for _, d := range displays {
		if d.IsPrimary {
			return d, nil
		}
	}
	return displays[0], nil
}

func (s *Service) fallbackRepeatToRegion(ctx context.Context, reason string) (domain.CaptureResult, error) {
	if s.onRepeatFallback != nil {
		s.onRepeatFallback(reason)
	}
	return s.CaptureRegion(ctx, domain.CaptureRequest{Mode: domain.CaptureModeRegion})
}

func (s *Service) loadLastCaptureRegion() *domain.LastCaptureRegion {
	if s.settings != nil {
		if persisted := s.settings.LastCaptureRegion(); persisted != nil && persisted.Valid() {
			return persisted
		}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.lastRegion == nil || !s.lastRegion.Valid() {
		return nil
	}
	cloned := *s.lastRegion
	return &cloned
}

func (s *Service) saveLastCaptureRegion(ctx context.Context, region *domain.LastCaptureRegion) {
	if region == nil || !region.Valid() {
		return
	}
	cloned := *region
	s.mu.Lock()
	s.lastRegion = &cloned
	s.mu.Unlock()

	if s.settings != nil {
		_ = s.settings.SetLastCaptureRegion(ctx, &cloned)
	}
}

func (s *Service) shouldAutoSave(opt CommitSaveOptions) bool {
	if opt.AutoSave != nil {
		return *opt.AutoSave
	}
	if s.settings != nil {
		return s.settings.Current().AutoSaveScreenshot
	}
	return false
}

func (s *Service) resolveImageFormat(override domain.ImageFormat) domain.ImageFormat {
	if override.Valid() {
		return override
	}
	if s.settings != nil {
		if f := s.settings.Current().ScreenshotFormat; f.Valid() {
			return f
		}
	}
	return domain.ImageFormatPNG
}

func (s *Service) effectiveSaveDir() string {
	if s.settings != nil {
		return s.settings.EffectiveScreenshotSaveDir()
	}
	return domain.DefaultScreenshotSaveDir()
}

func (s *Service) writeImageFile(img image.Image, format domain.ImageFormat, targetPath string) (string, error) {
	data, err := EncodeImage(img, format)
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("capture: create save directory %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".amberclipper-*.tmp")
	if err != nil {
		return "", fmt.Errorf("capture: create temp screenshot file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("capture: write screenshot data: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("capture: close screenshot file: %w", err)
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return "", fmt.Errorf("capture: commit screenshot file %s: %w", targetPath, err)
	}
	cleanupTmp = false
	return targetPath, nil
}

func (s *Service) resolveColorPinboardID(ctx context.Context) (int64, bool) {
	s.mu.RLock()
	if s.colorPinboardInit {
		id := s.colorPinboardID
		s.mu.RUnlock()
		return id, id > 0
	}
	s.mu.RUnlock()

	boards, err := s.repo.ListPinboards(ctx)
	if err != nil {
		return 0, false
	}
	var foundID int64
	for _, b := range boards {
		if b.Name == clip.SystemPinboardCodeColor {
			foundID = b.ID
			break
		}
	}
	s.mu.Lock()
	if len(boards) > 0 {
		s.colorPinboardID = foundID
		s.colorPinboardInit = true
	}
	s.mu.Unlock()
	return foundID, foundID > 0
}

func buildDefaultScreenshotFilename(format domain.ImageFormat, now time.Time) string {
	ext := ".png"
	if format == domain.ImageFormatJPG {
		ext = ".jpg"
	}
	return fmt.Sprintf("AmberClipper_%s%s", now.Format("20060102_150405"), ext)
}

func buildUniqueScreenshotPath(dir string, format domain.ImageFormat, now time.Time) string {
	ext := ".png"
	if format == domain.ImageFormatJPG {
		ext = ".jpg"
	}
	stem := fmt.Sprintf("AmberClipper_%s", now.Format("20060102_150405"))
	candidate := filepath.Join(dir, stem+ext)
	if _, err := os.Stat(candidate); errors.Is(err, os.ErrNotExist) {
		return candidate
	}
	for i := 1; i < 1000; i++ {
		next := filepath.Join(dir, fmt.Sprintf("%s_%d%s", stem, i, ext))
		if _, err := os.Stat(next); errors.Is(err, os.ErrNotExist) {
			return next
		}
	}
	return filepath.Join(dir, fmt.Sprintf("%s_%d%s", stem, now.UnixNano(), ext))
}
