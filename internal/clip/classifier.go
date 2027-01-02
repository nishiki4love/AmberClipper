package clip

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/privacy"
	"github.com/nishiki4love/AmberClipper/modules/macbridge"
)

/**
 * Classification 封装剪贴板快照经过 10 类内容自动分类器分析后的完整结构化结果。
 */
type Classification struct {
	/** ContentType 为归类后的 10 类标准内容类型之一。 */
	ContentType domain.ContentType
	/** Title 为自动生成的简洁展示标题（单行截取 / 域名 / 文件名 / 色值 / 图片尺寸提示）。 */
	Title string
	/** Language 为代码类型推断出的编程语言名称（仅 ContentTypeCode 时非空）。 */
	Language string
	/** ImageWidth 为图片像素宽度（仅 ContentTypeImage 时填充）。 */
	ImageWidth int
	/** ImageHeight 为图片像素高度（仅 ContentTypeImage 时填充）。 */
	ImageHeight int
	/** SecretMatch 为命中的敏感凭证详情（仅 ContentTypeSecret 时非空）。 */
	SecretMatch *privacy.SecretMatch
	/** Color 为解析后的色值对象（仅 ContentTypeColor 时非空）。 */
	Color *ColorValue
	/** CleanURL 为去除追踪参数后的纯净链接（仅 ContentTypeLink 时填充）。 */
	CleanURL string
	/** RemovedTrackers 为链接中检测到的追踪参数个数（仅 ContentTypeLink 时填充）。 */
	RemovedTrackers int
	/** TemplateVars 为提取出的动态模板占位符列表（仅 ContentTypeTemplate 时填充）。 */
	TemplateVars []string
	/** FilePaths 为规范化后的本地文件路径列表（仅 ContentTypeFile / ContentTypeFolder 时填充）。 */
	FilePaths []string
}

var (
	/**
	 * 匹配动态模板占位符，覆盖内置变量（{{date}} / {{datetime}} / {{uuid}} / {{clipboard}}）、
	 * 交互输入（{{input:字段名|默认值}}）以及简洁自定义变量（{{variable_name}}），
	 * 避免误命中 JSX 内联样式对象 style={{ color: 'red' }}。
	 */
	reTemplatePlaceholder = regexp.MustCompile(`\{\{\s*(?:(?:date|datetime|uuid|clipboard)|input:[^}\r\n]+|[A-Za-z_\p{Han}][A-Za-z0-9_.\-\p{Han}]{0,31})\s*\}\}`)

	/** 粗略检测有效 HTML 标签，防止纯空白或普通文本被误判为富文本。 */
	reHTMLTag = regexp.MustCompile(`<[A-Za-z][A-Za-z0-9-]*(?:\s[^>]*)?>`)

	/** SQL 关键词语句特征正则。 */
	reSQLStatement = regexp.MustCompile(`(?is)\b(?:SELECT\s+.+\s+FROM\b|INSERT\s+INTO\b|UPDATE\s+\S+\s+SET\b|DELETE\s+FROM\b|CREATE\s+(?:TABLE|INDEX|VIEW)\b|ALTER\s+TABLE\b|DROP\s+TABLE\b)`)

	/** 以下为各编程语言启发式评分的包级预编译正则，避免单次剪贴板分类重复编译。 */
	reGoPackage    = regexp.MustCompile(`(?m)^package\s+[a-z_][a-z0-9_]*\b`)
	reGoFunc       = regexp.MustCompile(`(?m)^func\s+(?:\([^)]+\)\s*)?[A-Za-z_][A-Za-z0-9_]*\s*\(`)
	reGoTypeDef    = regexp.MustCompile(`\btype\s+[A-Za-z_]\w*\s+(?:struct|interface)\s*\{`)
	reTSInterface  = regexp.MustCompile(`(?m)^(?:export\s+)?(?:interface|type)\s+[A-Z]\w*`)
	reTSImportFrom = regexp.MustCompile(`(?m)^import\s+.+\s+from\s+['"]`)
	reTSFunc       = regexp.MustCompile(`\b(?:export\s+)?(?:async\s+)?function\s+[A-Za-z_$]\w*\s*\(`)
	reTSVarDecl    = regexp.MustCompile(`\b(?:const|let)\s+[A-Za-z_$]\w*(?:\s*:\s*[A-Za-z0-9_<>\[\]| ]+)?\s*=`)
	rePyDef        = regexp.MustCompile(`(?m)^(?:async\s+)?def\s+[A-Za-z_]\w*\s*\([^)]*\)\s*(?:->\s*[^:]+)?\s*:`)
	rePyClass      = regexp.MustCompile(`(?m)^class\s+[A-Za-z_]\w*(?:\([^)]*\))?\s*:`)
	rePyFromImport = regexp.MustCompile(`(?m)^from\s+[A-Za-z0-9_.]+\s+import\s+`)
	rePyImport     = regexp.MustCompile(`(?m)^import\s+[A-Za-z_]\w*`)
	rePyElif       = regexp.MustCompile(`(?m)^\s*elif\s+.+:`)
	reShellCmd     = regexp.MustCompile(`^(?:\$\s+)?(?:export|curl|wget|git|go|docker|kubectl|npm|pnpm|brew|chmod|chown|mkdir|rm|cp|mv|ls|cat|grep|rg|sed|awk|find|xargs|ssh|scp|tar|make)\s+`)
	reShellControl = regexp.MustCompile(`(?m)^(?:if\s+\[|for\s+\w+\s+in\s+|while\s+\[)`)
	reSwiftImport  = regexp.MustCompile(`(?m)^import\s+(?:Foundation|AppKit|SwiftUI|UIKit|Vision|CoreGraphics)\b`)
	reSwiftFunc    = regexp.MustCompile(`\bfunc\s+[A-Za-z_]\w*\s*\([^)]*\)\s*(?:throws\s+)?(?:->\s*\S+\s*)?\{`)
	reSwiftStruct  = regexp.MustCompile(`(?m)^(?:public\s+|private\s+)?struct\s+[A-Z]\w*\s*:`)
	reRustFn       = regexp.MustCompile(`(?m)^(?:pub\s+)?(?:async\s+)?fn\s+[a-z_]\w*\s*\(`)
	reRustImpl     = regexp.MustCompile(`(?m)^impl\s+`)
	reCSSProp      = regexp.MustCompile(`(?m)^\s*[a-z-]+\s*:\s*[^;{}]+;`)
	reCSSSelector  = regexp.MustCompile(`^[.#@a-zA-Z][\w\s.#:>-]*\{`)
	reYAMLKV       = regexp.MustCompile(`^\s*[A-Za-z0-9_.-]+:\s*(?:\S.*)?$`)

	/** 常见无后缀文件名，在路径无法通过 os.Stat 访问时用于区分普通文件与文件夹。 */
	extensionlessFileNames = map[string]struct{}{
		"makefile":    {},
		"dockerfile":  {},
		"readme":      {},
		"license":     {},
		"vagrantfile": {},
		"gemfile":     {},
		"procfile":    {},
		"jenkinsfile": {},
		"brewfile":    {},
		"cmakelists":  {},
	}
)

/**
 * Classify 按照既定优先级对系统剪贴板快照执行 10 类内容自动分类，并生成精简标题与类型扩展元数据。
 *
 * 识别优先级严格对齐产品需求：
 * 1. secret（敏感凭证）
 * 2. image（PNG 图像字节）
 * 3. folder / file（本地文件 URL，优先 os.Stat 判定，辅以路径特征兜底）
 * 4. template（动态占位符 {{...}}）
 * 5. color（HEX / RGB / RGBA / HSL / HSLA / OKLCH）
 * 6. link（单行有效 HTTP/HTTPS 链接）
 * 7. code（语法结构与多行代码启发式 + 语言推断）
 * 8. richtext（同时存在有效 HTML 与文本）
 * 9. text（默认纯文本）
 *
 * @param snap 系统剪贴板原子快照。
 * @returns 完整的 Classification 分析结果。
 */
func Classify(snap macbridge.PasteboardSnapshot) Classification {
	trimmedText := strings.TrimSpace(snap.Text)

	// 1. 敏感凭证最高优先级，确保密钥、私钥与证件号第一时间进入自动销毁保护通道。
	if trimmedText != "" {
		if match, ok := privacy.DetectSecret(snap.Text); ok {
			matchCopy := match
			return Classification{
				ContentType: domain.ContentTypeSecret,
				Title:       buildSecretTitle(matchCopy),
				SecretMatch: &matchCopy,
			}
		}
	}

	// 2. 图片内容
	if len(snap.ImagePNG) > 0 {
		w, h := decodeImageDimensions(snap.ImagePNG)
		return Classification{
			ContentType: domain.ContentTypeImage,
			Title:       buildImageTitle(w, h),
			ImageWidth:  w,
			ImageHeight: h,
		}
	}

	// 3. 本地文件或文件夹
	if len(snap.FileURLs) > 0 {
		paths := normalizeFilePaths(snap.FileURLs)
		if len(paths) > 0 {
			contentType := classifyFileOrFolder(paths)
			return Classification{
				ContentType: contentType,
				Title:       buildFileTitle(paths),
				FilePaths:   paths,
			}
		}
	}

	// 4. 动态模板（含 {{date}} / {{uuid}} / {{input:字段|默认}} 等占位符）
	if trimmedText != "" {
		if vars := ExtractTemplateVars(trimmedText); len(vars) > 0 {
			return Classification{
				ContentType:  domain.ContentTypeTemplate,
				Title:        truncateSingleLine(trimmedText, 48),
				TemplateVars: vars,
			}
		}
	}

	// 5. 单一色值（HEX / RGB / RGBA / HSL / HSLA / OKLCH）
	if trimmedText != "" && !strings.ContainsAny(trimmedText, "\r\n") {
		if colorVal, err := ParseColor(trimmedText); err == nil {
			colorCopy := colorVal
			return Classification{
				ContentType: domain.ContentTypeColor,
				Title:       colorCopy.Hex(),
				Color:       &colorCopy,
			}
		}
	}

	// 6. 单行有效 HTTP/HTTPS 链接
	if IsHTTPURL(trimmedText) {
		cleaned, removed, err := CleanURL(trimmedText)
		if err != nil {
			cleaned = trimmedText
		}
		return Classification{
			ContentType:     domain.ContentTypeLink,
			Title:           buildLinkTitle(trimmedText),
			CleanURL:        cleaned,
			RemovedTrackers: removed,
		}
	}

	// 7. 代码片段（语法结构特征与多行代码启发式）
	if trimmedText != "" {
		if lang, ok := DetectCodeLanguage(trimmedText); ok {
			return Classification{
				ContentType: domain.ContentTypeCode,
				Title:       buildCodeTitle(trimmedText, lang),
				Language:    lang,
			}
		}
	}

	// 8. 富文本（同时存在有效 HTML 与文本）
	if trimmedText != "" && isValidRichHTML(snap.HTML) {
		return Classification{
			ContentType: domain.ContentTypeRichText,
			Title:       truncateSingleLine(trimmedText, 48),
		}
	}

	// 9. 默认纯文本
	return Classification{
		ContentType: domain.ContentTypeText,
		Title:       truncateSingleLine(trimmedText, 48),
	}
}

/**
 * ExtractTemplateVars 从文本中提取全部合法的动态模板占位符（去重保序）。
 * @param text 待分析文本。
 * @returns 占位符字符串切片（如 ["{{date}}", "{{input:项目|AmberClipper}}"]）。
 */
func ExtractTemplateVars(text string) []string {
	matches := reTemplatePlaceholder.FindAllString(text, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(matches))
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		if _, exists := seen[m]; exists {
			continue
		}
		seen[m] = struct{}{}
		out = append(out, m)
	}
	return out
}

/**
 * DetectCodeLanguage 通过结构化语法解析与多特征启发式评分判断文本是否为程序代码并推断语言名。
 * @param text 待检测文本。
 * @returns language 为推断出的语言展示名（Go / TypeScript / Python / SQL / JSON / Shell / Swift / Rust / HTML / CSS / YAML），ok 表示是否判定为代码。
 */
func DetectCodeLanguage(text string) (language string, ok bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return "", false
	}

	// JSON 对象或数组（使用标准库精确校验，避免把普通数字或字符串误判为 JSON）。
	if (strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}")) ||
		(strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]")) {
		if json.Valid([]byte(trimmed)) && (strings.Contains(trimmed, ":") || strings.Contains(trimmed, ",")) {
			return "JSON", true
		}
	}

	// SQL 查询或 DDL 语句（单行与多行均可高置信度识别）。
	if reSQLStatement.MatchString(trimmed) {
		return "SQL", true
	}

	// HTML / XML 源码（要求以尖括号开头并包含闭合标签，区分普通富文本正文）。
	if strings.HasPrefix(trimmed, "<") && strings.HasSuffix(trimmed, ">") &&
		(strings.Contains(trimmed, "</") || strings.Contains(trimmed, "/>") || strings.HasPrefix(strings.ToLower(trimmed), "<!doctype html")) {
		return "HTML", true
	}

	// Shell Shebang 强信号
	if strings.HasPrefix(trimmed, "#!/") {
		if strings.Contains(firstLineOf(trimmed), "python") {
			return "Python", true
		}
		return "Shell", true
	}

	lines := splitNonEmptyLines(trimmed)
	multiLine := len(lines) >= 2

	scores := map[string]int{
		"Go":         scoreGo(trimmed, multiLine),
		"TypeScript": scoreTypeScript(trimmed, multiLine),
		"Python":     scorePython(trimmed, multiLine),
		"Shell":      scoreShell(trimmed, lines),
		"Swift":      scoreSwift(trimmed, multiLine),
		"Rust":       scoreRust(trimmed, multiLine),
		"CSS":        scoreCSS(trimmed, multiLine),
		"YAML":       scoreYAML(lines),
	}

	// 按固定优先级顺序选取最高分，确保同分时结果完全确定。
	order := []string{"Go", "TypeScript", "Python", "Swift", "Rust", "Shell", "CSS", "YAML"}
	bestLang := ""
	bestScore := 0
	for _, lang := range order {
		if s := scores[lang]; s > bestScore {
			bestScore = s
			bestLang = lang
		}
	}

	threshold := 4
	if !multiLine {
		threshold = 5
	}
	if bestScore >= threshold {
		return bestLang, true
	}
	return "", false
}

/**
 * scoreGo 评估文本符合 Go 语言语法的置信分。
 */
func scoreGo(text string, multiLine bool) int {
	score := 0
	if reGoPackage.MatchString(text) {
		score += 4
	}
	if reGoFunc.MatchString(text) {
		score += 4
	}
	if strings.Contains(text, ":=") {
		score += 2
	}
	if strings.Contains(text, "if err != nil") {
		score += 3
	}
	if reGoTypeDef.MatchString(text) {
		score += 4
	}
	if strings.Contains(text, "defer ") || strings.Contains(text, "fmt.") || strings.Contains(text, "context.Context") {
		score += 2
	}
	if multiLine && strings.Contains(text, "import (") {
		score += 3
	}
	return score
}

/**
 * scoreTypeScript 评估文本符合 TypeScript / JavaScript 语法的置信分。
 */
func scoreTypeScript(text string, multiLine bool) int {
	score := 0
	if reTSInterface.MatchString(text) {
		score += 4
	}
	if reTSImportFrom.MatchString(text) {
		score += 4
	}
	if reTSFunc.MatchString(text) {
		score += 3
	}
	if reTSVarDecl.MatchString(text) {
		score += 3
	}
	if strings.Contains(text, "=>") {
		score += 2
	}
	if strings.Contains(text, "console.log(") || strings.Contains(text, "Promise<") || strings.Contains(text, ": string") || strings.Contains(text, ": number") {
		score += 2
	}
	if multiLine && strings.Contains(text, "return ") && strings.Contains(text, "{") {
		score += 1
	}
	return score
}

/**
 * scorePython 评估文本符合 Python 语法的置信分。
 */
func scorePython(text string, multiLine bool) int {
	score := 0
	if rePyDef.MatchString(text) {
		score += 5
	}
	if rePyClass.MatchString(text) {
		score += 4
	}
	if rePyFromImport.MatchString(text) {
		score += 4
	}
	if strings.Contains(text, `if __name__ == "__main__":`) || strings.Contains(text, `if __name__ == '__main__':`) {
		score += 5
	}
	if multiLine && rePyImport.MatchString(text) {
		score += 2
	}
	if rePyElif.MatchString(text) || strings.Contains(text, "self.") {
		score += 2
	}
	return score
}

/**
 * scoreShell 评估文本符合 Shell 命令行或脚本特征的置信分。
 */
func scoreShell(text string, lines []string) int {
	score := 0
	matchedLines := 0
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if reShellCmd.MatchString(t) {
			matchedLines++
		}
	}
	if matchedLines >= 2 {
		score += 5
	} else if matchedLines == 1 && (strings.Contains(text, " | ") || strings.Contains(text, " && ") || strings.Contains(text, " --")) {
		score += 5
	}
	if reShellControl.MatchString(text) {
		score += 4
	}
	if strings.Contains(text, "fi\n") || strings.HasSuffix(text, "\nfi") {
		score += 2
	}
	return score
}

/**
 * scoreSwift 评估文本符合 Swift 语法的置信分。
 */
func scoreSwift(text string, multiLine bool) int {
	score := 0
	if reSwiftImport.MatchString(text) {
		score += 4
	}
	if reSwiftFunc.MatchString(text) {
		score += 4
	}
	if strings.Contains(text, "guard let ") || strings.Contains(text, "@MainActor") {
		score += 3
	}
	if multiLine && reSwiftStruct.MatchString(text) {
		score += 3
	}
	return score
}

/**
 * scoreRust 评估文本符合 Rust 语法的置信分。
 */
func scoreRust(text string, multiLine bool) int {
	score := 0
	if reRustFn.MatchString(text) {
		score += 5
	}
	if strings.Contains(text, "let mut ") || strings.Contains(text, "println!(") || strings.Contains(text, "Result<") {
		score += 3
	}
	if multiLine && reRustImpl.MatchString(text) {
		score += 3
	}
	return score
}

/**
 * scoreCSS 评估文本符合 CSS 样式规则特征的置信分。
 */
func scoreCSS(text string, multiLine bool) int {
	if !strings.Contains(text, "{") || !strings.Contains(text, "}") || !strings.Contains(text, ";") {
		return 0
	}
	matches := reCSSProp.FindAllString(text, -1)
	if len(matches) >= 2 && multiLine {
		return 5
	}
	if len(matches) >= 1 && reCSSSelector.MatchString(text) {
		return 4
	}
	return 0
}

/**
 * scoreYAML 评估多行键值对配置是否符合 YAML 特征。
 */
func scoreYAML(lines []string) int {
	if len(lines) < 3 {
		return 0
	}
	matched := 0
	indented := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") || trimmed == "---" {
			matched++
			continue
		}
		if reYAMLKV.MatchString(line) || strings.HasPrefix(trimmed, "- ") {
			matched++
			if strings.HasPrefix(line, "  ") {
				indented = true
			}
		}
	}
	if matched == len(lines) && indented {
		return 4
	}
	return 0
}

/**
 * decodeImageDimensions 轻量读取 PNG/JPEG/GIF 图像头信息获取像素宽高，避免整图解码开销。
 */
func decodeImageDimensions(data []byte) (int, int) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

/**
 * normalizeFilePaths 清洗文件路径切片并保留有效非空路径。
 */
func normalizeFilePaths(paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		trimmed = strings.TrimPrefix(trimmed, "file://")
		out = append(out, trimmed)
	}
	return out
}

/**
 * classifyFileOrFolder 根据本地 os.Stat 信息区分文件夹与文件，路径不可访问时按路径特征兜底判断。
 */
func classifyFileOrFolder(paths []string) domain.ContentType {
	if len(paths) == 0 {
		return domain.ContentTypeFile
	}
	first := paths[0]
	if info, err := os.Stat(first); err == nil {
		if info.IsDir() {
			return domain.ContentTypeFolder
		}
		return domain.ContentTypeFile
	}

	if strings.HasSuffix(first, "/") {
		return domain.ContentTypeFolder
	}
	base := filepath.Base(first)
	if base == "" || base == "/" || base == "." || base == ".." {
		return domain.ContentTypeFolder
	}
	if strings.HasPrefix(base, ".") {
		return domain.ContentTypeFile
	}
	if filepath.Ext(base) != "" {
		return domain.ContentTypeFile
	}
	if _, knownFile := extensionlessFileNames[strings.ToLower(base)]; knownFile {
		return domain.ContentTypeFile
	}
	return domain.ContentTypeFolder
}

/**
 * isValidRichHTML 判断 HTML 字符串是否包含有效标记结构。
 */
func isValidRichHTML(html string) bool {
	trimmed := strings.TrimSpace(html)
	if trimmed == "" {
		return false
	}
	return reHTMLTag.MatchString(trimmed)
}

/**
 * buildSecretTitle 生成敏感凭证卡片的脱敏标题，避免在标题栏泄露明文凭证。
 */
func buildSecretTitle(match privacy.SecretMatch) string {
	return fmt.Sprintf("%s · %s", match.Kind.Label(), match.Masked)
}

/**
 * buildImageTitle 生成图片卡片的简洁尺寸标题。
 * 标题会入库并随资料库同步，固定使用中文，显示时由界面换成当前语言；改动格式须同步修改显示处的识别。
 */
func buildImageTitle(w, h int) string {
	if w > 0 && h > 0 {
		return fmt.Sprintf("图片 %d×%d", w, h)
	}
	return "图片"
}

/**
 * buildFileTitle 生成文件或文件夹卡片的精简名称标题。
 * 标题会入库并随资料库同步，固定使用中文，显示时由界面换成当前语言；改动格式须同步修改显示处的识别。
 */
func buildFileTitle(paths []string) string {
	if len(paths) == 0 {
		return "文件"
	}
	first := strings.TrimRight(paths[0], "/")
	base := filepath.Base(first)
	if base == "" || base == "." || base == "/" {
		base = paths[0]
	}
	if len(paths) > 1 {
		return fmt.Sprintf("%s 等 %d 项", base, len(paths))
	}
	return base
}

/**
 * buildLinkTitle 提取链接域名作为精简卡片标题。
 */
func buildLinkTitle(rawURL string) string {
	if host := URLDomain(rawURL); host != "" {
		return host
	}
	return truncateSingleLine(rawURL, 48)
}

/**
 * buildCodeTitle 生成代码片段卡片标题（优先首行有效代码，附带语言回退）。
 */
func buildCodeTitle(text, lang string) string {
	first := truncateSingleLine(text, 44)
	if first != "" {
		return first
	}
	if lang != "" {
		return lang + " 代码片段"
	}
	return "代码片段"
}

/**
 * truncateSingleLine 提取文本首个非空行，压缩连续空白并按字符数安全截断。
 */
func truncateSingleLine(text string, maxRunes int) string {
	first := firstLineOf(text)
	if first == "" {
		return ""
	}
	collapsed := strings.Join(strings.Fields(first), " ")
	if maxRunes <= 0 || utf8.RuneCountInString(collapsed) <= maxRunes {
		return collapsed
	}
	runes := []rune(collapsed)
	return string(runes[:maxRunes]) + "…"
}

/**
 * firstLineOf 返回文本中第一条非空白行。
 */
func firstLineOf(text string) string {
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			return trimmed
		}
	}
	return ""
}

/**
 * splitNonEmptyLines 按换行拆分并过滤空行。
 */
func splitNonEmptyLines(text string) []string {
	rawLines := strings.Split(text, "\n")
	out := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		if strings.TrimSpace(line) != "" {
			out = append(out, strings.TrimRight(line, "\r"))
		}
	}
	return out
}
