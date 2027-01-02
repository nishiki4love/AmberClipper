package domain

import (
	"testing"

	"github.com/nishiki4love/AmberClipper/internal/i18ntest"
)

/**
 * TestDisplayNamesFollowLanguage 验证系统分组与自动标题只在展示时换语言：中文逐字不变，用户改过名或自拟的内容原样保留。
 */
func TestDisplayNamesFollowLanguage(t *testing.T) {
	image := func(title string, source SourceType) ClipItem {
		return ClipItem{ContentType: ContentTypeImage, SourceType: source, Title: title}
	}
	shot, copied := SourceTypeLocalScreenshot, SourceTypeSystemCopy
	boards := []struct {
		board Pinboard
		en    string
	}{
		{Pinboard{Name: "常用片段", IsSystem: true}, "Snippets"},
		{Pinboard{Name: "网页书签", IsSystem: true}, "Bookmarks"},
		{Pinboard{Name: "代码与色值", IsSystem: true}, "Code & colors"},
		{Pinboard{Name: "我的片段", IsSystem: true}, "我的片段"},
		{Pinboard{Name: "常用片段"}, "常用片段"},
	}
	titles := []struct {
		item ClipItem
		en   string
	}{
		{image("截图 800×600", shot), "Screenshot 800×600"},
		{image("长截图 800×12000", shot), "Scrolling capture 800×12000"},
		{image("图片 1×2", copied), "Image 1×2"},
		{image("图片", copied), "Image"},
		{image("拼图 · 1 张", shot), "Collage · 1 image"},
		{image("拼图 · 3 张", shot), "Collage · 3 images"},
		{image("截图 800×600（已标注）", shot), "Screenshot 800×600 (annotated)"},
		{image("发票（已标注）", shot), "发票 (annotated)"},
		{image("发票（已标注）", copied), "发票（已标注）"},
		{image("截图 800×600 草稿", shot), "截图 800×600 草稿"},
		{ClipItem{ContentType: ContentTypeText, Title: "截图 800×600"}, "截图 800×600"},
		{ClipItem{ContentType: ContentTypeSecret, Title: "API 密钥 · sk-****"}, "API key · sk-****"},
		{ClipItem{ContentType: ContentTypeSecret, Title: "家里 · 门锁"}, "家里 · 门锁"},
		{ClipItem{ContentType: ContentTypeText, Title: "分组「发票」的另一版本", ContentText: "发票\n{}"}, "Another version of group “发票”"},
		{ClipItem{ContentType: ContentTypeText, Title: "分组「发票」的另一版本", ContentText: "随手记"}, "分组「发票」的另一版本"},
		{ClipItem{ContentType: ContentTypeText, Title: "分组「网页书签」的另一版本", ContentText: "网页书签\n{}"}, "Another version of group “Bookmarks”"},
		{ClipItem{ContentType: ContentTypeFile, Title: "a.txt 等 3 项", ContentText: "/a.txt\n/b.txt\n\n/c.txt\n"}, "a.txt and others (3 items)"},
		{ClipItem{ContentType: ContentTypeFolder, Title: "src 等 2 项", ContentText: "/src\n/doc"}, "src and others (2 items)"},
		{ClipItem{ContentType: ContentTypeFile, Title: "a.txt 等 3 项", ContentText: "/a.txt\n/b.txt"}, "a.txt 等 3 项"},
		{ClipItem{ContentType: ContentTypeText, Title: "a.txt 等 2 项", ContentText: "/a.txt\n/b.txt"}, "a.txt 等 2 项"},
		{image("截图 800×600（已标注）", ""), "Screenshot 800×600 (annotated)"},
		{image("发票（已标注）", ""), "发票（已标注）"},
		{ClipItem{ContentType: ContentTypeImage}, ""},
	}
	check := func(lang string) {
		i18ntest.Use(t, lang)
		for _, c := range boards {
			want := c.board.Name
			if lang == "en" {
				want = c.en
			}
			if got := c.board.DisplayName(); got != want {
				t.Errorf("%s 分组 %q 显示为 %q，期望 %q", lang, c.board.Name, got, want)
			}
		}
		for _, c := range titles {
			want := c.item.Title
			if lang == "en" {
				want = c.en
			}
			if got := c.item.DisplayTitle(); got != want {
				t.Errorf("%s 标题 %q 显示为 %q，期望 %q", lang, c.item.Title, got, want)
			}
		}
	}
	check("zh-Hans")
	check("en")
}

/**
 * TestEnumLabelsInEnglish 验证全部枚举标签都有英文，包括无法识别的取值。
 */
func TestEnumLabelsInEnglish(t *testing.T) {
	i18ntest.Use(t, "en")
	labels := map[string]string{}
	add := func(kind string, label func() string) {
		got := label()
		if got == "" || i18ntest.HasChinese(got) {
			t.Errorf("%s 的英文标签为 %q", kind, got)
		}
		labels[kind] = got
	}
	for _, v := range append(AllContentTypes(), "?") {
		add("type."+string(v), v.Label)
	}
	for _, v := range []SourceType{SourceTypeLocalScreenshot, SourceTypeSystemCopy, "?"} {
		add("source."+string(v), v.Label)
	}
	for _, v := range []ImageFormat{ImageFormatPNG, ImageFormatJPG, "?"} {
		add("format."+string(v), v.Label)
	}
	for _, v := range []ManualSaveMode{ManualSaveFixedDir, ManualSaveAskEachTime, "?"} {
		add("save."+string(v), v.Label)
	}
	for _, v := range []WindowCaptureMode{WindowCaptureModeRect, WindowCaptureModeWindowShadow, "?"} {
		add("window."+string(v), v.Label)
	}
	for _, v := range []ScrollCaptureState{
		ScrollCaptureStateIdle, ScrollCaptureStateAutoRunning, ScrollCaptureStateManualRunning, ScrollCaptureStatePaused,
		ScrollCaptureStateGapWarning, ScrollCaptureStateCompleted, ScrollCaptureStateCanceled, "?",
	} {
		add("scroll."+string(v), v.Label)
	}
	for _, v := range []PasteQueueOrder{PasteQueueOrderFIFO, PasteQueueOrderLIFO, "?"} {
		add("order."+string(v), v.Label)
	}
	for _, v := range []PasteQueueSuffixKey{PasteQueueSuffixNone, PasteQueueSuffixTab, PasteQueueSuffixEnter, "?"} {
		add("suffix."+string(v), v.Label)
	}
	for _, v := range []QueueSplitDelimiter{QueueSplitNewline, QueueSplitComma, QueueSplitTab, "?"} {
		add("split."+string(v), v.Label)
	}
	for _, v := range []RuleMatchMode{RuleMatchAll, RuleMatchAny, "?"} {
		add("match."+string(v), v.Label)
	}
	for _, v := range []RuleField{RuleFieldContentType, RuleFieldSourceApp, RuleFieldDomain, RuleFieldRegex, RuleFieldCharCount, "?"} {
		add("field."+string(v), v.Label)
	}
	for _, v := range []RuleOperator{RuleOpIn, RuleOpEq, RuleOpContains, RuleOpMatches, RuleOpGTE, RuleOpLTE, RuleOpBetween, "?"} {
		add("op."+string(v), v.Label)
	}
	for _, v := range []OCREngine{OCREngineAppleVision, OCREngineLocalONNX, "?"} {
		add("ocr."+string(v), v.Label)
	}
	for key, want := range map[string]string{"type.secret": "Secret", "source.local_screenshot": "Screenshot", "type.?": "Unknown"} {
		if labels[key] != want {
			t.Errorf("%s = %q，期望 %q", key, labels[key], want)
		}
	}
}
