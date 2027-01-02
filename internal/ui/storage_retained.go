/**
 * @file internal/ui/storage_retained.go
 * @description 「资料库位置」区块中保留的旧资料库。移动完成后旧数据默认保留，结果页关闭之后仍可以在这里查看与移除。
 */
package ui

import (
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * RetainedLibrary 为一处移动之后仍保留着旧数据的位置。
 */
type RetainedLibrary struct {
	Dir string
	/** MovedAt 为从该位置移走的时间，未知时为零值。 */
	MovedAt time.Time
	/** SizeBytes 为占用空间，未统计时为 0。 */
	SizeBytes int64
	/** Offline 表示所在磁盘没有连接，此时不能移除。 */
	Offline bool
	/** Manual 表示应用不会删除它，只能由用户在访达中处理，原因写在 Note 里。 */
	Manual bool
	/** Sensitive 表示其中可能仍有后来移入私密分组的内容，停止跟踪之前需要提醒。 */
	Sensitive bool
	/** Note 为需要用户知道的补充说明，没有时为空。 */
	Note string
}

func (r RetainedLibrary) removable() bool { return !r.Offline && !r.Manual }

/**
 * forgettable 判断能否停止跟踪。应用无法移除的旧资料库只能由用户自己处理，处理之后需要一个出口，否则会永远显示为没有连接。
 */
func (r RetainedLibrary) forgettable() bool { return !r.removable() }

/**
 * retainedLibraryText 生成旧资料库的次级说明。
 */
func retainedLibraryText(r RetainedLibrary) string {
	var parts []string
	if !r.MovedAt.IsZero() {
		parts = append(parts, locales.MigrationMovedAt(localMinute(r.MovedAt)))
	}
	if r.SizeBytes > 0 {
		parts = append(parts, formatByteSize(r.SizeBytes))
	}
	if r.Offline {
		parts = append(parts, locales.MigrationRetainedOffline())
	}
	if r.Note != "" {
		parts = append(parts, r.Note)
	}
	return strings.Join(parts, theme.MetaSeparator)
}

/**
 * SetRetained 写回保留的旧资料库列表。
 */
func (m *StorageMigrationState) SetRetained(list []RetainedLibrary) {
	if !slices.Equal(list, m.Retained.Peek()) {
		m.Retained.Set(slices.Clone(list))
	}
}

/**
 * FinishRetainedRemoval 结束一次移除并写回最新列表。结果文案由上层经 PanelState 的提示方法展示。
 */
func (m *StorageMigrationState) FinishRetainedRemoval(list []RetainedLibrary) {
	m.RetainedRemoving.Set("")
	m.SetRetained(list)
}

/**
 * restoreDefault 恢复默认位置。默认位置往往还保留着旧资料库，由上层先预检再打开确认页，避免暂停服务之后才报告失败。
 */
func (m *StorageMigrationState) restoreDefault() {
	if m.Actions.OnRestoreDefault != nil {
		m.Actions.OnRestoreDefault()
		return
	}
	m.RequestMigration(m.DefaultDir.Peek())
}

func (m *StorageMigrationState) requestRemoveRetained(lib RetainedLibrary) {
	if m.RetainedRemoving.Peek() != "" || !lib.removable() || m.Running() {
		return
	}
	m.confirm.ShowLive(func() ConfirmDialogSpec {
		return ConfirmDialogSpec{
			Title:         locales.MigrationRemoveRetainedTitle(),
			Message:       locales.MigrationRemoveRetainedMessage(shortenDisplayPath(lib.Dir)),
			ConfirmLabel:  locales.MigrationRemoveRetainedConfirm(),
			ConfirmDanger: true,
			CancelLabel:   locales.MigrationKeepForNow(),
			OnConfirm: func() {
				if m.Actions.OnRemoveRetained != nil {
					m.RetainedRemoving.Set(lib.Dir)
					m.Actions.OnRemoveRetained(lib.Dir)
				}
			},
		}
	})
}

/**
 * requestForgetRetained 确认后停止跟踪一处旧资料库，只删除登记，不碰任何文件。
 */
func (m *StorageMigrationState) requestForgetRetained(lib RetainedLibrary) {
	if m.RetainedRemoving.Peek() != "" || !lib.forgettable() || m.Running() {
		return
	}
	message := locales.MigrationForgetMessage
	if lib.Sensitive {
		message = locales.MigrationForgetSensitiveMessage
	}
	m.confirm.ShowLive(func() ConfirmDialogSpec {
		return ConfirmDialogSpec{
			Title:         locales.MigrationForgetTitle(),
			Message:       message(shortenDisplayPath(lib.Dir)),
			ConfirmLabel:  locales.MigrationForget(),
			ConfirmDanger: true,
			CancelLabel:   locales.CommonCancel(),
			OnConfirm: func() {
				if m.Actions.OnForgetRetained != nil {
					m.RetainedRemoving.Set(lib.Dir)
					m.Actions.OnForgetRetained(lib.Dir)
				}
			},
		}
	})
}

/**
 * retainedLibrariesSection 渲染保留的旧资料库，没有时不占位置。
 */
func retainedLibrariesSection(state *PanelState) {
	m := state.StorageMigration
	ui.Show(func() bool { return len(m.Retained.Get()) > 0 }, func() {
		ui.Column().
			Style(s.Width(s.Fill), s.Gap(8)).
			Children(func() {
				syncSubheading(state, locales.MigrationRetained)
				settingsNote(state, locales.MigrationRetainedHint)
				ui.For(m.Retained, func(r RetainedLibrary) RetainedLibrary { return r }, func(r RetainedLibrary) {
					ui.Column().
						Style(
							s.Width(s.Fill), s.Padding(10, 12), s.Radius(10), s.Gap(4),
							s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.CardDefault })),
						).
						Children(func() {
							ui.Text(shortenDisplayPath(r.Dir)).Style(
								monoFontAttr(), s.Width(s.Fill), s.FontSize(12), s.BreakAll(true),
								s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
							)
							ui.Show(func() bool { return retainedLibraryText(r) != "" }, func() {
								settingsNote(state, func() string { return retainedLibraryText(r) })
							})
							ui.Row().
								Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4), s.Wrap(true)).
								Children(func() {
									removing := func() bool { return m.RetainedRemoving.Get() == r.Dir }
									if !r.Offline {
										settingsActionButton(state, func() string { return locales.MigrationRevealRetained(r.Dir) }, false, nil, func() {
											if m.Actions.OnRevealDir != nil {
												m.Actions.OnRevealDir(r.Dir)
											}
										}, locales.CommonShowInFinder)
									}
									if r.removable() {
										ui.Show(removing, func() {
											ui.Text(locales.MigrationRemoving).Style(
												sansFontAttr(), s.Padding(6, 10), s.FontSize(12),
												s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
											)
										}, func() {
											syncDangerText(state, func() string { return locales.MigrationRemoveRetained(r.Dir) }, locales.CommonRemove, func() { m.requestRemoveRetained(r) })
										})
									}
									if r.forgettable() {
										settingsActionButton(state, func() string { return locales.MigrationForgetRetained(r.Dir) }, false, removing, func() {
											m.requestForgetRetained(r)
										}, locales.MigrationForget)
									}
								})
						})
				})
			})
	})
}
