/**
 * @file internal/app/i18n_test.go
 * @description 界面语言的选择、回退与持久化一致性，以及切换后窗口标题、托盘菜单与系统对话框的更新。
 * 语言写入一律经由替身，不触碰本机用户默认设置。
 */
package app

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/i18n"
	mygoui "github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/i18ntest"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/internal/window"
	"github.com/nishiki4love/AmberClipper/locales"
)

func (w *fakeOverlayWindow) SetTitle(title string) {
	w.mu.Lock()
	w.opts.Title = title
	w.mu.Unlock()
}

func (w *fakeOverlayWindow) title() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.opts.Title
}

/** fakeLanguageStore 为框架语言存储的替身，记录每次写入。 */
type fakeLanguageStore struct {
	chosen string
	writes []string
}

func (f *fakeLanguageStore) ChosenLocale() string { return f.chosen }
func (f *fakeLanguageStore) SetLocale(tag string) {
	f.chosen = tag
	f.writes = append(f.writes, tag)
}

/**
 * TestLanguageApplierKeepsStoresConsistent 验证启动时以应用设置为准、一致时不写，MYGO_LOCALE 只影响启动。
 */
func TestLanguageApplierKeepsStoresConsistent(t *testing.T) {
	for _, c := range []struct {
		name, saved, env string
		apply            []domain.InterfaceLanguage
		want             []string
	}{
		{"两处一致时不写", "en", "", []domain.InterfaceLanguage{"en"}, nil},
		{"应用设置覆盖框架记录", "en", "", []domain.InterfaceLanguage{"zh-Hans"}, []string{"zh-Hans"}},
		{"跟随系统时清除框架记录", "en", "", []domain.InterfaceLanguage{""}, []string{""}},
		{"调试语言只在启动时保留", "ja", "ja", []domain.InterfaceLanguage{"", "en"}, []string{"en"}},
	} {
		store := &fakeLanguageStore{chosen: c.saved}
		apply := newLanguageApplier(store, c.env)
		for _, lang := range c.apply {
			apply(lang)
		}
		if !slices.Equal(store.writes, c.want) {
			t.Errorf("%s: 写入 %q，期望 %q", c.name, store.writes, c.want)
		}
	}
}

/**
 * TestSystemLanguageFallback 验证跟随系统时中文用户看到中文，其余不支持的语言看到英文。
 */
func TestSystemLanguageFallback(t *testing.T) {
	resolve := func(preferred ...string) string {
		if m := i18n.Match(preferred, interfaceLanguages); m != "" {
			return m
		}
		return interfaceLanguages[0]
	}
	for _, c := range []struct {
		preferred []string
		want      string
	}{
		{[]string{"zh-Hans-CN"}, "取消"}, {[]string{"zh-Hant-TW", "en-US"}, "取消"}, {[]string{"zh-HK"}, "取消"},
		{[]string{"en-GB", "zh-Hans"}, "Cancel"}, {[]string{"fr-FR"}, "Cancel"}, {[]string{"ja-JP", "zh-Hans"}, "取消"}, {nil, "Cancel"},
	} {
		if got := locales.In(resolve(c.preferred...)).CommonCancel(); got != c.want {
			t.Errorf("系统语言 %q 显示 %q，期望 %q", c.preferred, got, c.want)
		}
	}
}

/**
 * TestLanguageSwitchRefreshesNativeText 验证语言变化后托盘菜单与窗口标题更新，勾选态与快捷键不变，关闭时取消订阅。
 */
func TestLanguageSwitchRefreshesNativeText(t *testing.T) {
	var notify func(string)
	env := newBatch4Env(t, func(o *amberAppOptions) {
		o.OnLocaleChanged = func(fn func(string)) func() {
			notify = fn
			return func() { notify = nil }
		}
	})
	app := env.app
	env.startWindows()
	app.openPreferencesWindow()
	env.uiq.Drain()
	prefs := app.prefsWin.(*fakeOverlayWindow)
	app.trayMgr.SetSafeBlur(true)
	label := func(id string) string { return app.trayMgr.Menu().ItemByID(id).Label }
	accelerator := app.trayMgr.Menu().ItemByID(window.TrayItemCaptureArea).Accelerator

	if label(window.TrayItemCaptureDelay3s) != "3 秒后截图" || prefs.title() != "AmberClipper · 偏好设置" {
		t.Fatalf("默认应为中文: %q %q", label(window.TrayItemCaptureDelay3s), prefs.title())
	}
	for _, step := range []struct{ lang, tray, title string }{
		{"en", "In 3 seconds", "AmberClipper · Settings"},
		{"zh-Hans", "3 秒后截图", "AmberClipper · 偏好设置"},
	} {
		i18ntest.Use(t, step.lang)
		notify(step.lang)
		env.uiq.Drain()
		if got := label(window.TrayItemCaptureDelay3s); got != step.tray {
			t.Errorf("托盘文案=%q 期望=%q", got, step.tray)
		}
		if got := prefs.title(); got != step.title {
			t.Errorf("窗口标题=%q 期望=%q", got, step.title)
		}
		if step.lang == "en" {
			for _, item := range app.trayMgr.Menu().Items() {
				if i18ntest.HasChinese(item.Label) {
					t.Errorf("托盘残留中文: %q", item.Label)
				}
			}
		}
	}
	area := app.trayMgr.Menu().ItemByID(window.TrayItemCaptureArea)
	if area.Accelerator != accelerator || !app.trayMgr.Menu().ItemByID(window.TrayItemSafeBlur).IsChecked() {
		t.Error("重设文案不应改变快捷键与勾选态")
	}
	app.Close()
	if notify != nil {
		t.Error("关闭后应取消订阅")
	}
}

/**
 * TestLibraryProblemDialogLanguages 验证启动失败前的系统对话框使用当前语言，路径原样显示。
 */
func TestLibraryProblemDialogLanguages(t *testing.T) {
	problem := &dataDirProblem{Dir: "/Volumes/资料盘", Err: errors.New("offline")}
	zh := dataDirProblemMessage(problem)
	if want := "资料库位于 /Volumes/资料盘，现在无法读取。请确认外置磁盘已经连接，然后重试。\n\n选择「使用默认位置」"; !strings.HasPrefix(zh.Detail, want) {
		t.Errorf("中文说明=%q", zh.Detail)
	}
	i18ntest.Use(t, "en")
	en := dataDirProblemMessage(problem)
	if !slices.Equal(en.Buttons, []string{"Retry", "Use default location", "Quit"}) || !strings.Contains(en.Detail, problem.Dir) ||
		i18ntest.HasChinese(en.Message+strings.ReplaceAll(en.Detail, problem.Dir, "")) {
		t.Errorf("英文对话框=%+v", en)
	}
}

/**
 * TestInfoPlistLocalized 验证系统权限弹窗的用途说明两种语言齐全，未匹配的系统语言回退到英文。
 */
func TestInfoPlistLocalized(t *testing.T) {
	raw, err := os.ReadFile("../../mygo.json")
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		MacOS struct {
			InfoPlist map[string]string `json:"infoPlist"`
		} `json:"macos"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.MacOS.InfoPlist["CFBundleDevelopmentRegion"] != "en" {
		t.Error("系统面板的回退语言应为英文")
	}
	for lang, chinese := range map[string]bool{"en": false, "zh-Hans": true} {
		text, err := os.ReadFile("../../resources/darwin/" + lang + ".lproj/InfoPlist.strings")
		if err != nil {
			t.Fatal(err)
		}
		_, value, ok := strings.Cut(string(text), `"NSLocalNetworkUsageDescription" = `)
		if !ok || i18ntest.HasChinese(value) != chinese {
			t.Errorf("%s 的用途说明有误: %q", lang, value)
		}
		if !chinese && !strings.Contains(value, cfg.MacOS.InfoPlist["NSLocalNetworkUsageDescription"]) {
			t.Error("英文说明应与 mygo.json 的默认值一致")
		}
	}
}

/**
 * TestLanguageSwitchEndToEnd 走完用户切换语言的完整过程：设置页点选、落库、应用、各窗口标题与托盘更新，
 * 打开着的确认弹窗换成新语言，重启后仍是所选语言。框架的语言写入由替身承担，不触碰本机设置。
 */
func TestLanguageSwitchEndToEnd(t *testing.T) {
	var notify func(string)
	var tt *mygoui.Tester
	applied := ""
	wire := func(o *amberAppOptions) {
		o.OnLocaleChanged = func(fn func(string)) func() {
			notify = fn
			return func() {}
		}
		o.ApplyLanguage = func(lang domain.InterfaceLanguage) {
			applied = string(lang)
			if tt != nil {
				tt.SetLocale(applied)
				notify(applied)
			}
		}
	}
	env := newBatch4Env(t, wire)
	app, st := env.app, env.app.state
	env.startWindows()

	app.openPreferencesWindow()
	viewer, _ := app.ensureImageViewerWindow([]domain.ClipItem{{ID: 1, ContentType: domain.ContentTypeImage}}, 0)
	workshop, workshopState := app.ensureTextWorkshopWindow("draft", 0)
	recognition, _ := app.ensureOCRWindow()
	app.ensureQueueCapsuleController()
	app.queueCapsuleCtrl.Show()
	env.uiq.Drain()
	queue := env.overlays.created[len(env.overlays.created)-1]
	title := func(win window.NativeWindow) string { return win.(*fakeOverlayWindow).title() }

	tt = mygoui.NewTester(amberui.PreferencesView(st), 760, 1600)
	defer func() { mygoui.NewTester(func() {}, 1, 1).Close() }()
	tt.Frame()
	workshopState.CurrentText.Set("half-written draft")
	if err := tt.Click("English"); err != nil {
		t.Fatal(err)
	}
	env.uiq.Drain()
	tt.Frame()

	if applied != "en" || app.settingsSvc.InterfaceLanguage() != domain.InterfaceLanguageEn {
		t.Fatalf("语言没有保存并应用: %q", applied)
	}
	for _, c := range []struct {
		name string
		win  window.NativeWindow
		want string
	}{
		{"设置", app.prefsWin, "AmberClipper · Settings"}, {"看图", viewer, "AmberClipper · Image preview"},
		{"文本工坊", workshop, "AmberClipper · Text workshop"}, {"OCR", recognition, "AmberClipper · Text and QR code recognition"},
		{"顺序队列", queue, "AmberClipper · Paste queue"},
	} {
		if got := title(c.win); got != c.want {
			t.Errorf("%s窗口标题=%q 期望=%q", c.name, got, c.want)
		}
	}
	for _, item := range app.trayMgr.Menu().Items() {
		if i18ntest.HasChinese(item.Label) {
			t.Errorf("托盘残留中文: %q", item.Label)
		}
	}
	if st.SettingsTab.Peek() != amberui.SettingsTabGeneral || workshopState.CurrentText.Peek() != "half-written draft" {
		t.Error("切换语言不应改变所在分页与未保存的草稿")
	}
	i18ntest.AssertNoChinese(t, tt, "简体中文")

	st.RequestEmptyTrashFromSettings()
	tt.Frame()
	if !tt.HasExactText("Empty trash?") {
		t.Errorf("确认弹窗应为英文: %q", tt.Texts())
	}
	app.changeLanguage("zh-Hans")
	env.uiq.Drain()
	tt.Frame()
	if tt.HasExactText("Empty trash?") || title(app.prefsWin) != "AmberClipper · 偏好设置" {
		t.Error("已打开的确认弹窗与窗口标题应随语言更新")
	}
	app.changeLanguage("en")
	app.Close()

	dir := env.dataDir
	tt.Close()
	tt, applied = nil, ""
	again := newBatch4Env(t, func(o *amberAppOptions) { wire(o); o.DataDir = dir })
	again.startWindows()
	if applied != "en" {
		t.Errorf("重启后应用的语言=%q", applied)
	}
}
