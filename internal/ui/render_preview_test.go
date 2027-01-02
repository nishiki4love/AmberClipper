/**
 * @file internal/ui/render_preview_test.go
 * @description 受环境变量 AMBER_EXPORT_PREVIEWS 控制的四主题原生 GPU 视图视觉验收导出测试。
 * 用于在设计评审与像素级视觉还原验收阶段，调用 MyGo 真实 ui.Render 引擎输出 2x Retina PNG 对比图；
 * 常规 go test 运行时自动跳过，不产生磁盘写入或额外耗时。
 */
package ui

import (
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/window"
)

/**
 * previewPinboards 构造与 Stitch 设计稿一致的 3 个分组标签（加“全部历史”共 4 项）。
 */
func previewPinboards() []domain.Pinboard {
	return []domain.Pinboard{
		{ID: 1, Name: "常用片段", SortOrder: 1, IsSystem: true},
		{ID: 2, Name: "代码与色值", SortOrder: 2, IsSystem: true},
		{ID: 3, Name: "私密加密", SortOrder: 3, IsSystem: true, IsEncrypted: true},
	}
}

/**
 * previewItemsForTheme 构造对齐 Stitch 6 类卡片示例的测试条目集合。
 * @param now 基准时间。
 * @param colorHex 色值卡片主色 HEX。
 * @param colorTitle 色值卡片标题。
 * @param useTemplateCard6 为 true 时第 6 卡渲染动态模板卡片，否则渲染文件卡片。
 */
func previewItemsForTheme(now time.Time, colorHex, colorTitle string, useTemplateCard6 bool) []domain.ClipItem {
	exp := now.Add(82 * time.Second)
	card6 := domain.ClipItem{
		ID:           206,
		ContentType:  domain.ContentTypeFile,
		Title:        "design-tokens.json",
		ContentText:  "/Users/demo/Design/AmberClipper/design-tokens.json",
		SourceApp:    "访达",
		SourceType:   domain.SourceTypeSystemCopy,
		ByteSize:     4300,
		CreatedAt:    now,
		LastCopiedAt: now,
	}
	if useTemplateCard6 {
		card6 = domain.ClipItem{
			ID:           206,
			ContentType:  domain.ContentTypeTemplate,
			Title:        "周报模板 {{date}}",
			ContentText:  "周报模板 {{date}}\n本周已完成离线 OCR 引擎调优与无边框界面验收。",
			SourceApp:    "备忘录",
			SourceType:   domain.SourceTypeSystemCopy,
			CreatedAt:    now,
			LastCopiedAt: now,
		}
	}

	return []domain.ClipItem{
		{
			ID:                201,
			ContentType:       domain.ContentTypeImage,
			Title:             "登录页间距验收截图",
			SourceApp:         "本机截图",
			SourceType:        domain.SourceTypeLocalScreenshot,
			MediaOriginalPath: "/nonexistent/登录验收",
			ImageWidth:        1440,
			ImageHeight:       900,
			ByteSize:          184320,
			OCRText:           "alex@studio.design",
			CreatedAt:         now,
			LastCopiedAt:      now,
		},
		{
			ID:           202,
			ContentType:  domain.ContentTypeColor,
			Title:        colorTitle,
			ContentText:  colorHex,
			SourceApp:    "Figma",
			SourceType:   domain.SourceTypeSystemCopy,
			CharCount:    len(colorHex),
			CreatedAt:    now,
			LastCopiedAt: now,
		},
		{
			ID:           203,
			ContentType:  domain.ContentTypeCode,
			Title:        "OCR 队列防抖 Hook",
			ContentText:  "const useOcr = (ms) => {\n  let t = null;\n  return (fn) => {\n    t = setTimeout(fn, ms);\n  };\n};",
			SourceApp:    "VS Code",
			SourceType:   domain.SourceTypeSystemCopy,
			CharCount:    284,
			CreatedAt:    now,
			LastCopiedAt: now,
		},
		{
			ID:           204,
			ContentType:  domain.ContentTypeLink,
			Title:        "macOS Vision 离线 OCR 文档",
			ContentText:  "https://developer.apple.com/documentation/vision?utm_source=x&utm_medium=cpc&fbclid=99",
			RichHTML:     "macOS Vision 本地离线文本识别，支持中英文高精度提字。",
			SourceApp:    "Safari",
			SourceType:   domain.SourceTypeSystemCopy,
			CharCount:    92,
			CreatedAt:    now,
			LastCopiedAt: now,
		},
		{
			ID:           205,
			ContentType:  domain.ContentTypeSecret,
			Title:        "API Key（已遮挡）",
			ContentText:  "sk-live-94d8c27a9f",
			SourceApp:    "iTerm2",
			SourceType:   domain.SourceTypeSystemCopy,
			IsSecret:     true,
			ExpiresAt:    &exp,
			CharCount:    18,
			CreatedAt:    now,
			LastCopiedAt: now,
		},
		card6,
	}
}

/**
 * compositeOverBackdrop 将透明底的 MyGo 渲染结果叠加到模拟桌面背景色上并写入 PNG 文件。
 */
func compositeOverBackdrop(outPath string, fg *image.RGBA, bg color.RGBA) error {
	b := fg.Bounds()
	canvas := image.NewRGBA(b)
	draw.Draw(canvas, b, &image.Uniform{C: bg}, image.Point{}, draw.Src)
	draw.Draw(canvas, b, fg, b.Min, draw.Over)

	f, err := os.Create(outPath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return png.Encode(f, canvas)
}

/**
 * TestExportVisualPreviews 在指定 AMBER_EXPORT_PREVIEWS 目录时导出四套主题与关键交互态的高清渲染图。
 */
func TestExportVisualPreviews(t *testing.T) {
	outDir := os.Getenv("AMBER_EXPORT_PREVIEWS")
	if outDir == "" {
		t.Skip("未设置 AMBER_EXPORT_PREVIEWS，跳过视觉预览图导出")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("创建预览输出目录失败: %v", err)
	}

	now := time.Unix(1_700_000_000, 0)
	presets := []struct {
		file       string
		pack       domain.ThemePack
		dark       bool
		edge       window.DockEdge
		w, h       int
		backdrop   color.RGBA
		colorHex   string
		colorTitle string
		template6  bool
		queue      int
		expandFilt bool
		openPrefs  bool
	}{
		{
			file:       "01-warm-jade-center.png",
			pack:       domain.ThemePackAmber,
			dark:       false,
			edge:       window.DockCenter,
			w:          944,
			h:          656,
			backdrop:   color.RGBA{R: 0xEC, G: 0xE8, B: 0xE0, A: 0xFF},
			colorHex:   "#C98A2C",
			colorTitle: "香槟琥珀主色阶",
			queue:      3,
		},
		{
			file:       "02-smoked-amber-dock.png",
			pack:       domain.ThemePackAmber,
			dark:       true,
			edge:       window.DockBottom,
			w:          1248,
			h:          460,
			backdrop:   color.RGBA{R: 0x10, G: 0x13, B: 0x19, A: 0xFF},
			colorHex:   "#C98A2C",
			colorTitle: "香槟琥珀主色阶",
			queue:      3,
		},
		{
			file:       "03-ice-mist-center.png",
			pack:       domain.ThemePackCool,
			dark:       false,
			edge:       window.DockCenter,
			w:          944,
			h:          656,
			backdrop:   color.RGBA{R: 0xE5, G: 0xED, B: 0xF5, A: 0xFF},
			colorHex:   "#3B6E9C",
			colorTitle: "冰雾静蓝主色阶",
			template6:  true,
			queue:      3,
		},
		{
			file:       "04-pine-ink-center.png",
			pack:       domain.ThemePackCool,
			dark:       true,
			edge:       window.DockCenter,
			w:          944,
			h:          656,
			backdrop:   color.RGBA{R: 0x0E, G: 0x15, B: 0x12, A: 0xFF},
			colorHex:   "#7DA38E",
			colorTitle: "松墨鼠尾草主色阶",
			template6:  true,
			queue:      3,
		},
		{
			file:       "05-warm-jade-filters-expanded.png",
			pack:       domain.ThemePackAmber,
			dark:       false,
			edge:       window.DockCenter,
			w:          944,
			h:          708,
			backdrop:   color.RGBA{R: 0xEC, G: 0xE8, B: 0xE0, A: 0xFF},
			colorHex:   "#C98A2C",
			colorTitle: "香槟琥珀主色阶",
			expandFilt: true,
		},
		{
			file:       "06-settings-themes.png",
			pack:       domain.ThemePackAmber,
			dark:       false,
			edge:       window.DockCenter,
			w:          820,
			h:          600,
			backdrop:   color.RGBA{R: 0xEC, G: 0xE8, B: 0xE0, A: 0xFF},
			colorHex:   "#C98A2C",
			colorTitle: "香槟琥珀主色阶",
			openPrefs:  true,
		},
	}

	for _, p := range presets {
		st := NewPanelState(nil, Actions{})
		st.Now.Set(now)
		st.ApplyThemePreset(p.pack, p.dark)
		st.SetDockEdge(p.edge)
		st.SetPinboards(previewPinboards())
		st.SetTopSourceApps([]domain.SourceAppStat{
			{SourceApp: "Figma", Count: 18},
			{SourceApp: "VS Code", Count: 14},
			{SourceApp: "Safari", Count: 9},
		})
		items := previewItemsForTheme(now, p.colorHex, p.colorTitle, p.template6)
		st.SetItems(items, len(items))
		st.QueueCount.Set(p.queue)
		st.FilterBarExpanded.Set(p.expandFilt)
		if p.openPrefs {
			st.OpenSettings(SettingsTabGeneral)
		}

		img := mygoui.Render(PanelView(st), p.w, p.h, 2)
		if err := compositeOverBackdrop(filepath.Join(outDir, p.file), img, p.backdrop); err != nil {
			t.Fatalf("写出预览图 %s 失败: %v", p.file, err)
		}
	}
}
