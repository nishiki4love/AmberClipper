package pin

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/i18ntest"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * TestPinToolbarFitsEverySize 验证悬停微条的按钮在任何贴图尺寸与语言下都完整可见、可点，关闭始终保留。
 */
func TestPinToolbarFitsEverySize(t *testing.T) {
	for _, content := range []domain.ContentType{domain.ContentTypeImage, domain.ContentTypeText} {
		for _, size := range [][3]int{{480, 300, 5}, {340, 220, 5}, {240, 160, 5}, {150, 100, 5}, {90, 90, 5}, {60, 120, 1}, {48, 40, 1}} {
			w, h, want := float32(size[0]), float32(size[1]), size[2]
			if content != domain.ContentTypeImage && want == 5 {
				want = 3
			}
			closed := 0
			st := NewPinViewState(PinViewInit{PinID: "p", ContentType: content, ContentText: "Ada", Theme: theme.WarmJadeAmber})
			tt := ui.NewTester(PinView(st, PinViewActions{OnClose: func() { closed++ }, OnCopy: func() {}, OnEdit: func() {}}), w, h)
			st.Hovered.Set(true)
			for _, lang := range []string{"zh-Hans", "en", "zh-Hans"} {
				if lang == "en" {
					i18ntest.Switch(t, tt, lang)
				} else {
					tt.SetLocale(lang)
				}
				tt.Frame()
				label := fmt.Sprintf("%s %s %.0f×%.0f", content, lang, w, h)
				names := map[string]bool{}
				var bar ui.AccessInfo
				for _, a := range tt.AccessAll() {
					if a.Name == locales.ToolsPinToolbarLabel() {
						bar = a
					}
				}
				for _, a := range tt.AccessAll() {
					if a.Role != ui.RoleButton || a.ParentID != bar.ID {
						continue
					}
					names[a.Name] = true
					if b := a.UnclippedBounds; b.X < 0 || b.Y < 0 || b.X+b.W > w || b.Y+b.H > h || b.W == 0 {
						t.Errorf("%s: %q 位于 %v，被窗口裁切", label, a.Name, b)
					}
				}
				enough := len(names) == want || want == 1 && len(names) >= 1
				if !enough || !names[locales.CommonClose()] {
					t.Errorf("%s: 按钮为 %v，期望 %d 个并包含关闭", label, names, want)
				}
			}
			if w == 480 && !tt.HasExactText("关闭") {
				t.Errorf("宽度足够时应显示文字按钮，当前为 %q", tt.Texts())
			}
			if err := tt.Click("关闭"); err != nil || closed != 1 {
				t.Errorf("%.0f×%.0f: 点击关闭 err=%v，次数 %d", w, h, err, closed)
			}
			assertNoReactiveLeaks(t, tt)
			tt.Close()
		}
	}

	// 划词状态下提示与按钮较长，窄贴图也要能退出。
	st := NewPinViewState(PinViewInit{PinID: "p", ContentType: domain.ContentTypeImage, Theme: theme.WarmJadeAmber})
	tt := ui.NewTester(PinView(st, PinViewActions{}), 180, 120)
	defer tt.Close()
	st.OCRBlocks.Set([]domain.OCRTextBlock{{Text: "Amber", Bounds: domain.Rect{X: 0.1, Y: 0.1, Width: 0.3, Height: 0.1}}})
	st.OCRSelectMode.Set(true)
	i18ntest.Switch(t, tt, "en")
	tt.Frame()
	if a, ok := tt.AccessNamed("Exit selection"); !ok || a.UnclippedBounds.X < 0 || a.UnclippedBounds.X+a.UnclippedBounds.W > 180 || a.UnclippedBounds.Y < 0 {
		t.Errorf("退出划词按钮位于 %v，被窗口裁切", a.UnclippedBounds)
	}
}

/** TestPinTitleLocalizesFileSummary 验证多文件条目贴到桌面时，标题随界面语言显示。 */
func TestPinTitleLocalizesFileSummary(t *testing.T) {
	i18ntest.Use(t, "en")
	var title string
	rec := &mockWindowRecorder{}
	mgr := NewManager(Options{WindowFactory: func(opts mygo.WindowOptions) NativeWindow {
		title = opts.Title
		return rec.factory(opts)
	}})
	defer mgr.CloseAll()
	_, err := mgr.PinClipItem(t.Context(), domain.ClipItem{
		ID: 1, ContentType: domain.ContentTypeFile, Title: "a.txt 等 3 项", ContentText: "/tmp/a.txt\n/tmp/b.txt\n/tmp/c.txt",
	}, domain.PinWindowOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if title != "a.txt and others (3 items)" {
		t.Errorf("贴图标题为 %q", title)
	}
}
