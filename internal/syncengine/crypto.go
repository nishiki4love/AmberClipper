package syncengine

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/nishiki4love/AmberClipper/internal/vault"
)

const (
	/** groupKeySize 为组密钥长度。 */
	groupKeySize = 32
	/** minPassphraseRunes 为新建同步空间时的最短口令。 */
	minPassphraseRunes = 8
	/** maxKeyFileBytes 为密钥文件的大小上限。 */
	maxKeyFileBytes = 16 << 10

	keyFileFormat  = "amberclipper-sync-key"
	keyFileVersion = 1

	infoWrap  = "amberclipper:sync:wrap:v1"
	infoBatch = "amberclipper:sync:batch:v1"
	infoMedia = "amberclipper:sync:media:v1"
	infoNames = "amberclipper:sync:names:v1"
	infoFrame = "amberclipper:sync:lan-frame:v1"
	infoKeyID = "amberclipper:sync:key-id:v1"
)

/**
 * groupKeys 持有组密钥与按用途派生的子密钥。每种用途一把密钥，某一处误用随机数或泄漏不会波及其他用途。
 */
type groupKeys struct {
	master []byte
	batch  []byte
	media  []byte
	names  []byte
	frame  []byte
	/** id 为组密钥的公开标识，由单向派生得到，用来判断两端是否持有同一把密钥。 */
	id string
}

/**
 * newGroupKeys 接管 master 的所有权并派生全部子密钥。
 */
func newGroupKeys(master []byte) (*groupKeys, error) {
	if len(master) != groupKeySize {
		vault.ZeroBytes(master)
		return nil, fmt.Errorf("syncengine: invalid group key length %d", len(master))
	}
	k := &groupKeys{master: master}
	for _, d := range []struct {
		dst  *[]byte
		info string
	}{{&k.batch, infoBatch}, {&k.media, infoMedia}, {&k.names, infoNames}, {&k.frame, infoFrame}} {
		sub, err := vault.DeriveSubkey(master, d.info)
		if err != nil {
			k.zero()
			return nil, err
		}
		*d.dst = sub
	}
	id, err := vault.DeriveSubkey(master, infoKeyID)
	if err != nil {
		k.zero()
		return nil, err
	}
	k.id = hex.EncodeToString(id[:16])
	vault.ZeroBytes(id)
	return k, nil
}

func generateGroupKeys(random io.Reader) (*groupKeys, error) {
	master := make([]byte, groupKeySize)
	if _, err := io.ReadFull(random, master); err != nil {
		return nil, fmt.Errorf("syncengine: generate group key: %w", err)
	}
	return newGroupKeys(master)
}

/**
 * zero 清零全部密钥字节。调用方必须保证不再有并发的加解密，否则正在写出的密文会用到半清零的密钥。
 */
func (k *groupKeys) zero() {
	if k == nil {
		return
	}
	for _, b := range [][]byte{k.master, k.batch, k.media, k.names, k.frame} {
		vault.ZeroBytes(b)
	}
}

/**
 * name 生成服务器上的文件名。直接使用 UUID、内容哈希或序号会让服务器得知条目身份、重复内容与同步频率之外的信息。
 */
func (k *groupKeys) name(parts ...string) string {
	mac := hmac.New(sha256.New, k.names)
	for _, p := range parts {
		// 长度前缀避免不同的分段拼出相同的输入。
		fmt.Fprintf(mac, "%d:%s|", len(p), p)
	}
	return hex.EncodeToString(mac.Sum(nil)[:20])
}

/**
 * openSealed 解密并把任何认证失败统一归为 ErrTampered，避免向上传递密码库的细节。
 */
func openSealed(key, sealed []byte, aad string) ([]byte, error) {
	plain, err := vault.DecryptAEAD(key, sealed, []byte(aad))
	if err != nil {
		return nil, fmt.Errorf("%w: authentication failed", ErrTampered)
	}
	return plain, nil
}

func sumHex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

/**
 * keyFile 为服务器上唯一的公开格式文件，只含口令派生参数、随机盐与被包裹的组密钥。
 */
type keyFile struct {
	Format      string `json:"format"`
	Version     int    `json:"version"`
	KDF         string `json:"kdf"`
	MemoryKiB   uint32 `json:"memory_kib"`
	Iterations  uint32 `json:"iterations"`
	Parallelism uint8  `json:"parallelism"`
	Salt        []byte `json:"salt"`
	KeyID       string `json:"key_id"`
	Wrapped     []byte `json:"wrapped"`
}

/**
 * aad 绑定全部公开参数，服务器改动其中任何一项都会导致解包失败。
 */
func (f keyFile) aad() []byte {
	return fmt.Appendf(nil, "%s|%d|%s|%d|%d|%d|%x|%s", f.Format, f.Version, f.KDF, f.MemoryKiB, f.Iterations, f.Parallelism, f.Salt, f.KeyID)
}

/**
 * validate 限制服务器给出的派生参数，过大的内存成本会让本机耗尽内存，过小则说明文件被改动。
 */
func (f keyFile) validate() error {
	switch {
	case f.Format != keyFileFormat || f.Version != keyFileVersion || f.KDF != vault.DefaultKDFAlgorithm:
		return fmt.Errorf("%w: unsupported key file", ErrTampered)
	case f.MemoryKiB < 8<<10 || f.MemoryKiB > 512<<10 || f.Iterations < 1 || f.Iterations > 10 || f.Parallelism < 1 || f.Parallelism > 16:
		return fmt.Errorf("%w: key derivation parameters out of range", ErrTampered)
	case len(f.Salt) != vault.SaltSize || !hexName(f.KeyID):
		return fmt.Errorf("%w: malformed key file", ErrTampered)
	}
	return nil
}

func wrapKey(passphrase, salt []byte, params vault.KDFParams) ([]byte, error) {
	kek := vault.DeriveKEK(passphrase, salt, params)
	defer vault.ZeroBytes(kek)
	return vault.DeriveSubkey(kek, infoWrap)
}

/**
 * sealKeyFile 用口令包裹组密钥，生成可以放到服务器上的密钥文件。
 */
func sealKeyFile(keys *groupKeys, passphrase []byte, params vault.KDFParams, random io.Reader) ([]byte, error) {
	if utf8.RuneCount(passphrase) < minPassphraseRunes {
		return nil, ErrWeakPassphrase
	}
	params = params.Normalize()
	f := keyFile{
		Format: keyFileFormat, Version: keyFileVersion, KDF: vault.DefaultKDFAlgorithm,
		MemoryKiB: params.MemoryKiB, Iterations: params.Iterations, Parallelism: params.Parallelism,
		Salt: make([]byte, vault.SaltSize), KeyID: keys.id,
	}
	if _, err := io.ReadFull(random, f.Salt); err != nil {
		return nil, fmt.Errorf("syncengine: generate salt: %w", err)
	}
	kek, err := wrapKey(passphrase, f.Salt, params)
	if err != nil {
		return nil, err
	}
	defer vault.ZeroBytes(kek)
	if f.Wrapped, err = vault.EncryptAEAD(kek, keys.master, f.aad()); err != nil {
		return nil, err
	}
	return json.Marshal(f)
}

func parseKeyFile(data []byte) (keyFile, error) {
	var f keyFile
	if err := json.Unmarshal(data, &f); err != nil {
		return f, fmt.Errorf("%w: malformed key file", ErrTampered)
	}
	return f, f.validate()
}

/**
 * openKeyFile 用口令解开组密钥。
 */
func openKeyFile(f keyFile, passphrase []byte) (*groupKeys, error) {
	kek, err := wrapKey(passphrase, f.Salt, vault.KDFParams{MemoryKiB: f.MemoryKiB, Iterations: f.Iterations, Parallelism: f.Parallelism})
	if err != nil {
		return nil, err
	}
	defer vault.ZeroBytes(kek)
	master, err := vault.DecryptAEAD(kek, f.Wrapped, f.aad())
	if err != nil {
		return nil, ErrWrongPassphrase
	}
	keys, err := newGroupKeys(master)
	if err != nil {
		return nil, err
	}
	if keys.id != f.KeyID {
		keys.zero()
		return nil, errors.Join(ErrTampered, errors.New("key id mismatch"))
	}
	return keys, nil
}

/**
 * hexName 判断名称是否只由小写十六进制字符组成，用于过滤服务器列表与远端给出的标识。
 */
func hexName(s string) bool {
	return len(s) >= 16 && len(s) <= 64 && strings.Trim(s, "0123456789abcdef") == ""
}
