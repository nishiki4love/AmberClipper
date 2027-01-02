package syncengine

import (
	"os/exec"
	"regexp"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

/**
 * TestSystemMachineIDIsHardware 验证本机标识来自硬件。内核构建标识（kern.uuid）会随系统更新变化，
 * 用它绑定会让每次更新都作废全部局域网配对，也分不清两台同型号同系统的电脑。
 */
func TestSystemMachineIDIsHardware(t *testing.T) {
	t.Parallel()
	id, err := systemMachineID()
	must(t, err)
	if kernel, err := unix.Sysctl("kern.uuid"); err == nil && strings.EqualFold(kernel, id) {
		t.Error("本机标识不得使用内核构建标识")
	}
	out, err := exec.Command("/usr/sbin/ioreg", "-rd1", "-c", "IOPlatformExpertDevice").Output()
	must(t, err)
	m := regexp.MustCompile(`"IOPlatformUUID" = "([0-9A-F-]+)"`).FindSubmatch(out)
	if m == nil {
		t.Skip("系统没有给出硬件标识，无从核对")
	}
	if !strings.EqualFold(string(m[1]), id) {
		t.Error("本机标识与系统登记的硬件标识不一致")
	}
	if again, err := systemMachineID(); err != nil || again != id {
		t.Errorf("重复读取结果不同: %v", err)
	}
}
