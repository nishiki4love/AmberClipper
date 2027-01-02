package vault

import (
	"bytes"
	"context"
	"crypto/subtle"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

const (
	/** minPassphraseLen 限制私密分组口令的最小字节长度。 */
	minPassphraseLen = 4
	/** defaultAutoLockCheckInterval 表示后台空闲自动锁定检查的默认轮询周期。 */
	defaultAutoLockCheckInterval = 10 * time.Second
)

/**
 * unlockedSession 保存单个已解锁私密分组在内存中的会话状态与数据加密密钥（DEK）。
 * 锁定或应用退出时必须立即调用 ZeroBytes(dek) 原地清零。
 */
type unlockedSession struct {
	vaultID       int64
	pinboardID    int64
	dek           []byte
	lastActiveAt  time.Time
	autoLockAfter time.Duration
}

/**
 * encryptedClipBody 为整体序列化并经 AES-256-GCM 加密存入 clip_items.encrypted_payload 的敏感业务载荷。
 */
type encryptedClipBody struct {
	Title       string `json:"title,omitempty"`
	ContentText string `json:"content_text,omitempty"`
	RichHTML    string `json:"rich_html,omitempty"`
	OCRText     string `json:"ocr_text,omitempty"`
	/** ContentHash 为明文去重哈希，移出分组时用它恢复去重；旧载荷缺失时重新计算。 */
	ContentHash string `json:"content_hash,omitempty"`
	/** MediaOriginalName 与 MediaThumbName 为原文件名，移出分组时用它恢复媒体目录的命名约定。 */
	MediaOriginalName string `json:"media_original_name,omitempty"`
	MediaThumbName    string `json:"media_thumb_name,omitempty"`
}

/**
 * ServiceOptions 配置本地加密私密分组服务（VaultService）的依赖与运行参数。
 */
type ServiceOptions struct {
	/** VaultRepo 为本地加密库与密文条目持久化仓储。 */
	VaultRepo domain.VaultRepository
	/** KDFParams 可选 Argon2id 参数；零值字段自动回退生产默认 64 MiB / 3 / 4。 */
	KDFParams KDFParams
	/** Clock 可注入时钟函数，默认 time.Now。 */
	Clock func() time.Time
	/** AutoLockCheckInterval 后台自动锁定巡检周期，非正值默认 10 秒。 */
	AutoLockCheckInterval time.Duration
	/** OnLockStateChanged 私密分组解锁或锁定状态变化时的可选锁外通知回调。 */
	OnLockStateChanged func(pinboardID int64, unlocked bool)
	/**
	 * SecretExpiry 计算敏感凭证恢复为明文后的销毁时间，返回 nil 表示用户关闭了自动销毁。
	 * 未提供时按默认 90 秒计算。
	 */
	SecretExpiry func(now time.Time) *time.Time
}

/**
 * VaultService 提供 Argon2id + HKDF-SHA256 + AES-256-GCM 本地加密私密分组全生命周期管理：
 * 创建与一次性恢复密钥生成、解锁/手动锁定/空闲自动锁定、口令修改、恢复密钥重置与轮换、
 * 条目正文与磁盘媒体加密落盘（零明文列、零 FTS5 索引）、内存解密检索以及锁定即内存清零。
 */
type VaultService struct {
	repo                  domain.VaultRepository
	kdfParams             KDFParams
	clock                 func() time.Time
	autoLockCheckInterval time.Duration
	onLockStateChanged    func(pinboardID int64, unlocked bool)
	secretExpiry          func(now time.Time) *time.Time

	/**
	 * opMu 串行化会改写加密库元数据或密文条目的操作，避免口令变更与恢复互相覆盖、
	 * 或条目在读取后被另一次移动改变归属。锁定类方法不获取它，始终可以立即清零密钥。
	 * 加锁顺序固定为 opMu 先于 mu；状态回调一律在两把锁之外触发。
	 */
	opMu sync.Mutex

	mu             sync.RWMutex
	sessions       map[int64]*unlockedSession
	closed         bool
	lockAllEpoch   uint64
	hideLockEpoch  uint64
	boardLockEpoch map[int64]uint64
	pendingLocks   []int64
	loopRunning    bool
	loopCancel     context.CancelFunc
	loopDone       chan struct{}
}

/**
 * sessionTicket 记录密钥派生开始时的锁定代次。
 * Argon2 派生耗时较长，期间发生的锁定或关闭会推进代次，迟到的结果据此被丢弃。
 */
type sessionTicket struct {
	lockAllEpoch   uint64
	hideLockEpoch  uint64
	boardLockEpoch uint64
}

/**
 * NewService 初始化本地加密私密分组领域服务。
 * @param opts 服务依赖与配置选项。
 * @returns 初始化完成的 VaultService 指针。
 */
func NewService(opts ServiceOptions) *VaultService {
	clock := opts.Clock
	if clock == nil {
		clock = time.Now
	}
	checkInterval := opts.AutoLockCheckInterval
	if checkInterval <= 0 {
		checkInterval = defaultAutoLockCheckInterval
	}
	secretExpiry := opts.SecretExpiry
	if secretExpiry == nil {
		secretExpiry = func(now time.Time) *time.Time {
			at := now.Add(domain.SecretTTL90.Duration())
			return &at
		}
	}
	return &VaultService{
		repo:                  opts.VaultRepo,
		kdfParams:             opts.KDFParams.Normalize(),
		clock:                 clock,
		autoLockCheckInterval: checkInterval,
		onLockStateChanged:    opts.OnLockStateChanged,
		secretExpiry:          secretExpiry,
		sessions:              make(map[int64]*unlockedSession),
		boardLockEpoch:        make(map[int64]uint64),
	}
}

/**
 * CreateVault 为指定分组创建本地加密私密库，返回持久化元数据与仅展示一次的 Base32 恢复密钥。
 * 创建成功后该分组自动进入已解锁态，调用方应在使用完毕后自行擦除传入的 passphrase 切片。
 * @param ctx 上下文对象。
 * @param pinboardID 目标分组主键 ID。
 * @param passphrase 用户主口令字节切片（至少 4 字节）。
 * @param autoLockSeconds 空闲自动锁定秒数（0 表示主面板隐藏即锁，负值回退默认 300 秒）。
 * @returns 持久化元数据、一次性恢复密钥展示串与可能的错误。
 */
func (s *VaultService) CreateVault(
	ctx context.Context,
	pinboardID int64,
	passphrase []byte,
	autoLockSeconds int,
) (*domain.EncryptedVaultMeta, string, error) {
	if s.repo == nil {
		return nil, "", fmt.Errorf("%w: nil vault repository", domain.ErrInvalidArgument)
	}
	if pinboardID <= 0 {
		return nil, "", fmt.Errorf("%w: invalid pinboard id", domain.ErrInvalidArgument)
	}
	if len(passphrase) < minPassphraseLen {
		return nil, "", fmt.Errorf("%w: passphrase must be at least %d characters", domain.ErrInvalidPassphrase, minPassphraseLen)
	}
	autoLockSeconds = normalizeAutoLockSeconds(autoLockSeconds)
	ticket, err := s.beginSession(pinboardID)
	if err != nil {
		return nil, "", err
	}

	salt, err := randomBytes(SaltSize)
	if err != nil {
		return nil, "", err
	}
	dek, err := randomBytes(DEKSize)
	if err != nil {
		return nil, "", err
	}

	kek := DeriveKEK(passphrase, salt, s.kdfParams)
	defer ZeroBytes(kek)

	wrappedDEK, err := EncryptAEAD(kek, dek, vaultWrapDEKAAD(pinboardID))
	if err != nil {
		ZeroBytes(dek)
		return nil, "", err
	}
	verifier, err := EncryptAEAD(kek, []byte(verifierPlaintext), vaultVerifyAAD(pinboardID))
	if err != nil {
		ZeroBytes(dek)
		return nil, "", err
	}

	recoveryDisplay, recoveryRaw, recoveryHash, err := GenerateRecoveryKey()
	if err != nil {
		ZeroBytes(dek)
		return nil, "", err
	}
	defer ZeroBytes(recoveryRaw)

	recoveryWrapKey, err := DeriveSubkey(recoveryRaw, hkdfInfoRecoveryWrap)
	if err != nil {
		ZeroBytes(dek)
		return nil, "", err
	}
	defer ZeroBytes(recoveryWrapKey)

	recoveryWrappedDEK, err := EncryptAEAD(recoveryWrapKey, dek, vaultRecoveryWrapAAD(pinboardID))
	if err != nil {
		ZeroBytes(dek)
		return nil, "", err
	}

	now := s.clock().UTC()
	meta := &domain.EncryptedVaultMeta{
		PinboardID:           pinboardID,
		KDFAlgorithm:         DefaultKDFAlgorithm,
		KDFSalt:              salt,
		KDFMemoryKiB:         s.kdfParams.MemoryKiB,
		KDFIterations:        s.kdfParams.Iterations,
		KDFParallelism:       s.kdfParams.Parallelism,
		WrappedDEK:           wrappedDEK,
		VerifierCiphertext:   verifier,
		RecoveryKeyHash:      recoveryHash,
		RecoveryWrappedDEK:   recoveryWrappedDEK,
		TouchIDEnabled:       false,
		AutoLockAfterSeconds: autoLockSeconds,
		CreatedAt:            now,
		UpdatedAt:            now,
	}

	if err := s.repo.CreateVault(ctx, meta); err != nil {
		ZeroBytes(dek)
		return nil, "", err
	}

	// 创建已经提交，即使期间被锁定也必须交还恢复密钥，此时分组保持锁定。
	if s.installSession(meta, dek, now, ticket) {
		s.notifyLockState(pinboardID, true)
	}
	return meta, recoveryDisplay, nil
}

/**
 * Unlock 使用主口令解锁指定私密分组：经 Argon2id 派生 KEK、验证标签并解包 DEK 驻留内存。
 * 口令错误时返回 domain.ErrInvalidPassphrase，并保证临时派生密钥立即清零。
 * 派生期间若发生锁定，本次结果作废并返回 domain.ErrVaultLocked；服务已关闭时返回 domain.ErrVaultClosed。
 * @param ctx 上下文对象。
 * @param pinboardID 目标加密分组主键 ID。
 * @param passphrase 用户输入口令字节切片。
 * @returns 解锁成功返回 nil，口令错误返回 domain.ErrInvalidPassphrase。
 */
func (s *VaultService) Unlock(ctx context.Context, pinboardID int64, passphrase []byte) error {
	if s.repo == nil {
		return fmt.Errorf("%w: nil vault repository", domain.ErrInvalidArgument)
	}
	if len(passphrase) == 0 {
		return domain.ErrInvalidPassphrase
	}
	ticket, err := s.beginSession(pinboardID)
	if err != nil {
		return err
	}
	meta, err := s.repo.GetVaultByPinboardID(ctx, pinboardID)
	if err != nil {
		return err
	}

	params := KDFParams{
		MemoryKiB:   meta.KDFMemoryKiB,
		Iterations:  meta.KDFIterations,
		Parallelism: meta.KDFParallelism,
	}
	kek := DeriveKEK(passphrase, meta.KDFSalt, params)
	defer ZeroBytes(kek)

	plainVerify, err := DecryptAEAD(kek, meta.VerifierCiphertext, vaultVerifyAAD(pinboardID))
	if err != nil || !bytes.Equal(plainVerify, []byte(verifierPlaintext)) {
		ZeroBytes(plainVerify)
		return domain.ErrInvalidPassphrase
	}
	ZeroBytes(plainVerify)

	dek, err := DecryptAEAD(kek, meta.WrappedDEK, vaultWrapDEKAAD(pinboardID))
	if err != nil || len(dek) != DEKSize {
		ZeroBytes(dek)
		return domain.ErrInvalidPassphrase
	}

	if !s.installSession(meta, dek, s.clock().UTC(), ticket) {
		return s.staleSessionError()
	}
	s.notifyLockState(pinboardID, true)
	return nil
}

/**
 * IsUnlocked 判断指定私密分组当前是否可用。空闲已经到期、只是尚未被巡检处理的会话视为锁定：
 * 系统睡眠期间巡检不会运行，唤醒后不能因为它还没触发就放行。
 */
func (s *VaultService) IsUnlocked(pinboardID int64) bool {
	now := s.clock().UTC()
	s.mu.RLock()
	defer s.mu.RUnlock()
	sess, ok := s.sessions[pinboardID]
	return ok && !sess.expired(now)
}

/**
 * expired 判断会话是否已经空闲超时，「隐藏即锁」的会话没有空闲期限。
 * 单调时钟在 macOS 睡眠期间停走，因此只能按墙上时钟比较。服务内的时间都经 UTC() 取得，它会去掉单调读数。
 */
func (u *unlockedSession) expired(now time.Time) bool {
	return u.autoLockAfter > 0 && !now.Before(u.lastActiveAt.Add(u.autoLockAfter))
}

/**
 * TouchActivity 刷新已解锁私密分组的最近活跃时间，推迟空闲自动锁定计时。
 * 已经到期的会话不会被续期，而是立即清零锁定并发出通知。
 * @returns 分组仍处于解锁状态时返回 true。
 */
func (s *VaultService) TouchActivity(pinboardID int64) bool {
	now := s.clock().UTC()
	s.mu.Lock()
	sess, ok := s.sessions[pinboardID]
	expired := ok && sess.expired(now)
	if expired {
		ZeroBytes(sess.dek)
		delete(s.sessions, pinboardID)
	} else if ok {
		sess.lastActiveAt = now
	}
	s.mu.Unlock()
	if expired {
		s.notifyLockState(pinboardID, false)
	}
	return ok && !expired
}

/**
 * Lock 立即锁定指定私密分组并原地清零其内存 DEK 字节缓冲区。
 */
func (s *VaultService) Lock(pinboardID int64) {
	s.mu.Lock()
	s.boardLockEpoch[pinboardID]++
	sess, ok := s.sessions[pinboardID]
	if ok {
		ZeroBytes(sess.dek)
		delete(s.sessions, pinboardID)
	}
	s.mu.Unlock()

	if ok {
		s.notifyLockState(pinboardID, false)
	}
}

/**
 * LockAll 立即锁定全部已解锁私密分组并原地清零全部内存 DEK 字节缓冲区。
 * 用于主面板隐藏即锁、用户点击立即锁定以及应用退出安全清理。
 */
func (s *VaultService) LockAll() {
	s.mu.Lock()
	s.lockAllEpoch++
	lockedIDs := make([]int64, 0, len(s.sessions))
	for pid, sess := range s.sessions {
		ZeroBytes(sess.dek)
		lockedIDs = append(lockedIDs, pid)
		delete(s.sessions, pid)
	}
	s.mu.Unlock()

	for _, pid := range lockedIDs {
		s.notifyLockState(pid, false)
	}
}

/**
 * LockHideOnPanelSessions 锁定全部配置为「主面板隐藏即锁」（AutoLockAfterSeconds == 0）的私密分组。
 */
func (s *VaultService) LockHideOnPanelSessions() {
	s.mu.Lock()
	s.hideLockEpoch++
	lockedIDs := make([]int64, 0, len(s.sessions))
	for pid, sess := range s.sessions {
		if sess.autoLockAfter <= 0 {
			ZeroBytes(sess.dek)
			lockedIDs = append(lockedIDs, pid)
			delete(s.sessions, pid)
		}
	}
	s.mu.Unlock()

	for _, pid := range lockedIDs {
		s.notifyLockState(pid, false)
	}
}

/**
 * CheckAutoLock 巡检全部已解锁会话并在空闲超过设定时长时自动清零锁定。
 * @param now 当前参考时间；零值时使用注入时钟。
 * @returns 本次因超时自动锁定的分组主键列表。
 */
func (s *VaultService) CheckAutoLock(now time.Time) []int64 {
	if now.IsZero() {
		now = s.clock().UTC()
	}
	s.mu.Lock()
	lockedIDs := make([]int64, 0)
	for pid, sess := range s.sessions {
		if sess.expired(now) {
			ZeroBytes(sess.dek)
			lockedIDs = append(lockedIDs, pid)
			delete(s.sessions, pid)
		}
	}
	s.mu.Unlock()

	for _, pid := range lockedIDs {
		s.notifyLockState(pid, false)
	}
	return lockedIDs
}

/**
 * StartAutoLockLoop 启动低频后台空闲自动锁定巡检协程（幂等）。
 */
func (s *VaultService) StartAutoLockLoop(ctx context.Context) {
	s.mu.Lock()
	if s.loopRunning || s.closed {
		s.mu.Unlock()
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	s.loopRunning = true
	s.loopCancel = cancel
	s.loopDone = done
	interval := s.autoLockCheckInterval
	s.mu.Unlock()

	go func() {
		defer close(done)
		defer func() {
			s.mu.Lock()
			s.loopRunning = false
			s.mu.Unlock()
		}()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				s.CheckAutoLock(s.clock().UTC())
			}
		}
	}()
}

/**
 * StopAutoLockLoop 停止后台自动锁定巡检协程并清零全部内存密钥。
 */
func (s *VaultService) StopAutoLockLoop() {
	s.mu.Lock()
	cancel := s.loopCancel
	done := s.loopDone
	s.loopCancel = nil
	s.loopDone = nil
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
	s.LockAll()
}

/**
 * Close 在应用退出时永久关闭服务：先拒绝后续解锁，再停止巡检并清零全部内存密钥。
 * 仍在派生中的解锁会因代次失效而丢弃结果。可重复调用。
 */
func (s *VaultService) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.StopAutoLockLoop()
}

/**
 * UpdateAutoLockSeconds 更新指定私密分组的自动锁定超时档位并同步更新已解锁会话。
 */
func (s *VaultService) UpdateAutoLockSeconds(ctx context.Context, pinboardID int64, seconds int) error {
	if s.repo == nil {
		return fmt.Errorf("%w: nil vault repository", domain.ErrInvalidArgument)
	}
	seconds = normalizeAutoLockSeconds(seconds)
	s.opMu.Lock()
	defer s.opMu.Unlock()
	meta, err := s.repo.GetVaultByPinboardID(ctx, pinboardID)
	if err != nil {
		return err
	}
	meta.AutoLockAfterSeconds = seconds
	if err := s.repo.UpdateVault(ctx, meta); err != nil {
		return err
	}

	now := s.clock().UTC()
	s.mu.Lock()
	// 已经到期的会话交给巡检锁定，不能因为档位变长而重新生效。
	if sess, ok := s.sessions[pinboardID]; ok && !sess.expired(now) {
		sess.autoLockAfter = time.Duration(seconds) * time.Second
	}
	s.mu.Unlock()
	return nil
}

/**
 * ChangePassphrase 校验旧口令后用新随机盐与新 KEK 重新包裹现有 DEK（无需重写加密条目），并刷新已解锁会话。
 */
func (s *VaultService) ChangePassphrase(ctx context.Context, pinboardID int64, oldPassphrase, newPassphrase []byte) error {
	if s.repo == nil {
		return fmt.Errorf("%w: nil vault repository", domain.ErrInvalidArgument)
	}
	if len(oldPassphrase) == 0 {
		return domain.ErrInvalidPassphrase
	}
	if len(newPassphrase) < minPassphraseLen {
		return fmt.Errorf("%w: new passphrase must be at least %d characters", domain.ErrInvalidPassphrase, minPassphraseLen)
	}

	ticket, err := s.beginSession(pinboardID)
	if err != nil {
		return err
	}
	meta, dek, err := s.rewrapPassphrase(ctx, pinboardID, oldPassphrase, newPassphrase)
	if err != nil {
		return err
	}
	if s.installSession(meta, dek, s.clock().UTC(), ticket) {
		s.notifyLockState(pinboardID, true)
	}
	return nil
}

/**
 * rewrapPassphrase 在 opMu 保护下完成口令校验、DEK 重新包裹与落库，返回新元数据与明文 DEK。
 * 调用方负责把 DEK 交给会话或清零。
 */
func (s *VaultService) rewrapPassphrase(
	ctx context.Context,
	pinboardID int64,
	oldPassphrase, newPassphrase []byte,
) (*domain.EncryptedVaultMeta, []byte, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	meta, err := s.repo.GetVaultByPinboardID(ctx, pinboardID)
	if err != nil {
		return nil, nil, err
	}

	oldParams := KDFParams{
		MemoryKiB:   meta.KDFMemoryKiB,
		Iterations:  meta.KDFIterations,
		Parallelism: meta.KDFParallelism,
	}
	oldKEK := DeriveKEK(oldPassphrase, meta.KDFSalt, oldParams)
	defer ZeroBytes(oldKEK)

	plainVerify, err := DecryptAEAD(oldKEK, meta.VerifierCiphertext, vaultVerifyAAD(pinboardID))
	if err != nil || !bytes.Equal(plainVerify, []byte(verifierPlaintext)) {
		ZeroBytes(plainVerify)
		return nil, nil, domain.ErrInvalidPassphrase
	}
	ZeroBytes(plainVerify)

	dek, err := DecryptAEAD(oldKEK, meta.WrappedDEK, vaultWrapDEKAAD(pinboardID))
	if err != nil || len(dek) != DEKSize {
		ZeroBytes(dek)
		return nil, nil, domain.ErrInvalidPassphrase
	}

	newSalt, err := randomBytes(SaltSize)
	if err != nil {
		ZeroBytes(dek)
		return nil, nil, err
	}
	newKEK := DeriveKEK(newPassphrase, newSalt, s.kdfParams)
	defer ZeroBytes(newKEK)

	newWrappedDEK, err := EncryptAEAD(newKEK, dek, vaultWrapDEKAAD(pinboardID))
	if err != nil {
		ZeroBytes(dek)
		return nil, nil, err
	}
	newVerifier, err := EncryptAEAD(newKEK, []byte(verifierPlaintext), vaultVerifyAAD(pinboardID))
	if err != nil {
		ZeroBytes(dek)
		return nil, nil, err
	}

	meta.KDFSalt = newSalt
	meta.KDFMemoryKiB = s.kdfParams.MemoryKiB
	meta.KDFIterations = s.kdfParams.Iterations
	meta.KDFParallelism = s.kdfParams.Parallelism
	meta.WrappedDEK = newWrappedDEK
	meta.VerifierCiphertext = newVerifier

	if err := s.repo.UpdateVault(ctx, meta); err != nil {
		ZeroBytes(dek)
		return nil, nil, err
	}

	return meta, dek, nil
}

/**
 * RecoverWithKey 使用一次性恢复密钥重置私密分组主口令，并返回轮换后的新恢复密钥：
 * 1. 已消费过的恢复密钥返回 domain.ErrRecoveryKeyUsed，不匹配返回 domain.ErrInvalidRecoveryKey。
 * 2. 新口令包裹与新恢复密钥包裹全部在内存中算好后，由仓储用单条带条件的 UPDATE 一次写入。
 *    写入前崩溃时旧恢复密钥仍然有效，写入后崩溃时新口令已经生效，不存在两者都失效的中间状态。
 * 3. 并发使用同一恢复密钥时只有一次成功，其余返回 domain.ErrRecoveryKeyUsed。
 */
func (s *VaultService) RecoverWithKey(
	ctx context.Context,
	pinboardID int64,
	recoveryKey string,
	newPassphrase []byte,
) (string, error) {
	if s.repo == nil {
		return "", fmt.Errorf("%w: nil vault repository", domain.ErrInvalidArgument)
	}
	if len(newPassphrase) < minPassphraseLen {
		return "", fmt.Errorf("%w: new passphrase must be at least %d characters", domain.ErrInvalidPassphrase, minPassphraseLen)
	}
	rawRecovery, err := NormalizeAndDecodeRecoveryKey(recoveryKey)
	if err != nil {
		return "", err
	}
	defer ZeroBytes(rawRecovery)

	ticket, err := s.beginSession(pinboardID)
	if err != nil {
		return "", err
	}
	meta, dek, nextDisplay, err := s.rotateRecovery(ctx, pinboardID, rawRecovery, newPassphrase)
	if err != nil {
		return "", err
	}
	// 轮换已经提交，即使期间被锁定也必须交还新恢复密钥。
	if s.installSession(meta, dek, s.clock().UTC(), ticket) {
		s.notifyLockState(pinboardID, true)
	}
	return nextDisplay, nil
}

/**
 * rotateRecovery 在 opMu 保护下校验恢复密钥、准备全部新包裹并原子落库。
 * 返回的明文 DEK 由调用方交给会话或清零。
 */
func (s *VaultService) rotateRecovery(
	ctx context.Context,
	pinboardID int64,
	rawRecovery, newPassphrase []byte,
) (meta *domain.EncryptedVaultMeta, dek []byte, nextDisplay string, err error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	defer func() {
		if err != nil {
			ZeroBytes(dek)
			meta, dek, nextDisplay = nil, nil, ""
		}
	}()

	meta, err = s.repo.GetVaultByPinboardID(ctx, pinboardID)
	if err != nil {
		return
	}
	candidateHash := HashRecoveryRaw(rawRecovery)
	consumed, err := s.repo.IsRecoveryKeyConsumed(ctx, meta.ID, candidateHash)
	if err != nil {
		return
	}
	if meta.RecoveryUsedAt != nil || consumed {
		err = domain.ErrRecoveryKeyUsed
		return
	}
	if len(meta.RecoveryKeyHash) == 0 || subtle.ConstantTimeCompare(candidateHash, meta.RecoveryKeyHash) != 1 {
		err = domain.ErrInvalidRecoveryKey
		return
	}

	recoveryWrapKey, err := DeriveSubkey(rawRecovery, hkdfInfoRecoveryWrap)
	if err != nil {
		return
	}
	defer ZeroBytes(recoveryWrapKey)
	dek, err = DecryptAEAD(recoveryWrapKey, meta.RecoveryWrappedDEK, vaultRecoveryWrapAAD(pinboardID))
	if err != nil || len(dek) != DEKSize {
		err = domain.ErrInvalidRecoveryKey
		return
	}

	next := *meta
	if next.KDFSalt, err = randomBytes(SaltSize); err != nil {
		return
	}
	next.KDFMemoryKiB = s.kdfParams.MemoryKiB
	next.KDFIterations = s.kdfParams.Iterations
	next.KDFParallelism = s.kdfParams.Parallelism
	newKEK := DeriveKEK(newPassphrase, next.KDFSalt, s.kdfParams)
	defer ZeroBytes(newKEK)
	if next.WrappedDEK, err = EncryptAEAD(newKEK, dek, vaultWrapDEKAAD(pinboardID)); err != nil {
		return
	}
	if next.VerifierCiphertext, err = EncryptAEAD(newKEK, []byte(verifierPlaintext), vaultVerifyAAD(pinboardID)); err != nil {
		return
	}

	display, nextRaw, nextHash, err := GenerateRecoveryKey()
	if err != nil {
		return
	}
	defer ZeroBytes(nextRaw)
	nextWrapKey, err := DeriveSubkey(nextRaw, hkdfInfoRecoveryWrap)
	if err != nil {
		return
	}
	defer ZeroBytes(nextWrapKey)
	next.RecoveryKeyHash = nextHash
	next.RecoveryUsedAt = nil
	if next.RecoveryWrappedDEK, err = EncryptAEAD(nextWrapKey, dek, vaultRecoveryWrapAAD(pinboardID)); err != nil {
		return
	}

	err = s.repo.RotateRecoveryKey(ctx, domain.RecoveryKeyRotation{
		VaultID:         meta.ID,
		ExpectedKeyHash: candidateHash,
		Next:            next,
		RotatedAt:       s.clock().UTC(),
	})
	if err != nil {
		return
	}
	return &next, dek, display, nil
}

/**
 * DecryptMediaFile 使用 media 域分离密钥在内存中解密加密图片文件（.enc）并返回字节切片，不落盘临时明文文件。
 * @param ctx 上下文对象。
 * @param pinboardID 所属加密分组主键 ID。
 * @param itemID 条目主键 ID（用于 AAD 绑定验证）。
 * @param role 媒体角色（"original" 或 "thumb"）。
 * @param encPath 磁盘上的 .enc 密文文件路径。
 */
func (s *VaultService) DecryptMediaFile(ctx context.Context, pinboardID, itemID int64, role, encPath string) ([]byte, error) {
	defer s.flushLockNotices()
	vaultID, dekCopy, err := s.copySessionDEK(pinboardID)
	if err != nil {
		return nil, err
	}
	defer ZeroBytes(dekCopy)
	return openMedia(dekCopy, vaultID, itemID, role, encPath)
}

/**
 * ListDecryptedItems 读取并内存解密指定已解锁私密分组内的全部未删除条目。
 */
func (s *VaultService) ListDecryptedItems(ctx context.Context, pinboardID int64) ([]domain.ClipItem, error) {
	if s.repo == nil {
		return nil, fmt.Errorf("%w: nil vault repository", domain.ErrInvalidArgument)
	}
	if !s.TouchActivity(pinboardID) {
		return nil, domain.ErrVaultLocked
	}

	rawItems, err := s.repo.ListEncryptedItems(ctx, pinboardID)
	if err != nil {
		return nil, err
	}
	out := make([]domain.ClipItem, 0, len(rawItems))
	for _, it := range rawItems {
		dec, decErr := s.DecryptClipItem(ctx, it)
		if decErr != nil {
			return nil, decErr
		}
		out = append(out, dec)
	}
	return out, nil
}

/**
 * SearchUnlocked 仅在目标私密分组已解锁时执行纯内存关键词筛选（绕开 SQLite FTS5，零明文索引落盘）。
 */
func (s *VaultService) SearchUnlocked(ctx context.Context, pinboardID int64, keyword string) ([]domain.ClipItem, error) {
	items, err := s.ListDecryptedItems(ctx, pinboardID)
	if err != nil {
		return nil, err
	}
	needle := strings.ToLower(strings.TrimSpace(keyword))
	if needle == "" {
		return items, nil
	}
	filtered := make([]domain.ClipItem, 0, len(items))
	for _, it := range items {
		if strings.Contains(strings.ToLower(it.Title), needle) ||
			strings.Contains(strings.ToLower(it.ContentText), needle) ||
			strings.Contains(strings.ToLower(it.OCRText), needle) ||
			strings.Contains(strings.ToLower(it.SourceApp), needle) {
			filtered = append(filtered, it)
		}
	}
	return filtered, nil
}

/**
 * sessionDEKPointerForTest 返回已解锁会话内存 DEK 底层切片引用（仅供同包白盒单元测试验证锁定后全 0x00 擦除）。
 */
func (s *VaultService) sessionDEKPointerForTest(pinboardID int64) []byte {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if sess, ok := s.sessions[pinboardID]; ok {
		return sess.dek
	}
	return nil
}

/**
 * beginSession 在耗时的密钥派生开始前登记当前锁定代次；服务已关闭时返回 domain.ErrVaultClosed。
 */
func (s *VaultService) beginSession(pinboardID int64) (sessionTicket, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return sessionTicket{}, domain.ErrVaultClosed
	}
	return sessionTicket{
		lockAllEpoch:   s.lockAllEpoch,
		hideLockEpoch:  s.hideLockEpoch,
		boardLockEpoch: s.boardLockEpoch[pinboardID],
	}, nil
}

/**
 * installSession 把 DEK 装入内存会话。派生期间发生过关闭或锁定时拒绝装入并立即清零，返回 false。
 * 「隐藏即锁」的分组没有空闲超时兜底，因此还要核对派生期间主面板是否隐藏过。
 */
func (s *VaultService) installSession(meta *domain.EncryptedVaultMeta, dek []byte, now time.Time, ticket sessionTicket) bool {
	autoLockAfter := time.Duration(normalizeAutoLockSeconds(meta.AutoLockAfterSeconds)) * time.Second

	s.mu.Lock()
	defer s.mu.Unlock()
	stale := s.closed ||
		s.lockAllEpoch != ticket.lockAllEpoch ||
		s.boardLockEpoch[meta.PinboardID] != ticket.boardLockEpoch ||
		(autoLockAfter <= 0 && s.hideLockEpoch != ticket.hideLockEpoch)
	if stale {
		ZeroBytes(dek)
		return false
	}
	if prev, ok := s.sessions[meta.PinboardID]; ok {
		ZeroBytes(prev.dek)
	}
	s.sessions[meta.PinboardID] = &unlockedSession{
		vaultID:       meta.ID,
		pinboardID:    meta.PinboardID,
		dek:           dek,
		lastActiveAt:  now,
		autoLockAfter: autoLockAfter,
	}
	return true
}

/**
 * staleSessionError 区分「派生期间被锁定」与「服务已关闭」。
 */
func (s *VaultService) staleSessionError() error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return domain.ErrVaultClosed
	}
	return domain.ErrVaultLocked
}

/**
 * copySessionDEK 返回加密库主键与 DEK 副本，调用方用完必须清零。
 * 若会话恰好到达空闲截止时间则就地锁定；通知先记入 pendingLocks，
 * 由调用方在释放 opMu 之后执行 flushLockNotices，避免回调重入死锁。
 */
func (s *VaultService) copySessionDEK(pinboardID int64) (int64, []byte, error) {
	now := s.clock().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[pinboardID]
	if !ok {
		return 0, nil, domain.ErrVaultLocked
	}
	if sess.expired(now) {
		ZeroBytes(sess.dek)
		delete(s.sessions, pinboardID)
		s.pendingLocks = append(s.pendingLocks, pinboardID)
		return 0, nil, domain.ErrVaultLocked
	}
	sess.lastActiveAt = now
	return sess.vaultID, append([]byte(nil), sess.dek...), nil
}

/**
 * flushLockNotices 在全部锁外发送 copySessionDEK 积累的锁定通知。
 */
func (s *VaultService) flushLockNotices() {
	s.mu.Lock()
	pending := s.pendingLocks
	s.pendingLocks = nil
	s.mu.Unlock()
	for _, pid := range pending {
		s.notifyLockState(pid, false)
	}
}

func (s *VaultService) notifyLockState(pinboardID int64, unlocked bool) {
	if s.onLockStateChanged != nil {
		s.onLockStateChanged(pinboardID, unlocked)
	}
}

func normalizeAutoLockSeconds(seconds int) int {
	if seconds < domain.MinVaultAutoLockSeconds {
		return domain.DefaultVaultAutoLockSeconds
	}
	if seconds > domain.MaxVaultAutoLockSeconds {
		return domain.MaxVaultAutoLockSeconds
	}
	return seconds
}
