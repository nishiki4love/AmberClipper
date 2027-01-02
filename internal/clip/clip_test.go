package clip

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/privacy"
	"github.com/nishiki4love/AmberClipper/internal/settings"
	"github.com/nishiki4love/AmberClipper/modules/macbridge"
)

/**
 * memoryClipRepo 是面向单元测试的线程安全内存 domain.ClipRepository 实现，
 * 完整支持哈希去重、排序检索、系统预置分组与清理操作。
 */
type memoryClipRepo struct {
	mu          sync.RWMutex
	nextID      int64
	items       map[int64]domain.ClipItem
	pinboards   []domain.Pinboard
	upsertCalls int
}

var _ domain.ClipRepository = (*memoryClipRepo)(nil)

func newMemoryClipRepo() *memoryClipRepo {
	now := time.Now()
	return &memoryClipRepo{
		nextID: 1,
		items:  make(map[int64]domain.ClipItem),
		pinboards: []domain.Pinboard{
			{ID: 1, Name: "常用片段", ColorToken: "champagne", SortOrder: 1, IsSystem: true, CreatedAt: now, UpdatedAt: now},
			{ID: 2, Name: SystemPinboardBookmarks, ColorToken: "ice", SortOrder: 2, IsSystem: true, CreatedAt: now, UpdatedAt: now},
			{ID: 3, Name: SystemPinboardCodeColor, ColorToken: "sage", SortOrder: 3, IsSystem: true, CreatedAt: now, UpdatedAt: now},
		},
	}
}

func (r *memoryClipRepo) Create(_ context.Context, item *domain.ClipItem) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	item.ID = r.nextID
	r.nextID++
	r.items[item.ID] = *item
	return nil
}

func (r *memoryClipRepo) GetByID(_ context.Context, id int64) (*domain.ClipItem, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	it, ok := r.items[id]
	if !ok {
		return nil, domain.ErrNotFound
	}
	copyIt := it
	return &copyIt, nil
}

func (r *memoryClipRepo) Update(_ context.Context, item *domain.ClipItem) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.items[item.ID]; !ok {
		return domain.ErrNotFound
	}
	r.items[item.ID] = *item
	return nil
}

func (r *memoryClipRepo) UpdateTitle(_ context.Context, id int64, title string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	it, ok := r.items[id]
	if !ok {
		return domain.ErrNotFound
	}
	it.Title = title
	r.items[id] = it
	return nil
}

func (r *memoryClipRepo) UpdateIfMatch(
	_ context.Context, id int64, match func(domain.ClipItem) bool, edit func(*domain.ClipItem),
) (*domain.ClipItem, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	it, ok := r.items[id]
	if !ok || it.DeletedAt != nil {
		return nil, domain.ErrNotFound
	}
	if !match(it) {
		return nil, domain.ErrItemChanged
	}
	edit(&it)
	r.items[id] = it
	return &it, nil
}

func (r *memoryClipRepo) UpdateOCRText(_ context.Context, id int64, ocrText string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	it, ok := r.items[id]
	if !ok {
		return domain.ErrNotFound
	}
	it.OCRText = ocrText
	r.items[id] = it
	return nil
}

func (r *memoryClipRepo) SetPinned(_ context.Context, id int64, pinned bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	it, ok := r.items[id]
	if !ok {
		return domain.ErrNotFound
	}
	it.IsPinned = pinned
	r.items[id] = it
	return nil
}

func (r *memoryClipRepo) AssignPinboard(_ context.Context, id int64, pinboardID *int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	it, ok := r.items[id]
	if !ok {
		return domain.ErrNotFound
	}
	it.PinboardID = pinboardID
	r.items[id] = it
	return nil
}

func (r *memoryClipRepo) FindByHash(_ context.Context, contentHash string) (*domain.ClipItem, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, it := range r.items {
		if it.DeletedAt == nil && it.ContentHash == contentHash {
			copyIt := it
			return &copyIt, nil
		}
	}
	return nil, domain.ErrNotFound
}

func (r *memoryClipRepo) UpsertByHash(_ context.Context, item *domain.ClipItem) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.upsertCalls++
	for id, existing := range r.items {
		if existing.DeletedAt == nil && existing.ContentHash == item.ContentHash {
			existing.LastCopiedAt = item.LastCopiedAt
			if item.SourceApp != "" {
				existing.SourceApp = item.SourceApp
			}
			if item.SourceBundleID != "" {
				existing.SourceBundleID = item.SourceBundleID
			}
			r.items[id] = existing
			*item = existing
			return true, nil
		}
	}
	item.ID = r.nextID
	r.nextID++
	r.items[item.ID] = *item
	return false, nil
}

func (r *memoryClipRepo) Search(_ context.Context, query domain.SearchQuery) (domain.SearchResult, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	list := make([]domain.ClipItem, 0, len(r.items))
	for _, it := range r.items {
		if !query.IncludeDeleted && it.DeletedAt != nil {
			continue
		}
		list = append(list, it)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].IsPinned != list[j].IsPinned {
			return list[i].IsPinned
		}
		if !list[i].LastCopiedAt.Equal(list[j].LastCopiedAt) {
			return list[i].LastCopiedAt.After(list[j].LastCopiedAt)
		}
		return list[i].ID > list[j].ID
	})
	total := len(list)
	start := query.Offset
	if start > total {
		start = total
	}
	end := total
	if query.Limit > 0 && start+query.Limit < end {
		end = start + query.Limit
	}
	return domain.SearchResult{
		Items:   slices.Clone(list[start:end]),
		Total:   total,
		HasMore: end < total,
	}, nil
}

func (r *memoryClipRepo) LocateHistoryIndex(_ context.Context, id int64) (int, error) {
	res, _ := r.Search(context.Background(), domain.SearchQuery{})
	for i, it := range res.Items {
		if it.ID == id {
			return i, nil
		}
	}
	return -1, domain.ErrNotFound
}

func (r *memoryClipRepo) SoftDelete(_ context.Context, ids []int64, deletedAt time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, id := range ids {
		if it, ok := r.items[id]; ok {
			t := deletedAt
			it.DeletedAt = &t
			r.items[id] = it
		}
	}
	return nil
}

func (r *memoryClipRepo) Restore(_ context.Context, ids []int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, id := range ids {
		if it, ok := r.items[id]; ok {
			it.DeletedAt = nil
			r.items[id] = it
		}
	}
	return nil
}

func (r *memoryClipRepo) HardDelete(_ context.Context, ids []int64) (domain.CleanupResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var res domain.CleanupResult
	for _, id := range ids {
		if _, ok := r.items[id]; ok {
			delete(r.items, id)
			res.DeletedIDs = append(res.DeletedIDs, id)
			res.Count++
		}
	}
	return res, nil
}

func (r *memoryClipRepo) ClearUnpinned(_ context.Context, deletedAt time.Time) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	count := 0
	for id, it := range r.items {
		if it.DeletedAt == nil && !it.IsProtected() {
			t := deletedAt
			it.DeletedAt = &t
			r.items[id] = it
			count++
		}
	}
	return count, nil
}

func (r *memoryClipRepo) EmptyTrash(_ context.Context) (domain.CleanupResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var res domain.CleanupResult
	for id, it := range r.items {
		if it.DeletedAt != nil {
			delete(r.items, id)
			res.DeletedIDs = append(res.DeletedIDs, id)
			res.Count++
		}
	}
	return res, nil
}

func (r *memoryClipRepo) CountTrash(_ context.Context) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var count int64
	for _, it := range r.items {
		if it.DeletedAt != nil {
			count++
		}
	}
	return count, nil
}

func (r *memoryClipRepo) PurgeExpiredSecrets(_ context.Context, now time.Time) (domain.CleanupResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var res domain.CleanupResult
	for id, it := range r.items {
		if it.IsSecret && it.IsExpired(now) {
			delete(r.items, id)
			res.DeletedIDs = append(res.DeletedIDs, id)
			res.Count++
		}
	}
	return res, nil
}

func (r *memoryClipRepo) PurgeExpiredTrash(_ context.Context, cutoff time.Time) (domain.CleanupResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var res domain.CleanupResult
	for id, it := range r.items {
		if it.DeletedAt != nil && !it.DeletedAt.After(cutoff) {
			delete(r.items, id)
			res.DeletedIDs = append(res.DeletedIDs, id)
			res.Count++
		}
	}
	return res, nil
}

func (r *memoryClipRepo) EnforceRetention(_ context.Context, _ domain.RetentionCount, _ domain.RetentionDays, _ time.Time) (domain.CleanupResult, error) {
	return domain.CleanupResult{}, nil
}

func (r *memoryClipRepo) ListPinboards(_ context.Context) ([]domain.Pinboard, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return slices.Clone(r.pinboards), nil
}

func (r *memoryClipRepo) GetPinboard(_ context.Context, id int64) (*domain.Pinboard, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, b := range r.pinboards {
		if b.ID == id {
			copyB := b
			return &copyB, nil
		}
	}
	return nil, domain.ErrNotFound
}

func (r *memoryClipRepo) CreatePinboard(_ context.Context, board *domain.Pinboard) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	board.ID = int64(len(r.pinboards) + 1)
	r.pinboards = append(r.pinboards, *board)
	return nil
}

func (r *memoryClipRepo) UpdatePinboard(_ context.Context, board *domain.Pinboard) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, b := range r.pinboards {
		if b.ID == board.ID {
			r.pinboards[i] = *board
			return nil
		}
	}
	return domain.ErrNotFound
}

func (r *memoryClipRepo) DeletePinboard(_ context.Context, id int64, _ bool, _ time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, b := range r.pinboards {
		if b.ID == id {
			if b.IsSystem {
				return domain.ErrSystemPinboardProtected
			}
			r.pinboards = append(r.pinboards[:i], r.pinboards[i+1:]...)
			return nil
		}
	}
	return domain.ErrNotFound
}

func (r *memoryClipRepo) TopSourceApps(_ context.Context, _ int) ([]domain.SourceAppStat, error) {
	return nil, nil
}

func (r *memoryClipRepo) count() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.items)
}

/**
 * makeTestPNG 生成指定尺寸与纯色填充的合法 PNG 字节流，供图片分类与粘贴测试使用。
 */
func makeTestPNG(t *testing.T, w, h int, col color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, col)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

/**
 * TestClassifierAllTenContentTypes 验证 10 类内容自动分类器的全覆盖识别、语言推断与标题生成。
 */
func TestClassifierAllTenContentTypes(t *testing.T) {
	tmpDir := t.TempDir()
	sampleFile := filepath.Join(tmpDir, "design-tokens.json")
	if err := os.WriteFile(sampleFile, []byte(`{"theme":"amber"}`), 0o600); err != nil {
		t.Fatalf("write sample file: %v", err)
	}
	sampleDir := filepath.Join(tmpDir, "screenshots")
	if err := os.Mkdir(sampleDir, 0o700); err != nil {
		t.Fatalf("mkdir sample dir: %v", err)
	}
	pngBytes := makeTestPNG(t, 120, 80, color.RGBA{R: 201, G: 138, B: 44, A: 255})

	cases := []struct {
		name     string
		snap     macbridge.PasteboardSnapshot
		wantType domain.ContentType
		check    func(t *testing.T, cls Classification)
	}{
		{
			name:     "1_敏感凭证",
			snap:     macbridge.PasteboardSnapshot{Text: "sk-live-1234567890abcdef7a9f"},
			wantType: domain.ContentTypeSecret,
			check: func(t *testing.T, cls Classification) {
				if cls.SecretMatch == nil || cls.SecretMatch.Kind != privacy.SecretKindAPIKey {
					t.Fatalf("expected API key match, got %+v", cls.SecretMatch)
				}
				if strings.Contains(cls.Title, "1234567890") {
					t.Fatalf("secret title must be masked, got %q", cls.Title)
				}
			},
		},
		{
			name:     "2_图片与尺寸标题",
			snap:     macbridge.PasteboardSnapshot{ImagePNG: pngBytes},
			wantType: domain.ContentTypeImage,
			check: func(t *testing.T, cls Classification) {
				if cls.ImageWidth != 120 || cls.ImageHeight != 80 {
					t.Fatalf("expected 120x80, got %dx%d", cls.ImageWidth, cls.ImageHeight)
				}
				if cls.Title != "图片 120×80" {
					t.Fatalf("unexpected image title %q", cls.Title)
				}
			},
		},
		{
			name:     "3_本地文件夹",
			snap:     macbridge.PasteboardSnapshot{FileURLs: []string{sampleDir}},
			wantType: domain.ContentTypeFolder,
			check: func(t *testing.T, cls Classification) {
				if cls.Title != "screenshots" {
					t.Fatalf("unexpected folder title %q", cls.Title)
				}
			},
		},
		{
			name:     "4_本地文件",
			snap:     macbridge.PasteboardSnapshot{FileURLs: []string{sampleFile}},
			wantType: domain.ContentTypeFile,
			check: func(t *testing.T, cls Classification) {
				if cls.Title != "design-tokens.json" {
					t.Fatalf("unexpected file title %q", cls.Title)
				}
			},
		},
		{
			name:     "5_动态模板",
			snap:     macbridge.PasteboardSnapshot{Text: "周报 {{date}} - {{input:项目|AmberClipper}} ({{uuid}})"},
			wantType: domain.ContentTypeTemplate,
			check: func(t *testing.T, cls Classification) {
				if len(cls.TemplateVars) != 3 {
					t.Fatalf("expected 3 template vars, got %v", cls.TemplateVars)
				}
			},
		},
		{
			name:     "6_色值OKLCH",
			snap:     macbridge.PasteboardSnapshot{Text: "oklch(0.67 0.13 72)"},
			wantType: domain.ContentTypeColor,
			check: func(t *testing.T, cls Classification) {
				if cls.Color == nil || !strings.HasPrefix(cls.Title, "#") {
					t.Fatalf("expected parsed color & hex title, got %+v", cls)
				}
			},
		},
		{
			name:     "7_链接与域名标题",
			snap:     macbridge.PasteboardSnapshot{Text: "https://developer.apple.com/documentation/vision?utm_source=x&id=42"},
			wantType: domain.ContentTypeLink,
			check: func(t *testing.T, cls Classification) {
				if cls.Title != "developer.apple.com" {
					t.Fatalf("expected domain title, got %q", cls.Title)
				}
				if cls.RemovedTrackers != 1 || cls.CleanURL != "https://developer.apple.com/documentation/vision?id=42" {
					t.Fatalf("unexpected clean url result: %+v", cls)
				}
			},
		},
		{
			name: "8_Go代码与语言推断",
			snap: macbridge.PasteboardSnapshot{
				Text: "package main\n\nfunc main() {\n\tmsg := \"hello\"\n\tfmt.Println(msg)\n}",
			},
			wantType: domain.ContentTypeCode,
			check: func(t *testing.T, cls Classification) {
				if cls.Language != "Go" {
					t.Fatalf("expected Go language, got %q", cls.Language)
				}
			},
		},
		{
			name: "9_富文本",
			snap: macbridge.PasteboardSnapshot{
				Text: "AmberClipper 无边框毛玻璃设计规范",
				HTML: "<p><strong>AmberClipper</strong> 无边框毛玻璃设计规范</p>",
			},
			wantType: domain.ContentTypeRichText,
			check: func(t *testing.T, cls Classification) {
				if cls.Title == "" {
					t.Fatalf("expected non-empty richtext title")
				}
			},
		},
		{
			name:     "10_普通纯文本",
			snap:     macbridge.PasteboardSnapshot{Text: "今天下午三点评审剪贴板交互方案"},
			wantType: domain.ContentTypeText,
			check: func(t *testing.T, cls Classification) {
				if cls.Title != "今天下午三点评审剪贴板交互方案" {
					t.Fatalf("unexpected text title %q", cls.Title)
				}
			},
		},
	}

	seenTypes := make(map[domain.ContentType]bool)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cls := Classify(tc.snap)
			if cls.ContentType != tc.wantType {
				t.Fatalf("expected type %q, got %q (cls=%+v)", tc.wantType, cls.ContentType, cls)
			}
			seenTypes[cls.ContentType] = true
			if tc.check != nil {
				tc.check(t, cls)
			}
		})
	}

	for _, ct := range domain.AllContentTypes() {
		if !seenTypes[ct] {
			t.Fatalf("missing test coverage for content type %q", ct)
		}
	}

	// 额外覆盖多语种代码推断（TypeScript / Python / SQL / JSON / Shell）
	langCases := []struct {
		lang string
		code string
	}{
		{"TypeScript", "export interface ClipCard {\n  id: number;\n  title: string;\n}\nconst render = (c: ClipCard) => console.log(c.title);"},
		{"Python", "from pathlib import Path\n\ndef load_tokens(path: str) -> dict:\n    return {}"},
		{"SQL", "SELECT id, title FROM clip_items WHERE deleted_at IS NULL ORDER BY last_copied_at DESC;"},
		{"JSON", `{"name":"AmberClipper","version":"0.1.0","offline":true}`},
		{"Shell", "git status --short && go test -race ./internal/clip/..."},
	}
	for _, lc := range langCases {
		lang, ok := DetectCodeLanguage(lc.code)
		if !ok || lang != lc.lang {
			t.Fatalf("expected language %q, got (%q, %v)", lc.lang, lang, ok)
		}
	}
}

/**
 * TestColorConversionsScaleAndWCAGContrast 验证 HEX / RGB / HSL / OKLCH 四格式解析互转、
 * 5 级明暗色阶单调递增递减规律以及 WCAG 2.1 黑白文字对比度计算精度。
 */
func TestColorConversionsScaleAndWCAGContrast(t *testing.T) {
	// 以 DESIGN.md 2.3 节暖玉琥珀主色 #C98A2C 为基准校验四格式互转
	amber, err := ParseColor("#C98A2C")
	if err != nil {
		t.Fatalf("ParseColor hex: %v", err)
	}
	if amber.R != 201 || amber.G != 138 || amber.B != 44 {
		t.Fatalf("unexpected RGB for #C98A2C: %+v", amber)
	}
	if amber.Hex() != "#C98A2C" {
		t.Fatalf("unexpected Hex(): %q", amber.Hex())
	}
	if amber.RGBString() != "rgb(201, 138, 44)" {
		t.Fatalf("unexpected RGBString(): %q", amber.RGBString())
	}

	// RGB -> ColorValue
	fromRGB, err := ParseColor(amber.RGBString())
	if err != nil || fromRGB.Hex() != amber.Hex() {
		t.Fatalf("RGB round-trip failed: %+v err=%v", fromRGB, err)
	}

	// RGBA 与现代空格斜杠语法
	semi, err := ParseColor("rgba(201, 138, 44, 0.5)")
	if err != nil || math.Abs(semi.A-0.5) > 0.01 {
		t.Fatalf("RGBA parse failed: %+v err=%v", semi, err)
	}
	modernRGB, err := ParseColor("rgb(201 138 44 / 50%)")
	if err != nil || modernRGB.R != 201 || math.Abs(modernRGB.A-0.5) > 0.01 {
		t.Fatalf("modern RGB parse failed: %+v err=%v", modernRGB, err)
	}

	// HSL 往返误差应在 2 个通道值以内
	hslStr := amber.HSLString()
	fromHSL, err := ParseColor(hslStr)
	if err != nil {
		t.Fatalf("ParseColor(%q): %v", hslStr, err)
	}
	if absDiff(fromHSL.R, amber.R) > 3 || absDiff(fromHSL.G, amber.G) > 3 || absDiff(fromHSL.B, amber.B) > 3 {
		t.Fatalf("HSL round-trip drifted too far: %s -> %+v vs %+v", hslStr, fromHSL, amber)
	}

	// OKLCH 转换应与 DESIGN.md 标注 oklch(0.67 0.13 72) 一致并支持往返解析
	oklch := amber.ToOKLCH()
	if math.Abs(oklch.L-0.67) > 0.02 || math.Abs(oklch.C-0.13) > 0.02 || math.Abs(oklch.H-72) > 3 {
		t.Fatalf("unexpected OKLCH for #C98A2C: %+v", oklch)
	}
	oklchStr := amber.OKLCHString()
	fromOKLCH, err := ParseColor(oklchStr)
	if err != nil {
		t.Fatalf("ParseColor(%q): %v", oklchStr, err)
	}
	if absDiff(fromOKLCH.R, amber.R) > 6 || absDiff(fromOKLCH.G, amber.G) > 6 || absDiff(fromOKLCH.B, amber.B) > 6 {
		t.Fatalf("OKLCH round-trip drifted too far: %s -> %+v vs %+v", oklchStr, fromOKLCH, amber)
	}

	// 5 级明暗色阶（100 / 300 / 500 / 700 / 900）亮度应严格单调递减，500 级精确等于原色
	analysis, err := InspectColor("#C98A2C")
	if err != nil {
		t.Fatalf("InspectColor: %v", err)
	}
	wantSteps := []int{100, 300, 500, 700, 900}
	if len(analysis.Scale) != 5 {
		t.Fatalf("expected 5 scale stops, got %d", len(analysis.Scale))
	}
	prevL := 2.0
	for i, stop := range analysis.Scale {
		if stop.Step != wantSteps[i] {
			t.Fatalf("stop[%d] step got %d want %d", i, stop.Step, wantSteps[i])
		}
		if stop.Step == 500 && stop.Hex != "#C98A2C" {
			t.Fatalf("expected step 500 to preserve exact input #C98A2C, got %s", stop.Hex)
		}
		curL := stop.Color.ToOKLCH().L
		if curL >= prevL {
			t.Fatalf("scale lightness not strictly decreasing at step %d: cur=%.4f prev=%.4f", stop.Step, curL, prevL)
		}
		prevL = curL
	}

	// WCAG 2.1 对比度：#C98A2C 上纯黑约 7.16:1 (AAA)，纯白约 2.93:1 (Fail)
	c := analysis.Contrast
	if c.RecommendedTextHex != "#000000" {
		t.Fatalf("expected black text recommendation on #C98A2C, got %s", c.RecommendedTextHex)
	}
	if !c.BlackAA || !c.BlackAAA || c.WhiteAA {
		t.Fatalf("unexpected WCAG flags on #C98A2C: %+v", c)
	}
	if math.Abs(c.OnBlack-7.16) > 0.1 || math.Abs(c.OnWhite-2.93) > 0.1 {
		t.Fatalf("unexpected WCAG ratios on #C98A2C: black=%.2f white=%.2f", c.OnBlack, c.OnWhite)
	}

	// 深色底应推荐纯白文字
	darkAnalysis, err := InspectColor("#10253A")
	if err != nil {
		t.Fatalf("InspectColor dark: %v", err)
	}
	if darkAnalysis.Contrast.RecommendedTextHex != "#FFFFFF" || !darkAnalysis.Contrast.WhiteAAA {
		t.Fatalf("expected white AAA recommendation on #10253A, got %+v", darkAnalysis.Contrast)
	}

	// 非法色值拒绝
	for _, bad := range []string{"#12345", "rgb(300, 0, 0)", "hsl(120, 50, 50)", "oklch(1.5 0.1 72)", "not-a-color"} {
		if _, err := ParseColor(bad); err == nil {
			t.Fatalf("expected ParseColor(%q) to fail", bad)
		}
	}
}

/**
 * TestCleanURLTrackingParams 验证链接追踪参数清洗器移除常见追踪键、保留业务参数顺序与锚点。
 */
func TestCleanURLTrackingParams(t *testing.T) {
	raw := "https://example.com/articles/42?id=99&utm_source=twitter&utm_campaign=launch&fbclid=abc&gclid=def&msclkid=ghi&spm=a2c6h&vd_source=xyz&igshid=123&mc_cid=c1&mc_eid=e1&ref=nav&ref_src=twsrc&si=shareid&yclid=y1&lang=zh-CN#section-2"
	cleaned, removed, err := CleanURL(raw)
	if err != nil {
		t.Fatalf("CleanURL: %v", err)
	}
	want := "https://example.com/articles/42?id=99&lang=zh-CN#section-2"
	if cleaned != want {
		t.Fatalf("CleanURL got %q, want %q", cleaned, want)
	}
	if removed != 14 {
		t.Fatalf("expected 14 trackers removed, got %d", removed)
	}

	// 无追踪参数时保持原样
	pure := "https://golang.org/pkg/net/url/?m=all"
	cleaned2, removed2, err := CleanURL(pure)
	if err != nil || removed2 != 0 || cleaned2 != pure {
		t.Fatalf("unexpected result for clean URL: cleaned=%q removed=%d err=%v", cleaned2, removed2, err)
	}

	if _, _, err := CleanURL("not a url"); err == nil {
		t.Fatalf("expected error for invalid URL")
	}
}

/**
 * TestMonitorPollingDedupPrivacyAndAntiLoop 验证剪贴板监听引擎：
 * 1. 无变化时不触发 ReadPasteboardSnapshot（零额外调用）。
 * 2. 隐私标记与密码管理器来源被拦截。
 * 3. 链接自动归入“网页书签”，代码与色值自动归入“代码与色值”。
 * 4. 图片触发 MediaSaver 落盘。
 * 5. 重复内容按 SHA-256 哈希去重并刷新时间。
 * 6. 自身回写（MarkSelfWrite / TransientType）彻底阻断死循环。
 */
func TestMonitorPollingDedupPrivacyAndAntiLoop(t *testing.T) {
	ctx := context.Background()
	fb := macbridge.NewFakeBridge()
	repo := newMemoryClipRepo()
	svc := settings.NewService(settings.NewMemoryRepository(nil))
	guard := privacy.NewGuard(svc)

	baseTime := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	now := baseTime
	var savedMediaCalls int

	var events []ChangeEvent
	monitor := NewMonitor(MonitorOptions{
		Bridge:   fb,
		Repo:     repo,
		Guard:    guard,
		Settings: svc,
		Clock:    func() time.Time { return now },
		MediaSaver: func(_ context.Context, pngData []byte, hash string) (SavedMedia, error) {
			savedMediaCalls++
			return SavedMedia{
				OriginalPath: "/media/originals/" + hash[:12] + ".png",
				ThumbPath:    "/media/thumbnails/" + hash[:12] + ".png",
				Width:        64,
				Height:       48,
				ByteSize:     int64(len(pngData)),
			}, nil
		},
		OnItem: func(ev ChangeEvent) {
			events = append(events, ev)
		},
	})

	// 1. 剪贴板无变化时仅调用 PasteboardChangeCount，零次 ReadPasteboardSnapshot。
	fb.ResetCalls()
	ev, err := monitor.PollOnce(ctx)
	if err != nil || ev != nil {
		t.Fatalf("expected nil event when unchanged, got ev=%+v err=%v", ev, err)
	}
	if fb.CallCount("PasteboardChangeCount") != 1 || fb.CallCount("ReadPasteboardSnapshot") != 0 {
		t.Fatalf("expected zero snapshot reads when unchanged, calls=%+v", fb.Calls())
	}

	// 2. 密码管理器隐藏标记与忽略 Bundle 均被拦截，不写入仓储。
	fb.SimulateConcealedCopy("super-secret", "com.1password.1password", "1Password")
	if ev, err := monitor.PollOnce(ctx); err != nil || ev != nil {
		t.Fatalf("expected concealed copy to be blocked, got ev=%+v err=%v", ev, err)
	}
	fb.SimulateTextCopy("from bitwarden", "", "com.bitwarden.desktop", "Bitwarden")
	if ev, err := monitor.PollOnce(ctx); err != nil || ev != nil {
		t.Fatalf("expected ignored bundle copy to be blocked, got ev=%+v err=%v", ev, err)
	}
	if repo.count() != 0 {
		t.Fatalf("expected 0 repo items after privacy blocks, got %d", repo.count())
	}

	// 3. 链接自动归入“网页书签”分组（ID=2）。
	fb.SimulateTextCopy("https://example.com/docs?utm_source=test", "", "com.apple.Safari", "Safari")
	ev, err = monitor.PollOnce(ctx)
	if err != nil || ev == nil {
		t.Fatalf("expected link event, got ev=%+v err=%v", ev, err)
	}
	if ev.Item.ContentType != domain.ContentTypeLink || ev.Item.PinboardID == nil || *ev.Item.PinboardID != 2 {
		t.Fatalf("expected link assigned to bookmarks pinboard #2, got %+v", ev.Item)
	}

	// 4. 色值自动归入“代码与色值”分组（ID=3）。
	now = now.Add(time.Second)
	fb.SimulateTextCopy("#C98A2C", "", "com.figma.Desktop", "Figma")
	ev, err = monitor.PollOnce(ctx)
	if err != nil || ev == nil {
		t.Fatalf("expected color event, got ev=%+v err=%v", ev, err)
	}
	if ev.Item.ContentType != domain.ContentTypeColor || ev.Item.PinboardID == nil || *ev.Item.PinboardID != 3 {
		t.Fatalf("expected color assigned to code&color pinboard #3, got %+v", ev.Item)
	}

	// 5. 图片触发 MediaSaver 落盘并填充路径与尺寸；重复复制同一张图片时复用已落盘路径，不重复触发 MediaSaver。
	now = now.Add(time.Second)
	pngBytes := makeTestPNG(t, 64, 48, color.RGBA{R: 59, G: 110, B: 156, A: 255})
	fb.SimulateImageCopy(pngBytes, "com.apple.Preview", "Preview")
	ev, err = monitor.PollOnce(ctx)
	if err != nil || ev == nil {
		t.Fatalf("expected image event, got ev=%+v err=%v", ev, err)
	}
	if savedMediaCalls != 1 || ev.Item.MediaOriginalPath == "" || ev.Item.MediaThumbPath == "" || ev.Item.ImageWidth != 64 {
		t.Fatalf("expected MediaSaver populated item, got %+v (calls=%d)", ev.Item, savedMediaCalls)
	}

	now = now.Add(2 * time.Second)
	fb.SimulateImageCopy(pngBytes, "com.apple.Preview", "Preview")
	ev, err = monitor.PollOnce(ctx)
	if err != nil || ev == nil || !ev.Deduped {
		t.Fatalf("expected deduped image event, got ev=%+v err=%v", ev, err)
	}
	if savedMediaCalls != 1 {
		t.Fatalf("expected MediaSaver not called again on duplicate image, got %d calls", savedMediaCalls)
	}

	// 6. 敏感凭证自动打标并计算 90s 过期时间（运行时拼接模拟密钥避免静态扫描误报）。
	now = now.Add(time.Second)
	fb.SimulateTextCopy(strings.Join([]string{"AKIA", "1234567890ABCDEF"}, ""), "", "com.apple.Terminal", "Terminal")
	ev, err = monitor.PollOnce(ctx)
	if err != nil || ev == nil {
		t.Fatalf("expected secret event, got ev=%+v err=%v", ev, err)
	}
	if !ev.Item.IsSecret || ev.Item.ExpiresAt == nil || !ev.Item.ExpiresAt.Equal(now.Add(90*time.Second)) {
		t.Fatalf("expected 90s secret expiry, got %+v", ev.Item)
	}

	// 7. 重复复制同内容触发哈希去重，不新增记录仅刷新时间。
	now = now.Add(5 * time.Second)
	fb.SimulateTextCopy("#C98A2C", "", "com.figma.Desktop", "Figma")
	ev, err = monitor.PollOnce(ctx)
	if err != nil || ev == nil {
		t.Fatalf("expected deduped event, got ev=%+v err=%v", ev, err)
	}
	if !ev.Deduped || repo.count() != 4 {
		t.Fatalf("expected deduped=true and repo count=4, got deduped=%v count=%d", ev.Deduped, repo.count())
	}

	// 8. 防回环测试：自身回写通过 changeCount 与 hash 双重抑制，不产生重复事件。
	now = now.Add(time.Second)
	cc := fb.SimulateTextCopy("self written item", "", "com.apple.Notes", "Notes")
	hash := ComputeContentHash(domain.ContentTypeText, "self written item", "", nil, nil)
	monitor.MarkSelfWrite(cc, hash)
	if ev, err := monitor.PollOnce(ctx); err != nil || ev != nil {
		t.Fatalf("expected self write suppressed by changeCount, got ev=%+v err=%v", ev, err)
	}

	// 即便外部系统再递增一次计数但内容哈希仍在 TTL 窗口内，也应被哈希抑制。
	fb.SimulateTextCopy("self written item", "", "com.apple.Notes", "Notes")
	if ev, err := monitor.PollOnce(ctx); err != nil || ev != nil {
		t.Fatalf("expected self write suppressed by hash TTL, got ev=%+v err=%v", ev, err)
	}

	// 通过 WriteText(..., markTransient=true) 写入同样被 TransientType 拦截。
	if err := fb.WriteText("transient paste", "", true); err != nil {
		t.Fatalf("WriteText transient: %v", err)
	}
	if ev, err := monitor.PollOnce(ctx); err != nil || ev != nil {
		t.Fatalf("expected transient write blocked, got ev=%+v err=%v", ev, err)
	}

	if len(events) != 6 {
		t.Fatalf("expected 6 total emitted events, got %d", len(events))
	}
}

/**
 * TestPasteExecutorStrategies 验证完整粘贴策略矩阵：
 * 1. 直接粘贴顺序：先触发 BeforePaste 隐藏面板 -> 写入系统剪贴板 -> SimulatePaste。
 * 2. 按前台目标应用 Bundle ID 自动降级纯文本（例如向 VSCode 粘贴富文本时剥离 HTML）。
 * 3. 单次强制纯文本与全局默认纯文本。
 * 4. 缺少辅助功能权限时平滑降级为“选中即复制”并返回明确提示信息，不报错中断。
 * 5. 全局无面板纯文本直贴 PasteLatestPlainText（有/无 AX 权限）。
 * 6. 图片文件（JPEG / GIF / PNG）转图片本体粘贴 PasteImageFileAsImage。
 * 7. CopyCleanURL / CopyAbsolutePath / RevealInFinder / OpenLink 深度动作。
 */
func TestPasteExecutorStrategies(t *testing.T) {
	ctx := context.Background()
	fb := macbridge.NewFakeBridge()
	repo := newMemoryClipRepo()
	svc := settings.NewService(settings.NewMemoryRepository(nil))
	monitor := NewMonitor(MonitorOptions{Bridge: fb, Repo: repo, Settings: svc})

	exec := NewPasteExecutor(PasteExecutorOptions{
		Bridge:            fb,
		Repo:              repo,
		Settings:          svc,
		SelfWrite:         monitor,
		DisablePasteDelay: true,
	})

	richItem := domain.ClipItem{
		ID:          1,
		ContentType: domain.ContentTypeRichText,
		Title:       "标题",
		ContentText: "Hello Rich World",
		RichHTML:    "<p><b>Hello</b> Rich World</p>",
	}

	// 场景 1：有 AX 权限 + 普通目标应用（Notes） -> 保留 HTML 直接粘贴，且 BeforePaste 先于 WriteText 执行。
	fb.SetAccessibility(true)
	fb.SetFrontmostApp(macbridge.AppInfo{Name: "Notes", BundleID: "com.apple.Notes"})
	fb.ResetCalls()

	var sequence []string
	res, err := exec.PasteItem(ctx, richItem, PasteOptions{
		BeforePaste: func() {
			sequence = append(sequence, "hide_panel")
		},
	})
	if err != nil {
		t.Fatalf("PasteItem direct rich: %v", err)
	}
	if res.Action != PasteActionPasted || res.PlainText || res.DegradedToCopyOnly {
		t.Fatalf("unexpected direct rich result: %+v", res)
	}
	if len(sequence) != 1 || sequence[0] != "hide_panel" {
		t.Fatalf("expected BeforePaste to run once, got %v", sequence)
	}
	if fb.SimulatePasteCount() != 1 {
		t.Fatalf("expected SimulatePasteCount=1, got %d", fb.SimulatePasteCount())
	}
	// 验证写入了 HTML 且监听引擎不会回环收录
	calls := fb.Calls()
	var writeCall macbridge.CallRecord
	for _, c := range calls {
		if c.Method == "WriteText" {
			writeCall = c
			break
		}
	}
	if writeCall.HTML != richItem.RichHTML || !writeCall.MarkTransient {
		t.Fatalf("expected rich HTML with transient mark, got %+v", writeCall)
	}
	if ev, err := monitor.PollOnce(ctx); err != nil || ev != nil {
		t.Fatalf("monitor should suppress executor self-write, got ev=%+v err=%v", ev, err)
	}

	// 场景 2：前台应用为 VSCode（命中默认 ForcePlainTextBundles） -> 自动降级纯文本，不写 HTML。
	fb.SetFrontmostApp(macbridge.AppInfo{Name: "Visual Studio Code", BundleID: "com.microsoft.VSCode"})
	fb.ResetCalls()
	res, err = exec.PasteItem(ctx, richItem, PasteOptions{})
	if err != nil {
		t.Fatalf("PasteItem vscode plain: %v", err)
	}
	if res.Action != PasteActionPasted || !res.PlainText || res.TargetBundleID != "com.microsoft.VSCode" {
		t.Fatalf("expected auto plain-text paste to VSCode, got %+v", res)
	}
	for _, c := range fb.Calls() {
		if c.Method == "WriteText" && c.HTML != "" {
			t.Fatalf("expected HTML stripped for VSCode, got %q", c.HTML)
		}
	}

	// 场景 3：缺少辅助功能权限 -> 平滑降级为“选中即复制”，返回明确提示，不返回错误，不调用 SimulatePaste。
	fb.SetAccessibility(false)
	fb.SetFrontmostApp(macbridge.AppInfo{Name: "Notes", BundleID: "com.apple.Notes"})
	fb.ResetCalls()
	res, err = exec.PasteItem(ctx, richItem, PasteOptions{})
	if err != nil {
		t.Fatalf("expected graceful degradation without error, got %v", err)
	}
	if res.Action != PasteActionCopied || !res.DegradedToCopyOnly || res.DegradedReason != "accessibility_denied" {
		t.Fatalf("expected degraded copy-only result, got %+v", res)
	}
	if !strings.Contains(res.Message, "辅助功能权限") {
		t.Fatalf("expected clear accessibility degradation message, got %q", res.Message)
	}
	if fb.SimulatePasteCount() != 0 {
		t.Fatalf("expected zero SimulatePaste calls when AX denied, got %d", fb.SimulatePasteCount())
	}

	// 场景 4：全局无面板纯文本直贴 PasteLatestPlainText（即使存在更早的置顶条目，也必须粘贴按 LastCopiedAt 最新的条目）。
	t1 := time.Date(2026, 4, 1, 13, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Minute)
	_ = repo.Create(ctx, &domain.ClipItem{
		ContentType:  domain.ContentTypeText,
		Title:        "older pinned",
		ContentText:  "older pinned plain",
		ContentHash:  "h1",
		IsPinned:     true,
		CreatedAt:    t1,
		LastCopiedAt: t1,
	})
	_ = repo.Create(ctx, &domain.ClipItem{
		ContentType:  domain.ContentTypeRichText,
		Title:        "newer unpinned",
		ContentText:  "latest plain payload",
		RichHTML:     "<h1>latest plain payload</h1>",
		ContentHash:  "h2",
		IsPinned:     false,
		CreatedAt:    t2,
		LastCopiedAt: t2,
	})

	fb.SetAccessibility(true)
	fb.ResetCalls()
	res, err = exec.PasteLatestPlainText(ctx)
	if err != nil {
		t.Fatalf("PasteLatestPlainText: %v", err)
	}
	if res.Action != PasteActionPasted || !res.PlainText {
		t.Fatalf("expected direct plain paste, got %+v", res)
	}
	snap, _ := fb.ReadPasteboardSnapshot()
	if snap.Text != "latest plain payload" || snap.HTML != "" {
		t.Fatalf("expected latest plain text without HTML, got text=%q html=%q", snap.Text, snap.HTML)
	}

	// 无 AX 权限时 PasteLatestPlainText 平滑降级复制
	fb.SetAccessibility(false)
	res, err = exec.PasteLatestPlainText(ctx)
	if err != nil || !res.DegradedToCopyOnly || res.Action != PasteActionCopied {
		t.Fatalf("expected degraded PasteLatestPlainText, got res=%+v err=%v", res, err)
	}

	// 场景 5：图片文件转图片本体粘贴（验证 JPEG 与 GIF 转码为合法 PNG 并通过 WriteImagePNG 写入）。
	tmpDir := t.TempDir()
	jpgPath := filepath.Join(tmpDir, "photo.jpg")
	gifPath := filepath.Join(tmpDir, "anim.gif")

	srcImg := image.NewRGBA(image.Rect(0, 0, 24, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 24; x++ {
			srcImg.SetRGBA(x, y, color.RGBA{R: 201, G: 138, B: 44, A: 255})
		}
	}
	var jpgBuf bytes.Buffer
	if err := jpeg.Encode(&jpgBuf, srcImg, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}
	if err := os.WriteFile(jpgPath, jpgBuf.Bytes(), 0o600); err != nil {
		t.Fatalf("write jpeg: %v", err)
	}
	var gifBuf bytes.Buffer
	if err := gif.Encode(&gifBuf, srcImg, nil); err != nil {
		t.Fatalf("encode gif: %v", err)
	}
	if err := os.WriteFile(gifPath, gifBuf.Bytes(), 0o600); err != nil {
		t.Fatalf("write gif: %v", err)
	}

	fb.SetAccessibility(true)
	fb.ResetCalls()
	res, err = exec.PasteImageFileAsImage(ctx, jpgPath)
	if err != nil {
		t.Fatalf("PasteImageFileAsImage jpg: %v", err)
	}
	if res.Action != PasteActionPasted || fb.CallCount("WriteImagePNG") != 1 {
		t.Fatalf("expected WriteImagePNG + paste for jpg, got res=%+v calls=%+v", res, fb.Calls())
	}
	imgSnap, _ := fb.ReadPasteboardSnapshot()
	if cfg, err := png.DecodeConfig(bytes.NewReader(imgSnap.ImagePNG)); err != nil || cfg.Width != 24 || cfg.Height != 16 {
		t.Fatalf("expected valid 24x16 PNG in pasteboard, got cfg=%+v err=%v", cfg, err)
	}

	res, err = exec.PasteImageFileAsImage(ctx, gifPath)
	if err != nil || res.Action != PasteActionPasted {
		t.Fatalf("PasteImageFileAsImage gif failed: res=%+v err=%v", res, err)
	}

	// 场景 6：快捷深度动作 CopyCleanURL / CopyAbsolutePath / RevealInFinder / OpenLink
	cleanRes, err := exec.CopyCleanURL(ctx, "https://amberclipper.local/guide?utm_medium=social&page=3")
	if err != nil {
		t.Fatalf("CopyCleanURL: %v", err)
	}
	if cleanRes.RemovedTrackers != 1 || cleanRes.CleanURL != "https://amberclipper.local/guide?page=3" {
		t.Fatalf("unexpected CopyCleanURL result: %+v", cleanRes)
	}

	absCopied, err := exec.CopyAbsolutePath(ctx, jpgPath)
	if err != nil || absCopied != jpgPath {
		t.Fatalf("CopyAbsolutePath got (%q, %v), want %q", absCopied, err, jpgPath)
	}

	if err := exec.RevealInFinder(ctx, jpgPath); err != nil {
		t.Fatalf("RevealInFinder: %v", err)
	}
	if revealed := fb.RevealedPaths(); len(revealed) != 1 || revealed[0] != jpgPath {
		t.Fatalf("unexpected revealed paths: %v", revealed)
	}

	if err := exec.OpenLink(ctx, "https://developer.apple.com"); err != nil {
		t.Fatalf("OpenLink: %v", err)
	}
	if opened := fb.OpenedURLs(); len(opened) != 1 || opened[0] != "https://developer.apple.com" {
		t.Fatalf("unexpected opened URLs: %v", opened)
	}
}

func absDiff(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}
