package domain

import "errors"

var (
	/** ErrNotFound 表示目标记录、分组或配置不存在。 */
	ErrNotFound = errors.New("domain: record not found")
	/** ErrInvalidArgument 表示传入参数不符合业务规则约束。 */
	ErrInvalidArgument = errors.New("domain: invalid argument")
	/** ErrItemChanged 表示条目内容已不是调用方编辑时所见的版本，本次写入没有执行。 */
	ErrItemChanged = errors.New("domain: clip item changed since it was read")
	/** ErrDuplicateShortcut 表示快捷键与其他全局动作存在键位冲突。 */
	ErrDuplicateShortcut = errors.New("domain: duplicate global shortcut")
	/** ErrSystemPinboardProtected 表示内置系统分组受保护，禁止删除或破坏性变更。 */
	ErrSystemPinboardProtected = errors.New("domain: system pinboard is protected")
	/** ErrPermissionDenied 表示缺少执行目标操作所需的系统权限。 */
	ErrPermissionDenied = errors.New("domain: system permission denied")
	/** ErrQueueEmpty 表示顺序粘贴队列当前没有待出队条目。 */
	ErrQueueEmpty = errors.New("domain: paste queue is empty")
	/** ErrVaultLocked 表示加密私密分组当前处于锁定状态，需解锁后方可访问。 */
	ErrVaultLocked = errors.New("domain: encrypted vault is locked")
	/** ErrInvalidPassphrase 表示输入的私密分组口令未通过校验。 */
	ErrInvalidPassphrase = errors.New("domain: invalid vault passphrase")
	/** ErrInvalidRecoveryKey 表示输入的一次性恢复密钥格式非法或校验未通过。 */
	ErrInvalidRecoveryKey = errors.New("domain: invalid vault recovery key")
	/** ErrRecoveryKeyUsed 表示该一次性恢复密钥已被消费并作废。 */
	ErrRecoveryKeyUsed = errors.New("domain: recovery key already used")
	/** ErrInvalidRule 表示智能分组规则树存在非法字段、运算符、正则或边界范围。 */
	ErrInvalidRule = errors.New("domain: invalid smart pinboard rule")
	/** ErrModelChecksumMismatch 表示离线 OCR 模型文件 SHA-256 校验未通过。 */
	ErrModelChecksumMismatch = errors.New("domain: ocr model sha256 checksum mismatch")
	/** ErrModelNotInstalled 表示目标离线增强 OCR 模型尚未下载安装。 */
	ErrModelNotInstalled = errors.New("domain: ocr model not installed")
	/** ErrModelSourceUnconfigured 表示离线 OCR 模型的发布地址或校验摘要仍为占位值，禁止发起下载与加载。 */
	ErrModelSourceUnconfigured = errors.New("domain: ocr model source is not configured")
	/**
	 * ErrEncryptedItemImmutable 表示该操作会把明文写进密文行、让密文行脱离所属私密分组，
	 * 或把明文行直接放进私密分组。这类变更只能经由 VaultService 加解密后完成。
	 */
	ErrEncryptedItemImmutable = errors.New("domain: encrypted clip item must be changed through vault service")
	/** ErrVaultNotEmpty 表示私密分组内仍有密文条目，此时销毁密钥会让内容永久无法解密。 */
	ErrVaultNotEmpty = errors.New("domain: encrypted vault still contains items")
	/** ErrVaultClosed 表示私密分组服务已随应用退出关闭，此后不再接受解锁。 */
	ErrVaultClosed = errors.New("domain: vault service is closed")
	/**
	 * ErrPlaintextResidue 表示条目已经加密并提交，但旧明文的磁盘清理没有全部完成。
	 * 收到该错误时数据没有丢失，调用方应提示用户并稍后重试 VaultService.PurgePlaintextResidue。
	 */
	ErrPlaintextResidue = errors.New("domain: encrypted item saved but plaintext residue cleanup incomplete")
)
