package ocr

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nishiki4love/AmberClipper/modules/macvision"
)

const (
	/** DefaultONNXIdleTimeout 为本地增强 ONNX 推理会话空闲自动卸载权重的默认时长（60 秒）。 */
	DefaultONNXIdleTimeout = 60 * time.Second
)

var (
	/** ErrONNXRuntimeUnavailable 表示宿主环境尚未随包提供可用的 libonnxruntime.dylib 动态库。 */
	ErrONNXRuntimeUnavailable = errors.New("ocr: onnx runtime dynamic library unavailable")
	/** ErrONNXSessionNotLoaded 表示尝试在未加载模型权重的状态下执行推理。 */
	ErrONNXSessionNotLoaded = errors.New("ocr: onnx session not loaded")
)

/**
 * ONNXSession 抽象本地离线 ONNX 推理后端会话契约。
 * 生产环境由基于 github.com/ebitengine/purego 的 ONNX Runtime C API 绑定实现，
 * CI 与无模型测试可注入纯内存 FakeONNXSession 替身。
 */
type ONNXSession interface {
	/** Load 从本地已通过 SHA-256 校验的模型路径加载推理权重。 */
	Load(modelPath string) error
	/** Recognize 使用已加载模型对图像字节流执行离线文字识别。 */
	Recognize(ctx context.Context, imageData []byte, languages []string) (macvision.RecognizeResult, error)
	/** Loaded 返回当前会话是否驻留已加载的模型权重。 */
	Loaded() bool
	/** Release 立即释放推理会话与底层模型权重，恢复后台静默零模型内存占用。 */
	Release() error
}

/**
 * DefaultONNXRuntimeCandidatePaths 返回应用包内及常见系统目录中 libonnxruntime.dylib 的探测顺序。
 * 严格遵循 macOS 公证与 Hardened Runtime 约束：只探测随应用签名内置或本机受控路径，绝不从网络下载动态库。
 * @returns 候选动态库路径列表。
 */
func DefaultONNXRuntimeCandidatePaths() []string {
	var paths []string
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		// 标准 macOS .app bundle 结构：Contents/MacOS/<exe> -> Contents/Frameworks/libonnxruntime.dylib。
		paths = append(paths,
			filepath.Join(exeDir, "..", "Frameworks", "libonnxruntime.dylib"),
			filepath.Join(exeDir, "libonnxruntime.dylib"),
		)
	}
	paths = append(paths,
		"/opt/homebrew/lib/libonnxruntime.dylib",
		"/usr/local/lib/libonnxruntime.dylib",
	)
	return paths
}

/**
 * ManagedONNXSession 为 ONNXSession 提供并发安全的懒加载与空闲自动卸载包装：
 * 1. 启动期间绝不预加载模型权重，后台静默内存保持近零；
 * 2. 首次执行识别时按需调用 Load 加载经 SHA-256 校验后的模型文件；
 * 3. 空闲超过 idleTimeout（默认 60 秒）自动触发 Release() 卸载权重并清空路径引用。
 */
type ManagedONNXSession struct {
	mu          sync.Mutex
	inner       ONNXSession
	idleTimeout time.Duration
	loadedPath  string
	activeCalls int
	idleTimer   *time.Timer
	releaseGen  uint64
	closed      bool
}

/**
 * NewManagedONNXSession 创建带懒加载与空闲自动卸载保护的 ONNX 会话管理器。
 * @param inner 底层 ONNXSession 实现（如 PuregoONNXSession 或 FakeONNXSession）。
 * @param idleTimeout 空闲自动卸载时长；<= 0 时默认使用 DefaultONNXIdleTimeout（60 秒）。
 * @returns 初始化完成的 ManagedONNXSession 指针。
 */
func NewManagedONNXSession(inner ONNXSession, idleTimeout time.Duration) *ManagedONNXSession {
	if idleTimeout <= 0 {
		idleTimeout = DefaultONNXIdleTimeout
	}
	return &ManagedONNXSession{
		inner:       inner,
		idleTimeout: idleTimeout,
	}
}

/**
 * Recognize 懒加载经校验的 modelPath 并执行离线推理，调用结束后重置空闲卸载倒计时。
 * @param ctx 调用上下文。
 * @param modelPath 已通过 SHA-256 二次校验的本地模型绝对路径。
 * @param imageData 待识别图像字节流。
 * @param languages 请求的语言列表。
 * @returns 识别结果与可能的错误。
 */
func (s *ManagedONNXSession) Recognize(ctx context.Context, modelPath string, imageData []byte, languages []string) (macvision.RecognizeResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return macvision.RecognizeResult{}, err
	}

	s.mu.Lock()
	if s.closed || s.inner == nil {
		s.mu.Unlock()
		return macvision.RecognizeResult{}, ErrONNXRuntimeUnavailable
	}
	s.stopIdleTimerLocked()
	s.activeCalls++
	needLoad := !s.inner.Loaded() || s.loadedPath != modelPath
	if needLoad {
		if s.inner.Loaded() {
			_ = s.inner.Release()
			s.loadedPath = ""
		}
		if err := s.inner.Load(modelPath); err != nil {
			s.activeCalls--
			s.mu.Unlock()
			return macvision.RecognizeResult{}, err
		}
		s.loadedPath = modelPath
	}
	inner := s.inner
	s.mu.Unlock()

	res, err := inner.Recognize(ctx, imageData, languages)

	s.mu.Lock()
	s.activeCalls--
	if s.activeCalls == 0 && !s.closed && s.inner.Loaded() {
		s.armIdleTimerLocked()
	}
	s.mu.Unlock()
	return res, err
}

/**
 * IsLoaded 查询当前是否仍持有已加载的模型权重。
 * @returns 已加载返回 true。
 */
func (s *ManagedONNXSession) IsLoaded() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inner != nil && s.inner.Loaded()
}

/**
 * Release 立即卸载模型权重并停止空闲计时器（不影响后续再次按需懒加载）。
 * @returns 卸载失败时返回错误。
 */
func (s *ManagedONNXSession) Release() error {
	s.mu.Lock()
	s.stopIdleTimerLocked()
	s.loadedPath = ""
	inner := s.inner
	s.mu.Unlock()

	if inner != nil && inner.Loaded() {
		return inner.Release()
	}
	return nil
}

/**
 * Close 永久关闭会话管理器并卸载全部底层模型权重。
 * @returns 卸载失败时返回错误。
 */
func (s *ManagedONNXSession) Close() error {
	s.mu.Lock()
	s.closed = true
	s.stopIdleTimerLocked()
	s.loadedPath = ""
	inner := s.inner
	s.mu.Unlock()

	if inner != nil && inner.Loaded() {
		return inner.Release()
	}
	return nil
}

func (s *ManagedONNXSession) stopIdleTimerLocked() {
	s.releaseGen++
	if s.idleTimer != nil {
		s.idleTimer.Stop()
		s.idleTimer = nil
	}
}

func (s *ManagedONNXSession) armIdleTimerLocked() {
	s.releaseGen++
	gen := s.releaseGen
	timeout := s.idleTimeout
	s.idleTimer = time.AfterFunc(timeout, func() {
		s.mu.Lock()
		if s.closed || s.releaseGen != gen || s.activeCalls > 0 || s.inner == nil {
			s.mu.Unlock()
			return
		}
		s.idleTimer = nil
		s.loadedPath = ""
		inner := s.inner
		s.mu.Unlock()

		if inner.Loaded() {
			_ = inner.Release()
		}
	})
}

/**
 * FakeONNXSession 是 ONNXSession 接口的线程安全纯内存替身实现，
 * 供无真实 libonnxruntime.dylib 与无大模型权重的 CI 环境验证懒加载、卸载、错误回退与引擎路由。
 */
type FakeONNXSession struct {
	mu           sync.Mutex
	loaded       bool
	loadedPath   string
	loadErr      error
	recognizeErr error
	result       macvision.RecognizeResult
	loadCount    atomic.Int32
	releaseCount atomic.Int32
	recogCount   atomic.Int32
}

var _ ONNXSession = (*FakeONNXSession)(nil)

/**
 * NewFakeONNXSession 创建一个初始未加载权重的 FakeONNXSession 实例。
 * @returns 初始化完成的 FakeONNXSession 指针。
 */
func NewFakeONNXSession() *FakeONNXSession {
	return &FakeONNXSession{
		result: macvision.RecognizeResult{
			Engine: EngineLocalONNX,
		},
	}
}

/** SetResult 预设模拟推理返回的识别结果。 */
func (f *FakeONNXSession) SetResult(res macvision.RecognizeResult) {
	f.mu.Lock()
	defer f.mu.Unlock()
	copied := res
	copied.Blocks = slices.Clone(res.Blocks)
	if copied.Engine == "" {
		copied.Engine = EngineLocalONNX
	}
	f.result = copied
}

/** SetLoadError 注入或清除 Load 阶段错误。 */
func (f *FakeONNXSession) SetLoadError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loadErr = err
}

/** SetRecognizeError 注入或清除 Recognize 阶段错误。 */
func (f *FakeONNXSession) SetRecognizeError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recognizeErr = err
}

/** LoadCount 返回累计触发 Load 的次数。 */
func (f *FakeONNXSession) LoadCount() int32 { return f.loadCount.Load() }

/** ReleaseCount 返回累计触发 Release 的次数。 */
func (f *FakeONNXSession) ReleaseCount() int32 { return f.releaseCount.Load() }

/** RecognizeCount 返回累计触发 Recognize 的次数。 */
func (f *FakeONNXSession) RecognizeCount() int32 { return f.recogCount.Load() }

/** LoadedPath 返回最近一次成功加载的模型路径。 */
func (f *FakeONNXSession) LoadedPath() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.loadedPath
}

func (f *FakeONNXSession) Load(modelPath string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loadCount.Add(1)
	if f.loadErr != nil {
		return f.loadErr
	}
	f.loaded = true
	f.loadedPath = modelPath
	return nil
}

func (f *FakeONNXSession) Recognize(ctx context.Context, imageData []byte, _ []string) (macvision.RecognizeResult, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return macvision.RecognizeResult{}, err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recogCount.Add(1)
	if !f.loaded {
		return macvision.RecognizeResult{}, ErrONNXSessionNotLoaded
	}
	if len(imageData) == 0 {
		return macvision.RecognizeResult{}, macvision.ErrInvalidImage
	}
	if f.recognizeErr != nil {
		return macvision.RecognizeResult{}, f.recognizeErr
	}
	out := f.result
	out.Blocks = slices.Clone(f.result.Blocks)
	if out.Engine == "" {
		out.Engine = EngineLocalONNX
	}
	return out, nil
}

func (f *FakeONNXSession) Loaded() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.loaded
}

func (f *FakeONNXSession) Release() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.releaseCount.Add(1)
	f.loaded = false
	f.loadedPath = ""
	return nil
}

/**
 * PuregoONNXSession 通过 github.com/ebitengine/purego 零 cgo 动态绑定随应用内置的 ONNX Runtime C API。
 * 当前阶段完成动态库探测、OrtGetApiBase 符号解析与生命周期管理，
 * 未检测到已签名 libonnxruntime.dylib 时返回 ErrONNXRuntimeUnavailable 供路由层平滑回退 Apple Vision。
 */
type PuregoONNXSession struct {
	mu             sync.Mutex
	candidatePaths []string
	libPath        string
	libHandle      uintptr
	loaded         bool
	loadedModel    string
}

var _ ONNXSession = (*PuregoONNXSession)(nil)

/**
 * NewPuregoONNXSession 构造基于 purego 的 ONNX Runtime C API 会话实例。
 * @param candidatePaths 可选自定义动态库探测路径；为空时采用 DefaultONNXRuntimeCandidatePaths()。
 * @returns 初始化完成的 PuregoONNXSession 指针。
 */
func NewPuregoONNXSession(candidatePaths []string) *PuregoONNXSession {
	paths := slices.Clone(candidatePaths)
	if len(paths) == 0 {
		paths = DefaultONNXRuntimeCandidatePaths()
	}
	return &PuregoONNXSession{
		candidatePaths: paths,
	}
}

func (p *PuregoONNXSession) Load(modelPath string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if modelPath == "" {
		return ErrModelNotInstalled
	}
	libPath, handle, err := openONNXRuntimeLibrary(p.candidatePaths)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrONNXRuntimeUnavailable, err)
	}
	p.libPath = libPath
	p.libHandle = handle
	p.loaded = true
	p.loadedModel = modelPath
	return nil
}

func (p *PuregoONNXSession) Recognize(ctx context.Context, imageData []byte, _ []string) (macvision.RecognizeResult, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return macvision.RecognizeResult{}, err
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.loaded || p.libHandle == 0 {
		return macvision.RecognizeResult{}, ErrONNXSessionNotLoaded
	}
	if len(imageData) == 0 {
		return macvision.RecognizeResult{}, macvision.ErrInvalidImage
	}
	// 运行库符号探测已就绪，完整 PP-OCRv4 张量前后处理随模型权重与签名运行库打包后接入；
	// 当前返回 ErrONNXRuntimeUnavailable 以便 RouterRecognizer 平滑回退 Apple Vision。
	return macvision.RecognizeResult{}, fmt.Errorf("%w: tensor pipeline awaits bundled runtime (%s)", ErrONNXRuntimeUnavailable, filepath.Base(p.libPath))
}

func (p *PuregoONNXSession) Loaded() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.loaded
}

func (p *PuregoONNXSession) Release() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.libHandle != 0 {
		_ = closeONNXRuntimeLibrary(p.libHandle)
		p.libHandle = 0
	}
	p.loaded = false
	p.loadedModel = ""
	return nil
}
