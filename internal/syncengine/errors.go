package syncengine

import (
	"errors"
	"fmt"
)

var (
	/** ErrDisabled 表示同步未启用或未选择传输方式，此时引擎不会产生任何网络活动。 */
	ErrDisabled = errors.New("syncengine: sync is disabled")
	/** ErrAlreadyRunning 表示引擎已经启动，修改配置需要先 Stop。 */
	ErrAlreadyRunning = errors.New("syncengine: engine is already running")
	/** ErrNotRunning 表示引擎未启动，或操作所需的传输方式没有启用。 */
	ErrNotRunning = errors.New("syncengine: engine is not running")
	/** ErrInsecureURL 表示 WebDAV 地址不是 HTTPS，且目标不是本机回环地址。 */
	ErrInsecureURL = errors.New("syncengine: webdav url must use https")
	/** ErrPassphraseRequired 表示本次运行还没有提供同步口令，钥匙串中也没有保存组密钥。 */
	ErrPassphraseRequired = errors.New("syncengine: sync passphrase required")
	/** ErrWeakPassphrase 表示新建同步空间时口令过短。服务器持有口令包裹的密钥，可以离线穷举。 */
	ErrWeakPassphrase = errors.New("syncengine: sync passphrase is too short")
	/** ErrWrongPassphrase 表示口令错误，或服务器上的密钥文件被改动。两者在密码学上无法区分。 */
	ErrWrongPassphrase = errors.New("syncengine: wrong sync passphrase or damaged key file")
	/** ErrRemoteReset 表示本机曾经同步过，但服务器上的同步空间已经不存在。需要用户确认后才会重建。 */
	ErrRemoteReset = errors.New("syncengine: remote sync space is gone")
	/** ErrUnauthorized 表示 WebDAV 服务器拒绝了账号或密码。 */
	ErrUnauthorized = errors.New("syncengine: webdav server rejected credentials")
	/** ErrRemoteQuota 表示 WebDAV 服务器空间不足或拒绝该大小的文件。 */
	ErrRemoteQuota = errors.New("syncengine: webdav storage quota exceeded")
	/** ErrTooLarge 表示对端返回的数据超过上限。 */
	ErrTooLarge = errors.New("syncengine: remote data exceeds size limit")
	/** ErrTampered 表示密文认证失败、哈希链不连续或内容格式非法。 */
	ErrTampered = errors.New("syncengine: remote data failed integrity check")
	/** ErrRollback 表示服务器给出了比本机已经见过的更旧的状态。 */
	ErrRollback = errors.New("syncengine: remote data was rolled back")
	/** ErrMissingBatch 表示服务器缺少应当存在的批次。 */
	ErrMissingBatch = errors.New("syncengine: remote batch is missing")
	/** ErrNoDeviceReachable 表示局域网内没有可以连接的已配对设备。 */
	ErrNoDeviceReachable = errors.New("syncengine: no paired device reachable")
	/** ErrRevoked 表示两台设备之一已经撤销配对，继续同步需要重新配对。 */
	ErrRevoked = errors.New("syncengine: pairing with this device was revoked")
	/** ErrPairingClosed 表示配对窗口没有打开或已经到期。 */
	ErrPairingClosed = errors.New("syncengine: pairing window is closed")
	/**
	 * ErrPairingInterrupted 表示显示配对码之后连接中断。局域网内的其他人可以切断连接再冒名顶替，
	 * 因此本轮窗口随之关闭，需要用户重新打开并重新核对。它同时满足 errors.Is(err, ErrPairingClosed)。
	 */
	ErrPairingInterrupted = fmt.Errorf("%w: connection lost after the code was shown", ErrPairingClosed)
	/**
	 * ErrPairingChanged 表示提交确认时，用户核对过的那次配对已经不是当前这一次。
	 * 它同时满足 errors.Is(err, ErrPairingClosed)。
	 */
	ErrPairingChanged = fmt.Errorf("%w: confirmed code is no longer current", ErrPairingClosed)
	/** ErrPairingLocked 表示本次窗口内的失败次数已达上限。 */
	ErrPairingLocked = errors.New("syncengine: too many failed pairing attempts")
	/** ErrPairingRejected 表示任意一端确认两边的配对码不一致，或主动取消。 */
	ErrPairingRejected = errors.New("syncengine: pairing was rejected")
	/** ErrPairingBusy 表示已有一台设备正在配对。 */
	ErrPairingBusy = errors.New("syncengine: another pairing is in progress")
	/** ErrSameDevice 表示对端与本机使用同一个设备标识，通常是整个资料库被复制到了另一台电脑，且取不到本机标识来识别这种情况。 */
	ErrSameDevice = errors.New("syncengine: peer shares this device id")
	/** ErrSecretStore 表示系统钥匙串不可用，凭证只在本次运行中有效。 */
	ErrSecretStore = errors.New("syncengine: system secret store unavailable")
)
