package syncengine

import (
	"errors"
	"fmt"

	"github.com/egoist/mygo"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/vault"
)

/**
 * SecretStore 抽象系统钥匙串。Get 在条目不存在时返回 ErrSecretNotFound。
 * 系统可能弹出授权提示，引擎只在后台 goroutine 中调用。
 */
type SecretStore interface {
	Get(key string) ([]byte, error)
	Set(key string, value []byte) error
	Delete(key string) error
}

/** ErrSecretNotFound 表示钥匙串中没有对应条目。 */
var ErrSecretNotFound = errors.New("syncengine: secret not found")

const (
	secretDAVKey  = "sync-webdav-group-key"
	secretDAVPass = "sync-webdav-password"
	secretLANKey  = "sync-lan-group-key"
)

type systemSecrets struct{}

/**
 * SystemSecretStore 返回由 MyGo 提供的系统钥匙串：macOS 登录钥匙串，按应用标识隔离，
 * 开发版与正式版互不可见。它属于登录钥匙串，不随 iCloud 钥匙串同步。
 */
func SystemSecretStore() SecretStore { return systemSecrets{} }

func (systemSecrets) Get(key string) ([]byte, error) {
	v, err := mygo.Secrets.Get(key)
	if errors.Is(err, mygo.ErrSecretNotFound) {
		return nil, ErrSecretNotFound
	}
	return v, err
}

func (systemSecrets) Set(key string, value []byte) error { return mygo.Secrets.Set(key, value) }

func (systemSecrets) Delete(key string) error { return mygo.Secrets.Delete(key) }

/**
 * loadSecret 读取一项凭证，没有钥匙串或没有保存时返回 nil。
 */
func loadSecret(store SecretStore, key string) ([]byte, error) {
	if store == nil {
		return nil, nil
	}
	v, err := store.Get(key)
	if errors.Is(err, ErrSecretNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSecretStore, err)
	}
	return v, nil
}

/**
 * HasRemembered 判断钥匙串中是否保存了该传输方式的组密钥，供界面决定是否需要输入口令。系统可能弹出授权提示。
 */
func (e *Engine) HasRemembered(transport domain.SyncTransport) (bool, error) {
	key := secretDAVKey
	if transport == domain.SyncTransportLAN {
		key = secretLANKey
	}
	v, err := loadSecret(e.cfg.Secrets, key)
	defer vault.ZeroBytes(v)
	return len(v) > 0, err
}

/**
 * ForgetCredentials 删除钥匙串中的全部同步凭证。正在运行的同步不受影响，直到下次停止。
 */
func (e *Engine) ForgetCredentials() error {
	if e.cfg.Secrets == nil {
		return nil
	}
	var errs []error
	for _, key := range []string{secretDAVKey, secretDAVPass, secretLANKey} {
		if err := e.cfg.Secrets.Delete(key); err != nil && !errors.Is(err, ErrSecretNotFound) {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("%w: %w", ErrSecretStore, errors.Join(errs...))
	}
	return nil
}
