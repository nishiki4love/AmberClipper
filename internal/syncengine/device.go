package syncengine

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/storage"
)

/** stateMachine 保存资料库与本机的绑定，值为随机盐与加盐摘要，不含硬件标识本身。 */
const stateMachine = "device/machine"

/**
 * machineBinding 把资料库或设备身份绑定到一台电脑。加盐后即使文件外泄，也不能与其他软件收集的硬件标识对应起来。
 */
type machineBinding string

func bindMachine(machine string, random io.Reader) (machineBinding, error) {
	salt := make([]byte, 16)
	if _, err := io.ReadFull(random, salt); err != nil {
		return "", err
	}
	return bindingFor(hex.EncodeToString(salt), machine), nil
}

func bindingFor(salt, machine string) machineBinding {
	sum := sha256.Sum256([]byte("amberclipper:sync:machine:v1\n" + salt + "\n" + machine))
	return machineBinding(salt + ":" + hex.EncodeToString(sum[:]))
}

func (b machineBinding) matches(machine string) bool {
	salt, _, _ := strings.Cut(string(b), ":")
	return subtle.ConstantTimeCompare([]byte(b), []byte(bindingFor(salt, machine))) == 1
}

/**
 * machineID 读取本机标识。取不到时返回空串，此时不做绑定校验，也不更换设备标识：
 * 误判会让用户重新配对，而资料库被复制的情形仍能由写入流分叉识别，见 davSync.loadOwn。
 */
func (c Config) machineID() string {
	read := c.MachineID
	if read == nil {
		read = systemMachineID
	}
	id, err := read()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(id)
}

/**
 * bindDevice 核对资料库是否仍在原来的电脑上，返回可用的设备标识。
 * 资料库被复制到另一台电脑后，两台机器若共用设备标识，版本向量会把对方的修改当作自己早先的修改，
 * 并发编辑的一方就会无声消失，因此第一次在新电脑上打开时换用新标识与新的写入目录。
 */
func bindDevice(ctx context.Context, repo *storage.SyncRepository, machine string, random io.Reader) (string, error) {
	if machine == "" {
		return repo.DeviceID(ctx)
	}
	if random == nil {
		random = rand.Reader
	}
	saved, err := repo.State(ctx, stateMachine)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return "", err
	}
	if machineBinding(saved).matches(machine) {
		return repo.DeviceID(ctx)
	}
	binding, err := bindMachine(machine, random)
	if err != nil {
		return "", err
	}
	if saved == "" {
		if err := repo.SetState(ctx, stateMachine, string(binding)); err != nil {
			return "", err
		}
		return repo.DeviceID(ctx)
	}
	return renewDevice(ctx, repo, sharedAll, func(tx *storage.SyncTx) error {
		if err := tx.SetState(stateMachine, string(binding)); err != nil {
			return err
		}
		// 原来的电脑仍在写原目录，两台共用一个目录会破坏其他设备读到的哈希链。
		return tx.DeleteState(stateOwn)
	})
}

/** sharedAll 表示更换标识时，现有的全部修改都由两份资料库共有。 */
const sharedAll = maxStampNano

/**
 * renewDevice 更换设备标识，并让之后的并发修改能够被识别。
 *
 * 版本向量以设备标识为键。换名之后，新的修改不再隐含「包含旧标识的修改」，因此先把每条记录当前的来历写进因果记录，
 * 否则这台机器随后的正常编辑会被其他设备误判为冲突。
 * @param shared 两份资料库分开的时间下限：不晚于它的修改双方都有。更晚且尚未上传的修改只存在于本机，改由新标识署名，
 * 否则它们与另一份资料库的修改使用同一个键，较晚的一方会被当作包含较早的一方。
 * @param extra 在同一事务内执行。
 */
func renewDevice(ctx context.Context, repo *storage.SyncRepository, shared int64, extra func(tx *storage.SyncTx) error) (string, error) {
	var id string
	err := repo.ApplyRemoteVia(ctx, domain.SyncTransportWebDAV, func(tx *storage.SyncTx) error {
		old, err := tx.State(stateDeviceID)
		if err != nil {
			return err
		}
		if id, err = tx.RenewDeviceID(); err != nil {
			return err
		}
		causals, err := tx.StatesWithPrefix(stateCausalPrefix)
		if err != nil {
			return err
		}
		records, err := tx.Records()
		if err != nil {
			return err
		}
		for _, r := range records {
			s := stampOf(r.Meta)
			c := decodeCausal(causals[stateCausalPrefix+r.Meta.UUID])
			known := s.dot()
			if r.Meta.Dirty != domain.SyncClean && s.Origin == old && s.At > shared {
				if err := tx.Reassign(r, id); err != nil {
					return err
				}
				known = clock{id: s.At}
				if shared > 0 {
					known[old] = shared
				}
			}
			c.History = c.History.join(known)
			raw, err := json.Marshal(c)
			if err != nil {
				return err
			}
			if err := tx.SetState(stateCausalPrefix+r.Meta.UUID, string(raw)); err != nil {
				return err
			}
		}
		return extra(tx)
	})
	return id, err
}
