package macbridge

import (
	"io"
	"math"
	"net/url"
	"slices"
	"strings"
	"sync"
)

/**
 * CallRecord 记录 FakeBridge 上发生的一次方法调用，便于单元测试断言调用顺序与入参。
 */
type CallRecord struct {
	/** Method 为被调用的 Bridge 接口方法名。 */
	Method string
	/** Text 记录文本类入参（如 WriteText 的纯文本）。 */
	Text string
	/** HTML 记录富文本入参（如 WriteText 的 HTML）。 */
	HTML string
	/** MarkTransient 记录 WriteText 的临时防回环标记。 */
	MarkTransient bool
	/** ByteLen 记录二进制入参长度（如 WriteImagePNG 的字节数）。 */
	ByteLen int
	/** Paths 记录路径类入参（如 WriteFileURLs 或 RevealInFinder）。 */
	Paths []string
	/** RawURL 记录链接类入参（如 OpenURL）。 */
	RawURL string
	/** X 记录坐标类入参的水平位置（如 SimulateScrollWheel）。 */
	X float64
	/** Y 记录坐标类入参的垂直位置（如 SimulateScrollWheel）。 */
	Y float64
	/** DeltaYPixels 记录 SimulateScrollWheel 传入的垂直像素滚动增量。 */
	DeltaYPixels int32
	/** Key 记录 SimulateKey 传入的目标按键名称。 */
	Key string
	/** Err 记录本次调用返回给上层的错误。 */
	Err error
}

/**
 * FakeBridge 是 Bridge 接口的纯内存线程安全替身实现。
 * 供上层剪贴板监听、隐私拦截、滚动长截图、顺序粘贴队列与界面层在无 GUI 环境下执行确定性单元测试。
 */
type FakeBridge struct {
	mu                       sync.RWMutex
	snapshot                 PasteboardSnapshot
	frontmost                AppInfo
	runningApps              []AppInfo
	nextWatcherID            uint64
	workspaceWatchers        map[uint64]func()
	accessibilityTrusted     bool
	calls                    []CallRecord
	simulatePasteCount       int
	simulateKeyCount         int
	simulatedKeys            []string
	simulateScrollWheelCount int
	openAccessibilityCount   int
	openScreenRecordingCount int
	revealedPaths            []string
	openedURLs               []string
	injectedErrors           map[string]error
	missingPaths             map[string]bool
	onScrollWheel            func(x, y float64, deltaYPixels int32)
	onSimulateKey            func(key string)
}

/** 编译期断言 FakeBridge 完整实现 Bridge 接口。 */
var _ Bridge = (*FakeBridge)(nil)

/**
 * NewFakeBridge 创建一个默认处于空剪贴板且未授权辅助功能状态的 FakeBridge 实例。
 * @returns 初始化完成的 FakeBridge 指针。
 */
func NewFakeBridge() *FakeBridge {
	return &FakeBridge{
		injectedErrors:    make(map[string]error),
		missingPaths:      make(map[string]bool),
		workspaceWatchers: make(map[uint64]func()),
	}
}

/**
 * SetFrontmostApp 设置当前模拟的前台应用信息。
 * @param info 前台应用的名称与 Bundle ID。
 */
func (f *FakeBridge) SetFrontmostApp(info AppInfo) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.frontmost = info
	f.snapshot.FrontmostAppName = info.Name
	f.snapshot.FrontmostBundleID = info.BundleID
}

/**
 * SetAccessibility 设置模拟的辅助功能权限授权状态。
 * @param trusted 为 true 表示已授权辅助功能权限。
 */
func (f *FakeBridge) SetAccessibility(trusted bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.accessibilityTrusted = trusted
}

/**
 * SetOnScrollWheel 注册模拟滚轮事件成功投递后的联动回调（例如驱动 FakeCapturer 推进滚动视口）。
 * 传入 nil 可取消回调。
 * @param fn 滚轮联动回调函数。
 */
func (f *FakeBridge) SetOnScrollWheel(fn func(x, y float64, deltaYPixels int32)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.onScrollWheel = fn
}

/**
 * SetOnSimulateKey 注册模拟单键成功投递后的联动回调；传入 nil 可取消回调。
 * @param fn 单键模拟回调函数（入参为归一化后的 "tab" 或 "return"）。
 */
func (f *FakeBridge) SetOnSimulateKey(fn func(key string)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.onSimulateKey = fn
}

/**
 * SetError 为指定方法名注入模拟错误，传入 nil 时清除该方法的错误注入。
 * @param method Bridge 接口方法名（如 "ReadPasteboardSnapshot"、"SimulatePaste"）。
 * @param err 要返回的错误，传 nil 表示恢复正常行为。
 */
func (f *FakeBridge) SetError(method string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err == nil {
		delete(f.injectedErrors, method)
		return
	}
	f.injectedErrors[method] = err
}

/**
 * SetMissingPath 标记指定路径在模拟环境中是否存在，用于测试 RevealInFinder 的 ErrPathNotFound 分支。
 * @param path 目标路径。
 * @param missing 为 true 表示路径不存在。
 */
func (f *FakeBridge) SetMissingPath(path string, missing bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	trimmed := strings.TrimSpace(path)
	if !missing {
		delete(f.missingPaths, trimmed)
		return
	}
	f.missingPaths[trimmed] = true
}

/**
 * SimulateClipboardChange 模拟外部应用写入系统剪贴板并触发 changeCount 递增。
 * 自动同步隐私类型标志与 Types 列表，并在未指定前台应用时沿用当前 frontmost 状态。
 * @param snap 模拟的新剪贴板快照。
 * @returns 更新后的剪贴板变更计数。
 */
func (f *FakeBridge) SimulateClipboardChange(snap PasteboardSnapshot) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()

	next := cloneSnapshot(snap)
	if next.ChangeCount <= f.snapshot.ChangeCount {
		next.ChangeCount = f.snapshot.ChangeCount + 1
	}
	if next.FrontmostAppName == "" && next.FrontmostBundleID == "" {
		next.FrontmostAppName = f.frontmost.Name
		next.FrontmostBundleID = f.frontmost.BundleID
	} else {
		f.frontmost = AppInfo{
			Name:     next.FrontmostAppName,
			BundleID: next.FrontmostBundleID,
		}
	}
	normalizePrivacyMarkers(&next)
	f.snapshot = next
	return f.snapshot.ChangeCount
}

/**
 * SimulateTextCopy 模拟指定外部应用向剪贴板写入文本或富文本内容。
 * @param text 纯文本内容。
 * @param richHTML 可选的 HTML 富文本。
 * @param bundleID 来源应用 Bundle ID。
 * @param appName 来源应用展示名称。
 * @returns 更新后的变更计数。
 */
func (f *FakeBridge) SimulateTextCopy(text string, richHTML string, bundleID string, appName string) int64 {
	types := make([]string, 0, 2)
	if text != "" {
		types = append(types, "public.utf8-plain-text")
	}
	if richHTML != "" {
		types = append(types, "public.html")
	}
	return f.SimulateClipboardChange(PasteboardSnapshot{
		Types:             types,
		Text:              text,
		HTML:              richHTML,
		FrontmostAppName:  appName,
		FrontmostBundleID: bundleID,
	})
}

/**
 * SimulateConcealedCopy 模拟密码管理器写入带有 ConcealedType 隐私标记的敏感内容。
 * @param text 原始敏感文本（将在读取快照时按隐私策略剥离）。
 * @param bundleID 来源密码管理器 Bundle ID。
 * @param appName 来源应用名称。
 * @returns 更新后的变更计数。
 */
func (f *FakeBridge) SimulateConcealedCopy(text string, bundleID string, appName string) int64 {
	return f.SimulateClipboardChange(PasteboardSnapshot{
		Types:             []string{"public.utf8-plain-text", PasteboardTypeConcealed},
		HasConcealed:      true,
		Text:              text,
		FrontmostAppName:  appName,
		FrontmostBundleID: bundleID,
	})
}

/**
 * SimulateImageCopy 模拟外部应用向剪贴板写入 PNG 图像。
 * @param pngData PNG 字节流。
 * @param bundleID 来源应用 Bundle ID。
 * @param appName 来源应用名称。
 * @returns 更新后的变更计数。
 */
func (f *FakeBridge) SimulateImageCopy(pngData []byte, bundleID string, appName string) int64 {
	return f.SimulateClipboardChange(PasteboardSnapshot{
		Types:             []string{"public.png"},
		ImagePNG:          slices.Clone(pngData),
		FrontmostAppName:  appName,
		FrontmostBundleID: bundleID,
	})
}

/**
 * SimulateFileCopy 模拟访达或其他应用向剪贴板写入文件路径列表。
 * @param paths 文件路径列表。
 * @param bundleID 来源应用 Bundle ID。
 * @param appName 来源应用名称。
 * @returns 更新后的变更计数。
 */
func (f *FakeBridge) SimulateFileCopy(paths []string, bundleID string, appName string) int64 {
	return f.SimulateClipboardChange(PasteboardSnapshot{
		Types:             []string{"public.file-url"},
		FileURLs:          slices.Clone(paths),
		FrontmostAppName:  appName,
		FrontmostBundleID: bundleID,
	})
}

/**
 * ReadPasteboardSnapshot 返回当前模拟剪贴板的深拷贝快照。
 * 当快照带有 HasConcealed 标记时，与原生实现保持一致仅返回元信息并清空敏感正文负载。
 * @returns 剪贴板快照与可能的注入错误。
 */
func (f *FakeBridge) ReadPasteboardSnapshot() (PasteboardSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if err := f.injectedErrors["ReadPasteboardSnapshot"]; err != nil {
		f.recordLocked(CallRecord{Method: "ReadPasteboardSnapshot", Err: err})
		return PasteboardSnapshot{}, err
	}

	snap := cloneSnapshot(f.snapshot)
	if snap.FrontmostAppName == "" && snap.FrontmostBundleID == "" {
		snap.FrontmostAppName = f.frontmost.Name
		snap.FrontmostBundleID = f.frontmost.BundleID
	}
	if snap.HasConcealed {
		snap.Text = ""
		snap.HTML = ""
		snap.ImagePNG = nil
		snap.FileURLs = nil
	}
	f.recordLocked(CallRecord{Method: "ReadPasteboardSnapshot"})
	return snap, nil
}

/**
 * PasteboardChangeCount 返回当前模拟剪贴板的变更计数。
 * @returns 变更计数值。
 */
func (f *FakeBridge) PasteboardChangeCount() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recordLocked(CallRecord{Method: "PasteboardChangeCount"})
	return f.snapshot.ChangeCount
}

/**
 * WriteText 向模拟剪贴板写入纯文本与可选 HTML，并按需附加 TransientType 标记。
 * @param text 纯文本内容。
 * @param richHTML 可选的 HTML 富文本。
 * @param markTransient 是否标记为临时防回环内容。
 * @returns 参数无效或注入错误时返回错误。
 */
func (f *FakeBridge) WriteText(text string, richHTML string, markTransient bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	rec := CallRecord{
		Method:        "WriteText",
		Text:          text,
		HTML:          richHTML,
		MarkTransient: markTransient,
	}
	if err := f.injectedErrors["WriteText"]; err != nil {
		rec.Err = err
		f.recordLocked(rec)
		return err
	}
	if text == "" && richHTML == "" {
		rec.Err = ErrInvalidArgument
		f.recordLocked(rec)
		return ErrInvalidArgument
	}

	types := make([]string, 0, 3)
	if text != "" {
		types = append(types, "public.utf8-plain-text")
	}
	if richHTML != "" {
		types = append(types, "public.html")
	}
	if markTransient {
		types = append(types, PasteboardTypeTransient)
	}

	f.snapshot = PasteboardSnapshot{
		ChangeCount:       f.snapshot.ChangeCount + 1,
		Types:             types,
		HasTransient:      markTransient,
		Text:              text,
		HTML:              richHTML,
		FrontmostAppName:  f.frontmost.Name,
		FrontmostBundleID: f.frontmost.BundleID,
	}
	f.recordLocked(rec)
	return nil
}

/**
 * WriteImagePNG 向模拟剪贴板写入 PNG 图像字节流。
 * @param pngData 非空的 PNG 字节流。
 * @returns 数据为空或注入错误时返回错误。
 */
func (f *FakeBridge) WriteImagePNG(pngData []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	rec := CallRecord{
		Method:  "WriteImagePNG",
		ByteLen: len(pngData),
	}
	if err := f.injectedErrors["WriteImagePNG"]; err != nil {
		rec.Err = err
		f.recordLocked(rec)
		return err
	}
	if len(pngData) == 0 {
		rec.Err = ErrInvalidArgument
		f.recordLocked(rec)
		return ErrInvalidArgument
	}

	f.snapshot = PasteboardSnapshot{
		ChangeCount:       f.snapshot.ChangeCount + 1,
		Types:             []string{"public.png", "public.tiff"},
		ImagePNG:          slices.Clone(pngData),
		FrontmostAppName:  f.frontmost.Name,
		FrontmostBundleID: f.frontmost.BundleID,
	}
	f.recordLocked(rec)
	return nil
}

/**
 * WriteFileURLs 向模拟剪贴板写入文件路径列表。
 * @param paths 非空的文件路径切片。
 * @returns 路径列表为空或注入错误时返回错误。
 */
func (f *FakeBridge) WriteFileURLs(paths []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	cleaned := make([]string, 0, len(paths))
	for _, p := range paths {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}

	rec := CallRecord{
		Method: "WriteFileURLs",
		Paths:  slices.Clone(cleaned),
	}
	if err := f.injectedErrors["WriteFileURLs"]; err != nil {
		rec.Err = err
		f.recordLocked(rec)
		return err
	}
	if len(cleaned) == 0 {
		rec.Err = ErrInvalidArgument
		f.recordLocked(rec)
		return ErrInvalidArgument
	}

	f.snapshot = PasteboardSnapshot{
		ChangeCount:       f.snapshot.ChangeCount + 1,
		Types:             []string{"public.file-url"},
		FileURLs:          cleaned,
		FrontmostAppName:  f.frontmost.Name,
		FrontmostBundleID: f.frontmost.BundleID,
	}
	f.recordLocked(rec)
	return nil
}

/**
 * FrontmostApp 返回当前模拟的前台应用信息。
 * @returns 前台应用信息与可能的注入错误。
 */
func (f *FakeBridge) FrontmostApp() (AppInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if err := f.injectedErrors["FrontmostApp"]; err != nil {
		f.recordLocked(CallRecord{Method: "FrontmostApp", Err: err})
		return AppInfo{}, err
	}
	f.recordLocked(CallRecord{Method: "FrontmostApp"})
	return f.frontmost, nil
}

/**
 * SetRunningApps 设置模拟环境下当前正在运行的全部应用列表（深拷贝隔离）。
 * @param apps 运行应用列表。
 */
func (f *FakeBridge) SetRunningApps(apps []AppInfo) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runningApps = slices.Clone(apps)
}

/**
 * RunningApps 返回模拟环境下当前正在运行的应用列表副本。
 * @returns 当前运行应用列表与可能的注入错误。
 */
func (f *FakeBridge) RunningApps() ([]AppInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if err := f.injectedErrors["RunningApps"]; err != nil {
		f.recordLocked(CallRecord{Method: "RunningApps", Err: err})
		return nil, err
	}
	f.recordLocked(CallRecord{Method: "RunningApps"})
	return slices.Clone(f.runningApps), nil
}

/**
 * WatchWorkspaceApps 注册模拟的应用启停事件监听句柄。
 * 调用 EmitWorkspaceChange 可向所有活跃句柄广播变更通知，调用返回的 io.Closer 可幂等解除监听。
 * @param onChange 应用启停回调。
 * @returns 用于解除监听的 io.Closer 句柄。
 */
func (f *FakeBridge) WatchWorkspaceApps(onChange func()) io.Closer {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.workspaceWatchers == nil {
		f.workspaceWatchers = make(map[uint64]func())
	}
	f.nextWatcherID++
	id := f.nextWatcherID
	if onChange != nil {
		f.workspaceWatchers[id] = onChange
	}
	f.recordLocked(CallRecord{Method: "WatchWorkspaceApps"})
	return &fakeWorkspaceWatcher{bridge: f, id: id}
}

/**
 * EmitWorkspaceChange 在锁外向所有已注册且未关闭的 WatchWorkspaceApps 回调派发一次应用启停通知。
 */
func (f *FakeBridge) EmitWorkspaceChange() {
	f.mu.RLock()
	callbacks := make([]func(), 0, len(f.workspaceWatchers))
	for _, fn := range f.workspaceWatchers {
		if fn != nil {
			callbacks = append(callbacks, fn)
		}
	}
	f.mu.RUnlock()

	for _, fn := range callbacks {
		fn()
	}
}

/**
 * WorkspaceWatcherCount 返回当前尚未关闭的模拟工作区应用监听句柄数量，便于断言资源释放。
 * @returns 活跃监听句柄数。
 */
func (f *FakeBridge) WorkspaceWatcherCount() int {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return len(f.workspaceWatchers)
}

type fakeWorkspaceWatcher struct {
	bridge *FakeBridge
	id     uint64
	once   sync.Once
}

func (w *fakeWorkspaceWatcher) Close() error {
	w.once.Do(func() {
		w.bridge.mu.Lock()
		delete(w.bridge.workspaceWatchers, w.id)
		w.bridge.mu.Unlock()
	})
	return nil
}

/**
 * CheckAccessibility 返回当前模拟的辅助功能权限状态。
 * @returns 已授权返回 true，未授权返回 false。
 */
func (f *FakeBridge) CheckAccessibility() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recordLocked(CallRecord{Method: "CheckAccessibility"})
	return f.accessibilityTrusted
}

/**
 * OpenAccessibilitySettings 记录一次打开辅助功能系统设置面板的调用。
 * @returns 注入错误时返回错误。
 */
func (f *FakeBridge) OpenAccessibilitySettings() error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if err := f.injectedErrors["OpenAccessibilitySettings"]; err != nil {
		f.recordLocked(CallRecord{Method: "OpenAccessibilitySettings", Err: err})
		return err
	}
	f.openAccessibilityCount++
	f.recordLocked(CallRecord{Method: "OpenAccessibilitySettings"})
	return nil
}

/**
 * OpenScreenRecordingSettings 记录一次打开屏幕录制系统设置面板的调用。
 * @returns 注入错误时返回错误。
 */
func (f *FakeBridge) OpenScreenRecordingSettings() error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if err := f.injectedErrors["OpenScreenRecordingSettings"]; err != nil {
		f.recordLocked(CallRecord{Method: "OpenScreenRecordingSettings", Err: err})
		return err
	}
	f.openScreenRecordingCount++
	f.recordLocked(CallRecord{Method: "OpenScreenRecordingSettings"})
	return nil
}

/**
 * SimulatePaste 模拟发送 ⌘V 粘贴事件，未授权辅助功能时返回 ErrAccessibilityDenied。
 * @returns 权限缺失或注入错误时返回错误。
 */
func (f *FakeBridge) SimulatePaste() error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if err := f.injectedErrors["SimulatePaste"]; err != nil {
		f.recordLocked(CallRecord{Method: "SimulatePaste", Err: err})
		return err
	}
	if !f.accessibilityTrusted {
		f.recordLocked(CallRecord{Method: "SimulatePaste", Err: ErrAccessibilityDenied})
		return ErrAccessibilityDenied
	}
	f.simulatePasteCount++
	f.recordLocked(CallRecord{Method: "SimulatePaste"})
	return nil
}

/**
 * SimulateKey 模拟发送受支持的单个按键（"tab" 或 "return"/"enter"）。
 * 未授权辅助功能时返回 ErrAccessibilityDenied，非法按键返回 ErrInvalidArgument，
 * 成功后记录归一化按键名并在锁外触发 OnSimulateKey 钩子。
 * @param key 目标按键名称。
 * @returns 权限缺失、按键非法或注入错误时返回错误。
 */
func (f *FakeBridge) SimulateKey(key string) error {
	f.mu.Lock()
	trimmed := strings.TrimSpace(key)
	rec := CallRecord{
		Method: "SimulateKey",
		Key:    trimmed,
	}
	if err := f.injectedErrors["SimulateKey"]; err != nil {
		rec.Err = err
		f.recordLocked(rec)
		f.mu.Unlock()
		return err
	}
	if !f.accessibilityTrusted {
		rec.Err = ErrAccessibilityDenied
		f.recordLocked(rec)
		f.mu.Unlock()
		return ErrAccessibilityDenied
	}

	var canonical string
	switch strings.ToLower(trimmed) {
	case "tab":
		canonical = "tab"
	case "return", "enter":
		canonical = "return"
	default:
		rec.Err = ErrInvalidArgument
		f.recordLocked(rec)
		f.mu.Unlock()
		return ErrInvalidArgument
	}

	rec.Key = canonical
	f.simulateKeyCount++
	f.simulatedKeys = append(f.simulatedKeys, canonical)
	f.recordLocked(rec)
	hook := f.onSimulateKey
	f.mu.Unlock()

	if hook != nil {
		hook(canonical)
	}
	return nil
}

/**
 * SimulateScrollWheel 模拟在指定逻辑坐标处投递像素单位滚轮事件。
 * 未授权辅助功能时返回 ErrAccessibilityDenied，坐标非有限数时返回 ErrInvalidArgument；
 * 成功后在锁外触发已注册的 OnScrollWheel 回调。
 * @param x 水平逻辑坐标。
 * @param y 垂直逻辑坐标。
 * @param deltaYPixels 垂直像素滚动增量。
 * @returns 权限缺失、参数非法或注入错误时返回错误。
 */
func (f *FakeBridge) SimulateScrollWheel(x, y float64, deltaYPixels int32) error {
	f.mu.Lock()
	rec := CallRecord{
		Method:       "SimulateScrollWheel",
		X:            x,
		Y:            y,
		DeltaYPixels: deltaYPixels,
	}
	if err := f.injectedErrors["SimulateScrollWheel"]; err != nil {
		rec.Err = err
		f.recordLocked(rec)
		f.mu.Unlock()
		return err
	}
	if !f.accessibilityTrusted {
		rec.Err = ErrAccessibilityDenied
		f.recordLocked(rec)
		f.mu.Unlock()
		return ErrAccessibilityDenied
	}
	if math.IsNaN(x) || math.IsInf(x, 0) || math.IsNaN(y) || math.IsInf(y, 0) {
		rec.Err = ErrInvalidArgument
		f.recordLocked(rec)
		f.mu.Unlock()
		return ErrInvalidArgument
	}
	f.simulateScrollWheelCount++
	f.recordLocked(rec)
	hook := f.onScrollWheel
	f.mu.Unlock()

	if hook != nil && deltaYPixels != 0 {
		hook(x, y, deltaYPixels)
	}
	return nil
}

/**
 * RevealInFinder 记录一次在访达中定位路径的调用。
 * @param path 目标文件或文件夹路径。
 * @returns 路径为空、被标记缺失或注入错误时返回错误。
 */
func (f *FakeBridge) RevealInFinder(path string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	trimmed := strings.TrimSpace(path)
	rec := CallRecord{Method: "RevealInFinder"}
	if trimmed != "" {
		rec.Paths = []string{trimmed}
	}
	if err := f.injectedErrors["RevealInFinder"]; err != nil {
		rec.Err = err
		f.recordLocked(rec)
		return err
	}
	if trimmed == "" {
		rec.Err = ErrInvalidArgument
		f.recordLocked(rec)
		return ErrInvalidArgument
	}
	if f.missingPaths[trimmed] {
		rec.Err = ErrPathNotFound
		f.recordLocked(rec)
		return ErrPathNotFound
	}
	f.revealedPaths = append(f.revealedPaths, trimmed)
	f.recordLocked(rec)
	return nil
}

/**
 * OpenURL 校验链接格式并记录一次打开外部链接的调用。
 * @param rawURL 完整 URL 字符串。
 * @returns 链接非法或注入错误时返回错误。
 */
func (f *FakeBridge) OpenURL(rawURL string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	trimmed := strings.TrimSpace(rawURL)
	rec := CallRecord{Method: "OpenURL", RawURL: trimmed}
	if err := f.injectedErrors["OpenURL"]; err != nil {
		rec.Err = err
		f.recordLocked(rec)
		return err
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || trimmed == "" || parsed.Scheme == "" {
		rec.Err = ErrInvalidArgument
		f.recordLocked(rec)
		return ErrInvalidArgument
	}
	f.openedURLs = append(f.openedURLs, trimmed)
	f.recordLocked(rec)
	return nil
}

/**
 * Calls 返回按时间顺序记录的全部方法调用历史副本。
 * @returns CallRecord 切片副本。
 */
func (f *FakeBridge) Calls() []CallRecord {
	f.mu.RLock()
	defer f.mu.RUnlock()
	out := make([]CallRecord, len(f.calls))
	for i, c := range f.calls {
		c.Paths = slices.Clone(c.Paths)
		out[i] = c
	}
	return out
}

/**
 * CallCount 返回指定方法名的历史调用总次数（包含失败调用）。
 * @param method Bridge 接口方法名。
 * @returns 调用次数。
 */
func (f *FakeBridge) CallCount(method string) int {
	f.mu.RLock()
	defer f.mu.RUnlock()
	count := 0
	for _, c := range f.calls {
		if c.Method == method {
			count++
		}
	}
	return count
}

/**
 * SimulatePasteCount 返回成功触发模拟粘贴的累计次数。
 * @returns 成功粘贴次数。
 */
func (f *FakeBridge) SimulatePasteCount() int {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.simulatePasteCount
}

/**
 * SimulateKeyCount 返回成功模拟单键投递的累计次数。
 * @returns 成功投递次数。
 */
func (f *FakeBridge) SimulateKeyCount() int {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.simulateKeyCount
}

/**
 * SimulatedKeys 返回按时间顺序成功投递的归一化按键名列表副本（"tab" 或 "return"）。
 * @returns 按键名切片副本。
 */
func (f *FakeBridge) SimulatedKeys() []string {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return slices.Clone(f.simulatedKeys)
}

/**
 * SimulateScrollWheelCount 返回成功投递模拟滚轮事件的累计次数。
 * @returns 成功投递次数。
 */
func (f *FakeBridge) SimulateScrollWheelCount() int {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.simulateScrollWheelCount
}

/**
 * OpenAccessibilityCount 返回成功请求打开辅助功能设置面板的累计次数。
 * @returns 调用次数。
 */
func (f *FakeBridge) OpenAccessibilityCount() int {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.openAccessibilityCount
}

/**
 * OpenScreenRecordingCount 返回成功请求打开屏幕录制设置面板的累计次数。
 * @returns 调用次数。
 */
func (f *FakeBridge) OpenScreenRecordingCount() int {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.openScreenRecordingCount
}

/**
 * RevealedPaths 返回成功请求在访达中定位的全部路径副本。
 * @returns 路径切片副本。
 */
func (f *FakeBridge) RevealedPaths() []string {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return slices.Clone(f.revealedPaths)
}

/**
 * OpenedURLs 返回成功请求打开的全部链接副本。
 * @returns 链接切片副本。
 */
func (f *FakeBridge) OpenedURLs() []string {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return slices.Clone(f.openedURLs)
}

/**
 * ResetCalls 清空调用历史与各动作计数器，保留当前剪贴板快照、前台应用与权限状态。
 */
func (f *FakeBridge) ResetCalls() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = nil
	f.simulatePasteCount = 0
	f.simulateKeyCount = 0
	f.simulatedKeys = nil
	f.simulateScrollWheelCount = 0
	f.openAccessibilityCount = 0
	f.openScreenRecordingCount = 0
	f.revealedPaths = nil
	f.openedURLs = nil
}

func (f *FakeBridge) recordLocked(rec CallRecord) {
	f.calls = append(f.calls, rec)
}

/**
 * cloneSnapshot 深拷贝剪贴板快照，防止调用方修改切片内容污染内部状态。
 * @param src 原始快照。
 * @returns 深拷贝后的快照。
 */
func cloneSnapshot(src PasteboardSnapshot) PasteboardSnapshot {
	dst := src
	dst.Types = slices.Clone(src.Types)
	dst.ImagePNG = slices.Clone(src.ImagePNG)
	dst.FileURLs = slices.Clone(src.FileURLs)
	return dst
}

/**
 * normalizePrivacyMarkers 双向对齐快照的隐私布尔字段与 Types 列表，确保模拟数据内部一致。
 * @param snap 待规范化的快照指针。
 */
func normalizePrivacyMarkers(snap *PasteboardSnapshot) {
	hasType := func(target string) bool {
		return slices.Contains(snap.Types, target)
	}
	ensureType := func(target string) {
		if !hasType(target) {
			snap.Types = append(snap.Types, target)
		}
	}

	if hasType(PasteboardTypeConcealed) {
		snap.HasConcealed = true
	} else if snap.HasConcealed {
		ensureType(PasteboardTypeConcealed)
	}

	if hasType(PasteboardTypeTransient) {
		snap.HasTransient = true
	} else if snap.HasTransient {
		ensureType(PasteboardTypeTransient)
	}

	if hasType(PasteboardTypeAutoGenerated) {
		snap.HasAutoGenerated = true
	} else if snap.HasAutoGenerated {
		ensureType(PasteboardTypeAutoGenerated)
	}
}
