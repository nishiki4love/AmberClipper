/**
 * @file internal/ui/live_text.go
 * @description 让留在信号里的提示随界面语言重新生成。
 */
package ui

import "github.com/egoist/mygo/ui"

/**
 * liveText 记住写入提示信号的文案出自哪个函数。语言切换时绑定会重新取文案，信号里的旧文案不必改写；
 * 上层随后直接写入其他文字时，以信号内容为准。只在界面线程使用。
 */
type liveText struct {
	said string
	say  func() string
}

/** set 以当前语言写入提示，并记住取文案的函数。 */
func (l *liveText) set(sig *ui.Signal[string], say func() string) {
	l.said, l.say = say(), say
	sig.Set(l.said)
}

/** text 在绑定中返回信号当前提示的最新语言版本。 */
func (l *liveText) text(sig *ui.Signal[string]) string {
	return l.current(sig.Get())
}

/** current 在绑定中返回 msg 的最新语言版本，msg 来自其他写入方时原样返回。 */
func (l *liveText) current(msg string) string {
	if msg != "" && msg == l.said {
		if now := l.say(); now != "" {
			return now
		}
	}
	return msg
}
