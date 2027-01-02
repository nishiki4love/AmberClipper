package pin

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/i18ntest"
	"github.com/nishiki4love/AmberClipper/internal/theme"
)

/**
 * TestPinViewSwitchesLanguage 验证贴图显示期间切换语言后，划词条与便利贴的按钮、提示一并更新，用户内容保持不变。
 */
func TestPinViewSwitchesLanguage(t *testing.T) {
	expect := func(tt *ui.Tester, texts ...string) {
		t.Helper()
		tt.Frame()
		for _, text := range texts {
			if !tt.HasText(text) {
				t.Errorf("缺少 %q，当前为 %q", text, tt.Texts())
			}
		}
	}

	image := NewPinViewState(PinViewInit{PinID: "image", ContentType: domain.ContentTypeImage, Theme: theme.WarmJadeAmber})
	imageView := ui.NewTester(PinView(image, PinViewActions{OnCopyText: func(string) {}}), 420, 240)
	defer imageView.Close()
	image.OCRSelectMode.Set(true)
	expect(imageView, "未识别到文字", "退出划词")
	i18ntest.Switch(t, imageView, "en")
	expect(imageView, "No text found", "Exit selection")
	image.OCRBlocks.Set([]domain.OCRTextBlock{{Text: "Amber", Bounds: domain.Rect{X: 0.1, Y: 0.1, Width: 0.3, Height: 0.1}}})
	expect(imageView, "Click or drag to select text")
	image.OCRSelectedIndices.Set([]int{0})
	expect(imageView, "Copy selected (1)")
	if err := imageView.Click("Copy selected text"); err != nil {
		t.Fatal(err)
	}
	expect(imageView, "Selected text copied")
	image.OCRSelectMode.Set(false)
	image.ClickThrough.Set(true)
	expect(imageView, "Click-through")
	i18ntest.AssertNoChinese(t, imageView)
	assertNoReactiveLeaks(t, imageView)

	color := NewPinViewState(PinViewInit{
		PinID: "color", ContentType: domain.ContentTypeColor, Title: "品牌色", ContentText: "#C98A2C", SourceApp: "Figma",
		Theme: theme.WarmJadeAmber,
	})
	colorView := ui.NewTester(PinView(color, PinViewActions{OnCopyText: func(string) {}}), 280, 180)
	defer colorView.Close()
	i18ntest.Switch(t, colorView, "en")
	if err := colorView.Click("Copy HEX"); err != nil {
		t.Fatal(err)
	}
	expect(colorView, "Copied HEX")
	i18ntest.AssertNoChinese(t, colorView, "品牌色")
	colorView.SetLocale("zh-Hans")
	colorView.Frame()
	if _, ok := colorView.AccessNamed("复制 RGB"); !ok {
		t.Error("切回中文后应恢复按钮名称")
	}
	assertNoReactiveLeaks(t, colorView)
}
