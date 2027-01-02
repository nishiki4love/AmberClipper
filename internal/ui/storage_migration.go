/**
 * @file internal/ui/storage_migration.go
 * @description 资料库位置设置与迁移锁定弹窗。迁移期间数据库处于冻结态，弹窗遮住全部操作并消费按键；
 * 只有确认页与结果页可以关闭。实际的复制、校验与切换由上层执行，本文件只呈现进度。
 */
package ui

import (
	"fmt"
	"path/filepath"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * StorageMigrationPhase 表示迁移弹窗所处的阶段。执行中的取值与 internal/migration 的阶段一致，
 * 上层可以直接转换，界面包因此不必依赖迁移模块。
 */
type StorageMigrationPhase string

const (
	/** StorageMigrationConfirm 表示等待用户确认开始。 */
	StorageMigrationConfirm StorageMigrationPhase = "confirm"
	/** StorageMigrationPrecheck 表示正在检查目标目录与可用空间。 */
	StorageMigrationPrecheck StorageMigrationPhase = "precheck"
	/** StorageMigrationFreeze 表示正在暂停写入。 */
	StorageMigrationFreeze StorageMigrationPhase = "freeze"
	/** StorageMigrationCopy 表示正在复制文件。 */
	StorageMigrationCopy StorageMigrationPhase = "copy"
	/** StorageMigrationRewrite 表示正在更新副本中的图片路径。 */
	StorageMigrationRewrite StorageMigrationPhase = "rewrite"
	/** StorageMigrationVerify 表示正在校验副本。 */
	StorageMigrationVerify StorageMigrationPhase = "verify"
	/** StorageMigrationCommit 表示已到提交点，正在切换到新位置，此后不能取消。 */
	StorageMigrationCommit StorageMigrationPhase = "commit"
	/** StorageMigrationRollback 表示正在撤销并清理未完成的副本。 */
	StorageMigrationRollback StorageMigrationPhase = "rollback"
	/** StorageMigrationDone 表示迁移成功。 */
	StorageMigrationDone StorageMigrationPhase = "done"
	/** StorageMigrationFailed 表示迁移失败，仍使用原位置。 */
	StorageMigrationFailed StorageMigrationPhase = "failed"
	/** StorageMigrationCanceled 表示用户取消，仍使用原位置。 */
	StorageMigrationCanceled StorageMigrationPhase = "canceled"
	/** StorageMigrationRestart 表示需要重启才能完成切换，此时资料库保持冻结，弹窗不可关闭。 */
	StorageMigrationRestart StorageMigrationPhase = "restart"
)

/**
 * running 判断该阶段是否正在执行迁移。
 */
func (p StorageMigrationPhase) running() bool {
	switch p {
	case StorageMigrationPrecheck, StorageMigrationFreeze, StorageMigrationCopy, StorageMigrationRewrite,
		StorageMigrationVerify, StorageMigrationCommit, StorageMigrationRollback:
		return true
	default:
		return false
	}
}

/**
 * span 返回该阶段在整体进度中的起止比例。复制与校验各读一遍全部文件，占去大部分时间。
 */
func (p StorageMigrationPhase) span() (from, to float64) {
	switch p {
	case StorageMigrationFreeze:
		return 0.01, 0.03
	case StorageMigrationCopy:
		return 0.03, 0.58
	case StorageMigrationRewrite:
		return 0.58, 0.62
	case StorageMigrationVerify:
		return 0.62, 0.97
	case StorageMigrationCommit:
		return 0.97, 1
	default:
		return 0, 0.01
	}
}

/**
 * StorageMigrationProgress 为一次进度上报。文件数与字节数按阶段分别计数，整体百分比由界面换算。
 */
type StorageMigrationProgress struct {
	Phase StorageMigrationPhase
	/** CurrentFile 为正在处理的文件，相对资料库根目录。 */
	CurrentFile           string
	FilesDone, FilesTotal int64
	BytesDone, BytesTotal int64
	/** Cancelable 为 false 时禁用取消按钮。切换引导文件之后取消会让新旧位置的归属变得不确定。 */
	Cancelable bool

	/** ratio 为整体进度，只增不减，避免阶段切换时进度条倒退。 */
	ratio float64
}

func (p StorageMigrationProgress) canCancel() bool {
	return p.Cancelable && p.Phase.running() && p.Phase != StorageMigrationCommit && p.Phase != StorageMigrationRollback
}

/**
 * StorageMigrationActions 为资料库位置与迁移弹窗的业务回调，全部在 UI 线程触发。
 */
type StorageMigrationActions struct {
	/** OnChooseDir 打开系统目录选择面板，用户选定后上层调用 StorageMigrationState.RequestMigration。 */
	OnChooseDir func()
	/** OnRestoreDefault 请求移回默认位置。上层预检通过后调用 RequestMigration，否则就地说明原因。未接线时直接打开确认页。 */
	OnRestoreDefault func()
	/** OnReloadRetained 在资料库位置区块展示时触发，列表经 SetRetained 返回。 */
	OnReloadRetained func()
	/** OnRemoveRetained 经二次确认后移除一处旧资料库，结束后须调用 FinishRetainedRemoval。 */
	OnRemoveRetained func(dir string)
	/** OnForgetRetained 经确认后停止跟踪一处旧资料库，不删除文件，结束后同样须调用 FinishRetainedRemoval。 */
	OnForgetRetained func(dir string)
	/** OnStart 用户确认后开始迁移到指定目录，进展经 SetProgress、Succeed、Fail、Canceled 与 RequireRestart 写回。 */
	OnStart func(targetDir string)
	/** OnCancel 请求取消。上层停下并清理半成品后调用 Canceled；来不及停下时照常上报结果。 */
	OnCancel func()
	/** OnRevealDir 在访达中显示目录。 */
	OnRevealDir func(dir string)
	/** OnRemoveOldData 经二次确认后移除旧位置的资料库文件，结果经 SetOldDataRemoved 写回。 */
	OnRemoveOldData func(oldDir string)
	/** OnRestart 在需要重启才能完成切换时触发，上层应立即重启应用。 */
	OnRestart func()
	/** OnClose 关闭结果页后触发。 */
	OnClose func()
}

/**
 * StorageMigrationState 持有资料库位置与迁移弹窗的全部响应式状态。
 */
type StorageMigrationState struct {
	/** Theme 为语义主题信号。 */
	Theme *ui.Signal[theme.Theme]
	/** CurrentDir 与 DefaultDir 为资料库当前位置与默认位置，由 SetLocation 写入。 */
	CurrentDir *ui.Signal[string]
	DefaultDir *ui.Signal[string]
	/** Open 控制迁移弹窗显隐。 */
	Open *ui.Signal[bool]
	/** Progress 为当前阶段与进度。 */
	Progress *ui.Signal[StorageMigrationProgress]
	/** SourceDir 与 TargetDir 为本次迁移的新旧路径。 */
	SourceDir *ui.Signal[string]
	TargetDir *ui.Signal[string]
	/** CancelRequested 表示已请求取消，正等待上层停下。 */
	CancelRequested *ui.Signal[bool]
	/** Error 为失败原因，Notice 为成功时需要告知的补充说明，OldDataError 为移除旧数据失败的原因。 */
	Error        *ui.Signal[string]
	Notice       *ui.Signal[string]
	OldDataError *ui.Signal[string]
	/** OldDataRemoving 与 OldDataRemoved 为移除旧数据的进行态与完成态。 */
	OldDataRemoving *ui.Signal[bool]
	OldDataRemoved  *ui.Signal[bool]
	/** OldDataKept 为移除旧数据时因内容有变化而保留的文件数。 */
	OldDataKept *ui.Signal[int]
	/** Retained 为仍保留着旧数据的位置，RetainedRemoving 为正在移除的那一处。 */
	Retained         *ui.Signal[[]RetainedLibrary]
	RetainedRemoving *ui.Signal[string]

	/** Actions 为上层回调集合。 */
	Actions StorageMigrationActions

	/** confirm 复用主面板的二次确认弹窗。 */
	confirm *ConfirmDialogState
	/** onBegin 在迁移开始时由主面板收起其他浮层。 */
	onBegin func()
	/** onEscape 让 Esc 按全局浮层顺序逐层退出。 */
	onEscape func() bool
}

/**
 * NewStorageMigrationState 创建资料库迁移状态模型。
 * @param th 语义主题信号，nil 时回退默认主题。
 * @param confirm 移除旧数据时使用的二次确认弹窗，nil 时自建一个。
 */
func NewStorageMigrationState(th *ui.Signal[theme.Theme], confirm *ConfirmDialogState, actions StorageMigrationActions) *StorageMigrationState {
	if th == nil {
		th = ui.NewSignal(theme.WarmJadeAmber)
	}
	if confirm == nil {
		confirm = NewConfirmDialogState(th)
	}
	return &StorageMigrationState{
		Theme:           th,
		CurrentDir:      ui.NewSignal(""),
		DefaultDir:      ui.NewSignal(""),
		Open:            ui.NewSignal(false),
		Progress:        ui.NewSignal(StorageMigrationProgress{}),
		SourceDir:       ui.NewSignal(""),
		TargetDir:       ui.NewSignal(""),
		CancelRequested: ui.NewSignal(false),
		Error:           ui.NewSignal(""),
		Notice:          ui.NewSignal(""),
		OldDataError:    ui.NewSignal(""),
		OldDataRemoving: ui.NewSignal(false),
		OldDataRemoved:  ui.NewSignal(false),
		OldDataKept:     ui.NewSignal(0),

		Retained:         ui.NewSignalFunc([]RetainedLibrary{}, nil),
		RetainedRemoving: ui.NewSignal(""),
		Actions:          actions,
		confirm:          confirm,
	}
}

func (st *PanelState) initStorageMigration() {
	st.StorageMigration = NewStorageMigrationState(st.subThemeSig, st.ConfirmDialog, StorageMigrationActions{
		OnChooseDir: func() {
			if fn := st.Actions.StorageMigration.OnChooseDir; fn != nil {
				fn()
				return
			}
			st.ShowToast(locales.SettingsNoDirPicker())
		},
		OnRestoreDefault: func() {
			if fn := st.Actions.StorageMigration.OnRestoreDefault; fn != nil {
				fn()
				return
			}
			st.StorageMigration.RequestMigration(st.StorageMigration.DefaultDir.Peek())
		},
		OnReloadRetained: func() {
			if fn := st.Actions.StorageMigration.OnReloadRetained; fn != nil {
				fn()
			}
		},
		OnRemoveRetained: func(dir string) {
			if fn := st.Actions.StorageMigration.OnRemoveRetained; fn != nil {
				fn(dir)
				return
			}
			st.StorageMigration.RetainedRemoving.Set("")
			st.ShowSettingsError(locales.MigrationNotReady())
		},
		OnForgetRetained: func(dir string) {
			if fn := st.Actions.StorageMigration.OnForgetRetained; fn != nil {
				fn(dir)
				return
			}
			st.StorageMigration.RetainedRemoving.Set("")
			st.ShowSettingsError(locales.MigrationNotReady())
		},
		OnStart: func(dir string) {
			if fn := st.Actions.StorageMigration.OnStart; fn != nil {
				fn(dir)
				return
			}
			// 没有人执行迁移时必须立即结束，否则锁定弹窗无法关闭。
			st.StorageMigration.Fail(locales.MigrationNotReady())
		},
		OnCancel: func() {
			if fn := st.Actions.StorageMigration.OnCancel; fn != nil {
				fn()
			}
		},
		OnRevealDir: func(dir string) {
			if fn := st.Actions.StorageMigration.OnRevealDir; fn != nil {
				fn(dir)
			}
		},
		OnRemoveOldData: func(dir string) {
			if fn := st.Actions.StorageMigration.OnRemoveOldData; fn != nil {
				fn(dir)
				return
			}
			st.StorageMigration.SetOldDataRemoved(0, locales.MigrationNotReady())
		},
		OnRestart: func() {
			if fn := st.Actions.StorageMigration.OnRestart; fn != nil {
				fn()
			}
		},
		OnClose: func() {
			if fn := st.Actions.StorageMigration.OnClose; fn != nil {
				fn()
			}
		},
	})
	st.StorageMigration.onEscape = st.HandleEscape
	st.StorageMigration.onBegin = func() {
		// 迁移期间不应有其他浮层盖在上面，编辑到一半的速览与口令弹窗也无法在冻结的资料库上保存。
		st.ConfirmDialog.Close()
		st.ClosePermissionGuide()
		st.CloseQuickLook()
		st.CloseCollageModal()
		st.TemplateModal.Open.Set(false)
		st.PinboardEditor.Close()
		if st.VaultModal.Open.Peek() && st.VaultModal.Mode.Peek() != VaultModalRecoveryKey {
			st.VaultModal.Close()
		}
		st.Sync.ClearSecrets()
	}
}

/**
 * SetLocation 写入资料库当前位置与默认位置，启动时与迁移成功后由上层调用。
 */
func (m *StorageMigrationState) SetLocation(currentDir, defaultDir string) {
	m.CurrentDir.Set(currentDir)
	m.DefaultDir.Set(defaultDir)
}

/**
 * Running 判断资料库是否因迁移而锁定，包含等待重启的状态（使用 Peek，供处理器调用）。上层的全局快捷键与托盘动作也应以此为守卫：
 * 此时数据库已冻结，界面线程上的任何读写都会一直等到解冻。
 */
func (m *StorageMigrationState) Running() bool {
	phase := m.Progress.Peek().Phase
	return m.Open.Peek() && (phase.running() || phase == StorageMigrationRestart)
}

/**
 * RequestMigration 打开确认页。目标与当前位置相同，或已有迁移在进行时不做任何事。
 * @returns 是否打开了确认页。
 */
func (m *StorageMigrationState) RequestMigration(targetDir string) bool {
	target := strings.TrimSpace(targetDir)
	current := m.CurrentDir.Peek()
	if target == "" || m.Running() || (current != "" && filepath.Clean(target) == filepath.Clean(current)) {
		return false
	}
	m.Error.Set("")
	m.Notice.Set("")
	m.OldDataError.Set("")
	m.OldDataKept.Set(0)
	m.OldDataRemoving.Set(false)
	m.OldDataRemoved.Set(false)
	m.CancelRequested.Set(false)
	m.SourceDir.Set(current)
	m.TargetDir.Set(target)
	m.Progress.Set(StorageMigrationProgress{Phase: StorageMigrationConfirm})
	m.Open.Set(true)
	return true
}

func (m *StorageMigrationState) start() {
	if !m.Open.Peek() || m.Progress.Peek().Phase != StorageMigrationConfirm {
		return
	}
	if m.onBegin != nil {
		m.onBegin()
	}
	m.Progress.Set(StorageMigrationProgress{Phase: StorageMigrationPrecheck, Cancelable: true})
	if m.Actions.OnStart != nil {
		m.Actions.OnStart(m.TargetDir.Peek())
	}
}

/**
 * SetProgress 写回进度，须在 UI 线程调用。弹窗不在执行态时忽略，迟到的上报不会让结果页退回进行中。
 */
func (m *StorageMigrationState) SetProgress(p StorageMigrationProgress) {
	prev := m.Progress.Peek()
	if !m.Open.Peek() || !prev.Phase.running() || !p.Phase.running() {
		return
	}
	from, to := p.Phase.span()
	if p.BytesTotal > 0 {
		from += (to - from) * min(1, max(0, float64(p.BytesDone)/float64(p.BytesTotal)))
	}
	p.ratio = max(prev.ratio, from)
	m.Progress.Set(p)
}

/**
 * Succeed 展示成功结果，并更新当前位置。
 * @param newDir 上层实际启用的新目录，空值沿用请求时的目标。
 * @param notice 需要告知用户的补充说明，例如有文件被跳过，没有时传空。
 */
func (m *StorageMigrationState) Succeed(newDir, notice string) {
	if dir := strings.TrimSpace(newDir); dir != "" {
		m.TargetDir.Set(dir)
	}
	m.CurrentDir.Set(m.TargetDir.Peek())
	m.Notice.Set(strings.TrimSpace(notice))
	m.finish(StorageMigrationDone, "")
}

/**
 * Fail 展示失败原因。上层须先回滚并解冻原资料库，再调用本方法。
 */
func (m *StorageMigrationState) Fail(reason string) {
	m.finish(StorageMigrationFailed, reason)
}

/**
 * Canceled 展示已取消。
 */
func (m *StorageMigrationState) Canceled() {
	m.finish(StorageMigrationCanceled, "")
}

/**
 * RequireRestart 展示需要重启的提示。新旧两份资料都完整，但资料库保持冻结，只提供重启入口。
 */
func (m *StorageMigrationState) RequireRestart() {
	m.finish(StorageMigrationRestart, "")
}

func (m *StorageMigrationState) finish(phase StorageMigrationPhase, reason string) {
	m.CancelRequested.Set(false)
	m.Error.Set(strings.TrimSpace(reason))
	m.Progress.Set(StorageMigrationProgress{Phase: phase})
	m.Open.Set(true)
}

/**
 * SetOldDataRemoved 写回移除旧数据的结果。
 * @param kept 因内容有变化而保留的文件数。
 * @param errMsg 失败原因，为空表示成功。
 */
func (m *StorageMigrationState) SetOldDataRemoved(kept int, errMsg string) {
	msg := strings.TrimSpace(errMsg)
	m.OldDataRemoving.Set(false)
	m.OldDataRemoved.Set(msg == "")
	m.OldDataKept.Set(kept)
	m.OldDataError.Set(msg)
}

func (m *StorageMigrationState) requestCancel() {
	if !m.Running() || m.CancelRequested.Peek() || !m.Progress.Peek().canCancel() {
		return
	}
	m.CancelRequested.Set(true)
	if m.Actions.OnCancel != nil {
		m.Actions.OnCancel()
	}
}

func (m *StorageMigrationState) requestRemoveOldData() {
	if m.OldDataRemoving.Peek() || m.OldDataRemoved.Peek() || m.Progress.Peek().Phase != StorageMigrationDone {
		return
	}
	old := m.SourceDir.Peek()
	m.confirm.ShowLive(func() ConfirmDialogSpec {
		return ConfirmDialogSpec{
			Title:         locales.MigrationRemoveOldTitle(),
			Message:       locales.MigrationRemoveOldMessage(shortenDisplayPath(old)),
			ConfirmLabel:  locales.MigrationRemoveOldConfirm(),
			ConfirmDanger: true,
			CancelLabel:   locales.MigrationKeepForNow(),
			OnConfirm: func() {
				m.OldDataError.Set("")
				m.OldDataRemoving.Set(true)
				if m.Actions.OnRemoveOldData != nil {
					m.Actions.OnRemoveOldData(old)
				}
			},
		}
	})
}

/**
 * dismiss 关闭确认页或结果页，迁移执行中与移除旧数据期间不可关闭。
 * @returns 是否已关闭。
 */
func (m *StorageMigrationState) dismiss() bool {
	if !m.Open.Peek() || m.Running() || m.OldDataRemoving.Peek() {
		return false
	}
	wasResult := m.Progress.Peek().Phase != StorageMigrationConfirm
	m.Open.Set(false)
	if wasResult && m.Actions.OnClose != nil {
		m.Actions.OnClose()
	}
	return true
}

/**
 * HandleEscape 处理 Esc：弹窗打开时总是消费按键，只有允许关闭的阶段才会真正关闭。
 */
func (m *StorageMigrationState) HandleEscape() bool {
	if !m.Open.Peek() {
		return false
	}
	m.dismiss()
	return true
}

func storageMigrationTitle(p StorageMigrationPhase) string {
	switch p {
	case StorageMigrationConfirm:
		return locales.MigrationTitle()
	case StorageMigrationDone:
		return locales.MigrationTitleDone()
	case StorageMigrationFailed:
		return locales.MigrationTitleFailed()
	case StorageMigrationCanceled:
		return locales.MigrationTitleCanceled()
	case StorageMigrationRestart:
		return locales.MigrationTitleRestart()
	default:
		return locales.MigrationTitleRunning()
	}
}

func storageMigrationPhaseText(p StorageMigrationPhase) string {
	switch p {
	case StorageMigrationPrecheck:
		return locales.MigrationPhasePrecheck()
	case StorageMigrationFreeze:
		return locales.MigrationPhaseFreeze()
	case StorageMigrationCopy:
		return locales.MigrationPhaseCopy()
	case StorageMigrationRewrite:
		return locales.MigrationPhaseRewrite()
	case StorageMigrationVerify:
		return locales.MigrationPhaseVerify()
	case StorageMigrationCommit:
		return locales.MigrationPhaseCommit()
	case StorageMigrationRollback:
		return locales.MigrationPhaseRollback()
	default:
		return ""
	}
}

/**
 * storageMigrationAmount 生成文件数与容量说明，总量未知时为空。
 */
func storageMigrationAmount(p StorageMigrationProgress) string {
	parts := []string{}
	if p.FilesTotal > 0 {
		parts = append(parts, locales.MigrationFiles(int(p.FilesDone), int(p.FilesTotal)))
	}
	if p.BytesTotal > 0 {
		parts = append(parts, locales.MigrationBytes(formatByteSize(p.BytesDone), formatByteSize(p.BytesTotal)))
	}
	return strings.Join(parts, theme.MetaSeparator)
}

/**
 * settingsStorageLocationSection 渲染「截图与保存」分页中的资料库位置区块。
 */
func settingsStorageLocationSection(state *PanelState) {
	m := state.StorageMigration
	// 推迟到构建完成之后，回调里才可以写信号。
	ui.Current().Post(func() {
		if m.Actions.OnReloadRetained != nil {
			m.Actions.OnReloadRetained()
		}
	})
	settingsSectionBlock(state, locales.MigrationLocation, locales.MigrationLocationHint, func() {
		ui.Column().
			Style(
				s.Width(s.Fill),
				s.Padding(8, 12),
				s.Radius(10),
				s.Gap(2),
				s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.CardDefault })),
			).
			Children(func() {
				ui.Text(func() string {
					if dir := m.CurrentDir.Get(); dir != "" {
						return shortenDisplayPath(dir)
					}
					return locales.MigrationLocationUnknown()
				}).Style(
					monoFontAttr(),
					s.Width(s.Fill),
					s.FontSize(12),
					s.BreakAll(true),
					s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
				)
				ui.Show(func() bool { return storageAtDefault(m) }, func() {
					ui.Text(locales.MigrationAtDefault).Style(
						sansFontAttr(),
						s.FontSize(11),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
					)
				})
			})
		ui.Row().
			Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true)).
			Children(func() {
				borderlessPillButton(state, locales.MigrationChooseNew, func() bool { return true }, func() {
					if m.Actions.OnChooseDir != nil {
						m.Actions.OnChooseDir()
					}
				})
				ui.Show(func() bool { return m.DefaultDir.Get() != "" && m.CurrentDir.Get() != "" && !storageAtDefault(m) }, func() {
					borderlessPillButton(state, locales.MigrationRestoreDefault, nil, m.restoreDefault)
				})
			})
		retainedLibrariesSection(state)
	})
}

/**
 * storageAtDefault 响应式判断资料库是否位于默认位置。
 */
func storageAtDefault(m *StorageMigrationState) bool {
	current, def := m.CurrentDir.Get(), m.DefaultDir.Get()
	return current != "" && def != "" && filepath.Clean(current) == filepath.Clean(def)
}

/**
 * StorageMigrationOverlay 渲染迁移锁定弹窗，主面板与独立设置窗各挂载一份，共用同一状态。
 */
func StorageMigrationOverlay(m *StorageMigrationState) {
	ui.Show(m.Open, func() {
		ui.Overlay(func() {
			ui.Shortcut(0, ui.KeyEscape, func() {
				if m.onEscape != nil {
					m.onEscape()
					return
				}
				m.HandleEscape()
			})
			// 点击遮罩不关闭：结果页要由用户明确处理，执行中则必须锁定。
			ui.Column().
				OnClick(func() {}).
				Modal().
				Style(
					s.Position(s.Absolute),
					s.Insets(0),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Padding(20),
					s.Background(bindSignalBackdropScrim(m.Theme)),
				).
				Children(func() { storageMigrationCard(m) })
		})
	})
}

func storageMigrationCard(m *StorageMigrationState) {
	phase := ui.NewMemo(func() StorageMigrationPhase { return m.Progress.Get().Phase })
	// 执行中的各阶段共用同一组元素，阶段推进时进度条不会重建闪动。
	stage := ui.NewMemo(func() StorageMigrationPhase {
		if p := phase.Get(); !p.running() {
			return p
		}
		return StorageMigrationCopy
	})
	// 焦点停在弹窗本身而非首个按钮：换页后习惯性多按一次回车或空格，不应取消迁移或触发删除。
	var card ui.Element
	ui.Watch(stage.Get, func(_, _ StorageMigrationPhase) { card.Focus() })
	ui.Column().
		Label(locales.MigrationDialogLabel).
		Ref(&card).
		TabStop(false).
		AutoFocus().
		Style(
			s.Dynamic(func() s.Attr {
				t := m.Theme.Get()
				return s.Of(
					s.Width(480),
					s.MaxWidth(s.Fill),
					s.MaxHeight(s.Fill),
					s.Padding(22),
					s.Gap(14),
					s.Radius(t.Radius.XL),
					s.Overflow(s.Clip),
					s.Background(t.PanelGlass.WithAlpha(0.97).ToStyleColor()),
				)
			}),
			bindSignalShadow(m.Theme),
		).
		Children(func() {
			ui.Text(func() string { return storageMigrationTitle(phase.Get()) }).Style(
				sansFontAttr(),
				s.Shrink(0),
				s.FontSize(16),
				s.FontWeight(s.Semibold),
				s.TextColor(bindSignalThemeColor(m.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)
			ui.ScrollView().
				Style(s.Width(s.Fill), s.Grow(1), s.Shrink(1), s.MinHeight(0)).
				Children(func() {
					ui.DynamicOn(stage.Get, func(p StorageMigrationPhase) {
						ui.Column().
							Style(s.Width(s.Fill), s.Gap(12)).
							Children(func() {
								switch p {
								case StorageMigrationConfirm:
									storageMigrationConfirmBody(m)
								case StorageMigrationDone:
									storageMigrationDoneBody(m)
								case StorageMigrationFailed, StorageMigrationCanceled:
									storageMigrationStoppedBody(m)
								case StorageMigrationRestart:
									storageMigrationParagraph(m, locales.MigrationRestartMessage)
									storageMigrationPaths(m)
								default:
									storageMigrationProgressBody(m)
								}
							})
					})
				})
			ui.Row().
				Style(s.Width(s.Fill), s.Shrink(0), s.Justify(s.End), s.Align(s.Center), s.Gap(8), s.Wrap(true)).
				Children(func() {
					ui.DynamicOn(stage.Get, func(p StorageMigrationPhase) {
						switch p {
						case StorageMigrationConfirm:
							signalPillButton(m.Theme, locales.MigrationNotNow, false, func() { m.dismiss() })
							signalPillButton(m.Theme, locales.MigrationStart, true, m.start)
						case StorageMigrationDone:
							signalPillButton(m.Theme, locales.CommonShowInFinder, false, func() {
								if m.Actions.OnRevealDir != nil {
									m.Actions.OnRevealDir(m.TargetDir.Peek())
								}
							})
							ui.Show(func() bool { return !m.OldDataRemoved.Get() && !m.OldDataRemoving.Get() }, func() {
								storageMigrationDangerButton(m, locales.MigrationRemoveOld, m.requestRemoveOldData)
							})
							signalPillButton(m.Theme, locales.CommonDone, true, func() { m.dismiss() })
						case StorageMigrationFailed, StorageMigrationCanceled:
							signalPillButton(m.Theme, locales.CommonClose, true, func() { m.dismiss() })
						case StorageMigrationRestart:
							signalPillButton(m.Theme, locales.MigrationRestartNow, true, func() {
								if m.Actions.OnRestart != nil {
									m.Actions.OnRestart()
								}
							})
						default:
							storageMigrationCancelButton(m)
						}
					})
				})
		})
}

func storageMigrationParagraph(m *StorageMigrationState, text func() string) {
	ui.Text(text).Style(storageMigrationParagraphStyle(m))
}

func storageMigrationParagraphStyle(m *StorageMigrationState) s.Attr {
	return s.Of(
		sansFontAttr(),
		s.Width(s.Fill),
		s.FontSize(12.5),
		s.LineHeight(1.5),
		s.TextColor(bindSignalThemeColor(m.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
	)
}

/**
 * storageMigrationPaths 展示原位置与新位置。路径可能很长，允许在任意字符处换行，不截断。
 */
func storageMigrationPaths(m *StorageMigrationState) {
	ui.Column().
		Style(
			s.Width(s.Fill),
			s.Padding(12),
			s.Radius(12),
			s.Gap(10),
			s.Background(bindSignalThemeColor(m.Theme, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		).
		Children(func() {
			for _, row := range []struct {
				label func() string
				dir   *ui.Signal[string]
			}{{locales.MigrationOldLocation, m.SourceDir}, {locales.MigrationNewLocation, m.TargetDir}} {
				ui.Column().
					Style(s.Width(s.Fill), s.Gap(2)).
					Children(func() {
						ui.Text(row.label).Style(
							sansFontAttr(),
							s.FontSize(11),
							s.TextColor(bindSignalThemeColor(m.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
						)
						ui.Text(func() string { return shortenDisplayPath(row.dir.Get()) }).Style(
							monoFontAttr(),
							s.Width(s.Fill),
							s.FontSize(12),
							s.BreakAll(true),
							s.TextColor(bindSignalThemeColor(m.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
						)
					})
			}
		})
}

func storageMigrationConfirmBody(m *StorageMigrationState) {
	storageMigrationParagraph(m, locales.MigrationConfirmMessage)
	storageMigrationPaths(m)
}

func storageMigrationProgressBody(m *StorageMigrationState) {
	storageMigrationParagraph(m, locales.MigrationRunningMessage)
	ui.Row().
		Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).
		Children(func() {
			ui.Text(func() string {
				if m.CancelRequested.Get() && m.Progress.Get().canCancel() {
					return locales.MigrationCanceling()
				}
				return storageMigrationPhaseText(m.Progress.Get().Phase)
			}).Style(
				sansFontAttr(),
				s.FontSize(13),
				s.FontWeight(s.Semibold),
				s.TextColor(bindSignalThemeColor(m.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)
			ui.Text(func() string { return fmt.Sprintf("%d%%", int(m.Progress.Get().ratio*100)) }).Style(
				monoFontAttr(),
				s.Shrink(0),
				s.FontSize(12),
				s.FontWeight(s.Semibold),
				s.TextColor(bindSignalThemeColor(m.Theme, func(t theme.Theme) theme.RGBA { return t.AccentText })),
			)
		})
	ui.ProgressBar(func() float64 { return m.Progress.Get().ratio }).
		Label(locales.MigrationProgressLabel).
		Style(
			s.Width(s.Fill),
			s.Height(6),
			s.Radius(3),
			s.Background(bindSignalThemeColor(m.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary.WithAlpha(0.18) })),
			s.TextColor(bindSignalThemeColor(m.Theme, func(t theme.Theme) theme.RGBA { return t.AccentSwatch })),
		)
	// 两行说明固定占位，文件名长短或暂缺时弹窗高度不变。
	for _, line := range []struct {
		text func() string
		mono bool
	}{
		{func() string { return storageMigrationAmount(m.Progress.Get()) }, false},
		{func() string { return m.Progress.Get().CurrentFile }, true},
	} {
		font := sansFontAttr()
		if line.mono {
			font = monoFontAttr()
		}
		ui.Text(line.text).Style(
			font,
			s.Width(s.Fill),
			s.Height(16),
			s.FontSize(11.5),
			s.SingleLine(true),
			s.Ellipsis("…"),
			s.TextColor(bindSignalThemeColor(m.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
		)
	}
}

func storageMigrationDoneBody(m *StorageMigrationState) {
	storageMigrationParagraph(m, locales.MigrationDoneMessage)
	storageMigrationPaths(m)
	ui.Show(func() bool { return m.Notice.Get() != "" }, func() {
		ui.Text(m.Notice).Style(storageMigrationParagraphStyle(m))
	})
	ui.Show(func() bool { return !m.OldDataRemoved.Get() && !m.OldDataRemoving.Get() }, func() {
		storageMigrationParagraph(m, locales.MigrationOldKept)
	})
	ui.Show(m.OldDataRemoving, func() { storageMigrationParagraph(m, locales.MigrationOldRemoving) })
	ui.Show(m.OldDataRemoved, func() {
		ui.Text(func() string {
			if kept := m.OldDataKept.Get(); kept > 0 {
				return locales.MigrationOldRemovedKept(kept)
			}
			return locales.MigrationOldRemoved()
		}).Style(storageMigrationParagraphStyle(m))
	})
	storageMigrationErrorBar(m, m.OldDataError)
}

func storageMigrationStoppedBody(m *StorageMigrationState) {
	storageMigrationErrorBar(m, m.Error)
	storageMigrationParagraph(m, locales.MigrationStoppedMessage)
	storageMigrationPaths(m)
}

func storageMigrationErrorBar(m *StorageMigrationState, message *ui.Signal[string]) {
	ui.Show(func() bool { return message.Get() != "" }, func() {
		ui.Row().
			Style(
				s.Width(s.Fill),
				s.Padding(8, 12),
				s.Radius(10),
				s.Align(s.Center),
				s.Gap(8),
				s.Background(bindSignalThemeColor(m.Theme, func(t theme.Theme) theme.RGBA { return t.DiffDelBg })),
			).
			Children(func() {
				renderSVGIcon(IconAlertTriangle, 14, bindSignalThemeColor(m.Theme, func(t theme.Theme) theme.RGBA { return t.StatusDanger }))
				ui.Text(message).Style(
					sansFontAttr(),
					s.Grow(1),
					s.MinWidth(0),
					s.FontSize(12),
					s.FontWeight(s.Medium),
					s.TextColor(bindSignalThemeColor(m.Theme, func(t theme.Theme) theme.RGBA { return t.StatusDanger })),
				)
			})
	})
}

func storageMigrationDangerButton(m *StorageMigrationState, label func() string, onClick func()) {
	ui.ButtonBase().
		Label(label).
		OnClick(onClick).
		Style(
			s.Padding(7, 14),
			s.Radius(10),
			s.Cursor(s.CursorPointer),
			s.Background(bindSignalThemeColor(m.Theme, func(t theme.Theme) theme.RGBA { return t.DiffDelBg })),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		).
		Children(func() {
			ui.Text(label).Style(
				sansFontAttr(),
				s.FontSize(12),
				s.FontWeight(s.Semibold),
				s.TextColor(bindSignalThemeColor(m.Theme, func(t theme.Theme) theme.RGBA { return t.StatusDanger })),
			)
		})
}

/**
 * storageMigrationCancelButton 渲染执行中的取消按钮。提交点之后保留按钮位置但禁用，并说明原因。
 */
func storageMigrationCancelButton(m *StorageMigrationState) {
	disabled := ui.NewMemo(func() bool { return m.CancelRequested.Get() || !m.Progress.Get().canCancel() })
	ui.Show(func() bool { return m.Progress.Get().Phase == StorageMigrationCommit }, func() {
		ui.Text(locales.MigrationNoCancelNow).Style(
			sansFontAttr(),
			s.FontSize(11.5),
			s.TextColor(bindSignalThemeColor(m.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
		)
	})
	ui.ButtonBase().
		Label(locales.MigrationCancel).
		Disabled(disabled).
		OnClick(m.requestCancel).
		Style(
			s.Padding(7, 14),
			s.Radius(10),
			s.Cursor(func() s.CursorShape {
				if disabled.Get() {
					return s.CursorDefault
				}
				return s.CursorPointer
			}),
			s.Background(bindSignalThemeColor(m.Theme, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
			s.Disabled(s.Opacity(1)),
		).
		Children(func() {
			ui.Text(locales.MigrationCancel).Style(
				sansFontAttr(),
				s.FontSize(12),
				s.FontWeight(s.Medium),
				s.TextColor(func() s.Color {
					t := m.Theme.Get()
					if disabled.Get() {
						return t.TextSubtle.ToStyleColor()
					}
					return t.TextPrimary.ToStyleColor()
				}),
			)
		})
}
