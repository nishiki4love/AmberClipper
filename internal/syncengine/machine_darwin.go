package syncengine

import (
	"errors"
	"fmt"
	"time"

	"github.com/ebitengine/purego"
	"github.com/google/uuid"
	"golang.org/x/sys/unix"
)

/**
 * systemMachineID 返回这台电脑的硬件标识（与「系统信息」中的硬件 UUID 相同），更新或重装系统后不变，同型号的电脑也各不相同。
 * 不能使用 sysctl 的 kern.uuid：它是内核文件的构建标识，随每次系统更新变化，系统版本相同的同型号电脑则完全一致。
 * 返回值只用于计算摘要，从不落盘或离开本机。
 */
func systemMachineID() (string, error) {
	lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	if err != nil {
		return "", fmt.Errorf("syncengine: load libSystem: %w", err)
	}
	fn, err := purego.Dlsym(lib, "gethostuuid")
	if err != nil {
		return "", fmt.Errorf("syncengine: find gethostuuid: %w", err)
	}
	var gethostuuid func(id *uuid.UUID, wait *unix.Timespec) int32
	purego.RegisterFunc(&gethostuuid, fn)

	var id uuid.UUID
	wait := unix.NsecToTimespec(int64(time.Second))
	if gethostuuid(&id, &wait) != 0 || id == uuid.Nil {
		return "", errors.New("syncengine: hardware uuid is unavailable")
	}
	return id.String(), nil
}
