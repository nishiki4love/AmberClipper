/**
 * @file internal/app/lifecycle.go
 * @description 应用运行时生命周期、后台任务启停、主面板调度、设置热更新与 UI 线程投递。
 */
package app

import (
	"errors"
	"log"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/internal/window"
	"github.com/nishiki4love/AmberClipper/locales"
	"github.com/nishiki4love/AmberClipper/modules/maccapture"
)

/**
 * startRuntime 在 mygo.App.WhenReady 阶段初始化原生窗口、系统主题订阅、托盘菜单、全局快捷键与后台任务。
 */
func (a *amberApp) startRuntime() {
	// 1. 配置为菜单栏常驻模式（默认不在程序坞显示图标）。
	window.ConfigureMenuBarApp()
	// 窗口全部隐藏后 macOS 会让应用进入 App Nap：热键呼出明显变慢，剪贴板轮询也会被推迟。
	// 此声明只解除降频，不阻止电脑休眠。
	if a.opts.KeepRunning != nil {
		a.addCleanup(a.opts.KeepRunning("respond to capture and clipboard shortcuts"))
	}

	// 2. 初始化并订阅 macOS 系统深浅色外观变更，同步刷新主面板、贴图与二级浮窗主题。
	appearance := a.opts.SystemAppearance
	if appearance == nil {
		appearance = mygo.Theme
	}
	initialDark := appearance.IsDark()
	a.systemDark.Store(initialDark)
	a.state.SetSystemDark(initialDark)
	initialTheme := a.currentTheme()
	a.secondaryTheme.Set(initialTheme)
	a.pinMgr.RefreshTheme(initialTheme)

	cfg := a.settingsSvc.Current()

	// 先确定界面语言，此后创建的窗口、托盘与提示直接使用正确的文案。
	if a.opts.OnLocaleChanged != nil {
		a.addCleanup(a.opts.OnLocaleChanged(a.handleLocaleChanged))
	}
	a.applyLanguage(cfg.InterfaceLanguage)

	// 先完成一次会议与录屏检测，主面板创建时就带上正确的内容保护状态。
	a.shareGuard.SetAutoEnabled(cfg.ScreenShareAutoBlur)
	a.openMainPanel(cfg)

	// 订阅系统深浅色切换并经由 postToUI 安全更新响应式主题信号与窗口毛玻璃材质。
	unsubTheme := appearance.OnUpdated(func() {
		dark := appearance.IsDark()
		a.systemDark.Store(dark)
		nextTheme := a.currentTheme()
		a.pinMgr.RefreshTheme(nextTheme)
		// 主题切换不访问资料库，迁移期间也应立即生效。
		a.dispatchToUI(func() {
			a.state.SetSystemDark(dark)
			a.secondaryTheme.Set(nextTheme)
			a.syncWindowVibrancies(dark)
		})
	})
	a.addCleanup(unsubTheme)

	// 3. 初始化菜单栏托盘并挂载完整截图与剪贴板菜单回调。
	trayMgr, err := window.NewTrayManager(window.TrayOptions{
		ID:              "amberclipper.menubar",
		Icon:            buildTrayIconPNG(),
		ToolTip:         locales.TrayToolTip(),
		SafeBlurEnabled: cfg.SafeBlurEnabled,
		HideStatusIcon:  cfg.HideStatusBarIcon,
		Accelerators:    domainShortcutsToWindowAccelerators(cfg.GlobalShortcuts),
		Factory:         a.opts.TrayFactory,
		Actions: window.TrayActions{
			OnCaptureArea: a.unlessMigrating(func() {
				a.startRegionCapture(domain.CaptureRequest{
					Mode:          domain.CaptureModeRegion,
					HideMainPanel: a.settingsSvc.Current().HidePanelOnCapture,
				})
			}),
			OnCaptureDelayed: func(seconds int) {
				a.unlessMigrating(func() { a.startDelayedCapture(seconds) })()
			},
			OnCaptureRepeat:   a.unlessMigrating(a.startRepeatLastCapture),
			OnCaptureScroll:   a.unlessMigrating(a.triggerScrollCapture),
			OnOpenClipboard:   a.unlessMigrating(a.togglePanel),
			OnToggleSafeBlur:  a.handleTraySafeBlurToggle,
			OnOpenPreferences: a.unlessMigrating(a.openPreferencesWindow),
			OnCheckUpdates:    a.checkUpdatesFromTray,
			OnQuit: func() {
				mygo.App.Quit()
			},
			OnVisibilityChanged: func(visible bool) {
				a.runOrDefer(func() {
					hidden := !visible
					if a.settingsSvc.Current().HideStatusBarIcon != hidden {
						_, _ = a.settingsSvc.Update(a.ctx, func(c *domain.AppSettings) {
							c.HideStatusBarIcon = hidden
						})
					}
				})
			},
		},
	})
	if err != nil {
		log.Printf("amberclipper: 初始化菜单栏托盘失败: %v", err)
	} else {
		a.mu.Lock()
		a.trayMgr = trayMgr
		a.mu.Unlock()
	}

	// 4. 初始化全局快捷键管理器并按持久化配置注册全部默认热键。
	shortcutMgr := window.NewShortcutManager(a.opts.ShortcutBackend)
	a.mu.Lock()
	a.shortcutMgr = shortcutMgr
	a.mu.Unlock()
	a.applyShortcuts()

	// 5. 启动后台低功耗剪贴板监听、敏感凭证定时销毁与 24 小时回收站自动清理调度器。
	a.startBackgroundServices()
	a.startBatch3Runtime()

	// 若上次退出前顺序粘贴队列仍存有待出队项，则在运行期启动后初始化控制器并自动以非激活方式显现悬浮胶囊。
	a.ensureQueueCapsuleController()
	a.syncInitialQueueSnapshot(true)

	// 6. 按设置启动同步，并在后台清理上次中断的资料库移动。
	a.startSyncRuntime()
	a.goBackground(a.recoverStorageMigration)

	// 7. 同步更新策略：自动检查仅在用户开启且已配置更新源时生效，静默安装始终关闭。
	a.updateSvc.Apply(cfg.AutoCheckUpdates)
	a.addCleanup(a.updateSvc.Watch(func() { a.postToUI(a.syncUpdateStatus) }))
	a.postToUI(a.syncUpdateStatus)

	// 8. 已授权时预热截图管线（只枚举显示器，不截屏、不弹窗），避免首次截图明显慢于后续。
	if a.capturer != nil {
		go func() {
			if err := a.capturer.WarmUp(a.ctx); err != nil && !errors.Is(err, maccapture.ErrPermissionDenied) {
				log.Printf("amberclipper: 截图预热失败，首次截图时将重新枚举: %v", err)
			}
		}()
	}

	// 9. 归还启动期的临时内存。常驻应用空闲时几乎不触发 GC，不主动归还会一直占着。
	a.trimMemoryWhenIdle()
}

/**
 * openMainPanel 创建并预热主面板窗口控制器，初始内容保护采用手动与自动合成后的生效值。
 * @param cfg 当前偏好设置快照。
 */
func (a *amberApp) openMainPanel(cfg domain.AppSettings) {
	contentProtection := a.effectiveSafeBlur()
	panelCtrl := window.NewPanelController(window.PanelOptions{
		Title:             "AmberClipper",
		Content:           ui.View(amberui.PanelView(a.state)),
		Vibrancy:          vibrancyForTheme(a.currentTheme().Dark),
		CornerRadius:      window.DefaultPanelCornerRadius,
		ContentProtection: &contentProtection,
		Opacity:           float64(cfg.PanelOpacity) / 100.0,
		InitialSnapshot:   geometryToDockSnapshot(cfg),
		WindowFactory:     a.opts.WindowFactory,
		ScreenProvider:    a.opts.ScreenProvider,
		OnStateChange:     a.handlePanelDockStateChange,
		OnSnapPreview:     a.handlePanelSnapPreview,
		OnVisibilityChange: func(visible bool) {
			if !visible {
				// 「隐藏即锁」的分组在隐藏瞬间清零密钥，不等待 UI 队列。
				a.vaultSvc.LockHideOnPanelSessions()
			} else {
				// 系统睡眠期间巡检不会运行，呼出面板时先锁定已经到期的分组，避免展示睡前的明文。
				a.vaultSvc.CheckAutoLock(a.clock())
			}
			if !visible {
				// 失焦、全局快捷键与 Esc 都会经过这里。只清理内存，迁移期间也要立即执行。
				a.dispatchToUI(a.state.HandlePanelHidden)
				a.trimMemoryWhenIdle()
				return
			}
			a.retryRetiredCleanup()
			a.postToUI(func() {
				a.state.Now.Set(a.clock())
				a.reloadAllData()
				a.state.FocusSearch()
			})
		},
	})
	panelCtrl.SetAutoSnapEnabled(cfg.EdgeSnapEnabled)
	panelCtrl.WarmUp()

	a.mu.Lock()
	a.panelCtrl = panelCtrl
	a.mu.Unlock()
}

/**
 * Close 优雅停止后台协程、倒计时与 OCR 任务，注销全局快捷键，
 * 安全销毁主面板、捕获遮罩、倒计时窗、全部桌面贴图、OCR 浮窗与二次标注窗，最后关闭 SQLite 数据库。
 * 私密分组密钥最先清零，仍在派生中的解锁结果会被丢弃，不会在退出过程中重新装入内存。
 * 进行中的资料库迁移会被取消并等待它回滚；已经越过提交点时等待它完成切换。
 */
func (a *amberApp) Close() {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	a.closed = true
	if a.trimTimer != nil {
		a.trimTimer.Stop()
	}
	cleanups := a.cleanups
	a.cleanups = nil
	shortcutMgr := a.shortcutMgr
	a.shortcutMgr = nil
	trayMgr := a.trayMgr
	a.trayMgr = nil
	panelCtrl := a.panelCtrl
	a.panelCtrl = nil
	prefsWin := a.prefsWin
	a.prefsWin = nil
	ocrWin := a.ocrWin
	ocrCleanups := a.ocrWinCleanups
	a.ocrWin = nil
	a.ocrWinCleanups = nil
	a.ocrState = nil
	editorWin := a.editorWin
	editorCleanups := a.editorWinCleanups
	a.editorWin = nil
	a.editorWinCleanups = nil
	a.editorState = nil
	viewerWin := a.viewerWin
	viewerCleanups := a.viewerWinCleanups
	a.viewerWin = nil
	a.viewerWinCleanups = nil
	a.viewerState = nil
	workshopWin := a.workshopWin
	workshopCleanups := a.workshopWinCleanups
	a.workshopWin = nil
	a.workshopWinCleanups = nil
	a.workshopState = nil
	scrollSess := a.scrollSession
	a.scrollSession = nil
	a.scrollUIState = nil
	cdCancel := a.countdownCancel
	a.countdownCancel = nil
	a.countdownGen++
	a.activeOverlayState = nil
	a.activeCountdownState = nil
	a.mu.Unlock()

	if a.vaultSvc != nil {
		a.vaultSvc.Close()
	}

	// 取消上下文、倒计时与滚动长截图会话，再停止后台监听与清理调度并等待所有托管协程退出。
	if cdCancel != nil {
		cdCancel()
	}
	if scrollSess != nil {
		scrollSess.Cancel()
	}
	a.cancel()
	if a.shareGuard != nil {
		if err := a.shareGuard.Close(); err != nil {
			log.Printf("amberclipper: 停止会议与录屏检测失败: %v", err)
		}
	}
	if a.monitor != nil {
		a.monitor.Stop()
	}
	if a.expiry != nil {
		a.expiry.Stop()
	}
	if a.trashSched != nil {
		a.trashSched.Stop()
	}
	// 先停止同步：配对等操作会一直等待对方，只有引擎停止才会返回。
	a.closeSync()
	a.waitBackground()
	a.finishBatch3Close()

	for _, off := range cleanups {
		if off != nil {
			off()
		}
	}
	for _, off := range ocrCleanups {
		if off != nil {
			off()
		}
	}
	for _, off := range editorCleanups {
		if off != nil {
			off()
		}
	}
	for _, off := range viewerCleanups {
		if off != nil {
			off()
		}
	}
	for _, off := range workshopCleanups {
		if off != nil {
			off()
		}
	}

	if a.captureOverlayCtrl != nil {
		a.captureOverlayCtrl.Close()
	}
	if a.scrollOverlayCtrl != nil {
		a.scrollOverlayCtrl.Close()
	}
	if a.countdownCtrl != nil {
		a.countdownCtrl.Close()
	}
	if a.cursorList != nil {
		a.cursorList.Close()
	}
	if a.queueCapsuleCtrl != nil {
		a.queueCapsuleCtrl.Destroy()
	}
	if a.pinMgr != nil {
		a.pinMgr.CloseAll()
	}
	if workshopWin != nil {
		workshopWin.Destroy()
	}
	if viewerWin != nil {
		viewerWin.Destroy()
	}
	if editorWin != nil {
		editorWin.Destroy()
	}
	if ocrWin != nil {
		ocrWin.Destroy()
	}
	if shortcutMgr != nil {
		shortcutMgr.UnregisterAll()
	}
	if trayMgr != nil {
		trayMgr.Destroy()
	}
	if prefsWin != nil {
		prefsWin.Destroy()
	}
	if panelCtrl != nil {
		panelCtrl.Destroy()
	}
	if a.store != nil {
		if err := a.store.Close(); err != nil {
			log.Printf("amberclipper: 关闭 SQLite 资料库失败: %v", err)
		}
	}
}

/**
 * trimMemoryWhenIdle 在最后一次截图或面板操作 2 秒后归还空闲内存。
 * 全屏帧与列表刷新会留下数十 MB 临时缓冲，而常驻应用空闲时几乎不触发 GC，
 * 主动归还才能守住静默内存红线；连续操作会不断顺延，避免与交互争抢 CPU。
 */
func (a *amberApp) trimMemoryWhenIdle() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return
	}
	if a.trimTimer == nil {
		a.trimTimer = time.AfterFunc(memoryTrimDelay, func() {
			// 带清理函数的窗口与位图需要两轮 GC 才真正释放像素。
			runtime.GC()
			debug.FreeOSMemory()
		})
		return
	}
	a.trimTimer.Reset(memoryTrimDelay)
}

/**
 * chooseScreenshotSaveDir 调用系统目录选择器或注入的 OpenDirDialog 更新 ScreenshotSaveDir 配置。
 */
func (a *amberApp) chooseScreenshotSaveDir() {
	picker := a.opts.OpenDirDialog
	isCustom := picker != nil
	if picker == nil {
		picker = a.defaultOpenDirDialog
	}

	runPick := func() {
		chosen, err := a.pickInSettings(picker)
		if err != nil {
			a.postToUI(func() {
				a.showSettingsFailure(locales.AppChooseCaptureFolderFailed, err)
			})
			return
		}
		dir := strings.TrimSpace(chosen)
		if dir == "" {
			return
		}
		updated, err := a.settingsSvc.Update(a.ctx, func(cfg *domain.AppSettings) {
			cfg.ScreenshotSaveDir = dir
		})
		if err != nil {
			a.postToUI(func() {
				a.showSettingsFailure(locales.AppUpdateCaptureFolderFailed, err)
			})
			return
		}
		a.postToUI(func() {
			a.state.SyncFromSettings(updated)
			a.state.ShowToast(locales.AppCaptureFolderUpdated())
		})
	}

	if isCustom {
		runPick()
		return
	}
	a.goBackground(runPick)
}

/**
 * openDataDir 在 macOS 访达中打开当前应用的本地数据目录（包含 SQLite 资料库与媒体缩略图）。
 */
func (a *amberApp) openDataDir() {
	if err := a.bridge.RevealInFinder(a.store.BaseDir()); err != nil {
		a.state.ShowToast(failureText(locales.AppOpenDataFolderFailed, err))
		return
	}
	a.state.ShowToast(locales.AppDataFolderOpened())
}

/**
 * handleClipboardItemCaptured 响应剪贴板监听引擎在后台协程中捕获的新增或去重刷新记录：
 * 1. 若为敏感凭证，向销毁调度器登记最近到期时间以精准唤醒；
 * 2. 执行保留条数与保留天数清理策略（置顶与分组条目受保护）；
 * 3. 经由 postToUI 安全切回 UI 线程刷新列表与高频来源统计。
 * @param ev 剪贴板采集变更事件。
 */
func (a *amberApp) handleClipboardItemCaptured(ev clip.ChangeEvent) {
	if ev.Item.IsSecret && ev.Item.ExpiresAt != nil && a.expiry != nil {
		a.expiry.NotifyNextExpiry(*ev.Item.ExpiresAt)
	}

	cfg := a.settingsSvc.Current()
	if _, err := a.store.Clips().EnforceRetention(a.ctx, cfg.RetentionCount, cfg.RetentionDays, a.clock()); err != nil {
		log.Printf("amberclipper: 执行保留策略清理失败: %v", err)
	}

	a.postToUI(a.reloadAfterBackgroundChange)
}

/**
 * handleSettingsChanged 统一处理 settings.Service 持久化后的运行期副作用同步，
 * 涵盖窗口不透明度、边缘吸附、安全模糊与防录屏、贴图跨全屏空间、四套主题与二级浮窗刷新、
 * 托盘图标显隐、开机自启、保留策略与快捷键更新。
 * @param cfg 最新生效的应用偏好设置快照。
 */
func (a *amberApp) handleSettingsChanged(cfg domain.AppSettings) {
	a.mu.Lock()
	prev := a.prevSettings.Clone()
	a.prevSettings = cfg.Clone()
	panel := a.panelCtrl
	tray := a.trayMgr
	a.mu.Unlock()

	if panel != nil {
		if cfg.PanelOpacity != prev.PanelOpacity {
			panel.SetOpacity(float64(cfg.PanelOpacity) / 100.0)
		}
		if cfg.EdgeSnapEnabled != prev.EdgeSnapEnabled {
			panel.SetAutoSnapEnabled(cfg.EdgeSnapEnabled)
		}
	}
	a.applyBatch3Settings(cfg, prev)
	a.applySyncSettings(cfg, prev)
	if cfg.AutoCheckUpdates != prev.AutoCheckUpdates {
		a.updateSvc.Apply(cfg.AutoCheckUpdates)
		a.postToUI(a.syncUpdateStatus)
	}

	if cfg.PinAcrossSpaces != prev.PinAcrossSpaces && a.pinMgr != nil {
		a.pinMgr.SetAcrossSpaces(cfg.PinAcrossSpaces)
	}

	if cfg.ThemePack != prev.ThemePack || cfg.AppearanceMode != prev.AppearanceMode || cfg.PanelOpacity != prev.PanelOpacity {
		dark := a.systemDark.Load()
		nextTheme := a.currentTheme()
		if a.pinMgr != nil {
			a.pinMgr.RefreshTheme(nextTheme)
		}
		a.postToUI(func() {
			if a.secondaryTheme != nil {
				a.secondaryTheme.Set(nextTheme)
			}
			a.syncWindowVibrancies(dark)
		})
	}

	if tray != nil {
		if cfg.SafeBlurEnabled != prev.SafeBlurEnabled && tray.SafeBlurEnabled() != cfg.SafeBlurEnabled {
			tray.SetSafeBlur(cfg.SafeBlurEnabled)
		}
		if cfg.HideStatusBarIcon != prev.HideStatusBarIcon && tray.IsHidden() != cfg.HideStatusBarIcon {
			tray.SetHidden(cfg.HideStatusBarIcon)
			if cfg.HideStatusBarIcon {
				shortcutLabel := cfg.GlobalShortcuts[domain.ShortcutTogglePanel]
				a.postToUI(func() {
					a.state.ShowToast(window.HideStatusIconNotice(shortcutLabel))
				})
			}
		}
	}

	if cfg.LaunchAtLogin != prev.LaunchAtLogin {
		setter := a.opts.SetOpenAtLogin
		if setter == nil {
			setter = mygo.App.SetOpenAtLogin
		}
		if err := setter(cfg.LaunchAtLogin); err != nil {
			log.Printf("amberclipper: 更新开机自启状态失败: %v", err)
			a.postToUI(func() {
				a.state.ShowToast(locales.AppLaunchAtLoginFailed())
			})
		}
	}

	if cfg.RetentionCount != prev.RetentionCount || cfg.RetentionDays != prev.RetentionDays {
		if res, err := a.store.Clips().EnforceRetention(a.ctx, cfg.RetentionCount, cfg.RetentionDays, a.clock()); err == nil && res.Count > 0 {
			a.postToUI(func() {
				a.reloadAllData()
			})
		}
	}

	if !shortcutsEqual(cfg.GlobalShortcuts, prev.GlobalShortcuts) || !slices.Equal(cfg.ItemShortcuts, prev.ItemShortcuts) {
		a.applyShortcuts()
		a.postToUI(a.syncBoundItems)
	}
}

/**
 * handlePanelDockStateChange 响应主面板停靠位置、布局模式或窗口尺寸变化，
 * 同步更新 UI 排版模式并将最新窗口几何持久化到 settings.Service。
 * @param snap 主面板最新的停靠快照。
 */
func (a *amberApp) handlePanelDockStateChange(snap window.DockSnapshot) {
	a.postToUI(func() {
		a.state.SetDockEdge(snap.Edge)
	})

	// 迁移期间仍可以移动窗口，位置在结束后补存，此时写库会让界面线程一直等待。
	a.runOrDefer(func() {
		nextGeom := dockSnapshotToGeometry(snap)
		cur := a.settingsSvc.Current()
		if cur.DockEdge == domain.DockEdge(snap.Edge) && cur.WindowGeometry == nextGeom {
			return
		}
		_, err := a.settingsSvc.Update(a.ctx, func(cfg *domain.AppSettings) {
			cfg.DockEdge = domain.DockEdge(snap.Edge)
			cfg.WindowGeometry = nextGeom
		})
		if err != nil {
			log.Printf("amberclipper: 持久化窗口停靠位置失败: %v", err)
		}
	})
}

/**
 * handlePanelSnapPreview 将四边 24px 吸附热区预览状态切回 UI 线程展示轻量提示。
 * @param preview 当前吸附预览描述。
 */
func (a *amberApp) handlePanelSnapPreview(preview window.SnapPreview) {
	text := ""
	if preview.Active {
		text = snapPreviewMessage(preview.Edge)
	}
	a.postToUI(func() {
		a.state.SnapPreviewText.Set(text)
	})
}

/**
 * reloadAllData 在 UI 主线程同步刷新分组列表、高频来源前 6 与当前已加载的历史记录。
 */
func (a *amberApp) reloadAllData() {
	a.reloadPanelMeta()
	a.refreshItems()
	a.refreshTrashData()
}

/**
 * reloadPanelMeta 刷新分组列表与高频来源统计，不触碰条目列表。
 */
func (a *amberApp) reloadPanelMeta() {
	if boards, err := a.store.Clips().ListPinboards(a.ctx); err == nil {
		a.state.SetPinboards(boards)
	}
	if topApps, err := a.store.Clips().TopSourceApps(a.ctx, 6); err == nil {
		a.state.SetTopSourceApps(topApps)
	}
	a.syncBoundItems()
}

/**
 * refreshItems 重新加载从首条到当前页末尾的全部条目。
 * 直接沿用带偏移的查询会把当前页再次追加到列表末尾，造成重复卡片。
 */
func (a *amberApp) refreshItems() {
	query := a.state.CurrentSearchQuery()
	query.Limit = query.Offset + domain.DefaultSearchPageSize
	query.Offset = 0
	a.reloadItems(query)
}

/**
 * reloadItems 按给定查询参数检索统一资料库并刷新主面板条目与分页状态。
 * 支持 120 条分页懒加载：当 Offset > 0 时将下一页追加到已有列表末尾，否则替换首屏数据。
 * 激活私密分组时改走内存解密检索；其余范围一律排除密文行。
 * @param query 检索与筛选参数。
 */
func (a *amberApp) reloadItems(query domain.SearchQuery) {
	var (
		res domain.SearchResult
		err error
	)
	if query.PinboardID != nil && a.isEncryptedPinboard(*query.PinboardID) {
		var ok bool
		if res, ok = a.searchPrivateItems(*query.PinboardID, query); !ok {
			return
		}
	} else {
		query.ExcludeEncryptedLocked = true
		if res, err = a.store.Clips().Search(a.ctx, query); err != nil {
			log.Printf("amberclipper: 检索历史记录失败: %v", err)
			a.noteLibraryError(err, false)
			return
		}
	}
	if query.Offset > 0 {
		existing := a.state.Items.Peek()
		merged := make([]domain.ClipItem, 0, len(existing)+len(res.Items))
		merged = append(merged, existing...)
		merged = append(merged, res.Items...)
		a.state.SetItems(merged, res.Total)
		return
	}
	a.state.SetItems(res.Items, res.Total)
}

/**
 * postToUI 将来自后台 goroutine 的状态更新安全投递至 UI 主线程执行，
 * 严格遵守 MyGo 原生 UI 线程安全规范，禁止在后台协程中直接写入 ui.Signal。
 * 资料库迁移期间回调会积压到结束后执行：它们多半会读写数据库，而冻结的连接会让界面线程一直等待。
 * @param fn 需要在 UI 主线程执行的状态写入回调。
 */
func (a *amberApp) postToUI(fn func()) {
	if fn == nil || a.deferWhileMigrating(fn) {
		return
	}
	// 投递与执行之间迁移可能已经开始，执行时再判断一次。
	a.dispatchToUI(func() { a.runOrDefer(fn) })
}

/**
 * dispatchToUI 立即投递到 UI 主线程，迁移期间不积压。只用于不访问资料库的更新，例如迁移进度与主题。
 */
func (a *amberApp) dispatchToUI(fn func()) {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	panel := a.panelCtrl
	ocrWin := a.ocrWin
	a.mu.Unlock()

	if a.opts.UIDispatch != nil {
		a.opts.UIDispatch(fn)
		return
	}
	if panel != nil {
		panel.UpdateUI(fn)
		return
	}
	if ocrWin != nil {
		ocrWin.Update(fn)
		return
	}
	fn()
}

/**
 * goBackground 启动受 bgWG 生命周期托管的后台协程，确保 Close() 可安全等待退出避免竞态。
 * @param fn 后台任务执行函数。
 */
func (a *amberApp) goBackground(fn func()) {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	a.bgWG.Add(1)
	a.mu.Unlock()

	go func() {
		defer a.bgWG.Done()
		fn()
	}()
}

/**
 * togglePanel 切换剪切板主面板显隐状态。
 */
func (a *amberApp) togglePanel() {
	a.mu.Lock()
	panel := a.panelCtrl
	a.mu.Unlock()
	if panel != nil {
		panel.Toggle()
	}
}

/**
 * hidePanelWindow 隐藏剪切板主面板窗口并归还焦点给原前台应用。
 */
func (a *amberApp) hidePanelWindow() {
	a.mu.Lock()
	panel := a.panelCtrl
	a.mu.Unlock()
	if panel != nil {
		panel.Hide()
	}
}

/**
 * showPanelWithToast 呼出主面板并在顶部展示轻量提示横幅。
 * @param msg 需要提示的简体中文消息。
 */
func (a *amberApp) showPanelWithToast(msg string) {
	a.mu.Lock()
	panel := a.panelCtrl
	a.mu.Unlock()
	if panel != nil && !panel.IsVisible() {
		panel.Show()
	}
	a.postToUI(func() {
		a.state.ShowToast(msg)
	})
}

/**
 * openPreferencesWindow 按需打开独立无边框毛玻璃偏好设置窗口，关闭时转为隐藏以便快速复用。
 */
func (a *amberApp) openPreferencesWindow() {
	a.mu.Lock()
	win := a.prefsWin
	a.mu.Unlock()

	show := func(win window.NativeWindow) {
		a.dispatchToUI(func() { a.state.SetPreferencesVisible(true) })
		win.Show()
		win.Focus()
	}
	if win != nil {
		show(win)
		return
	}

	isDark := a.currentTheme().Dark
	prefsWin := a.createFloatingWindow(mygo.WindowOptions{
		Title:         locales.WindowPreferences(),
		Width:         780,
		Height:        540,
		MinWidth:      660,
		MinHeight:     460,
		TitleBarStyle: mygo.TitleBarHiddenInset,
		Transparent:   true,
		Vibrancy:      vibrancyForTheme(isDark),
		StateKey:      "preferences",
		Content:       ui.View(amberui.PreferencesView(a.state)),
	})
	off := prefsWin.OnClose(func(quitting bool) bool {
		if quitting {
			return false
		}
		prefsWin.Hide()
		a.dispatchToUI(func() { a.state.SetPreferencesVisible(false) })
		return true
	})
	a.addCleanup(off)
	a.addCleanup(a.followWindowTitle(prefsWin, locales.WindowPreferences))

	a.mu.Lock()
	a.prefsWin = prefsWin
	a.mu.Unlock()

	show(prefsWin)
}

/**
 * writeTextWithSelfWrite 在写入系统剪贴板文本前后成对登记防回环，避免监听引擎重复采集自身写入内容。
 * @param text 待写入的纯文本。
 * @param plainOnly 是否仅写入纯文本格式。
 * @returns 写入失败时返回错误。
 */
func (a *amberApp) writeTextWithSelfWrite(text string, plainOnly bool) error {
	hash := clip.ComputeContentHash(domain.ContentTypeText, text, "", nil, nil)
	defer a.monitor.BeginSelfWrite()()
	a.monitor.MarkSelfWrite(0, hash)
	if err := a.bridge.WriteText(text, "", plainOnly); err != nil {
		return err
	}
	a.monitor.MarkSelfWrite(a.bridge.PasteboardChangeCount(), hash)
	return nil
}

/**
 * setPendingFallbackNotice 暂存最近一次重复选区回退提示文案，供随后打开的区域截图遮罩展示。
 */
func (a *amberApp) setPendingFallbackNotice(reason string) {
	a.mu.Lock()
	a.pendingFallbackNotice = reason
	a.mu.Unlock()
}

/**
 * takePendingFallbackNotice 读取并清空暂存的重复选区回退提示文案。
 */
func (a *amberApp) takePendingFallbackNotice() string {
	a.mu.Lock()
	notice := a.pendingFallbackNotice
	a.pendingFallbackNotice = ""
	a.mu.Unlock()
	return notice
}

/**
 * addCleanup 注册退出时需要执行的资源清理回调。
 */
func (a *amberApp) addCleanup(fn func()) {
	if fn == nil {
		return
	}
	a.mu.Lock()
	a.cleanups = append(a.cleanups, fn)
	a.mu.Unlock()
}

/** memoryTrimDelay 为最后一次交互到归还空闲内存的等待时间。 */
const memoryTrimDelay = 2 * time.Second

/**
 * startBackgroundServices 启动剪贴板监听、敏感凭证定时销毁与回收站清理，重复调用没有影响。
 */
func (a *amberApp) startBackgroundServices() {
	a.monitor.Start(a.ctx)
	a.expiry.Start(a.ctx)
	a.trashSched.Start(a.ctx)
}

/**
 * waitBackground 等待全部托管协程退出。资料库保持冻结时，等待解冻的任务不会结束，只等待有限时间。
 */
func (a *amberApp) waitBackground() {
	done := make(chan struct{})
	go func() {
		a.bgWG.Wait()
		close(done)
	}()
	// 迁移可能在退出过程中才进入冻结状态，因此边等边看。
	for {
		select {
		case <-done:
			return
		case <-time.After(50 * time.Millisecond):
		}
		if !a.migration.restartRequired.Load() {
			continue
		}
		select {
		case <-done:
		case <-time.After(frozenCloseWait):
			log.Printf("amberclipper: 资料库等待重启切换，跳过未结束的后台任务")
		}
		return
	}
}
