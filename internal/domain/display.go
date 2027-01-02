/**
 * @file internal/domain/display.go
 * @description 把库内固定的中文名称与自动标题转换为当前界面语言。
 * 资料库与同步始终使用中文原文，语言切换不改写任何记录；这里的结果只能用于展示，不可存储、比较或作为编辑框初值。
 */
package domain

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/nishiki4love/AmberClipper/locales"
)

/** annotatedTitleSuffix 为标注另存时写入标题末尾的固定说明。 */
const annotatedTitleSuffix = "（已标注）"

/** autoImageTitle 匹配由本应用生成的图片标题，尺寸与张数由截图、剪贴板和拼图模块写入。 */
var autoImageTitle = regexp.MustCompile(`^(?:(截图|长截图|图片) (\d+×\d+)|拼图 · (\d+) 张|(图片))$`)

/** boardConflictTitle 匹配同步模块为落败的分组设置保存的副本标题，正文首行就是分组名称，可用来确认不是用户自拟。 */
var boardConflictTitle = regexp.MustCompile(`^分组「(.*)」的另一版本$`)

/**
 * DisplayName 返回分组的展示名称。系统内置分组保持原名时换成当前语言，改过名的分组与自建分组原样返回。
 */
func (p Pinboard) DisplayName() string {
	if !p.IsSystem {
		return p.Name
	}
	switch p.Name {
	case "常用片段":
		return locales.DomainBoardSnippets()
	case "网页书签":
		return locales.DomainBoardBookmarks()
	case "代码与色值":
		return locales.DomainBoardCodeColors()
	default:
		return p.Name
	}
}

/**
 * DisplayTitle 返回记录标题的展示文本。只转换能确认由本应用生成的标题：图片的尺寸标题、标注后缀、多个文件的汇总标题、
 * 敏感凭证的类型前缀与同步保留的分组副本。
 * 其余标题视为用户内容，原样返回；没有标题时返回空字符串。
 */
func (i ClipItem) DisplayTitle() string {
	title := strings.TrimSpace(i.Title)
	switch i.ContentType {
	case ContentTypeImage:
		// 来源不明时（例如原记录已删除的队列条目），前半段本身是自动标题也足以确认后缀由本应用写入。
		if base, ok := strings.CutSuffix(title, annotatedTitleSuffix); ok && base != "" &&
			(i.SourceType == SourceTypeLocalScreenshot || i.SourceType == "" && autoImageTitle.MatchString(base)) {
			i.Title = base
			return locales.DomainTitleAnnotated(i.DisplayTitle())
		}
		return displayImageTitle(title)
	case ContentTypeFile, ContentTypeFolder:
		return displayFilesTitle(title, i.ContentText)
	case ContentTypeText:
		if m := boardConflictTitle.FindStringSubmatch(title); m != nil {
			if first, _, _ := strings.Cut(i.ContentText, "\n"); strings.TrimSpace(first) == strings.TrimSpace(m[1]) {
				// 副本没有系统分组标记，只能按原名识别。自建分组恰好与内置分组同名时也会显示译名，正文仍保留原名可供核对。
				return locales.DomainTitleBoardConflict(Pinboard{Name: m[1], IsSystem: true}.DisplayName())
			}
		}
	case ContentTypeSecret:
		if kind, masked, ok := strings.Cut(title, " · "); ok {
			if label := displaySecretKind(kind); label != "" {
				return label + " · " + masked
			}
		}
	}
	return title
}

/** displayFilesTitle 把多个文件的自动标题换成当前语言。标题入库时固定为中文，数量与正文路径一致才视为自动生成，其余原样返回。 */
func displayFilesTitle(title, paths string) string {
	count := 0
	for line := range strings.Lines(paths) {
		if strings.TrimSpace(line) != "" {
			count++
		}
	}
	if name, ok := strings.CutSuffix(title, fmt.Sprintf(" 等 %d 项", count)); ok && count > 1 {
		return locales.DomainTitleFiles(name, count)
	}
	return title
}

func displayImageTitle(title string) string {
	m := autoImageTitle.FindStringSubmatch(title)
	if m == nil {
		return title
	}
	switch {
	case m[1] == "截图":
		return locales.DomainTitleScreenshot(m[2])
	case m[1] == "长截图":
		return locales.DomainTitleScroll(m[2])
	case m[1] == "图片":
		return locales.DomainTitleImage(m[2])
	case m[3] != "":
		n, err := strconv.Atoi(m[3])
		if err != nil {
			return title
		}
		return locales.DomainTitleCollage(n)
	default:
		return locales.DomainTypeImage()
	}
}

/** displaySecretKind 把 privacy.SecretKind.Label 写入标题的固定类型名换成当前语言，无法识别时返回空字符串。 */
func displaySecretKind(kind string) string {
	switch kind {
	case "私钥":
		return locales.DomainSecretPrivateKey()
	case "云平台密钥":
		return locales.DomainSecretCloudKey()
	case "API 密钥":
		return locales.DomainSecretAPIKey()
	case "JWT 令牌":
		return locales.DomainSecretJWT()
	case "身份证号":
		return locales.DomainSecretIDCard()
	case "银行卡号":
		return locales.DomainSecretBankCard()
	case "手机号":
		return locales.DomainSecretPhone()
	case "邮箱":
		return locales.DomainSecretEmail()
	case "敏感凭证":
		return locales.DomainTypeSecret()
	default:
		return ""
	}
}
