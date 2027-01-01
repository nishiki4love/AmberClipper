/**
 * @file main.go
 * @description AmberClipper 应用装配入口，统筹本地资料库、偏好设置、原生桥接、屏幕捕获与标注、
 * 桌面悬浮贴图、离线 Vision OCR 与二维码识别、隐私防护、剪贴板监听与粘贴引擎、
 * 无边框毛玻璃主面板以及菜单栏与全局快捷键生命周期。
 */
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/capture"
	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/ocr"
	"github.com/nishiki4love/AmberClipper/internal/pin"
	"github.com/nishiki4love/AmberClipper/internal/privacy"
	"github.com/nishiki4love/AmberClipper/internal/settings"
	"github.com/nishiki4love/AmberClipper/internal/storage"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/internal/update"
	"github.com/nishiki4love/AmberClipper/internal/window"
	"github.com/nishiki4love/AmberClipper/modules/macbridge"
	"github.com/nishiki4love/AmberClipper/modules/maccapture"
	"github.com/nishiki4love/AmberClipper/modules/macvision"
)

/**
 * errOverlayHandedOff 表示重复上次选区回退触发后已将冻结帧移交至交互式全屏捕获遮罩，
 * 并非异常错误，供上层流程静默衔接。
 */
var errOverlayHandedOff = errors.New("amberclipper: capture overlay handed off")

/**
 * amberAppOptions 定义构建 amberApp 所需的可注入依赖与运行参数，
 * 默认值面向 macOS 真实运行环境，同时允许端到端集成测试替换数据目录、原生模块、对话框、窗口工厂与时钟。
 */
type amberAppOptions struct {
	/** DataDir 为本地资料库根目录；为空时自动采用 storage.DefaultDataDir()。 */
	DataDir string
	/** Bridge 为 macOS 原生桥接实现；为空时调用 macbridge.NewBridge()。 */
	Bridge macbridge.Bridge
	/** Capturer 为 macOS 原生屏幕捕获器；为空时调用 maccapture.NewCapturer()。 */
	Capturer maccapture.Capturer
	/** Recognizer 为 macOS 原生离线 Vision 识别器；为空时调用 macvision.NewRecognizer()。 */
	Recognizer macvision.Recognizer
	/** SaveDialog 为手动保存截图的系统保存对话框回调；为空时调用 mygo.Dialog.Save。 */
	SaveDialog capture.SaveDialogFunc
	/** OpenDirDialog 为选择默认截图保存目录的系统目录选择器；为空时调用 mygo.Dialog.Open。 */
	OpenDirDialog func() (string, error)
	/** PinWindowFactory 为桌面悬浮贴图窗口工厂；为空时由 pin.NewManager 使用默认 mygo.NewWindow。 */
	PinWindowFactory pin.WindowFactory
	/** OverlayWindowFactory 为截图遮罩、倒计时胶囊、OCR 浮窗与二次标注窗工厂；为空时使用默认 mygo.NewWindow。 */
	OverlayWindowFactory window.WindowFactory
	/** PollInterval 为剪贴板低功耗轮询间隔，非正值时使用 clip.DefaultPollInterval。 */
	PollInterval time.Duration
	/** ExpiryInterval 为敏感凭证后台销毁检查间隔，非正值时使用 privacy.DefaultExpiryCheckInterval。 */
	ExpiryInterval time.Duration
	/** CountdownTickInterval 为延时截图倒计时单步间隔，非正值时默认 1 秒（测试可注入短周期）。 */
	CountdownTickInterval time.Duration
	/** DisablePasteDelay 为 true 时跳过模拟粘贴前延迟，用于高速确定性集成测试。 */
	DisablePasteDelay bool
	/** Clock 为可注入时钟函数，默认使用 time.Now。 */
	Clock func() time.Time
	/** UIDispatch 为可选的 UI 线程投递函数；为空时优先通过 panelCtrl.UpdateUI 投递。 */
	UIDispatch func(func())
	/** SetOpenAtLogin 为开机自启设置钩子；为空时调用 mygo.App.SetOpenAtLogin。 */
	SetOpenAtLogin func(bool) error
	/** ScreenProvider 为可选的显示器查询实现，留空使用默认 mygo.Screen。 */
	ScreenProvider window.ScreenProvider
	/** WindowFactory 为可选的主面板原生窗口工厂，留空使用默认 mygo.NewWindow。 */
	WindowFactory window.WindowFactory
	/** TrayFactory 为可选的托盘工厂，留空使用默认 mygo.NewTray。 */
	TrayFactory window.TrayFactory
	/** ShortcutBackend 为可选的全局快捷键后端，留空使用默认 mygo.GlobalShortcut。 */
	ShortcutBackend window.ShortcutBackend
	/** UpdateBackend 为更新后端；留空视为未配置更新源，不会发起任何网络请求。 */
	UpdateBackend update.Backend
}

/**
 * amberApp 持有 AmberClipper 的全部领域服务、状态模型与窗口生命周期句柄。
 * 所有后台 goroutine 更新 UI 信号均须经由 postToUI 或对应窗口 Update 切回 UI 主线程执行。
 */
type amberApp struct {
	ctx    context.Context
	cancel context.CancelFunc

	opts        amberAppOptions
	dataDir     string
	clock       func() time.Time
	store       *storage.Store
	settingsSvc *settings.Service
	bridge      macbridge.Bridge
	capturer    maccapture.Capturer
	/** trimTimer 延迟归还空闲内存，连续操作时顺延。 */
	trimTimer      *time.Timer
	recognizer     macvision.Recognizer
	guard          *privacy.Guard
	expiry         *privacy.ExpiryScheduler
	monitor        *clip.Monitor
	paster         *clip.PasteExecutor
	textRasterizer capture.TextRasterizer
	captureSvc     *capture.Service
	pinMgr         *pin.Manager
	ocrSvc         *ocr.Service
	state          *amberui.PanelState
	secondaryTheme *ui.Signal[theme.Theme]

	captureOverlayCtrl *window.CaptureOverlayController
	countdownCtrl      *window.CountdownOverlayController
	cursorList         *window.CursorListController
	cursorListState    *amberui.CursorListState
	updateSvc          *update.Service
	/** listBase 为当前列表首条记录在查询结果中的偏移，仅在 UI 主线程读写。 */
	listBase int

	systemDark atomic.Bool
	ocrReqSeq  atomic.Uint64
	bgWG       sync.WaitGroup

	mu                    sync.Mutex
	panelCtrl             *window.PanelController
	trayMgr               *window.TrayManager
	shortcutMgr           *window.ShortcutManager
	prefsWin              *mygo.Window
	ocrWin                window.NativeWindow
	ocrState              *amberui.OCRWindowState
	ocrWinCleanups        []func()
	editorWin             window.NativeWindow
	editorState           *amberui.CaptureOverlayState
	editorWinCleanups     []func()
	activeOverlayState    *amberui.CaptureOverlayState
	activeCountdownState  *amberui.CountdownOverlayState
	countdownCancel       context.CancelFunc
	countdownGen          uint64
	pendingFallbackNotice string
	prevSettings          domain.AppSettings
	shortcutRecording     bool
	cleanups              []func()
	closed                bool
}

/**
 * newAmberApp 初始化统一本地资料库与全部核心引擎，完成 Iteration 1 与 Iteration 2 全链路业务闭环装配（不依赖 GUI 事件循环）。
 * @param opts 可选依赖注入配置。
 * @returns 初始化完成的 amberApp 实例与可能的错误。
 */
func newAmberApp(opts amberAppOptions) (*amberApp, error) {
	clock := opts.Clock
	if clock == nil {
		clock = time.Now
	}

	dataDir := strings.TrimSpace(opts.DataDir)
	if dataDir == "" {
		resolvedDir, err := storage.DefaultDataDir()
		if err != nil {
			return nil, fmt.Errorf("amberclipper: 解析默认数据目录失败: %w", err)
		}
		dataDir = resolvedDir
	}

	store, err := storage.Open(dataDir)
	if err != nil {
		return nil, fmt.Errorf("amberclipper: 打开本地资料库失败: %w", err)
	}

	ctx, cancel := context.WithCancel(context.Background())

	settingsSvc := settings.NewService(store.Settings())
	initialCfg, err := settingsSvc.Load(ctx)
	if err != nil {
		cancel()
		_ = store.Close()
		return nil, fmt.Errorf("amberclipper: 加载偏好设置失败: %w", err)
	}

	bridge := opts.Bridge
	if bridge == nil {
		nativeBridge, bridgeErr := macbridge.NewBridge()
		if bridgeErr != nil {
			cancel()
			_ = store.Close()
			return nil, fmt.Errorf("amberclipper: 初始化 macOS 原生桥接失败: %w", bridgeErr)
		}
		bridge = nativeBridge
	}

	capturer := opts.Capturer
	if capturer == nil {
		nativeCapturer, capErr := maccapture.NewCapturer()
		if capErr != nil {
			cancel()
			_ = store.Close()
			return nil, fmt.Errorf("amberclipper: 初始化 macOS 屏幕捕获模块失败: %w", capErr)
		}
		capturer = nativeCapturer
	}

	recognizer := opts.Recognizer
	if recognizer == nil {
		nativeRecognizer, recErr := macvision.NewRecognizer()
		if recErr != nil {
			cancel()
			_ = store.Close()
			return nil, fmt.Errorf("amberclipper: 初始化 macOS 离线 Vision 识别模块失败: %w", recErr)
		}
		recognizer = nativeRecognizer
	}

	app := &amberApp{
		ctx:          ctx,
		cancel:       cancel,
		opts:         opts,
		dataDir:      dataDir,
		clock:        clock,
		store:        store,
		settingsSvc:  settingsSvc,
		bridge:       bridge,
		capturer:     capturer,
		recognizer:   recognizer,
		prevSettings: initialCfg.Clone(),
		updateSvc:    update.NewService(opts.UpdateBackend),
	}

	mediaSaver := func(_ context.Context, pngData []byte, _ string) (clip.SavedMedia, error) {
		saved, saveErr := store.Media().SaveImage(pngData)
		if saveErr != nil {
			return clip.SavedMedia{}, saveErr
		}
		return clip.SavedMedia{
			OriginalPath: saved.OriginalPath,
			ThumbPath:    saved.ThumbPath,
			Width:        saved.Width,
			Height:       saved.Height,
			ByteSize:     saved.ByteSize,
		}, nil
	}

	app.guard = privacy.NewGuard(settingsSvc)
	app.expiry = privacy.NewExpiryScheduler(privacy.ExpirySchedulerOptions{
		Repo:          store.Clips(),
		Settings:      settingsSvc,
		CheckInterval: opts.ExpiryInterval,
		Clock:         clock,
		OnPurged: func(res domain.CleanupResult) {
			app.postToUI(func() {
				app.reloadAllData()
				if res.Count > 0 {
					app.state.ShowToast(fmt.Sprintf("已自动销毁 %d 条到期敏感凭证", res.Count))
				}
			})
		},
		OnError: func(err error) {
			log.Printf("amberclipper: 敏感凭证销毁调度失败: %v", err)
		},
	})

	app.monitor = clip.NewMonitor(clip.MonitorOptions{
		Bridge:       bridge,
		Repo:         store.Clips(),
		Guard:        app.guard,
		Settings:     settingsSvc,
		PollInterval: opts.PollInterval,
		Clock:        clock,
		MediaSaver:   mediaSaver,
		OnItem:       app.handleClipboardItemCaptured,
		OnError: func(err error) {
			log.Printf("amberclipper: 剪贴板监听异常: %v", err)
		},
	})

	app.paster = clip.NewPasteExecutor(clip.PasteExecutorOptions{
		Bridge:             bridge,
		Repo:               store.Clips(),
		Settings:           settingsSvc,
		SelfWrite:          app.monitor,
		DefaultBeforePaste: app.hidePanelWindow,
		DisablePasteDelay:  opts.DisablePasteDelay,
	})

	// 装配截图、标注与取色领域服务。
	app.textRasterizer = capture.NewCapturerTextRasterizer(capturer)
	saveDialog := opts.SaveDialog
	if saveDialog == nil {
		saveDialog = defaultSaveDialog
	}
	app.captureSvc = capture.NewService(capture.ServiceOptions{
		Capturer:       capturer,
		Bridge:         bridge,
		Repo:           store.Clips(),
		Settings:       settingsSvc,
		SelfWrite:      app.monitor,
		MediaSaver:     mediaSaver,
		TextRasterizer: app.textRasterizer,
		SaveDialog:     saveDialog,
		InteractSession: func(_ context.Context, sess *capture.Session, req domain.CaptureRequest) (*image.NRGBA, domain.Rect, error) {
			// 重复上次选区触发回退时直接复用已抓取的冻结帧打开交互式选区遮罩，避免二次抓帧。
			liveSess := capture.NewSession(sess.Display(), sess.Frame(), sess.Windows(), app.captureSvc)
			notice := app.takePendingFallbackNotice()
			if openErr := app.openCaptureOverlayForSession(liveSess, req, notice); openErr != nil {
				return nil, domain.Rect{}, openErr
			}
			return nil, domain.Rect{}, errOverlayHandedOff
		},
		HideMainPanel: app.hidePanelWindow,
		OnPermissionDenied: func() {
			app.handleScreenRecordingDenied()
		},
		OnRepeatFallback: func(reason string) {
			app.setPendingFallbackNotice(reason)
			app.postToUI(func() {
				app.state.ShowToast(reason)
			})
		},
		Clock:        clock,
		TickInterval: opts.CountdownTickInterval,
	})

	// 装配桌面悬浮贴图管理器。
	pinAcross := initialCfg.PinAcrossSpaces
	app.pinMgr = pin.NewManager(pin.Options{
		DefaultAcrossSpaces: &pinAcross,
		SpacesConfigurator:  capturer.ConfigurePinWindowSpaces,
		ThemeProvider:       app.currentTheme,
		WindowFactory:       opts.PinWindowFactory,
		OnEdit: func(info domain.PinWindowInfo, pngData []byte) {
			app.openPinSecondaryEditor(info, pngData)
		},
		OnCopy: func(info domain.PinWindowInfo, pngData []byte) {
			app.handlePinCopy(info, pngData)
		},
	})

	// 装配系统原生离线 Vision OCR 与二维码解析服务。
	app.ocrSvc = ocr.NewService(ocr.Options{
		Recognizer:  recognizer,
		Repo:        store.Clips(),
		QRURLOpener: bridge.OpenURL,
	})

	// 装配多屏全屏捕获叠加窗与延时倒计时胶囊小窗控制器。
	overlayFactory := app.resolveOverlayWindowFactory()
	app.captureOverlayCtrl = window.NewCaptureOverlayController(window.CaptureOverlayOptions{
		WindowFactory:   overlayFactory,
		OverlayPromoter: capturer.PromoteOverlayWindow,
		OnClosed: func() {
			app.mu.Lock()
			app.activeOverlayState = nil
			app.mu.Unlock()
		},
	})
	app.countdownCtrl = window.NewCountdownOverlayController(window.CountdownOverlayOptions{
		WindowFactory: overlayFactory,
		Vibrancy:      vibrancyForTheme(app.currentTheme().Dark),
		OnClosed: func() {
			app.mu.Lock()
			app.activeCountdownState = nil
			app.mu.Unlock()
		},
	})

	app.state = amberui.NewPanelState(settingsSvc, app.buildUIActions())
	app.state.Now.Set(clock())
	app.newCursorList()
	app.syncUpdateStatus()
	app.secondaryTheme = ui.NewSignal(app.currentTheme())

	// 订阅设置变更以统一同步窗口、托盘、贴图跨空间、主题、开机自启与保留策略副作用。
	unsubSettings := settingsSvc.Subscribe(app.handleSettingsChanged)
	app.addCleanup(unsubSettings)

	// 首次同步加载分组、高频来源与首页历史数据。
	app.reloadAllData()

	return app, nil
}

/**
 * startRuntime 在 mygo.App.WhenReady 阶段初始化原生窗口、系统主题订阅、托盘菜单、全局快捷键与后台任务。
 */
func (a *amberApp) startRuntime() {
	// 1. 配置为菜单栏常驻模式（默认不在程序坞显示图标）。
	window.ConfigureMenuBarApp()
	// 窗口全部隐藏后 macOS 会让应用进入 App Nap：热键呼出明显变慢，剪贴板轮询也会被推迟。
	// 此声明只解除降频，不阻止电脑休眠。
	a.addCleanup(mygo.Power.KeepRunning("即时响应截图与剪贴板快捷键"))

	// 2. 初始化并订阅 macOS 系统深浅色外观变更，同步刷新主面板、贴图与二级浮窗主题。
	initialDark := mygo.Theme.IsDark()
	a.systemDark.Store(initialDark)
	a.state.SetSystemDark(initialDark)
	initialTheme := a.currentTheme()
	a.secondaryTheme.Set(initialTheme)
	a.pinMgr.RefreshTheme(initialTheme)

	cfg := a.settingsSvc.Current()
	initialSnap := geometryToDockSnapshot(cfg)
	contentProtection := cfg.SafeBlurEnabled

	panelCtrl := window.NewPanelController(window.PanelOptions{
		Title:             "AmberClipper",
		Content:           ui.View(amberui.PanelView(a.state)),
		Vibrancy:          vibrancyForTheme(initialTheme.Dark),
		CornerRadius:      window.DefaultPanelCornerRadius,
		ContentProtection: &contentProtection,
		Opacity:           float64(cfg.PanelOpacity) / 100.0,
		InitialSnapshot:   initialSnap,
		WindowFactory:     a.opts.WindowFactory,
		ScreenProvider:    a.opts.ScreenProvider,
		OnStateChange:     a.handlePanelDockStateChange,
		OnSnapPreview:     a.handlePanelSnapPreview,
		OnVisibilityChange: func(visible bool) {
			a.postToUI(func() {
				if visible {
					a.state.Now.Set(a.clock())
					a.reloadAllData()
					a.state.FocusSearch()
				} else {
					a.state.ResetTransient()
					a.trimMemoryWhenIdle()
				}
			})
		},
	})
	panelCtrl.SetAutoSnapEnabled(cfg.EdgeSnapEnabled)
	panelCtrl.WarmUp()

	a.mu.Lock()
	a.panelCtrl = panelCtrl
	a.mu.Unlock()

	// 订阅系统深浅色切换并经由 postToUI 安全更新响应式主题信号与窗口毛玻璃材质。
	unsubTheme := mygo.Theme.OnUpdated(func() {
		dark := mygo.Theme.IsDark()
		a.systemDark.Store(dark)
		nextTheme := a.currentTheme()
		a.pinMgr.RefreshTheme(nextTheme)
		a.postToUI(func() {
			a.state.SetSystemDark(dark)
			a.secondaryTheme.Set(nextTheme)
			a.syncWindowVibrancies(dark)
		})
	})
	a.addCleanup(unsubTheme)

	// 3. 初始化菜单栏托盘并挂载完整截图与剪贴板菜单回调。
	trayMgr, err := window.NewTrayManager(window.TrayOptions{
		ID:              "amberclipper.menubar",
		Icon:            buildTrayIconPNG(),
		ToolTip:         "AmberClipper · 纯本地离线",
		SafeBlurEnabled: cfg.SafeBlurEnabled,
		HideStatusIcon:  cfg.HideStatusBarIcon,
		Accelerators:    domainShortcutsToWindowAccelerators(cfg.GlobalShortcuts),
		Factory:         a.opts.TrayFactory,
		Actions: window.TrayActions{
			OnCaptureArea: func() {
				a.startRegionCapture(domain.CaptureRequest{
					Mode:          domain.CaptureModeRegion,
					HideMainPanel: a.settingsSvc.Current().HidePanelOnCapture,
				})
			},
			OnCaptureDelayed: func(seconds int) {
				a.startDelayedCapture(seconds)
			},
			OnCaptureRepeat: func() {
				a.startRepeatLastCapture()
			},
			OnCaptureScroll: func() {
				a.triggerScrollCapture()
			},
			OnOpenClipboard: func() {
				a.togglePanel()
			},
			OnToggleSafeBlur: func(enabled bool) {
				a.postToUI(func() {
					if a.state.SafeBlurEnabled.Peek() != enabled {
						a.state.ToggleSafeBlur()
					}
				})
			},
			OnOpenPreferences: func() {
				a.openPreferencesWindow()
			},
			OnCheckUpdates: a.checkUpdatesFromTray,
			OnQuit: func() {
				mygo.App.Quit()
			},
			OnVisibilityChanged: func(visible bool) {
				hidden := !visible
				if a.settingsSvc.Current().HideStatusBarIcon != hidden {
					_, _ = a.settingsSvc.Update(a.ctx, func(c *domain.AppSettings) {
						c.HideStatusBarIcon = hidden
					})
				}
			},
		},
	})
	if err != nil {
		log.Printf("amberclipper: 初始化菜单栏托盘失败: %v", err)
	} else {
		a.mu.Lock()
		a.trayMgr = trayMgr
		a.mu.Unlock()
	}

	// 4. 初始化全局快捷键管理器并按持久化配置注册全部默认热键。
	shortcutMgr := window.NewShortcutManager(a.opts.ShortcutBackend)
	a.mu.Lock()
	a.shortcutMgr = shortcutMgr
	a.mu.Unlock()
	a.applyShortcuts()

	// 5. 启动后台低功耗剪贴板监听与敏感凭证定时销毁调度器。
	a.monitor.Start(a.ctx)
	a.expiry.Start(a.ctx)
	a.startTrashSweeper()

	// 6. 同步更新策略：自动检查仅在用户开启且已配置更新源时生效，静默安装始终关闭。
	a.updateSvc.Apply(cfg.AutoCheckUpdates)
	a.addCleanup(a.updateSvc.Watch(func() { a.postToUI(a.syncUpdateStatus) }))
	a.postToUI(a.syncUpdateStatus)

	// 7. 已授权时预热截图管线（只枚举显示器，不截屏、不弹窗），避免首次截图明显慢于后续。
	if a.capturer != nil {
		go func() {
			if err := a.capturer.WarmUp(a.ctx); err != nil && !errors.Is(err, maccapture.ErrPermissionDenied) {
				log.Printf("amberclipper: 截图预热失败，首次截图时将重新枚举: %v", err)
			}
		}()
	}
}

/**
 * Close 优雅停止后台协程、倒计时与 OCR 任务，注销全局快捷键，
 * 安全销毁主面板、捕获遮罩、倒计时窗、全部桌面贴图、OCR 浮窗与二次标注窗，最后关闭 SQLite 数据库。
 */
func (a *amberApp) Close() {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	a.closed = true
	if a.trimTimer != nil {
		a.trimTimer.Stop()
	}
	cleanups := a.cleanups
	a.cleanups = nil
	shortcutMgr := a.shortcutMgr
	a.shortcutMgr = nil
	trayMgr := a.trayMgr
	a.trayMgr = nil
	panelCtrl := a.panelCtrl
	a.panelCtrl = nil
	prefsWin := a.prefsWin
	a.prefsWin = nil
	ocrWin := a.ocrWin
	ocrCleanups := a.ocrWinCleanups
	a.ocrWin = nil
	a.ocrWinCleanups = nil
	a.ocrState = nil
	editorWin := a.editorWin
	editorCleanups := a.editorWinCleanups
	a.editorWin = nil
	a.editorWinCleanups = nil
	a.editorState = nil
	cdCancel := a.countdownCancel
	a.countdownCancel = nil
	a.countdownGen++
	a.activeOverlayState = nil
	a.activeCountdownState = nil
	a.mu.Unlock()

	// 先取消上下文与倒计时并停止后台监听，等待所有托管后台任务退出，防止退出过程访问已关闭数据库或 UI。
	if cdCancel != nil {
		cdCancel()
	}
	a.cancel()
	if a.monitor != nil {
		a.monitor.Stop()
	}
	if a.expiry != nil {
		a.expiry.Stop()
	}
	a.bgWG.Wait()

	for _, off := range cleanups {
		if off != nil {
			off()
		}
	}
	for _, off := range ocrCleanups {
		if off != nil {
			off()
		}
	}
	for _, off := range editorCleanups {
		if off != nil {
			off()
		}
	}

	if a.captureOverlayCtrl != nil {
		a.captureOverlayCtrl.Close()
	}
	if a.countdownCtrl != nil {
		a.countdownCtrl.Close()
	}
	if a.cursorList != nil {
		a.cursorList.Close()
	}
	if a.pinMgr != nil {
		a.pinMgr.CloseAll()
	}
	if editorWin != nil {
		editorWin.Destroy()
	}
	if ocrWin != nil {
		ocrWin.Destroy()
	}
	if shortcutMgr != nil {
		shortcutMgr.UnregisterAll()
	}
	if trayMgr != nil {
		trayMgr.Destroy()
	}
	if prefsWin != nil {
		prefsWin.Destroy()
	}
	if panelCtrl != nil {
		panelCtrl.Destroy()
	}
	if a.store != nil {
		if err := a.store.Close(); err != nil {
			log.Printf("amberclipper: 关闭 SQLite 资料库失败: %v", err)
		}
	}
}

/**
 * buildUIActions 装配 UI 层与底层仓储、截图/标注/贴图/OCR 引擎、粘贴执行器、窗口控制器及系统桥接之间的完整动作回调集合。
 * @returns 完整绑定的 amberui.Actions 结构体。
 */
func (a *amberApp) buildUIActions() amberui.Actions {
	actions := amberui.Actions{
		OnPaste: a.pasteFromPanel,
		OnPasteImageFile: func(item domain.ClipItem) {
			filePath := firstLinePath(item.ContentText)
			res, err := a.paster.PasteImageFileAsImageWithOptions(a.ctx, filePath, clip.PasteOptions{
				BeforePaste: a.hidePanelWindow,
			})
			if err != nil {
				a.state.ShowToast("图片本体转换失败：" + err.Error())
				return
			}
			a.state.ShowToast(res.Message)
			if res.DegradedToCopyOnly {
				a.state.ShowPermissionGuide(amberui.PermissionGuideAccessibility)
			}
		},
		OnRevealInFinder: func(item domain.ClipItem) {
			filePath := firstLinePath(item.ContentText)
			if err := a.paster.RevealInFinder(a.ctx, filePath); err != nil {
				a.state.ShowToast("无法在访达中定位：" + err.Error())
				return
			}
			a.state.ShowToast("已在访达中显示")
		},
		OnOpenURL: func(item domain.ClipItem) {
			if err := a.paster.OpenLink(a.ctx, item.ContentText); err != nil {
				a.state.ShowToast("打开链接失败：" + err.Error())
				return
			}
			a.state.ShowToast("已在默认浏览器打开链接")
		},
		OnCopyCleanURL: func(item domain.ClipItem) {
			res, err := a.paster.CopyCleanURL(a.ctx, item.ContentText)
			if err != nil {
				a.state.ShowToast("复制纯净链接失败：" + err.Error())
				return
			}
			if res.RemovedTrackers > 0 {
				a.state.ShowToast(fmt.Sprintf("已复制纯净链接，移除 %d 个追踪参数", res.RemovedTrackers))
			} else {
				a.state.ShowToast("已复制纯净链接")
			}
		},
		OnCopyPath: func(item domain.ClipItem) {
			filePath := firstLinePath(item.ContentText)
			if _, err := a.paster.CopyAbsolutePath(a.ctx, filePath); err != nil {
				a.state.ShowToast("复制路径失败：" + err.Error())
				return
			}
			a.state.ShowToast("已复制绝对路径")
		},
		OnCopyColor: func(_ domain.ClipItem, format string, value string) {
			if strings.TrimSpace(value) == "" {
				return
			}
			if err := a.writeTextWithSelfWrite(value, true); err != nil {
				a.state.ShowToast("复制色值失败：" + err.Error())
				return
			}
			a.state.ShowToast(fmt.Sprintf("已复制 %s 色值：%s", format, value))
		},
		OnEditSave: func(item domain.ClipItem, newTitle, newContent string) {
			updated := item
			updated.Title = newTitle
			updated.ContentText = newContent
			updated.CharCount = len([]rune(newContent))
			updated.ByteSize = int64(len(newContent))
			if err := a.store.Clips().Update(a.ctx, &updated); err != nil {
				a.state.ShowToast("保存修改失败：" + err.Error())
				return
			}
			a.refreshItems()
		},
		OnDelete: func(item domain.ClipItem) {
			if err := a.store.Clips().SoftDelete(a.ctx, []int64{item.ID}, a.clock()); err != nil {
				a.state.ShowToast("删除记录失败：" + err.Error())
				return
			}
			a.state.CloseQuickLook()
			a.reloadAllData()
			a.state.ShowToast("已移入 24 小时回收站")
		},
		OnTogglePin: func(item domain.ClipItem) {
			nextPinned := !item.IsPinned
			if err := a.store.Clips().SetPinned(a.ctx, item.ID, nextPinned); err != nil {
				a.state.ShowToast("更新置顶状态失败：" + err.Error())
				return
			}
			a.refreshItems()
			if nextPinned {
				a.state.ShowToast("已置顶，免受自动清理")
			} else {
				a.state.ShowToast("已取消置顶")
			}
		},
		OnToggleSafeBlur: func(enabled bool) {
			a.mu.Lock()
			tray := a.trayMgr
			panel := a.panelCtrl
			a.mu.Unlock()
			if tray != nil && tray.SafeBlurEnabled() != enabled {
				tray.SetSafeBlur(enabled)
			}
			if panel != nil {
				panel.SetContentProtection(enabled)
			}
		},
		OnLocateInHistory: func(item domain.ClipItem) {
			idx, err := a.store.Clips().LocateHistoryIndex(a.ctx, item.ID)
			if err != nil {
				a.refreshItems()
				a.state.ShowToast("未能在完整历史中定位该条目")
				return
			}
			pageSize := domain.DefaultSearchPageSize
			offset := (idx / pageSize) * pageSize
			// 直接换到目标所在页，继续向下滚动时从该页往后追加。
			a.state.PageOffset.Set(offset)
			a.listBase = offset
			a.refreshItems()
			localIdx := idx - offset
			if localIdx >= 0 && localIdx < len(a.state.Items.Peek()) {
				a.state.SelectedIndex.Set(localIdx)
			}
			a.state.ShowToast(fmt.Sprintf("已定位至完整历史第 %d 条", idx+1))
		},
		OnResetCenter: func() {
			a.mu.Lock()
			panel := a.panelCtrl
			a.mu.Unlock()
			if panel != nil {
				panel.ResetToCenter()
			}
		},
		OnHidePanel: func() {
			a.hidePanelWindow()
		},
		OnTriggerScreenshot: func() {
			a.startRegionCapture(domain.CaptureRequest{
				Mode:          domain.CaptureModeRegion,
				HideMainPanel: a.settingsSvc.Current().HidePanelOnCapture,
			})
		},
		OnTriggerScrollCapture: func() {
			a.triggerScrollCapture()
		},
		OnTriggerAnnotate: func(item domain.ClipItem) {
			a.triggerAnnotateClipItem(item)
		},
		OnTriggerPinToScreen: func(item domain.ClipItem) {
			a.triggerPinClipItem(item)
		},
		OnTriggerOCR: func(item domain.ClipItem) {
			a.triggerOCRClipItem(item)
		},
		OnOpenAccessibilitySettings: func() {
			if err := a.bridge.OpenAccessibilitySettings(); err != nil {
				a.state.ShowToast("打开辅助功能设置失败：" + err.Error())
			}
		},
		OnOpenScreenRecordingSettings: func() {
			if err := a.bridge.OpenScreenRecordingSettings(); err != nil {
				a.state.ShowToast("打开屏幕录制设置失败：" + err.Error())
			}
		},
		OnCheckAccessibility: func() bool {
			return a.bridge.CheckAccessibility()
		},
		OnCheckScreenRecording: func() bool {
			return a.capturer.CheckScreenRecordingPermission()
		},
		OnRequestScreenRecording: func() bool {
			return a.capturer.RequestScreenRecordingPermission()
		},
		OnChooseScreenshotSaveDir: func() {
			a.chooseScreenshotSaveDir()
		},
		OnOpenDataDir: func() {
			a.openDataDir()
		},
		OnReload: func(query domain.SearchQuery) {
			a.reloadItems(query)
		},
		// PanelState.UpdateSettings 已直接通过 SettingsService.Update 持久化并触发 Subscribe 副作用，
		// 此处避免二次执行 mutate 造成布尔开关反转。
		OnUpdateSettings: nil,
	}
	a.bindManageActions(&actions)
	return actions
}

// ---------- 截图、延时、重复选区、二次标注、贴图与离线 OCR 全链路编排 ----------

/**
 * handleScreenRecordingDenied 在静默检测到未授予屏幕录制权限时拦截截图操作，
 * 弹出按需权限引导浮层而不创建空黑捕获窗。
 */
func (a *amberApp) handleScreenRecordingDenied() {
	a.mu.Lock()
	panel := a.panelCtrl
	a.mu.Unlock()
	if panel != nil && !panel.IsVisible() {
		panel.Show()
	}
	a.postToUI(func() {
		a.state.ShowPermissionGuide(amberui.PermissionGuideScreenRecording)
		a.state.ShowToast("请先授予「屏幕录制」权限以启用截图、取色与离线 OCR")
	})
}

/**
 * startRegionCapture 启动多屏区域截图或截图直出离线 OCR（req.AutoRunOCR=true）流程：
 * 静默校验权限后立即在光标所在屏幕弹出无边框全屏遮罩，同时后台抓取冻结帧，到达后定格画面。
 * @param req 屏幕捕获请求参数。
 */
func (a *amberApp) startRegionCapture(req domain.CaptureRequest) {
	if req.Mode == "" {
		req.Mode = domain.CaptureModeRegion
	}
	a.cancelDelayedCapture()

	sess, freeze, err := a.captureSvc.BeginSession(a.ctx, req)
	if err != nil {
		if errors.Is(err, maccapture.ErrPermissionDenied) {
			return
		}
		a.showPanelWithToast("启动区域截图失败：" + err.Error())
		return
	}

	notice := ""
	if req.AutoRunOCR {
		notice = "框选区域后自动执行离线 OCR 识别"
	}
	if err := a.openCaptureOverlayForSession(sess, req, notice); err != nil {
		sess.Close()
		a.showPanelWithToast("打开截图遮罩窗失败：" + err.Error())
		return
	}
	// 窗口送出后才抓帧：两者都依赖系统窗口服务，同时进行会互相拖慢，遮罩可能超出 150 ms。
	// 抓帧会排除本应用的窗口，遮罩不会出现在截图里。
	go func() {
		err := freeze()
		a.postToUI(func() { a.finishFreeze(sess, err) })
	}()
}

/**
 * trimMemoryWhenIdle 在最后一次截图或面板操作 2 秒后归还空闲内存。
 * 全屏帧与列表刷新会留下数十 MB 临时缓冲，而常驻应用空闲时几乎不触发 GC，
 * 主动归还才能守住静默内存红线；连续操作会不断顺延，避免与交互争抢 CPU。
 */
func (a *amberApp) trimMemoryWhenIdle() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return
	}
	if a.trimTimer == nil {
		a.trimTimer = time.AfterFunc(memoryTrimDelay, func() {
			// 带清理函数的窗口与位图需要两轮 GC 才真正释放像素。
			runtime.GC()
			debug.FreeOSMemory()
		})
		return
	}
	a.trimTimer.Reset(memoryTrimDelay)
}

/**
 * finishFreeze 在 UI 线程接收抓帧结果：成功则定格画面并接管键盘，失败则收起遮罩并说明原因。
 * 用户已取消或已开启新一轮截图时忽略迟到的结果。
 */
func (a *amberApp) finishFreeze(sess *capture.Session, err error) {
	a.mu.Lock()
	st := a.activeOverlayState
	a.mu.Unlock()
	if st == nil || st.Session != sess {
		return
	}
	if err != nil {
		a.closeCaptureOverlay()
		if errors.Is(err, maccapture.ErrPermissionDenied) {
			a.handleScreenRecordingDenied()
			return
		}
		a.showPanelWithToast("启动区域截图失败：" + err.Error())
		return
	}
	a.captureOverlayCtrl.Focus()
	st.FrameArrived()
}

/**
 * openCaptureOverlayForSession 将已冻结的 capture.Session 绑定为无边框全屏截图遮罩视图并展示。
 * 完整打通 9 工具标注、按 Q/吸管 9 取色直出色值卡片、↵/⌘C 复制入史、S 本地保存、R 桌面贴图、OCR 提字与 Esc 取消。
 * @param sess 已准备就绪的交互式截图会话。
 * @param req 本次捕获请求参数。
 * @param initialNotice 可选初始轻量状态提示（例如重复选区回退原因或直出 OCR 提示）。
 * @returns 打开遮罩窗时可能发生的错误。
 */
func (a *amberApp) openCaptureOverlayForSession(sess *capture.Session, req domain.CaptureRequest, initialNotice string) error {
	if sess == nil {
		return fmt.Errorf("%w: capture session is nil", domain.ErrInvalidArgument)
	}

	handleCopy := func(s *capture.Session) {
		a.commitOverlayCopy(s)
	}
	handleOCR := func(s *capture.Session) {
		a.commitOverlayOCR(s)
	}

	actions := amberui.CaptureOverlayActions{
		OnCopy: handleCopy,
		OnSave: func(s *capture.Session) {
			a.commitOverlaySave(s)
		},
		OnPin: func(s *capture.Session) {
			a.commitOverlayPin(s)
		},
		OnOCR: handleOCR,
		OnPickColor: func(_ *capture.Session, sample capture.MagnifierSample, exitAfter bool) {
			a.commitOverlayPickColor(sample, exitAfter)
		},
		OnCancel: func(_ *capture.Session) {
			a.closeCaptureOverlay()
		},
	}
	// 截图并直接离线 OCR（⌘⇧T）模式下，按 Enter/⌘C 也直接触发离线识别。
	if req.AutoRunOCR {
		actions.OnCopy = handleOCR
	}

	overlayState := amberui.NewCaptureOverlayState(sess, a.secondaryTheme, amberui.CaptureModeRegionOverlay, actions)
	overlayState.CanvasKeys = a.settingsSvc.Current().CanvasShortcuts
	if strings.TrimSpace(initialNotice) != "" {
		overlayState.StatusToast.Set(initialNotice)
	}

	content := buildCaptureOverlayContent(overlayState, req.AutoRunOCR)
	open := a.captureOverlayCtrl.OpenForDisplay
	if sess.AwaitingFrame() {
		open = a.captureOverlayCtrl.OpenInactiveForDisplay
	}
	if err := open(sess.Display(), content); err != nil {
		return err
	}

	a.mu.Lock()
	a.activeOverlayState = overlayState
	a.mu.Unlock()
	return nil
}

/**
 * commitOverlayCopy 合成当前截图选区与矢量标注，写入系统剪贴板（含防回环）、统一资料库及可选自动落盘。
 * @param sess 当前活跃截图会话。
 */
func (a *amberApp) commitOverlayCopy(sess *capture.Session) {
	if sess == nil {
		a.closeCaptureOverlay()
		return
	}
	sel, hasSel := sess.Selection()
	if !hasSel {
		return
	}
	img, err := sess.CompositeSelection(a.textRasterizer)
	if err != nil {
		a.showPanelWithToast("合成截图失败：" + err.Error())
		a.closeCaptureOverlay()
		return
	}
	displayID := sess.Display().DisplayID
	a.closeCaptureOverlay()

	res, err := a.captureSvc.CommitToClipboard(a.ctx, img, sel, displayID, capture.CommitSaveOptions{})
	if err != nil {
		a.showPanelWithToast("复制截图失败：" + err.Error())
		return
	}

	a.postToUI(func() {
		a.reloadAllData()
		if res.SavedPath != "" {
			a.state.ShowToast(fmt.Sprintf("已复制截图并自动保存至 %s", filepath.Base(res.SavedPath)))
		} else {
			a.state.ShowToast("已复制截图并存入统一历史")
		}
	})
}

/**
 * commitOverlaySave 合成当前截图选区与矢量标注并按保存偏好写入固定目录或唤起系统保存对话框。
 * 为避免屏幕保护层级遮罩挡住原生保存弹窗，先完成合成并关闭遮罩再执行落盘流程。
 * @param sess 当前活跃截图会话。
 */
func (a *amberApp) commitOverlaySave(sess *capture.Session) {
	if sess == nil {
		a.closeCaptureOverlay()
		return
	}
	if _, hasSel := sess.Selection(); !hasSel {
		return
	}
	img, err := sess.CompositeSelection(a.textRasterizer)
	if err != nil {
		a.showPanelWithToast("合成截图失败：" + err.Error())
		a.closeCaptureOverlay()
		return
	}
	format := a.settingsSvc.Current().ScreenshotFormat
	a.closeCaptureOverlay()

	runSave := func() {
		savedPath, saveErr := a.captureSvc.SaveToFile(a.ctx, img, format, "")
		if saveErr != nil {
			if errors.Is(saveErr, capture.ErrSaveCanceled) {
				a.postToUI(func() {
					a.state.ShowToast("已取消保存截图")
				})
				return
			}
			a.postToUI(func() {
				a.state.ShowToast("保存截图失败：" + saveErr.Error())
			})
			return
		}
		a.postToUI(func() {
			a.state.ShowToast("截图已保存：" + filepath.Base(savedPath))
		})
	}

	// 测试环境注入了非阻塞 SaveDialog 时同步执行以保持确定性；生产环境原生弹窗在后台协程运行以免阻塞 UI 线程。
	if a.opts.SaveDialog != nil {
		runSave()
		return
	}
	a.goBackground(runSave)
}

/**
 * commitOverlayPin 合成当前截图选区与矢量标注并直接在原选区坐标创建无边框置顶桌面贴图。
 * @param sess 当前活跃截图会话。
 */
func (a *amberApp) commitOverlayPin(sess *capture.Session) {
	if sess == nil {
		a.closeCaptureOverlay()
		return
	}
	sel, hasSel := sess.Selection()
	if !hasSel {
		return
	}
	img, err := sess.CompositeSelection(a.textRasterizer)
	if err != nil {
		a.showPanelWithToast("合成贴图失败：" + err.Error())
		a.closeCaptureOverlay()
		return
	}
	pngBytes, err := capture.EncodeImage(img, domain.ImageFormatPNG)
	if err != nil {
		a.showPanelWithToast("编码贴图失败：" + err.Error())
		a.closeCaptureOverlay()
		return
	}
	a.closeCaptureOverlay()

	b := img.Bounds()
	selCopy := sel
	_, err = a.pinMgr.PinImage(a.ctx, pngBytes, domain.PinWindowOptions{
		Title:            fmt.Sprintf("贴图 %d×%d", b.Dx(), b.Dy()),
		InitialBounds:    &selCopy,
		ShowAcrossSpaces: a.settingsSvc.Current().PinAcrossSpaces,
	})
	if err != nil {
		a.showPanelWithToast("创建桌面贴图失败：" + err.Error())
		return
	}
	a.postToUI(func() {
		a.state.ShowToast("已将截图贴到桌面")
	})
}

/**
 * commitOverlayOCR 合成当前截图选区，存入统一历史资料库并立即在后台执行离线 Vision OCR 与二维码识别，
 * 弹出无边框毛玻璃 OCR 结果窗并将识别全文自动回写至 FTS5 索引。
 * @param sess 当前活跃截图会话。
 */
func (a *amberApp) commitOverlayOCR(sess *capture.Session) {
	if sess == nil {
		a.closeCaptureOverlay()
		return
	}
	sel, hasSel := sess.Selection()
	if !hasSel {
		return
	}
	img, err := sess.CompositeSelection(a.textRasterizer)
	if err != nil {
		a.showPanelWithToast("合成 OCR 截图失败：" + err.Error())
		a.closeCaptureOverlay()
		return
	}
	displayID := sess.Display().DisplayID
	a.closeCaptureOverlay()

	committed, err := a.captureSvc.CommitToClipboard(a.ctx, img, sel, displayID, capture.CommitSaveOptions{})
	if err != nil {
		a.showPanelWithToast("保存 OCR 截图失败：" + err.Error())
		return
	}
	a.postToUI(func() {
		a.reloadAllData()
	})
	a.runOCRAsync(committed.Item, committed.ImagePNG)
}

/**
 * commitOverlayPickColor 将放大镜按 Q 或吸管 9 采集的像素色值写入系统剪贴板并直出标准 ContentTypeColor 卡片。
 * @param sample 放大镜像素采样快照。
 * @param exitAfter 为 true 时取色完成后自动关闭截图遮罩。
 */
func (a *amberApp) commitOverlayPickColor(sample capture.MagnifierSample, exitAfter bool) {
	if strings.TrimSpace(sample.Formatted) == "" {
		return
	}
	item, err := a.captureSvc.CommitPickedColor(a.ctx, sample.Formatted)
	if err != nil {
		a.postToUI(func() {
			a.state.ShowToast("像素取色失败：" + err.Error())
		})
		return
	}
	if exitAfter {
		a.closeCaptureOverlay()
	}
	a.postToUI(func() {
		a.reloadAllData()
		a.state.ShowToast(fmt.Sprintf("已取色 %s 并存入色值卡片", item.ContentText))
	})
}

/**
 * closeCaptureOverlay 安全关闭当前活跃的捕获叠加窗与会话状态。
 */
func (a *amberApp) closeCaptureOverlay() {
	a.mu.Lock()
	st := a.activeOverlayState
	a.activeOverlayState = nil
	a.mu.Unlock()
	if st != nil && st.Session != nil {
		st.Session.Close()
	}
	if a.captureOverlayCtrl != nil {
		a.captureOverlayCtrl.Close()
	}
	if st != nil {
		a.trimMemoryWhenIdle()
	}
}

/**
 * startDelayedCapture 启动 3 秒或 5 秒延时截图流程：
 * 静默检查权限后在光标所在显示器右上角弹出无边框毛玻璃倒计时胶囊小窗（支持取消），
 * 倒计时归零瞬间先销毁胶囊小窗再切回 UI 主线程进入标准冻结遮罩选区。
 * @param seconds 倒计时总秒数（默认 3 秒）。
 */
func (a *amberApp) startDelayedCapture(seconds int) {
	if !a.capturer.CheckScreenRecordingPermission() {
		a.handleScreenRecordingDenied()
		return
	}
	if seconds <= 0 {
		seconds = 3
	}

	a.cancelDelayedCapture()
	a.closeCaptureOverlay()
	if a.settingsSvc.Current().HidePanelOnCapture {
		a.hidePanelWindow()
	}

	targetDisplay, err := a.resolveCursorDisplay()
	if err != nil {
		a.showPanelWithToast("未检测到可用显示器：" + err.Error())
		return
	}

	cdCtx, cdCancel := context.WithCancel(a.ctx)
	cdState := amberui.NewCountdownOverlayState(seconds, a.secondaryTheme, func() {
		a.cancelDelayedCapture()
	})

	a.mu.Lock()
	a.countdownGen++
	myGen := a.countdownGen
	a.countdownCancel = cdCancel
	a.activeCountdownState = cdState
	a.mu.Unlock()

	a.countdownCtrl.Show(targetDisplay, ui.View(amberui.CountdownOverlayView(cdState)))

	a.goBackground(func() {
		defer cdCancel()

		step := a.opts.CountdownTickInterval
		if step <= 0 {
			step = time.Second
		}
		for rem := seconds; rem > 0; rem-- {
			curRem := rem
			a.postToUI(func() {
				cdState.SetSeconds(curRem)
			})
			timer := time.NewTimer(step)
			select {
			case <-cdCtx.Done():
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				return
			case <-timer.C:
			}
		}

		// 归零瞬间立即销毁倒计时胶囊小窗，防止其被截入画面，再进入标准区域冻结遮罩。
		if cdCtx.Err() != nil {
			return
		}
		a.closeCountdownOverlayOnly(myGen)
		a.postToUI(func() {
			a.mu.Lock()
			stillValid := !a.closed && a.countdownGen == myGen
			a.mu.Unlock()
			if !stillValid {
				return
			}
			a.startRegionCapture(domain.CaptureRequest{
				Mode:          delayCaptureMode(seconds),
				HideMainPanel: a.settingsSvc.Current().HidePanelOnCapture,
			})
		})
	})
}

/**
 * cancelDelayedCapture 中止进行中的延时截图倒计时并立即关闭倒计时胶囊小窗。
 */
func (a *amberApp) cancelDelayedCapture() {
	a.mu.Lock()
	cancelFn := a.countdownCancel
	a.countdownCancel = nil
	a.countdownGen++
	a.activeCountdownState = nil
	a.mu.Unlock()

	if cancelFn != nil {
		cancelFn()
	}
	if a.countdownCtrl != nil {
		a.countdownCtrl.Close()
	}
}

/**
 * closeCountdownOverlayOnly 仅在指定代次匹配时清理倒计时胶囊窗口状态，供倒计时自然归零准备抓帧前调用。
 */
func (a *amberApp) closeCountdownOverlayOnly(targetGen uint64) {
	a.mu.Lock()
	if a.countdownGen != targetGen {
		a.mu.Unlock()
		return
	}
	a.countdownCancel = nil
	a.activeCountdownState = nil
	a.mu.Unlock()
	if a.countdownCtrl != nil {
		a.countdownCtrl.Close()
	}
}

/**
 * startRepeatLastCapture 执行重复上次区域截图（⌘⇧D / 托盘）：
 * 静默校验权限后调用 captureSvc.RepeatLastCapture 直接按原区域出图并写入剪贴板与统一资料库；
 * 若上次选区缺失、外接屏已断开或坐标越界，平滑回退为普通区域截图遮罩并展示轻量 Toast 提示。
 */
func (a *amberApp) startRepeatLastCapture() {
	a.cancelDelayedCapture()

	res, err := a.captureSvc.RepeatLastCapture(a.ctx)
	if err != nil {
		if errors.Is(err, maccapture.ErrPermissionDenied) || errors.Is(err, errOverlayHandedOff) {
			return
		}
		a.showPanelWithToast("重复上次截图失败：" + err.Error())
		return
	}

	a.postToUI(func() {
		a.reloadAllData()
		if res.SavedPath != "" {
			a.state.ShowToast(fmt.Sprintf("已重复上次区域截图（%d×%d）并自动保存", res.Width, res.Height))
		} else {
			a.state.ShowToast(fmt.Sprintf("已重复上次区域截图（%d×%d）并复制到剪贴板", res.Width, res.Height))
		}
	})
}

/**
 * triggerScrollCapture 响应滚动长截图入口（⌥C / 托盘 / 胶囊条），给出清晰的 P1 阶段启用轻提示。
 */
func (a *amberApp) triggerScrollCapture() {
	a.postToUI(func() {
		a.state.ShowToast("滚动长截图将在 P1 阶段启用，当前可使用区域、延时与重复截图")
	})
}

/**
 * triggerAnnotateClipItem 读取历史图片卡片的本地原图，在无边框毛玻璃浮窗中打开二次矢量标注画布。
 * 保存支持「覆盖原卡片」「另存为新记录」与一键「贴图」。
 * @param item 需要二次标注的历史图片条目。
 */
func (a *amberApp) triggerAnnotateClipItem(item domain.ClipItem) {
	imgPath := strings.TrimSpace(item.MediaOriginalPath)
	if imgPath == "" {
		imgPath = strings.TrimSpace(item.MediaThumbPath)
	}
	if imgPath == "" {
		a.state.ShowToast("无法打开二次标注：该条目缺少本地图片文件")
		return
	}
	raw, err := os.ReadFile(imgPath)
	if err != nil {
		a.state.ShowToast("读取历史图片失败：" + err.Error())
		return
	}
	if err := a.openImageEditor(item, raw, ""); err != nil {
		a.state.ShowToast("打开图片二次标注画布失败：" + err.Error())
	}
}

/**
 * openPinSecondaryEditor 响应桌面贴图悬浮微条「编辑」动作，加载贴图原图进入二次标注画布，
 * 保存后同步调用 pinMgr.UpdatePinImage 实时刷新原贴图窗口，并按用户选择覆盖原历史卡片或另存为新记录。
 * @param info 触发编辑的贴图窗口快照。
 * @param pngData 贴图当前持有的图像字节流。
 */
func (a *amberApp) openPinSecondaryEditor(info domain.PinWindowInfo, pngData []byte) {
	var originalItem domain.ClipItem
	if info.ClipItemID > 0 {
		if fetched, err := a.store.Clips().GetByID(a.ctx, info.ClipItemID); err == nil && fetched != nil {
			originalItem = *fetched
		}
	}

	raw := pngData
	if len(raw) == 0 && strings.TrimSpace(originalItem.MediaOriginalPath) != "" {
		if diskBytes, err := os.ReadFile(originalItem.MediaOriginalPath); err == nil {
			raw = diskBytes
		}
	}
	if len(raw) == 0 {
		a.showPanelWithToast("仅图片贴图支持进入矢量二次标注画布")
		return
	}
	if err := a.openImageEditor(originalItem, raw, info.PinID); err != nil {
		a.showPanelWithToast("打开贴图二次标注画布失败：" + err.Error())
	}
}

/**
 * openImageEditor 在无边框毛玻璃二级浮窗中打开历史图片或贴图的矢量二次标注画布（CaptureModeImageEditor）。
 * @param originalItem 关联的历史图片条目（非历史来源贴图可为零值）。
 * @param imgBytes 待标注图像的原始字节流。
 * @param pinID 关联的桌面贴图标识（非空时保存动作同步热更新该贴图窗口）。
 * @returns 解码或建窗失败时返回错误。
 */
func (a *amberApp) openImageEditor(originalItem domain.ClipItem, imgBytes []byte, pinID string) error {
	frame, err := decodeImageToNRGBA(imgBytes)
	if err != nil {
		return err
	}
	b := frame.Bounds()
	w, h := b.Dx(), b.Dy()
	disp := maccapture.DisplayInfo{
		DisplayID:     "image-editor",
		Label:         "图片二次标注",
		LogicalBounds: maccapture.ScreenRect{X: 0, Y: 0, Width: float64(w), Height: float64(h)},
		PixelWidth:    w,
		PixelHeight:   h,
		ScaleFactor:   1.0,
		IsPrimary:     true,
	}
	sess := capture.NewSession(disp, frame, nil, a.captureSvc)

	saveEdited := func(s *capture.Session, overwrite bool) {
		if s == nil {
			a.closeImageEditorWindow()
			return
		}
		img, compErr := s.CompositeSelection(a.textRasterizer)
		if compErr != nil {
			a.showPanelWithToast("合成二次标注失败：" + compErr.Error())
			return
		}
		newPNG, encErr := capture.EncodeImage(img, domain.ImageFormatPNG)
		if encErr != nil {
			a.showPanelWithToast("编码二次标注图像失败：" + encErr.Error())
			return
		}

		if pinID != "" {
			if updErr := a.pinMgr.UpdatePinImage(a.ctx, pinID, newPNG); updErr != nil {
				log.Printf("amberclipper: 同步刷新贴图 %s 图像失败: %v", pinID, updErr)
			}
		}

		// 若贴图不关联历史卡片且用户选择覆盖，自动转为另存为新历史记录以保留成果。
		effectiveOverwrite := overwrite && originalItem.ID > 0
		if _, saveErr := a.captureSvc.CommitEditedClipItem(a.ctx, originalItem, img, effectiveOverwrite); saveErr != nil {
			a.showPanelWithToast("保存二次标注记录失败：" + saveErr.Error())
			return
		}
		a.closeImageEditorWindow()

		a.postToUI(func() {
			a.reloadAllData()
			if effectiveOverwrite {
				if pinID != "" {
					a.state.ShowToast("已实时更新桌面贴图并覆盖原历史卡片")
				} else {
					a.state.ShowToast("已保存二次标注并覆盖原卡片")
				}
			} else {
				if pinID != "" {
					a.state.ShowToast("已实时更新桌面贴图并另存为新历史记录")
				} else {
					a.state.ShowToast("已另存为新的历史图片记录")
				}
			}
		})
	}

	editorState := amberui.NewCaptureOverlayState(sess, a.secondaryTheme, amberui.CaptureModeImageEditor, amberui.CaptureOverlayActions{
		OnOverwriteOriginal: func(s *capture.Session) {
			saveEdited(s, true)
		},
		OnSaveAsNew: func(s *capture.Session) {
			saveEdited(s, false)
		},
		OnPin: func(s *capture.Session) {
			if s == nil {
				a.closeImageEditorWindow()
				return
			}
			img, compErr := s.CompositeSelection(a.textRasterizer)
			if compErr != nil {
				a.showPanelWithToast("合成贴图失败：" + compErr.Error())
				return
			}
			newPNG, encErr := capture.EncodeImage(img, domain.ImageFormatPNG)
			if encErr != nil {
				a.showPanelWithToast("编码贴图失败：" + encErr.Error())
				return
			}
			if pinID != "" {
				if updErr := a.pinMgr.UpdatePinImage(a.ctx, pinID, newPNG); updErr != nil {
					a.showPanelWithToast("刷新桌面贴图失败：" + updErr.Error())
					return
				}
			} else {
				title := strings.TrimSpace(originalItem.Title)
				if title == "" {
					title = fmt.Sprintf("贴图 %d×%d", w, h)
				}
				if _, pinErr := a.pinMgr.PinImage(a.ctx, newPNG, domain.PinWindowOptions{
					Title:            title,
					ShowAcrossSpaces: a.settingsSvc.Current().PinAcrossSpaces,
				}); pinErr != nil {
					a.showPanelWithToast("创建桌面贴图失败：" + pinErr.Error())
					return
				}
			}
			a.closeImageEditorWindow()
			a.postToUI(func() {
				a.state.ShowToast("已将二次标注结果贴到桌面")
			})
		},
		OnOCR: func(s *capture.Session) {
			if s == nil {
				a.closeImageEditorWindow()
				return
			}
			img, compErr := s.CompositeSelection(a.textRasterizer)
			if compErr != nil {
				a.showPanelWithToast("合成 OCR 图像失败：" + compErr.Error())
				return
			}
			newPNG, encErr := capture.EncodeImage(img, domain.ImageFormatPNG)
			if encErr != nil {
				a.showPanelWithToast("编码 OCR 图像失败：" + encErr.Error())
				return
			}
			a.closeImageEditorWindow()
			a.runOCRAsync(originalItem, newPNG)
		},
		OnPickColor: func(_ *capture.Session, sample capture.MagnifierSample, _ bool) {
			a.commitOverlayPickColor(sample, false)
		},
		OnCancel: func(_ *capture.Session) {
			a.closeImageEditorWindow()
		},
	})

	editorState.CanvasKeys = a.settingsSvc.Current().CanvasShortcuts

	a.closeImageEditorWindow()

	winW := clampInt(w+80, 720, 1120)
	winH := clampInt(h+140, 520, 780)
	opts := window.NewFloatingSheetOptions(
		"AmberClipper · 图片二次标注",
		winW,
		winH,
		680,
		480,
		vibrancyForTheme(a.currentTheme().Dark),
		ui.View(amberui.CaptureOverlayView(editorState)),
	)
	win := a.createFloatingWindow(opts)
	var cleanups []func()
	if off := win.OnClose(func(_ bool) bool {
		a.mu.Lock()
		if a.editorWin == win {
			a.editorWin = nil
			a.editorState = nil
			a.editorWinCleanups = nil
		}
		a.mu.Unlock()
		return false
	}); off != nil {
		cleanups = append(cleanups, off)
	}

	a.mu.Lock()
	a.editorWin = win
	a.editorState = editorState
	a.editorWinCleanups = cleanups
	a.mu.Unlock()

	win.Show()
	win.Focus()
	return nil
}

/**
 * closeImageEditorWindow 安全销毁当前打开的历史图片二次标注浮窗。
 */
func (a *amberApp) closeImageEditorWindow() {
	a.mu.Lock()
	win := a.editorWin
	st := a.editorState
	cleanups := a.editorWinCleanups
	a.editorWin = nil
	a.editorState = nil
	a.editorWinCleanups = nil
	a.mu.Unlock()

	if st != nil && st.Session != nil {
		st.Session.Close()
	}
	for _, off := range cleanups {
		if off != nil {
			off()
		}
	}
	if win != nil {
		win.Destroy()
	}
}

/**
 * triggerPinClipItem 将剪贴板历史条目（图片或文本/代码/色值）创建为桌面无边框置顶悬浮贴图。
 * @param item 待贴图的剪贴板历史记录。
 */
func (a *amberApp) triggerPinClipItem(item domain.ClipItem) {
	info, err := a.pinMgr.PinClipItem(a.ctx, item, domain.PinWindowOptions{
		ShowAcrossSpaces: a.settingsSvc.Current().PinAcrossSpaces,
	})
	if err != nil {
		a.state.ShowToast("创建桌面贴图失败：" + err.Error())
		return
	}
	a.state.ShowToast(fmt.Sprintf("已创建桌面贴图（%s）", info.PinID))
}

/**
 * handlePinCopy 响应贴图悬浮微条「复制」动作，经防回环标记将贴图图像或文本写入系统剪贴板并 Toast 提示。
 * @param info 贴图窗口状态快照。
 * @param payload 贴图携带的图像 PNG 字节流或文本字节流。
 */
func (a *amberApp) handlePinCopy(info domain.PinWindowInfo, payload []byte) {
	if info.ContentType == domain.ContentTypeImage && len(payload) > 0 {
		hash := clip.ComputeContentHash(domain.ContentTypeImage, "", "", payload, nil)
		a.monitor.MarkSelfWrite(0, hash)
		if err := a.bridge.WriteImagePNG(payload); err != nil {
			a.postToUI(func() {
				a.state.ShowToast("复制贴图失败：" + err.Error())
			})
			return
		}
		a.monitor.MarkSelfWrite(a.bridge.PasteboardChangeCount(), hash)
		a.postToUI(func() {
			a.state.ShowToast("已复制贴图到剪贴板")
		})
		return
	}

	text := string(payload)
	if strings.TrimSpace(text) == "" && info.ClipItemID > 0 {
		if item, err := a.store.Clips().GetByID(a.ctx, info.ClipItemID); err == nil && item != nil {
			text = item.ContentText
		}
	}
	if strings.TrimSpace(text) != "" {
		if err := a.writeTextWithSelfWrite(text, true); err != nil {
			a.postToUI(func() {
				a.state.ShowToast("复制贴图文本失败：" + err.Error())
			})
			return
		}
		a.postToUI(func() {
			a.state.ShowToast("已复制贴图文本到剪贴板")
		})
	}
}

/**
 * triggerOCRClipItem 对历史图片卡片发起系统原生离线 Vision OCR 与二维码解析。
 * @param item 待识别的历史图片记录。
 */
func (a *amberApp) triggerOCRClipItem(item domain.ClipItem) {
	a.runOCRAsync(item, nil)
}

/**
 * runOCRAsync 打开或复用无边框毛玻璃 OCR 结果浮窗并进入加载态，
 * 在后台 goroutine 调用 ocrSvc.AnalyzeClipItem 执行纯本地识别与 SQLite FTS5 回写，
 * 完成后经由 postToUI 安全切回 UI 主线程更新结果窗与主面板列表（呈现「已 OCR」状态）。
 * @param item 关联的剪贴板/截图记录。
 * @param imageBytes 可选内存图像字节流（为空时自动从 item.MediaOriginalPath 读取）。
 */
func (a *amberApp) runOCRAsync(item domain.ClipItem, imageBytes []byte) {
	ocrWin, ocrState := a.ensureOCRWindow()
	reqGen := a.ocrReqSeq.Add(1)

	a.postToUI(func() {
		ocrState.SetLoading(true)
	})
	if ocrWin != nil {
		ocrWin.Show()
		ocrWin.Focus()
	}

	autoOpen := a.settingsSvc.Current().QRCodeAutoOpenURL
	a.goBackground(func() {
		res, err := a.ocrSvc.AnalyzeClipItem(a.ctx, item, ocr.AnalyzeOptions{
			AutoOpenURL: autoOpen,
			ImageBytes:  imageBytes,
		})
		if a.ctx.Err() != nil || a.ocrReqSeq.Load() != reqGen {
			return
		}

		a.postToUI(func() {
			if a.ocrReqSeq.Load() != reqGen {
				return
			}
			if err != nil {
				ocrState.SetError("离线识别失败：" + err.Error())
				a.state.ShowToast("离线 OCR 识别失败：" + err.Error())
				return
			}
			ocrState.SetAnalysis(res)
			if res.UpdatedClipID > 0 {
				a.reloadAllData()
				// 若当前空格速览正展示同一条目，同步更新速览快照中的 OCRText。
				if ql := a.state.QuickLookItem.Peek(); ql != nil && ql.ID == res.UpdatedClipID {
					updatedQL := *ql
					updatedQL.OCRText = res.OCR.FullText
					a.state.QuickLookItem.Set(&updatedQL)
				}
			}
			switch {
			case len(res.QRCodes) > 0 && strings.TrimSpace(res.OCR.FullText) != "":
				a.state.ShowToast(fmt.Sprintf("离线识别完成：已提取文字与 %d 个二维码", len(res.QRCodes)))
			case len(res.QRCodes) > 0:
				a.state.ShowToast(fmt.Sprintf("离线识别完成：检出 %d 个二维码", len(res.QRCodes)))
			case strings.TrimSpace(res.OCR.FullText) != "":
				a.state.ShowToast("离线 OCR 识别完成，已写入全文检索索引")
			default:
				a.state.ShowToast("离线识别完成，未检出文字或二维码")
			}
		})
	})
}

/**
 * ensureOCRWindow 按需懒创建并复用无边框毛玻璃 OCR 与二维码结果浮窗。
 * 窗口关闭时转为隐藏以便后续识别极速复用。
 * @returns 复用的原生窗口句柄与响应式 OCRWindowState。
 */
func (a *amberApp) ensureOCRWindow() (window.NativeWindow, *amberui.OCRWindowState) {
	a.mu.Lock()
	if a.ocrWin != nil && a.ocrState != nil {
		win, st := a.ocrWin, a.ocrState
		a.mu.Unlock()
		return win, st
	}
	a.mu.Unlock()

	ocrState := amberui.NewOCRWindowState(a.secondaryTheme, amberui.OCRWindowActions{
		OnCopyText: func(text string) {
			if strings.TrimSpace(text) == "" {
				return
			}
			if err := a.writeTextWithSelfWrite(text, true); err != nil {
				a.postToUI(func() {
					a.state.ShowToast("复制识别文本失败：" + err.Error())
				})
				return
			}
			a.postToUI(func() {
				a.state.ShowToast("已复制识别文本到剪贴板")
			})
		},
		OnSaveAsTextCard: func(text string) {
			a.saveOCRTextAsClipCard(text)
		},
		OnOpenURL: func(rawURL string) {
			if !ocr.IsSafeHTTPURL(rawURL) {
				a.postToUI(func() {
					a.state.ShowToast("已拦截非 http/https 协议链接")
				})
				return
			}
			if err := a.bridge.OpenURL(rawURL); err != nil {
				a.postToUI(func() {
					a.state.ShowToast("打开二维码链接失败：" + err.Error())
				})
				return
			}
			a.postToUI(func() {
				a.state.ShowToast("已在默认浏览器打开二维码链接")
			})
		},
		OnClose: func() {
			a.hideOCRWindow()
		},
	})

	opts := window.NewFloatingSheetOptions(
		"AmberClipper · 离线文字与二维码识别",
		640,
		560,
		520,
		420,
		vibrancyForTheme(a.currentTheme().Dark),
		ui.View(amberui.OCRWindowView(ocrState)),
	)
	win := a.createFloatingWindow(opts)
	var cleanups []func()
	if off := win.OnClose(func(quitting bool) bool {
		if quitting {
			return false
		}
		win.Hide()
		return true
	}); off != nil {
		cleanups = append(cleanups, off)
	}

	a.mu.Lock()
	if a.ocrWin != nil && a.ocrState != nil {
		existingWin, existingState := a.ocrWin, a.ocrState
		a.mu.Unlock()
		for _, off := range cleanups {
			if off != nil {
				off()
			}
		}
		win.Destroy()
		return existingWin, existingState
	}
	a.ocrWin = win
	a.ocrState = ocrState
	a.ocrWinCleanups = cleanups
	a.mu.Unlock()
	return win, ocrState
}

/**
 * hideOCRWindow 隐藏可复用的离线 OCR 结果浮窗。
 */
func (a *amberApp) hideOCRWindow() {
	a.mu.Lock()
	win := a.ocrWin
	a.mu.Unlock()
	if win != nil {
		win.Hide()
	}
}

/**
 * saveOCRTextAsClipCard 将 OCR 识别或人工校对后的文本经 store.Clips().UpsertByHash 存入统一资料库作为纯文本卡片，
 * 并立即刷新主面板列表。
 * @param text 待入库的识别文本内容。
 */
func (a *amberApp) saveOCRTextAsClipCard(text string) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		a.postToUI(func() {
			a.state.ShowToast("识别文本为空，未创建纯文本卡片")
		})
		return
	}

	now := a.clock()
	hash := clip.ComputeContentHash(domain.ContentTypeText, text, "", nil, nil)
	card := domain.ClipItem{
		ContentType:    domain.ContentTypeText,
		Title:          firstLineSummary(text, "OCR 识别文本"),
		ContentText:    text,
		ContentHash:    hash,
		SourceApp:      capture.DefaultSourceApp,
		SourceBundleID: capture.DefaultSourceBundleID,
		SourceType:     domain.SourceTypeSystemCopy,
		CharCount:      len([]rune(text)),
		ByteSize:       int64(len(text)),
		CreatedAt:      now,
		LastCopiedAt:   now,
	}
	if _, err := a.store.Clips().UpsertByHash(a.ctx, &card); err != nil {
		a.postToUI(func() {
			a.state.ShowToast("存为纯文本卡片失败：" + err.Error())
		})
		return
	}
	a.postToUI(func() {
		a.reloadAllData()
		a.state.ShowToast("已将识别文本存为纯文本卡片")
	})
}

/**
 * chooseScreenshotSaveDir 调用系统目录选择器或注入的 OpenDirDialog 更新 ScreenshotSaveDir 配置。
 */
func (a *amberApp) chooseScreenshotSaveDir() {
	picker := a.opts.OpenDirDialog
	isCustom := picker != nil
	if picker == nil {
		picker = a.defaultOpenDirDialog
	}

	runPick := func() {
		chosen, err := picker()
		if err != nil {
			a.postToUI(func() {
				a.state.ShowToast("选择截图保存目录失败：" + err.Error())
			})
			return
		}
		dir := strings.TrimSpace(chosen)
		if dir == "" {
			return
		}
		updated, err := a.settingsSvc.Update(a.ctx, func(cfg *domain.AppSettings) {
			cfg.ScreenshotSaveDir = dir
		})
		if err != nil {
			a.postToUI(func() {
				a.state.ShowToast("保存目录配置更新失败：" + err.Error())
			})
			return
		}
		a.postToUI(func() {
			a.state.SyncFromSettings(updated)
			a.state.ShowToast("已更新截图默认保存目录")
		})
	}

	if isCustom {
		runPick()
		return
	}
	a.goBackground(runPick)
}

/**
 * openDataDir 在 macOS 访达中打开当前应用的本地数据目录（包含 SQLite 资料库与媒体缩略图）。
 */
func (a *amberApp) openDataDir() {
	if err := a.bridge.RevealInFinder(a.dataDir); err != nil {
		a.state.ShowToast("打开本地数据目录失败：" + err.Error())
		return
	}
	a.state.ShowToast("已在访达中打开本地数据目录")
}

// ---------- 事件订阅、数据刷新与辅助方法 ----------

/**
 * handleClipboardItemCaptured 响应剪贴板监听引擎在后台协程中捕获的新增或去重刷新记录：
 * 1. 若为敏感凭证，向销毁调度器登记最近到期时间以精准唤醒；
 * 2. 执行保留条数与保留天数清理策略（置顶与分组条目受保护）；
 * 3. 经由 postToUI 安全切回 UI 线程刷新列表与高频来源统计。
 * @param ev 剪贴板采集变更事件。
 */
func (a *amberApp) handleClipboardItemCaptured(ev clip.ChangeEvent) {
	if ev.Item.IsSecret && ev.Item.ExpiresAt != nil && a.expiry != nil {
		a.expiry.NotifyNextExpiry(*ev.Item.ExpiresAt)
	}

	cfg := a.settingsSvc.Current()
	if _, err := a.store.Clips().EnforceRetention(a.ctx, cfg.RetentionCount, cfg.RetentionDays, a.clock()); err != nil {
		log.Printf("amberclipper: 执行保留策略清理失败: %v", err)
	}

	a.postToUI(func() {
		a.reloadAllData()
	})
}

/**
 * handleSettingsChanged 统一处理 settings.Service 持久化后的运行期副作用同步，
 * 涵盖窗口不透明度、边缘吸附、安全模糊与防录屏、贴图跨全屏空间、四套主题与二级浮窗刷新、
 * 托盘图标显隐、开机自启、保留策略与快捷键更新。
 * @param cfg 最新生效的应用偏好设置快照。
 */
func (a *amberApp) handleSettingsChanged(cfg domain.AppSettings) {
	a.mu.Lock()
	prev := a.prevSettings.Clone()
	a.prevSettings = cfg.Clone()
	panel := a.panelCtrl
	tray := a.trayMgr
	a.mu.Unlock()

	if panel != nil {
		if cfg.PanelOpacity != prev.PanelOpacity {
			panel.SetOpacity(float64(cfg.PanelOpacity) / 100.0)
		}
		if cfg.EdgeSnapEnabled != prev.EdgeSnapEnabled {
			panel.SetAutoSnapEnabled(cfg.EdgeSnapEnabled)
		}
		if cfg.SafeBlurEnabled != prev.SafeBlurEnabled {
			panel.SetContentProtection(cfg.SafeBlurEnabled)
		}
	}
	if cfg.SafeBlurEnabled != prev.SafeBlurEnabled {
		a.cursorList.SetContentProtection(cfg.SafeBlurEnabled)
	}
	if cfg.AutoCheckUpdates != prev.AutoCheckUpdates {
		a.updateSvc.Apply(cfg.AutoCheckUpdates)
		a.postToUI(a.syncUpdateStatus)
	}

	if cfg.PinAcrossSpaces != prev.PinAcrossSpaces && a.pinMgr != nil {
		a.pinMgr.SetAcrossSpaces(cfg.PinAcrossSpaces)
	}

	if cfg.ThemePack != prev.ThemePack || cfg.AppearanceMode != prev.AppearanceMode || cfg.PanelOpacity != prev.PanelOpacity {
		dark := a.systemDark.Load()
		nextTheme := a.currentTheme()
		if a.pinMgr != nil {
			a.pinMgr.RefreshTheme(nextTheme)
		}
		a.postToUI(func() {
			if a.secondaryTheme != nil {
				a.secondaryTheme.Set(nextTheme)
			}
			a.syncWindowVibrancies(dark)
		})
	}

	if tray != nil {
		if cfg.SafeBlurEnabled != prev.SafeBlurEnabled && tray.SafeBlurEnabled() != cfg.SafeBlurEnabled {
			tray.SetSafeBlur(cfg.SafeBlurEnabled)
		}
		if cfg.HideStatusBarIcon != prev.HideStatusBarIcon && tray.IsHidden() != cfg.HideStatusBarIcon {
			tray.SetHidden(cfg.HideStatusBarIcon)
			if cfg.HideStatusBarIcon {
				shortcutLabel := cfg.GlobalShortcuts[domain.ShortcutTogglePanel]
				a.postToUI(func() {
					a.state.ShowToast(window.HideStatusIconNotice(shortcutLabel))
				})
			}
		}
	}

	if cfg.LaunchAtLogin != prev.LaunchAtLogin {
		setter := a.opts.SetOpenAtLogin
		if setter == nil {
			setter = mygo.App.SetOpenAtLogin
		}
		if err := setter(cfg.LaunchAtLogin); err != nil {
			log.Printf("amberclipper: 更新开机自启状态失败: %v", err)
			a.postToUI(func() {
				a.state.ShowToast("更新开机自启失败（打包为 .app 应用后可用）")
			})
		}
	}

	if cfg.RetentionCount != prev.RetentionCount || cfg.RetentionDays != prev.RetentionDays {
		if res, err := a.store.Clips().EnforceRetention(a.ctx, cfg.RetentionCount, cfg.RetentionDays, a.clock()); err == nil && res.Count > 0 {
			a.postToUI(func() {
				a.reloadAllData()
			})
		}
	}

	if !shortcutsEqual(cfg.GlobalShortcuts, prev.GlobalShortcuts) || !slices.Equal(cfg.ItemShortcuts, prev.ItemShortcuts) {
		a.applyShortcuts()
		a.postToUI(a.syncBoundItems)
	}
}

/**
 * handlePanelDockStateChange 响应主面板停靠位置、布局模式或窗口尺寸变化，
 * 同步更新 UI 排版模式并将最新窗口几何持久化到 settings.Service。
 * @param snap 主面板最新的停靠快照。
 */
func (a *amberApp) handlePanelDockStateChange(snap window.DockSnapshot) {
	a.postToUI(func() {
		a.state.SetDockEdge(snap.Edge)
	})

	nextGeom := dockSnapshotToGeometry(snap)
	cur := a.settingsSvc.Current()
	if cur.DockEdge == domain.DockEdge(snap.Edge) && cur.WindowGeometry == nextGeom {
		return
	}
	_, err := a.settingsSvc.Update(a.ctx, func(cfg *domain.AppSettings) {
		cfg.DockEdge = domain.DockEdge(snap.Edge)
		cfg.WindowGeometry = nextGeom
	})
	if err != nil {
		log.Printf("amberclipper: 持久化窗口停靠位置失败: %v", err)
	}
}

/**
 * handlePanelSnapPreview 将四边 24px 吸附热区预览状态切回 UI 线程展示轻量提示。
 * @param preview 当前吸附预览描述。
 */
func (a *amberApp) handlePanelSnapPreview(preview window.SnapPreview) {
	text := ""
	if preview.Active {
		text = snapPreviewMessage(preview.Edge)
	}
	a.postToUI(func() {
		a.state.SnapPreviewText.Set(text)
	})
}

/**
 * reloadAllData 在 UI 主线程同步刷新分组列表、高频来源前 6 与当前筛选页历史记录。
 */
func (a *amberApp) reloadAllData() {
	if boards, err := a.store.Clips().ListPinboards(a.ctx); err == nil {
		a.state.SetPinboards(boards)
	}
	if topApps, err := a.store.Clips().TopSourceApps(a.ctx, 6); err == nil {
		a.state.SetTopSourceApps(topApps)
	}
	a.syncBoundItems()
	a.refreshItems()
}

/**
 * reloadItems 按给定查询参数检索统一资料库并刷新主面板条目与分页状态。
 * 支持 120 条分页懒加载：当 Offset > 0 时将下一页追加到已有列表末尾，否则替换首屏数据。
 * @param query 检索与筛选参数。
 */
func (a *amberApp) reloadItems(query domain.SearchQuery) {
	res, err := a.store.Clips().Search(a.ctx, query)
	if err != nil {
		log.Printf("amberclipper: 检索历史记录失败: %v", err)
		return
	}
	if query.Offset > 0 {
		existing := a.state.Items.Peek()
		merged := make([]domain.ClipItem, 0, len(existing)+len(res.Items))
		merged = append(merged, existing...)
		merged = append(merged, res.Items...)
		a.state.SetItems(merged, res.Total)
		return
	}
	a.listBase = 0
	a.state.SetItems(res.Items, res.Total)
}

/**
 * postToUI 将来自后台 goroutine 的状态更新安全投递至 UI 主线程执行，
 * 严格遵守 MyGo 原生 UI 线程安全规范，禁止在后台协程中直接写入 ui.Signal。
 * @param fn 需要在 UI 主线程执行的状态写入回调。
 */
func (a *amberApp) postToUI(fn func()) {
	if fn == nil {
		return
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	panel := a.panelCtrl
	ocrWin := a.ocrWin
	a.mu.Unlock()

	if a.opts.UIDispatch != nil {
		a.opts.UIDispatch(fn)
		return
	}
	if panel != nil {
		panel.UpdateUI(fn)
		return
	}
	if ocrWin != nil {
		ocrWin.Update(fn)
		return
	}
	fn()
}

/**
 * goBackground 启动受 bgWG 生命周期托管的后台协程，确保 Close() 可安全等待退出避免竞态。
 * @param fn 后台任务执行函数。
 */
func (a *amberApp) goBackground(fn func()) {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	a.bgWG.Add(1)
	a.mu.Unlock()

	go func() {
		defer a.bgWG.Done()
		fn()
	}()
}

/**
 * togglePanel 切换剪切板主面板显隐状态。
 */
func (a *amberApp) togglePanel() {
	a.mu.Lock()
	panel := a.panelCtrl
	a.mu.Unlock()
	if panel != nil {
		panel.Toggle()
	}
}

/**
 * hidePanelWindow 隐藏剪切板主面板窗口并归还焦点给原前台应用。
 */
func (a *amberApp) hidePanelWindow() {
	a.mu.Lock()
	panel := a.panelCtrl
	a.mu.Unlock()
	if panel != nil {
		panel.Hide()
	}
}

/**
 * showPanelWithToast 呼出主面板并在顶部展示轻量提示横幅。
 * @param msg 需要提示的简体中文消息。
 */
func (a *amberApp) showPanelWithToast(msg string) {
	a.mu.Lock()
	panel := a.panelCtrl
	a.mu.Unlock()
	if panel != nil && !panel.IsVisible() {
		panel.Show()
	}
	a.postToUI(func() {
		a.state.ShowToast(msg)
	})
}

/**
 * openPreferencesWindow 按需打开独立无边框毛玻璃偏好设置窗口，关闭时转为隐藏以便快速复用。
 */
func (a *amberApp) openPreferencesWindow() {
	a.mu.Lock()
	win := a.prefsWin
	a.mu.Unlock()

	if win != nil {
		win.Show()
		win.Focus()
		return
	}

	isDark := a.currentTheme().Dark
	prefsWin := mygo.NewWindow(mygo.WindowOptions{
		Title:         "AmberClipper · 偏好设置",
		Width:         780,
		Height:        540,
		MinWidth:      660,
		MinHeight:     460,
		TitleBarStyle: mygo.TitleBarHiddenInset,
		Transparent:   true,
		Vibrancy:      vibrancyForTheme(isDark),
		StateKey:      "preferences",
		Content:       ui.View(amberui.PreferencesView(a.state)),
	})
	off := prefsWin.OnClose(func(e *mygo.CloseEvent) {
		if e.Quitting {
			return
		}
		e.PreventDefault()
		prefsWin.Hide()
	})
	a.addCleanup(off)

	a.mu.Lock()
	a.prefsWin = prefsWin
	a.mu.Unlock()

	prefsWin.Show()
	prefsWin.Focus()
}

/**
 * globalShortcutBindings 按设置中的键位映射生成全部全局动作热键，由 applyShortcuts 统一注册。
 * @param bindings 领域层的全局快捷键映射表。
 */
func (a *amberApp) globalShortcutBindings(bindings map[domain.ShortcutAction]string) []window.ShortcutBinding {
	handlers := map[window.ShortcutAction]func(){
		window.ActionPanelToggle: func() {
			a.togglePanel()
		},
		window.ActionPastePlainLatest: func() {
			res, err := a.paster.PasteLatestPlainText(a.ctx)
			if err != nil {
				if errors.Is(err, domain.ErrNotFound) {
					a.showPanelWithToast("暂无可粘贴的剪贴板历史")
					return
				}
				a.showPanelWithToast("纯文本直贴失败：" + err.Error())
				return
			}
			if res.DegradedToCopyOnly {
				a.showPanelWithToast(res.Message)
				a.postToUI(func() {
					a.state.ShowPermissionGuide(amberui.PermissionGuideAccessibility)
				})
			}
		},
		window.ActionCursorQuickList: a.toggleCursorList,
		window.ActionPanelPinOrReset: func() {
			a.mu.Lock()
			panel := a.panelCtrl
			a.mu.Unlock()
			if panel != nil {
				panel.ResetToCenter()
			}
			a.postToUI(func() {
				a.state.SetDockEdge(window.DockCenter)
				a.state.ShowToast("已复位主面板居中")
			})
		},
		window.ActionPinboardPrev: func() {
			a.postToUI(func() {
				a.state.CyclePinboard(-1)
			})
		},
		window.ActionPinboardNext: func() {
			a.postToUI(func() {
				a.state.CyclePinboard(1)
			})
		},
		window.ActionCaptureArea: func() {
			a.startRegionCapture(domain.CaptureRequest{
				Mode:          domain.CaptureModeRegion,
				HideMainPanel: a.settingsSvc.Current().HidePanelOnCapture,
			})
		},
		window.ActionCaptureRepeat: func() {
			a.startRepeatLastCapture()
		},
		window.ActionCaptureScroll: func() {
			a.triggerScrollCapture()
		},
		window.ActionCaptureOCR: func() {
			a.startRegionCapture(domain.CaptureRequest{
				Mode:          domain.CaptureModeRegion,
				AutoRunOCR:    true,
				HideMainPanel: a.settingsSvc.Current().HidePanelOnCapture,
			})
		},
	}

	specs := window.DefaultShortcutSpecs()
	customAccs := domainShortcutsToWindowAccelerators(bindings)
	out := make([]window.ShortcutBinding, 0, len(specs)+domain.MaxItemShortcuts)
	for _, spec := range specs {
		if acc := customAccs[spec.Action]; acc != "" {
			spec.Accelerator = acc
		}
		out = append(out, window.ShortcutBinding{Spec: spec, Handler: handlers[spec.Action]})
	}
	return out
}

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
 * @param opts MyGo 窗口选项。
 * @returns 统一的 window.NativeWindow 接口句柄。
 */
func (a *amberApp) createFloatingWindow(opts mygo.WindowOptions) window.NativeWindow {
	if factory := a.resolveOverlayWindowFactory(); factory != nil {
		return factory(opts)
	}
	return &mygoFloatingWindow{w: mygo.NewWindow(opts)}
}

/**
 * resolveCursorDisplay 查询光标当前所在的活跃显示器；若光标信息不可用则回退主显示器。
 * @returns 目标显示器 DisplayInfo 与可能的错误。
 */
func (a *amberApp) resolveCursorDisplay() (maccapture.DisplayInfo, error) {
	displays, err := a.capturer.ListDisplays()
	if err != nil {
		return maccapture.DisplayInfo{}, err
	}
	if len(displays) == 0 {
		return maccapture.DisplayInfo{}, maccapture.ErrDisplayNotFound
	}
	if cursor, curErr := a.capturer.CursorLocation(); curErr == nil {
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

/**
 * writeTextWithSelfWrite 在写入系统剪贴板文本前后成对登记防回环，避免监听引擎重复采集自身写入内容。
 * @param text 待写入的纯文本。
 * @param plainOnly 是否仅写入纯文本格式。
 * @returns 写入失败时返回错误。
 */
func (a *amberApp) writeTextWithSelfWrite(text string, plainOnly bool) error {
	hash := clip.ComputeContentHash(domain.ContentTypeText, text, "", nil, nil)
	a.monitor.MarkSelfWrite(0, hash)
	if err := a.bridge.WriteText(text, "", plainOnly); err != nil {
		return err
	}
	a.monitor.MarkSelfWrite(a.bridge.PasteboardChangeCount(), hash)
	return nil
}

/**
 * setPendingFallbackNotice 暂存最近一次重复选区回退提示文案，供随后打开的区域截图遮罩展示。
 */
func (a *amberApp) setPendingFallbackNotice(reason string) {
	a.mu.Lock()
	a.pendingFallbackNotice = reason
	a.mu.Unlock()
}

/**
 * takePendingFallbackNotice 读取并清空暂存的重复选区回退提示文案。
 */
func (a *amberApp) takePendingFallbackNotice() string {
	a.mu.Lock()
	notice := a.pendingFallbackNotice
	a.pendingFallbackNotice = ""
	a.mu.Unlock()
	return notice
}

/**
 * addCleanup 注册退出时需要执行的资源清理回调。
 */
func (a *amberApp) addCleanup(fn func()) {
	if fn == nil {
		return
	}
	a.mu.Lock()
	a.cleanups = append(a.cleanups, fn)
	a.mu.Unlock()
}

/**
 * defaultOpenDirDialog 调用 macOS 原生目录选择面板以设置默认截图保存路径。
 * @returns 用户选择的目录绝对路径；取消时返回空字符串与 nil。
 */
func (a *amberApp) defaultOpenDirDialog() (string, error) {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title:             "选择截图默认保存目录",
		DefaultPath:       a.settingsSvc.Current().EffectiveScreenshotSaveDir(),
		ButtonLabel:       "选择此目录",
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
	filterName := "PNG 图片"
	if format == domain.ImageFormatJPG {
		ext = "jpg"
		filterName = "JPEG 图片"
	}
	defaultPath := defaultFilename
	if strings.TrimSpace(defaultDir) != "" {
		defaultPath = filepath.Join(defaultDir, defaultFilename)
	}
	chosen, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
		Title:             "保存截图",
		DefaultPath:       defaultPath,
		ButtonLabel:       "保存",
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
 * buildCaptureOverlayContent 构造区域截图遮罩视图内容；
 * 当 autoRunOCR 为 true（⌘⇧T）时，通过 ui.Watch 监听选区锁定瞬间自动触发离线 Vision OCR 识别。
 * @param st 截图标注遮罩状态模型。
 * @param autoRunOCR 是否在选区确定后自动执行离线 OCR。
 * @returns MyGo 视图内容对象。
 */
func buildCaptureOverlayContent(st *amberui.CaptureOverlayState, autoRunOCR bool) mygo.Content {
	if !autoRunOCR {
		return ui.View(amberui.CaptureOverlayView(st))
	}
	return ui.View(func() {
		amberui.CaptureOverlayView(st)()
		triggered := false
		ui.Watch(func() capture.SessionPhase {
			return st.Phase.Get()
		}, func(_, next capture.SessionPhase) {
			if !triggered && next == capture.PhaseEditing && st.HasSelection.Peek() {
				triggered = true
				st.TriggerOCR()
			}
		})
	})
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
		return nil, fmt.Errorf("amberclipper: 解码图片失败: %w", err)
	}
	b := decoded.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), decoded, b.Min, draw.Src)
	return dst, nil
}

/**
 * delayCaptureMode 根据延时秒数映射领域层捕获模式枚举。
 */
func delayCaptureMode(seconds int) domain.CaptureMode {
	if seconds >= 5 {
		return domain.CaptureModeDelay5s
	}
	return domain.CaptureModeDelay3s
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
 * domainShortcutsToWindowAccelerators 将领域层快捷键映射表转换为 window 包识别的 MyGo 加速器映射。
 * @param src 领域层快捷键映射（如 "⌘⇧V"）。
 * @returns 适配 window.ShortcutAction 的 MyGo 加速器映射（如 "Cmd+Shift+V"）。
 */
func domainShortcutsToWindowAccelerators(src map[domain.ShortcutAction]string) map[window.ShortcutAction]string {
	out := make(map[window.ShortcutAction]string, len(src))
	for dAct, wAct := range windowActions {
		if combo, ok := src[dAct]; ok {
			if acc := settings.ShortcutAccelerator(combo); acc != "" {
				out[wAct] = acc
			}
		}
	}
	return out
}

/** windowActions 将领域层快捷键动作映射到窗口层热键动作。 */
var windowActions = map[domain.ShortcutAction]window.ShortcutAction{
	domain.ShortcutCaptureRegion:    window.ActionCaptureArea,
	domain.ShortcutCaptureRepeat:    window.ActionCaptureRepeat,
	domain.ShortcutCaptureScroll:    window.ActionCaptureScroll,
	domain.ShortcutCaptureOCR:       window.ActionCaptureOCR,
	domain.ShortcutTogglePanel:      window.ActionPanelToggle,
	domain.ShortcutDirectPlainPaste: window.ActionPastePlainLatest,
	domain.ShortcutQuickList:        window.ActionCursorQuickList,
	domain.ShortcutResetPanel:       window.ActionPanelPinOrReset,
	domain.ShortcutPrevPinboard:     window.ActionPinboardPrev,
	domain.ShortcutNextPinboard:     window.ActionPinboardNext,
}

/**
 * domainActionFor 反查窗口层动作对应的领域动作，用于在设置页对应行展示注册失败原因。
 */
func domainActionFor(action window.ShortcutAction) domain.ShortcutAction {
	for dAct, wAct := range windowActions {
		if wAct == action {
			return dAct
		}
	}
	return ""
}

/**
 * shortcutsEqual 比较两份全局快捷键映射表内容是否完全一致。
 */
func shortcutsEqual(a, b map[domain.ShortcutAction]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

/**
 * snapPreviewMessage 生成拖动至四边 24px 吸附热区时在主面板顶部展示的提示文案。
 */
func snapPreviewMessage(edge window.DockEdge) string {
	switch edge {
	case window.DockLeft:
		return "松手吸附至左侧竖向抽屉"
	case window.DockRight:
		return "松手吸附至右侧竖向抽屉"
	case window.DockTop:
		return "松手吸附至顶部横向画廊"
	case window.DockBottom:
		return "松手吸附至底部横向画廊"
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

func (a *mygoFloatingWindow) Show()         { a.w.Show() }
func (a *mygoFloatingWindow) ShowInactive() { a.w.ShowInactive() }
func (a *mygoFloatingWindow) Hide()         { a.w.Hide() }
func (a *mygoFloatingWindow) Focus()        { a.w.Focus() }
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
func (a *mygoFloatingWindow) SetMinimumSize(w, h int)     { a.w.SetMinimumSize(w, h) }
func (a *mygoFloatingWindow) SetMaximumSize(w, h int)     { a.w.SetMaximumSize(w, h) }
func (a *mygoFloatingWindow) SetOpacity(v float64)        { a.w.SetOpacity(v) }
func (a *mygoFloatingWindow) SetContentProtection(v bool) { a.w.SetContentProtection(v) }
func (a *mygoFloatingWindow) SetAlwaysOnTop(v bool)       { a.w.SetAlwaysOnTop(v) }
func (a *mygoFloatingWindow) SetVibrancy(v mygo.Vibrancy) { a.w.SetVibrancy(v) }
func (a *mygoFloatingWindow) OnMove(fn func()) func()     { return a.w.OnMove(fn) }
func (a *mygoFloatingWindow) OnResize(fn func()) func()   { return a.w.OnResize(fn) }
func (a *mygoFloatingWindow) OnBlur(fn func()) func()     { return a.w.OnBlur(fn) }
func (a *mygoFloatingWindow) Update(fn func())            { a.w.Update(fn) }
func (a *mygoFloatingWindow) Destroy()                    { a.w.Destroy() }
func (a *mygoFloatingWindow) OnClose(fn func(bool) bool) func() {
	return a.w.OnClose(func(e *mygo.CloseEvent) {
		if fn != nil && fn(e.Quitting) {
			e.PreventDefault()
		}
	})
}

/** memoryTrimDelay 为最后一次交互到归还空闲内存的等待时间。 */
const memoryTrimDelay = 2 * time.Second

/**
 * probe 为性能实测构建（-tags perf）预留的挂点；常规构建中两个函数均为空，不影响任何行为。
 */
var probe struct {
	/** configure 在创建应用前调整依赖注入选项。 */
	configure func(*amberAppOptions)
	/** started 在原生窗口与后台任务就绪后执行实测。 */
	started func(*amberApp)
}

/**
 * main 为 AmberClipper 进程入口，负责构建应用实例并交由 MyGo 原生事件循环托管生命周期。
 */
func main() {
	// 更新插件必须在事件循环启动前注册；未配置更新源时它保持停用，不会联网。
	mygo.Use(update.Plugin())
	opts := amberAppOptions{UpdateBackend: update.PluginBackend{}}
	if probe.configure != nil {
		probe.configure(&opts)
	}
	application, err := newAmberApp(opts)
	if err != nil {
		log.Fatalf("AmberClipper 启动失败: %v", err)
	}

	// 菜单栏常驻应用在所有窗口关闭或隐藏后继续在后台驻留。
	window.ConfigureMenuBarApp()
	mygo.App.OnWindowAllClosed(func() {})
	mygo.App.OnQuit(func() {
		application.Close()
	})
	mygo.App.WhenReady(func() {
		application.startRuntime()
		if probe.started != nil {
			probe.started(application)
		}
	})

	if err := mygo.App.Run(); err != nil {
		application.Close()
		log.Fatal(err)
	}
}
