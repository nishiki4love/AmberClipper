/**
 * @file internal/app/textlab.go
 * @description 文本工坊独立窗口、零宽字符清洗、动态模板填参求值与纯文本直贴编排。
 */
package app

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/textlab"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/internal/usertext"
	"github.com/nishiki4love/AmberClipper/internal/window"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * openTextWorkshopForSelected 以主面板当前焦点卡片（或空文本）打开 ⌘T 双栏无边框毛玻璃文本工坊窗。
 */
func (a *amberApp) openTextWorkshopForSelected() {
	if item, ok := a.state.SelectedItem(); ok {
		a.openTextWorkshopWindow(item)
		return
	}
	a.openTextWorkshopWindow(domain.ClipItem{ContentType: domain.ContentTypeText})
}

/**
 * openTextWorkshopWindow 按需懒创建并复用 ⌘T 双栏文本工坊窗口，载入目标卡片正文或 OCR 文本。
 */
func (a *amberApp) openTextWorkshopWindow(item domain.ClipItem) {
	if a.blockPrivateItems(item) {
		return
	}
	initialText := item.ContentText
	if strings.TrimSpace(initialText) == "" && strings.TrimSpace(item.OCRText) != "" {
		initialText = item.OCRText
	}
	win, st := a.ensureTextWorkshopWindow(initialText, item.ID)
	st.LoadText(initialText, item.ID)
	a.workshopBase = item
	if win != nil {
		win.Show()
		win.Focus()
	}
}

/**
 * ensureTextWorkshopWindow 创建或复用无边框毛玻璃文本工坊独立窗口（关闭时隐藏以实现毫秒级复开）。
 */
func (a *amberApp) ensureTextWorkshopWindow(initialText string, sourceItemID int64) (window.NativeWindow, *amberui.TextWorkshopState) {
	a.mu.Lock()
	if a.workshopWin != nil && a.workshopState != nil {
		win, st := a.workshopWin, a.workshopState
		a.mu.Unlock()
		return win, st
	}
	a.mu.Unlock()

	st := amberui.NewTextWorkshopState(initialText, sourceItemID, a.secondaryTheme, guardedActions(a, amberui.TextWorkshopActions{
		OnApplyTransform: func(opID, currentText string) (string, error) {
			return textlab.ApplyTransform(opID, currentText)
		},
		OnApplyRegex: func(currentText string, params amberui.TextWorkshopRegexParams) amberui.TextWorkshopRegexOutput {
			res, err := textlab.RegexReplace(currentText, textlab.RegexReplaceRequest{
				Pattern:         params.Pattern,
				Replacement:     params.Replacement,
				CaseInsensitive: params.IgnoreCase,
				Multiline:       params.Multiline,
				ReplaceAll:      params.ReplaceAll,
			})
			if err != nil {
				return amberui.TextWorkshopRegexOutput{Result: currentText, Error: usertext.Reason(err)}
			}
			return amberui.TextWorkshopRegexOutput{Result: res.Output, MatchCount: res.MatchCount}
		},
		OnStripZeroWidth: func(text string) string {
			return textlab.StripZeroWidth(text)
		},
		OnPaste: func(text string) {
			a.hideTextWorkshopWindow()
			a.pastePlainTextDirect(text, false)
		},
		OnCopy: func(text string) {
			if err := a.writeTextWithSelfWrite(text, true); err != nil {
				a.postToUI(func() {
					a.state.ShowToast(failureText(locales.AppCopyWorkshopFailed, err))
				})
				return
			}
			a.postToUI(func() {
				a.state.ShowToast(locales.AppWorkshopCopied())
			})
		},
		OnWriteBack: func(itemID int64, text string) {
			a.handleWorkshopWriteBack(itemID, text)
		},
		OnSplitToQueue: func(text string, delimiter string) {
			a.handleEnqueueSplitText(text, domain.QueueSplitDelimiter(delimiter))
		},
		OnClose: func() {
			a.hideTextWorkshopWindow()
		},
	}))

	opts := window.NewTextWorkshopOptions(
		locales.AppWindowTextWorkshop(),
		vibrancyForTheme(a.currentTheme().Dark),
		ui.View(amberui.TextWorkshopView(st)),
	)
	win := a.createFloatingWindow(opts)
	cleanups := []func(){a.followWindowTitle(win, locales.AppWindowTextWorkshop)}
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
	if a.workshopWin != nil && a.workshopState != nil {
		existingWin, existingState := a.workshopWin, a.workshopState
		a.mu.Unlock()
		for _, off := range cleanups {
			if off != nil {
				off()
			}
		}
		win.Destroy()
		return existingWin, existingState
	}
	a.workshopWin = win
	a.workshopState = st
	a.workshopWinCleanups = cleanups
	a.mu.Unlock()
	return win, st
}

/**
 * hideTextWorkshopWindow 隐藏可复用的文本工坊独立窗口。
 */
func (a *amberApp) hideTextWorkshopWindow() {
	a.mu.Lock()
	win := a.workshopWin
	a.mu.Unlock()
	if win != nil {
		win.Hide()
	}
}

/**
 * handleStripZeroWidth 响应卡片一键「清除零宽」动作，去除隐形零宽字符并写入系统剪贴板。
 */
func (a *amberApp) handleStripZeroWidth(item domain.ClipItem, cleaned string) {
	if cleaned == "" {
		cleaned = textlab.StripZeroWidth(item.ContentText)
	}
	if err := a.writeTextWithSelfWrite(cleaned, true); err != nil {
		a.state.ShowToast(failureText(locales.AppCopyCleanedFailed, err))
		return
	}
	removed := textlab.DetectZeroWidth(item.ContentText)
	if removed > 0 {
		a.state.ShowToast(locales.AppZeroWidthRemoved(removed))
	} else {
		a.state.ShowToast(locales.AppZeroWidthCleaned())
	}
}

/**
 * openTemplateModalForItem 读取当前系统剪贴板文本作为 {{clipboard}} 上下文，弹出动态模板填参预览窗。
 */
func (a *amberApp) openTemplateModalForItem(item domain.ClipItem) {
	if a.state == nil || a.state.TemplateModal == nil {
		return
	}
	clipText := ""
	if snap, err := a.bridge.ReadPasteboardSnapshot(); err == nil && !snap.HasConcealed {
		clipText = snap.Text
	}
	evalCtx := textlab.TemplateEvalContext{
		Now:           a.clock,
		ClipboardText: clipText,
	}
	title := strings.TrimSpace(item.Title)
	if title == "" {
		title = firstLineSummary(item.ContentText, locales.AppTemplateFallbackTitle())
	}
	a.state.TemplateModal.OpenFromTextlab(title, item.ContentText, evalCtx)
}

/**
 * handlePasteRenderedTemplate 将动态模板填参求值后的文本执行直接粘贴或仅复制。
 */
func (a *amberApp) handlePasteRenderedTemplate(_ domain.ClipItem, rendered string, copyOnly bool) {
	a.pastePlainTextDirect(rendered, copyOnly)
}

/**
 * pastePlainTextDirect 通过 PasteExecutor 将加工或模板渲染后的纯文本直接粘贴至原焦点应用或降级复制。
 */
func (a *amberApp) pastePlainTextDirect(text string, copyOnly bool) {
	synthetic := domain.ClipItem{
		ContentType: domain.ContentTypeText,
		Title:       firstLineSummary(text, "文本结果"),
		ContentText: text,
		ContentHash: clip.ComputeContentHash(domain.ContentTypeText, text, "", nil, nil),
	}
	res, err := a.paster.PasteItem(a.ctx, synthetic, clip.PasteOptions{
		ForcePlainText: true,
		CopyOnly:       copyOnly,
		BeforePaste:    a.hidePanelWindow,
	})
	if err != nil {
		a.state.ShowToast(failureText(locales.AppOutputTextFailed, err))
		return
	}
	a.state.ShowToast(res.Message)
	if res.DegradedToCopyOnly {
		a.state.ShowPermissionGuide(amberui.PermissionGuideAccessibility)
	}
}
