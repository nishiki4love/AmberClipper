package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"

	"golang.org/x/crypto/argon2"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

const (
	/** DefaultKDFAlgorithm 表示本地加密私密分组默认使用的密钥派生算法标识。 */
	DefaultKDFAlgorithm = "argon2id"
	/** DefaultArgon2MemoryKiB 表示生产环境 Argon2id 默认内存成本（64 MiB）。 */
	DefaultArgon2MemoryKiB uint32 = 64 * 1024
	/** DefaultArgon2Iterations 表示生产环境 Argon2id 默认时间成本（3 次迭代）。 */
	DefaultArgon2Iterations uint32 = 3
	/** DefaultArgon2Parallelism 表示生产环境 Argon2id 默认并行度（4 线程）。 */
	DefaultArgon2Parallelism uint8 = 4

	/** DEKSize 表示数据加密密钥（AES-256）字节长度。 */
	DEKSize = 32
	/** SaltSize 表示 Argon2id 随机盐值字节长度。 */
	SaltSize = 16
	/** GCMNonceSize 表示 AES-256-GCM 标准 96 位随机 Nonce 字节长度。 */
	GCMNonceSize = 12
	/** RecoveryEntropyBytes 表示一次性恢复密钥底层随机熵字节数（160 bit -> 32 位 Base32）。 */
	RecoveryEntropyBytes = 20

	/** hkdfInfoPayload 用于将 DEK 经 HKDF-SHA256 派生出条目正文密文专用子密钥。 */
	hkdfInfoPayload = "amberclipper:vault:payload:v1"
	/** hkdfInfoMedia 用于将 DEK 经 HKDF-SHA256 派生出加密媒体文件专用子密钥。 */
	hkdfInfoMedia = "amberclipper:vault:media:v1"
	/** hkdfInfoContentHash 用于将 DEK 派生为条目去重标识的 HMAC 专用子密钥。 */
	hkdfInfoContentHash = "amberclipper:vault:content-hash:v1"
	/** hkdfInfoRecoveryWrap 用于将一次性恢复密钥熵派生为包裹 DEK 的专用加密密钥。 */
	hkdfInfoRecoveryWrap = "amberclipper:vault:recovery-wrap:v1"
	/** verifierPlaintext 为口令验证密文的固定明文标识。 */
	verifierPlaintext = "amberclipper-vault-verifier-v1"
)

var recoveryBase32 = base32.StdEncoding.WithPadding(base32.NoPadding)

/**
 * KDFParams 封装 Argon2id 密钥派生参数；生产默认采用 64 MiB / 3 次迭代 / 4 并行度。
 */
type KDFParams struct {
	MemoryKiB   uint32
	Iterations  uint32
	Parallelism uint8
}

/**
 * DefaultKDFParams 返回符合安全基线的 Argon2id 默认参数（64 MiB / 3 次迭代 / 4 并行度）。
 */
func DefaultKDFParams() KDFParams {
	return KDFParams{
		MemoryKiB:   DefaultArgon2MemoryKiB,
		Iterations:  DefaultArgon2Iterations,
		Parallelism: DefaultArgon2Parallelism,
	}
}

/**
 * Normalize 对缺省字段回退至生产默认参数，防止零值参数传入 Argon2id 触发 panic。
 */
func (p KDFParams) Normalize() KDFParams {
	out := p
	if out.MemoryKiB == 0 {
		out.MemoryKiB = DefaultArgon2MemoryKiB
	}
	if out.Iterations == 0 {
		out.Iterations = DefaultArgon2Iterations
	}
	if out.Parallelism == 0 {
		out.Parallelism = DefaultArgon2Parallelism
	}
	return out
}

/**
 * ZeroBytes 显式覆写敏感密钥或口令字节切片为全 0x00 并通过 runtime.KeepAlive 防止编译器优化消除。
 * @param buf 待擦除的敏感字节缓冲区。
 */
func ZeroBytes(buf []byte) {
	if len(buf) == 0 {
		return
	}
	clear(buf)
	runtime.KeepAlive(buf)
}

/**
 * randomBytes 从操作系统密码学安全随机源读取 n 字节随机数。
 */
func randomBytes(n int) ([]byte, error) {
	buf := make([]byte, n)
	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return nil, fmt.Errorf("vault: read crypto rand: %w", err)
	}
	return buf, nil
}

/**
 * DeriveKEK 使用 Argon2id 从用户口令与随机盐派生 32 字节密钥加密密钥（KEK）。
 * 调用方使用完毕后必须立即调用 ZeroBytes 擦除返回值。
 */
func DeriveKEK(passphrase, salt []byte, params KDFParams) []byte {
	p := params.Normalize()
	return argon2.IDKey(passphrase, salt, p.Iterations, p.MemoryKiB, p.Parallelism, DEKSize)
}

/**
 * DeriveSubkey 使用 HKDF-SHA256 从主密钥派生指定域分离用途（如 payload 或 media）的 32 字节独立子密钥。
 * 调用方使用完毕后必须立即调用 ZeroBytes 擦除返回值。
 */
func DeriveSubkey(masterKey []byte, info string) ([]byte, error) {
	if len(masterKey) == 0 {
		return nil, fmt.Errorf("%w: empty master key", domain.ErrInvalidArgument)
	}
	subkey, err := hkdf.Key(sha256.New, masterKey, nil, info, DEKSize)
	if err != nil {
		return nil, fmt.Errorf("vault: hkdf derive %q: %w", info, err)
	}
	return subkey, nil
}

/**
 * EncryptAEAD 使用 AES-256-GCM 加密明文并绑定附加认证数据（AAD），输出格式为 [12B 随机 Nonce || Ciphertext || 16B Tag]。
 */
func EncryptAEAD(key, plaintext, aad []byte) ([]byte, error) {
	if len(key) != DEKSize {
		return nil, fmt.Errorf("%w: invalid aes-256 key length %d", domain.ErrInvalidArgument, len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("vault: init aes cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("vault: init gcm: %w", err)
	}
	nonce, err := randomBytes(gcm.NonceSize())
	if err != nil {
		return nil, err
	}
	out := make([]byte, len(nonce), len(nonce)+len(plaintext)+gcm.Overhead())
	copy(out, nonce)
	return gcm.Seal(out, nonce, plaintext, aad), nil
}

/**
 * DecryptAEAD 使用 AES-256-GCM 校验 AAD 与认证标签并解密密文，任何比特篡改或密钥不匹配均返回错误。
 */
func DecryptAEAD(key, sealed, aad []byte) ([]byte, error) {
	if len(key) != DEKSize {
		return nil, fmt.Errorf("%w: invalid aes-256 key length %d", domain.ErrInvalidArgument, len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("vault: init aes cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("vault: init gcm: %w", err)
	}
	nonceSize := gcm.NonceSize()
	if len(sealed) < nonceSize+gcm.Overhead() {
		return nil, errors.New("vault: ciphertext too short")
	}
	nonce := sealed[:nonceSize]
	ciphertext := sealed[nonceSize:]
	plaintext, err := gcm.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return nil, fmt.Errorf("vault: gcm authentication failed: %w", err)
	}
	return plaintext, nil
}

/**
 * SealContentHash 把明文内容哈希转换为只有持有 DEK 才能复算的去重标识，格式为 enc:<hex(HMAC-SHA256)>。
 * 直接保留明文 SHA-256 会让拿到数据库的人逐个猜测内容并离线比对。
 */
func SealContentHash(dek []byte, plainHash string) (string, error) {
	key, err := DeriveSubkey(dek, hkdfInfoContentHash)
	if err != nil {
		return "", err
	}
	defer ZeroBytes(key)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(plainHash))
	return domain.EncryptedContentHashPrefix + hex.EncodeToString(mac.Sum(nil)), nil
}

/**
 * GenerateRecoveryKey 生成 160 位密码学随机一次性恢复密钥，返回：
 * 1. formatted：按 4 字符分组连字符排版的大写 Base32 展示串（供用户离线抄录）；
 * 2. raw：20 字节原始熵（使用完毕须立即调用 ZeroBytes）；
 * 3. hash：raw 的 32 字节 SHA-256 摘要（仅此哈希落盘校验）。
 */
func GenerateRecoveryKey() (formatted string, raw []byte, hash []byte, err error) {
	raw, err = randomBytes(RecoveryEntropyBytes)
	if err != nil {
		return "", nil, nil, err
	}
	encoded := recoveryBase32.EncodeToString(raw)
	parts := make([]string, 0, len(encoded)/4+1)
	for i := 0; i < len(encoded); i += 4 {
		end := min(i+4, len(encoded))
		parts = append(parts, encoded[i:end])
	}
	formatted = strings.Join(parts, "-")
	sum := sha256.Sum256(raw)
	hash = append([]byte(nil), sum[:]...)
	return formatted, raw, hash, nil
}

/**
 * NormalizeAndDecodeRecoveryKey 规范化用户输入的一次性恢复密钥（忽略大小写、空白与连字符）并还原原始熵字节。
 */
func NormalizeAndDecodeRecoveryKey(input string) ([]byte, error) {
	cleaned := strings.ToUpper(strings.TrimSpace(input))
	cleaned = strings.ReplaceAll(cleaned, "-", "")
	cleaned = strings.ReplaceAll(cleaned, " ", "")
	cleaned = strings.ReplaceAll(cleaned, "\t", "")
	cleaned = strings.ReplaceAll(cleaned, "\n", "")
	if cleaned == "" {
		return nil, domain.ErrInvalidRecoveryKey
	}
	raw, err := recoveryBase32.DecodeString(cleaned)
	if err != nil || len(raw) != RecoveryEntropyBytes {
		ZeroBytes(raw)
		return nil, domain.ErrInvalidRecoveryKey
	}
	return raw, nil
}

/**
 * HashRecoveryRaw 计算恢复密钥原始熵的 SHA-256 校验摘要。
 */
func HashRecoveryRaw(raw []byte) []byte {
	sum := sha256.Sum256(raw)
	return append([]byte(nil), sum[:]...)
}

func vaultVerifyAAD(pinboardID int64) []byte {
	return []byte(fmt.Sprintf("amberclipper:vault-verify:%d", pinboardID))
}

func vaultWrapDEKAAD(pinboardID int64) []byte {
	return []byte(fmt.Sprintf("amberclipper:vault-wrap-dek:%d", pinboardID))
}

func vaultRecoveryWrapAAD(pinboardID int64) []byte {
	return []byte(fmt.Sprintf("amberclipper:vault-recovery-dek:%d", pinboardID))
}

func vaultItemPayloadAAD(vaultID, itemID int64) []byte {
	return []byte(fmt.Sprintf("vault:%d:item:%d", vaultID, itemID))
}

func vaultMediaAAD(vaultID, itemID int64, role string) []byte {
	return []byte(fmt.Sprintf("vault:%d:item:%d:media:%s", vaultID, itemID, role))
}
