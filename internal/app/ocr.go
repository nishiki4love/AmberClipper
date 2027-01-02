/**
 * @file internal/app/ocr.go
 * @description 离线 Vision OCR 异步识别、浮窗展示、结果入史以及增强模型下载与热切换。
 */
package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/capture"
	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/ocr"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/internal/window"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * triggerOCRClipItem 对历史图片卡片发起系统原生离线 Vision OCR 与二维码解析。
 * @param item 待识别的历史图片记录。
 */
func (a *amberApp) triggerOCRClipItem(item domain.ClipItem) {
	a.runOCRAsync(item, nil)
}

/**
 * runOCRAsync 打开或复用无边框毛玻璃 OCR 结果浮窗并进入加载态，
 * 在后台 goroutine 调用 ocrSvc.AnalyzeClipItem 执行纯本地识别与 SQLite FTS5 回写，
 * 完成后经由 postToUI 安全切回 UI 主线程更新结果窗与主面板列表（呈现「已 OCR」状态）。
 * @param item 关联的剪贴板/截图记录。
 * @param imageBytes 可选内存图像字节流（为空时自动从 item.MediaOriginalPath 读取）。
 */
func (a *amberApp) runOCRAsync(item domain.ClipItem, imageBytes []byte) {
	if a.blockPrivateItems(item) {
		return
	}
	ocrWin, ocrState := a.ensureOCRWindow()
	reqGen := a.ocrReqSeq.Add(1)
	a.mu.Lock()
	a.ocrItemID = item.ID
	a.mu.Unlock()

	a.postToUI(func() {
		ocrState.SetLoading(true)
	})
	if ocrWin != nil {
		ocrWin.Show()
		ocrWin.Focus()
	}

	autoOpen := a.settingsSvc.Current().QRCodeAutoOpenURL
	a.goBackground(func() {
		res, err := a.ocrSvc.AnalyzeClipItem(a.ctx, item, ocr.AnalyzeOptions{
			AutoOpenURL: autoOpen,
			ImageBytes:  imageBytes,
		})
		if a.ctx.Err() != nil || a.ocrReqSeq.Load() != reqGen {
			return
		}
		fallbackNotice := a.ocrFallbackNotice()

		a.postToUI(func() {
			if a.ocrReqSeq.Load() != reqGen {
				return
			}
			showFallback := func() {
				ocrState.SetFallbackNotice(fallbackNotice)
				if fallbackNotice != "" {
					a.followText(ocrState.FallbackNotice, a.ocrFallbackNotice)
				}
			}
			if err != nil {
				showFallback()
				ocrState.SetError(locales.AppOCRFailed(errorReason(err)))
				a.followText(ocrState.ErrorMessage, func() string { return locales.AppOCRFailed(errorReason(err)) })
				a.state.ShowToast(failureText(locales.AppOCRToastFailed, err))
				return
			}
			ocrState.SetAnalysis(res)
			// SetAnalysis 会清空旧提示，回退原因须在其后写入。
			showFallback()
			if res.UpdatedClipID > 0 {
				a.reloadAllData()
				// 若当前空格速览正展示同一条目，同步更新速览快照中的 OCRText。
				if ql := a.state.QuickLookItem.Peek(); ql != nil && ql.ID == res.UpdatedClipID {
					updatedQL := *ql
					updatedQL.OCRText = res.OCR.FullText
					a.state.QuickLookItem.Set(&updatedQL)
				}
			}
			switch {
			case len(res.QRCodes) > 0 && strings.TrimSpace(res.OCR.FullText) != "":
				a.state.ShowToast(locales.AppOCRDoneTextAndCodes(len(res.QRCodes)))
			case len(res.QRCodes) > 0:
				a.state.ShowToast(locales.AppOCRDoneCodes(len(res.QRCodes)))
			case strings.TrimSpace(res.OCR.FullText) != "" && item.ID > 0 && res.UpdatedClipID == 0:
				a.state.ShowToast(locales.AppOCRDoneItemChanged())
			case strings.TrimSpace(res.OCR.FullText) != "":
				a.state.ShowToast(locales.AppOCRDoneIndexed())
			default:
				a.state.ShowToast(locales.AppOCRDoneEmpty())
			}
		})
	})
}

/**
 * ensureOCRWindow 按需懒创建并复用无边框毛玻璃 OCR 与二维码结果浮窗。
 * 窗口关闭时转为隐藏以便后续识别极速复用。
 * @returns 复用的原生窗口句柄与响应式 OCRWindowState。
 */
func (a *amberApp) ensureOCRWindow() (window.NativeWindow, *amberui.OCRWindowState) {
	a.mu.Lock()
	if a.ocrWin != nil && a.ocrState != nil {
		win, st := a.ocrWin, a.ocrState
		a.mu.Unlock()
		return win, st
	}
	a.mu.Unlock()

	ocrState := amberui.NewOCRWindowState(a.secondaryTheme, guardedActions(a, amberui.OCRWindowActions{
		OnCopyText: func(text string) {
			if strings.TrimSpace(text) == "" {
				return
			}
			if err := a.writeTextWithSelfWrite(text, true); err != nil {
				a.postToUI(func() {
					a.state.ShowToast(failureText(locales.AppCopyOCRTextFailed, err))
				})
				return
			}
			a.postToUI(func() {
				a.state.ShowToast(locales.AppOCRTextCopied())
			})
		},
		OnSaveAsTextCard: func(text string) {
			a.saveOCRTextAsClipCard(text)
		},
		OnOpenURL: func(rawURL string) {
			if !ocr.IsSafeHTTPURL(rawURL) {
				a.postToUI(func() {
					a.state.ShowToast(locales.AppNonHTTPBlocked())
				})
				return
			}
			if err := a.bridge.OpenURL(rawURL); err != nil {
				a.postToUI(func() {
					a.state.ShowToast(failureText(locales.AppOpenQRLinkFailed, err))
				})
				return
			}
			a.postToUI(func() {
				a.state.ShowToast(locales.AppQRLinkOpened())
			})
		},
		OnClose: func() {
			a.hideOCRWindow()
		},
	}))

	opts := window.NewFloatingSheetOptions(
		locales.AppWindowOCR(),
		640,
		560,
		520,
		420,
		vibrancyForTheme(a.currentTheme().Dark),
		ui.View(amberui.OCRWindowView(ocrState)),
	)
	win := a.createFloatingWindow(opts)
	cleanups := []func(){a.followWindowTitle(win, locales.AppWindowOCR)}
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
	if a.ocrWin != nil && a.ocrState != nil {
		existingWin, existingState := a.ocrWin, a.ocrState
		a.mu.Unlock()
		for _, off := range cleanups {
			if off != nil {
				off()
			}
		}
		win.Destroy()
		return existingWin, existingState
	}
	a.ocrWin = win
	a.ocrState = ocrState
	a.ocrWinCleanups = cleanups
	a.mu.Unlock()
	return win, ocrState
}

/**
 * hideOCRWindow 隐藏可复用的离线 OCR 结果浮窗。
 */
func (a *amberApp) hideOCRWindow() {
	a.mu.Lock()
	win := a.ocrWin
	a.mu.Unlock()
	if win != nil {
		win.Hide()
	}
}

/**
 * saveOCRTextAsClipCard 将 OCR 识别或人工校对后的文本经 store.Clips().UpsertByHash 存入统一资料库作为纯文本卡片，
 * 并立即刷新主面板列表。
 * @param text 待入库的识别文本内容。
 */
func (a *amberApp) saveOCRTextAsClipCard(text string) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		a.postToUI(func() {
			a.state.ShowToast(locales.AppOCRTextEmpty())
		})
		return
	}

	now := a.clock()
	hash := clip.ComputeContentHash(domain.ContentTypeText, text, "", nil, nil)
	card := domain.ClipItem{
		ContentType:    domain.ContentTypeText,
		Title:          firstLineSummary(text, "OCR 识别文本"),
		ContentText:    text,
		ContentHash:    hash,
		SourceApp:      capture.DefaultSourceApp,
		SourceBundleID: capture.DefaultSourceBundleID,
		SourceType:     domain.SourceTypeSystemCopy,
		CharCount:      len([]rune(text)),
		ByteSize:       int64(len(text)),
		CreatedAt:      now,
		LastCopiedAt:   now,
	}
	if _, err := a.store.Clips().UpsertByHash(a.ctx, &card); err != nil {
		a.postToUI(func() {
			a.state.ShowToast(failureText(locales.AppSaveTextCardFailed, err))
		})
		return
	}
	a.postToUI(func() {
		a.reloadAllData()
		a.state.ShowToast(locales.AppTextCardSaved())
	})
}

/**
 * ocrFallbackNotice 返回最近一次识别从增强引擎回退的原因，未选择增强引擎时为空。
 */
func (a *amberApp) ocrFallbackNotice() string {
	if a.ocrRouter.ActiveEngine() != ocr.EngineLocalONNX {
		return ""
	}
	return a.ocrRouter.LastFallbackReason()
}

/**
 * syncOCRModelCard 在 UI 线程把当前模型的清单信息与安装状态写入设置页。
 */
func (a *amberApp) syncOCRModelCard() {
	st, ok := a.modelMgr.Status(a.settingsSvc.Current().OCRModelID)
	if !ok {
		a.state.Batch3.SetOCRModelProgress(amberui.OCRModelUnavailable, 0, "")
		return
	}
	a.state.Batch3.SetOCRModelInfo(ocrModelInfo(st.Spec))

	// 下载中的阶段与进度由下载任务写入。
	if a.batch3.modelCancel != nil {
		return
	}
	switch {
	case st.State == ocr.ModelStateReady:
		a.state.Batch3.SetOCRModelProgress(amberui.OCRModelReady, 1, "")
	case !st.Spec.SourceConfigured():
		a.state.Batch3.SetOCRModelProgress(amberui.OCRModelUnavailable, 0, "")
	case st.State == ocr.ModelStateError:
		a.showModelError(locales.AppModelFileInvalid)
	default:
		a.state.Batch3.SetOCRModelProgress(amberui.OCRModelNotInstalled, 0, "")
	}
}

/**
 * ocrModelInfo 以当前语言生成模型卡片的清单信息。
 */
func ocrModelInfo(spec ocr.ModelSpec) amberui.OCRModelCardInfo {
	info := amberui.OCRModelCardInfo{
		ModelID:     spec.ID,
		Name:        spec.Name,
		Description: spec.Description,
		SizeLabel:   "ONNX",
		SHA256Short: locales.AppModelSourceMissing(),
	}
	if spec.SizeBytes > 0 {
		info.SizeLabel = fmt.Sprintf("%.1f MB", float64(spec.SizeBytes)/1e6)
	}
	if digest := spec.SHA256; spec.SourceConfigured() && len(digest) > 10 {
		info.SHA256Short = digest[:6] + "…" + digest[len(digest)-4:]
	}
	return info
}

/**
 * syncOCRModelInfo 只重写卡片的清单信息，不触碰下载阶段与进度，供语言切换使用。
 */
func (a *amberApp) syncOCRModelInfo() {
	if st, ok := a.modelMgr.Status(a.settingsSvc.Current().OCRModelID); ok {
		a.state.Batch3.SetOCRModelInfo(ocrModelInfo(st.Spec))
	}
}

/**
 * showModelError 把模型卡片切换为失败状态并说明原因，原因跟随语言切换。须在界面线程调用。
 */
func (a *amberApp) showModelError(say func() string) {
	a.state.Batch3.SetOCRModelProgress(amberui.OCRModelFailed, 0, say())
	a.followText(a.state.Batch3.OCRModelError, say)
}

/**
 * startModelDownload 响应用户点击下载，是整个应用里唯一会为模型发起网络请求的入口。
 * 发布源未配置时只更新界面，不发出请求。
 */
func (a *amberApp) startModelDownload(modelID string) {
	if a.batch3.modelCancel != nil {
		a.state.ShowToast(locales.AppModelStillEnding())
		return
	}
	st, ok := a.modelMgr.Status(modelID)
	if !ok || !st.Spec.SourceConfigured() {
		a.state.Batch3.SetOCRModelProgress(amberui.OCRModelUnavailable, 0, "")
		a.state.ShowToast(locales.AppModelSourceUnavailable())
		return
	}
	ctx, cancel := context.WithCancel(a.ctx)
	done := make(chan struct{})
	a.batch3.modelCancel, a.batch3.modelDone = cancel, done
	a.state.Batch3.SetOCRModelProgress(amberui.OCRModelDownloading, 0, "")
	a.goBackground(func() {
		defer close(done)
		defer cancel()
		_, err := a.modelMgr.Download(ctx, modelID, func(p ocr.ModelProgress) {
			phase := amberui.OCRModelDownloading
			if p.State == ocr.ModelStateVerifying {
				phase = amberui.OCRModelVerifying
			} else if p.State != ocr.ModelStateDownloading {
				return
			}
			a.postToUI(func() {
				if ctx.Err() == nil {
					a.state.Batch3.SetOCRModelProgress(phase, p.Percent/100, "")
				}
			})
		})
		a.postToUI(func() {
			a.batch3.modelCancel = nil
			a.syncOCRModelCard()
			switch {
			case err == nil:
				a.state.ShowToast(locales.AppModelReady())
			case errors.Is(err, context.Canceled):
				a.state.ShowToast(locales.AppModelCanceled())
			case errors.Is(err, domain.ErrModelChecksumMismatch):
				a.showModelError(locales.AppModelChecksumFailed)
			default:
				a.showModelError(locales.AppModelDownloadFailed)
			}
		})
	})
}

/**
 * cancelModelDownload 中止进行中的模型下载，界面立即回到未安装状态。
 */
func (a *amberApp) cancelModelDownload() {
	if a.batch3.modelCancel == nil {
		return
	}
	a.batch3.modelCancel()
	a.state.Batch3.SetOCRModelProgress(amberui.OCRModelNotInstalled, 0, "")
}

/**
 * stopModelDownload 取消进行中的下载并返回其退出信号，没有下载时返回 nil。
 */
func (a *amberApp) stopModelDownload() <-chan struct{} {
	if a.batch3.modelCancel == nil {
		return nil
	}
	a.cancelModelDownload()
	return a.batch3.modelDone
}

/**
 * deleteOCRModel 释放已加载的权重后删除本地模型文件。
 */
func (a *amberApp) deleteOCRModel(modelID string) {
	if a.batch3.modelCancel != nil {
		a.state.ShowToast(locales.AppModelDownloading())
		return
	}
	a.goBackground(func() {
		err := errors.Join(a.onnxSession.Release(), a.modelMgr.DeleteModel(modelID))
		a.postToUI(func() {
			a.syncOCRModelCard()
			if err != nil {
				log.Printf("amberclipper: 删除 OCR 模型失败: %v", err)
				a.state.ShowToast(locales.AppDeleteModelFailed())
				return
			}
			a.state.ShowToast(locales.AppModelDeleted())
		})
	})
}
