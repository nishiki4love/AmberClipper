package ocr

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/locales"
)

const (
	/** EngineAppleVision 表示系统原生离线识别引擎标识，与 domain 默认设置共用同一来源。 */
	EngineAppleVision = string(domain.OCREngineAppleVision)
	/** EngineLocalONNX 表示由按需下载并通过 SHA-256 校验的本地离线 ONNX 多语种模型执行的识别引擎标识。 */
	EngineLocalONNX = string(domain.OCREngineLocalONNX)
	/** DefaultONNXModelID 为默认的离线多语种（中日韩英混排）增强 OCR 模型标识。 */
	DefaultONNXModelID = domain.DefaultOCRModelID
	/** ModelStateNotInstalled 表示本地尚未安装该离线模型。 */
	ModelStateNotInstalled ModelInstallState = "not_installed"
	/** ModelStateDownloading 表示用户主动触发后正在流式下载模型。 */
	ModelStateDownloading ModelInstallState = "downloading"
	/** ModelStateVerifying 表示模型下载完成正在执行 SHA-256 完整性校验。 */
	ModelStateVerifying ModelInstallState = "verifying"
	/** ModelStateReady 表示模型已通过校验并就绪待懒加载。 */
	ModelStateReady ModelInstallState = "ready"
	/** ModelStateError 表示最近一次下载或校验失败。 */
	ModelStateError ModelInstallState = "error"

	/** maxModelBytes 为清单未填写体积时允许下载的上限，防止异常服务器写满磁盘。 */
	maxModelBytes int64 = 1 << 30
	/** maxModelRedirects 为下载过程中允许跟随的重定向次数。 */
	maxModelRedirects = 10

	/** emptyFileSHA256 为零字节内容的 SHA-256 摘要，常被误当成占位校验值，任何真实模型都不可能匹配它。 */
	emptyFileSHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
)

var (
	/** ErrModelNotFound 表示请求的增强 OCR 模型 ID 不在受信任固化清单中。 */
	ErrModelNotFound = errors.New("ocr: model not found in catalog")
	/** ErrModelNotInstalled 表示目标增强 OCR 模型尚未下载到本地目录（复用 domain 哨兵错误）。 */
	ErrModelNotInstalled = domain.ErrModelNotInstalled
	/** ErrModelChecksumMismatch 表示模型文件 SHA-256 校验失败，已拒绝加载或删除损坏文件（复用 domain 哨兵错误）。 */
	ErrModelChecksumMismatch = domain.ErrModelChecksumMismatch
	/** ErrModelDownloadFailed 表示用户主动触发的离线模型下载未成功完成。 */
	ErrModelDownloadFailed = errors.New("ocr: model download failed")
	/** ErrInsecureModelURL 表示受信任模型清单地址必须使用安全的 HTTPS 协议。 */
	ErrInsecureModelURL = errors.New("ocr: model download url must use https")
	/** ErrModelSourceUnconfigured 表示模型发布地址或摘要仍为占位值，不会发起任何网络请求（复用 domain 哨兵错误）。 */
	ErrModelSourceUnconfigured = domain.ErrModelSourceUnconfigured
)

/**
 * ModelInstallState 描述本地增强 OCR 模型的安装与校验状态机阶段。
 */
type ModelInstallState string

/**
 * ModelSpec 定义固化在应用代码中的单个受信任离线 ONNX 模型元信息。
 * 强制绑定精确 SHA-256 摘要，禁止运行期从外部动态覆盖校验值。
 */
type ModelSpec struct {
	/** ID 为模型唯一标识（默认模型为 DefaultONNXModelID）。 */
	ID string `json:"id"`
	/** Name 为界面展示的模型名称。 */
	Name string `json:"name"`
	/** Description 为模型能力与语言覆盖说明。 */
	Description string `json:"description"`
	/** Languages 为该模型重点增强的 BCP 47 语言标签列表。 */
	Languages []string `json:"languages"`
	/** Version 为模型发行版本号。 */
	Version string `json:"version"`
	/** FileName 为本地落盘的模型权重文件名。 */
	FileName string `json:"file_name"`
	/** DownloadURL 为模型权重文件的受信任 HTTPS 下载地址。 */
	DownloadURL string `json:"download_url"`
	/** SHA256 为小写十六进制 64 位 SHA-256 完整性校验摘要。 */
	SHA256 string `json:"sha256"`
	/** SizeBytes 为模型文件预期字节体积（供进度条与空间提示使用）。 */
	SizeBytes int64 `json:"size_bytes"`
}

/**
 * SourceConfigured 判断该模型是否已配置可用的发布源。
 * 占位或保留域名、空摘要、格式错误的摘要以及空文件摘要都视为未配置，界面应据此禁用下载入口。
 * @returns 下载地址与校验摘要均为真实值时返回 true。
 */
func (s ModelSpec) SourceConfigured() bool {
	if !s.hasTrustedDigest() {
		return false
	}
	u, err := url.Parse(strings.TrimSpace(s.DownloadURL))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" {
		return false
	}
	// RFC 2606 与 RFC 6762 保留的名称不可能对应真实发布服务器。
	for _, reserved := range []string{"local", "localhost", "invalid", "test", "example", "example.com", "example.net", "example.org"} {
		if host == reserved || strings.HasSuffix(host, "."+reserved) {
			return false
		}
	}
	return true
}

/**
 * hasTrustedDigest 判断清单摘要是否为可用于校验的真实 SHA-256。
 */
func (s ModelSpec) hasTrustedDigest() bool {
	digest := strings.ToLower(strings.TrimSpace(s.SHA256))
	raw, err := hex.DecodeString(digest)
	return err == nil && len(raw) == sha256.Size && digest != emptyFileSHA256
}

/**
 * ModelProgress 描述模型下载与 SHA-256 校验阶段的实时进度快照。
 */
type ModelProgress struct {
	/** ModelID 为当前操作的模型 ID。 */
	ModelID string
	/** State 为当前状态机阶段（downloading / verifying / ready / error）。 */
	State ModelInstallState
	/** DownloadedBytes 为当前已下载字节数。 */
	DownloadedBytes int64
	/** TotalBytes 为预期总字节数（未知时为 0）。 */
	TotalBytes int64
	/** Percent 为归一化进度百分比（0.0 至 100.0）。 */
	Percent float64
	/** Message 为可选的状态或错误说明，产生时取当前界面语言。 */
	Message string
}

/**
 * ModelStatus 描述单个增强 OCR 模型在本地的当前安装状态、路径与校验结论。
 */
type ModelStatus struct {
	/** Spec 为模型的固化元信息。 */
	Spec ModelSpec `json:"spec"`
	/** State 为当前状态机阶段。 */
	State ModelInstallState `json:"state"`
	/** LocalPath 为已安装模型文件在本地磁盘的绝对路径（未安装时为空）。 */
	LocalPath string `json:"local_path,omitempty"`
	/** InstalledBytes 为本地模型文件实际字节数。 */
	InstalledBytes int64 `json:"installed_bytes,omitempty"`
	/** LastError 为最近一次下载或校验失败的可读原因。 */
	LastError string `json:"last_error,omitempty"`
}

// 内置模型的固定名称与说明，保存在清单里；展示时由 localized 换成当前语言。
const (
	defaultModelName  = "多语种增强识别模型（PP-OCRv5）"
	defaultModelAbout = "面向中日韩英混排、小字号与密集表格场景的离线 ONNX 增强模型。"
)

/**
 * localized 返回可交给界面展示的副本，内置名称与说明换成当前语言，外部清单的文案原样保留。
 */
func (s ModelSpec) localized() ModelSpec {
	s.Languages = slices.Clone(s.Languages)
	if s.Name == defaultModelName {
		s.Name = locales.DomainOCRModelName()
	}
	if s.Description == defaultModelAbout {
		s.Description = locales.DomainOCRModelAbout()
	}
	return s
}

/**
 * DefaultModelCatalog 返回固化在代码内的受信任多语种离线 ONNX 模型清单。
 * 实际模型权重为纯数据文件（.onnx），仅在用户主动点击下载时拉取并在落盘及加载前双重校验 SHA-256。
 * 正式发布源尚未确定，下载地址、摘要与体积留空，SourceConfigured 返回 false，下载会被直接拒绝。
 * 确定发布源后必须同时填写三项真实值。
 * @returns 内置模型清单切片副本。
 */
func DefaultModelCatalog() []ModelSpec {
	return []ModelSpec{
		{
			ID:          DefaultONNXModelID,
			Name:        defaultModelName,
			Description: defaultModelAbout,
			Languages:   []string{"zh-Hans", "zh-Hant", "en-US", "ja-JP", "ko-KR"},
			Version:     "5.0.0",
			FileName:    DefaultONNXModelID + ".onnx",
		},
	}
}

/**
 * ModelManagerOptions 配置本地增强 OCR 模型管理器的存储根目录、清单与可选 HTTP 客户端。
 */
type ModelManagerOptions struct {
	/** DataDir 为应用本地数据根目录；模型统一存放于 <DataDir>/models/ocr/<model_id>/。 */
	DataDir string
	/** Catalog 为受信任模型清单；留空时使用 DefaultModelCatalog()。 */
	Catalog []ModelSpec
	/** HTTPClient 为可选下载客户端；留空时使用默认超时 HTTP 客户端。 */
	HTTPClient *http.Client
	/** AllowInsecureHTTPForTest 仅允许单元测试通过本地 httptest HTTP 服务验证下载与校验逻辑。 */
	AllowInsecureHTTPForTest bool
}

/**
 * ModelManager 负责离线增强 OCR 模型（ONNX 数据文件）的目录管理、按需下载、
 * 流式 SHA-256 校验（失败立即删档）、加载前二次完整性校验以及磁盘清理释放。
 * 本管理器严格禁止后台静默联网：除用户主动调用 Download 外绝不发起任何外部请求。
 */
type ModelManager struct {
	catalog           []ModelSpec
	catalogByID       map[string]ModelSpec
	httpClient        *http.Client
	allowInsecureHTTP bool

	mu sync.RWMutex
	/** modelsRoot 随数据目录迁移而变化，由 mu 保护，方法内一律通过 ModelsDir 取一次快照。 */
	modelsRoot string
	states     map[string]ModelStatus
}

/**
 * NewModelManager 创建本地增强 OCR 模型管理器实例。
 * 构造阶段仅检查本地磁盘文件是否存在（零网络请求、零大文件加载进内存）。
 * @param opts 模型管理器配置项。
 * @returns 初始化完成的 ModelManager 指针。
 */
func NewModelManager(opts ModelManagerOptions) *ModelManager {
	catalog := opts.Catalog
	if len(catalog) == 0 {
		catalog = DefaultModelCatalog()
	} else {
		catalog = slices.Clone(catalog)
	}

	byID := make(map[string]ModelSpec, len(catalog))
	for i := range catalog {
		catalog[i].Languages = slices.Clone(catalog[i].Languages)
		catalog[i].SHA256 = strings.ToLower(strings.TrimSpace(catalog[i].SHA256))
		byID[catalog[i].ID] = catalog[i]
	}

	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{
			Timeout: 10 * time.Minute,
		}
	}

	// 复制客户端再挂重定向检查，不改动调用方持有的实例。
	guarded := *client
	nextCheck := client.CheckRedirect
	guarded.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		// 首个地址是 HTTPS 还不够，任何一跳降级为明文都会让传输内容暴露或被替换。
		if req.URL.Scheme != "https" && !(opts.AllowInsecureHTTPForTest && req.URL.Scheme == "http") {
			return fmt.Errorf("%w: redirected to %q", ErrInsecureModelURL, req.URL.Redacted())
		}
		if nextCheck != nil {
			return nextCheck(req, via)
		}
		if len(via) >= maxModelRedirects {
			return fmt.Errorf("stopped after %d redirects", maxModelRedirects)
		}
		return nil
	}

	m := &ModelManager{
		catalog:           catalog,
		catalogByID:       byID,
		httpClient:        &guarded,
		allowInsecureHTTP: opts.AllowInsecureHTTPForTest,
	}
	m.SetDataDir(opts.DataDir)
	return m
}

/**
 * SetDataDir 改用新的数据根目录，并按新目录中的文件重新判断各模型的安装状态。只检查磁盘，不联网。
 * 用于资料库迁移完成之后；调用方须先结束进行中的下载并释放已加载的模型，否则它们仍指向旧目录。
 */
func (m *ModelManager) SetDataDir(dataDir string) {
	root := ""
	if trimmed := strings.TrimSpace(dataDir); trimmed != "" {
		root = filepath.Join(trimmed, "models", "ocr")
	}
	states := make(map[string]ModelStatus, len(m.catalog))
	for _, spec := range m.catalog {
		st := ModelStatus{Spec: spec, State: ModelStateNotInstalled}
		// 摘要不可信时无法确认磁盘文件的来源，不能显示为已就绪。
		if root != "" && spec.hasTrustedDigest() {
			p := filepath.Join(root, spec.ID, spec.FileName)
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Size() > 0 {
				st.State = ModelStateReady
				st.LocalPath = p
				st.InstalledBytes = fi.Size()
			}
		}
		states[spec.ID] = st
	}
	m.mu.Lock()
	m.modelsRoot, m.states = root, states
	m.mu.Unlock()
}

/**
 * Catalog 返回受信任固化模型清单的深拷贝副本。
 * @returns ModelSpec 切片副本。
 */
func (m *ModelManager) Catalog() []ModelSpec {
	out := make([]ModelSpec, len(m.catalog))
	for i, s := range m.catalog {
		out[i] = s.localized()
	}
	return out
}

/**
 * ModelsDir 返回当前管理器维护的本地增强模型根目录路径（<DataDir>/models/ocr）。
 * @returns 模型根目录绝对路径。
 */
func (m *ModelManager) ModelsDir() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.modelsRoot
}

/**
 * ModelPath 返回指定模型文件在本地磁盘上的预期路径。
 * @param modelID 目标模型 ID。
 * @returns 文件路径及是否在清单中找到。
 */
func (m *ModelManager) ModelPath(modelID string) (string, bool) {
	spec, ok := m.catalogByID[strings.TrimSpace(modelID)]
	root := m.ModelsDir()
	if !ok || root == "" {
		return "", false
	}
	return filepath.Join(root, spec.ID, spec.FileName), true
}

/**
 * Status 查询指定模型的当前安装、校验与错误信息快照。
 * @param modelID 目标模型 ID。
 * @returns ModelStatus 快照及是否存在。
 */
func (m *ModelManager) Status(modelID string) (ModelStatus, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	st, ok := m.states[strings.TrimSpace(modelID)]
	if !ok {
		return ModelStatus{}, false
	}
	st.Spec = st.Spec.localized()
	return st, true
}

/**
 * ListStatuses 返回全部清单模型的安装状态快照。
 * @returns ModelStatus 切片副本。
 */
func (m *ModelManager) ListStatuses() []ModelStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]ModelStatus, 0, len(m.catalog))
	for _, spec := range m.catalog {
		if st, ok := m.states[spec.ID]; ok {
			st.Spec = st.Spec.localized()
			out = append(out, st)
		}
	}
	return out
}

/**
 * Download 在用户主动触发后下载指定离线增强 ONNX 模型：
 * 0. 发布源未配置时返回 ErrModelSourceUnconfigured，不创建目录也不发起网络请求；
 * 1. 校验协议必须为 HTTPS，重定向的每一跳同样要求（单元测试模式可显式放行本地 HTTP）；
 *    响应体超过清单体积（未填写时为 maxModelBytes）立即中止；
 * 2. 流式写入 .tmp 临时文件并同步计算 SHA-256 摘要，实时回调进度；
 * 3. 若上下文取消、传输中断或 SHA-256 不匹配，立即删除临时文件并更新失败状态；
 * 4. 校验通过后原子 rename 落盘并置为 ModelStateReady。
 * @param ctx 支持中途取消的上下文。
 * @param modelID 目标模型 ID。
 * @param onProgress 可选的下载与校验进度回调。
 * @returns 安装完成后的本地模型文件路径及可能的错误。
 */
func (m *ModelManager) Download(ctx context.Context, modelID string, onProgress func(ModelProgress)) (string, error) {
	ctx = ensureContext(ctx)
	if err := ctx.Err(); err != nil {
		return "", err
	}

	id := strings.TrimSpace(modelID)
	spec, ok := m.catalogByID[id]
	if !ok {
		return "", fmt.Errorf("%w: %q", ErrModelNotFound, id)
	}
	if !spec.SourceConfigured() {
		return "", fmt.Errorf("%w: %q", ErrModelSourceUnconfigured, id)
	}
	root := m.ModelsDir()
	if root == "" {
		return "", fmt.Errorf("%w: models directory not configured", ErrModelDownloadFailed)
	}
	if !strings.HasPrefix(strings.ToLower(spec.DownloadURL), "https://") {
		if !m.allowInsecureHTTP || !strings.HasPrefix(strings.ToLower(spec.DownloadURL), "http://") {
			return "", fmt.Errorf("%w: %q", ErrInsecureModelURL, spec.DownloadURL)
		}
	}

	modelDir := filepath.Join(root, spec.ID)
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		return "", m.failModel(spec.ID, fmt.Errorf("%w: create dir: %v", ErrModelDownloadFailed, err), onProgress)
	}

	finalPath := filepath.Join(modelDir, spec.FileName)
	tmpFile, err := os.CreateTemp(modelDir, "."+spec.ID+"-*.tmp")
	if err != nil {
		return "", m.failModel(spec.ID, fmt.Errorf("%w: create temp file: %v", ErrModelDownloadFailed, err), onProgress)
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = tmpFile.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	m.setState(spec.ID, ModelStateDownloading, "", 0, "")
	emitProgress(onProgress, ModelProgress{
		ModelID:    spec.ID,
		State:      ModelStateDownloading,
		TotalBytes: spec.SizeBytes,
		Percent:    0,
		Message:    locales.DomainOCRModelDownloading(),
	})

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, spec.DownloadURL, nil)
	if err != nil {
		return "", m.failModel(spec.ID, fmt.Errorf("%w: %v", ErrModelDownloadFailed, err), onProgress)
	}

	resp, err := m.httpClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			m.setState(spec.ID, ModelStateNotInstalled, "", 0, "")
			return "", ctx.Err()
		}
		return "", m.failModel(spec.ID, fmt.Errorf("%w: %w", ErrModelDownloadFailed, err), onProgress)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", m.failModel(spec.ID, fmt.Errorf("%w: http status %d", ErrModelDownloadFailed, resp.StatusCode), onProgress)
	}

	sizeLimit := spec.SizeBytes
	if sizeLimit <= 0 {
		sizeLimit = maxModelBytes
	}
	oversized := func() (string, error) {
		return "", m.failModel(spec.ID, fmt.Errorf("%w: response exceeds %d bytes", ErrModelDownloadFailed, sizeLimit), onProgress)
	}
	if resp.ContentLength > sizeLimit {
		return oversized()
	}

	totalBytes := resp.ContentLength
	if totalBytes <= 0 {
		totalBytes = spec.SizeBytes
	}

	hasher := sha256.New()
	buf := make([]byte, 32*1024)
	var downloaded int64
	lastPercent := -1.0

	for {
		if err := ctx.Err(); err != nil {
			m.setState(spec.ID, ModelStateNotInstalled, "", 0, "")
			return "", err
		}
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if downloaded+int64(n) > sizeLimit {
				return oversized()
			}
			chunk := buf[:n]
			if _, wErr := tmpFile.Write(chunk); wErr != nil {
				return "", m.failModel(spec.ID, fmt.Errorf("%w: write file: %v", ErrModelDownloadFailed, wErr), onProgress)
			}
			_, _ = hasher.Write(chunk)
			downloaded += int64(n)

			pct := 0.0
			if totalBytes > 0 {
				pct = float64(downloaded) * 100.0 / float64(totalBytes)
				if pct > 100 {
					pct = 100
				}
			}
			if pct-lastPercent >= 2.0 || readErr == io.EOF {
				lastPercent = pct
				emitProgress(onProgress, ModelProgress{
					ModelID:         spec.ID,
					State:           ModelStateDownloading,
					DownloadedBytes: downloaded,
					TotalBytes:      totalBytes,
					Percent:         pct,
					Message:         locales.DomainOCRModelDownloading(),
				})
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			if ctx.Err() != nil {
				m.setState(spec.ID, ModelStateNotInstalled, "", 0, "")
				return "", ctx.Err()
			}
			return "", m.failModel(spec.ID, fmt.Errorf("%w: read stream: %v", ErrModelDownloadFailed, readErr), onProgress)
		}
	}

	if err := tmpFile.Close(); err != nil {
		return "", m.failModel(spec.ID, fmt.Errorf("%w: close temp file: %v", ErrModelDownloadFailed, err), onProgress)
	}

	// 进入 SHA-256 完整性校验阶段。
	m.setState(spec.ID, ModelStateVerifying, "", 0, "")
	emitProgress(onProgress, ModelProgress{
		ModelID:         spec.ID,
		State:           ModelStateVerifying,
		DownloadedBytes: downloaded,
		TotalBytes:      totalBytes,
		Percent:         100,
		Message:         locales.DomainOCRModelVerifying(),
	})

	actualSHA := hex.EncodeToString(hasher.Sum(nil))
	if spec.SHA256 == "" || !strings.EqualFold(actualSHA, spec.SHA256) {
		_ = os.Remove(tmpPath)
		cleanupTmp = false
		return "", m.failModel(
			spec.ID,
			fmt.Errorf("%w: expected %s got %s", ErrModelChecksumMismatch, spec.SHA256, actualSHA),
			onProgress,
		)
	}

	if err := os.Rename(tmpPath, finalPath); err != nil {
		return "", m.failModel(spec.ID, fmt.Errorf("%w: commit file: %v", ErrModelDownloadFailed, err), onProgress)
	}
	cleanupTmp = false

	m.setState(spec.ID, ModelStateReady, finalPath, downloaded, "")
	emitProgress(onProgress, ModelProgress{
		ModelID:         spec.ID,
		State:           ModelStateReady,
		DownloadedBytes: downloaded,
		TotalBytes:      downloaded,
		Percent:         100,
		Message:         locales.DomainOCRModelReady(),
	})
	return finalPath, nil
}

/**
 * VerifyInstalledForLoad 在将模型加载进入推理会话前强制执行磁盘 SHA-256 二次校验。
 * 清单摘要为空或为空文件摘要时返回 ErrModelSourceUnconfigured，无法校验的文件一律不加载。
 * 若本地文件缺失则返回 ErrModelNotInstalled；若文件被篡改或损坏则立即标记错误状态并返回 ErrModelChecksumMismatch。
 * @param modelID 目标模型 ID。
 * @returns 已通过校验的本地模型绝对路径及可能的错误。
 */
func (m *ModelManager) VerifyInstalledForLoad(modelID string) (string, error) {
	id := strings.TrimSpace(modelID)
	spec, ok := m.catalogByID[id]
	if !ok {
		return "", fmt.Errorf("%w: %q", ErrModelNotFound, id)
	}
	if !spec.hasTrustedDigest() {
		m.setState(spec.ID, ModelStateNotInstalled, "", 0, "")
		return "", fmt.Errorf("%w: %q", ErrModelSourceUnconfigured, id)
	}
	root := m.ModelsDir()
	if root == "" {
		return "", fmt.Errorf("%w: %q", ErrModelNotInstalled, id)
	}

	modelPath := filepath.Join(root, spec.ID, spec.FileName)
	fi, err := os.Stat(modelPath)
	if err != nil || fi.IsDir() || fi.Size() == 0 {
		m.setState(spec.ID, ModelStateNotInstalled, "", 0, "")
		return "", fmt.Errorf("%w: %q", ErrModelNotInstalled, id)
	}

	actualSHA, err := computeFileSHA256(modelPath)
	if err != nil {
		errWrapped := fmt.Errorf("%w: read model file: %v", ErrModelChecksumMismatch, err)
		m.setState(spec.ID, ModelStateError, "", 0, errWrapped.Error())
		return "", errWrapped
	}
	if spec.SHA256 == "" || !strings.EqualFold(actualSHA, spec.SHA256) {
		errWrapped := fmt.Errorf("%w: expected %s got %s", ErrModelChecksumMismatch, spec.SHA256, actualSHA)
		m.setState(spec.ID, ModelStateError, "", 0, errWrapped.Error())
		return "", errWrapped
	}

	m.setState(spec.ID, ModelStateReady, modelPath, fi.Size(), "")
	return modelPath, nil
}

/**
 * DeleteModel 删除本地已下载的模型目录以释放磁盘空间，并将状态重置为未安装。
 * @param modelID 目标模型 ID。
 * @returns 未知模型或删除失败时返回错误。
 */
func (m *ModelManager) DeleteModel(modelID string) error {
	id := strings.TrimSpace(modelID)
	spec, ok := m.catalogByID[id]
	if !ok {
		return fmt.Errorf("%w: %q", ErrModelNotFound, id)
	}
	if root := m.ModelsDir(); root != "" {
		modelDir := filepath.Join(root, spec.ID)
		if err := os.RemoveAll(modelDir); err != nil {
			return fmt.Errorf("ocr: delete model %q: %w", id, err)
		}
	}
	m.setState(spec.ID, ModelStateNotInstalled, "", 0, "")
	return nil
}

func (m *ModelManager) setState(id string, state ModelInstallState, localPath string, installedBytes int64, lastErr string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, ok := m.states[id]
	if !ok {
		return
	}
	st.State = state
	st.LocalPath = localPath
	st.InstalledBytes = installedBytes
	st.LastError = lastErr
	m.states[id] = st
}

func (m *ModelManager) failModel(id string, err error, onProgress func(ModelProgress)) error {
	m.setState(id, ModelStateError, "", 0, err.Error())
	emitProgress(onProgress, ModelProgress{
		ModelID: id,
		State:   ModelStateError,
		Message: err.Error(),
	})
	return err
}

func emitProgress(cb func(ModelProgress), prog ModelProgress) {
	if cb != nil {
		cb(prog)
	}
}

func computeFileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()

	hasher := sha256.New()
	if _, err := io.Copy(hasher, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}
