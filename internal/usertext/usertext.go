/**
 * @file internal/usertext/usertext.go
 * @description 让错误同时携带固定的日志文本与随界面语言变化的展示文本。
 * Error() 不随语言改变，可放心写日志或用 errors.Is 比较；界面只通过 Reason 取文案，每次调用都按当前语言生成。
 */
package usertext

import (
	"errors"
	"strings"
)

/** userError 为带有展示文案的错误。 */
type userError struct {
	err error
	say func() string
}

func (e *userError) Error() string { return e.err.Error() }
func (e *userError) Unwrap() error { return e.err }

/**
 * New 创建一个可展示的错误，可直接用作包级变量。
 * @param log 写入日志的固定文本。
 * @param say 返回当前语言的文案，通常直接传入 locales 的函数。
 */
func New(log string, say func() string) error {
	return &userError{err: errors.New(log), say: say}
}

/**
 * Wrap 为已有错误附加展示文案，errors.Is 与 errors.As 仍能找到原错误。err 为空时返回 nil。
 */
func Wrap(err error, say func() string) error {
	if err == nil {
		return nil
	}
	return &userError{err: err, say: say}
}

/**
 * Reason 返回错误在界面中的说明，用于“操作失败：原因”一类提示。
 * 外层包装的文字原样保留，只替换最外层可展示错误的那一段；没有展示文案的错误返回 err.Error()。
 */
func Reason(err error) string {
	if err == nil {
		return ""
	}
	full := err.Error()
	var u *userError
	if !errors.As(err, &u) {
		return full
	}
	text := u.say()
	if inner := u.Error(); inner != "" && strings.Contains(full, inner) {
		return strings.Replace(full, inner, text, 1)
	}
	return text
}
