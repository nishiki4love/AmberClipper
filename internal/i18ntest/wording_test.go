package i18ntest

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
)

func readCatalog(t *testing.T, lang string) map[string]string {
	t.Helper()
	data, err := os.ReadFile("../../locales/" + lang + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for key, v := range raw {
		if text, ok := v.(string); ok && !strings.HasPrefix(key, "@") {
			out[key] = text
		}
	}
	return out
}

/**
 * TestMessagesNameRealControls 验证提示里引用的界面名称与界面上的文字一致。中文用引号指明的名称若是另一条文案，
 * 英文也要用那条文案的英文原文来称呼，否则用户按提示找不到对应的栏目或按钮。
 */
func TestMessagesNameRealControls(t *testing.T) {
	zh, en := readCatalog(t, "zh-Hans"), readCatalog(t, "en")
	names := map[string][]string{}
	for key, text := range zh {
		names[text] = append(names[text], en[key])
	}
	quoted, englishQuoted := regexp.MustCompile(`[「“]([^」”{}]+)[」”]`), regexp.MustCompile(`“([^”{}]+)”`)
	checked := 0
	for key, text := range zh {
		for _, m := range quoted.FindAllStringSubmatch(text, -1) {
			controls := names[m[1]]
			if len(controls) == 0 {
				continue
			}
			checked++
			found := false
			for _, name := range controls {
				if quotes := englishQuoted.FindAllStringSubmatch(en[key], -1); len(quotes) == 0 {
					found = found || strings.Contains(en[key], name)
				} else {
					for _, q := range quotes {
						found = found || q[1] == name
					}
				}
			}
			if !found {
				t.Errorf("%s 引用「%s」，英文应写作 %q，实际为 %q", key, m[1], controls, en[key])
			}
		}
	}
	if checked < 5 {
		t.Errorf("只核对了 %d 处引用，匹配规则可能已失效", checked)
	}
}

/**
 * TestWordingAvoidsKnownConfusion 验证两类容易误解的说法：Pin 只指贴到桌面，条目置顶一律说 keep at top；
 * 文案中不出现仓库内的文档名与写死的版本号。
 */
func TestWordingAvoidsKnownConfusion(t *testing.T) {
	zh, en := readCatalog(t, "zh-Hans"), readCatalog(t, "en")
	pin := regexp.MustCompile(`(?i)\b(un)?pin(ned|ning)?\b`)
	internal := regexp.MustCompile(`\.md\b|\bv?\d+\.\d+\.\d+\b`)
	for key, text := range zh {
		if strings.Contains(text, "置顶") && pin.MatchString(en[key]) {
			t.Errorf("%s 说的是置顶，英文却用了 pin：%q", key, en[key])
		}
		for _, v := range []string{text, en[key]} {
			if internal.MatchString(v) {
				t.Errorf("%s 含有内部文档名或写死的版本号：%q", key, v)
			}
		}
	}
	if text := en["toolsQueueUndo"]; strings.Contains(strings.ToLower(text), "undo") {
		t.Errorf("撤销出队只把条目放回队首，不会撤回已粘贴的内容，按钮不应写作 %q", text)
	}
}
