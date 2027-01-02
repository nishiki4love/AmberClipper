package capture

import (
	"context"
	"errors"
	"fmt"
	"image"
	"strings"
	"sync"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/locales"
	"github.com/nishiki4love/AmberClipper/modules/maccapture"
)

const (
	/** DefaultScrollAutoInterval 为自动模拟滚轮长截图的单步抓帧间隔。 */
	DefaultScrollAutoInterval = 140 * time.Millisecond
	/** DefaultScrollManualInterval 为手动缓慢滚动降级模式的抓帧采样间隔。 */
	DefaultScrollManualInterval = 120 * time.Millisecond
	/** DefaultScrollWheelStepPx 为自动滚动每步模拟投递的垂直像素增量（负值表示内容向下滚动）。 */
	DefaultScrollWheelStepPx int32 = -180
)

var (
	/** ErrScrollSessionAlreadyRunning 表示当前滚动长截图会话已在采集中，禁止重复启动。 */
	ErrScrollSessionAlreadyRunning = errors.New("capture: scroll session already running")
	/** ErrScrollSessionEmpty 表示滚动长截图会话尚未采集到任何有效帧，无法完成输出。 */
	ErrScrollSessionEmpty = errors.New("capture: scroll session has no captured frames")
)

/**
 * ScrollSession 编排单次 F-03 滚动长截图的完整生命周期：
 * 1. 管理 maccapture.RegionGrabber 局部高频抓帧句柄与 macbridge 滚轮模拟；
 * 2. 自动检测辅助功能权限，未授权时平滑降级为手动缓慢滚动拼接模式；
 * 3. 支持暂停/继续、连续 3 帧静止触底自动完成、帧中断回滚告警与自动续接、32,000 px 高度熔断；
 * 4. 完成后写入系统剪贴板与统一本地资料库（保留原前台应用来源），或导出为独立 PNG 文件。
 */
type ScrollSession struct {
	svc        *Service
	opts       domain.ScrollCaptureOptions
	displayID  string
	region     domain.Rect
	sourceApp  string
	sourceBndl string

	mu         sync.Mutex
	state      domain.ScrollCaptureState
	manualMode bool
	/** warning 生成当前提示，推送进度时按当时的界面语言取文案；没有提示时为空。 */
	warning      func() string
	grabber      maccapture.RegionGrabber
	stitcher     *ScrollStitcher
	previewImg   *image.NRGBA
	staticFrames int
	stepInterval time.Duration
	scrollStepPx int32
	loopCancel   context.CancelFunc
	loopDone     chan struct{}
	finished     bool
}

/**
 * NewScrollSession 构造一个处于空闲态的滚动长截图会话，尚未占用原生抓帧资源。
 * @param svc 所属截图领域服务（提供原生桥接、权限校验、落盘与入库能力）。
 * @param opts 目标显示器、选区、最大高度上限与进度回调配置。
 * @returns 初始化完成的 *ScrollSession 及可能的错误。
 */
func NewScrollSession(svc *Service, opts domain.ScrollCaptureOptions) (*ScrollSession, error) {
	if svc == nil {
		return nil, fmt.Errorf("%w: capture service is nil", domain.ErrInvalidArgument)
	}
	reg := NormalizeRect(opts.Region)
	if reg.Width <= 0 || reg.Height <= 0 {
		return nil, fmt.Errorf("%w: scroll capture region must have positive width and height", domain.ErrInvalidArgument)
	}
	maxH := opts.MaxHeight
	if maxH <= 0 {
		maxH = DefaultScrollMaxHeightPx
	}

	// 从截图遮罩转入长截图时前台已是本应用，沿用遮罩弹出之前记录的应用。
	sourceApp, sourceBundle := svc.snapshotFrontmostSource()
	if domain.IsSelfApp(sourceApp, sourceBundle) {
		if remembered := svc.rememberedContext(); remembered != (sourceContext{}) {
			sourceApp, sourceBundle = remembered.app, remembered.bundleID
		}
	}

	return &ScrollSession{
		svc:          svc,
		opts:         opts,
		displayID:    strings.TrimSpace(opts.DisplayID),
		region:       reg,
		sourceApp:    sourceApp,
		sourceBndl:   sourceBundle,
		state:        domain.ScrollCaptureStateIdle,
		stitcher:     NewScrollStitcher(maxH),
		stepInterval: DefaultScrollAutoInterval,
		scrollStepPx: DefaultScrollWheelStepPx,
	}, nil
}

/**
 * SetTimings 自定义抓帧采样周期与单步模拟滚轮像素量（主要供单元测试高速确定性验证使用）。
 * @param interval 抓帧周期（<= 0 时忽略）。
 * @param scrollStepPx 自动滚动像素增量（为 0 时忽略；负值表示向下滚动）。
 */
func (s *ScrollSession) SetTimings(interval time.Duration, scrollStepPx int32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if interval > 0 {
		s.stepInterval = interval
	}
	if scrollStepPx != 0 {
		s.scrollStepPx = scrollStepPx
	}
}

/**
 * StartAuto 启动自动滚屏长截图采集流程：
 * 1. 先静默校验屏幕录制权限（未授权返回 ErrPermissionDenied 并触发权限引导）；
 * 2. 打开 RegionGrabber 局部抓帧句柄并抓取首帧；
 * 3. 若未授予辅助功能权限，自动平滑降级为 StartManual（状态切为 ScrollCaptureStateManualRunning）；
 * 4. 若已授权辅助功能权限，启动后台自动滚轮驱动与实时拼接循环。
 * @param ctx 外部生命周期上下文。
 * @returns 启动失败时返回错误。
 */
func (s *ScrollSession) StartAuto(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.svc.ensureScreenRecordingPermission(); err != nil {
		return err
	}

	hasAX := s.svc.bridge != nil && s.svc.bridge.CheckAccessibility()
	if !hasAX {
		return s.startLoop(ctx, true, locales.DomainScrollNoAccessibility)
	}
	return s.startLoop(ctx, false, nil)
}

/**
 * StartManual 启动手动缓慢滚动拼接模式（无需辅助功能权限，仅持续抓帧检测重叠并拼接）。
 * @param ctx 外部生命周期上下文。
 * @returns 启动失败时返回错误。
 */
func (s *ScrollSession) StartManual(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.svc.ensureScreenRecordingPermission(); err != nil {
		return err
	}
	return s.startLoop(ctx, true, nil)
}

/**
 * Pause 暂停滚动长截图的自动滚轮与抓帧拼接，保留已拼接长图与抓帧句柄。
 */
func (s *ScrollSession) Pause() {
	s.mu.Lock()
	switch s.state {
	case domain.ScrollCaptureStateAutoRunning, domain.ScrollCaptureStateManualRunning, domain.ScrollCaptureStateGapWarning:
		s.state = domain.ScrollCaptureStatePaused
	default:
		s.mu.Unlock()
		return
	}
	progress := s.buildProgressLocked(false)
	s.mu.Unlock()
	s.emitProgress(progress)
}

/**
 * Resume 从暂停态恢复滚动长截图采集（自动模式恢复 AutoRunning，手动降级模式恢复 ManualRunning）。
 */
func (s *ScrollSession) Resume() {
	s.mu.Lock()
	if s.state != domain.ScrollCaptureStatePaused {
		s.mu.Unlock()
		return
	}
	if s.manualMode {
		s.state = domain.ScrollCaptureStateManualRunning
	} else {
		s.state = domain.ScrollCaptureStateAutoRunning
	}
	s.staticFrames = 0
	s.warning = nil
	progress := s.buildProgressLocked(false)
	s.mu.Unlock()
	s.emitProgress(progress)
}

/**
 * State 返回当前滚动长截图会话所处的状态机阶段。
 * @returns 当前 domain.ScrollCaptureState。
 */
func (s *ScrollSession) State() domain.ScrollCaptureState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

/**
 * ManualMode 返回当前会话是否处于无辅助功能权限的手动缓慢滚动降级模式。
 * @returns 手动降级模式返回 true。
 */
func (s *ScrollSession) ManualMode() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.manualMode
}

/**
 * PreviewImage 返回当前已拼接长图的低分实时预览图副本（宽度 <= 160 px），供 UI 侧边栏展示。
 * @returns 预览图像副本；尚无采集帧时返回 nil。
 */
func (s *ScrollSession) PreviewImage() *image.NRGBA {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.previewImg == nil {
		return nil
	}
	return ImageToNRGBA(s.previewImg)
}

/**
 * FinalImage 组装并返回当前已拼接长图的完整分辨率 *image.NRGBA 副本。
 * @returns 完整长图；尚无采集帧时返回 nil。
 */
func (s *ScrollSession) FinalImage() *image.NRGBA {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stitcher == nil {
		return nil
	}
	return s.stitcher.BuildFinalImage()
}

/**
 * Wait 阻塞等待后台滚动采集循环自然结束（如触底完成、达到高度上限或被取消/停止）。
 */
func (s *ScrollSession) Wait() {
	s.mu.Lock()
	done := s.loopDone
	s.mu.Unlock()
	if done != nil {
		<-done
	}
}

/**
 * FinishAndCommit 停止滚动采集循环、关闭原生抓帧句柄，将已拼接长图写入系统剪贴板与统一资料库
 * （保留原前台来源应用并标记本机截图），随后释放内部大缓冲并返回最终 CaptureResult。
 * @param ctx 上下文对象。
 * @returns 最终捕获结果与可能的错误。
 */
func (s *ScrollSession) FinishAndCommit(ctx context.Context) (domain.CaptureResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.stopLoopAndGrabber()

	s.mu.Lock()
	if s.stitcher == nil || s.stitcher.FrameCount() == 0 {
		s.mu.Unlock()
		return domain.CaptureResult{}, ErrScrollSessionEmpty
	}
	finalImg := s.stitcher.BuildFinalImage()
	displayID := s.displayID
	region := s.region
	sourceApp := s.sourceApp
	sourceBundle := s.sourceBndl
	s.state = domain.ScrollCaptureStateCompleted
	s.finished = true
	s.mu.Unlock()

	if finalImg == nil {
		return domain.CaptureResult{}, ErrScrollSessionEmpty
	}

	committed, err := s.svc.CommitToClipboard(ctx, finalImg, region, displayID, CommitSaveOptions{
		Title:          fmt.Sprintf("长截图 %d×%d", finalImg.Bounds().Dx(), finalImg.Bounds().Dy()),
		SourceApp:      sourceApp,
		SourceBundleID: sourceBundle,
	})
	if err != nil {
		s.emitError(err)
		return domain.CaptureResult{}, err
	}

	result := domain.CaptureResult{
		ImagePNG:   committed.ImagePNG,
		Width:      committed.Width,
		Height:     committed.Height,
		Region:     region,
		DisplayID:  displayID,
		SavedPath:  committed.SavedPath,
		CapturedAt: committed.CapturedAt,
	}

	s.mu.Lock()
	progress := s.buildProgressLocked(false)
	s.releaseBuffersLocked()
	s.mu.Unlock()

	s.emitProgress(progress)
	if s.opts.Callbacks.OnComplete != nil {
		s.opts.Callbacks.OnComplete(result)
	}
	return result, nil
}

/**
 * SavePNG 停止采集并将当前已拼接长图另存为 PNG 文件（支持显式路径或调用系统保存对话框）。
 * @param ctx 上下文对象。
 * @param explicitPath 可选目标文件路径，为空时按手动保存策略处理。
 * @returns 实际落盘路径及可能的错误。
 */
func (s *ScrollSession) SavePNG(ctx context.Context, explicitPath string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.stopLoopAndGrabber()

	s.mu.Lock()
	if s.stitcher == nil || s.stitcher.FrameCount() == 0 {
		s.mu.Unlock()
		return "", ErrScrollSessionEmpty
	}
	finalImg := s.stitcher.BuildFinalImage()
	s.state = domain.ScrollCaptureStateCompleted
	s.finished = true
	s.mu.Unlock()

	if finalImg == nil {
		return "", ErrScrollSessionEmpty
	}

	savedPath, err := s.svc.SaveToFile(ctx, finalImg, domain.ImageFormatPNG, explicitPath)
	if err != nil {
		return "", err
	}

	s.mu.Lock()
	s.releaseBuffersLocked()
	s.mu.Unlock()
	return savedPath, nil
}

/**
 * Cancel 立即中止滚动长截图会话、关闭原生局部抓帧句柄并释放全部拼接缓存。
 */
func (s *ScrollSession) Cancel() {
	s.stopLoopAndGrabber()

	s.mu.Lock()
	s.state = domain.ScrollCaptureStateCanceled
	s.finished = true
	s.warning = nil
	progress := s.buildProgressLocked(false)
	s.releaseBuffersLocked()
	s.mu.Unlock()

	s.emitProgress(progress)
}

/**
 * startLoop 打开局部抓帧句柄、采集首帧基准并在后台启动滚动与实时拼接协程。
 */
func (s *ScrollSession) startLoop(ctx context.Context, manual bool, initialWarning func() string) error {
	s.mu.Lock()
	if s.loopDone != nil {
		s.mu.Unlock()
		return ErrScrollSessionAlreadyRunning
	}
	displayID := s.displayID
	region := s.region
	s.mu.Unlock()

	if displayID == "" {
		displays, err := s.svc.capturer.ListDisplays()
		if err != nil {
			return err
		}
		if len(displays) == 0 {
			return maccapture.ErrDisplayNotFound
		}
		target, err := s.svc.resolveTargetDisplay(displays, "")
		if err != nil {
			return err
		}
		displayID = target.DisplayID
	}

	grabber, err := s.svc.capturer.OpenRegionGrabber(displayID, DomainRectToScreenRect(region))
	if err != nil {
		return err
	}

	// 同步抓取首帧以立即建立基准与侧边预览，避免 UI 空白等待。
	firstCap, err := grabber.Grab(ctx)
	if err != nil {
		_ = grabber.Close()
		return err
	}
	firstFrame, err := DecodeCapturedFrame(firstCap)
	if err != nil {
		_ = grabber.Close()
		return err
	}

	loopCtx, loopCancel := context.WithCancel(ctx)
	doneCh := make(chan struct{})

	s.mu.Lock()
	s.displayID = displayID
	s.grabber = grabber
	s.manualMode = manual
	s.warning = initialWarning
	s.staticFrames = 0
	s.loopCancel = loopCancel
	s.loopDone = doneCh
	if manual {
		s.state = domain.ScrollCaptureStateManualRunning
		if s.stepInterval == DefaultScrollAutoInterval {
			s.stepInterval = DefaultScrollManualInterval
		}
	} else {
		s.state = domain.ScrollCaptureStateAutoRunning
	}
	if _, err := s.stitcher.AppendFrame(firstFrame); err != nil {
		s.grabber = nil
		s.loopCancel = nil
		s.loopDone = nil
		s.state = domain.ScrollCaptureStateCanceled
		s.mu.Unlock()
		loopCancel()
		_ = grabber.Close()
		return err
	}
	s.previewImg = s.stitcher.BuildPreviewImage(ScrollPreviewMaxWidthPx)
	initProgress := s.buildProgressLocked(true)
	s.mu.Unlock()

	s.emitProgress(initProgress)

	go s.runLoop(loopCtx, grabber, doneCh)
	return nil
}

/**
 * runLoop 在后台 goroutine 中周期性驱动滚轮（自动模式）并抓取局部画面执行实时拼接。
 * 循环退出时通过 defer 立即释放底层 RegionGrabber 句柄，同时保留已拼接长图供后续导出或取消清理。
 */
func (s *ScrollSession) runLoop(ctx context.Context, grabber maccapture.RegionGrabber, doneCh chan struct{}) {
	defer func() {
		s.mu.Lock()
		if s.grabber == grabber {
			s.grabber = nil
		}
		s.mu.Unlock()
		if grabber != nil {
			_ = grabber.Close()
		}
		close(doneCh)
	}()

	for {
		s.mu.Lock()
		interval := s.stepInterval
		if interval <= 0 {
			interval = DefaultScrollManualInterval
		}
		state := s.state
		manual := s.manualMode
		stepPx := s.scrollStepPx
		region := s.region
		s.mu.Unlock()

		if state == domain.ScrollCaptureStateCompleted || state == domain.ScrollCaptureStateCanceled {
			return
		}

		// 自动运行态向选区中心点投递像素单位滚轮事件；若辅助功能权限被中途撤销，平滑降级为手动模式。
		if !manual && state == domain.ScrollCaptureStateAutoRunning && s.svc.bridge != nil {
			cx := region.X + region.Width/2.0
			cy := region.Y + region.Height/2.0
			if err := s.svc.bridge.SimulateScrollWheel(cx, cy, stepPx); err != nil {
				if errors.Is(err, maccapture.ErrPermissionDenied) || strings.Contains(err.Error(), "accessibility_denied") {
					s.mu.Lock()
					s.manualMode = true
					s.state = domain.ScrollCaptureStateManualRunning
					s.warning = locales.DomainScrollAccessibilityLost
					prog := s.buildProgressLocked(false)
					s.mu.Unlock()
					s.emitProgress(prog)
				}
			}
		}

		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return
		case <-timer.C:
		}

		s.mu.Lock()
		curState := s.state
		s.mu.Unlock()
		if curState == domain.ScrollCaptureStatePaused {
			continue
		}
		if curState == domain.ScrollCaptureStateCompleted || curState == domain.ScrollCaptureStateCanceled {
			return
		}

		captured, err := grabber.Grab(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			s.emitError(err)
			return
		}
		frame, err := DecodeCapturedFrame(captured)
		if err != nil {
			s.emitError(err)
			return
		}

		shouldStop, progress := s.processGrabbedFrame(frame)
		if progress != nil {
			s.emitProgress(*progress)
		}
		if shouldStop {
			return
		}
	}
}

/**
 * processGrabbedFrame 将单帧送入拼接器并根据匹配结论推进状态机（触底停、中断告警、回滚续接与高度熔断）。
 */
func (s *ScrollSession) processGrabbedFrame(frame *image.NRGBA) (stop bool, progress *domain.ScrollCaptureProgress) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.stitcher == nil || s.state == domain.ScrollCaptureStateCompleted || s.state == domain.ScrollCaptureStateCanceled {
		return true, nil
	}

	stepRes, err := s.stitcher.AppendFrame(frame)
	if err != nil {
		return false, nil
	}

	switch stepRes.Status {
	case StitchStatusAppended, StitchStatusRecovered:
		s.staticFrames = 0
		s.warning = nil
		if s.manualMode {
			s.state = domain.ScrollCaptureStateManualRunning
		} else {
			s.state = domain.ScrollCaptureStateAutoRunning
		}
		s.previewImg = s.stitcher.BuildPreviewImage(ScrollPreviewMaxWidthPx)
		p := s.buildProgressLocked(true)
		return false, &p

	case StitchStatusStatic:
		if s.state == domain.ScrollCaptureStateGapWarning {
			return false, nil
		}
		s.staticFrames++
		if !s.manualMode && s.staticFrames >= ScrollBottomStaticFrames {
			s.state = domain.ScrollCaptureStateCompleted
			s.warning = locales.DomainScrollReachedEnd
			p := s.buildProgressLocked(false)
			return true, &p
		}
		return false, nil

	case StitchStatusGap:
		s.staticFrames = 0
		s.state = domain.ScrollCaptureStateGapWarning
		s.warning = locales.DomainScrollReconnect
		p := s.buildProgressLocked(false)
		return false, &p

	case StitchStatusMaxHeightReached:
		s.staticFrames = 0
		s.state = domain.ScrollCaptureStateCompleted
		limit := s.stitcher.maxHeight
		s.warning = func() string { return locales.DomainScrollHeightLimit(limit) }
		s.previewImg = s.stitcher.BuildPreviewImage(ScrollPreviewMaxWidthPx)
		p := s.buildProgressLocked(true)
		return true, &p

	default:
		return false, nil
	}
}

func (s *ScrollSession) stopLoopAndGrabber() {
	s.mu.Lock()
	cancel := s.loopCancel
	done := s.loopDone
	grabber := s.grabber
	s.loopCancel = nil
	s.loopDone = nil
	s.grabber = nil
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		// runLoop 退出前的 defer 会先关闭 grabber，再关闭 done，避免重复关闭或残留占用。
		<-done
		return
	}
	if grabber != nil {
		_ = grabber.Close()
	}
}

func (s *ScrollSession) buildProgressLocked(encodePreview bool) domain.ScrollCaptureProgress {
	prog := domain.ScrollCaptureProgress{
		State:      s.state,
		ManualMode: s.manualMode,
	}
	if s.warning != nil {
		prog.WarningMessage = s.warning()
	}
	if s.stitcher != nil {
		prog.FrameCount = s.stitcher.FrameCount()
		prog.Width = s.stitcher.Width()
		prog.TotalHeight = s.stitcher.TotalHeight()
	}
	if encodePreview && s.previewImg != nil {
		if pngBytes, err := EncodeImage(s.previewImg, domain.ImageFormatPNG); err == nil {
			prog.PreviewPNG = pngBytes
		}
	}
	return prog
}

func (s *ScrollSession) releaseBuffersLocked() {
	if s.stitcher != nil {
		s.stitcher.Release()
	}
	s.previewImg = nil
}

func (s *ScrollSession) emitProgress(progress domain.ScrollCaptureProgress) {
	if s.opts.Callbacks.OnProgress != nil {
		s.opts.Callbacks.OnProgress(progress)
	}
}

func (s *ScrollSession) emitError(err error) {
	if s.opts.Callbacks.OnError != nil {
		s.opts.Callbacks.OnError(err)
	}
}
