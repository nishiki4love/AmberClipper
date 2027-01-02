/**
 * @file internal/app/app.go
 * @description amberApp 核心结构体、依赖注入选项与全量业务服务装配构造函数。
 */
package app

import (
	"context"
	"errors"
	"fmt"
	"image"
	"log"
	"net/http"
	"reflect"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/capture"
	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/migration"
	"github.com/nishiki4love/AmberClipper/internal/ocr"
	"github.com/nishiki4love/AmberClipper/internal/pin"
	"github.com/nishiki4love/AmberClipper/internal/privacy"
	"github.com/nishiki4love/AmberClipper/internal/settings"
	"github.com/nishiki4love/AmberClipper/internal/smartrule"
	"github.com/nishiki4love/AmberClipper/internal/storage"
	"github.com/nishiki4love/AmberClipper/internal/syncengine"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/internal/update"
	"github.com/nishiki4love/AmberClipper/internal/vault"
	"github.com/nishiki4love/AmberClipper/internal/window"
	"github.com/nishiki4love/AmberClipper/locales"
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
	/** DataDir 为本地资料库根目录，给出后直接使用而不读取引导文件；为空时按引导文件定位。 */
	DataDir string
	/** BootstrapDir 为存放引导文件与设备身份的固定目录；为空时依次采用 DataDir 与 storage.DefaultDataDir()。 */
	BootstrapDir string
	/** UseDefaultLibrary 表示原资料库不可用时，用户选择本次运行改用默认位置的另一份资料库。引导文件保持不变。 */
	UseDefaultLibrary bool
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
	/** TrashCheckInterval 为 24 小时回收站后台物理清理检查间隔，非正值时使用 privacy.DefaultTrashCheckInterval。 */
	TrashCheckInterval time.Duration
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
	/** SystemAppearance 为系统深浅色来源，留空使用 mygo.Theme；后者依赖应用主循环，测试须注入替身。 */
	SystemAppearance systemAppearance
	/** VaultKDF 为私密分组与同步口令的 Argon2id 参数，零值字段使用生产默认值（测试可注入低成本参数）。 */
	VaultKDF vault.KDFParams
	/** VaultLockCheckInterval 为私密分组空闲锁定的巡检间隔，非正值时使用 vault 默认值。 */
	VaultLockCheckInterval time.Duration
	/** ModelCatalog 为本地增强 OCR 模型清单，留空使用 ocr.DefaultModelCatalog()。 */
	ModelCatalog []ocr.ModelSpec
	/** ModelHTTPClient 为模型下载客户端，只在用户点击下载后使用；留空使用默认客户端。 */
	ModelHTTPClient *http.Client
	/** ONNXSession 为增强识别的底层推理会话，留空使用本机 ONNX Runtime 动态库。 */
	ONNXSession ocr.ONNXSession
	/** OpenMigrationDirDialog 为选择资料库新位置的目录选择器，留空使用系统面板。 */
	OpenMigrationDirDialog func() (string, error)
	/** OnMigrationProgress 在迁移协程内同步接收进度，供测试在指定阶段暂停或取消。 */
	OnMigrationProgress func(migration.Progress)
	/** Relaunch 重新启动应用，留空使用 mygo.App.Relaunch。 */
	Relaunch func()
	/** SyncSecrets 为同步凭证存储，留空使用系统钥匙串。 */
	SyncSecrets syncengine.SecretStore
	/** SyncHTTPTransport 为 WebDAV 传输层，留空使用引擎默认值。 */
	SyncHTTPTransport http.RoundTripper
	/** SyncNetwork 为局域网访问，留空使用本机网络。 */
	SyncNetwork syncengine.Network
	/** SyncRetryBackoff 为网络恢复后的重试间隔，留空使用默认值。 */
	SyncRetryBackoff []time.Duration
	/** NetworkFingerprint 概括本机当前网络地址，用于发现网络变化，留空读取系统接口列表。 */
	NetworkFingerprint func() string
	/** LibraryProbeInterval 为资料库断开期间探测是否恢复的间隔，非正值时使用默认值。 */
	LibraryProbeInterval time.Duration
	/** NetworkCheckInterval 为核对网络地址的间隔，非正值时使用默认值。 */
	NetworkCheckInterval time.Duration
	/** PowerEvents 为系统唤醒与锁屏事件，留空使用 mygo.Power。 */
	PowerEvents powerEvents
	/** KeepRunning 声明后台持续响应，避免系统降频。调用依赖应用主循环，只有 main 接入框架，留空时不声明。 */
	KeepRunning func(reason string) (release func())
	/** ApplyLanguage 在启动与语言切换时接收界面语言。留空时不改变语言，只有 main 接入框架，避免测试写入本机设置。 */
	ApplyLanguage func(domain.InterfaceLanguage)
	/** OnLocaleChanged 订阅界面语言变化，回调在界面线程执行；留空时不订阅。 */
	OnLocaleChanged func(fn func(locale string)) (off func())
}

/**
 * systemAppearance 抽象系统深浅色的读取与变更订阅。
 */
type systemAppearance interface {
	/** IsDark 返回系统当前是否为深色外观。 */
	IsDark() bool
	/** OnUpdated 订阅外观变化，返回取消订阅函数。 */
	OnUpdated(fn func()) (off func())
}

/**
 * amberApp 持有 AmberClipper 的全部领域服务、状态模型与窗口生命周期句柄。
 * 所有后台 goroutine 更新 UI 信号均须经由 postToUI 或对应窗口 Update 切回 UI 主线程执行。
 */
type amberApp struct {
	ctx    context.Context
	cancel context.CancelFunc

	opts amberAppOptions
	/** bootstrapDir 为固定的引导目录。资料库目录会随迁移变化，一律通过 store.BaseDir() 读取。 */
	bootstrapDir string
	clock        func() time.Time
	store        *storage.Store
	settingsSvc  *settings.Service
	bridge       macbridge.Bridge
	capturer     maccapture.Capturer
	/** trimTimer 延迟归还空闲内存，连续操作时顺延。 */
	trimTimer      *time.Timer
	recognizer     macvision.Recognizer
	guard          *privacy.Guard
	expiry         *privacy.ExpiryScheduler
	trashSched     *privacy.TrashScheduler
	monitor        *clip.Monitor
	paster         *clip.PasteExecutor
	queueSvc       *clip.QueueService
	textRasterizer capture.TextRasterizer
	captureSvc     *capture.Service
	pinMgr         *pin.Manager
	ocrSvc         *ocr.Service
	smartRules     *smartrule.Engine
	vaultSvc       *vault.VaultService
	shareGuard     *privacy.ScreenShareGuard
	modelMgr       *ocr.ModelManager
	onnxSession    *ocr.ManagedONNXSession
	ocrRouter      *ocr.RouterRecognizer
	batch3         batch3Runtime
	contextLinker  *clip.ContextLinker
	migration      migrationRuntime
	sync           syncRuntime
	state          *amberui.PanelState
	secondaryTheme *ui.Signal[theme.Theme]

	captureOverlayCtrl *window.CaptureOverlayController
	scrollOverlayCtrl  *window.ScrollCaptureOverlayController
	countdownCtrl      *window.CountdownOverlayController
	cursorList         *window.CursorListController
	cursorListState    *amberui.CursorListState
	updateSvc          *update.Service
	/** shortcutIssues 为系统未接受的热键，值表示是否因占用失败；boundClips 为绑定了专属热键的记录。仅在界面线程读写。 */
	shortcutIssues    map[string]bool
	boundClips        []domain.ClipItem
	queueCapsuleCtrl  *window.QueueCapsuleController
	queueCapsuleState *amberui.QueueCapsuleState

	systemDark      atomic.Bool
	ocrReqSeq       atomic.Uint64
	autoRedactSeq   atomic.Uint64
	windowShadowSeq atomic.Uint64
	bgWG            sync.WaitGroup

	mu          sync.Mutex
	panelCtrl   *window.PanelController
	trayMgr     *window.TrayManager
	shortcutMgr *window.ShortcutManager
	/** panelHolds 为正在打开的系统面板数量，大于 0 时主面板失焦不隐藏。 */
	panelHolds          int
	prefsWin            window.NativeWindow
	ocrWin              window.NativeWindow
	ocrState            *amberui.OCRWindowState
	ocrItemID           int64
	ocrWinCleanups      []func()
	editorWin           window.NativeWindow
	editorState         *amberui.CaptureOverlayState
	editorItemID        int64
	editorWinCleanups   []func()
	viewerWin           window.NativeWindow
	viewerState         *amberui.ImageViewerState
	viewerWinCleanups   []func()
	workshopWin         window.NativeWindow
	workshopState       *amberui.TextWorkshopState
	workshopWinCleanups []func()
	/** workshopBase 为文本工坊打开时的条目，写回前据此核对，仅界面线程访问。 */
	workshopBase domain.ClipItem
	/** outage 记录资料库中途断开的情况。 */
	outage libraryOutage
	/** pinBases 按贴图标识记录所展示图片的内容哈希。 */
	pinBases              map[string]string
	scrollSession         *capture.ScrollSession
	scrollUIState         *amberui.ScrollCaptureUIState
	scrollDisplay         maccapture.DisplayInfo
	scrollSelection       domain.Rect
	activeOverlayState    *amberui.CaptureOverlayState
	activeCountdownState  *amberui.CountdownOverlayState
	countdownCancel       context.CancelFunc
	countdownGen          uint64
	pendingFallbackNotice string
	prevSettings          domain.AppSettings
	shortcutRecording     bool
	cleanups              []func()
	closed                bool
	/** languageRefreshers 为语言切换后需要重新设置的视图外文案，持有 mu 时访问。 */
	languageRefreshers map[*func()]struct{}
	/** liveTexts 与 settingsError 为停留在界面上、需要跟随语言切换的文案，queueItems 为胶囊正在展示的队列，仅界面线程访问。 */
	liveTexts     map[*ui.Signal[string]]liveText
	settingsError liveText
	queueItems    []domain.PasteQueueItem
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

	// 位置不可用时在这里返回，绝不能继续执行 Open：它会在原位置之外新建一份空库。
	dataDir, bootstrapDir, err := resolveLibraryDirs(opts)
	if err != nil {
		return nil, err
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
		bootstrapDir: bootstrapDir,
		clock:        clock,
		store:        store,
		settingsSvc:  settingsSvc,
		bridge:       bridge,
		capturer:     capturer,
		prevSettings: initialCfg.Clone(),
		updateSvc:    update.NewService(opts.UpdateBackend),
	}
	app.contextLinker = clip.NewContextLinker(store.Clips())
	if err := errors.Join(app.initStorageMigration(), app.initSync()); err != nil {
		cancel()
		_ = store.Close()
		return nil, err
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
				app.reloadAfterBackgroundChange()
				if res.Count > 0 {
					app.state.ShowToast(locales.AppSecretsPurged(int(res.Count)))
				}
			})
		},
		OnError: func(err error) {
			log.Printf("amberclipper: 敏感凭证销毁调度失败: %v", err)
			app.noteLibraryError(err, false)
		},
	})

	app.trashSched = privacy.NewTrashScheduler(privacy.TrashSchedulerOptions{
		Repo:          store.Clips(),
		Settings:      settingsSvc,
		CheckInterval: opts.TrashCheckInterval,
		Clock:         clock,
		OnPurged: func(count int64) {
			app.postToUI(func() {
				app.reloadAfterBackgroundChange()
				if count > 0 {
					app.state.ShowToast(locales.AppTrashPurged(int(count)))
				}
			})
		},
		OnError: func(err error) {
			log.Printf("amberclipper: 24 小时回收站自动清理异常: %v", err)
			app.noteLibraryError(err, false)
		},
	})

	// 装配智能分组引擎、私密分组服务、会议录屏守卫与 OCR 引擎路由。
	app.initBatch3Services(recognizer)

	app.monitor = clip.NewMonitor(clip.MonitorOptions{
		Bridge:       bridge,
		Repo:         store.Clips(),
		Guard:        app.guard,
		Settings:     settingsSvc,
		PollInterval: opts.PollInterval,
		Clock:        clock,
		MediaSaver:   mediaSaver,
		SmartRules:   app.smartRules,
		OnItem:       app.handleClipboardItemCaptured,
		OnItemCaptured: func(item domain.ClipItem) {
			if app.queueSvc != nil {
				_, _ = app.queueSvc.HandleAutoEnqueue(app.ctx, item)
			}
		},
		OnError: func(err error) {
			log.Printf("amberclipper: 剪贴板监听异常: %v", err)
			app.noteLibraryError(err, true)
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

	app.queueSvc = clip.NewQueueService(clip.QueueServiceOptions{
		Repo:               store.Queue(),
		Paster:             app.paster,
		Bridge:             bridge,
		Settings:           settingsSvc,
		Clock:              clock,
		DisableSuffixDelay: opts.DisablePasteDelay,
	})

	// 装配截图、标注与取色领域服务。
	app.textRasterizer = capture.NewCapturerTextRasterizer(capturer)
	saveDialog := opts.SaveDialog
	if saveDialog == nil {
		saveDialog = defaultSaveDialog
	}
	pickSavePath := saveDialog
	saveDialog = func(ctx context.Context, dir, name string, format domain.ImageFormat) (string, error) {
		defer app.holdPanel()()
		return pickSavePath(ctx, dir, name, format)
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

	// 装配系统原生离线 Vision OCR 与二维码解析服务。
	app.ocrSvc = ocr.NewService(ocr.Options{
		Recognizer:  app.ocrRouter,
		Repo:        store.Clips(),
		QRURLOpener: bridge.OpenURL,
	})

	// 装配桌面悬浮贴图管理器（注入离线 OCR 划词服务与文本复制回调）。
	pinAcross := initialCfg.PinAcrossSpaces
	app.pinMgr = pin.NewManager(pin.Options{
		DefaultAcrossSpaces: &pinAcross,
		SpacesConfigurator:  capturer.ConfigurePinWindowSpaces,
		ThemeProvider:       app.currentTheme,
		WindowFactory:       opts.PinWindowFactory,
		OCRService:          app.ocrSvc,
		OnEdit: func(info domain.PinWindowInfo, pngData []byte) {
			app.openPinSecondaryEditor(info, pngData)
		},
		OnCopy: func(info domain.PinWindowInfo, pngData []byte) {
			app.handlePinCopy(info, pngData)
		},
		OnCopyText: func(info domain.PinWindowInfo, text string) {
			app.handlePinCopyText(info, text)
		},
	})

	// 装配多屏全屏捕获叠加窗、滚动长截图叠加窗与延时倒计时胶囊小窗控制器。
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
	app.scrollOverlayCtrl = window.NewScrollCaptureOverlayController(window.ScrollCaptureOverlayOptions{
		WindowFactory:   overlayFactory,
		OverlayPromoter: capturer.PromoteOverlayWindow,
		OnClosed: func() {
			app.cleanupScrollCaptureState()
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

	actions := app.buildUIActions()
	guardUIActions(reflect.ValueOf(&actions).Elem(), app.migrating)
	app.state = amberui.NewPanelState(settingsSvc, actions)
	app.state.Now.Set(clock())
	app.state.StorageMigration.SetLocation(store.BaseDir(), bootstrapDir)
	if app.migration.temporary {
		app.state.Sync.SetUnavailable(locales.AppTemporarySync())
		app.followText(app.state.Sync.Unavailable, locales.AppTemporarySync)
	}
	app.addCleanup(app.onLanguageChanged(app.refreshLiveTexts))
	app.newCursorList()
	app.syncUpdateStatus()
	app.secondaryTheme = ui.NewSignal(app.currentTheme())

	// 装配边缘悬浮顺序粘贴队列胶囊并订阅队列状态同步。
	app.initQueueCapsule()

	// 订阅设置变更以统一同步窗口、托盘、贴图跨空间、主题、开机自启与保留策略副作用。
	unsubSettings := settingsSvc.Subscribe(app.handleSettingsChanged)
	app.addCleanup(unsubSettings)

	// 首次同步加载分组、高频来源、首页历史、回收站计数与持久化顺序队列。
	app.reloadAllData()
	app.syncInitialQueueSnapshot(false)
	app.syncOCRModelCard()

	return app, nil
}
