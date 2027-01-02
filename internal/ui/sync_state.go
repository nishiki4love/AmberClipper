/**
 * @file internal/ui/sync_state.go
 * @description 偏好设置「同步」分页的独立状态模型：总开关、传输方式、WebDAV 凭证草稿、
 * 局域网配对、同步状态与冲突副本。本文件不发起任何网络请求，全部动作经 SyncSettingsActions 交给上层。
 */
package ui

import (
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/locales"
)

/** minSyncPassphraseRunes 为同步口令最短字符数。口令是服务器被攻破后的唯一屏障，比私密分组要求更长。 */
const minSyncPassphraseRunes = 8

/**
 * SyncPhase 表示最近一次同步所处的阶段。
 */
type SyncPhase string

const (
	/** SyncPhaseIdle 表示没有同步在进行，且尚无错误。 */
	SyncPhaseIdle SyncPhase = "idle"
	/** SyncPhaseSyncing 表示正在同步。 */
	SyncPhaseSyncing SyncPhase = "syncing"
	/** SyncPhaseFailed 表示最近一次同步失败，原因见 SyncStatus.Error。 */
	SyncPhaseFailed SyncPhase = "failed"
)

/**
 * SyncStatus 为同步引擎上报的状态快照，零值表示从未同步。
 */
type SyncStatus struct {
	Phase SyncPhase
	/** LastSyncedAt 为最近一次成功同步的时间，零值表示从未成功。 */
	LastSyncedAt time.Time
	/** Uploaded 与 Downloaded 为最近一次成功同步的条数。 */
	Uploaded, Downloaded int
	/** Error 为可直接展示的失败原因，不得包含密码、口令或条目内容。 */
	Error string
	/** RemoteMissing 表示服务器上的同步空间已不存在，界面会提供重建入口，重建前不再自动同步。 */
	RemoteMissing bool
	/** ClockHeldUntil 非零时，有记录的时间领先本机过多而暂未写入，最迟到该时间补齐。 */
	ClockHeldUntil time.Time
}

/**
 * SyncSpaceDevice 为接入同一 WebDAV 同步空间的其他设备。
 */
type SyncSpaceDevice struct {
	DeviceID string
	Name     string
	/** LastSeenAt 为该设备最近一次上传的时间。 */
	LastSeenAt time.Time
}

/**
 * SyncTestPhase 表示 WebDAV 连接测试的阶段。
 */
type SyncTestPhase string

const (
	/** SyncTestIdle 表示尚未测试。 */
	SyncTestIdle SyncTestPhase = ""
	/** SyncTestRunning 表示正在保存并测试。 */
	SyncTestRunning SyncTestPhase = "running"
	/** SyncTestPassed 表示连接成功。 */
	SyncTestPassed SyncTestPhase = "passed"
	/** SyncTestFailed 表示连接失败。 */
	SyncTestFailed SyncTestPhase = "failed"
)

/**
 * SyncWebDAVSubmission 为一次提交的 WebDAV 配置。Password 与 Passphrase 只在本次回调中出现，
 * 上层应写入系统钥匙串后立即丢弃；为空表示沿用已保存的值。
 */
type SyncWebDAVSubmission struct {
	URL        string
	Username   string
	Password   string
	Passphrase string
	/** Test 为 true 时上层须在凭证保存完成之后测试连接，并用 SetTestResult 返回结果。 */
	Test bool
}

/**
 * String 隐去密码与口令，避免配置被顺手打进日志时泄漏。
 */
func (c SyncWebDAVSubmission) String() string {
	return fmt.Sprintf("SyncWebDAVSubmission{URL: %q, Username: %q, Test: %t}", c.URL, c.Username, c.Test)
}

/**
 * SyncDiscoveredDevice 为局域网内发现的未配对设备。
 */
type SyncDiscoveredDevice struct {
	DeviceID string
	Name     string
	Address  string
}

/**
 * SyncPairingPhase 表示配对流程的阶段。
 */
type SyncPairingPhase string

const (
	/** SyncPairingNone 表示没有配对在进行。 */
	SyncPairingNone SyncPairingPhase = ""
	/** SyncPairingConnecting 表示正在与对方建立加密连接，尚无配对码。 */
	SyncPairingConnecting SyncPairingPhase = "connecting"
	/** SyncPairingCompare 表示双方已显示配对码，等待用户核对。 */
	SyncPairingCompare SyncPairingPhase = "compare"
	/** SyncPairingWaiting 表示本机已确认，等待对方确认。 */
	SyncPairingWaiting SyncPairingPhase = "waiting"
	/** SyncPairingFailed 表示配对失败或被对方取消。 */
	SyncPairingFailed SyncPairingPhase = "failed"
)

/**
 * SyncPairing 为一次进行中的配对。
 */
type SyncPairing struct {
	Phase      SyncPairingPhase
	DeviceID   string
	DeviceName string
	/** Code 为双方各自独立算出的 6 位配对码。 */
	Code string
	/** Incoming 表示由对方发起。 */
	Incoming bool
	/** Error 为失败原因。 */
	Error string
}

/**
 * SyncSettingsActions 为同步分页向上层抛出的回调。全部在 UI 线程触发，耗时工作须转到后台，
 * 结果经 SyncSettingsState 的 Set 系列方法在 UI 线程写回。偏好项在回调触发前已经保存。
 */
type SyncSettingsActions struct {
	/** OnOpen 在分页展示时触发，供上层刷新凭证状态、设备、冲突副本与同步状态。不得因此联网。 */
	OnOpen func()
	/** OnToggleEnabled 总开关变化后触发。关闭时上层须停止全部同步与局域网广播。 */
	OnToggleEnabled func(enabled bool)
	/** OnSelectTransport 传输方式变化后触发。 */
	OnSelectTransport func(transport domain.SyncTransport)
	/**
	 * OnSubmitWebDAV 提交 WebDAV 配置。上层须先把凭证写入系统钥匙串，再按 Test 决定是否测试连接；
	 * 写入可能失败，因此由上层提示保存结果，并用 SetCredentialsSaved 更新界面。
	 */
	OnSubmitWebDAV func(cfg SyncWebDAVSubmission)
	/** OnSyncNow 立即同步一次。 */
	OnSyncNow func()
	/** OnRecreateRemote 经二次确认后在服务器上重建同步空间。 */
	OnRecreateRemote func()
	/** OnChangePassphrase 经二次确认后更换同步口令，结束后须调用 FinishPassphraseChange。口令只在本次回调中出现。 */
	OnChangePassphrase func(next string)
	/** OnForgetCredentials 经二次确认后从系统钥匙串删除同步密码与密钥。 */
	OnForgetCredentials func()
	/** OnSetInterval 自动同步间隔变化后触发。 */
	OnSetInterval func(minutes int)
	/** OnSetDeviceName 本机展示名称变化后触发。 */
	OnSetDeviceName func(name string)
	/** OnToggleIncludeImages 图片同步开关变化后触发。 */
	OnToggleIncludeImages func(enabled bool)
	/** OnRefreshDevices 重新搜索局域网设备，结果经 SetDiscovered 返回。 */
	OnRefreshDevices func()
	/** OnSetPairingWindow 打开或关闭本机的配对窗口，实际状态经 SetPairingWindow 返回。 */
	OnSetPairingWindow func(open bool)
	/** OnStartPairing 向指定设备发起配对，进展经 SetPairing 返回。 */
	OnStartPairing func(deviceID string)
	/** OnConfirmPairing 用户确认两端配对码一致。 */
	OnConfirmPairing func(deviceID string)
	/** OnCancelPairing 用户取消或拒绝配对，上层须立即断开该连接。 */
	OnCancelPairing func(deviceID string)
	/** OnRevokePeer 经二次确认后撤销一台已配对设备。 */
	OnRevokePeer func(deviceID string)
	/** OnReloadConflicts 重新加载冲突副本，结果经 SetConflicts 返回。 */
	OnReloadConflicts func()
	/** OnRestoreConflict 把冲突副本恢复为一条新的历史记录。 */
	OnRestoreConflict func(conflictID int64)
	/** OnDismissConflict 经二次确认后删除冲突副本。 */
	OnDismissConflict func(conflictID int64)
}

/**
 * SyncSettingsState 持有同步分页的全部响应式状态。
 */
type SyncSettingsState struct {
	Enabled         *ui.Signal[bool]
	Transport       *ui.Signal[domain.SyncTransport]
	IncludeImages   *ui.Signal[bool]
	IntervalMinutes *ui.Signal[int]

	/** URLDraft、UsernameDraft 与 DeviceNameDraft 为可持久化字段的输入草稿。 */
	URLDraft        *ui.Signal[string]
	UsernameDraft   *ui.Signal[string]
	DeviceNameDraft *ui.Signal[string]
	/** 以下三项为敏感草稿，提交、离开分页、关闭设置或隐藏面板时清空，任何情况下都不落库。 */
	PasswordDraft          *ui.Signal[string]
	PassphraseDraft        *ui.Signal[string]
	PassphraseConfirmDraft *ui.Signal[string]
	/** PasswordSaved 与 PassphraseSaved 表示系统钥匙串中已有对应凭证。 */
	PasswordSaved   *ui.Signal[bool]
	PassphraseSaved *ui.Signal[bool]
	/** PasswordServer 为已保存密码所属的服务器，为空表示不作限制。地址换到别的服务器后必须重新填写密码。 */
	PasswordServer *ui.Signal[string]
	/** Unavailable 为本次运行不能同步的原因，非空时分页只展示说明，不提供任何启用入口。 */
	Unavailable *ui.Signal[string]

	/** FormError 为提交前的校验提示，TestPhase 与 TestMessage 为连接测试结果。 */
	FormError   *ui.Signal[string]
	TestPhase   *ui.Signal[SyncTestPhase]
	TestMessage *ui.Signal[string]
	/** ChangingPassphrase 表示正在更换同步口令。 */
	ChangingPassphrase *ui.Signal[bool]

	Status      *ui.Signal[SyncStatus]
	Discovering *ui.Signal[bool]
	Discovered  *ui.Signal[[]SyncDiscoveredDevice]
	/** PairingWindow 表示本机正在接受其他设备的配对请求，到期后由上层关闭。 */
	PairingWindow *ui.Signal[bool]
	Peers         *ui.Signal[[]domain.SyncPeer]
	/** SpaceDevices 为 WebDAV 同步空间中的其他设备。 */
	SpaceDevices *ui.Signal[[]SyncSpaceDevice]
	Pairing      *ui.Signal[SyncPairing]
	/** Conflicts 为冲突副本列表，内容是明文，安全模糊时界面会遮挡。 */
	Conflicts *ui.Signal[[]domain.SyncConflict]

	/** Actions 为上层回调集合。 */
	Actions SyncSettingsActions

	/** savedURL、savedUsername 与 savedDeviceName 记录已持久化的值，外部设置刷新时据此避免覆盖正在输入的草稿。 */
	savedURL, savedUsername, savedDeviceName string

	/** formProblem 与 formText 记录本包最近一次写入 FormError 的文案及其来源，语言切换后据此重新生成。 */
	formProblem func() string
	formText    string
	/** pairingError 为本包写入 Pairing.Error 的文案及其来源。 */
	pairingError liveText
}

/**
 * NewSyncSettingsState 创建同步分页状态模型，默认关闭。
 */
func NewSyncSettingsState(actions SyncSettingsActions) *SyncSettingsState {
	return &SyncSettingsState{
		Enabled:                ui.NewSignal(false),
		Transport:              ui.NewSignal(domain.SyncTransportNone),
		IncludeImages:          ui.NewSignal(false),
		IntervalMinutes:        ui.NewSignal(domain.DefaultSyncIntervalMinutes),
		URLDraft:               ui.NewSignal(""),
		UsernameDraft:          ui.NewSignal(""),
		DeviceNameDraft:        ui.NewSignal(""),
		PasswordDraft:          ui.NewSignal(""),
		PassphraseDraft:        ui.NewSignal(""),
		PassphraseConfirmDraft: ui.NewSignal(""),
		PasswordSaved:          ui.NewSignal(false),
		PassphraseSaved:        ui.NewSignal(false),
		PasswordServer:         ui.NewSignal(""),
		Unavailable:            ui.NewSignal(""),
		FormError:              ui.NewSignal(""),
		TestPhase:              ui.NewSignal(SyncTestIdle),
		TestMessage:            ui.NewSignal(""),
		ChangingPassphrase:     ui.NewSignal(false),
		Status:                 ui.NewSignal(SyncStatus{Phase: SyncPhaseIdle}),
		Discovering:            ui.NewSignal(false),
		Discovered:             ui.NewSignalFunc([]SyncDiscoveredDevice{}, nil),
		PairingWindow:          ui.NewSignal(false),
		Peers:                  ui.NewSignalFunc([]domain.SyncPeer{}, nil),
		SpaceDevices:           ui.NewSignalFunc([]SyncSpaceDevice{}, nil),
		Pairing:                ui.NewSignal(SyncPairing{}),
		Conflicts:              ui.NewSignalFunc([]domain.SyncConflict{}, nil),
		Actions:                actions,
	}
}

/**
 * setFormError 写入表单提示，并记住文案来源。提示会一直留到下次提交，期间用户可能切换语言。
 */
func (y *SyncSettingsState) setFormError(problem func() string) {
	y.formProblem, y.formText = problem, problem()
	y.FormError.Set(y.formText)
}

/**
 * formErrorText 返回当前语言的表单提示。上层直接写入 FormError 的文本原样展示。
 */
func (y *SyncSettingsState) formErrorText() string {
	text := y.FormError.Get()
	if text != "" && text == y.formText {
		return y.formProblem()
	}
	return text
}

/**
 * ClearSecrets 清空密码与同步口令草稿。
 */
func (y *SyncSettingsState) ClearSecrets() {
	y.PasswordDraft.Set("")
	y.PassphraseDraft.Set("")
	y.PassphraseConfirmDraft.Set("")
}

/**
 * ClearUnsubmittedSecrets 在离开界面时清空没有提交的密码与口令，并在确有内容被清空时说明，用户回来后不会以为是自己没填。
 */
func (y *SyncSettingsState) ClearUnsubmittedSecrets() {
	if y.PasswordDraft.Peek()+y.PassphraseDraft.Peek()+y.PassphraseConfirmDraft.Peek() == "" {
		return
	}
	y.ClearSecrets()
	y.setFormError(locales.SyncDraftsCleared)
}

/**
 * SetPasswordServer 登记已保存密码所属的服务器，取值见 WebDAVOrigin。
 */
func (y *SyncSettingsState) SetPasswordServer(origin string) {
	y.PasswordServer.Set(origin)
}

/**
 * SetUnavailable 说明本次运行不能同步的原因，空值恢复正常。
 */
func (y *SyncSettingsState) SetUnavailable(reason string) {
	y.Unavailable.Set(strings.TrimSpace(reason))
}

/**
 * SetCredentialsSaved 更新钥匙串中是否已有密码与同步口令，界面据此提示可以留空。
 */
func (y *SyncSettingsState) SetCredentialsSaved(password, passphrase bool) {
	y.PasswordSaved.Set(password)
	y.PassphraseSaved.Set(passphrase)
}

/**
 * SetTestResult 写回连接测试结果。
 * @param message 可直接展示的说明，不得包含密码或口令。
 */
func (y *SyncSettingsState) SetTestResult(ok bool, message string) {
	phase := SyncTestFailed
	if ok {
		phase = SyncTestPassed
	}
	y.TestPhase.Set(phase)
	y.TestMessage.Set(strings.TrimSpace(message))
}

/**
 * SetStatus 写回同步状态。
 */
func (y *SyncSettingsState) SetStatus(status SyncStatus) {
	status.Error = strings.TrimSpace(status.Error)
	y.Status.Set(status)
}

/**
 * SetDiscovered 写回局域网搜索结果并结束搜索态。
 */
func (y *SyncSettingsState) SetDiscovered(devices []SyncDiscoveredDevice) {
	y.Discovering.Set(false)
	y.Discovered.Set(append([]SyncDiscoveredDevice{}, devices...))
}

/**
 * SetPairingWindow 写回本机配对窗口的实际状态。
 */
func (y *SyncSettingsState) SetPairingWindow(open bool) {
	y.PairingWindow.Set(open)
}

/**
 * SetPeers 写回已配对设备列表。
 */
func (y *SyncSettingsState) SetPeers(peers []domain.SyncPeer) {
	y.Peers.Set(append([]domain.SyncPeer{}, peers...))
}

/**
 * SetSpaceDevices 写回 WebDAV 同步空间中的其他设备。
 */
func (y *SyncSettingsState) SetSpaceDevices(devices []SyncSpaceDevice) {
	if !slices.Equal(devices, y.SpaceDevices.Peek()) {
		y.SpaceDevices.Set(append([]SyncSpaceDevice{}, devices...))
	}
}

/**
 * FinishPassphraseChange 结束一次更换口令，结果文案由上层经 PanelState 的提示方法展示。
 */
func (y *SyncSettingsState) FinishPassphraseChange() {
	y.ChangingPassphrase.Set(false)
}

/**
 * hasStoredCredentials 判断钥匙串里是否可能留有同步凭证。停用同步后不读取钥匙串，凭登记的归属与配对记录推断。
 */
func (y *SyncSettingsState) hasStoredCredentials() bool {
	return y.PasswordServer.Get() != "" || y.PasswordSaved.Get() || y.PassphraseSaved.Get() || len(y.Peers.Get()) > 0
}

/**
 * newPassphraseProblem 检查表单中填写的新同步口令，返回可直接展示的问题，可以使用时为空。
 */
func (y *SyncSettingsState) newPassphraseProblem() string {
	next := y.PassphraseDraft.Peek()
	switch {
	case next == "":
		return locales.SyncPassphraseFillFirst()
	case utf8.RuneCountInString(next) < minSyncPassphraseRunes:
		return locales.SyncPassphraseTooShort(minSyncPassphraseRunes)
	case next != y.PassphraseConfirmDraft.Peek():
		return locales.SyncPassphraseMismatch()
	}
	return ""
}

/**
 * changePassphrase 提交新口令。确认框打开期间草稿可能因面板隐藏而清空，因此在确认时重新检查。
 * @returns 没有提交时为原因。
 */
func (y *SyncSettingsState) changePassphrase() string {
	if y.ChangingPassphrase.Peek() || y.Actions.OnChangePassphrase == nil {
		return ""
	}
	if problem := y.newPassphraseProblem(); problem != "" {
		return problem
	}
	next := y.PassphraseDraft.Peek()
	y.FormError.Set("")
	y.ClearSecrets()
	y.ChangingPassphrase.Set(true)
	y.Actions.OnChangePassphrase(next)
	return ""
}

/**
 * SetPairing 写回配对进展。没有合法的 6 位配对码时不进入核对阶段，
 * 否则用户可能在没有东西可比对的情况下点下确认。
 */
func (y *SyncSettingsState) SetPairing(p SyncPairing) {
	if p.Phase == SyncPairingCompare && !validPairingCode(p.Code) {
		y.pairingError = liveText{said: locales.SyncPairBadCode(), say: locales.SyncPairBadCode}
		p = SyncPairing{Phase: SyncPairingFailed, DeviceID: p.DeviceID, DeviceName: p.DeviceName, Error: y.pairingError.said}
	}
	y.Pairing.Set(p)
}

/**
 * FinishPairing 在配对成功后关闭配对区块，新设备由上层经 SetPeers 更新。
 */
func (y *SyncSettingsState) FinishPairing() {
	y.Pairing.Set(SyncPairing{})
}

/**
 * SetConflicts 写回冲突副本列表，过滤掉不应出现的私密内容。
 */
func (y *SyncSettingsState) SetConflicts(conflicts []domain.SyncConflict) {
	y.Conflicts.Set(slices.DeleteFunc(append([]domain.SyncConflict{}, conflicts...), func(c domain.SyncConflict) bool {
		return c.Item.IsSecret || c.Item.IsEncrypted
	}))
}

/**
 * reloadConflicts 清空列表并请求重新加载。
 */
func (y *SyncSettingsState) reloadConflicts() {
	if len(y.Conflicts.Peek()) > 0 {
		y.Conflicts.Set([]domain.SyncConflict{})
	}
	if y.Actions.OnReloadConflicts != nil {
		y.Actions.OnReloadConflicts()
	}
}

/**
 * applySettings 把偏好快照同步到各信号。正在编辑且尚未保存的草稿不会被其他设置的变更冲掉。
 */
func (y *SyncSettingsState) applySettings(cfg domain.AppSettings) {
	y.Enabled.Set(cfg.SyncEnabled)
	y.Transport.Set(cfg.SyncTransport)
	y.IncludeImages.Set(cfg.SyncIncludeImages)
	y.IntervalMinutes.Set(cfg.SyncIntervalMinutes)
	follow := func(draft *ui.Signal[string], saved *string, next string) {
		if draft.Peek() == *saved {
			draft.Set(next)
		}
		*saved = next
	}
	follow(y.URLDraft, &y.savedURL, cfg.SyncWebDAVURL)
	follow(y.UsernameDraft, &y.savedUsername, cfg.SyncWebDAVUsername)
	follow(y.DeviceNameDraft, &y.savedDeviceName, cfg.SyncDeviceName)
}

/**
 * submitWebDAV 校验草稿并提交。校验未通过时保留草稿供用户修改，一旦提交便立即清空密码与口令。
 * @param test 保存后是否测试连接。
 * @returns 是否已提交。
 */
func (y *SyncSettingsState) submitWebDAV(test bool) bool {
	if y.TestPhase.Peek() == SyncTestRunning {
		return false
	}
	y.TestPhase.Set(SyncTestIdle)
	y.TestMessage.Set("")
	cfg := SyncWebDAVSubmission{
		Username: strings.TrimSpace(y.UsernameDraft.Peek()),
		Password: y.PasswordDraft.Peek(), Passphrase: y.PassphraseDraft.Peek(), Test: test,
	}
	normalized, err := domain.NormalizeWebDAVURL(y.URLDraft.Peek())
	switch {
	case err != nil:
		y.setFormError(locales.SyncBadAddress)
		return false
	case normalized == "":
		y.setFormError(locales.SyncNeedAddress)
		return false
	case cfg.Password == "" && !y.PasswordSaved.Peek():
		y.setFormError(locales.SyncNeedPassword)
		return false
	case cfg.Password == "" && !passwordMatchesServer(y.PasswordServer.Peek(), normalized):
		y.setFormError(locales.SyncNeedNewPassword)
		return false
	case cfg.Passphrase == "" && !y.PassphraseSaved.Peek():
		y.setFormError(locales.SyncNeedPassphrase)
		return false
	case cfg.Passphrase != "" && utf8.RuneCountInString(cfg.Passphrase) < minSyncPassphraseRunes:
		y.setFormError(withCount(locales.SyncPassphraseTooShort, minSyncPassphraseRunes))
		return false
	case cfg.Passphrase != y.PassphraseConfirmDraft.Peek():
		y.setFormError(locales.SyncPassphraseMismatch)
		return false
	}
	if insecureWebDAVURL(normalized) {
		y.setFormError(locales.SyncNeedHTTPS)
		return false
	}
	cfg.URL = normalized
	y.FormError.Set("")
	y.ClearSecrets()
	if test {
		y.TestPhase.Set(SyncTestRunning)
	}
	if y.Actions.OnSubmitWebDAV != nil {
		y.Actions.OnSubmitWebDAV(cfg)
	}
	return true
}

/**
 * WebDAVOrigin 返回地址的协议、主机与端口，省略的默认端口会补齐，无法解析时为空。
 * 密码只属于它登录过的服务器，路径变化不影响归属。
 */
func WebDAVOrigin(address string) string {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || u.Hostname() == "" {
		return ""
	}
	scheme, port := strings.ToLower(u.Scheme), u.Port()
	if port == "" {
		port = map[string]string{"https": "443", "http": "80"}[scheme]
	}
	return scheme + "://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

func passwordMatchesServer(server, address string) bool {
	return server == "" || server == WebDAVOrigin(address)
}

/**
 * insecureWebDAVURL 判断地址是否以 http 访问本机以外的主机。访问本机不经过网络，允许使用 http。
 */
func insecureWebDAVURL(address string) bool {
	u, err := url.Parse(address)
	if err != nil || !strings.EqualFold(u.Scheme, "http") {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return !strings.EqualFold(u.Hostname(), "localhost") && (ip == nil || !ip.IsLoopback())
}

/**
 * confirmPairing 与 cancelPairing 只对当前展示的配对生效，并立即离开核对阶段，防止重复点击。
 */
func (y *SyncSettingsState) confirmPairing() {
	p := y.Pairing.Peek()
	if p.Phase != SyncPairingCompare {
		return
	}
	p.Phase = SyncPairingWaiting
	y.Pairing.Set(p)
	if y.Actions.OnConfirmPairing != nil {
		y.Actions.OnConfirmPairing(p.DeviceID)
	}
}

func (y *SyncSettingsState) cancelPairing() {
	p := y.Pairing.Peek()
	y.Pairing.Set(SyncPairing{})
	// 失败的配对已经断开，关闭提示时无需再通知上层。
	if p.Phase != SyncPairingNone && p.Phase != SyncPairingFailed && y.Actions.OnCancelPairing != nil {
		y.Actions.OnCancelPairing(p.DeviceID)
	}
}

func (y *SyncSettingsState) startPairing(device SyncDiscoveredDevice) {
	if phase := y.Pairing.Peek().Phase; phase != SyncPairingNone && phase != SyncPairingFailed {
		return
	}
	y.Pairing.Set(SyncPairing{Phase: SyncPairingConnecting, DeviceID: device.DeviceID, DeviceName: device.Name})
	if y.Actions.OnStartPairing != nil {
		y.Actions.OnStartPairing(device.DeviceID)
	}
}

func (y *SyncSettingsState) refreshDevices() {
	if y.Discovering.Peek() {
		return
	}
	if y.Actions.OnRefreshDevices == nil {
		return
	}
	y.Discovering.Set(true)
	y.Actions.OnRefreshDevices()
}

func (y *SyncSettingsState) syncNow() {
	status := y.Status.Peek()
	if status.Phase == SyncPhaseSyncing || y.Actions.OnSyncNow == nil {
		return
	}
	status.Phase, status.Error = SyncPhaseSyncing, ""
	y.Status.Set(status)
	y.Actions.OnSyncNow()
}

/**
 * validPairingCode 判断配对码是否恰为 6 位数字。
 */
func validPairingCode(code string) bool {
	return len(code) == 6 && strings.Trim(code, "0123456789") == ""
}

/**
 * formatPairingCode 把 6 位配对码分成两组，便于两台设备逐段核对。
 */
func formatPairingCode(code string) string {
	if !validPairingCode(code) {
		return ""
	}
	return code[:3] + " " + code[3:]
}

/**
 * syncStatusText 生成同步状态的一句话说明。
 */
func syncStatusText(status SyncStatus) string {
	if status.Phase == SyncPhaseSyncing {
		return locales.SyncSyncing()
	}
	if status.LastSyncedAt.IsZero() {
		return locales.SyncNever()
	}
	return locales.SyncLastSummary(localMinute(status.LastSyncedAt), status.Uploaded, status.Downloaded)
}

/**
 * syncPeerText 生成已配对设备的次级说明。
 */
func syncPeerText(peer domain.SyncPeer) string {
	parts := []string{}
	if addr := strings.TrimSpace(peer.Address); addr != "" {
		parts = append(parts, addr)
	}
	if peer.LastSyncedAt != nil && !peer.LastSyncedAt.IsZero() {
		parts = append(parts, locales.SyncLastSynced(localMinute(*peer.LastSyncedAt)))
	} else {
		parts = append(parts, locales.SyncNever())
	}
	return strings.Join(parts, theme.MetaSeparator)
}

/**
 * syncClockText 说明仍有记录因时间超前而没有写入。时钟不准的可能是任何一台设备，包括本机。
 */
func syncClockText(until time.Time) string {
	if until.IsZero() {
		return ""
	}
	return locales.SyncClockHeld(localMinute(until))
}

/**
 * initBatch4States 创建同步与资料库迁移的状态模型，并把回调转发到 PanelState.Actions。
 * 转发闭包在触发时才读取 st.Actions，上层可以在构造之后再补接线。
 */
func (st *PanelState) initBatch4States(cfg domain.AppSettings) {
	st.Sync = NewSyncSettingsState(SyncSettingsActions{
		OnOpen: func() {
			if fn := st.Actions.Sync.OnOpen; fn != nil {
				fn()
			}
		},
		OnToggleEnabled: func(enabled bool) {
			st.UpdateSettings(func(c *domain.AppSettings) { c.SyncEnabled = enabled })
			if fn := st.Actions.Sync.OnToggleEnabled; fn != nil {
				fn(enabled)
			}
		},
		OnSelectTransport: func(transport domain.SyncTransport) {
			st.UpdateSettings(func(c *domain.AppSettings) { c.SyncTransport = transport })
			if fn := st.Actions.Sync.OnSelectTransport; fn != nil {
				fn(transport)
			}
		},
		OnSubmitWebDAV: func(cfg SyncWebDAVSubmission) {
			st.UpdateSettings(func(c *domain.AppSettings) {
				c.SyncWebDAVURL, c.SyncWebDAVUsername = cfg.URL, cfg.Username
			})
			st.Sync.URLDraft.Set(cfg.URL)
			st.Sync.UsernameDraft.Set(cfg.Username)
			if fn := st.Actions.Sync.OnSubmitWebDAV; fn != nil {
				fn(cfg)
				return
			}
			if cfg.Test {
				st.Sync.SetTestResult(false, locales.SyncNotReady())
			} else {
				st.Sync.setFormError(locales.SyncNotReady)
			}
		},
		OnSyncNow: func() {
			if fn := st.Actions.Sync.OnSyncNow; fn != nil {
				fn()
				return
			}
			status := st.Sync.Status.Peek()
			status.Phase, status.Error = SyncPhaseFailed, locales.SyncNotReady()
			st.Sync.SetStatus(status)
		},
		OnRecreateRemote: func() {
			if fn := st.Actions.Sync.OnRecreateRemote; fn != nil {
				fn()
			}
		},
		OnChangePassphrase: func(next string) {
			if fn := st.Actions.Sync.OnChangePassphrase; fn != nil {
				fn(next)
				return
			}
			st.Sync.FinishPassphraseChange()
			st.ShowSettingsError(locales.SyncNotReady())
		},
		OnForgetCredentials: func() {
			if fn := st.Actions.Sync.OnForgetCredentials; fn != nil {
				fn()
			}
		},
		OnSetPairingWindow: func(open bool) {
			if fn := st.Actions.Sync.OnSetPairingWindow; fn != nil {
				fn(open)
				return
			}
			st.Sync.SetPairingWindow(false)
			st.ShowSettingsError(locales.SyncNotReady())
		},
		OnSetInterval: func(minutes int) {
			st.UpdateSettings(func(c *domain.AppSettings) { c.SyncIntervalMinutes = minutes })
			if fn := st.Actions.Sync.OnSetInterval; fn != nil {
				fn(minutes)
			}
		},
		OnSetDeviceName: func(name string) {
			st.UpdateSettings(func(c *domain.AppSettings) { c.SyncDeviceName = name })
			saved := st.Settings.Peek().SyncDeviceName
			st.Sync.DeviceNameDraft.Set(saved)
			if fn := st.Actions.Sync.OnSetDeviceName; fn != nil {
				fn(saved)
			}
			st.ShowToast(locales.SyncDeviceNameSaved())
		},
		OnToggleIncludeImages: func(enabled bool) {
			st.UpdateSettings(func(c *domain.AppSettings) { c.SyncIncludeImages = enabled })
			if fn := st.Actions.Sync.OnToggleIncludeImages; fn != nil {
				fn(enabled)
			}
		},
		OnRefreshDevices: func() {
			if fn := st.Actions.Sync.OnRefreshDevices; fn != nil {
				fn()
				return
			}
			st.Sync.SetDiscovered(nil)
		},
		OnStartPairing: func(id string) {
			if fn := st.Actions.Sync.OnStartPairing; fn != nil {
				fn(id)
				return
			}
			p := st.Sync.Pairing.Peek()
			p.Phase, p.Error = SyncPairingFailed, locales.SyncNotReady()
			st.Sync.SetPairing(p)
		},
		OnConfirmPairing: func(id string) {
			if fn := st.Actions.Sync.OnConfirmPairing; fn != nil {
				fn(id)
			}
		},
		OnCancelPairing: func(id string) {
			if fn := st.Actions.Sync.OnCancelPairing; fn != nil {
				fn(id)
			}
		},
		OnRevokePeer: func(id string) {
			if fn := st.Actions.Sync.OnRevokePeer; fn != nil {
				fn(id)
			}
		},
		OnReloadConflicts: func() {
			if fn := st.Actions.Sync.OnReloadConflicts; fn != nil {
				fn()
			}
		},
		OnRestoreConflict: func(id int64) {
			if fn := st.Actions.Sync.OnRestoreConflict; fn != nil {
				fn(id)
			}
		},
		OnDismissConflict: func(id int64) {
			if fn := st.Actions.Sync.OnDismissConflict; fn != nil {
				fn(id)
			}
		},
	})
	st.Sync.applySettings(cfg)
	st.initStorageMigration()

	// 离开同步分页后，没有提交的密码与口令不再留在内存里。窗口隐藏时分页不变，由 HandlePanelHidden 与 SetPreferencesVisible 处理。
	ui.Watch(func() bool { return st.SettingsTab.Get() == SettingsTabSync }, func(active, _ bool) {
		if !active {
			st.Sync.ClearSecrets()
		}
	})
}
