/**
 * @file internal/app/capture.go
 * @description 区域截图、延时倒计时截图、重复上次选区、窗口吸附与自动打码流程编排。
 */
package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/capture"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/privacy"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/locales"
	"github.com/nishiki4love/AmberClipper/modules/maccapture"
)

/**
 * handleScreenRecordingDenied 在静默检测到未授予屏幕录制权限时拦截截图操作，
 * 弹出按需权限引导浮层而不创建空黑捕获窗。
 */
func (a *amberApp) handleScreenRecordingDenied() {
	a.mu.Lock()
	panel := a.panelCtrl
	a.mu.Unlock()
	if panel != nil && !panel.IsVisible() {
		panel.Show()
	}
	a.postToUI(func() {
		a.state.ShowPermissionGuide(amberui.PermissionGuideScreenRecording)
		a.state.ShowToast(locales.AppNeedScreenRecording())
	})
}

/**
 * startRegionCapture 启动多屏区域截图或截图直出离线 OCR（req.AutoRunOCR=true）流程：
 * 静默校验权限后立即在光标所在屏幕弹出无边框全屏遮罩，同时后台抓取冻结帧，到达后定格画面。
 * @param req 屏幕捕获请求参数。
 */
func (a *amberApp) startRegionCapture(req domain.CaptureRequest) {
	if req.Mode == "" {
		req.Mode = domain.CaptureModeRegion
	}
	a.cancelDelayedCapture()

	sess, freeze, err := a.captureSvc.BeginSession(a.ctx, req)
	if err != nil {
		if errors.Is(err, maccapture.ErrPermissionDenied) {
			return
		}
		a.showPanelWithToast(failureText(locales.AppStartCaptureFailed, err))
		return
	}

	notice := ""
	if req.AutoRunOCR {
		notice = locales.AppOCRAfterSelect()
	}
	if err := a.openCaptureOverlayForSession(sess, req, notice); err != nil {
		sess.Close()
		a.showPanelWithToast(failureText(locales.AppOpenOverlayFailed, err))
		return
	}
	// 窗口送出后才抓帧：两者都依赖系统窗口服务，同时进行会互相拖慢，遮罩可能超出 150 ms。
	// 抓帧会排除本应用的窗口，遮罩不会出现在截图里。
	go func() {
		err := freeze()
		a.postToUI(func() { a.finishFreeze(sess, err) })
	}()
}

/**
 * finishFreeze 在 UI 线程接收抓帧结果：成功则定格画面并接管键盘，失败则收起遮罩并说明原因。
 * 用户已取消或已开启新一轮截图时忽略迟到的结果。
 */
func (a *amberApp) finishFreeze(sess *capture.Session, err error) {
	a.mu.Lock()
	st := a.activeOverlayState
	a.mu.Unlock()
	if st == nil || st.Session != sess {
		return
	}
	if err != nil {
		a.closeCaptureOverlay()
		if errors.Is(err, maccapture.ErrPermissionDenied) {
			a.handleScreenRecordingDenied()
			return
		}
		a.showPanelWithToast(failureText(locales.AppStartCaptureFailed, err))
		return
	}
	a.captureOverlayCtrl.Focus()
	st.FrameArrived()
}

/**
 * openCaptureOverlayForSession 将已冻结的 capture.Session 绑定为无边框全屏截图遮罩视图并展示。
 * 完整打通 9 工具标注、按 Q/吸管 9 取色直出色值卡片、↵/⌘C 复制入史、S 本地保存、R 桌面贴图、OCR 提字与 Esc 取消。
 * @param sess 已准备就绪的交互式截图会话。
 * @param req 本次捕获请求参数。
 * @param initialNotice 可选初始轻量状态提示（例如重复选区回退原因或直出 OCR 提示）。
 * @returns 打开遮罩窗时可能发生的错误。
 */
func (a *amberApp) openCaptureOverlayForSession(sess *capture.Session, req domain.CaptureRequest, initialNotice string) error {
	if sess == nil {
		return fmt.Errorf("%w: capture session is nil", domain.ErrInvalidArgument)
	}

	// 根据持久化设置初始化默认窗口透明阴影捕获模式与本地截图美化偏好。
	initWindowMode := domain.WindowCaptureModeRect
	if a.settingsSvc.DefaultWindowShadowCapture() {
		initWindowMode = domain.WindowCaptureModeWindowShadow
	}
	sess.SetWindowMode(initWindowMode)
	initBeautify := a.settingsSvc.BeautifySettings()
	sess.SetBeautifySettings(initBeautify)

	var overlayState *amberui.CaptureOverlayState

	handleCopy := func(s *capture.Session) {
		a.commitOverlayCopy(s)
	}
	handleOCR := func(s *capture.Session) {
		a.commitOverlayOCR(s)
	}

	actions := amberui.CaptureOverlayActions{
		OnCopy: handleCopy,
		OnSave: func(s *capture.Session) {
			a.commitOverlaySave(s)
		},
		OnPin: func(s *capture.Session) {
			a.commitOverlayPin(s)
		},
		OnOCR: handleOCR,
		OnPickColor: func(_ *capture.Session, sample capture.MagnifierSample, exitAfter bool) {
			a.commitOverlayPickColor(sample, exitAfter)
		},
		OnCancel: func(_ *capture.Session) {
			a.closeCaptureOverlay()
		},
		OnAutoRedact: func(s *capture.Session) {
			a.runAutoRedactAsync(s, overlayState)
		},
		OnToggleWindowShadow: func(s *capture.Session, mode domain.WindowCaptureMode) {
			if s == nil {
				return
			}
			if s.WindowMode() != mode {
				if next, toggled := s.ToggleWindowShadowMode(); toggled {
					if overlayState != nil {
						overlayState.WindowCaptureMode.Set(next)
					}
					return
				}
				s.SetWindowMode(mode)
			}
		},
		OnBeautifyChange: func(cfg domain.BeautifySettings) {
			a.handleOverlayBeautifyChange(sess, cfg)
		},
		OnSwitchToScrollCapture: func(s *capture.Session) {
			a.switchCaptureOverlayToScroll(s)
		},
	}
	// 截图并直接离线 OCR（⌘⇧T）模式下，按 Enter/⌘C 也直接触发离线识别。
	if req.AutoRunOCR {
		actions.OnCopy = handleOCR
	}

	overlayState = amberui.NewCaptureOverlayState(sess, a.secondaryTheme, amberui.CaptureModeRegionOverlay, actions)
	overlayState.WindowCaptureMode.Set(initWindowMode)
	overlayState.SetBeautifySettings(initBeautify)
	overlayState.CanvasKeys = a.settingsSvc.Current().CanvasShortcuts
	if strings.TrimSpace(initialNotice) != "" {
		overlayState.StatusToast.Set(initialNotice)
	}

	content := a.buildCaptureOverlayContent(overlayState, req.AutoRunOCR)
	open := a.captureOverlayCtrl.OpenForDisplay
	if sess.AwaitingFrame() {
		open = a.captureOverlayCtrl.OpenInactiveForDisplay
	}
	if err := open(sess.Display(), content); err != nil {
		return err
	}

	a.mu.Lock()
	a.activeOverlayState = overlayState
	a.mu.Unlock()
	return nil
}

/**
 * commitOverlayCopy 合成当前截图选区与矢量标注，写入系统剪贴板（含防回环）、统一资料库及可选自动落盘。
 * @param sess 当前活跃截图会话。
 */
func (a *amberApp) commitOverlayCopy(sess *capture.Session) {
	if sess == nil {
		a.closeCaptureOverlay()
		return
	}
	sel, hasSel := sess.Selection()
	if !hasSel {
		return
	}
	a.ensureWindowShadowReady(sess)
	img, err := sess.CompositeSelection(a.textRasterizer)
	if err != nil {
		a.showPanelWithToast(failureText(locales.AppComposeCaptureFailed, err))
		a.closeCaptureOverlay()
		return
	}
	displayID := sess.Display().DisplayID
	a.closeCaptureOverlay()

	res, err := a.captureSvc.CommitToClipboard(a.ctx, img, sel, displayID, capture.CommitSaveOptions{})
	if err != nil {
		a.showPanelWithToast(failureText(locales.AppCopyCaptureFailed, err))
		return
	}

	a.postToUI(func() {
		a.reloadAllData()
		if res.SavedPath != "" {
			a.state.ShowToast(locales.AppCaptureCopiedSaved(filepath.Base(res.SavedPath)))
		} else {
			a.state.ShowToast(locales.AppCaptureCopied())
		}
	})
}

/**
 * commitOverlaySave 合成当前截图选区与矢量标注并按保存偏好写入固定目录或唤起系统保存对话框。
 * 为避免屏幕保护层级遮罩挡住原生保存弹窗，先完成合成并关闭遮罩再执行落盘流程。
 * @param sess 当前活跃截图会话。
 */
func (a *amberApp) commitOverlaySave(sess *capture.Session) {
	if sess == nil {
		a.closeCaptureOverlay()
		return
	}
	if _, hasSel := sess.Selection(); !hasSel {
		return
	}
	a.ensureWindowShadowReady(sess)
	img, err := sess.CompositeSelection(a.textRasterizer)
	if err != nil {
		a.showPanelWithToast(failureText(locales.AppComposeCaptureFailed, err))
		a.closeCaptureOverlay()
		return
	}
	format := a.settingsSvc.Current().ScreenshotFormat
	a.closeCaptureOverlay()

	runSave := func() {
		savedPath, saveErr := a.captureSvc.SaveToFile(a.ctx, img, format, "")
		if saveErr != nil {
			if errors.Is(saveErr, capture.ErrSaveCanceled) {
				a.postToUI(func() {
					a.state.ShowToast(locales.AppSaveCaptureCanceled())
				})
				return
			}
			a.postToUI(func() {
				a.state.ShowToast(failureText(locales.AppSaveCaptureFailed, saveErr))
			})
			return
		}
		a.postToUI(func() {
			a.state.ShowToast(locales.AppCaptureSaved(filepath.Base(savedPath)))
		})
	}

	// 测试环境注入了非阻塞 SaveDialog 时同步执行以保持确定性；生产环境原生弹窗在后台协程运行以免阻塞 UI 线程。
	if a.opts.SaveDialog != nil {
		runSave()
		return
	}
	a.goBackground(runSave)
}

/**
 * commitOverlayPin 合成当前截图选区与矢量标注并直接在原选区坐标创建无边框置顶桌面贴图。
 * @param sess 当前活跃截图会话。
 */
func (a *amberApp) commitOverlayPin(sess *capture.Session) {
	if sess == nil {
		a.closeCaptureOverlay()
		return
	}
	sel, hasSel := sess.Selection()
	if !hasSel {
		return
	}
	a.ensureWindowShadowReady(sess)
	img, err := sess.CompositeSelection(a.textRasterizer)
	if err != nil {
		a.showPanelWithToast(failureText(locales.AppComposePinFailed, err))
		a.closeCaptureOverlay()
		return
	}
	pngBytes, err := capture.EncodeImage(img, domain.ImageFormatPNG)
	if err != nil {
		a.showPanelWithToast(failureText(locales.AppEncodePinFailed, err))
		a.closeCaptureOverlay()
		return
	}
	a.closeCaptureOverlay()

	b := img.Bounds()
	selCopy := sel
	_, err = a.pinMgr.PinImage(a.ctx, pngBytes, domain.PinWindowOptions{
		Title:            locales.AppPinTitle(pixelSize(b.Dx(), b.Dy())),
		InitialBounds:    &selCopy,
		ShowAcrossSpaces: a.settingsSvc.Current().PinAcrossSpaces,
	})
	if err != nil {
		a.showPanelWithToast(failureText(locales.AppCreatePinFailed, err))
		return
	}
	a.postToUI(func() {
		a.state.ShowToast(locales.AppCapturePinned())
	})
}

/**
 * commitOverlayOCR 合成当前截图选区，存入统一历史资料库并立即在后台执行离线 Vision OCR 与二维码识别，
 * 弹出无边框毛玻璃 OCR 结果窗并将识别全文自动回写至 FTS5 索引。
 * @param sess 当前活跃截图会话。
 */
func (a *amberApp) commitOverlayOCR(sess *capture.Session) {
	if sess == nil {
		a.closeCaptureOverlay()
		return
	}
	sel, hasSel := sess.Selection()
	if !hasSel {
		return
	}
	a.ensureWindowShadowReady(sess)
	img, err := sess.CompositeSelection(a.textRasterizer)
	if err != nil {
		a.showPanelWithToast(failureText(locales.AppComposeOCRCaptureFailed, err))
		a.closeCaptureOverlay()
		return
	}
	displayID := sess.Display().DisplayID
	a.closeCaptureOverlay()

	committed, err := a.captureSvc.CommitToClipboard(a.ctx, img, sel, displayID, capture.CommitSaveOptions{})
	if err != nil {
		a.showPanelWithToast(failureText(locales.AppSaveOCRCaptureFailed, err))
		return
	}
	a.postToUI(func() {
		a.reloadAllData()
	})
	a.runOCRAsync(committed.Item, committed.ImagePNG)
}

/**
 * commitOverlayPickColor 将放大镜按 Q 或吸管 9 采集的像素色值写入系统剪贴板并直出标准 ContentTypeColor 卡片。
 * @param sample 放大镜像素采样快照。
 * @param exitAfter 为 true 时取色完成后自动关闭截图遮罩。
 */
func (a *amberApp) commitOverlayPickColor(sample capture.MagnifierSample, exitAfter bool) {
	if strings.TrimSpace(sample.Formatted) == "" {
		return
	}
	item, err := a.captureSvc.CommitPickedColor(a.ctx, sample.Formatted)
	if err != nil {
		a.postToUI(func() {
			a.state.ShowToast(failureText(locales.AppPickColorFailed, err))
		})
		return
	}
	if exitAfter {
		a.closeCaptureOverlay()
	}
	a.postToUI(func() {
		a.reloadAllData()
		a.state.ShowToast(locales.AppColorPicked(item.ContentText))
	})
}

/**
 * closeCaptureOverlay 安全关闭当前活跃的捕获叠加窗与会话状态。
 */
func (a *amberApp) closeCaptureOverlay() {
	a.mu.Lock()
	st := a.activeOverlayState
	a.activeOverlayState = nil
	a.mu.Unlock()
	if st != nil && st.Session != nil {
		st.Session.Close()
	}
	if a.captureOverlayCtrl != nil {
		a.captureOverlayCtrl.Close()
	}
	if st != nil {
		a.trimMemoryWhenIdle()
	}
}

/**
 * startDelayedCapture 启动 3 秒或 5 秒延时截图流程：
 * 静默检查权限后在光标所在显示器右上角弹出无边框毛玻璃倒计时胶囊小窗（支持取消），
 * 倒计时归零瞬间先销毁胶囊小窗再切回 UI 主线程进入标准冻结遮罩选区。
 * @param seconds 倒计时总秒数（默认 3 秒）。
 */
func (a *amberApp) startDelayedCapture(seconds int) {
	if !a.capturer.CheckScreenRecordingPermission() {
		a.handleScreenRecordingDenied()
		return
	}
	if seconds <= 0 {
		seconds = 3
	}

	a.cancelDelayedCapture()
	a.closeCaptureOverlay()
	if a.settingsSvc.Current().HidePanelOnCapture {
		a.hidePanelWindow()
	}

	targetDisplay, err := a.resolveCursorDisplay()
	if err != nil {
		a.showPanelWithToast(failureText(locales.AppNoDisplay, err))
		return
	}

	cdCtx, cdCancel := context.WithCancel(a.ctx)
	cdState := amberui.NewCountdownOverlayState(seconds, a.secondaryTheme, func() {
		a.cancelDelayedCapture()
	})

	a.mu.Lock()
	a.countdownGen++
	myGen := a.countdownGen
	a.countdownCancel = cdCancel
	a.activeCountdownState = cdState
	a.mu.Unlock()

	a.countdownCtrl.Show(targetDisplay, ui.View(amberui.CountdownOverlayView(cdState)))

	a.goBackground(func() {
		defer cdCancel()

		step := a.opts.CountdownTickInterval
		if step <= 0 {
			step = time.Second
		}
		for rem := seconds; rem > 0; rem-- {
			curRem := rem
			a.postToUI(func() {
				cdState.SetSeconds(curRem)
			})
			timer := time.NewTimer(step)
			select {
			case <-cdCtx.Done():
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				return
			case <-timer.C:
			}
		}

		// 归零瞬间立即销毁倒计时胶囊小窗，防止其被截入画面，再进入标准区域冻结遮罩。
		if cdCtx.Err() != nil {
			return
		}
		a.closeCountdownOverlayOnly(myGen)
		a.postToUI(func() {
			a.mu.Lock()
			stillValid := !a.closed && a.countdownGen == myGen
			a.mu.Unlock()
			if !stillValid {
				return
			}
			a.startRegionCapture(domain.CaptureRequest{
				Mode:          delayCaptureMode(seconds),
				HideMainPanel: a.settingsSvc.Current().HidePanelOnCapture,
			})
		})
	})
}

/**
 * cancelDelayedCapture 中止进行中的延时截图倒计时并立即关闭倒计时胶囊小窗。
 */
func (a *amberApp) cancelDelayedCapture() {
	a.mu.Lock()
	cancelFn := a.countdownCancel
	a.countdownCancel = nil
	a.countdownGen++
	a.activeCountdownState = nil
	a.mu.Unlock()

	if cancelFn != nil {
		cancelFn()
	}
	if a.countdownCtrl != nil {
		a.countdownCtrl.Close()
	}
}

/**
 * closeCountdownOverlayOnly 仅在指定代次匹配时清理倒计时胶囊窗口状态，供倒计时自然归零准备抓帧前调用。
 */
func (a *amberApp) closeCountdownOverlayOnly(targetGen uint64) {
	a.mu.Lock()
	if a.countdownGen != targetGen {
		a.mu.Unlock()
		return
	}
	a.countdownCancel = nil
	a.activeCountdownState = nil
	a.mu.Unlock()
	if a.countdownCtrl != nil {
		a.countdownCtrl.Close()
	}
}

/**
 * startRepeatLastCapture 执行重复上次区域截图（⌘⇧D / 托盘）：
 * 静默校验权限后调用 captureSvc.RepeatLastCapture 直接按原区域出图并写入剪贴板与统一资料库；
 * 若上次选区缺失、外接屏已断开或坐标越界，平滑回退为普通区域截图遮罩并展示轻量 Toast 提示。
 */
func (a *amberApp) startRepeatLastCapture() {
	a.cancelDelayedCapture()

	res, err := a.captureSvc.RepeatLastCapture(a.ctx)
	if err != nil {
		if errors.Is(err, maccapture.ErrPermissionDenied) || errors.Is(err, errOverlayHandedOff) {
			return
		}
		a.showPanelWithToast(failureText(locales.AppRepeatCaptureFailed, err))
		return
	}

	a.postToUI(func() {
		a.reloadAllData()
		if res.SavedPath != "" {
			a.state.ShowToast(locales.AppCaptureRepeatedSaved(pixelSize(res.Width, res.Height)))
		} else {
			a.state.ShowToast(locales.AppCaptureRepeatedCopied(pixelSize(res.Width, res.Height)))
		}
	})
}

/**
 * resolveCursorDisplay 查询光标当前所在的活跃显示器；若光标信息不可用则回退主显示器。
 * @returns 目标显示器 DisplayInfo 与可能的错误。
 */
func (a *amberApp) resolveCursorDisplay() (maccapture.DisplayInfo, error) {
	displays, err := a.capturer.ListDisplays()
	if err != nil {
		return maccapture.DisplayInfo{}, err
	}
	if len(displays) == 0 {
		return maccapture.DisplayInfo{}, maccapture.ErrDisplayNotFound
	}
	if cursor, curErr := a.capturer.CursorLocation(); curErr == nil {
		if cid := strings.TrimSpace(cursor.DisplayID); cid != "" {
			for _, d := range displays {
				if d.DisplayID == cid {
					return d, nil
				}
			}
		}
		for _, d := range displays {
			b := d.LogicalBounds
			if cursor.X >= b.X && cursor.X < b.X+b.Width && cursor.Y >= b.Y && cursor.Y < b.Y+b.Height {
				return d, nil
			}
		}
	}
	for _, d := range displays {
		if d.IsPrimary {
			return d, nil
		}
	}
	return displays[0], nil
}

/**
 * buildCaptureOverlayContent 构造区域截图遮罩视图内容：
 * 1. 当 autoRunOCR 为 true（⌘⇧T）时，在选区锁定瞬间自动触发离线 Vision OCR 识别；
 * 2. 当窗口吸附态选中 WindowCaptureModeWindowShadow 进入编辑态时，后台调用独立窗口透明阴影捕获。
 * @param st 截图标注遮罩状态模型。
 * @param autoRunOCR 是否在选区确定后自动执行离线 OCR。
 * @returns MyGo 视图内容对象。
 */
func (a *amberApp) buildCaptureOverlayContent(st *amberui.CaptureOverlayState, autoRunOCR bool) mygo.Content {
	return ui.View(func() {
		amberui.CaptureOverlayView(st)()
		ocrTriggered := false
		shadowTriggered := false
		ui.Watch(func() capture.SessionPhase {
			return st.Phase.Get()
		}, func(_, next capture.SessionPhase) {
			if next != capture.PhaseEditing || !st.HasSelection.Peek() {
				return
			}
			if !shadowTriggered && st.Session != nil &&
				st.Session.WindowMode() == domain.WindowCaptureModeWindowShadow &&
				!st.Session.HasWindowShadowCapture() {
				if hovered, ok := st.Session.HoveredWindow(); ok && hovered.WindowID != 0 {
					shadowTriggered = true
					a.captureWindowShadowAsync(st.Session, st, hovered.WindowID)
				}
			}
			if autoRunOCR && !ocrTriggered {
				ocrTriggered = true
				st.TriggerOCR()
			}
		})
	})
}

/**
 * delayCaptureMode 根据延时秒数映射领域层捕获模式枚举。
 */
func delayCaptureMode(seconds int) domain.CaptureMode {
	if seconds >= 5 {
		return domain.CaptureModeDelay5s
	}
	return domain.CaptureModeDelay3s
}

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
