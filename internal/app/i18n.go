/**
 * @file internal/app/i18n.go
 * @description 界面语言选择、跟随系统策略、持久化切换与视图外动态文案刷新。
 */
package app

import (
	"os"
	"strings"

	"github.com/egoist/mygo"
	// 繁体中文用户看到的是简体文案，MyGo 自带控件与系统菜单则有繁体译文。
	_ "github.com/egoist/mygo/locales/zh-Hant"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/window"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * changeLanguage 保存界面语言偏好并立即应用。
 * @param tag 空值表示跟随系统，其余为 zh-Hans 或 en。
 */
func (a *amberApp) changeLanguage(tag string) {
	lang := domain.InterfaceLanguage(tag)
	if a.settingsSvc.InterfaceLanguage() != lang {
		if err := a.settingsSvc.SetInterfaceLanguage(a.ctx, lang); err != nil {
			a.state.ShowToast(locales.AppLanguageNotSaved())
			return
		}
	}
	a.applyLanguage(lang)
}

/**
 * applyLanguage 为界面语言切换的唯一入口，启动时与用户切换后都会在界面线程调用。语言真正变化后由 handleLocaleChanged 收尾。
 */
func (a *amberApp) applyLanguage(lang domain.InterfaceLanguage) {
	if a.opts.ApplyLanguage != nil {
		a.opts.ApplyLanguage(lang)
	}
}

/**
 * interfaceLanguages 为跟随系统时的候选语言，第一项是都不匹配时的回退。
 * 目录的源语言是 zh-Hans，框架默认会让法语用户看到中文，因此把英文放在首位。
 * MyGo 不把 zh-Hant 视为 zh-Hans 的近似语言，单独列出后，繁体用户选中 zh-Hant，再由目录回退到源语言简体中文。
 */
var interfaceLanguages = []string{"en", "zh-Hans", "zh-Hant"}

/** languageStore 为框架保存界面语言的接口，由 mygo.App 实现。 */
type languageStore interface {
	ChosenLocale() string
	SetLocale(tag string)
}

/**
 * newLanguageApplier 返回把应用设置写入框架的函数，须在主线程调用。
 *
 * SetLocale 会把选择写入本应用用户默认设置的 AppleLanguages，AppKit 在下次启动时据此选择系统面板的语言。
 * 应用设置保存在资料库中，两处可能不一致，例如换用了另一份资料库，因此每次启动都以应用设置覆盖一次；已经一致时不写。
 * 空值同样会清除框架保存的选择。
 * @param envLocale MYGO_LOCALE 的值。它只为调试指定本次运行的语言，启动时不覆盖，用户在设置中切换仍然有效。
 */
func newLanguageApplier(store languageStore, envLocale string) func(domain.InterfaceLanguage) {
	keep := strings.TrimSpace(envLocale) != ""
	return func(lang domain.InterfaceLanguage) {
		startup := keep
		keep = false
		if !startup && store.ChosenLocale() != string(lang) {
			store.SetLocale(string(lang))
		}
	}
}

/**
 * useSystemLanguage 声明界面语言，并让应用设置控制框架的语言选择。只在 main 中调用，测试因此不会改动本机设置。
 */
func useSystemLanguage(opts *amberAppOptions) {
	mygo.App.SetLanguages(interfaceLanguages...)
	opts.ApplyLanguage = newLanguageApplier(mygo.App, os.Getenv("MYGO_LOCALE"))
	opts.OnLocaleChanged = mygo.App.OnLocaleChanged
}

/**
 * onLanguageChanged 登记一个语言切换后的刷新函数，在界面线程调用。用于视图以外、设置后不会自行更新的文案。
 * @returns 取消登记函数，窗口销毁时须一并调用。
 */
func (a *amberApp) onLanguageChanged(refresh func()) (off func()) {
	entry := &refresh
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.languageRefreshers == nil {
		a.languageRefreshers = map[*func()]struct{}{}
	}
	a.languageRefreshers[entry] = struct{}{}
	return func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		delete(a.languageRefreshers, entry)
	}
}

/**
 * followWindowTitle 让窗口标题跟随界面语言。标题来自用户内容时不需要登记。
 */
func (a *amberApp) followWindowTitle(win window.NativeWindow, title func() string) (off func()) {
	setter, ok := win.(window.TitleSetter)
	if !ok {
		return func() {}
	}
	return a.onLanguageChanged(func() { setter.SetTitle(title()) })
}

/**
 * handleLocaleChanged 在界面语言变化后刷新视图以外的文案，包括用户切换与系统语言变化。
 * 资料库迁移期间同样立即执行，因此登记的刷新函数不得访问资料库。
 */
func (a *amberApp) handleLocaleChanged(string) {
	a.dispatchToUI(func() {
		a.mu.Lock()
		tray := a.trayMgr
		refreshers := make([]func(), 0, len(a.languageRefreshers))
		for refresh := range a.languageRefreshers {
			refreshers = append(refreshers, *refresh)
		}
		a.mu.Unlock()
		if tray != nil {
			tray.Relabel(locales.TrayToolTip())
		}
		for _, refresh := range refreshers {
			refresh()
		}
	})
}
