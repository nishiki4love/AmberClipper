package migration

import (
	"errors"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

/**
 * volumeInfo 描述目标所在的卷。
 */
type volumeInfo struct {
	Available uint64
	ReadOnly  bool
	Network   bool
}

func statVolume(path string) (volumeInfo, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return volumeInfo{}, err
	}
	return volumeInfo{
		Available: st.Bavail * uint64(st.Bsize),
		ReadOnly:  st.Flags&unix.MNT_RDONLY != 0,
		Network:   st.Flags&unix.MNT_LOCAL == 0,
	}, nil
}

/**
 * flushFile 把数据交给磁盘，但不要求磁盘清空自身缓存。
 * Go 的 File.Sync 在 macOS 上使用 F_FULLFSYNC，单次约数毫秒，数万张图片逐个执行要几分钟；
 * 因此逐个文件只做 fsync，提交之前再对数据库做一次 F_FULLFSYNC，它会一并清空磁盘缓存中此前的全部写入。
 */
func flushFile(f *os.File) error {
	return unix.Fsync(int(f.Fd()))
}

/**
 * renameNoReplace 重命名且绝不覆盖已有目标。exFAT 等文件系统不支持该标志时退回先检查再重命名。
 */
func renameNoReplace(from, to string) error {
	err := unix.RenamexNp(from, to, unix.RENAME_EXCL)
	if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EINVAL) {
		if exists(to) {
			return &os.LinkError{Op: "rename", Old: from, New: to, Err: syscall.EEXIST}
		}
		return os.Rename(from, to)
	}
	if err != nil {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	return nil
}

/**
 * tryLock 对文件加独占锁，已被占用时返回 false。进程退出后由系统自动释放，崩溃不会留下死锁。
 */
func tryLock(f *os.File) (bool, error) {
	err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return false, nil
	}
	return err == nil, err
}
