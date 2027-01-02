/**
 * @file internal/i18ntest/source_scan_test.go
 * @description 扫描非测试 Go 源码中含汉字的字符串，防止新增的界面文案绕过文案目录。
 * 日志、诊断错误与已配有展示文案的错误自动放行，其余必须登记在 allowedLiterals 并写明理由。
 */
package i18ntest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	whyStored    = "写入资料库的值，语言切换不得改写；展示时由 domain 的 Display 方法转换"
	whyMatch     = "用来识别库内固定中文的规则，不会展示"
	whyTheme     = "主题的固定标识名，界面经 themeLabel 或 beautifyPresetLabel 取译名"
	whyShortcut  = "快捷键登记信息，只写入日志"
	whyModel     = "模型清单的固定说明，展示前由 localized 换成当前语言"
	whyAutonym   = "语言以自称显示，切错语言后仍能认出"
	whyUserRule  = "解析用户输入，兼容中文连接词"
	whyFake      = "测试替身的数据"
	whySynthetic = "性能实测与端到端测试写入隔离资料库的合成数据"
)

/** allowedLiterals 按文件登记允许保留的字符串及理由。不再出现的条目也会报错，避免白名单失效后无人清理。 */
var allowedLiterals = map[string]map[string][]string{
	"internal/app/viewer_collage.go":     {whyStored: {"合并文本"}},
	"internal/app/textlab.go":            {whyStored: {"文本结果"}},
	"internal/app/ocr.go":                {whyStored: {"OCR 识别文本"}},
	"internal/app/library_migration.go":  {"错误摘要与迁移日志，不展示": {"amberclipper: 资料库位置不可用 %q: %v", "阶段=%s %s"}},
	"internal/capture/scroll_session.go": {whyStored: {"长截图 %d×%d"}},
	"internal/capture/service.go":        {whyStored: {"拼图 · %d 张", "截图 %d×%d", "（已标注）"}},
	"internal/clip/classifier.go":        {whyStored: {"图片 %d×%d", "图片", "文件", "%s 等 %d 项", " 代码片段", "代码片段"}},
	"internal/clip/monitor.go":           {whyStored: {"网页书签", "代码与色值"}},
	"internal/storage/migrations.go":     {whyStored: {"常用片段", "网页书签", "代码与色值"}},
	"internal/syncengine/merge.go":       {whyStored: {"分组「", "」的另一版本"}},
	"internal/privacy/secret.go":         {whyStored: {"私钥", "云平台密钥", "API 密钥", "JWT 令牌", "身份证号", "银行卡号", "手机号", "邮箱", "敏感凭证"}},
	"internal/domain/display.go": {whyMatch: {
		"（已标注）", `^(?:(截图|长截图|图片) (\d+×\d+)|拼图 · (\d+) 张|(图片))$`, `^分组「(.*)」的另一版本$`,
		"常用片段", "网页书签", "代码与色值", "截图", "长截图", "图片", " 等 %d 项",
		"私钥", "云平台密钥", "API 密钥", "JWT 令牌", "身份证号", "银行卡号", "手机号", "邮箱", "敏感凭证",
	}},
	"internal/ui/ocr_modal.go":   {whyMatch: {"回退"}},
	"internal/theme/theme.go":    {whyTheme: {"暖玉琥珀", "烟熏琥珀", "冰雾静蓝", "松墨青灰"}},
	"internal/theme/beautify.go": {whyTheme: {"暖玉微光", "冰雾浅蓝", "烟熏岩灰", "素纸纯白"}},
	"internal/ocr/model_manager.go": {whyModel: {
		"多语种增强识别模型（PP-OCRv5）", "面向中日韩英混排、小字号与密集表格场景的离线 ONNX 增强模型。",
	}},
	"internal/ui/settings_view.go":   {whyAutonym: {"简体中文"}},
	"internal/ui/pinboard_editor.go": {whyUserRule: {`^(\d+)\s*(?:-|~|至)\s*(\d+)$`}},
	"modules/maccapture/fake.go":     {whyFake: {"内建视网膜显示器", "外接 1080p 显示器"}},
	"internal/app/perf_probe.go": {whySynthetic: {
		"https://example.com/articles/%d\n第 %d 条：离线识别、剪贴板隐私与截图标注 func Handle%d() error { return nil }", "记录 %05d",
	}},
	"e2e/testdata/desktop_app.go": {whySynthetic: {"测试来源"}},
	"internal/window/shortcuts.go": {whyShortcut: {
		"截图", "剪切板", "贴图", "区域截图", "重复上次区域截图", "滚动长截图", "截图并直接离线 OCR", "呼出或隐藏主面板", "全局纯文本直贴当前最新项",
		"光标极速列表", "固定面板或复位回屏幕居中", "切换上一个分组", "切换下一个分组", "解除或切换贴图鼠标穿透",
		"快捷键表达式不能为空", "快捷键 %s 已被 %s 占用",
	}},
}

/** quietCalls 为参数不会直接展示的调用：日志，以及另外带有展示文案的错误构造。 */
var quietCalls = []string{
	"log.Printf", "log.Print", "log.Println", "log.Fatalf", "log.Fatal", "usertext.New", "usertext.Wrap", "failWith",
}

/** diagnosticCalls 构造只写入日志的错误，文本须以模块名或包装的错误开头，以便与界面文案区分。 */
var diagnosticCalls = []string{"fmt.Errorf", "errors.New"}

/**
 * TestNoHardcodedChinese 验证界面文案都来自文案目录。
 */
func TestNoHardcodedChinese(t *testing.T) {
	unused := map[string]bool{}
	for file, reasons := range allowedLiterals {
		for _, literals := range reasons {
			for _, text := range literals {
				unused[file+"\x00"+text] = true
			}
		}
	}
	scanChineseLiterals(t, filepath.Join("..", ".."), func(file, text string, line int) {
		key := file + "\x00" + text
		for reason, literals := range allowedLiterals[file] {
			if slices.Contains(literals, text) && reason != "" {
				delete(unused, key)
				return
			}
		}
		t.Errorf("%s:%d 含有未抽取的中文 %q：界面文案请放进 locales，其他用途请登记到 allowedLiterals 并写明理由", file, line, text)
	})
	for _, key := range slices.Sorted(maps.Keys(unused)) {
		file, text, _ := strings.Cut(key, "\x00")
		t.Errorf("白名单条目已不存在，请删除: %s %q", file, text)
	}
}

/** TestSourceScanFindsLiterals 验证扫描本身有效：界面文案会被找出，日志与诊断错误放行。 */
func TestSourceScanFindsLiterals(t *testing.T) {
	src := `package p
func f() {
	ui.Text("漏网")
	log.Printf("日志 %v", say("日志参数"))
	_ = fmt.Errorf("amberclipper: 诊断")
	_ = errors.New("直接展示")
	_ = usertext.New("日志原文", locales.X)
}`
	var found []string
	file, err := parser.ParseFile(token.NewFileSet(), "p.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	visitChineseLiterals(file, func(_ *ast.BasicLit, text string) { found = append(found, text) })
	if want := []string{"漏网", "直接展示"}; !slices.Equal(found, want) {
		t.Errorf("扫描结果=%q 期望=%q", found, want)
	}
}

func scanChineseLiterals(t *testing.T, root string, report func(file, text string, line int)) {
	t.Helper()
	scanned := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel != "." && (strings.HasPrefix(d.Name(), ".") || rel == "bin" || rel == "locales" || rel == "internal/i18ntest") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") {
			return nil
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		scanned++
		visitChineseLiterals(file, func(lit *ast.BasicLit, text string) { report(rel, text, fset.Position(lit.Pos()).Line) })
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if scanned < 50 {
		t.Fatalf("只扫描到 %d 个源文件，目录可能不对", scanned)
	}
}

/** visitChineseLiterals 依次给出含汉字且没有自动放行的字符串。 */
func visitChineseLiterals(file *ast.File, report func(lit *ast.BasicLit, text string)) {
	var stack []ast.Node
	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		stack = append(stack, n)
		lit, ok := n.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		text, err := strconv.Unquote(lit.Value)
		if err != nil || !HasChinese(text) || isQuietLiteral(stack, text) {
			return true
		}
		report(lit, text)
		return true
	})
}

func isQuietLiteral(stack []ast.Node, text string) bool {
	for _, n := range stack {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			continue
		}
		name := callName(call)
		if slices.Contains(quietCalls, name) {
			return true
		}
		if slices.Contains(diagnosticCalls, name) &&
			(strings.HasPrefix(text, "amberclipper: ") || strings.HasPrefix(text, "capture: ") || strings.HasPrefix(text, "%w: ")) {
			return true
		}
	}
	return false
}

func callName(call *ast.CallExpr) string {
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		return fn.Name
	case *ast.SelectorExpr:
		if pkg, ok := fn.X.(*ast.Ident); ok {
			return pkg.Name + "." + fn.Sel.Name
		}
	}
	return ""
}
