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

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/settings"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/internal/window"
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
	/** OnEditSave 保存空格速览中内联编辑后的新标题与正文。 */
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
	/** OnPasteMerged 按给定顺序合并粘贴多条文本记录。 */
	OnPasteMerged func(items []domain.ClipItem)
	/** OnDeleteMany 批量删除记录。 */
	OnDeleteMany func(items []domain.ClipItem)
	/** OnRename 持久化卡片标题。 */
	OnRename func(item domain.ClipItem, title string) error
	/** OnAssignPinboard 将记录归入分组，boardID 为 0 表示移出分组。 */
	OnAssignPinboard func(ids []int64, boardID int64) error
	/** OnCreatePinboard 新建分组并刷新分组列表。 */
	OnCreatePinboard func(name, colorToken string) (domain.Pinboard, error)
	/** OnUpdatePinboard 更新分组名称或标识色并刷新分组列表。 */
	OnUpdatePinboard func(board domain.Pinboard) error
	/** OnReorderPinboards 按给定 ID 顺序重写分组排序。 */
	OnReorderPinboards func(ids []int64) error
	/** OnDeletePinboard 删除分组，deleteItems 为 true 时连同组内记录删除。 */
	OnDeletePinboard func(board domain.Pinboard, deleteItems bool) error
	/** OnCountPinboardItems 返回分组内未删除记录数。 */
	OnCountPinboardItems func(id int64) int
	/** OnClearUnpinned 清空未置顶且未分组的历史。 */
	OnClearUnpinned func()
	/** OnShortcutRecording 在快捷键录制开始与结束时通知宿主暂停或恢复全局热键。 */
	OnShortcutRecording func(recording bool)
	/** OnCheckUpdates 由用户主动触发检查更新。 */
	OnCheckUpdates func()
}

/**
 * BoundItem 为设置页展示的单条专属快捷键绑定。
 */
type BoundItem struct {
	ClipID   int64
	Title    string
	Shortcut string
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

	/** Items 保存当前页剪贴板历史条目切片（按 120 条分页）。 */
	Items *ui.Signal[[]domain.ClipItem]
	/** SelectedIndex 表示当前聚焦卡片在 Items 中的 0 起始索引。 */
	SelectedIndex *ui.Signal[int]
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
	/** QuickLookZoom 保存图片速览缩放倍率（1.0 / 1.5 / 2.0）。 */
	QuickLookZoom *ui.Signal[float64]

	/** RevealedSecrets 仅在内存中记录允许临时明文展示的敏感凭证 ID 集合，退出速览或隐藏面板时一键清空。 */
	RevealedSecrets *ui.Signal[map[int64]bool]
	/** SafeBlurEnabled 控制全卡片安全模糊隐私保护开关。 */
	SafeBlurEnabled *ui.Signal[bool]
	/** ToastMessage 保存轻量无边框提示横幅内容。 */
	ToastMessage *ui.Signal[string]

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

	/** ConfirmOpen 控制二次确认弹窗显隐，Confirm 保存其内容。 */
	ConfirmOpen *ui.Signal[bool]
	Confirm     *ui.Signal[*ConfirmRequest]
	/** MultiSelected 按选择顺序保存多选记录 ID。 */
	MultiSelected *ui.Signal[[]int64]
	/** RenamingID 为正在内联重命名的记录 ID，0 表示未编辑。 */
	RenamingID *ui.Signal[int64]
	/** RenameDraft 保存卡片标题草稿。 */
	RenameDraft *ui.Signal[string]

	/** PinboardManagerOpen 控制分组管理浮层显隐。 */
	PinboardManagerOpen *ui.Signal[bool]
	/** PinboardDraft 与 PinboardDraftColor 保存新建分组草稿。 */
	PinboardDraft      *ui.Signal[string]
	PinboardDraftColor *ui.Signal[string]
	/** EditingPinboardID 与 PinboardEditDraft 保存正在重命名的分组及草稿。 */
	EditingPinboardID *ui.Signal[int64]
	PinboardEditDraft *ui.Signal[string]
	/** PinboardError 保存分组表单的内联错误说明。 */
	PinboardError *ui.Signal[string]
	/** pendingAssign 保存“新建分组并归入”流程等待归类的记录 ID。 */
	pendingAssign []int64

	/** BoundItems 保存设置页展示的单条专属快捷键列表。 */
	BoundItems *ui.Signal[[]BoundItem]
	/** ShortcutIssues 保存系统注册失败的热键说明，键为 action:<动作> 或 item:<记录 ID>。 */
	ShortcutIssues *ui.Signal[map[string]string]
	/** UpdateStatus 保存检查更新的最近状态说明。 */
	UpdateStatus *ui.Signal[string]

	/** searchInput 保存顶部搜索框元素句柄，供 ⌘F / 呼出聚焦调用。 */
	searchInput ui.Element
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

	return &PanelState{
		SettingsService:          svc,
		Actions:                  actions,
		Settings:                 settingsSig,
		SystemDark:               systemDarkSig,
		Theme:                    themeMemo,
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
		Items:                    ui.NewSignalFunc([]domain.ClipItem{}, nil),
		SelectedIndex:            ui.NewSignal(0),
		Total:                    ui.NewSignal(0),
		PageOffset:               ui.NewSignal(0),
		QueueCount:               ui.NewSignal(0),
		QuickLookOpen:            ui.NewSignal(false),
		QuickLookItem:            ui.NewSignalFunc[*domain.ClipItem](nil, nil),
		QuickLookEditMode:        ui.NewSignal(false),
		QuickLookDraftTitle:      ui.NewSignal(""),
		QuickLookDraftContent:    ui.NewSignal(""),
		QuickLookZoom:            ui.NewSignal(1.0),
		RevealedSecrets:          ui.NewSignalFunc(map[int64]bool{}, nil),
		SafeBlurEnabled:          ui.NewSignal(cfg.SafeBlurEnabled),
		ToastMessage:             ui.NewSignal(""),
		SettingsOpen:             ui.NewSignal(false),
		SettingsTab:              ui.NewSignal(SettingsTabGeneral),
		PermissionGuideKind:      ui.NewSignal(PermissionGuideNone),
		NewIgnoredBundleDraft:    ui.NewSignal(""),
		NewForcePlainBundleDraft: ui.NewSignal(""),
		Now:                      ui.NewSignal(time.Now()),
		ConfirmOpen:              ui.NewSignal(false),
		Confirm:                  ui.NewSignalFunc[*ConfirmRequest](nil, nil),
		MultiSelected:            ui.NewSignalFunc([]int64{}, nil),
		RenamingID:               ui.NewSignal[int64](0),
		RenameDraft:              ui.NewSignal(""),
		PinboardManagerOpen:      ui.NewSignal(false),
		PinboardDraft:            ui.NewSignal(""),
		PinboardDraftColor:       ui.NewSignal(theme.PinboardSwatches()[0].Token),
		EditingPinboardID:        ui.NewSignal[int64](0),
		PinboardEditDraft:        ui.NewSignal(""),
		PinboardError:            ui.NewSignal(""),
		BoundItems:               ui.NewSignalFunc([]BoundItem{}, nil),
		ShortcutIssues:           ui.NewSignalFunc(map[string]string{}, nil),
		UpdateStatus:             ui.NewSignal(""),
	}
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
	st.SafeBlurEnabled.Set(norm.SafeBlurEnabled)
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
 * @param items 新的条目列表。
 * @param total 当前筛选条件下的总条数。
 */
func (st *PanelState) SetItems(items []domain.ClipItem, total int) {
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

	// 多选集合仅保留仍在当前列表中的记录，防止批量操作作用于不可见条目。
	if ids := st.MultiSelected.Peek(); len(ids) > 0 {
		if kept := itemIDs(pickItems(copied, ids)); len(kept) != len(ids) {
			st.MultiSelected.Set(kept)
		}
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
 */
func (st *PanelState) TriggerReload() {
	st.CancelRename()
	st.ClearRevealedSecrets()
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
 * SelectPinboard 切换激活分组（0 表示“全部历史”）并触发重新加载。
 * @param id 分组主键 ID。
 */
func (st *PanelState) SelectPinboard(id int64) {
	st.ClearMultiSelection()
	st.ActivePinboardID.Set(id)
	st.PageOffset.Set(0)
	st.SelectedIndex.Set(0)
	st.TriggerReload()
}

/**
 * CyclePinboard 按步长 delta（+1 或 -1）在“全部历史”与所有分组间循环切换，对应 ⌘] 与 ⌘[。
 * @param delta 切换方向（+1 下一组，-1 上一组）。
 */
func (st *PanelState) CyclePinboard(delta int) {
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
	st.ClearMultiSelection()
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
	if len(st.MultiSelected.Peek()) > 1 {
		st.PasteMerged()
		return
	}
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
	if st.Actions.OnPaste != nil {
		st.Actions.OnPaste(item, plainText)
		return
	}
	if plainText {
		st.ShowToast("已按纯文本粘贴：" + displayItemTitle(item))
	} else {
		st.ShowToast("已粘贴：" + displayItemTitle(item))
	}
}

/**
 * OpenQuickLook 打开指定条目的空格速览浮窗，重置编辑态与缩放倍率至 1.0。
 * @param item 需要速览的剪贴板记录。
 */
func (st *PanelState) OpenQuickLook(item domain.ClipItem) {
	copied := item
	st.QuickLookItem.Set(&copied)
	st.QuickLookEditMode.Set(false)
	st.QuickLookDraftTitle.Set(item.Title)
	st.QuickLookDraftContent.Set(item.ContentText)
	st.QuickLookZoom.Set(1.0)
	st.QuickLookOpen.Set(true)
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
	st.QuickLookZoom.Set(1.0)
	st.ClearRevealedSecrets()
}

/**
 * EnterQuickLookEdit 进入空格速览内联编辑模式，并以当前速览条目填充标题与正文草稿。
 */
func (st *PanelState) EnterQuickLookEdit() {
	item := st.QuickLookItem.Peek()
	if item == nil {
		return
	}
	st.QuickLookDraftTitle.Set(item.Title)
	st.QuickLookDraftContent.Set(item.ContentText)
	st.QuickLookEditMode.Set(true)
}

/**
 * SaveQuickLookEdit 保存速览中编辑的标题与正文，同步更新本地列表与速览快照并触发 OnEditSave 钩子。
 */
func (st *PanelState) SaveQuickLookEdit() {
	cur := st.QuickLookItem.Peek()
	if cur == nil {
		return
	}
	newTitle := strings.TrimSpace(st.QuickLookDraftTitle.Peek())
	newContent := st.QuickLookDraftContent.Peek()
	if newTitle == "" {
		newTitle = cur.Title
	}

	updated := *cur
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
	st.QuickLookEditMode.Set(false)

	if st.Actions.OnEditSave != nil {
		st.Actions.OnEditSave(updated, newTitle, newContent)
	}
	st.ShowToast("已保存修改")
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
 * ToggleSafeBlur 切换安全模糊模式并通知外部回调与设置状态。
 */
func (st *PanelState) ToggleSafeBlur() {
	next := !st.SafeBlurEnabled.Peek()
	st.SafeBlurEnabled.Set(next)
	st.UpdateSettings(func(cfg *domain.AppSettings) {
		cfg.SafeBlurEnabled = next
	})
	if st.Actions.OnToggleSafeBlur != nil {
		st.Actions.OnToggleSafeBlur(next)
	}
	if next {
		st.ShowToast("已开启安全模糊保护")
	} else {
		st.ShowToast("已关闭安全模糊")
	}
}

/**
 * ShowToast 显示轻量无边框状态提示文案。
 * @param msg 提示内容。
 */
func (st *PanelState) ShowToast(msg string) {
	st.ToastMessage.Set(strings.TrimSpace(msg))
}

/**
 * ClearToast 清空当前提示横幅。
 */
func (st *PanelState) ClearToast() {
	st.ToastMessage.Set("")
}

/**
 * OpenSettings 打开内置偏好设置覆盖层并定位到指定分页。
 * @param tab 目标分页，为空时默认打开通用分页。
 */
func (st *PanelState) OpenSettings(tab SettingsTab) {
	if tab == "" {
		tab = SettingsTabGeneral
	}
	st.SettingsTab.Set(tab)
	st.SettingsOpen.Set(true)
}

/**
 * CloseSettings 关闭内置偏好设置覆盖层。
 */
func (st *PanelState) CloseSettings() {
	st.SettingsOpen.Set(false)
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
 * hasBlockingOverlay 判断是否存在会屏蔽卡片键盘流的浮层或编辑态（不含空格速览）。
 */
func (st *PanelState) hasBlockingOverlay() bool {
	return st.ConfirmOpen.Peek() ||
		st.PermissionGuideKind.Peek() != PermissionGuideNone ||
		st.SettingsOpen.Peek() ||
		st.PinboardManagerOpen.Peek() ||
		st.RenamingID.Peek() != 0
}

/**
 * HasOpenOverlay 判断当前是否打开任意上层浮窗或内联编辑。
 * @returns 存在已打开浮窗返回 true。
 */
func (st *PanelState) HasOpenOverlay() bool {
	return st.hasBlockingOverlay() ||
		st.QuickLookOpen.Peek()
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
	st.ShowToast("已复位主面板居中")
}

/**
 * ResetTransient 在面板隐藏时清空临时明文、编辑草稿、多选与未决确认，避免下次呼出时误触旧操作。
 */
func (st *PanelState) ResetTransient() {
	st.ClearRevealedSecrets()
	st.QuickLookEditMode.Set(false)
	st.CloseConfirm()
	st.CancelRename()
	st.ClearMultiSelection()
}

/**
 * HidePanel 清空敏感凭证临时明文态并通知宿主隐藏主面板。
 */
func (st *PanelState) HidePanel() {
	st.ResetTransient()
	if st.Actions.OnHidePanel != nil {
		st.Actions.OnHidePanel()
	}
}

/**
 * HandleEscape 执行严格的 Esc 逐层退出逻辑：
 * 确认弹窗 -> 权限引导 -> 偏好设置 -> 分组管理 -> 空格速览 -> 重命名 -> 多选 -> 清空搜索与筛选 -> 隐藏面板。
 * @returns 总是返回 true 表示已消费 Esc 按键。
 */
func (st *PanelState) HandleEscape() bool {
	if st.ConfirmOpen.Peek() {
		st.CloseConfirm()
		return true
	}
	if st.PermissionGuideKind.Peek() != PermissionGuideNone {
		st.ClosePermissionGuide()
		return true
	}
	if st.SettingsOpen.Peek() {
		st.CloseSettings()
		return true
	}
	if st.PinboardManagerOpen.Peek() {
		if st.EditingPinboardID.Peek() != 0 {
			st.EditingPinboardID.Set(0)
			st.PinboardError.Set("")
		} else {
			st.ClosePinboardManager()
		}
		return true
	}
	if st.QuickLookOpen.Peek() {
		if st.QuickLookEditMode.Peek() {
			st.QuickLookEditMode.Set(false)
			return true
		}
		st.CloseQuickLook()
		return true
	}
	if st.RenamingID.Peek() != 0 {
		st.CancelRename()
		return true
	}
	if len(st.MultiSelected.Peek()) > 0 {
		st.ClearMultiSelection()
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
 * UpdateSettings 更新偏好设置；保存失败时保留原值并以轻提示说明原因。
 * @param mutate 对设置草稿执行修改的闭包。
 */
func (st *PanelState) UpdateSettings(mutate func(*domain.AppSettings)) {
	if err := st.TryUpdateSettings(mutate); err != nil {
		st.ShowToast("设置未保存：" + err.Error())
	}
}

/**
 * TryUpdateSettings 更新偏好设置并把失败原因交给调用方展示；失败时界面信号与已保存配置均不改变。
 * @param mutate 对设置草稿执行修改的闭包。
 * @returns 校验或持久化失败时的错误。
 */
func (st *PanelState) TryUpdateSettings(mutate func(*domain.AppSettings)) error {
	if mutate == nil {
		return nil
	}
	draft := st.Settings.Peek().Clone()
	mutate(&draft)
	norm := draft.Normalize()

	if st.SettingsService != nil {
		saved, err := st.SettingsService.Update(context.Background(), mutate)
		if err != nil {
			return err
		}
		norm = saved.Normalize()
	}

	st.Settings.Set(norm)
	st.SafeBlurEnabled.Set(norm.SafeBlurEnabled)
	if st.Actions.OnUpdateSettings != nil {
		st.Actions.OnUpdateSettings(mutate)
	}
	return nil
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
