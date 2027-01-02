/**
 * @file app_batch1.go
 * @description 批次 1（P1 截图、画布、看图与多选拼图）全链路应用编排：
 * 1. F-03 滚动长截图叠加窗、局部输入区穿透、自动与无辅助功能降级采集、完成入史与 PNG 导出；
 * 2. 窗口吸附透明阴影异步捕获与回退提示；
 * 3. 画布本地一键敏感打码与本地截图美化偏好实时同步；
 * 4. 独立无边框毛玻璃看图预览窗与组合翻转/旋转持久化；
 * 5. 主面板多选批量删除、合并粘贴、多选图片实时拼图预览与一键拼图合成入史。
 */
package main

import (
	"errors"
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/capture"
	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/privacy"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/internal/window"
	"github.com/nishiki4love/AmberClipper/locales"
	"github.com/nishiki4love/AmberClipper/modules/maccapture"
)

// ---------- 1. F-03 滚动长截图全链路编排 ----------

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

// ---------- 2. 窗口透明阴影捕获、画布敏感打码与本地美化 ----------

/**
 * captureWindowShadowAsync 在窗口吸附确认进入编辑态后，于后台调用 CaptureWindowWithShadow
 * 抓取带原生透明圆角与阴影的独立窗口图像；若系统受限回退为矩形裁切，给出清晰轻量提示。
 */
func (a *amberApp) captureWindowShadowAsync(sess *capture.Session, st *amberui.CaptureOverlayState, windowID uint32) {
	if sess == nil || windowID == 0 {
		return
	}
	reqGen := a.windowShadowSeq.Add(1)
	a.goBackground(func() {
		_, usedShadow, err := a.captureSvc.CaptureWindowWithShadow(a.ctx, sess, windowID)
		if a.ctx.Err() != nil || a.windowShadowSeq.Load() != reqGen {
			return
		}
		a.postToUI(func() {
			if st == nil || a.windowShadowSeq.Load() != reqGen {
				return
			}
			if err != nil {
				st.WindowCaptureMode.Set(domain.WindowCaptureModeRect)
				st.StatusToast.Set(locales.AppShadowFailed())
				return
			}
			if usedShadow {
				st.WindowCaptureMode.Set(domain.WindowCaptureModeWindowShadow)
				st.StatusToast.Set(locales.AppShadowOn())
			} else {
				st.WindowCaptureMode.Set(domain.WindowCaptureModeRect)
				st.StatusToast.Set(locales.AppShadowLimited())
			}
			st.SyncFromSession()
		})
	})
}

/**
 * ensureWindowShadowReady 在执行最终图像合成前兜底确保窗口透明阴影底图已就绪。
 * 若用户确认选区后立即执行复制/保存/贴图/OCR 且后台阴影捕获尚未完成，则同步完成抓帧。
 */
func (a *amberApp) ensureWindowShadowReady(sess *capture.Session) {
	if sess == nil || sess.WindowMode() != domain.WindowCaptureModeWindowShadow || sess.HasWindowShadowCapture() {
		return
	}
	hovered, ok := sess.HoveredWindow()
	if !ok || hovered.WindowID == 0 {
		return
	}
	_, usedShadow, err := a.captureSvc.CaptureWindowWithShadow(a.ctx, sess, hovered.WindowID)
	if err != nil || !usedShadow {
		a.postToUI(func() {
			a.state.ShowToast(locales.AppShadowCaptureLimited())
		})
	}
}

/**
 * runAutoRedactAsync 在后台执行画布本地一键敏感打码（离线 OCR 坐标框 + 敏感正则规则），
 * 完成后切回 UI 主线程刷新矢量马赛克对象、撤销栈状态与提示文案。
 */
func (a *amberApp) runAutoRedactAsync(sess *capture.Session, st *amberui.CaptureOverlayState) {
	if sess == nil || st == nil {
		return
	}
	reqGen := a.autoRedactSeq.Add(1)
	a.goBackground(func() {
		res, err := capture.AutoRedactSession(
			a.ctx,
			a.ocrSvc,
			sess,
			privacy.DefaultRedactionOptions(),
			capture.MosaicPixelate,
		)
		if a.ctx.Err() != nil || a.autoRedactSeq.Load() != reqGen {
			return
		}
		a.postToUI(func() {
			if a.autoRedactSeq.Load() != reqGen {
				return
			}
			if err != nil {
				logFailure(err, 0)
				st.SetAutoRedactDone(0, errorReason(err))
				return
			}
			st.SetAutoRedactDone(len(res.Annotations), "")
		})
	})
}

/**
 * handleOverlayBeautifyChange 实时将画布本地美化配置同步至当前截图会话并持久化到偏好设置。
 */
func (a *amberApp) handleOverlayBeautifyChange(sess *capture.Session, cfg domain.BeautifySettings) {
	normalized := cfg.Normalize()
	if sess != nil {
		sess.SetBeautifySettings(normalized)
	}
	if _, err := a.settingsSvc.SetBeautifySettings(a.ctx, normalized); err == nil {
		updated := a.settingsSvc.Current()
		a.postToUI(func() {
			a.state.SyncFromSettings(updated)
		})
	}
}

// ---------- 3. 独立无边框毛玻璃看图预览窗（F-05） ----------

/**
 * openImageViewer 打开或复用独立无边框毛玻璃看图预览窗，自动载入当前历史图片序列并定位至目标索引。
 * @param items 可供左右切换浏览的历史图片切片。
 * @param initialIndex 当前选中图片索引。
 */
func (a *amberApp) openImageViewer(items []domain.ClipItem, initialIndex int) {
	filtered := filterImageItems(items)
	if len(filtered) == 0 {
		filtered = filterImageItems(a.state.Items.Peek())
	}
	if len(filtered) == 0 {
		a.state.ShowToast(locales.AppNoImagesToPreview())
		return
	}
	if initialIndex < 0 {
		initialIndex = 0
	}
	if initialIndex >= len(filtered) {
		initialIndex = len(filtered) - 1
	}

	win, st := a.ensureImageViewerWindow(filtered, initialIndex)
	st.SetItems(filtered, initialIndex)
	if win != nil {
		win.Show()
		win.Focus()
	}
}

/**
 * ensureImageViewerWindow 按需懒创建并复用独立看图预览窗（关闭时隐藏以实现极速二次打开）。
 */
func (a *amberApp) ensureImageViewerWindow(items []domain.ClipItem, initialIndex int) (window.NativeWindow, *amberui.ImageViewerState) {
	a.mu.Lock()
	if a.viewerWin != nil && a.viewerState != nil {
		win, st := a.viewerWin, a.viewerState
		a.mu.Unlock()
		return win, st
	}
	a.mu.Unlock()

	viewerState := amberui.NewImageViewerState(items, initialIndex, a.secondaryTheme, guardedActions(a, amberui.ImageViewerActions{
		OnAnnotate: func(item domain.ClipItem) {
			a.triggerAnnotateClipItem(item)
		},
		OnPin: func(item domain.ClipItem) {
			a.triggerPinClipItem(item)
		},
		OnOCR: func(item domain.ClipItem) {
			a.triggerOCRClipItem(item)
		},
		OnSaveTransform: func(item domain.ClipItem, tr amberui.ImageTransformState, overwrite bool) {
			a.saveImageViewerTransform(item, tr, overwrite)
		},
		OnClose: func() {
			a.hideImageViewerWindow()
		},
		OnLoadEncryptedMedia: a.loadEncryptedMedia,
	}))

	opts := window.NewImageViewerOptions(
		locales.AppWindowImageViewer(),
		vibrancyForTheme(a.currentTheme().Dark),
		ui.View(amberui.ImageViewerView(viewerState)),
	)
	win := a.createFloatingWindow(opts)
	cleanups := []func(){a.followWindowTitle(win, locales.AppWindowImageViewer)}
	if off := win.OnClose(func(quitting bool) bool {
		if quitting {
			return false
		}
		win.Hide()
		return true
	}); off != nil {
		cleanups = append(cleanups, off)
	}

	a.mu.Lock()
	if a.viewerWin != nil && a.viewerState != nil {
		existingWin, existingState := a.viewerWin, a.viewerState
		a.mu.Unlock()
		for _, off := range cleanups {
			if off != nil {
				off()
			}
		}
		win.Destroy()
		return existingWin, existingState
	}
	a.viewerWin = win
	a.viewerState = viewerState
	a.viewerWinCleanups = cleanups
	a.mu.Unlock()
	return win, viewerState
}

/**
 * hideImageViewerWindow 隐藏独立看图预览窗以便后续快速复用。
 */
func (a *amberApp) hideImageViewerWindow() {
	a.mu.Lock()
	win := a.viewerWin
	a.mu.Unlock()
	if win != nil {
		win.Hide()
	}
}

/**
 * saveImageViewerTransform 将独立看图窗中累积的水平/垂直翻转与 90° 旋转组合变换无损落盘，
 * 支持覆盖原历史卡片或另存为新记录，并同步刷新主面板与看图窗列表。
 */
func (a *amberApp) saveImageViewerTransform(item domain.ClipItem, tr amberui.ImageTransformState, overwrite bool) {
	if tr.IsIdentity() {
		return
	}
	a.goBackground(func() {
		if a.isPrivateItem(item) {
			a.postToUI(func() {
				a.state.ShowToast(locales.AppPrivateItemBlocked())
			})
			return
		}
		imgPath := strings.TrimSpace(item.MediaOriginalPath)
		if imgPath == "" {
			imgPath = strings.TrimSpace(item.MediaThumbPath)
		}
		if imgPath == "" {
			a.postToUI(func() {
				a.state.ShowToast(locales.AppTransformNoFile())
			})
			return
		}
		raw, err := os.ReadFile(imgPath)
		if err != nil {
			a.postToUI(func() {
				a.state.ShowToast(failureText(locales.AppReadImageFileFailed, err))
			})
			return
		}
		src, err := decodeImageToNRGBA(raw)
		if err != nil {
			a.postToUI(func() {
				a.state.ShowToast(failureText(locales.AppDecodeImageFailed, err))
			})
			return
		}
		transformed := applyCombinedViewerTransform(src, tr)
		// 与移入私密分组互斥，核对与写入之间不会再被加密插队。
		a.batch3.moveMu.Lock()
		saved, overwrite, conflict, err := a.commitImageEdit(item, transformed, overwrite)
		a.batch3.moveMu.Unlock()
		if err != nil {
			a.postToUI(func() {
				a.state.ShowToast(failureText(locales.AppSaveTransformFailed, err))
			})
			return
		}

		if overwrite {
			amberui.EvictThumbnails(item.MediaOriginalPath, item.MediaThumbPath)
		}
		a.postToUI(func() {
			a.reloadAllData()
			a.mu.Lock()
			vs := a.viewerState
			a.mu.Unlock()
			if vs != nil {
				latestImages := filterImageItems(a.state.Items.Peek())
				targetIdx := findClipItemIndex(latestImages, saved.ID)
				if targetIdx < 0 {
					latestImages = []domain.ClipItem{saved}
					targetIdx = 0
				}
				vs.SetItems(latestImages, targetIdx)
				vs.SetSourceImage(transformed)
				if conflict != "" {
					vs.ToastMessage.Set(conflict)
				} else if overwrite {
					vs.ToastMessage.Set(locales.AppTransformReplaced())
				} else {
					vs.ToastMessage.Set(locales.AppTransformSavedAsNew())
				}
			}
			if conflict != "" {
				a.state.ShowToast(conflict)
			} else if overwrite {
				a.state.ShowToast(locales.AppTransformReplacedItem())
			} else {
				a.state.ShowToast(locales.AppTransformSavedAsNewItem())
			}
		})
	})
}

/**
 * applyCombinedViewerTransform 按与 ImageViewer 预览一致的顺序（先水平/垂直翻转，再顺时针旋转 90°/180°/270°）
 * 调用 capture 无损像素重排函数执行组合变换。
 */
func applyCombinedViewerTransform(src *image.NRGBA, tr amberui.ImageTransformState) *image.NRGBA {
	cur := capture.ImageToNRGBA(src)
	if cur == nil || tr.IsIdentity() {
		return cur
	}
	if tr.FlipH {
		cur = capture.FlipHorizontal(cur)
	}
	if tr.FlipV {
		cur = capture.FlipVertical(cur)
	}
	rot := ((tr.RotationDeg % 360) + 360) % 360
	switch rot {
	case 90:
		cur = capture.Rotate90CW(cur)
	case 180:
		cur = capture.Rotate90CW(capture.Rotate90CW(cur))
	case 270:
		cur = capture.Rotate90CCW(cur)
	}
	return cur
}

// ---------- 4. 主面板多选批量动作与多选图片一键拼图 ----------

/**
 * handleBatchDelete 将主面板多选中的全部记录批量软删除移入 24 小时本地回收站。
 */
func (a *amberApp) handleBatchDelete(items []domain.ClipItem) {
	if len(items) == 0 {
		return
	}
	ids := make([]int64, 0, len(items))
	for _, it := range items {
		if it.ID > 0 {
			ids = append(ids, it.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	if err := a.store.Clips().SoftDelete(a.ctx, ids, a.clock()); err != nil {
		a.state.ShowToast(failureText(locales.AppBatchDeleteFailed, err))
		return
	}
	a.state.CloseQuickLook()
	a.reloadAllData()
	a.state.ShowToast(locales.AppBatchDeleted(len(ids)))
}

/**
 * handleMergePaste 将多选条目中的文本按换行合并后按当前粘贴策略直接粘贴或降级复制。
 */
func (a *amberApp) handleMergePaste(items []domain.ClipItem) {
	if len(items) == 0 {
		return
	}
	parts := make([]string, 0, len(items))
	for _, it := range items {
		// 已锁定分组的旧副本不再输出。
		if it.IsEncrypted && (it.PinboardID == nil || !a.vaultSvc.IsUnlocked(*it.PinboardID)) {
			continue
		}
		text := strings.TrimSpace(it.ContentText)
		if text == "" {
			text = strings.TrimSpace(it.OCRText)
		}
		if text != "" {
			parts = append(parts, text)
		}
	}
	if len(parts) == 0 {
		a.state.ShowToast(locales.AppNothingToMerge())
		return
	}
	merged := strings.Join(parts, "\n")
	synthetic := domain.ClipItem{
		ContentType: domain.ContentTypeText,
		Title:       firstLineSummary(merged, "合并文本"),
		ContentText: merged,
		ContentHash: clip.ComputeContentHash(domain.ContentTypeText, merged, "", nil, nil),
	}
	res, err := a.paster.PasteItem(a.ctx, synthetic, clip.PasteOptions{
		ForcePlainText: true,
		BeforePaste:    a.hidePanelWindow,
	})
	if err != nil {
		a.state.ShowToast(failureText(locales.AppMergePasteFailed, err))
		return
	}
	a.state.ShowToast(locales.AppMerged(len(parts), res.Message))
	if res.DegradedToCopyOnly {
		a.state.ShowPermissionGuide(amberui.PermissionGuideAccessibility)
	}
}

/**
 * buildCollagePreview 读取多选图片并调用 capture.BuildCollageImage 生成实时拼图缩略预览位图。
 * 该回调已在拼图浮层 ui.Effect 派生的后台协程中执行，不阻塞 UI 主线程。
 */
func (a *amberApp) buildCollagePreview(items []domain.ClipItem, cfg domain.CollageSettings) (*ui.Bitmap, error) {
	if a.isPrivateItem(items...) {
		return nil, domain.ErrEncryptedItemImmutable
	}
	imgs := make([]*image.NRGBA, 0, len(items))
	for _, it := range items {
		p := strings.TrimSpace(it.MediaOriginalPath)
		if p == "" {
			p = strings.TrimSpace(it.MediaThumbPath)
		}
		if p == "" {
			continue
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		decoded, err := decodeImageToNRGBA(raw)
		if err != nil {
			continue
		}
		imgs = append(imgs, decoded)
	}
	if len(imgs) < capture.MinCollageImages {
		return nil, fmt.Errorf("%w: collage preview requires at least 2 images", domain.ErrInvalidArgument)
	}
	stitched, err := capture.BuildCollageImage(imgs, domain.CollageRequest{
		Settings: cfg.Normalize(),
	})
	if err != nil {
		return nil, err
	}
	pngBytes, err := capture.EncodeImage(stitched, domain.ImageFormatPNG)
	if err != nil {
		return nil, err
	}
	return ui.DecodeBitmapScaled(pngBytes, 420)
}

/**
 * handleStitchCollage 在后台执行多选图片一键拼图合成、持久化拼图偏好并自动入库与写入剪贴板；
 * 当 openEditor 为 true 时，合成完成后自动在二次标注浮窗中打开合成图。
 */
func (a *amberApp) handleStitchCollage(items []domain.ClipItem, req domain.CollageRequest, openEditor bool) {
	imgItems := filterImageItems(items)
	if len(imgItems) < capture.MinCollageImages {
		a.state.ShowToast(locales.AppCollageNeedsTwo())
		return
	}
	if a.blockPrivateItems(imgItems...) {
		return
	}

	req.Settings = req.Settings.Normalize()
	a.goBackground(func() {
		_, _ = a.settingsSvc.SetCollageSettings(a.ctx, req.Settings)
		res, savedItem, err := a.captureSvc.StitchCollage(a.ctx, imgItems, req)
		if err != nil {
			a.postToUI(func() {
				a.state.ShowToast(failureText(locales.AppCollageFailed, err))
			})
			return
		}

		a.postToUI(func() {
			a.state.CloseCollageModal()
			a.state.ClearMultiSelect()
			a.reloadAllData()
			if openEditor && savedItem != nil && len(res.ImagePNG) > 0 {
				if editErr := a.openImageEditor(*savedItem, res.ImagePNG, ""); editErr != nil {
					a.state.ShowToast(failureText(locales.AppCollageEditorFailed, editErr))
					return
				}
				a.state.ShowToast(locales.AppCollageEditing(res.SourceCount))
				return
			}
			a.state.ShowToast(locales.AppCollageCopied(res.SourceCount, pixelSize(res.Width, res.Height)))
		})
	})
}

/**
 * filterImageItems 从条目切片中筛选全部 ContentTypeImage 条目并保留原顺序。
 */
func filterImageItems(items []domain.ClipItem) []domain.ClipItem {
	out := make([]domain.ClipItem, 0, len(items))
	for _, it := range items {
		if it.ContentType == domain.ContentTypeImage {
			out = append(out, it)
		}
	}
	return out
}

/**
 * findClipItemIndex 按主键 ID 在条目切片中查找索引，未找到时返回 -1。
 */
func findClipItemIndex(items []domain.ClipItem, id int64) int {
	for i, it := range items {
		if it.ID == id {
			return i
		}
	}
	return -1
}
