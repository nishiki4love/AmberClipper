package domain

import "errors"

var (
	/** ErrNotFound 表示目标记录、分组或配置不存在。 */
	ErrNotFound = errors.New("domain: record not found")
	/** ErrInvalidArgument 表示传入参数不符合业务规则约束。 */
	ErrInvalidArgument = errors.New("domain: invalid argument")
	/** ErrDuplicateShortcut 表示快捷键与其他全局动作存在键位冲突。 */
	ErrDuplicateShortcut = errors.New("domain: duplicate global shortcut")
	/** ErrSystemPinboardProtected 表示内置系统分组受保护，禁止删除或破坏性变更。 */
	ErrSystemPinboardProtected = errors.New("domain: system pinboard is protected")
	/** ErrPermissionDenied 表示缺少执行目标操作所需的系统权限。 */
	ErrPermissionDenied = errors.New("domain: system permission denied")
)
