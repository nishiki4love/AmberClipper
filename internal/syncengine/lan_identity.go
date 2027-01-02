package syncengine

import (
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/vault"
)

const (
	identityFileName = "sync_device.pem"
	/** identityMachineBlock 为私钥文件中记录所属电脑的 PEM 段，TLS 读取证书时会忽略它。 */
	identityMachineBlock = "AMBERCLIPPER MACHINE"
)

/**
 * identity 为本机在局域网中的设备身份：一张自签证书与它的私钥。对端固定证书指纹，证书内容不承载任何信任。
 */
type identity struct {
	cert        tls.Certificate
	fingerprint string
}

/**
 * loadIdentity 读取或生成设备身份。私钥文件权限固定为 0600，发现更宽的权限时先收紧再使用。
 * 身份代表一台电脑。迁移助理会把它连同用户目录一起复制到新电脑，两台共用证书时其他设备无法区分它们，
 * 因此所属电脑不符时重新生成，新电脑需要重新配对，原来的电脑不受影响。
 * @param machine 本机标识，为空时不校验。
 */
func loadIdentity(dir, machine string, random io.Reader) (*identity, error) {
	if dir == "" {
		return nil, errors.New("syncengine: identity directory is empty")
	}
	path := filepath.Join(dir, identityFileName)
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return createIdentity(dir, path, machine, random)
	case err != nil:
		return nil, fmt.Errorf("syncengine: inspect device identity: %w", err)
	case !info.Mode().IsRegular():
		return nil, errors.New("syncengine: device identity is not a regular file")
	case info.Mode().Perm() != 0o600:
		if err := os.Chmod(path, 0o600); err != nil {
			return nil, fmt.Errorf("syncengine: restrict device identity: %w", err)
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("syncengine: read device identity: %w", err)
	}
	defer vault.ZeroBytes(raw)
	cert, err := tls.X509KeyPair(raw, raw)
	if err != nil {
		// 自动重建会让全部已配对设备失效，交由用户决定。
		return nil, fmt.Errorf("syncengine: device identity is damaged: %w", err)
	}
	if machine == "" {
		return newIdentity(cert), nil
	}
	for block, rest := pem.Decode(raw); block != nil; block, rest = pem.Decode(rest) {
		if block.Type != identityMachineBlock {
			continue
		}
		if machineBinding(block.Bytes).matches(machine) {
			return newIdentity(cert), nil
		}
		return createIdentity(dir, path, machine, random)
	}
	// 生成时取不到本机标识，现在补上。
	mark, err := machineBlock(machine, random)
	if err != nil {
		return nil, err
	}
	data := append(append([]byte(nil), raw...), mark...)
	defer vault.ZeroBytes(data)
	if err := writePrivateFile(path, data); err != nil {
		return nil, fmt.Errorf("syncengine: save device identity: %w", err)
	}
	return newIdentity(cert), nil
}

func machineBlock(machine string, random io.Reader) ([]byte, error) {
	if machine == "" {
		return nil, nil
	}
	binding, err := bindMachine(machine, random)
	if err != nil {
		return nil, fmt.Errorf("syncengine: bind device identity: %w", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: identityMachineBlock, Bytes: []byte(binding)}), nil
}

func newIdentity(cert tls.Certificate) *identity {
	return &identity{cert: cert, fingerprint: sumHex(cert.Certificate[0])}
}

func createIdentity(dir, path, machine string, random io.Reader) (*identity, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("syncengine: create identity directory: %w", err)
	}
	seed := make([]byte, ed25519.SeedSize)
	serial := make([]byte, 16)
	for _, b := range [][]byte{seed, serial} {
		if _, err := io.ReadFull(random, b); err != nil {
			return nil, fmt.Errorf("syncengine: generate device key: %w", err)
		}
	}
	defer vault.ZeroBytes(seed)
	serial[0] = serial[0]&0x7f | 1
	key := ed25519.NewKeyFromSeed(seed)
	// 证书不写入主机名、用户名与创建时间，任何能连上端口的人都可能看到它。
	template := &x509.Certificate{
		SerialNumber: new(big.Int).SetBytes(serial),
		Subject:      pkix.Name{CommonName: "AmberClipper"},
		NotBefore:    time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:     time.Date(2120, 1, 1, 0, 0, 0, 0, time.UTC),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(random, template, template, key.Public(), key)
	if err != nil {
		return nil, fmt.Errorf("syncengine: create device certificate: %w", err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("syncengine: encode device key: %w", err)
	}
	defer vault.ZeroBytes(pkcs8)
	mark, err := machineBlock(machine, random)
	if err != nil {
		return nil, err
	}
	data := append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})...)
	data = append(data, mark...)
	defer vault.ZeroBytes(data)
	if err := writePrivateFile(path, data); err != nil {
		return nil, fmt.Errorf("syncengine: save device identity: %w", err)
	}
	return newIdentity(tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}), nil
}

/**
 * writePrivateFile 以 0600 权限原子写入。os.CreateTemp 创建的文件从一开始就是 0600，没有短暂可读的窗口。
 */
func writePrivateFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
