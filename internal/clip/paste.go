package clip

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "golang.org/x/image/webp"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/settings"
	"github.com/nishiki4love/AmberClipper/locales"
	"github.com/nishiki4love/AmberClipper/modules/macbridge"
)

const (
	/** DefaultPasteDelay 为写入系统剪贴板后模拟 ⌘V 前的默认短暂等待，确保焦点切回目标应用。 */
	DefaultPasteDelay = 35 * time.Millisecond
)

/** AccessibilityDegradedMessage 返回缺少辅助功能权限时平滑降级为“选中即复制”的用户提示，取当前语言。 */
func AccessibilityDegradedMessage() string { return locales.PasteAccessibilityDenied() }

/**
 * PasteAction 表示本次粘贴执行最终落地的动作类型。
 */
type PasteAction string

const (
	/** PasteActionPasted 表示已写入剪贴板并成功触发系统 ⌘V 直接粘贴。 */
	PasteActionPasted PasteAction = "pasted"
	/** PasteActionCopied 表示仅写入系统剪贴板（配置为选中即复制或因缺少辅助功能权限平滑降级）。 */
	PasteActionCopied PasteAction = "copied"
)

/**
 * PasteOptions 控制单次条目粘贴的格式降级、直接粘贴与面板隐藏回调行为。
 */
type PasteOptions struct {
	/** ForcePlainText 为 true 时单次强制以纯文本粘贴（对应 ⇧↵）。 */
	ForcePlainText bool
	/** CopyOnly 为 true 时仅写入剪贴板不模拟 ⌘V。 */
	CopyOnly bool
	/** TargetBundleID 可选的预设目标前台应用 Bundle ID；为空时自动查询当前前台应用。 */
	TargetBundleID string
	/** BeforePaste 直接粘贴前执行的可选回调（通常用于先隐藏剪切板主面板以归还焦点）。 */
	BeforePaste func()
	/** ImagePNGOverride 可选的内存 PNG 字节覆盖，优先于读取 item.MediaOriginalPath。 */
	ImagePNGOverride []byte
	/** PasteDelay 可选的粘贴前延迟覆盖；未设置时使用执行器默认延迟。 */
	PasteDelay *time.Duration
}

/**
 * PasteResult 描述单次粘贴或图片转换粘贴的执行结果与降级提示信息。
 */
type PasteResult struct {
	/** Action 为最终执行的动作（直接粘贴或仅复制）。 */
	Action PasteAction
	/** PlainText 为 true 表示本次写入剥离了富文本格式并以纯文本输出。 */
	PlainText bool
	/** DegradedToCopyOnly 为 true 表示原计划直接粘贴但因缺少辅助功能权限平滑降级为复制。 */
	DegradedToCopyOnly bool
	/** DegradedReason 记录降级原因标识（如 "accessibility_denied"）。 */
	DegradedReason string
	/** Message 提供可直接展示给用户的明确状态提示。 */
	Message string
	/** TargetBundleID 记录本次判定纯文本策略时使用的前台目标应用 Bundle ID。 */
	TargetBundleID string
}

/**
 * CleanURLResult 封装复制纯净链接动作的结果信息。
 */
type CleanURLResult struct {
	/** CleanURL 为已写入系统剪贴板的纯净网址。 */
	CleanURL string
	/** RemovedTrackers 为被清洗掉的追踪参数个数。 */
	RemovedTrackers int
}

/**
 * SelfWriteRecorder 抽象防回环通知接口，由 Monitor 实现。
 */
type SelfWriteRecorder interface {
	/** MarkSelfWrite 告知监听引擎跳过本次自身回写产生的剪贴板变更。 */
	MarkSelfWrite(changeCount int64, contentHash string)
}

/**
 * SelfWriteGate 是 SelfWriteRecorder 的可选扩展：写入期间暂停采集，避免轮询落在写入与登记之间的空隙。
 */
type SelfWriteGate interface {
	/** BeginSelfWrite 标记自身写入开始，返回的函数在登记完成后调用。 */
	BeginSelfWrite() func()
}

/**
 * LatestClipFinder 为可选扩展仓储接口，供 SQLite 仓储按 LastCopiedAt 降序单条直查最新记录，
 * 避免受 Search 默认“置顶优先”排序影响。
 */
type LatestClipFinder interface {
	/** LatestByCopiedAt 返回未删除记录中 LastCopiedAt 最新的一条记录；无记录时返回 domain.ErrNotFound。 */
	LatestByCopiedAt(ctx context.Context) (*domain.ClipItem, error)
}

/**
 * PasteExecutorOptions 配置粘贴策略执行器的外部依赖。
 */
type PasteExecutorOptions struct {
	/** Bridge 为 macOS 原生桥接实现。 */
	Bridge macbridge.Bridge
	/** Repo 为剪贴板历史仓储（用于 PasteLatestPlainText 查询最新条目）。 */
	Repo domain.ClipRepository
	/** Settings 可选的偏好设置服务，用于读取直接粘贴开关、默认纯文本与目标应用强制纯文本名单。 */
	Settings *settings.Service
	/** SelfWrite 可选的监听引擎防回环登记器。 */
	SelfWrite SelfWriteRecorder
	/** DefaultBeforePaste 未在 PasteOptions 中指定 BeforePaste 时采用的默认面板隐藏回调。 */
	DefaultBeforePaste func()
	/** PasteDelay 写入剪贴板后模拟粘贴前的默认延迟（传负值或 0 可在测试中关闭等待，默认采用 DefaultPasteDelay）。 */
	PasteDelay time.Duration
	/** DisablePasteDelay 为 true 时跳过粘贴前等待，适用于高速确定性单元测试。 */
	DisablePasteDelay bool
}

/**
 * PasteExecutor 实现 AmberClipper 全部粘贴与快捷动作策略：
 * 直接粘贴、选中即复制、单次与全局纯文本粘贴、按目标应用自动降级纯文本、
 * 缺少辅助功能权限平滑降级、无面板纯文本直贴、图片文件转图片本体粘贴以及文件/链接深度动作。
 */
type PasteExecutor struct {
	bridge             macbridge.Bridge
	repo               domain.ClipRepository
	settings           *settings.Service
	selfWrite          SelfWriteRecorder
	defaultBeforePaste func()
	pasteDelay         time.Duration
}

/**
 * NewPasteExecutor 创建粘贴策略执行器实例。
 * @param opts 执行器依赖与延迟选项。
 * @returns 初始化完成的 PasteExecutor。
 */
func NewPasteExecutor(opts PasteExecutorOptions) *PasteExecutor {
	delay := opts.PasteDelay
	if opts.DisablePasteDelay {
		delay = 0
	} else if delay <= 0 {
		delay = DefaultPasteDelay
	}
	return &PasteExecutor{
		bridge:             opts.Bridge,
		repo:               opts.Repo,
		settings:           opts.Settings,
		selfWrite:          opts.SelfWrite,
		defaultBeforePaste: opts.DefaultBeforePaste,
		pasteDelay:         delay,
	}
}

/**
 * PasteItem 按当前设置与目标前台应用策略执行单条剪贴板记录的粘贴或复制动作。
 * 若处于直接粘贴模式但缺少辅助功能权限，函数不会报错中断，会平滑降级为“选中即复制”并返回明确提示信息。
 * @param ctx 上下文对象。
 * @param item 待粘贴的剪贴板记录。
 * @param opts 单次粘贴选项。
 * @returns 粘贴结果（含是否降级与用户提示）及可能的系统读写错误。
 */
func (e *PasteExecutor) PasteItem(ctx context.Context, item domain.ClipItem, opts PasteOptions) (PasteResult, error) {
	if e.bridge == nil {
		return PasteResult{}, fmt.Errorf("%w: bridge is nil", domain.ErrInvalidArgument)
	}

	wantDirect := e.shouldDirectPaste(opts.CopyOnly)
	beforePaste := opts.BeforePaste
	if beforePaste == nil {
		beforePaste = e.defaultBeforePaste
	}

	// 直接粘贴且已授予辅助功能权限时，先隐藏主面板让原前台应用恢复焦点，再判定目标应用与执行粘贴。
	canDirectPaste := wantDirect && e.bridge.CheckAccessibility()
	if canDirectPaste && beforePaste != nil {
		beforePaste()
	}

	targetBundleID := strings.TrimSpace(opts.TargetBundleID)
	if targetBundleID == "" {
		if appInfo, err := e.bridge.FrontmostApp(); err == nil {
			targetBundleID = strings.TrimSpace(appInfo.BundleID)
		}
	}

	usePlainText := e.shouldUsePlainText(opts.ForcePlainText, targetBundleID)
	if err := e.writeAsSelf(func() (string, error) {
		return e.writeItemToPasteboard(item, usePlainText, opts.ImagePNGOverride)
	}); err != nil {
		return PasteResult{}, err
	}

	return e.finalizePaste(ctx, wantDirect, canDirectPaste, usePlainText, targetBundleID, opts.PasteDelay)
}

/**
 * PasteLatestPlainText 执行全局无面板纯文本直贴（默认快捷键 ⌘⌥⇧V）：
 * 从仓储取按 LastCopiedAt 最新的一条未删除记录（不受置顶排序干扰），剥离一切富文本格式后写入系统剪贴板
 * 并模拟 ⌘V 粘贴；若缺少辅助功能权限则平滑降级为复制到剪贴板并给出明确提示。
 * @param ctx 上下文对象。
 * @returns 粘贴结果或错误（历史为空时返回 domain.ErrNotFound）。
 */
func (e *PasteExecutor) PasteLatestPlainText(ctx context.Context) (PasteResult, error) {
	if e.bridge == nil || e.repo == nil {
		return PasteResult{}, fmt.Errorf("%w: bridge or repo is nil", domain.ErrInvalidArgument)
	}

	latest, err := e.findLatestByCopiedAt(ctx)
	if err != nil {
		return PasteResult{}, err
	}

	plain := extractPlainText(latest)
	if plain == "" {
		return PasteResult{}, fmt.Errorf("%w: latest item has no plain text", domain.ErrInvalidArgument)
	}

	targetBundleID := ""
	if appInfo, appErr := e.bridge.FrontmostApp(); appErr == nil {
		targetBundleID = strings.TrimSpace(appInfo.BundleID)
	}

	if err := e.writeAsSelf(func() (string, error) {
		return ComputeContentHash(domain.ContentTypeText, plain, "", nil, nil), e.bridge.WriteText(plain, "", true)
	}); err != nil {
		return PasteResult{}, err
	}

	wantDirect := e.shouldDirectPaste(false)
	canDirect := wantDirect && e.bridge.CheckAccessibility()
	return e.finalizePaste(ctx, wantDirect, canDirect, true, targetBundleID, nil)
}

/**
 * findLatestByCopiedAt 定位未删除历史中 LastCopiedAt 最新的一条记录，规避 Search 置顶优先排序。
 * 若仓储实现 LatestClipFinder 则直接单条查询；否则按置顶前缀页扫描至首个非置顶条目即可确定全局最新项。
 */
func (e *PasteExecutor) findLatestByCopiedAt(ctx context.Context) (domain.ClipItem, error) {
	if finder, ok := e.repo.(LatestClipFinder); ok {
		item, err := finder.LatestByCopiedAt(ctx)
		if err != nil {
			return domain.ClipItem{}, err
		}
		if item == nil {
			return domain.ClipItem{}, domain.ErrNotFound
		}
		return *item, nil
	}

	const pageSize = 120
	var (
		best  domain.ClipItem
		found bool
	)

	for offset := 0; ; offset += pageSize {
		res, err := e.repo.Search(ctx, domain.SearchQuery{
			IncludeDeleted: false,
			Limit:          pageSize,
			Offset:         offset,
		})
		if err != nil {
			return domain.ClipItem{}, err
		}
		if len(res.Items) == 0 {
			break
		}

		sawUnpinned := false
		for _, it := range res.Items {
			if !found || it.LastCopiedAt.After(best.LastCopiedAt) || (it.LastCopiedAt.Equal(best.LastCopiedAt) && it.ID > best.ID) {
				best = it
				found = true
			}
			// Search 按 is_pinned DESC, last_copied_at DESC 排序，首个非置顶项即为全部非置顶记录中最新一条。
			if !it.IsPinned {
				sawUnpinned = true
				break
			}
		}

		if sawUnpinned || !res.HasMore {
			break
		}
	}

	if !found {
		return domain.ClipItem{}, domain.ErrNotFound
	}
	return best, nil
}

/**
 * PasteImageFileAsImage 读取本地常见图片文件（PNG / JPEG / WebP / GIF），转换为 PNG 字节流后
 * 通过 WriteImagePNG 作为图片本体写入剪贴板并按当前粘贴策略直接粘贴或平滑降级复制。
 * @param ctx 上下文对象。
 * @param filePath 本地图片文件路径。
 * @returns 粘贴结果及可能的文件读取、解码或写入错误。
 */
func (e *PasteExecutor) PasteImageFileAsImage(ctx context.Context, filePath string) (PasteResult, error) {
	return e.PasteImageFileAsImageWithOptions(ctx, filePath, PasteOptions{})
}

/**
 * PasteImageFileAsImageWithOptions 支持附加粘贴选项（如隐藏面板回调或强制仅复制）的图片文件转图片本体粘贴。
 * @param ctx 上下文对象。
 * @param filePath 本地图片文件路径。
 * @param opts 单次粘贴选项。
 * @returns 粘贴结果及可能的错误。
 */
func (e *PasteExecutor) PasteImageFileAsImageWithOptions(ctx context.Context, filePath string, opts PasteOptions) (PasteResult, error) {
	if e.bridge == nil {
		return PasteResult{}, fmt.Errorf("%w: bridge is nil", domain.ErrInvalidArgument)
	}

	resolved, err := resolveLocalPath(filePath)
	if err != nil {
		return PasteResult{}, err
	}

	pngBytes, err := loadImageFileAsPNG(resolved)
	if err != nil {
		return PasteResult{}, err
	}

	wantDirect := e.shouldDirectPaste(opts.CopyOnly)
	beforePaste := opts.BeforePaste
	if beforePaste == nil {
		beforePaste = e.defaultBeforePaste
	}
	canDirect := wantDirect && e.bridge.CheckAccessibility()
	if canDirect && beforePaste != nil {
		beforePaste()
	}

	targetBundleID := strings.TrimSpace(opts.TargetBundleID)
	if targetBundleID == "" {
		if appInfo, appErr := e.bridge.FrontmostApp(); appErr == nil {
			targetBundleID = strings.TrimSpace(appInfo.BundleID)
		}
	}

	if err := e.writeAsSelf(func() (string, error) {
		return ComputeContentHash(domain.ContentTypeImage, "", "", pngBytes, nil), e.bridge.WriteImagePNG(pngBytes)
	}); err != nil {
		return PasteResult{}, err
	}

	return e.finalizePaste(ctx, wantDirect, canDirect, false, targetBundleID, opts.PasteDelay)
}

/**
 * CopyCleanURL 清洗链接中的追踪参数并将纯净链接写入系统剪贴板（附带防回环登记）。
 * @param ctx 上下文对象。
 * @param rawURL 原始链接字符串。
 * @returns 清洗后的纯净链接与移除参数数量。
 */
func (e *PasteExecutor) CopyCleanURL(_ context.Context, rawURL string) (CleanURLResult, error) {
	if e.bridge == nil {
		return CleanURLResult{}, fmt.Errorf("%w: bridge is nil", domain.ErrInvalidArgument)
	}
	cleaned, removed, err := CleanURL(rawURL)
	if err != nil {
		return CleanURLResult{}, err
	}
	if err := e.writeAsSelf(func() (string, error) {
		return ComputeContentHash(domain.ContentTypeLink, cleaned, "", nil, nil), e.bridge.WriteText(cleaned, "", true)
	}); err != nil {
		return CleanURLResult{}, err
	}
	return CleanURLResult{
		CleanURL:        cleaned,
		RemovedTrackers: removed,
	}, nil
}

/**
 * CopyAbsolutePath 将目标文件或目录路径规范化为本地绝对路径并复制到系统剪贴板。
 * @param ctx 上下文对象。
 * @param path 原始文件或文件夹路径（支持 ~ 家目录前缀）。
 * @returns 规范化后的绝对路径及可能的错误。
 */
func (e *PasteExecutor) CopyAbsolutePath(_ context.Context, path string) (string, error) {
	if e.bridge == nil {
		return "", fmt.Errorf("%w: bridge is nil", domain.ErrInvalidArgument)
	}
	absPath, err := resolveLocalPath(path)
	if err != nil {
		return "", err
	}
	if err := e.writeAsSelf(func() (string, error) {
		return ComputeContentHash(domain.ContentTypeText, absPath, "", nil, nil), e.bridge.WriteText(absPath, "", true)
	}); err != nil {
		return "", err
	}
	return absPath, nil
}

/**
 * RevealInFinder 调用原生桥接在 macOS 访达中定位并高亮目标文件或文件夹。
 * @param ctx 上下文对象。
 * @param path 目标本地路径。
 * @returns 路径非法或定位失败时返回错误。
 */
func (e *PasteExecutor) RevealInFinder(_ context.Context, path string) error {
	if e.bridge == nil {
		return fmt.Errorf("%w: bridge is nil", domain.ErrInvalidArgument)
	}
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return fmt.Errorf("%w: empty path", domain.ErrInvalidArgument)
	}
	return e.bridge.RevealInFinder(expandHomePrefix(trimmed))
}

/**
 * OpenLink 校验链接后调用系统默认浏览器打开该网址。
 * @param ctx 上下文对象。
 * @param rawURL 完整 HTTP/HTTPS 链接。
 * @returns 链接非法或打开失败时返回错误。
 */
func (e *PasteExecutor) OpenLink(_ context.Context, rawURL string) error {
	if e.bridge == nil {
		return fmt.Errorf("%w: bridge is nil", domain.ErrInvalidArgument)
	}
	trimmed := strings.TrimSpace(rawURL)
	if !IsHTTPURL(trimmed) {
		return ErrInvalidURL
	}
	return e.bridge.OpenURL(trimmed)
}

/**
 * writeItemToPasteboard 按条目类型与纯文本策略将记录写入系统剪贴板，并返回对应去重哈希。
 */
func (e *PasteExecutor) writeItemToPasteboard(item domain.ClipItem, usePlainText bool, imageOverride []byte) (string, error) {
	switch item.ContentType {
	case domain.ContentTypeImage:
		var pngBytes []byte
		switch {
		case len(imageOverride) > 0:
			pngBytes = imageOverride
		case strings.TrimSpace(item.MediaOriginalPath) != "":
			loaded, err := loadImageFileAsPNG(item.MediaOriginalPath)
			if err != nil {
				return "", err
			}
			pngBytes = loaded
		default:
			// 无图片文件时降级为复制 OCR 文本或纯文本正文。
			fallback := extractPlainText(item)
			if fallback == "" {
				return "", fmt.Errorf("%w: image item has neither media path nor text", domain.ErrInvalidArgument)
			}
			if err := e.bridge.WriteText(fallback, "", true); err != nil {
				return "", err
			}
			return ComputeContentHash(domain.ContentTypeText, fallback, "", nil, nil), nil
		}
		if err := e.bridge.WriteImagePNG(pngBytes); err != nil {
			return "", err
		}
		return ComputeContentHash(domain.ContentTypeImage, "", "", pngBytes, nil), nil

	case domain.ContentTypeFile, domain.ContentTypeFolder:
		paths := splitPaths(item.ContentText)
		if usePlainText || len(paths) == 0 {
			plain := strings.TrimSpace(item.ContentText)
			if plain == "" {
				plain = item.Title
			}
			if err := e.bridge.WriteText(plain, "", true); err != nil {
				return "", err
			}
			return ComputeContentHash(domain.ContentTypeText, plain, "", nil, nil), nil
		}
		if err := e.bridge.WriteFileURLs(paths); err != nil {
			return "", err
		}
		return ComputeContentHash(item.ContentType, "", "", nil, paths), nil

	case domain.ContentTypeRichText:
		htmlToWrite := item.RichHTML
		if usePlainText {
			htmlToWrite = ""
		}
		if err := e.bridge.WriteText(item.ContentText, htmlToWrite, true); err != nil {
			return "", err
		}
		if htmlToWrite == "" {
			return ComputeContentHash(domain.ContentTypeText, item.ContentText, "", nil, nil), nil
		}
		return ComputeContentHash(domain.ContentTypeRichText, item.ContentText, htmlToWrite, nil, nil), nil

	default:
		text := item.ContentText
		if text == "" {
			text = item.Title
		}
		if err := e.bridge.WriteText(text, "", true); err != nil {
			return "", err
		}
		return ComputeContentHash(item.ContentType, text, "", nil, nil), nil
	}
}

/**
 * finalizePaste 根据直接粘贴意愿与辅助功能授权状态执行模拟粘贴或平滑降级为仅复制。
 */
func (e *PasteExecutor) finalizePaste(
	ctx context.Context,
	wantDirect bool,
	canDirect bool,
	plainText bool,
	targetBundleID string,
	overrideDelay *time.Duration,
) (PasteResult, error) {
	if !wantDirect {
		msg := locales.CommonCopied()
		if plainText {
			msg = locales.PastePlainCopied()
		}
		return PasteResult{
			Action:         PasteActionCopied,
			PlainText:      plainText,
			Message:        msg,
			TargetBundleID: targetBundleID,
		}, nil
	}

	if !canDirect {
		return PasteResult{
			Action:             PasteActionCopied,
			PlainText:          plainText,
			DegradedToCopyOnly: true,
			DegradedReason:     "accessibility_denied",
			Message:            AccessibilityDegradedMessage(),
			TargetBundleID:     targetBundleID,
		}, nil
	}

	delay := e.pasteDelay
	if overrideDelay != nil {
		delay = *overrideDelay
	}
	if delay > 0 {
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return PasteResult{}, ctx.Err()
		case <-timer.C:
		}
	}

	if err := e.bridge.SimulatePaste(); err != nil {
		if errors.Is(err, macbridge.ErrAccessibilityDenied) {
			return PasteResult{
				Action:             PasteActionCopied,
				PlainText:          plainText,
				DegradedToCopyOnly: true,
				DegradedReason:     "accessibility_denied",
				Message:            AccessibilityDegradedMessage(),
				TargetBundleID:     targetBundleID,
			}, nil
		}
		return PasteResult{}, err
	}

	msg := locales.PastePasted()
	if plainText {
		msg = locales.PastePlainPasted()
	}
	return PasteResult{
		Action:         PasteActionPasted,
		PlainText:      plainText,
		Message:        msg,
		TargetBundleID: targetBundleID,
	}, nil
}

/**
 * shouldDirectPaste 结合单次 CopyOnly 选项与全局设置判断是否期望执行直接粘贴。
 */
func (e *PasteExecutor) shouldDirectPaste(copyOnly bool) bool {
	if copyOnly {
		return false
	}
	if e.settings == nil {
		return true
	}
	return e.settings.Current().PasteMode != domain.PasteModeCopyOnly
}

/**
 * shouldUsePlainText 结合单次纯文本开关、全局默认纯文本与目标应用强制纯文本名单判定是否剥离样式。
 */
func (e *PasteExecutor) shouldUsePlainText(forcePlainText bool, targetBundleID string) bool {
	if forcePlainText {
		return true
	}
	if e.settings != nil {
		return e.settings.ShouldForcePlainText(targetBundleID)
	}
	return false
}

/**
 * writeAsSelf 执行一次系统剪贴板写入并向监听引擎登记，彻底阻断回环收录。
 * @param write 执行写入并返回内容哈希的函数。
 */
func (e *PasteExecutor) writeAsSelf(write func() (string, error)) error {
	if gate, ok := e.selfWrite.(SelfWriteGate); ok {
		defer gate.BeginSelfWrite()()
	}
	contentHash, err := write()
	if err != nil {
		return err
	}
	if e.selfWrite != nil {
		e.selfWrite.MarkSelfWrite(e.bridge.PasteboardChangeCount(), contentHash)
	}
	return nil
}

/**
 * extractPlainText 提取记录可用于纯文本直贴的文本正文（优先正文，其次 OCR 文本，最后标题）。
 */
func extractPlainText(item domain.ClipItem) string {
	if item.ContentText != "" {
		return item.ContentText
	}
	if item.OCRText != "" {
		return item.OCRText
	}
	return item.Title
}

/**
 * splitPaths 将按行保存的文件路径正文拆分为非空路径切片。
 */
func splitPaths(text string) []string {
	rawLines := strings.Split(text, "\n")
	out := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

/**
 * loadImageFileAsPNG 读取 PNG / JPEG / WebP / GIF 本地图片文件并统一编码为 PNG 字节流。
 */
func loadImageFileAsPNG(filePath string) ([]byte, error) {
	raw, err := os.ReadFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("clip: read image file %q: %w", filePath, err)
	}
	if len(raw) == 0 {
		return nil, fmt.Errorf("%w: empty image file", domain.ErrInvalidArgument)
	}

	img, format, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("%w: unsupported or corrupted image %q: %v", domain.ErrInvalidArgument, filePath, err)
	}
	if format == "png" {
		return raw, nil
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, fmt.Errorf("clip: encode image to png: %w", err)
	}
	return buf.Bytes(), nil
}

/**
 * resolveLocalPath 展开 ~ 前缀并返回清理后的本地绝对路径。
 */
func resolveLocalPath(rawPath string) (string, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return "", fmt.Errorf("%w: empty file path", domain.ErrInvalidArgument)
	}
	expanded := expandHomePrefix(trimmed)
	absPath, err := filepath.Abs(expanded)
	if err != nil {
		return "", fmt.Errorf("clip: resolve absolute path: %w", err)
	}
	return absPath, nil
}

/**
 * expandHomePrefix 将以 "~/" 开头或等于 "~" 的路径展开为当前用户主目录。
 */
func expandHomePrefix(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return p
}
