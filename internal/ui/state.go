/**
 * Package ui 实现 AmberClipper 的纯 Go 原生无边框毛玻璃界面层，
 * 涵盖双件悬浮剪切板主面板、6 类内容卡片、空格速览、偏好设置与按需权限引导。
 */
package ui

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/settings"
	"github.com/nishiki4love/AmberClipper/internal/textlab"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/internal/window"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * PanelViewMode 标识主面板当前展示的是常规剪贴板历史还是 24 小时轻量回收站。
 */
type PanelViewMode string

const (
	/** PanelViewHistory 表示常规剪贴板历史卡片流视图。 */
	PanelViewHistory PanelViewMode = "history"
	/** PanelViewTrash 表示 24 小时轻量回收站浏览与恢复视图。 */
	PanelViewTrash PanelViewMode = "trash"
)

/**
 * PermissionGuideKind 表示当前展示的系统权限按需引导类型。
 */
type PermissionGuideKind string

const (
	/** PermissionGuideNone 表示不展示权限引导弹窗。 */
	PermissionGuideNone PermissionGuideKind = ""
	/** PermissionGuideAccessibility 表示引导授予“辅助功能”权限（含直接粘贴降级说明）。 */
	PermissionGuideAccessibility PermissionGuideKind = "accessibility"
	/** PermissionGuideScreenRecording 表示引导授予“屏幕录制”权限。 */
	PermissionGuideScreenRecording PermissionGuideKind = "screen_recording"
)

/**
 * SettingsTab 表示偏好设置窗口当前的导航分页标识。
 */
type SettingsTab string

const (
	/** SettingsTabGeneral 表示通用分页（自启动、外观、四套主题、状态栏图标）。 */
	SettingsTabGeneral SettingsTab = "general"
	/** SettingsTabCapture 表示截图与保存分页（自动保存、格式、目录、隐藏面板、贴图跨空间、二维码）。 */
	SettingsTabCapture SettingsTab = "capture"
	/** SettingsTabClipboard 表示剪切板与外观分页（吸附、不透明度、保留策略、粘贴策略）。 */
	SettingsTabClipboard SettingsTab = "clipboard"
	/** SettingsTabPrivacy 表示隐私与安全分页（忽略名单、敏感凭证销毁、安全模糊）。 */
	SettingsTabPrivacy SettingsTab = "privacy"
	/** SettingsTabSync 表示多设备同步分页。 */
	SettingsTabSync SettingsTab = "sync"
	/** SettingsTabShortcuts 表示快捷键与关于分页。 */
	SettingsTabShortcuts SettingsTab = "shortcuts"
)

/**
 * Actions 定义 UI 层与底层业务编排（仓储、粘贴执行器、窗口控制器、系统桥接）解耦所需的回调钩子。
 * 所有回调均可选注入，未注入时界面交互仍保持安全降级且可完整通过 ui.NewTester 验证。
 */
type Actions struct {
	/** OnPaste 执行选中条目粘贴；plainText 为 true 时强制纯文本粘贴。 */
	OnPaste func(item domain.ClipItem, plainText bool)
	/** OnPasteImageFile 将本地图片文件转为图片本体写入剪贴板并粘贴。 */
	OnPasteImageFile func(item domain.ClipItem)
	/** OnRevealInFinder 在 macOS 访达中定位并高亮目标文件或目录。 */
	OnRevealInFinder func(item domain.ClipItem)
	/** OnOpenURL 使用系统默认浏览器打开完整网址。 */
	OnOpenURL func(item domain.ClipItem)
	/** OnCopyCleanURL 清洗追踪参数并复制纯净链接。 */
	OnCopyCleanURL func(item domain.ClipItem)
	/** OnCopyPath 复制文件或目录的规范化绝对路径。 */
	OnCopyPath func(item domain.ClipItem)
	/** OnCopyColor 复制色值指定格式（HEX / RGB / HSL / OKLCH）的文本值。 */
	OnCopyColor func(item domain.ClipItem, format string, value string)
	/**
	 * OnEditSave 保存空格速览中内联编辑后的新标题与正文，item 为编辑开始时的条目。
	 * 上层须以它为基线核对库里的当前内容，已有变化时两份都要保留；结果与界面预期不同时经
	 * ReplaceQuickLookItem 或 ResumeQuickLookEdit 更新速览，并重新提示。
	 */
	OnEditSave func(item domain.ClipItem, newTitle, newContent string)
	/** OnDelete 删除指定剪贴板记录。 */
	OnDelete func(item domain.ClipItem)
	/** OnTogglePin 切换指定记录的置顶保护状态。 */
	OnTogglePin func(item domain.ClipItem)
	/** OnToggleSafeBlur 切换安全模糊隐私遮挡模式。 */
	OnToggleSafeBlur func(enabled bool)
	/** OnLocateInHistory 从搜索或筛选结果定位回完整历史时间线。 */
	OnLocateInHistory func(item domain.ClipItem)
	/** OnResetCenter 将剪切板主面板复位回当前屏幕居中悬浮态。 */
	OnResetCenter func()
	/** OnHidePanel 隐藏剪切板主面板。 */
	OnHidePanel func()
	/** OnTriggerScreenshot 触发区域截图入口。 */
	OnTriggerScreenshot func()
	/** OnTriggerScrollCapture 触发滚动长截图入口。 */
	OnTriggerScrollCapture func()
	/** OnTriggerAnnotate 触发历史图片二次标注入口。 */
	OnTriggerAnnotate func(item domain.ClipItem)
	/** OnTriggerPinToScreen 触发桌面贴图入口。 */
	OnTriggerPinToScreen func(item domain.ClipItem)
	/** OnTriggerOCR 触发离线 OCR 提字入口。 */
	OnTriggerOCR func(item domain.ClipItem)
	/** OnOpenTextWorkshop 触发文本工坊（⌘T）入口。 */
	OnOpenTextWorkshop func()
	/** OnOpenAccessibilitySettings 跳转系统设置“隐私与安全性 > 辅助功能”。 */
	OnOpenAccessibilitySettings func()
	/** OnOpenScreenRecordingSettings 跳转系统设置“隐私与安全性 > 屏幕录制”。 */
	OnOpenScreenRecordingSettings func()
	/** OnCheckAccessibility 重新检测辅助功能权限，返回是否已获授权。 */
	OnCheckAccessibility func() bool
	/** OnReload 按最新检索与筛选条件重新加载历史列表。 */
	OnReload func(query domain.SearchQuery)
	/** OnUpdateSettings 持久化或同步偏好设置变更。 */
	OnUpdateSettings func(mutate func(*domain.AppSettings))
	/** OnChooseScreenshotSaveDir 打开系统目录选择面板以设置默认截图保存目录。 */
	OnChooseScreenshotSaveDir func()
	/** OnOpenDataDir 在访达中打开应用本地数据目录。 */
	OnOpenDataDir func()
	/** OnCheckScreenRecording 重新检测屏幕录制权限，返回是否已获授权。 */
	OnCheckScreenRecording func() bool
	/** OnRequestScreenRecording 主动请求系统屏幕录制权限，返回是否已获授权。 */
	OnRequestScreenRecording func() bool
	/** OnOpenImageViewer 打开独立无边框毛玻璃看图预览窗，传入当前图片列表与起始索引。 */
	OnOpenImageViewer func(items []domain.ClipItem, initialIndex int)
	/** OnMergePaste 对多选条目执行合并粘贴。 */
	OnMergePaste func(items []domain.ClipItem)
	/** OnAddToQueue 将多选条目批量加入顺序粘贴队列。 */
	OnAddToQueue func(items []domain.ClipItem)
	/** OnBatchDelete 对多选条目执行批量软删除入回收站。 */
	OnBatchDelete func(items []domain.ClipItem)
	/** OnBuildCollagePreview 在后台线程生成多选拼图的实时缩略预览位图。 */
	OnBuildCollagePreview func(items []domain.ClipItem, cfg domain.CollageSettings) (*ui.Bitmap, error)
	/** OnStitchCollage 执行多选图片一键拼图合成；openEditor 为 true 时合成后立即进入标注态。 */
	OnStitchCollage func(items []domain.ClipItem, req domain.CollageRequest, openEditor bool)

	/** OnOpenTrash 切入主面板 24 小时回收站视图时触发，供上层刷新回收站列表。 */
	OnOpenTrash func()
	/** OnRestoreTrashItem 在回收站中恢复单条软删除记录。 */
	OnRestoreTrashItem func(item domain.ClipItem)
	/** OnHardDeleteTrashItem 在回收站中彻底物理删除单条记录及媒体。 */
	OnHardDeleteTrashItem func(item domain.ClipItem)
	/** OnRestoreAllTrash 在回收站中一键恢复全部记录。 */
	OnRestoreAllTrash func()
	/** OnEmptyTrash 经二次确认后彻底清空回收站。 */
	OnEmptyTrash func()
	/** OnEmptyTrashFromSettings 在设置页经二次确认后彻底清空回收站。 */
	OnEmptyTrashFromSettings func()
	/** OnClearUnpinnedHistory 在设置页经二次确认后清空全部未置顶历史。 */
	OnClearUnpinnedHistory func()
	/** OnOpenTextWorkshopItem 携带当前焦点条目打开 ⌘T 双栏文本工坊。 */
	OnOpenTextWorkshopItem func(item domain.ClipItem)
	/** OnStripZeroWidth 在卡片直接点击「清除零宽」时触发，传入条目与清洗后的纯文本。 */
	OnStripZeroWidth func(item domain.ClipItem, cleaned string)
	/** OnToggleQueueCapsule 点击底栏「顺序队列 N」切换边缘悬浮队列胶囊显隐或展开态时触发。 */
	OnToggleQueueCapsule func()
	/** OnEnqueueItem 按 ⌘⇧C 或在速览点击「加入队列」将单条记录送入顺序粘贴队列时触发。 */
	OnEnqueueItem func(item domain.ClipItem)
	/** OnEnqueueSplitText 将文本按指定分隔符拆分入队时触发。 */
	OnEnqueueSplitText func(text string, delimiter domain.QueueSplitDelimiter)
	/** OnPasteNextQueue 执行顺序粘贴队列下一项出队粘贴。 */
	OnPasteNextQueue func()
	/** OnOpenTemplateModal 覆盖默认内置动态模板填参窗开启行为（可选）。 */
	OnOpenTemplateModal func(item domain.ClipItem)
	/** OnPasteRenderedTemplate 动态模板填参完成点击「粘贴结果」时触发。 */
	OnPasteRenderedTemplate func(item domain.ClipItem, rendered string)
	/** OnCopyRenderedTemplate 动态模板填参完成点击「仅复制」时触发。 */
	OnCopyRenderedTemplate func(item domain.ClipItem, rendered string)

	/** PinboardEditor 为分组规则编辑器的业务回调（预览计算、保存、删除与取消）。 */
	PinboardEditor PinboardEditorActions
	/** Vault 为私密分组弹窗的业务回调（创建、解锁、改口令与锁定）。 */
	Vault VaultModalActions
	/** Batch3 为设置页会议保护、私密分组与 OCR 模型区块的业务回调。 */
	Batch3 Batch3SettingsActions
	/** OnEditPinboard 请求编辑已有分组，由上层解析规则后调用 st.PinboardEditor.OpenSpec。 */
	OnEditPinboard func(board domain.Pinboard)
	/** OnLockedPinboardSelected 进入未解锁的私密分组或点击「解锁」时触发，由上层打开解锁弹窗。 */
	OnLockedPinboardSelected func(board domain.Pinboard)
	/** OnAssignPinboard 把条目归入指定分组，pinboardID 为 0 表示移出分组。 */
	OnAssignPinboard func(items []domain.ClipItem, pinboardID int64)
	/** OnLoadEncryptedMedia 返回加密条目解密后的图片字节，role 为 "thumb" 或 "original"；在后台 goroutine 调用，实现须并发安全。 */
	OnLoadEncryptedMedia func(item domain.ClipItem, role string) ([]byte, error)
	/** OnPrivateActivity 在用户编辑私密条目或填写私密模板时触发，上层据此推迟该分组的空闲锁定。 */
	OnPrivateActivity func(pinboardID int64)

	/**
	 * OnLoadNearbyContext 在速览打开普通图片时于 UI 线程触发。上层应先同步读取 NearbyContextGeneration，
	 * 再到后台查询，最后回到 UI 线程把代次号与结果一并交给 SetNearbyContext。
	 */
	OnLoadNearbyContext func(item domain.ClipItem)
	/** OnCopyItem 把条目按原类型写入系统剪贴板，不触发粘贴，并由上层给出结果提示。 */
	OnCopyItem func(item domain.ClipItem)
	/** OnChangeLanguage 在偏好保存后切换界面语言，tag 为空表示跟随系统，否则为 zh-Hans 或 en。 */
	OnChangeLanguage func(tag string)
	/** OnLoadLatestItem 读取库里的最新条目，进入编辑之前据此刷新速览，语义见 ItemLoader。 */
	OnLoadLatestItem ItemLoader
	/** Sync 为设置页同步分页的业务回调。 */
	Sync SyncSettingsActions
	/** StorageMigration 为资料库位置与迁移弹窗的业务回调。 */
	StorageMigration StorageMigrationActions
}

/**
 * PanelState 持有 AmberClipper 剪切板主面板、空格速览、偏好设置与权限引导的全部响应式信号状态。
 * 切片、映射与包含切片的结构体状态均使用 ui.NewSignalFunc 托管，每次更新均构造副本以保证不可变语义。
 */
type PanelState struct {
	/** SettingsService 为可选的偏好设置领域服务，注入后支持主题与配置联动。 */
	SettingsService *settings.Service
	/** Actions 为外部业务动作回调集合。 */
	Actions Actions

	/** Settings 持有当前生效的应用偏好设置快照。 */
	Settings *ui.Signal[domain.AppSettings]
	/** SystemDark 记录当前系统是否处于深色外观模式。 */
	SystemDark *ui.Signal[bool]
	/** Theme 为由 Settings 与 SystemDark 自动派生的响应式语义主题 Token。 */
	Theme *ui.Memo[theme.Theme]
	/** subThemeSig 同步主面板最新主题快照，供内置回收站、确认弹窗与动态模板子视图共用。 */
	subThemeSig *ui.Signal[theme.Theme]

	/** ViewMode 标识主面板当前处于常规剪贴板历史或 24 小时回收站视图。 */
	ViewMode *ui.Signal[PanelViewMode]
	/** TrashState 持有内置 24 小时回收站子视图的全部响应式状态。 */
	TrashState *TrashViewState
	/** TrashCount 记录当前回收站待清理条数（> 0 时在底栏展示「回收站 N」入口）。 */
	TrashCount *ui.Signal[int]
	/** ConfirmDialog 持有主面板与设置页共用的无边框毛玻璃二次确认弹窗状态。 */
	ConfirmDialog *ConfirmDialogState
	/** TemplateModal 持有动态模板填参实时预览窗状态。 */
	TemplateModal *TemplateModalState
	/** PinboardEditor 持有分组与规则编辑器状态。 */
	PinboardEditor *PinboardEditorState
	/** VaultModal 持有私密分组口令弹窗状态。 */
	VaultModal *VaultModalState
	/** Batch3 持有会议保护、私密分组与 OCR 模型设置区块状态。 */
	Batch3 *Batch3SettingsState
	/** Sync 持有同步分页的状态。 */
	Sync *SyncSettingsState
	/** StorageMigration 持有资料库位置与迁移弹窗的状态。 */
	StorageMigration *StorageMigrationState
	/** activeTemplateItem 保存当前正在填参的动态模板条目副本。 */
	activeTemplateItem domain.ClipItem

	/** LayoutMode 表示主面板当前内部卡片排版模式（grid_3x2 / gallery_5 / drawer_list）。 */
	LayoutMode *ui.Signal[window.PanelLayoutMode]
	/** DockEdge 表示主面板当前悬浮或四边吸附位置。 */
	DockEdge *ui.Signal[window.DockEdge]
	/** SnapPreviewText 表示拖动靠近屏幕四边热区时的吸附预览提示文案。 */
	SnapPreviewText *ui.Signal[string]

	/** Query 为顶部搜滤胶囊条中的实时搜索关键词。 */
	Query *ui.Signal[string]
	/** TypeFilter 为当前选中的内容类型筛选条件，空值表示全部类型。 */
	TypeFilter *ui.Signal[domain.ContentType]
	/** TimeFilter 为当前选中的时间范围筛选条件。 */
	TimeFilter *ui.Signal[domain.TimeRange]
	/** SourceAppFilter 为当前选中的来源应用名称筛选条件。 */
	SourceAppFilter *ui.Signal[string]
	/** TopSourceApps 保存动态高频来源应用统计（最多前 6 个）。 */
	TopSourceApps *ui.Signal[[]domain.SourceAppStat]
	/** FilterBarExpanded 控制胶囊条下方二次筛选行是否处于手动展开态。 */
	FilterBarExpanded *ui.Signal[bool]

	/** Pinboards 保存分组列表，用于在胶囊条中区纯文字切换。 */
	Pinboards *ui.Signal[[]domain.Pinboard]
	/** ActivePinboardID 为当前激活分组 ID，0 表示“全部历史”。 */
	ActivePinboardID *ui.Signal[int64]
	/** UnlockedPinboards 记录当前会话内已解锁的私密分组 ID 集合，仅经 SetPinboardUnlocked 写入。 */
	UnlockedPinboards *ui.Signal[map[int64]bool]

	/** Items 保存当前页剪贴板历史条目切片（按 120 条分页）。 */
	Items *ui.Signal[[]domain.ClipItem]
	/** SelectedIndex 表示当前聚焦卡片在 Items 中的 0 起始索引。 */
	SelectedIndex *ui.Signal[int]
	/** SelectedIDs 保存 ⌘ 多选与 ⇧ 连选命中的剪贴板条目 ID 集合。 */
	SelectedIDs *ui.Signal[map[int64]bool]
	/** SelectionAnchor 记录 ⇧ 区间连选的起始索引，-1 表示未锚定。 */
	SelectionAnchor *ui.Signal[int]
	/** CollageOpen 控制多选图片拼图配置浮层的显隐状态。 */
	CollageOpen *ui.Signal[bool]
	/** CollageConfig 保存当前拼图浮层的布局、间距、对齐与底色配置。 */
	CollageConfig *ui.Signal[domain.CollageSettings]
	/** CollagePreview 保存异步合成的多选拼图实时缩略预览位图。 */
	CollagePreview *ui.Signal[*ui.Bitmap]
	/** Total 表示当前筛选条件下的总记录条数。 */
	Total *ui.Signal[int]
	/** PageOffset 表示分页偏移量（120 条每页）。 */
	PageOffset *ui.Signal[int]
	/** QueueCount 表示当前顺序粘贴队列中的待粘贴条目数量。 */
	QueueCount *ui.Signal[int]

	/** QuickLookOpen 控制空格速览浮窗的显示状态。 */
	QuickLookOpen *ui.Signal[bool]
	/** QuickLookItem 保存当前速览展示的条目副本指针。 */
	QuickLookItem *ui.Signal[*domain.ClipItem]
	/** QuickLookEditMode 控制速览中文本/代码/模板是否处于内联编辑态。 */
	QuickLookEditMode *ui.Signal[bool]
	/** QuickLookDraftTitle 保存内联编辑中的标题草稿。 */
	QuickLookDraftTitle *ui.Signal[string]
	/** QuickLookDraftContent 保存内联编辑中的正文草稿。 */
	QuickLookDraftContent *ui.Signal[string]
	/** QuickLookChange 表示编辑期间库里的条目发生的变化，不在编辑时恒为空。 */
	QuickLookChange *ui.Signal[QuickLookChange]
	/** quickLookLatest 保存编辑期间到达的新版本，取消编辑后展示，只在 UI 线程读写。 */
	quickLookLatest *domain.ClipItem
	/** QuickLookZoom 保存图片速览缩放倍率（1.0 / 1.5 / 2.0）。 */
	QuickLookZoom *ui.Signal[float64]
	/** NearbyContext 保存当前图片速览的邻近记录，只经 SetNearbyContext 写入。 */
	NearbyContext *ui.Signal[[]clip.ContextEntry]
	/** NearbyExpanded 控制窄窗下邻近记录折叠区的展开状态。 */
	NearbyExpanded *ui.Signal[bool]
	/** quickLookOrigin 保存从图片跳到关联记录时的原图，为空表示没有可返回的原图。 */
	quickLookOrigin *ui.Signal[*domain.ClipItem]
	/** nearbyGeneration 为邻近查询的代次号，只在 UI 线程读写。 */
	nearbyGeneration uint64

	/** RevealedSecrets 仅在内存中记录允许临时明文展示的敏感凭证 ID 集合，退出速览或隐藏面板时一键清空。 */
	RevealedSecrets *ui.Signal[map[int64]bool]
	/** SafeBlurEnabled 为实际生效的安全模糊状态，恒等于 Settings.SafeBlurEnabled（手动值）与 AutoSafeBlur 之或，外部只读。 */
	SafeBlurEnabled *ui.Signal[bool]
	/** AutoSafeBlur 表示会议或录屏检测触发的自动模糊，经 SetAutoSafeBlur 写入。 */
	AutoSafeBlur *ui.Signal[bool]
	/** ToastMessage 保存轻量无边框提示横幅内容。 */
	ToastMessage *ui.Signal[string]
	/** SettingsNotice 保存设置界面标题下方的操作结果，内置设置页与独立设置窗共用。 */
	SettingsNotice *ui.Signal[SettingsNotice]
	/** LibraryOffline 为资料库暂时不可用的状态，由上层在断开与恢复时写入。 */
	LibraryOffline *ui.Signal[LibraryOffline]
	/** preferencesVisible 表示独立设置窗正在显示，经 SetPreferencesVisible 写入，只在 UI 线程读写。 */
	preferencesVisible bool

	/** SettingsOpen 控制内置偏好设置覆盖层的显隐状态。 */
	SettingsOpen *ui.Signal[bool]
	/** SettingsTab 记录偏好设置当前激活分页。 */
	SettingsTab *ui.Signal[SettingsTab]
	/** PermissionGuideKind 记录当前展示的按需权限引导类型。 */
	PermissionGuideKind *ui.Signal[PermissionGuideKind]

	/** NewIgnoredBundleDraft 保存隐私设置页待添加的忽略应用 Bundle ID 输入草稿。 */
	NewIgnoredBundleDraft *ui.Signal[string]
	/** NewForcePlainBundleDraft 保存粘贴设置页待添加的强制纯文本应用 Bundle ID 输入草稿。 */
	NewForcePlainBundleDraft *ui.Signal[string]

	/** Now 用于计算敏感凭证销毁倒计时的基准时间，支持测试注入确定性时钟。 */
	Now *ui.Signal[time.Time]

	/** searchInput 保存顶部搜索框元素句柄，供 ⌘F / 呼出聚焦调用。 */
	searchInput ui.Element

	/** secureThumbs 缓存加密条目的解密位图，锁定时按分组清空。 */
	secureThumbs *secureThumbCache
}

/**
 * NewPanelState 初始化完整的主面板响应式状态模型。
 * 当传入非空 SettingsService 时自动读取当前配置；否则使用 DefaultAppSettings。
 * @param svc 可选的偏好设置服务。
 * @param actions UI 交互动作回调集合。
 * @returns 初始化完成的 PanelState 指针。
 */
func NewPanelState(svc *settings.Service, actions Actions) *PanelState {
	cfg := domain.DefaultAppSettings()
	if svc != nil {
		cfg = svc.Current()
	}

	dockEdge := window.DockEdge(cfg.DockEdge)
	if !dockEdge.Valid() {
		dockEdge = window.DockCenter
	}

	settingsSig := ui.NewSignalFunc(cfg.Clone(), nil)
	systemDarkSig := ui.NewSignal(false)
	themeMemo := ui.NewMemo(func() theme.Theme {
		curCfg := settingsSig.Get()
		dark := systemDarkSig.Get()
		return theme.Resolve(curCfg.ThemePack, curCfg.AppearanceMode, dark).ApplyPanelOpacity(curCfg.PanelOpacity)
	})
	initTheme := theme.Resolve(cfg.ThemePack, cfg.AppearanceMode, false).ApplyPanelOpacity(cfg.PanelOpacity)
	subThemeSig := ui.NewSignal(initTheme)

	st := &PanelState{
		SettingsService:          svc,
		Actions:                  actions,
		Settings:                 settingsSig,
		SystemDark:               systemDarkSig,
		Theme:                    themeMemo,
		subThemeSig:              subThemeSig,
		ViewMode:                 ui.NewSignal(PanelViewHistory),
		TrashCount:               ui.NewSignal(0),
		ConfirmDialog:            NewConfirmDialogState(subThemeSig),
		LayoutMode:               ui.NewSignal(window.LayoutModeForEdge(dockEdge)),
		DockEdge:                 ui.NewSignal(dockEdge),
		SnapPreviewText:          ui.NewSignal(""),
		Query:                    ui.NewSignal(""),
		TypeFilter:               ui.NewSignal(domain.ContentType("")),
		TimeFilter:               ui.NewSignal(domain.TimeRangeAll),
		SourceAppFilter:          ui.NewSignal(""),
		TopSourceApps:            ui.NewSignalFunc([]domain.SourceAppStat{}, nil),
		FilterBarExpanded:        ui.NewSignal(false),
		Pinboards:                ui.NewSignalFunc([]domain.Pinboard{}, nil),
		ActivePinboardID:         ui.NewSignal[int64](0),
		UnlockedPinboards:        ui.NewSignalFunc(map[int64]bool{}, nil),
		Items:                    ui.NewSignalFunc([]domain.ClipItem{}, nil),
		SelectedIndex:            ui.NewSignal(0),
		SelectedIDs:              ui.NewSignalFunc(map[int64]bool{}, nil),
		SelectionAnchor:          ui.NewSignal(-1),
		CollageOpen:              ui.NewSignal(false),
		CollageConfig:            ui.NewSignal(cfg.Collage.Normalize()),
		CollagePreview:           ui.NewSignal[*ui.Bitmap](nil),
		Total:                    ui.NewSignal(0),
		PageOffset:               ui.NewSignal(0),
		QueueCount:               ui.NewSignal(0),
		QuickLookOpen:            ui.NewSignal(false),
		QuickLookItem:            ui.NewSignalFunc[*domain.ClipItem](nil, nil),
		QuickLookEditMode:        ui.NewSignal(false),
		QuickLookDraftTitle:      ui.NewSignal(""),
		QuickLookDraftContent:    ui.NewSignal(""),
		QuickLookChange:          ui.NewSignal(QuickLookUnchanged),
		QuickLookZoom:            ui.NewSignal(1.0),
		NearbyContext:            ui.NewSignalFunc([]clip.ContextEntry{}, nil),
		NearbyExpanded:           ui.NewSignal(false),
		quickLookOrigin:          ui.NewSignalFunc[*domain.ClipItem](nil, nil),
		RevealedSecrets:          ui.NewSignalFunc(map[int64]bool{}, nil),
		SafeBlurEnabled:          ui.NewSignal(cfg.SafeBlurEnabled),
		AutoSafeBlur:             ui.NewSignal(false),
		ToastMessage:             ui.NewSignal(""),
		SettingsNotice:           ui.NewSignal(SettingsNotice{}),
		LibraryOffline:           ui.NewSignal(LibraryOffline{}),
		SettingsOpen:             ui.NewSignal(false),
		SettingsTab:              ui.NewSignal(SettingsTabGeneral),
		PermissionGuideKind:      ui.NewSignal(PermissionGuideNone),
		NewIgnoredBundleDraft:    ui.NewSignal(""),
		NewForcePlainBundleDraft: ui.NewSignal(""),
		Now:                      ui.NewSignal(time.Now()),
		secureThumbs:             newSecureThumbCache(),
	}

	st.TrashState = NewTrashViewState(subThemeSig, TrashViewActions{
		OnRestore: func(item domain.ClipItem) {
			st.TrashCount.Set(len(st.TrashState.Items.Peek()))
			if st.Actions.OnRestoreTrashItem != nil {
				st.Actions.OnRestoreTrashItem(item)
			}
		},
		OnHardDelete: func(item domain.ClipItem) {
			st.TrashCount.Set(len(st.TrashState.Items.Peek()))
			if st.Actions.OnHardDeleteTrashItem != nil {
				st.Actions.OnHardDeleteTrashItem(item)
			}
		},
		OnRestoreAll: func() {
			st.TrashCount.Set(0)
			if st.Actions.OnRestoreAllTrash != nil {
				st.Actions.OnRestoreAllTrash()
			}
		},
		OnEmptyTrash: func() {
			st.TrashCount.Set(0)
			if st.Actions.OnEmptyTrash != nil {
				st.Actions.OnEmptyTrash()
			}
		},
		OnBack: func() {
			st.CloseTrashView()
		},
	})
	st.TrashState.Confirm = st.ConfirmDialog
	if cfg.TrashRetentionHours > 0 {
		st.TrashState.RetentionHours.Set(cfg.TrashRetentionHours)
	}

	st.TemplateModal = NewTemplateModalState(subThemeSig, TemplateModalActions{
		OnPaste: func(rendered string) {
			item := st.activeTemplateItem
			if st.Actions.OnPasteRenderedTemplate != nil {
				st.Actions.OnPasteRenderedTemplate(item, rendered)
				return
			}
			copied := item
			copied.ContentText = rendered
			st.pasteItem(copied, false)
		},
		OnCopy: func(rendered string) {
			item := st.activeTemplateItem
			if st.Actions.OnCopyRenderedTemplate != nil {
				st.Actions.OnCopyRenderedTemplate(item, rendered)
				return
			}
			st.ShowToast(locales.PanelTemplateCopied())
		},
		OnInput: func() {
			st.notePrivateActivity(st.activeTemplateItem)
		},
	})

	st.initBatch3States(cfg)
	st.initBatch4States(cfg)
	st.watchPrivateEditing()

	return st
}

/**
 * PostUpdate 在后台 goroutine 需要修改 UI 状态时，安全将状态更新派发回 MyGo 主线程。
 * @param c 在视图或事件处理器中提前捕获的 ui.Context。
 * @param fn 需要在 UI 主线程执行的状态写入回调。
 */
func PostUpdate(c *ui.Context, fn func()) {
	if fn == nil {
		return
	}
	if c != nil {
		c.Post(fn)
		return
	}
	fn()
}

/**
 * SyncFromSettings 将外部偏好设置快照同步至全部关联 UI 信号。
 * @param cfg 最新的应用偏好设置。
 */
func (st *PanelState) SyncFromSettings(cfg domain.AppSettings) {
	norm := cfg.Normalize()
	st.Settings.Set(norm)
	st.recomputeSafeBlur()
	st.syncBatch3Settings(norm)
	st.Sync.applySettings(norm)
	st.CollageConfig.Set(norm.Collage.Normalize())
	if st.TrashState != nil && norm.TrashRetentionHours > 0 {
		st.TrashState.RetentionHours.Set(norm.TrashRetentionHours)
	}
	st.syncSubTheme()
	edge := window.DockEdge(norm.DockEdge)
	if edge.Valid() {
		st.DockEdge.Set(edge)
		st.LayoutMode.Set(window.LayoutModeForEdge(edge))
	}
}

/**
 * SetSystemDark 更新当前系统深浅色状态，触发主题信号热切换。
 * @param dark true 表示系统为深色外观。
 */
func (st *PanelState) SetSystemDark(dark bool) {
	st.SystemDark.Set(dark)
	st.syncSubTheme()
}

func (st *PanelState) syncSubTheme() {
	if st.subThemeSig == nil {
		return
	}
	curCfg := st.Settings.Peek()
	dark := st.SystemDark.Peek()
	st.subThemeSig.Set(theme.Resolve(curCfg.ThemePack, curCfg.AppearanceMode, dark).ApplyPanelOpacity(curCfg.PanelOpacity))
}

/**
 * SetDockEdge 更新当前面板停靠边，并同步切换内部卡片排版模式（grid_3x2 / gallery_5 / drawer_list）。
 * @param edge 目标停靠边。
 */
func (st *PanelState) SetDockEdge(edge window.DockEdge) {
	if !edge.Valid() {
		edge = window.DockCenter
	}
	st.DockEdge.Set(edge)
	st.LayoutMode.Set(window.LayoutModeForEdge(edge))
}

/**
 * SetItems 拷贝并替换当前展示的历史条目切片与总数，自动将选中索引钳制在有效范围内。
 * 当前激活分组处于锁定态时忽略传入内容：上层在锁定前发出的检索可能迟到，不能让私密内容回到界面。
 * @param items 新的条目列表。
 * @param total 当前筛选条件下的总条数。
 */
func (st *PanelState) SetItems(items []domain.ClipItem, total int) {
	if st.ActivePinboardLocked() {
		items, total = nil, 0
	}
	copied := slices.Clone(items)
	if copied == nil {
		copied = []domain.ClipItem{}
	}
	st.Items.Set(copied)
	if total < len(copied) {
		total = len(copied)
	}
	st.Total.Set(total)

	idx := st.SelectedIndex.Peek()
	if len(copied) == 0 {
		st.SelectedIndex.Set(0)
	} else if idx < 0 {
		st.SelectedIndex.Set(0)
	} else if idx >= len(copied) {
		st.SelectedIndex.Set(len(copied) - 1)
	}
}

/**
 * SetPinboards 拷贝并替换分组列表。
 * @param boards 最新分组列表。
 */
func (st *PanelState) SetPinboards(boards []domain.Pinboard) {
	copied := slices.Clone(boards)
	if copied == nil {
		copied = []domain.Pinboard{}
	}
	st.Pinboards.Set(copied)
	st.reconcilePinboards(copied)
}

/**
 * SetTopSourceApps 拷贝并更新高频来源应用列表（自动截取前 6 个）。
 * @param apps 来源应用统计切片。
 */
func (st *PanelState) SetTopSourceApps(apps []domain.SourceAppStat) {
	if len(apps) > 6 {
		apps = apps[:6]
	}
	copied := slices.Clone(apps)
	if copied == nil {
		copied = []domain.SourceAppStat{}
	}
	st.TopSourceApps.Set(copied)
}

/**
 * CurrentSearchQuery 基于当前非响应式快照构造标准的领域检索参数（单页 120 条）。
 * @returns 完整的 domain.SearchQuery。
 */
func (st *PanelState) CurrentSearchQuery() domain.SearchQuery {
	q := domain.SearchQuery{
		Keyword:   strings.TrimSpace(st.Query.Peek()),
		TimeRange: st.TimeFilter.Peek(),
		SourceApp: strings.TrimSpace(st.SourceAppFilter.Peek()),
		Limit:     domain.DefaultSearchPageSize,
		Offset:    st.PageOffset.Peek(),
	}
	if tf := st.TypeFilter.Peek(); tf != "" {
		q.ContentTypes = []domain.ContentType{tf}
	}
	if pid := st.ActivePinboardID.Peek(); pid > 0 {
		idCopy := pid
		q.PinboardID = &idCopy
	}
	return q
}

/**
 * TriggerReload 通知外部业务层按最新检索与筛选条件重新加载列表，同时重置临时明文凭证集合。
 * 当前激活分组处于锁定态时只清空列表，不发起检索。
 */
func (st *PanelState) TriggerReload() {
	st.ClearRevealedSecrets()
	if st.ActivePinboardLocked() {
		st.clearPanelContent()
		return
	}
	if st.Actions.OnReload != nil {
		st.Actions.OnReload(st.CurrentSearchQuery())
	}
}

/**
 * HasActiveFilter 判断当前是否存在未清空的搜索词或类型/时间/来源筛选条件（使用 Peek，供处理器调用）。
 * @returns 存在任一激活搜索或筛选时返回 true。
 */
func (st *PanelState) HasActiveFilter() bool {
	if strings.TrimSpace(st.Query.Peek()) != "" {
		return true
	}
	if st.TypeFilter.Peek() != "" {
		return true
	}
	tf := st.TimeFilter.Peek()
	if tf != "" && tf != domain.TimeRangeAll {
		return true
	}
	if strings.TrimSpace(st.SourceAppFilter.Peek()) != "" {
		return true
	}
	return false
}

/**
 * HasActiveFilterReactive 以响应式方式读取是否存在激活搜索或筛选，专供 ui.Show 或派生绑定使用。
 * @returns 存在任一激活搜索或筛选时返回 true。
 */
func (st *PanelState) HasActiveFilterReactive() bool {
	if strings.TrimSpace(st.Query.Get()) != "" {
		return true
	}
	if st.TypeFilter.Get() != "" {
		return true
	}
	tf := st.TimeFilter.Get()
	if tf != "" && tf != domain.TimeRangeAll {
		return true
	}
	if strings.TrimSpace(st.SourceAppFilter.Get()) != "" {
		return true
	}
	return false
}

/**
 * IsFilterBarVisibleReactive 响应式判断二次筛选条是否需要展开。
 * 仅当用户手动打开漏斗筛选开关、输入搜索词或任一筛选条件激活时展开，默认保持胶囊单行纯净。
 * @returns 需要展示二次筛选条时返回 true。
 */
func (st *PanelState) IsFilterBarVisibleReactive() bool {
	if st.FilterBarExpanded.Get() {
		return true
	}
	return st.HasActiveFilterReactive()
}

/**
 * ToggleFilterBar 切换胶囊条下方二次筛选条的展开与收起状态。
 */
func (st *PanelState) ToggleFilterBar() {
	st.FilterBarExpanded.Set(!st.FilterBarExpanded.Peek())
}

/**
 * ClearSearchAndFilters 清空搜索关键词及全部类型、时间、来源筛选条件并收起筛选条，随后触发列表刷新。
 */
func (st *PanelState) ClearSearchAndFilters() {
	st.Query.Set("")
	st.TypeFilter.Set("")
	st.TimeFilter.Set(domain.TimeRangeAll)
	st.SourceAppFilter.Set("")
	st.FilterBarExpanded.Set(false)
	st.PageOffset.Set(0)
	st.SelectedIndex.Set(0)
	st.TriggerReload()
}

/**
 * SetTypeFilter 切换内容类型筛选条件并重新加载列表。
 * @param ct 目标内容类型，传空值表示全部。
 */
func (st *PanelState) SetTypeFilter(ct domain.ContentType) {
	if st.TypeFilter.Peek() == ct {
		st.TypeFilter.Set("")
	} else {
		st.TypeFilter.Set(ct)
	}
	st.PageOffset.Set(0)
	st.SelectedIndex.Set(0)
	st.TriggerReload()
}

/**
 * SetTimeFilter 切换时间范围筛选条件并重新加载列表。
 * @param tr 目标时间范围。
 */
func (st *PanelState) SetTimeFilter(tr domain.TimeRange) {
	if tr == "" {
		tr = domain.TimeRangeAll
	}
	st.TimeFilter.Set(tr)
	st.PageOffset.Set(0)
	st.SelectedIndex.Set(0)
	st.TriggerReload()
}

/**
 * SetSourceAppFilter 切换高频来源应用筛选条件并重新加载列表；重复点击同一应用则取消筛选。
 * @param appName 目标来源应用名。
 */
func (st *PanelState) SetSourceAppFilter(appName string) {
	if st.SourceAppFilter.Peek() == appName {
		st.SourceAppFilter.Set("")
	} else {
		st.SourceAppFilter.Set(appName)
	}
	st.PageOffset.Set(0)
	st.SelectedIndex.Set(0)
	st.TriggerReload()
}

/**
 * SelectPinboard 切换激活分组（0 表示“全部历史”）并触发重新加载，从回收站点选分组时同时回到历史视图。
 * 目标为未解锁的私密分组时只激活标签并清空列表，随后触发 OnLockedPinboardSelected，不发起检索。
 * @param id 分组主键 ID。
 */
func (st *PanelState) SelectPinboard(id int64) {
	st.CloseTrashView()
	st.ActivePinboardID.Set(id)
	st.PageOffset.Set(0)
	st.SelectedIndex.Set(0)
	st.TriggerReload()
	st.RequestUnlockActivePinboard()
}

/**
 * CyclePinboard 按步长 delta（+1 或 -1）在“全部历史”与所有分组间循环切换，对应 ⌘] 与 ⌘[。
 * @param delta 切换方向（+1 下一组，-1 上一组）。
 */
func (st *PanelState) CyclePinboard(delta int) {
	// 切组快捷键是全局注册的，不受浮层遮挡，迁移期间的检索会一直等到数据库解冻。
	if st.StorageMigration.Running() {
		return
	}
	boards := st.Pinboards.Peek()
	ids := make([]int64, 0, len(boards)+1)
	ids = append(ids, 0)
	for _, b := range boards {
		ids = append(ids, b.ID)
	}
	if len(ids) <= 1 {
		return
	}
	cur := st.ActivePinboardID.Peek()
	curPos := 0
	for i, id := range ids {
		if id == cur {
			curPos = i
			break
		}
	}
	nextPos := (curPos + delta) % len(ids)
	if nextPos < 0 {
		nextPos += len(ids)
	}
	st.SelectPinboard(ids[nextPos])
}

/**
 * LocateSelectedInHistory 从当前筛选或搜索结果定位到完整历史时间线。
 */
func (st *PanelState) LocateSelectedInHistory() {
	item, ok := st.SelectedItem()
	st.Query.Set("")
	st.TypeFilter.Set("")
	st.TimeFilter.Set(domain.TimeRangeAll)
	st.SourceAppFilter.Set("")
	st.ActivePinboardID.Set(0)
	st.PageOffset.Set(0)
	if ok && st.Actions.OnLocateInHistory != nil {
		st.Actions.OnLocateInHistory(item)
		return
	}
	st.TriggerReload()
}

/**
 * SelectedItem 返回当前选中卡片对应的条目副本。
 * @returns 当前选中条目及是否存在标志。
 */
func (st *PanelState) SelectedItem() (domain.ClipItem, bool) {
	items := st.Items.Peek()
	idx := st.SelectedIndex.Peek()
	if idx < 0 || idx >= len(items) {
		return domain.ClipItem{}, false
	}
	return items[idx], true
}

/**
 * MoveSelection 按一维偏移移动当前选中卡片索引并自动边界钳制。
 * @param delta 移动步长。
 */
func (st *PanelState) MoveSelection(delta int) {
	items := st.Items.Peek()
	if len(items) == 0 {
		st.SelectedIndex.Set(0)
		return
	}
	next := st.SelectedIndex.Peek() + delta
	if next < 0 {
		next = 0
	}
	if next >= len(items) {
		next = len(items) - 1
	}
	st.SelectedIndex.Set(next)
}

/**
 * MoveSelectionByDirection 按当前面板布局模式（3×2 网格 / 5 卡画廊 / 单列抽屉）处理方向键切卡。
 * @param dx 水平方向增量（-1 左，+1 右）。
 * @param dy 垂直方向增量（-1 上，+1 下）。
 */
func (st *PanelState) MoveSelectionByDirection(dx, dy int) {
	mode := st.LayoutMode.Peek()
	switch mode {
	case window.LayoutGrid3x2:
		if dx != 0 {
			st.MoveSelection(dx)
		}
		if dy != 0 {
			st.MoveSelection(dy * 3)
		}
	case window.LayoutGallery5:
		if dx != 0 {
			st.MoveSelection(dx)
		} else if dy != 0 {
			st.MoveSelection(dy)
		}
	case window.LayoutDrawerList:
		if dy != 0 {
			st.MoveSelection(dy)
		} else if dx != 0 {
			st.MoveSelection(dx)
		}
	default:
		st.MoveSelection(dx + dy)
	}
}

/**
 * PasteSelected 对当前选中卡片执行粘贴动作。
 * @param plainText 为 true 时执行纯文本粘贴（对应 ⇧↵）。
 */
func (st *PanelState) PasteSelected(plainText bool) {
	item, ok := st.SelectedItem()
	if !ok {
		return
	}
	st.pasteItem(item, plainText)
}

/**
 * PasteAtIndex 对指定 0 起始索引的卡片执行速贴动作（对应数字键 1 至 9 及 ⇧1 至 ⇧9）。
 * @param index 卡片在当前列表中的 0 起始索引。
 * @param plainText 为 true 时执行纯文本粘贴。
 */
func (st *PanelState) PasteAtIndex(index int, plainText bool) {
	items := st.Items.Peek()
	if index < 0 || index >= len(items) {
		return
	}
	st.SelectedIndex.Set(index)
	st.pasteItem(items[index], plainText)
}

/**
 * pasteItem 执行单条记录粘贴回调并给出轻提示。
 */
func (st *PanelState) pasteItem(item domain.ClipItem, plainText bool) {
	if st.ItemLocked(item) {
		st.ShowToast(locales.PanelLockedUnlockFirst())
		return
	}
	if st.Actions.OnPaste != nil {
		st.Actions.OnPaste(item, plainText)
		return
	}
	if plainText {
		st.ShowToast(locales.PanelPastedPlain(displayItemTitle(item)))
	} else {
		st.ShowToast(locales.PanelPasted(displayItemTitle(item)))
	}
}

/**
 * OpenQuickLook 打开指定条目的空格速览浮窗，重置编辑态与缩放倍率至 1.0。
 * @param item 需要速览的剪贴板记录。
 */
func (st *PanelState) OpenQuickLook(item domain.ClipItem) {
	st.showQuickLookItem(item)
	st.QuickLookOpen.Set(true)
	st.requestNearbyContext(item)
}

/**
 * showQuickLookItem 把速览切换到指定条目并重置编辑草稿与缩放，不改动邻近记录。
 */
func (st *PanelState) showQuickLookItem(item domain.ClipItem) {
	copied := item
	st.QuickLookItem.Set(&copied)
	st.QuickLookEditMode.Set(false)
	st.resetQuickLookChange()
	st.QuickLookDraftTitle.Set(item.Title)
	st.QuickLookDraftContent.Set(item.ContentText)
	st.QuickLookZoom.Set(1.0)
}

/**
 * ToggleQuickLook 在速览打开与关闭间切换；打开时加载当前选中卡片。
 */
func (st *PanelState) ToggleQuickLook() {
	if st.QuickLookOpen.Peek() {
		st.CloseQuickLook()
		return
	}
	item, ok := st.SelectedItem()
	if !ok {
		return
	}
	st.OpenQuickLook(item)
}

/**
 * CloseQuickLook 关闭空格速览浮窗，重置编辑草稿状态并立即清空全部敏感凭证临时明文标记。
 */
func (st *PanelState) CloseQuickLook() {
	st.QuickLookOpen.Set(false)
	st.QuickLookEditMode.Set(false)
	st.resetQuickLookChange()
	st.QuickLookZoom.Set(1.0)
	st.resetNearbyContext()
	st.ClearRevealedSecrets()
}

/**
 * EnterQuickLookEdit 进入空格速览内联编辑模式，并以当前速览条目填充标题与正文草稿。
 * 速览可能已经打开了很久，先换成库里的最新内容，让编辑从最新版本开始。
 */
func (st *PanelState) EnterQuickLookEdit() {
	item := st.QuickLookItem.Peek()
	if item == nil || st.ItemLocked(*item) || st.QuickLookEditMode.Peek() {
		return
	}
	st.RefreshQuickLook(st.Actions.OnLoadLatestItem)
	latest := st.QuickLookItem.Peek()
	if latest == nil || latest.ID != item.ID || !st.QuickLookOpen.Peek() {
		st.ShowToast(locales.QuicklookDeleted())
		return
	}
	item = latest
	st.resetQuickLookChange()
	st.QuickLookDraftTitle.Set(item.Title)
	st.QuickLookDraftContent.Set(item.ContentText)
	st.QuickLookEditMode.Set(true)
}

/**
 * SaveQuickLookEdit 保存速览中编辑的标题与正文，先更新本地列表与速览快照，再触发 OnEditSave 钩子。
 * 钩子在最后执行：上层发现基线已变或写库失败时，可以覆盖这里的界面状态与提示。没有改动时不写库。
 */
func (st *PanelState) SaveQuickLookEdit() {
	cur := st.QuickLookItem.Peek()
	if cur == nil {
		return
	}
	base := *cur
	newTitle := strings.TrimSpace(st.QuickLookDraftTitle.Peek())
	newContent := st.QuickLookDraftContent.Peek()
	if newTitle == "" {
		newTitle = cur.Title
	}

	if newTitle == base.Title && newContent == base.ContentText {
		st.CancelQuickLookEdit()
		st.ShowToast(locales.PanelNoChanges())
		return
	}

	updated := base
	updated.Title = newTitle
	updated.ContentText = newContent
	updated.CharCount = len([]rune(newContent))

	// 同步刷新本地 Items 副本，确保列表卡片即时反映最新标题与正文。
	items := slices.Clone(st.Items.Peek())
	for i := range items {
		if items[i].ID == updated.ID {
			items[i].Title = updated.Title
			items[i].ContentText = updated.ContentText
			items[i].CharCount = updated.CharCount
			break
		}
	}
	st.Items.Set(items)
	st.QuickLookItem.Set(&updated)
	nearby := slices.Clone(st.NearbyContext.Peek())
	for i := range nearby {
		if nearby[i].Item.ID == updated.ID {
			nearby[i].Item = updated
			st.NearbyContext.Set(nearby)
			break
		}
	}
	st.QuickLookEditMode.Set(false)
	st.resetQuickLookChange()
	st.ShowToast(locales.PanelSaved())

	if st.Actions.OnEditSave != nil {
		st.Actions.OnEditSave(base, newTitle, newContent)
	}
}

/**
 * SetQuickLookZoom 设置图片速览缩放倍率（仅接受 1.0 / 1.5 / 2.0）。
 * @param zoom 目标缩放倍率。
 */
func (st *PanelState) SetQuickLookZoom(zoom float64) {
	switch zoom {
	case 1.0, 1.5, 2.0:
		st.QuickLookZoom.Set(zoom)
	default:
		st.QuickLookZoom.Set(1.0)
	}
}

/**
 * IsSecretRevealedReactive 以响应式方式检查指定敏感凭证 ID 当前是否处于“临时显示”明文态。
 * 专供视图绑定与 ui.Show 读取。
 * @param id 敏感凭证记录主键 ID。
 * @returns 允许临时显示明文返回 true。
 */
func (st *PanelState) IsSecretRevealedReactive(id int64) bool {
	m := st.RevealedSecrets.Get()
	return m[id]
}

/**
 * IsSecretRevealed 以非响应式 Peek 方式检查指定敏感凭证是否处于临时明文态（供处理器或测试断言使用）。
 * @param id 敏感凭证记录主键 ID。
 * @returns 允许临时显示明文返回 true。
 */
func (st *PanelState) IsSecretRevealed(id int64) bool {
	m := st.RevealedSecrets.Peek()
	return m[id]
}

/**
 * ToggleSecretReveal 切换指定敏感凭证的临时明文显示状态（仅驻留内存，每次写入新映射副本）。
 * @param id 敏感凭证记录主键 ID。
 */
func (st *PanelState) ToggleSecretReveal(id int64) {
	prev := st.RevealedSecrets.Peek()
	next := maps.Clone(prev)
	if next == nil {
		next = make(map[int64]bool, 1)
	}
	if next[id] {
		delete(next, id)
	} else {
		next[id] = true
	}
	st.RevealedSecrets.Set(next)
}

/**
 * ClearRevealedSecrets 一键清空全部敏感凭证的临时明文显示状态。
 */
func (st *PanelState) ClearRevealedSecrets() {
	if len(st.RevealedSecrets.Peek()) == 0 {
		return
	}
	st.RevealedSecrets.Set(map[int64]bool{})
}

/**
 * ToggleSafeBlur 翻转安全模糊的手动值并持久化；OnToggleSafeBlur 收到的是叠加自动模糊后的生效值，
 * 上层据此设置窗口内容保护即可，会议期间关闭手动值不会解除保护。
 */
func (st *PanelState) ToggleSafeBlur() {
	manual := !st.Settings.Peek().SafeBlurEnabled
	st.UpdateSettings(func(cfg *domain.AppSettings) {
		cfg.SafeBlurEnabled = manual
	})
	if st.Actions.OnToggleSafeBlur != nil {
		st.Actions.OnToggleSafeBlur(st.SafeBlurEnabled.Peek())
	}
	switch {
	case manual:
		st.ShowToast(locales.PanelBlurOn())
	case st.AutoSafeBlur.Peek():
		st.ShowToast(locales.PanelBlurAuto())
	default:
		st.ShowToast(locales.PanelBlurOff())
	}
}

/**
 * ShowToast 显示轻量无边框状态提示文案。设置界面打开时同时显示在设置标题下方：主面板的横幅会被设置浮层盖住，
 * 独立设置窗则根本没有横幅。
 * @param msg 提示内容。
 */
func (st *PanelState) ShowToast(msg string) {
	msg = strings.TrimSpace(msg)
	st.ToastMessage.Set(msg)
	if st.SettingsOpen.Peek() || st.preferencesVisible {
		st.SettingsNotice.Set(SettingsNotice{Text: msg})
	}
}

/**
 * clearStaleToast 在界面语言切换后收起旧语言的成功提示。失败原因要等用户处理，由写入方按新语言重写。
 */
func (st *PanelState) clearStaleToast() {
	if !st.SettingsNotice.Peek().Failed {
		st.ClearToast()
	}
}

/**
 * ShowSettingsError 就地展示设置界面内的操作失败原因。
 */
func (st *PanelState) ShowSettingsError(msg string) {
	st.ShowToast(msg)
	st.SettingsNotice.Set(SettingsNotice{Text: strings.TrimSpace(msg), Failed: true})
}

/**
 * ClearToast 清空当前提示横幅与设置界面内的同一条提示。
 */
func (st *PanelState) ClearToast() {
	st.ToastMessage.Set("")
	st.SettingsNotice.Set(SettingsNotice{})
}

/**
 * OpenSettings 打开内置偏好设置覆盖层并定位到指定分页。
 * @param tab 目标分页，为空时默认打开通用分页。
 */
func (st *PanelState) OpenSettings(tab SettingsTab) {
	if tab == "" {
		tab = SettingsTabGeneral
	}
	if !st.SettingsOpen.Peek() {
		st.SettingsNotice.Set(SettingsNotice{})
	}
	st.SettingsTab.Set(tab)
	st.SettingsOpen.Set(true)
}

/**
 * CloseSettings 关闭内置偏好设置覆盖层。已经在设置里看过的提示不再留给主面板的横幅重复一遍。
 */
func (st *PanelState) CloseSettings() {
	st.SettingsOpen.Set(false)
	if n := st.SettingsNotice.Peek(); n.Text != "" && n.Text == st.ToastMessage.Peek() {
		st.ToastMessage.Set("")
	}
	st.SettingsNotice.Set(SettingsNotice{})
	st.Sync.ClearSecrets()
}

/**
 * SetPreferencesVisible 登记独立设置窗的显隐，须在 UI 线程调用。
 * 该窗口关闭时只是隐藏，不会触发设置关闭流程，没有提交的口令在这里清除。
 */
func (st *PanelState) SetPreferencesVisible(visible bool) {
	if visible != st.preferencesVisible {
		st.SettingsNotice.Set(SettingsNotice{})
	}
	st.preferencesVisible = visible
	if !visible {
		st.clearSecretDrafts()
	}
}

/**
 * clearSecretDrafts 清空界面里全部没有提交的密码与口令。恢复密钥页不受影响，用户可能正切去别处保存。
 */
func (st *PanelState) clearSecretDrafts() {
	if st.VaultModal != nil {
		st.VaultModal.ClearDrafts()
	}
	st.Sync.ClearUnsubmittedSecrets()
}

/**
 * HandlePanelHidden 在主面板以任何方式隐藏后清理敏感状态，须在 UI 线程调用，不访问资料库。
 * 两处设置界面共用一份草稿，独立设置窗仍然可见时用户可能正在那里填写，草稿留到该窗口关闭时清空。
 */
func (st *PanelState) HandlePanelHidden() {
	st.ClearRevealedSecrets()
	st.parkQuickLookEdit()
	if !st.preferencesVisible {
		st.clearSecretDrafts()
	}
}

/**
 * ShowPermissionGuide 打开按需权限引导浮层。
 * @param kind 权限类型（accessibility 或 screen_recording）。
 */
func (st *PanelState) ShowPermissionGuide(kind PermissionGuideKind) {
	st.PermissionGuideKind.Set(kind)
}

/**
 * ClosePermissionGuide 关闭按需权限引导浮层。
 */
func (st *PanelState) ClosePermissionGuide() {
	st.PermissionGuideKind.Set(PermissionGuideNone)
}

/**
 * HasOpenOverlay 判断当前是否打开任意上层浮窗（二次确认、资料库迁移、设备配对、权限引导、私密弹窗、分组编辑器、偏好设置、模板窗、拼图或空格速览）。
 * 主面板键盘快捷键以此为统一守卫。
 * @returns 存在已打开浮窗返回 true。
 */
func (st *PanelState) HasOpenOverlay() bool {
	return st.hasOverlayAboveQuickLook() || st.QuickLookOpen.Peek()
}

/**
 * hasOverlayAboveQuickLook 判断速览之外是否有浮窗打开，供速览内的回车粘贴与空格关闭判断自己是否处于最上层。
 */
func (st *PanelState) hasOverlayAboveQuickLook() bool {
	return st.StorageMigration.Open.Peek() ||
		st.Sync.pairingShown() ||
		(st.ConfirmDialog != nil && st.ConfirmDialog.Open.Peek()) ||
		st.PermissionGuideKind.Peek() != PermissionGuideNone ||
		(st.VaultModal != nil && st.VaultModal.Open.Peek()) ||
		(st.PinboardEditor != nil && (st.PinboardEditor.Open.Peek() || st.PinboardEditor.Confirm.Open.Peek())) ||
		st.SettingsOpen.Peek() ||
		(st.TemplateModal != nil && st.TemplateModal.Open.Peek()) ||
		st.CollageOpen.Peek()
}

/**
 * CanOperateHistory 判断键盘操作能否作用于历史列表：没有浮窗，且主体区正在展示历史。
 * 回收站视图会遮住历史列表，此时速贴或切卡会作用到看不见的条目。
 */
func (st *PanelState) CanOperateHistory() bool {
	return !st.HasOpenOverlay() && st.ViewMode.Peek() == PanelViewHistory
}

/**
 * canOperateQuickLook 判断速览是否处于最上层的浏览态。
 */
func (st *PanelState) canOperateQuickLook() bool {
	return st.QuickLookOpen.Peek() && !st.QuickLookEditMode.Peek() && !st.hasOverlayAboveQuickLook()
}

/**
 * ResetCenter 将面板状态复位为居中悬浮态并回调窗口控制器复位居中。
 */
func (st *PanelState) ResetCenter() {
	st.SetDockEdge(window.DockCenter)
	st.SnapPreviewText.Set("")
	if st.Actions.OnResetCenter != nil {
		st.Actions.OnResetCenter()
	}
	st.ShowToast(locales.PanelRecentered())
}

/**
 * HidePanel 清空敏感凭证临时明文态并通知宿主隐藏主面板。
 */
func (st *PanelState) HidePanel() {
	st.HandlePanelHidden()
	if st.Actions.OnHidePanel != nil {
		st.Actions.OnHidePanel()
	}
}

/**
 * HandleEscape 执行严格的 Esc 逐层退出逻辑：
 * 二次确认弹窗 -> 资料库迁移弹窗（进行中只消费按键） -> 配对弹窗（视为不一致，取消配对） -> 权限引导 -> 私密分组弹窗 -> 分组编辑器（含内部删除确认） -> 偏好设置 -> 动态模板窗 -> 拼图浮层 -> 空格速览（查看关联记录时先返回原图） -> 回收站返回历史 -> 清空多选 -> 清空筛选 -> 隐藏面板。
 * @returns 总是返回 true 表示已消费 Esc 按键。
 */
func (st *PanelState) HandleEscape() bool {
	if st.ConfirmDialog != nil && st.ConfirmDialog.Open.Peek() {
		st.ConfirmDialog.Cancel()
		return true
	}
	if st.StorageMigration.HandleEscape() {
		return true
	}
	if st.Sync.pairingShown() {
		st.Sync.cancelPairing()
		return true
	}
	if st.PermissionGuideKind.Peek() != PermissionGuideNone {
		st.ClosePermissionGuide()
		return true
	}
	if st.VaultModal != nil && st.VaultModal.HandleEscape() {
		return true
	}
	if st.PinboardEditor != nil && st.PinboardEditor.HandleEscape() {
		return true
	}
	if st.SettingsOpen.Peek() {
		st.CloseSettings()
		return true
	}
	if st.TemplateModal != nil && st.TemplateModal.Open.Peek() {
		st.TemplateModal.Cancel()
		return true
	}
	if st.CollageOpen.Peek() {
		st.CloseCollageModal()
		return true
	}
	if st.QuickLookOpen.Peek() {
		if st.QuickLookEditMode.Peek() {
			st.CancelQuickLookEdit()
			return true
		}
		if st.ReturnToQuickLookOrigin() {
			return true
		}
		st.CloseQuickLook()
		return true
	}
	if st.ViewMode.Peek() == PanelViewTrash {
		st.CloseTrashView()
		return true
	}
	if len(st.SelectedIDs.Peek()) > 0 {
		st.ClearMultiSelect()
		return true
	}
	if st.HasActiveFilter() {
		st.ClearSearchAndFilters()
		return true
	}
	if st.FilterBarExpanded.Peek() {
		st.FilterBarExpanded.Set(false)
		return true
	}
	st.HidePanel()
	return true
}

/**
 * FocusSearch 将键盘焦点定位至顶部独立搜滤胶囊条输入框。
 */
func (st *PanelState) FocusSearch() {
	if st.searchInput.Valid() {
		st.searchInput.Focus()
	}
}

/**
 * UpdateSettings 以不可变副本方式更新偏好设置信号，同步相关派生状态并通知 SettingsService 与外部钩子。
 * @param mutate 对设置草稿执行修改的闭包。
 */
func (st *PanelState) UpdateSettings(mutate func(*domain.AppSettings)) {
	if mutate == nil {
		return
	}
	if st.StorageMigration != nil && st.StorageMigration.Running() {
		// 资料库冻结时保存会一直等待，界面线程会随之卡死。
		st.ShowToast(locales.PanelLibraryMoving())
		return
	}
	draft := st.Settings.Peek().Clone()
	mutate(&draft)
	norm := draft.Normalize()

	if st.SettingsService != nil {
		if saved, err := st.SettingsService.Update(context.Background(), mutate); err == nil {
			norm = saved.Normalize()
		}
	}

	st.Settings.Set(norm)
	st.recomputeSafeBlur()
	st.syncBatch3Settings(norm)
	st.Sync.applySettings(norm)
	if st.TrashState != nil && norm.TrashRetentionHours > 0 {
		st.TrashState.RetentionHours.Set(norm.TrashRetentionHours)
	}
	st.syncSubTheme()
	if st.Actions.OnUpdateSettings != nil {
		st.Actions.OnUpdateSettings(mutate)
	}
}

/**
 * ApplyThemePreset 直接切换到四套预设主题之一（暖玉琥珀 / 烟熏琥珀 / 冰雾静蓝 / 松墨青灰）。
 * @param pack 目标主题色包（amber / cool）。
 * @param dark true 切换至该色包深色主题，false 切换至浅色主题。
 */
func (st *PanelState) ApplyThemePreset(pack domain.ThemePack, dark bool) {
	mode := domain.AppearanceModeLight
	if dark {
		mode = domain.AppearanceModeDark
	}
	st.UpdateSettings(func(cfg *domain.AppSettings) {
		cfg.ThemePack = pack
		cfg.AppearanceMode = mode
	})
}

/**
 * LoadNextPage 按 120 条分页步长请求加载下一页历史记录。
 */
func (st *PanelState) LoadNextPage() {
	curCount := len(st.Items.Peek())
	total := st.Total.Peek()
	if curCount >= total {
		return
	}
	st.PageOffset.Set(st.PageOffset.Peek() + domain.DefaultSearchPageSize)
	st.TriggerReload()
}

/**
 * HandleCardSelect 处理卡片单击、⌘ 键多选切换与 ⇧ 键区间连选。
 * @param index 被点击卡片在当前列表中的 0 起始索引。
 * @param cmdHeld 是否按住 Command 键（多选切换）。
 * @param shiftHeld 是否按住 Shift 键（连续区间多选）。
 */
func (st *PanelState) HandleCardSelect(index int, cmdHeld, shiftHeld bool) {
	items := st.Items.Peek()
	if index < 0 || index >= len(items) {
		return
	}

	if !cmdHeld && !shiftHeld {
		st.SelectedIndex.Set(index)
		st.SelectionAnchor.Set(index)
		if len(st.SelectedIDs.Peek()) > 0 {
			st.SelectedIDs.Set(map[int64]bool{})
		}
		return
	}

	if shiftHeld {
		anchor := st.SelectionAnchor.Peek()
		if anchor < 0 || anchor >= len(items) {
			anchor = st.SelectedIndex.Peek()
		}
		if anchor < 0 || anchor >= len(items) {
			anchor = index
		}
		lo, hi := anchor, index
		if lo > hi {
			lo, hi = hi, lo
		}
		next := make(map[int64]bool, hi-lo+1)
		for i := lo; i <= hi; i++ {
			next[items[i].ID] = true
		}
		st.SelectedIDs.Set(next)
		st.SelectedIndex.Set(index)
		return
	}

	// ⌘ 多选：若尚未进入多选态，先纳入当前已聚焦条目以便两次点击即可构成双选。
	prev := st.SelectedIDs.Peek()
	next := maps.Clone(prev)
	if next == nil {
		next = make(map[int64]bool, 2)
	}
	if len(next) == 0 {
		curIdx := st.SelectedIndex.Peek()
		if curIdx >= 0 && curIdx < len(items) && curIdx != index {
			next[items[curIdx].ID] = true
		}
	}
	targetID := items[index].ID
	if next[targetID] {
		delete(next, targetID)
	} else {
		next[targetID] = true
	}
	st.SelectedIDs.Set(next)
	st.SelectedIndex.Set(index)
	st.SelectionAnchor.Set(index)
}

/**
 * IsItemMultiSelectedReactive 以响应式方式判断指定条目是否处于多选集合中。
 * @param id 条目主键 ID。
 * @returns 已选中返回 true。
 */
func (st *PanelState) IsItemMultiSelectedReactive(id int64) bool {
	return st.SelectedIDs.Get()[id]
}

/**
 * MultiSelectCountReactive 响应式返回当前在有效列表内已多选的条目总数。
 * @returns 已多选条数。
 */
func (st *PanelState) MultiSelectCountReactive() int {
	sel := st.SelectedIDs.Get()
	if len(sel) == 0 {
		return 0
	}
	count := 0
	for _, it := range st.Items.Get() {
		if sel[it.ID] {
			count++
		}
	}
	return count
}

/**
 * SelectedImageItemsReactive 响应式按当前列表顺序返回已多选的图片条目切片。
 * @returns 已多选的图片记录切片。
 */
func (st *PanelState) SelectedImageItemsReactive() []domain.ClipItem {
	sel := st.SelectedIDs.Get()
	if len(sel) == 0 {
		return nil
	}
	items := st.Items.Get()
	out := make([]domain.ClipItem, 0, len(sel))
	for _, it := range items {
		if sel[it.ID] && it.ContentType == domain.ContentTypeImage {
			out = append(out, it)
		}
	}
	return out
}

/**
 * SelectedImageCountReactive 响应式返回当前已多选的图片条目数量。
 * @returns 已多选图片张数。
 */
func (st *PanelState) SelectedImageCountReactive() int {
	return len(st.SelectedImageItemsReactive())
}

/**
 * SelectedItems 按当前列表顺序返回所有已多选条目副本（使用 Peek，供事件处理器使用）。
 * @returns 已多选条目切片。
 */
func (st *PanelState) SelectedItems() []domain.ClipItem {
	sel := st.SelectedIDs.Peek()
	if len(sel) == 0 {
		return nil
	}
	items := st.Items.Peek()
	out := make([]domain.ClipItem, 0, len(sel))
	for _, it := range items {
		if sel[it.ID] {
			out = append(out, it)
		}
	}
	return out
}

/**
 * SelectedImageItems 按当前列表顺序返回所有已多选的图片条目副本（使用 Peek）。
 * @returns 已多选图片条目切片。
 */
func (st *PanelState) SelectedImageItems() []domain.ClipItem {
	sel := st.SelectedIDs.Peek()
	if len(sel) == 0 {
		return nil
	}
	items := st.Items.Peek()
	out := make([]domain.ClipItem, 0, len(sel))
	for _, it := range items {
		if sel[it.ID] && it.ContentType == domain.ContentTypeImage {
			out = append(out, it)
		}
	}
	return out
}

/**
 * ClearMultiSelect 清空全部多选状态并关闭拼图浮层。
 */
func (st *PanelState) ClearMultiSelect() {
	if len(st.SelectedIDs.Peek()) > 0 {
		st.SelectedIDs.Set(map[int64]bool{})
	}
	st.CollageOpen.Set(false)
	st.CollagePreview.Set(nil)
}

/**
 * OpenCollageModal 校验已选图片 >= 2 张后打开多选拼图配置浮层。
 */
func (st *PanelState) OpenCollageModal() {
	if st.blockEncrypted(st.SelectedImageItems()...) {
		return
	}
	if len(st.SelectedImageItems()) < 2 {
		st.ShowToast(locales.PanelCollageSelectMore())
		return
	}
	st.CollagePreview.Set(nil)
	st.CollageOpen.Set(true)
}

/**
 * CloseCollageModal 关闭多选拼图配置浮层并释放临时预览位图引用。
 */
func (st *PanelState) CloseCollageModal() {
	st.CollageOpen.Set(false)
	st.CollagePreview.Set(nil)
}

/**
 * UpdateCollageConfig 修改并归一化拼图排版配置，同时持久化至偏好设置。
 * @param mutate 配置变更闭包。
 */
func (st *PanelState) UpdateCollageConfig(mutate func(*domain.CollageSettings)) {
	if mutate == nil {
		return
	}
	cfg := st.CollageConfig.Peek()
	mutate(&cfg)
	norm := cfg.Normalize()
	st.CollageConfig.Set(norm)
	st.UpdateSettings(func(s *domain.AppSettings) {
		s.Collage = norm
	})
}

/**
 * TriggerStitchCollage 构造 domain.CollageRequest 并触发拼图合成回调。
 * @param openEditor true 表示合成后转入标注编辑器，false 表示合成并复制。
 */
func (st *PanelState) TriggerStitchCollage(openEditor bool) {
	imgs := st.SelectedImageItems()
	if len(imgs) < 2 {
		st.ShowToast(locales.PanelCollageNeedTwo())
		return
	}
	if st.blockEncrypted(imgs...) {
		return
	}
	ids := make([]int64, 0, len(imgs))
	paths := make([]string, 0, len(imgs))
	for _, it := range imgs {
		ids = append(ids, it.ID)
		if p := strings.TrimSpace(it.MediaOriginalPath); p != "" {
			paths = append(paths, p)
		} else if p := strings.TrimSpace(it.MediaThumbPath); p != "" {
			paths = append(paths, p)
		}
	}
	req := domain.CollageRequest{
		ItemIDs:           ids,
		ImagePaths:        paths,
		Settings:          st.CollageConfig.Peek().Normalize(),
		AutoSaveToHistory: true,
	}
	if st.Actions.OnStitchCollage != nil {
		st.Actions.OnStitchCollage(imgs, req, openEditor)
	} else if openEditor {
		st.ShowToast(locales.PanelCollageEditing())
	} else {
		st.ShowToast(locales.PanelCollageCopied())
	}
	st.ClearMultiSelect()
}

/**
 * OpenImageViewerForItem 以当前列表内全部图片构建独立看图序列并定位至目标条目。
 * @param target 双击或点击预览的图片条目。
 */
func (st *PanelState) OpenImageViewerForItem(target domain.ClipItem) {
	items := st.Items.Peek()
	imgItems := make([]domain.ClipItem, 0, len(items))
	targetIdx := 0
	for _, it := range items {
		// 锁定条目没有可看的像素，除非它就是用户点开的那一张，否则不进入看图序列。
		if it.ContentType == domain.ContentTypeImage && (it.ID == target.ID || !st.ItemLocked(it)) {
			if it.ID == target.ID {
				targetIdx = len(imgItems)
			}
			imgItems = append(imgItems, it)
		}
	}
	if len(imgItems) == 0 {
		imgItems = []domain.ClipItem{target}
		targetIdx = 0
	}
	if st.Actions.OnOpenImageViewer != nil {
		st.Actions.OnOpenImageViewer(imgItems, targetIdx)
	}
}

/**
 * SetTrashItems 同步更新内置回收站列表与底栏回收站计数，并对齐基准时钟。
 * @param items 当前回收站全部软删除条目。
 */
func (st *PanelState) SetTrashItems(items []domain.ClipItem) {
	if st.TrashState != nil {
		st.TrashState.Now.Set(st.Now.Peek())
		st.TrashState.SetItems(items)
	}
	st.TrashCount.Set(len(items))
}

/**
 * OpenTrashView 切换主面板至 24 小时回收站浏览视图并触发外部刷新回调。
 */
func (st *PanelState) OpenTrashView() {
	st.CloseSettings()
	st.CloseQuickLook()
	st.ClearMultiSelect()
	if st.TrashState != nil {
		st.TrashState.Now.Set(st.Now.Peek())
	}
	st.ViewMode.Set(PanelViewTrash)
	if st.Actions.OnOpenTrash != nil {
		st.Actions.OnOpenTrash()
	}
}

/**
 * CloseTrashView 从 24 小时回收站返回常规剪贴板历史网格视图。
 */
func (st *PanelState) CloseTrashView() {
	st.ViewMode.Set(PanelViewHistory)
}

/**
 * OpenTextWorkshopForSelected 携当前聚焦条目打开 ⌘T 双栏文本工坊。
 */
func (st *PanelState) OpenTextWorkshopForSelected() {
	item, ok := st.SelectedItem()
	if ok && st.blockEncrypted(item) {
		return
	}
	if ok && st.Actions.OnOpenTextWorkshopItem != nil {
		st.Actions.OnOpenTextWorkshopItem(item)
		return
	}
	if st.Actions.OnOpenTextWorkshop != nil {
		st.Actions.OnOpenTextWorkshop()
		return
	}
	st.ShowToast(locales.PanelTextWorkshopHint())
}

/**
 * OpenTextWorkshopForItem 携指定条目打开 ⌘T 双栏文本工坊（例如从空格速览直达）。
 * @param item 目标剪贴板记录。
 */
func (st *PanelState) OpenTextWorkshopForItem(item domain.ClipItem) {
	if st.blockEncrypted(item) {
		return
	}
	if st.Actions.OnOpenTextWorkshopItem != nil {
		st.Actions.OnOpenTextWorkshopItem(item)
		return
	}
	if st.Actions.OnOpenTextWorkshop != nil {
		st.Actions.OnOpenTextWorkshop()
		return
	}
	st.ShowToast(locales.PanelTextWorkshopHint())
}

/**
 * EnqueueItem 将单条非敏感凭证记录加入顺序粘贴队列（强制跳过 IsSecret）。
 * @param item 目标剪贴板条目。
 */
func (st *PanelState) EnqueueItem(item domain.ClipItem) {
	if st.blockEncrypted(item) {
		return
	}
	if item.IsSecret || item.ContentType == domain.ContentTypeSecret {
		st.ShowToast(locales.PanelQueueNoSecrets())
		return
	}
	if st.Actions.OnEnqueueItem != nil {
		st.Actions.OnEnqueueItem(item)
		return
	}
	st.QueueCount.Set(st.QueueCount.Peek() + 1)
	st.ShowToast(locales.PanelQueueAdded(displayItemTitle(item)))
}

/**
 * EnqueueSelectedItem 将当前选中卡片加入顺序粘贴队列（对应 ⌘⇧C）。
 */
func (st *PanelState) EnqueueSelectedItem() {
	if item, ok := st.SelectedItem(); ok {
		st.EnqueueItem(item)
	}
}

/**
 * StripZeroWidthForItem 一键清洗条目中的隐形零宽字符并触发复制回调。
 * @param item 含零宽字符的剪贴板记录。
 */
func (st *PanelState) StripZeroWidthForItem(item domain.ClipItem) {
	cleaned := textlab.StripZeroWidth(item.ContentText)
	if st.Actions.OnStripZeroWidth != nil {
		st.Actions.OnStripZeroWidth(item, cleaned)
	}
	st.ShowToast(locales.PanelZeroWidthStripped())
}

/**
 * OpenTemplateModalForItem 打开动态模板填参实时预览窗；若外部注册了 OnOpenTemplateModal 则优先委托。
 * @param item 动态模板条目。
 * @param evalCtx 内置变量求值上下文（时钟/UUID/剪贴板文本）。
 */
func (st *PanelState) OpenTemplateModalForItem(item domain.ClipItem, evalCtx textlab.TemplateEvalContext) {
	st.activeTemplateItem = item
	if st.Actions.OnOpenTemplateModal != nil {
		st.Actions.OnOpenTemplateModal(item)
		return
	}
	if evalCtx.Now == nil {
		evalCtx.Now = func() time.Time { return st.Now.Peek() }
	}
	if st.TemplateModal != nil {
		st.TemplateModal.OpenFromTextlab(displayItemTitle(item), item.ContentText, evalCtx)
	}
}

/**
 * RequestShortenRetentionDays 变更历史保留时长；若新时长短于当前设置（含永久改为有限天数），
 * 强制弹出不可撤销二次确认弹窗以符合 Product.md 5.1 规范。
 * @param target 目标保留天数档位。
 */
func (st *PanelState) RequestShortenRetentionDays(target domain.RetentionDays) {
	cur := st.Settings.Peek().RetentionDays
	if cur == target {
		return
	}
	shortening := (cur == domain.RetentionDaysForever && target != domain.RetentionDaysForever) ||
		(cur != domain.RetentionDaysForever && target != domain.RetentionDaysForever && target < cur)
	if !shortening || st.ConfirmDialog == nil {
		st.UpdateSettings(func(cfg *domain.AppSettings) {
			cfg.RetentionDays = target
		})
		return
	}
	st.ConfirmDialog.ShowLive(func() ConfirmDialogSpec {
		return ConfirmDialogSpec{
			Title:         locales.PanelRetentionTitle(),
			Message:       locales.PanelRetentionMessage(int(target)),
			ConfirmLabel:  locales.PanelRetentionConfirm(),
			ConfirmDanger: true,
			CancelLabel:   locales.CommonCancel(),
			OnConfirm: func() {
				st.UpdateSettings(func(cfg *domain.AppSettings) {
					cfg.RetentionDays = target
				})
				st.ShowToast(locales.PanelRetentionDone(int(target)))
			},
		}
	})
}

/**
 * RequestEmptyTrashFromSettings 在偏好设置中经二次确认后彻底清空 24 小时回收站。
 */
func (st *PanelState) RequestEmptyTrashFromSettings() {
	if st.ConfirmDialog == nil {
		return
	}
	st.ConfirmDialog.ShowLive(func() ConfirmDialogSpec {
		return ConfirmDialogSpec{
			Title:         locales.PanelEmptyTrashTitle(),
			Message:       locales.PanelEmptyTrashMessage(),
			ConfirmLabel:  locales.PanelEmptyTrashConfirm(),
			ConfirmDanger: true,
			CancelLabel:   locales.CommonCancel(),
			OnConfirm: func() {
				st.SetTrashItems(nil)
				if st.Actions.OnEmptyTrashFromSettings != nil {
					st.Actions.OnEmptyTrashFromSettings()
				} else if st.Actions.OnEmptyTrash != nil {
					st.Actions.OnEmptyTrash()
				}
				st.ShowToast(locales.PanelTrashEmptied())
			},
		}
	})
}

/**
 * RequestClearUnpinnedHistory 在偏好设置中经二次确认后清空全部未置顶历史（先进入 24 小时回收站）。
 */
func (st *PanelState) RequestClearUnpinnedHistory() {
	if st.ConfirmDialog == nil {
		return
	}
	st.ConfirmDialog.ShowLive(func() ConfirmDialogSpec {
		return ConfirmDialogSpec{
			Title:         locales.PanelClearHistoryTitle(),
			Message:       locales.PanelClearHistoryMessage(),
			ConfirmLabel:  locales.PanelClearHistoryConfirm(),
			ConfirmDanger: true,
			CancelLabel:   locales.CommonCancel(),
			OnConfirm: func() {
				if st.Actions.OnClearUnpinnedHistory != nil {
					st.Actions.OnClearUnpinnedHistory()
				}
				st.ShowToast(locales.PanelHistoryCleared())
			},
		}
	})
}
