/**
 * @file internal/app/scroll_capture.go
 * @description 滚动长截图叠加窗、自动与降级采集、拼接完成入史与 PNG 导出编排。
 */
package app

import (
	"errors"
	"math"
	"path/filepath"

	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/capture"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/locales"
	"github.com/nishiki4love/AmberClipper/modules/maccapture"
)

/**
 * triggerScrollCapture 响应滚动长截图入口（⌥C 快捷键、胶囊条按钮、托盘菜单）：
 * 静默校验屏幕录制权限后在光标所在显示器打开无边框透明滚动长截图叠加窗；
 * 待开始态保持全窗响应以便用户拖拽框选滚动区域，点击「开始滚动」后才应用局部穿透输入区。
 */
func (a *amberApp) triggerScrollCapture() {
	if !a.capturer.CheckScreenRecordingPermission() {
		a.handleScreenRecordingDenied()
		return
	}

	a.cancelDelayedCapture()
	a.closeCaptureOverlay()
	a.closeScrollCapture()

	if a.settingsSvc.Current().HidePanelOnCapture {
		a.hidePanelWindow()
	}

	targetDisplay, err := a.resolveCursorDisplay()
	if err != nil {
		a.showPanelWithToast(failureText(locales.AppNoDisplay, err))
		return
	}

	dispRect := capture.ScreenRectToDomainRect(targetDisplay.LogicalBounds)
	a.openScrollCaptureWithSelection(targetDisplay, defaultScrollCaptureRegion(dispRect))
}

/**
 * switchCaptureOverlayToScroll 响应区域截图工具栏「长截图」转入动作：
 * 提取当前截图会话所在的显示器与已框选区域，关闭全屏冻结遮罩并以同一选区直接打开滚动长截图叠加窗。
 * @param sess 当前活跃的区域截图会话。
 */
func (a *amberApp) switchCaptureOverlayToScroll(sess *capture.Session) {
	if sess == nil {
		a.triggerScrollCapture()
		return
	}
	targetDisplay := sess.Display()
	dispRect := capture.ScreenRectToDomainRect(targetDisplay.LogicalBounds)
	sel, hasSel := sess.Selection()
	if !hasSel || sel.Width <= 0 || sel.Height <= 0 {
		sel = defaultScrollCaptureRegion(dispRect)
	} else {
		sel = capture.ClampRectToBounds(sel, dispRect)
	}

	a.closeCaptureOverlay()
	a.closeScrollCapture()
	a.openScrollCaptureWithSelection(targetDisplay, sel)
}

/**
 * openScrollCaptureWithSelection 使用指定显示器与初始选区打开无边框透明滚动长截图叠加窗。
 * 待开始（Idle）态保持全窗可交互以支持拖拽框选或调整区域，点击「开始滚动」进入采集态后再穿透选区。
 * @param targetDisplay 目标显示器信息。
 * @param sel 初始滚动选区（全局逻辑坐标）。
 */
func (a *amberApp) openScrollCaptureWithSelection(targetDisplay maccapture.DisplayInfo, sel domain.Rect) {
	dispRect := capture.ScreenRectToDomainRect(targetDisplay.LogicalBounds)
	sel = capture.ClampRectToBounds(sel, dispRect)

	var scrollUIState *amberui.ScrollCaptureUIState
	scrollUIState = amberui.NewScrollCaptureUIState(dispRect, sel, a.secondaryTheme, amberui.ScrollCaptureActions{
		OnStart: func() {
			a.startActiveScrollCaptureSession()
		},
		OnSelectionChange: func(nextSel domain.Rect) {
			a.mu.Lock()
			a.scrollSelection = nextSel
			a.mu.Unlock()
		},
		OnHUDLayout: a.scrollOverlayCtrl.ApplyCaptureInputRegion,
		OnPause: func() {
			if sess := a.activeScrollSession(); sess != nil {
				sess.Pause()
				scrollUIState.State.Set(sess.State())
			}
		},
		OnResume: func() {
			if sess := a.activeScrollSession(); sess != nil {
				sess.Resume()
				scrollUIState.State.Set(sess.State())
			}
		},
		OnFinishCopy: func() {
			a.finishScrollCaptureAndCopy()
		},
		OnSavePNG: func() {
			a.saveScrollCaptureAsPNG()
		},
		OnCancel: func() {
			a.closeScrollCapture()
		},
	})

	a.mu.Lock()
	a.scrollDisplay = targetDisplay
	a.scrollSelection = sel
	a.scrollUIState = scrollUIState
	a.scrollSession = nil
	a.mu.Unlock()

	if err := a.scrollOverlayCtrl.OpenForDisplay(targetDisplay, ui.View(amberui.ScrollCaptureView(scrollUIState))); err != nil {
		a.cleanupScrollCaptureState()
		a.showPanelWithToast(failureText(locales.AppOpenScrollOverlayFailed, err))
		return
	}
}

/**
 * startActiveScrollCaptureSession 在用户点击「开始滚动」时创建 capture.ScrollSession，
 * 应用局部输入区穿透并启动自动滚屏（缺少辅助功能权限时平滑降级为手动缓慢滚动拼接）。
 */
func (a *amberApp) startActiveScrollCaptureSession() {
	a.mu.Lock()
	existing := a.scrollSession
	disp := a.scrollDisplay
	sel := a.scrollSelection
	uiState := a.scrollUIState
	a.mu.Unlock()

	if existing != nil || uiState == nil {
		return
	}

	// 确认选区范围并实时应用局部穿透输入区。
	curSel := uiState.Selection.Peek()
	if curSel.Width > 0 && curSel.Height > 0 {
		sel = curSel
	}
	a.scrollOverlayCtrl.ApplyCaptureInputRegion(uiState.HUDLayout())

	sess, err := a.captureSvc.NewScrollSession(domain.ScrollCaptureOptions{
		DisplayID:  disp.DisplayID,
		Region:     sel,
		MaxHeight:  capture.DefaultScrollMaxHeightPx,
		AutoScroll: true,
		Callbacks: domain.ScrollCaptureCallbacks{
			OnProgress: func(progress domain.ScrollCaptureProgress) {
				a.postToScrollUI(func() {
					a.mu.Lock()
					activeUI := a.scrollUIState
					a.mu.Unlock()
					if activeUI != nil {
						activeUI.ApplyProgress(progress)
					}
				})
			},
			OnError: func(cbErr error) {
				if cbErr == nil {
					return
				}
				a.postToScrollUI(func() {
					a.mu.Lock()
					activeUI := a.scrollUIState
					a.mu.Unlock()
					if activeUI != nil {
						a.showText(activeUI.WarningMessage, func() string { return locales.AppScrollInterrupted(errorReason(cbErr)) })
					}
				})
			},
		},
	})
	if err != nil {
		a.closeScrollCapture()
		a.showPanelWithToast(failureText(locales.AppStartScrollFailed, err))
		return
	}

	a.mu.Lock()
	a.scrollSession = sess
	a.scrollSelection = sel
	a.mu.Unlock()

	if err := sess.StartAuto(a.ctx); err != nil {
		a.closeScrollCapture()
		if errors.Is(err, maccapture.ErrPermissionDenied) {
			return
		}
		a.showPanelWithToast(failureText(locales.AppStartScrollGrabFailed, err))
		return
	}

	// 启动后立即同步初始状态（含手动降级提示）至 UI 主线程。
	isManual := sess.ManualMode()
	curState := sess.State()
	a.postToScrollUI(func() {
		a.mu.Lock()
		activeUI := a.scrollUIState
		a.mu.Unlock()
		if activeUI != nil {
			activeUI.State.Set(curState)
			activeUI.ManualMode.Set(isManual)
		}
	})
}

/**
 * finishScrollCaptureAndCopy 结束当前滚动长截图并写入系统剪贴板与统一本地资料库，
 * 随后关闭叠加窗并刷新主面板列表。
 */
func (a *amberApp) finishScrollCaptureAndCopy() {
	sess := a.detachScrollSession()
	if a.scrollOverlayCtrl != nil {
		a.scrollOverlayCtrl.Close()
	}
	if sess == nil {
		return
	}

	res, err := sess.FinishAndCommit(a.ctx)
	if err != nil {
		a.showPanelWithToast(failureText(locales.AppFinishScrollFailed, err))
		return
	}

	a.postToUI(func() {
		a.reloadAllData()
		if res.SavedPath != "" {
			a.state.ShowToast(locales.AppScrollDoneSaved(pixelSize(res.Width, res.Height), filepath.Base(res.SavedPath)))
		} else {
			a.state.ShowToast(locales.AppScrollDone(pixelSize(res.Width, res.Height)))
		}
	})
}

/**
 * saveScrollCaptureAsPNG 结束滚动采集并关闭叠加窗，按保存设置或系统保存对话框导出长图 PNG。
 */
func (a *amberApp) saveScrollCaptureAsPNG() {
	sess := a.detachScrollSession()
	if a.scrollOverlayCtrl != nil {
		a.scrollOverlayCtrl.Close()
	}
	if sess == nil {
		return
	}

	runSave := func() {
		savedPath, err := sess.SavePNG(a.ctx, "")
		if err != nil {
			if errors.Is(err, capture.ErrSaveCanceled) {
				a.postToUI(func() {
					a.state.ShowToast(locales.AppSaveScrollCanceled())
				})
				return
			}
			a.postToUI(func() {
				a.state.ShowToast(failureText(locales.AppSaveScrollFailed, err))
			})
			return
		}
		a.postToUI(func() {
			a.state.ShowToast(locales.AppScrollSaved(filepath.Base(savedPath)))
		})
	}

	if a.opts.SaveDialog != nil {
		runSave()
		return
	}
	a.goBackground(runSave)
}

/**
 * closeScrollCapture 取消进行中的滚动长截图并关闭透明叠加窗。
 */
func (a *amberApp) closeScrollCapture() {
	sess := a.detachScrollSession()
	if sess != nil {
		sess.Cancel()
	}
	if a.scrollOverlayCtrl != nil {
		a.scrollOverlayCtrl.Close()
	}
}

/**
 * cleanupScrollCaptureState 在叠加窗关闭回调中安全取消残留滚动会话并释放引用。
 */
func (a *amberApp) cleanupScrollCaptureState() {
	sess := a.detachScrollSession()
	if sess != nil {
		sess.Cancel()
	}
}

/**
 * activeScrollSession 线程安全地返回当前活跃的滚动长截图会话。
 */
func (a *amberApp) activeScrollSession() *capture.ScrollSession {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.scrollSession
}

/**
 * detachScrollSession 原子取出并清空当前滚动长截图会话与 UI 状态句柄。
 */
func (a *amberApp) detachScrollSession() *capture.ScrollSession {
	a.mu.Lock()
	sess := a.scrollSession
	a.scrollSession = nil
	a.scrollUIState = nil
	a.mu.Unlock()
	return sess
}

/**
 * postToScrollUI 将滚动长截图后台进度回调安全投递至 UI 主线程执行。
 */
func (a *amberApp) postToScrollUI(fn func()) {
	if fn == nil {
		return
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	a.mu.Unlock()

	if a.opts.UIDispatch != nil {
		a.opts.UIDispatch(fn)
		return
	}
	if a.scrollOverlayCtrl != nil && a.scrollOverlayCtrl.IsOpen() {
		a.scrollOverlayCtrl.UpdateUI(fn)
		return
	}
	a.postToUI(fn)
}

/**
 * defaultScrollCaptureRegion 在目标显示器工作区内计算居中的默认滚动长截图框选区域。
 */
func defaultScrollCaptureRegion(displayRect domain.Rect) domain.Rect {
	w := math.Round(displayRect.Width * 0.58)
	h := math.Round(displayRect.Height * 0.68)
	if w < 360 {
		w = math.Min(displayRect.Width, 360)
	}
	if h < 320 {
		h = math.Min(displayRect.Height, 320)
	}
	if displayRect.Width > 240 && w > displayRect.Width-220 {
		w = displayRect.Width - 220
	}
	if displayRect.Height > 120 && h > displayRect.Height-110 {
		h = displayRect.Height - 110
	}
	x := displayRect.X + math.Round((displayRect.Width-w)/2)
	y := displayRect.Y + math.Round((displayRect.Height-h)/2)
	return capture.ClampRectToBounds(domain.Rect{X: x, Y: y, Width: w, Height: h}, displayRect)
}
