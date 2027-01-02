/**
 * @file internal/app/sync_secrets.go
 * @description WebDAV 密码的归属：每次写入钥匙串都登记它属于哪台服务器，取用之前核对，换了服务器必须重新填写。
 *
 * 引擎在登录成功后立即保存密码，此后的上传仍可能失败，因此归属跟随写入动作登记，不能等整轮同步成功。
 * 先清除旧归属、再写密码、最后写新归属，中途崩溃只会留下「归属不明」，而归属不明的密码一律不用。
 */
package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/storage"
	"github.com/nishiki4love/AmberClipper/internal/syncengine"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/internal/vault"
)

const (
	/** syncOriginKey 记录钥匙串中的 WebDAV 密码属于哪台服务器。 */
	syncOriginKey = "app_webdav_origin"
	/** syncPasswordKey 与 syncGroupKey 为同步引擎保存 WebDAV 密码与组密钥的钥匙串条目名。 */
	syncPasswordKey = "sync-webdav-password"
	syncGroupKey    = "sync-webdav-group-key"
)

/**
 * boundSecrets 在钥匙串之上维护 WebDAV 密码的归属，其余条目原样转发。
 */
type boundSecrets struct {
	syncengine.SecretStore
	state *storage.SyncRepository
	/** onSaved 在 WebDAV 凭证写入之后调用。引擎在后台写钥匙串，界面在首轮同步结束时读到的可能还是写入之前的状态。 */
	onSaved func()

	mu sync.Mutex
	/** owners 为本次运行中用户提交过的密码摘要与对应服务器，只在内存中保留。写入可能晚于换服务器，因此按内容对应。 */
	owners map[[sha256.Size]byte]string
}

/**
 * claim 登记用户刚刚提交的密码属于哪台服务器，须在把密码交给引擎之前调用。
 */
func (b *boundSecrets) claim(password []byte, origin string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.owners == nil {
		b.owners = map[[sha256.Size]byte]string{}
	}
	b.owners[sha256.Sum256(password)] = origin
}

func (b *boundSecrets) Set(key string, value []byte) error {
	err := b.set(key, value)
	if err == nil && b.onSaved != nil && (key == syncPasswordKey || key == syncGroupKey) {
		b.onSaved()
	}
	return err
}

/**
 * Delete 删除密码时一并清除归属。先清归属再删密码，中途失败只会留下不被使用的密码。
 */
func (b *boundSecrets) Delete(key string) error {
	if key != syncPasswordKey {
		return b.SecretStore.Delete(key)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.owners = nil
	if err := b.state.SetState(context.Background(), syncOriginKey, ""); err != nil {
		return fmt.Errorf("amberclipper: 清除密码归属失败: %w", err)
	}
	return b.SecretStore.Delete(key)
}

func (b *boundSecrets) set(key string, value []byte) error {
	if key != syncPasswordKey || len(value) == 0 {
		return b.SecretStore.Set(key, value)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	// 归属必须与密码一起更新，不受同步停止的影响。
	ctx := context.Background()
	owner := b.owners[sha256.Sum256(value)]
	if owner == "" {
		// 不是本次提交的密码，只可能是引擎把读出的旧值写回，归属不变。
		if saved, err := b.SecretStore.Get(key); err == nil && bytes.Equal(saved, value) {
			vault.ZeroBytes(saved)
			return nil
		}
	}
	if err := b.state.SetState(ctx, syncOriginKey, ""); err != nil {
		return fmt.Errorf("amberclipper: 清除密码归属失败: %w", err)
	}
	if err := b.SecretStore.Set(key, value); err != nil {
		return err
	}
	if err := b.state.SetState(ctx, syncOriginKey, owner); err != nil {
		return fmt.Errorf("amberclipper: 登记密码归属失败: %w", err)
	}
	return nil
}

/**
 * authorize 确认已保存的密码可以发给指定服务器。没有保存过密码时放行，引擎会自行要求填写。
 * @returns 归属不同或不明时返回 errSyncOtherServer。
 */
func (b *boundSecrets) authorize(ctx context.Context, origin string) error {
	owner, err := b.owner(ctx)
	if err != nil {
		return err
	}
	if owner != "" && owner == origin {
		return nil
	}
	saved, err := b.SecretStore.Get(syncPasswordKey)
	defer vault.ZeroBytes(saved)
	if errors.Is(err, syncengine.ErrSecretNotFound) || (err == nil && len(saved) == 0) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%w: %w", syncengine.ErrSecretStore, err)
	}
	return errSyncOtherServer
}

/**
 * owner 返回已保存密码所属的服务器，不明时为空。旧记录可能省略了默认端口，这里统一补齐。
 */
func (b *boundSecrets) owner(ctx context.Context) (string, error) {
	saved, err := b.state.State(ctx, syncOriginKey)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return "", fmt.Errorf("amberclipper: 读取密码归属失败: %w", err)
	}
	return amberui.WebDAVOrigin(saved), nil
}

/**
 * usesWebDAV 判断当前设置是否会用到 WebDAV 凭证。
 */
func usesWebDAV(cfg domain.AppSettings) bool {
	return cfg.SyncActive() && cfg.SyncTransport == domain.SyncTransportWebDAV
}
