/**
 * @file internal/ui/batch3_state.go
 * @description 主面板与分组编辑器、私密分组弹窗、批次 3 设置区块的状态编排：
 * 子视图回调转发、私密分组解锁集合、手动与自动安全模糊合成、条目归组以及加密条目的动作守卫。
 */
package ui

import (
	"maps"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/locales"
)

const (
	/** encryptedRoleThumb 与 encryptedRoleOriginal 为 OnLoadEncryptedMedia 的 role 取值。 */
	encryptedRoleThumb    = "thumb"
	encryptedRoleOriginal = "original"
)

/**
 * initBatch3States 创建三套子视图状态，并把它们的回调转发到 PanelState.Actions。
 * 转发闭包在触发时才读取 st.Actions，上层可以在构造之后再补接线。
 */
func (st *PanelState) initBatch3States(cfg domain.AppSettings) {
	st.PinboardEditor = NewPinboardEditorState(st.subThemeSig, PinboardEditorActions{
		OnPreviewChange: func(draft PinboardEditorDraft) {
			if fn := st.Actions.PinboardEditor.OnPreviewChange; fn != nil {
				fn(draft)
				return
			}
			// 没有人计算命中数时必须收起加载态，否则会一直停在「正在计算命中」。
			st.PinboardEditor.PreviewLoading.Set(false)
		},
		OnSave: func(draft PinboardEditorDraft) {
			if fn := st.Actions.PinboardEditor.OnSave; fn != nil {
				fn(draft)
			}
		},
		OnDeletePinboardOnly: func(id int64) {
			if fn := st.Actions.PinboardEditor.OnDeletePinboardOnly; fn != nil {
				fn(id)
			}
		},
		OnDeleteWithItems: func(id int64) {
			if fn := st.Actions.PinboardEditor.OnDeleteWithItems; fn != nil {
				fn(id)
			}
		},
		OnCancel: func() {
			st.pendingAssign = nil
			if fn := st.Actions.PinboardEditor.OnCancel; fn != nil {
				fn()
			}
		},
	})
	st.PinboardEditor.onEscape = st.HandleEscape
	st.PinboardEditor.nameTaken = func(name string, selfID int64) bool {
		return slices.ContainsFunc(st.Pinboards.Peek(), func(b domain.Pinboard) bool {
			return b.ID != selfID && (strings.EqualFold(b.Name, name) || strings.EqualFold(b.DisplayName(), name))
		}) || strings.EqualFold(name, locales.PanelAllHistory())
	}

	// 安全服务未接线时口令请求不会有回音，直接给出错误比无限转圈可靠。
	vaultUnavailable := func() { st.VaultModal.SetError(locales.PanelVaultUnavailableRetry()) }
	st.VaultModal = NewVaultModalState(st.subThemeSig, VaultModalActions{
		OnCreateVault: func(pass string) {
			if fn := st.Actions.Vault.OnCreateVault; fn != nil {
				fn(pass)
				return
			}
			vaultUnavailable()
		},
		OnCopyRecoveryKey: func(key string) {
			if fn := st.Actions.Vault.OnCopyRecoveryKey; fn != nil {
				fn(key)
				return
			}
			st.VaultModal.ToastMessage.Set(locales.PanelRecoveryKeyCopyUnavailable())
		},
		OnRecoveryKeySaved: func() {
			if fn := st.Actions.Vault.OnRecoveryKeySaved; fn != nil {
				fn()
			}
		},
		OnUnlock: func(pass string) {
			if fn := st.Actions.Vault.OnUnlock; fn != nil {
				fn(pass)
				return
			}
			vaultUnavailable()
		},
		OnRecoverWithKey: func(key, pass string) {
			if fn := st.Actions.Vault.OnRecoverWithKey; fn != nil {
				fn(key, pass)
				return
			}
			vaultUnavailable()
		},
		OnChangePassphrase: func(oldPass, newPass string) {
			if fn := st.Actions.Vault.OnChangePassphrase; fn != nil {
				fn(oldPass, newPass)
				return
			}
			vaultUnavailable()
		},
		OnLockNow: func() {
			if id := st.VaultModal.PinboardID.Peek(); id > 0 {
				st.SetPinboardUnlocked(id, false)
			} else {
				st.LockAllPinboards()
			}
			if fn := st.Actions.Vault.OnLockNow; fn != nil {
				fn()
			}
		},
		OnAutoLockChange: func(seconds int) {
			st.persistVaultAutoLock(seconds)
			if fn := st.Actions.Vault.OnAutoLockChange; fn != nil {
				fn(seconds)
			}
		},
		OnClose: func() {
			if fn := st.Actions.Vault.OnClose; fn != nil {
				fn()
			}
		},
	})
	st.VaultModal.onEscape = st.HandleEscape

	persistProcessList := func() {
		list := slices.Clone(st.Batch3.MeetingProcessList.Peek())
		st.UpdateSettings(func(c *domain.AppSettings) { c.ScreenShareProcessList = list })
	}
	st.Batch3 = NewBatch3SettingsState(Batch3SettingsActions{
		OnToggleScreenShareBlur: func(enabled bool) {
			st.UpdateSettings(func(c *domain.AppSettings) { c.ScreenShareAutoBlur = enabled })
			if !enabled {
				st.SetAutoSafeBlur(false, nil)
			}
			if fn := st.Actions.Batch3.OnToggleScreenShareBlur; fn != nil {
				fn(enabled)
			}
		},
		OnAddMeetingProcess: func(name string) {
			persistProcessList()
			if fn := st.Actions.Batch3.OnAddMeetingProcess; fn != nil {
				fn(name)
			}
		},
		OnRemoveMeetingProcess: func(name string) {
			persistProcessList()
			if fn := st.Actions.Batch3.OnRemoveMeetingProcess; fn != nil {
				fn(name)
			}
		},
		OnResetMeetingProcessDefault: func() {
			persistProcessList()
			if fn := st.Actions.Batch3.OnResetMeetingProcessDefault; fn != nil {
				fn()
			}
		},
		OnOpenVaultModal: func() {
			if fn := st.Actions.Batch3.OnOpenVaultModal; fn != nil {
				fn()
				return
			}
			st.ShowToast(locales.PanelVaultUnavailable())
		},
		OnLockVaultNow: func() {
			st.LockAllPinboards()
			if fn := st.Actions.Batch3.OnLockVaultNow; fn != nil {
				fn()
			}
		},
		OnSetVaultAutoLock: func(seconds int) {
			st.persistVaultAutoLock(seconds)
			if fn := st.Actions.Batch3.OnSetVaultAutoLock; fn != nil {
				fn(seconds)
			}
		},
		OnSelectOCREngine: func(engine OCREngineChoice) {
			st.UpdateSettings(func(c *domain.AppSettings) { c.OCREngine = domain.OCREngine(engine) })
			if fn := st.Actions.Batch3.OnSelectOCREngine; fn != nil {
				fn(engine)
			}
		},
		OnDownloadModel: func(id string) {
			if fn := st.Actions.Batch3.OnDownloadModel; fn != nil {
				fn(id)
				return
			}
			st.Batch3.SetOCRModelProgress(OCRModelUnavailable, 0, "")
		},
		OnCancelDownload: func(id string) {
			if fn := st.Actions.Batch3.OnCancelDownload; fn != nil {
				fn(id)
			}
		},
		OnDeleteModel: func(id string) {
			if fn := st.Actions.Batch3.OnDeleteModel; fn != nil {
				fn(id)
			}
		},
	})
	st.syncBatch3Settings(cfg)
}

/**
 * persistVaultAutoLock 保存自动锁定秒数；UpdateSettings 会把归一化结果同步回弹窗与设置页两处档位。
 */
func (st *PanelState) persistVaultAutoLock(seconds int) {
	st.UpdateSettings(func(c *domain.AppSettings) { c.VaultAutoLockSeconds = seconds })
}

/**
 * syncBatch3Settings 把偏好设置快照同步到批次 3 各信号，自动锁定档位同时写入弹窗与设置页。
 */
func (st *PanelState) syncBatch3Settings(cfg domain.AppSettings) {
	if st.Batch3 == nil {
		return
	}
	st.Batch3.ScreenShareAutoBlur.Set(cfg.ScreenShareAutoBlur)
	if !slices.Equal(st.Batch3.MeetingProcessList.Peek(), cfg.ScreenShareProcessList) {
		list := slices.Clone(cfg.ScreenShareProcessList)
		if list == nil {
			list = []string{}
		}
		st.Batch3.MeetingProcessList.Set(list)
	}
	st.Batch3.VaultAutoLockSeconds.Set(cfg.VaultAutoLockSeconds)
	st.VaultModal.AutoLockSeconds.Set(cfg.VaultAutoLockSeconds)
	st.Batch3.SelectedOCREngine.Set(OCREngineChoice(cfg.OCREngine))
}

/**
 * recomputeSafeBlur 以「手动值或自动值」合成生效的安全模糊状态，是 SafeBlurEnabled 唯一的写入点。
 */
func (st *PanelState) recomputeSafeBlur() {
	blur := st.Settings.Peek().SafeBlurEnabled || st.AutoSafeBlur.Peek()
	if blur && st.RenamingID.Peek() != 0 {
		// 标题编辑框只能显示明文，遮挡生效时必须先收起。
		st.CancelRename()
	}
	st.SafeBlurEnabled.Set(blur)
}

/**
 * SetAutoSafeBlur 由会议或录屏检测在 UI 线程写入自动模糊状态，不改动用户的手动设置。
 * 不触发 OnToggleSafeBlur，调用方随后读取 SafeBlurEnabled.Peek() 更新窗口内容保护。
 * @param active 是否检测到会议或录屏应用。
 * @param detected 命中的应用名称，展示在设置页。
 */
func (st *PanelState) SetAutoSafeBlur(active bool, detected []string) {
	st.AutoSafeBlur.Set(active)
	st.recomputeSafeBlur()
	name := ""
	if active {
		name = strings.Join(detected, "、")
	}
	st.Batch3.ActiveMeetingProcess.Set(name)
}

/**
 * findPinboard 在分组列表中按 ID 查找。
 */
func findPinboard(boards []domain.Pinboard, id int64) (domain.Pinboard, bool) {
	for _, b := range boards {
		if b.ID == id {
			return b, true
		}
	}
	return domain.Pinboard{}, false
}

/**
 * IsPinboardLocked 判断分组是否为尚未解锁的私密分组（使用 Peek，供处理器调用）。
 */
func (st *PanelState) IsPinboardLocked(id int64) bool {
	board, ok := findPinboard(st.Pinboards.Peek(), id)
	return ok && board.IsEncrypted && !st.UnlockedPinboards.Peek()[id]
}

/**
 * ActivePinboardLocked 判断当前激活分组是否处于锁定态（使用 Peek）。
 */
func (st *PanelState) ActivePinboardLocked() bool {
	return st.IsPinboardLocked(st.ActivePinboardID.Peek())
}

/**
 * ActivePinboardLockedReactive 响应式判断当前激活分组是否处于锁定态，供主体区切换占位。
 */
func (st *PanelState) ActivePinboardLockedReactive() bool {
	id := st.ActivePinboardID.Get()
	board, ok := findPinboard(st.Pinboards.Get(), id)
	return ok && board.IsEncrypted && !st.UnlockedPinboards.Get()[id]
}

/**
 * RequestUnlockActivePinboard 当前激活分组锁定时请求上层打开解锁弹窗，未锁定时不做任何事。
 */
func (st *PanelState) RequestUnlockActivePinboard() {
	board, ok := findPinboard(st.Pinboards.Peek(), st.ActivePinboardID.Peek())
	if !ok || !st.IsPinboardLocked(board.ID) {
		return
	}
	if st.Actions.OnLockedPinboardSelected != nil {
		st.Actions.OnLockedPinboardSelected(board)
	}
}

/**
 * SetPinboardUnlocked 更新私密分组的解锁状态，须在 UI 线程调用。
 * 解锁后由上层重新加载列表；锁定时立即清除界面与内存里属于该分组的明文。
 * @param id 私密分组 ID。
 * @param unlocked true 表示已解锁。
 */
func (st *PanelState) SetPinboardUnlocked(id int64, unlocked bool) {
	if id <= 0 {
		return
	}
	next := maps.Clone(st.UnlockedPinboards.Peek())
	if next == nil {
		next = map[int64]bool{}
	}
	if unlocked {
		next[id] = true
	} else {
		delete(next, id)
	}
	st.UnlockedPinboards.Set(next)
	st.syncVaultStatus()
	if !unlocked {
		st.purgePinboardContent(id)
	}
}

/**
 * LockAllPinboards 把全部已解锁的私密分组切回锁定态并清除其界面内容。
 */
func (st *PanelState) LockAllPinboards() {
	for id := range st.UnlockedPinboards.Peek() {
		st.SetPinboardUnlocked(id, false)
	}
}

/**
 * syncVaultStatus 由分组列表与解锁集合推导设置页的私密分组状态。
 */
func (st *PanelState) syncVaultStatus() {
	configured := slices.ContainsFunc(st.Pinboards.Peek(), func(b domain.Pinboard) bool { return b.IsEncrypted })
	st.Batch3.VaultConfigured.Set(configured)
	st.Batch3.VaultUnlocked.Set(len(st.UnlockedPinboards.Peek()) > 0)
}

/**
 * reconcilePinboards 在分组列表更新后修正依赖它的状态：分组被删时回到全部历史，
 * 激活分组变为锁定的私密分组时撤下已展示的条目。
 */
func (st *PanelState) reconcilePinboards(boards []domain.Pinboard) {
	unlocked := maps.Clone(st.UnlockedPinboards.Peek())
	before := len(unlocked)
	maps.DeleteFunc(unlocked, func(id int64, _ bool) bool {
		b, ok := findPinboard(boards, id)
		return !ok || !b.IsEncrypted
	})
	if len(unlocked) != before {
		st.UnlockedPinboards.Set(unlocked)
	}
	if id := st.ActivePinboardID.Peek(); id > 0 {
		if _, ok := findPinboard(boards, id); !ok {
			st.ActivePinboardID.Set(0)
			st.PageOffset.Set(0)
		}
	}
	if st.ActivePinboardLocked() && len(st.Items.Peek()) > 0 {
		st.clearPanelContent()
	}
	st.syncVaultStatus()
}

/**
 * clearPanelContent 清空列表及一切引用列表条目的界面状态。
 */
func (st *PanelState) clearPanelContent() {
	st.Items.Set([]domain.ClipItem{})
	st.Total.Set(0)
	st.PageOffset.Set(0)
	st.SelectedIndex.Set(0)
	st.ClearMultiSelect()
	// 编辑框随卡片卸载时不会触发失焦，草稿里的私密标题须在这里清掉。
	st.CancelRename()
	st.discardQuickLook()
}

/**
 * discardQuickLook 关闭速览并丢弃条目副本与编辑草稿。
 */
func (st *PanelState) discardQuickLook() {
	st.CloseQuickLook()
	st.QuickLookItem.Set(nil)
	st.QuickLookDraftTitle.Set("")
	st.QuickLookDraftContent.Set("")
}

/**
 * purgePinboardContent 清除界面中属于指定私密分组的明文。
 * 全部历史与回收站里的该组条目就地抹去正文，仅保留锁定占位，避免列表跳动。
 */
func (st *PanelState) purgePinboardContent(id int64) {
	st.secureThumbs.purge(id)
	st.ClearToast()

	belongs := func(it domain.ClipItem) bool {
		return it.PinboardID != nil && *it.PinboardID == id
	}
	if st.ActivePinboardID.Peek() == id {
		st.clearPanelContent()
		// 搜索词可能就是私密正文的片段。
		st.Query.Set("")
		st.SourceAppFilter.Set("")
	} else {
		if slices.ContainsFunc(st.SelectedItems(), belongs) {
			st.ClearMultiSelect()
		}
		if cur := st.QuickLookItem.Peek(); cur != nil && belongs(*cur) {
			st.discardQuickLook()
		}
		if scrubbed, changed := scrubItems(st.Items.Peek(), belongs); changed {
			st.Items.Set(scrubbed)
		}
	}
	if scrubbed, changed := scrubItems(st.TrashState.Items.Peek(), belongs); changed {
		st.TrashState.Items.Set(scrubbed)
	}
	if belongs(st.activeTemplateItem) {
		st.closeActiveTemplate()
	}
}

/**
 * ForgetItems 丢弃界面里对指定条目的旧副本（速览、多选、临时显示的凭证与模板窗），须在 UI 线程调用。
 * 条目移入私密分组后，这些副本仍带着原分组标记和明文，锁定时无法按分组识别，因此在归组成功时就要清掉。
 */
func (st *PanelState) ForgetItems(ids []int64) {
	match := func(id int64) bool { return id > 0 && slices.Contains(ids, id) }
	if cur := st.QuickLookItem.Peek(); cur != nil && match(cur.ID) {
		st.discardQuickLook()
	}
	if slices.ContainsFunc(st.SelectedItems(), func(it domain.ClipItem) bool { return match(it.ID) }) {
		st.ClearMultiSelect()
	}
	if match(st.activeTemplateItem.ID) {
		st.closeActiveTemplate()
	}
	st.forgetNearbyItems(match)
	// 冲突副本以同步标识区分，界面无法判断它是否来自这些条目，整体清掉后由上层重新加载。
	st.Sync.reloadConflicts()
	st.ClearRevealedSecrets()
}

/**
 * notePrivateActivity 把对私密条目的输入报告给上层。普通条目不产生回调。
 */
func (st *PanelState) notePrivateActivity(item domain.ClipItem) {
	if item.IsEncrypted && item.PinboardID != nil && st.Actions.OnPrivateActivity != nil {
		st.Actions.OnPrivateActivity(*item.PinboardID)
	}
}

/**
 * watchPrivateEditing 在速览草稿与卡片标题草稿变化时登记活跃。打字本身不会读取私密分组，
 * 不登记的话持续编辑也会被当作空闲，超时锁定会丢弃尚未保存的草稿。
 */
func (st *PanelState) watchPrivateEditing() {
	type draft struct {
		editing        bool
		title, content string
	}
	ui.Watch(func() draft {
		if !st.QuickLookEditMode.Get() {
			return draft{}
		}
		return draft{editing: true, title: st.QuickLookDraftTitle.Get(), content: st.QuickLookDraftContent.Get()}
	}, func(cur, _ draft) {
		if item := st.QuickLookItem.Peek(); cur.editing && item != nil {
			st.notePrivateActivity(*item)
		}
	})
	type rename struct {
		id    int64
		title string
	}
	ui.Watch(func() rename {
		return rename{st.RenamingID.Get(), st.RenameDraft.Get()}
	}, func(cur, _ rename) {
		for _, item := range st.Items.Peek() {
			if cur.id != 0 && item.ID == cur.id {
				st.notePrivateActivity(item)
			}
		}
	})
}

/**
 * closeActiveTemplate 关闭模板填参窗并丢弃模板正文与已填内容。
 */
func (st *PanelState) closeActiveTemplate() {
	st.activeTemplateItem = domain.ClipItem{}
	st.TemplateModal.Open.Set(false)
	st.TemplateModal.Title.Set("")
	st.TemplateModal.RawTemplate.Set("")
	st.TemplateModal.InputValues.Set(map[string]string{})
}

/**
 * scrubItems 返回抹去命中条目明文字段的副本，无命中时返回 changed=false。
 */
func scrubItems(items []domain.ClipItem, match func(domain.ClipItem) bool) (out []domain.ClipItem, changed bool) {
	out = slices.Clone(items)
	for i := range out {
		if !match(out[i]) {
			continue
		}
		out[i].IsEncrypted = true
		out[i].Title = ""
		out[i].ContentText = ""
		out[i].RichHTML = ""
		out[i].OCRText = ""
		changed = true
	}
	return out, changed
}

/**
 * isLockedItem 判断加密条目是否没有可读内容。标题与正文同时为空说明上层未能解密。
 */
func isLockedItem(item domain.ClipItem) bool {
	return item.IsEncrypted && strings.TrimSpace(item.Title) == "" && strings.TrimSpace(item.ContentText) == ""
}

/**
 * itemLockedIn 结合解锁集合判断条目是否锁定：已解锁分组里的图片可能本来就没有标题与正文。
 */
func itemLockedIn(item domain.ClipItem, unlocked map[int64]bool) bool {
	return isLockedItem(item) && (item.PinboardID == nil || !unlocked[*item.PinboardID])
}

/**
 * ItemLocked 判断加密条目当前是否不可读（使用 Peek，供处理器调用）。
 */
func (st *PanelState) ItemLocked(item domain.ClipItem) bool {
	return itemLockedIn(item, st.UnlockedPinboards.Peek())
}

/**
 * ItemLockedReactive 响应式判断加密条目当前是否不可读。
 */
func (st *PanelState) ItemLockedReactive(item domain.ClipItem) bool {
	return itemLockedIn(item, st.UnlockedPinboards.Get())
}

/**
 * blockEncrypted 拦截会把明文写到私密分组之外的动作，命中时给出提示并返回 true。
 */
func (st *PanelState) blockEncrypted(items ...domain.ClipItem) bool {
	if !slices.ContainsFunc(items, func(it domain.ClipItem) bool { return it.IsEncrypted }) {
		return false
	}
	st.ShowToast(locales.PanelPrivateActionBlocked())
	return true
}

/**
 * AnnotateItem 对图片条目发起二次标注，加密条目会被拦截。
 */
func (st *PanelState) AnnotateItem(item domain.ClipItem) {
	if st.blockEncrypted(item) {
		return
	}
	if st.Actions.OnTriggerAnnotate != nil {
		st.Actions.OnTriggerAnnotate(item)
		return
	}
	st.ShowToast(locales.PanelAnnotateReady())
}

/**
 * PinItemToScreen 把条目贴到桌面，加密条目会被拦截。
 */
func (st *PanelState) PinItemToScreen(item domain.ClipItem) {
	if st.blockEncrypted(item) {
		return
	}
	if st.Actions.OnTriggerPinToScreen != nil {
		st.Actions.OnTriggerPinToScreen(item)
		return
	}
	st.ShowToast(locales.PanelPinned())
}

/**
 * RecognizeItemText 对图片条目发起离线提字，加密条目会被拦截。
 */
func (st *PanelState) RecognizeItemText(item domain.ClipItem) {
	if st.blockEncrypted(item) {
		return
	}
	if st.Actions.OnTriggerOCR != nil {
		st.Actions.OnTriggerOCR(item)
		return
	}
	st.ShowToast(locales.PanelOCRHint())
}

/**
 * EnqueueSelectedItems 把多选条目批量加入顺序队列，选区含加密条目时整批拦截并保留选区。
 */
func (st *PanelState) EnqueueSelectedItems() {
	items := st.SelectedItems()
	if st.blockEncrypted(items...) {
		return
	}
	if st.Actions.OnAddToQueue != nil {
		st.Actions.OnAddToQueue(items)
	} else {
		st.QueueCount.Set(st.QueueCount.Peek() + len(items))
		st.ShowToast(locales.PanelQueueAddedCount(len(items)))
	}
	st.ClearMultiSelect()
}

/**
 * AssignItemsToPinboard 把条目归入分组，pinboardID 为 0 表示移出分组；已在目标分组内的条目会被略过。
 * 目标为锁定的私密分组时照常转发，由上层负责先解锁再加密写入。
 */
func (st *PanelState) AssignItemsToPinboard(items []domain.ClipItem, pinboardID int64) {
	moving := slices.DeleteFunc(slices.Clone(items), func(it domain.ClipItem) bool {
		return itemPinboardID(it) == pinboardID
	})
	if len(moving) == 0 {
		return
	}
	if st.Actions.OnAssignPinboard != nil {
		st.Actions.OnAssignPinboard(moving, pinboardID)
	} else if board, ok := findPinboard(st.Pinboards.Peek(), pinboardID); ok {
		st.ShowToast(locales.PanelAssigned(board.DisplayName()))
	} else {
		st.ShowToast(locales.PanelUnassigned())
	}
	if len(items) > 1 {
		st.ClearMultiSelect()
	}
}

/**
 * itemPinboardID 返回条目所在分组 ID，未归组时为 0。
 */
func itemPinboardID(item domain.ClipItem) int64 {
	if item.PinboardID == nil {
		return 0
	}
	return *item.PinboardID
}

/**
 * RequestNewPinboard 打开空白分组编辑器，默认手动分组。
 */
func (st *PanelState) RequestNewPinboard() {
	st.pendingAssign = nil
	st.PinboardEditor.OpenSpec(PinboardEditorSpec{Mode: PinboardModeManual, AutoApplyEnabled: true})
}

/**
 * RequestEditPinboard 请求编辑已有分组。规则 JSON 由上层解析；上层未接线时，
 * 仅对不含规则的分组直接打开编辑器，避免保存时把看不见的规则覆盖掉。
 */
func (st *PanelState) RequestEditPinboard(id int64) {
	board, ok := findPinboard(st.Pinboards.Peek(), id)
	if !ok {
		return
	}
	st.pendingAssign = nil
	if st.Actions.OnEditPinboard != nil {
		st.Actions.OnEditPinboard(board)
		return
	}
	if strings.TrimSpace(board.SmartRuleJSON) != "" {
		st.ShowToast(locales.PanelRulesNotEditable())
		return
	}
	mode := PinboardModeManual
	if board.IsEncrypted {
		mode = PinboardModeEncrypted
	}
	st.PinboardEditor.OpenSpec(PinboardEditorSpec{
		PinboardID: board.ID, Name: board.Name, AccentKey: board.ColorToken, IsSystem: board.IsSystem, Mode: mode,
	})
}
