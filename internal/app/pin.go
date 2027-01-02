/**
 * @file internal/app/pin.go
 * @description 桌面悬浮贴图的创建、图像/划词文本复制回调与全局鼠标穿透快捷键联动。
 */
package app

import (
	"strings"

	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * triggerPinClipItem 将剪贴板历史条目（图片或文本/代码/色值）创建为桌面无边框置顶悬浮贴图。
 * @param item 待贴图的剪贴板历史记录。
 */
func (a *amberApp) triggerPinClipItem(item domain.ClipItem) {
	if a.blockPrivateItems(item) {
		return
	}
	info, err := a.pinMgr.PinClipItem(a.ctx, item, domain.PinWindowOptions{
		ShowAcrossSpaces: a.settingsSvc.Current().PinAcrossSpaces,
	})
	if err != nil {
		a.state.ShowToast(failureText(locales.AppCreatePinFailed, err))
		return
	}
	a.rememberPinBase(info.PinID, item.ContentHash)
	a.state.ShowToast(locales.AppPinCreated(info.PinID))
}

/**
 * handlePinCopy 响应贴图悬浮微条「复制」动作，经防回环标记将贴图图像或文本写入系统剪贴板并 Toast 提示。
 * @param info 贴图窗口状态快照。
 * @param payload 贴图携带的图像 PNG 字节流或文本字节流。
 */
func (a *amberApp) handlePinCopy(info domain.PinWindowInfo, payload []byte) {
	if a.blockedByMigration() {
		return
	}
	if info.ContentType == domain.ContentTypeImage && len(payload) > 0 {
		hash := clip.ComputeContentHash(domain.ContentTypeImage, "", "", payload, nil)
		defer a.monitor.BeginSelfWrite()()
		a.monitor.MarkSelfWrite(0, hash)
		if err := a.bridge.WriteImagePNG(payload); err != nil {
			a.postToUI(func() {
				a.state.ShowToast(failureText(locales.AppCopyPinFailed, err))
			})
			return
		}
		a.monitor.MarkSelfWrite(a.bridge.PasteboardChangeCount(), hash)
		a.postToUI(func() {
			a.state.ShowToast(locales.AppPinCopied())
		})
		return
	}

	text := string(payload)
	if strings.TrimSpace(text) == "" && info.ClipItemID > 0 {
		if item, err := a.store.Clips().GetByID(a.ctx, info.ClipItemID); err == nil && item != nil {
			text = item.ContentText
		}
	}
	if strings.TrimSpace(text) != "" {
		if err := a.writeTextWithSelfWrite(text, true); err != nil {
			a.postToUI(func() {
				a.state.ShowToast(failureText(locales.AppCopyPinTextFailed, err))
			})
			return
		}
		a.postToUI(func() {
			a.state.ShowToast(locales.AppPinTextCopied())
		})
	}
}

/**
 * handlePinCopyText 响应桌面贴图 OCR 划词复制与文本/代码/色值便利贴点击复制动作，
 * 经防回环登记写入系统剪贴板并向主面板展示轻提示。
 */
func (a *amberApp) handlePinCopyText(_ domain.PinWindowInfo, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	if err := a.writeTextWithSelfWrite(text, true); err != nil {
		a.postToUI(func() {
			a.state.ShowToast(failureText(locales.AppCopyPinSelectionFailed, err))
		})
		return
	}
	a.postToUI(func() {
		a.state.ShowToast(locales.AppPinSelectionCopied())
	})
}

/**
 * handleGlobalPinClickThroughToggle 响应全局热键（默认 ⌘⌥⇧P）：
 * 若当前存在处于鼠标穿透对照模式的贴图，则优先一键全部解除恢复交互；
 * 否则对活跃贴图切换穿透模式，若无任何活跃贴图则给出轻量提示。
 */
func (a *amberApp) handleGlobalPinClickThroughToggle() {
	if a.pinMgr == nil {
		return
	}
	if exited := a.pinMgr.ExitAllClickThrough(); exited > 0 {
		a.postToUI(func() {
			a.state.ShowToast(locales.AppClickThroughOff(exited))
		})
		return
	}
	if len(a.pinMgr.ListPins()) == 0 {
		a.postToUI(func() {
			a.state.ShowToast(locales.AppNoPins())
		})
		return
	}
	entered := a.pinMgr.ToggleAllClickThrough()
	a.postToUI(func() {
		if entered {
			a.state.ShowToast(locales.AppClickThroughOn())
		} else {
			a.state.ShowToast(locales.AppPinsInteractive())
		}
	})
}
