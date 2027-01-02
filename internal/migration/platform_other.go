//go:build !darwin

package migration

import (
	"errors"
	"os"
)

/**
 * volumeInfo 描述目标所在的卷。
 */
type volumeInfo struct {
	Available uint64
	ReadOnly  bool
	Network   bool
}

/**
 * statVolume 在其他平台尚未实现。宁可拒绝迁移，也不在不了解空间与卷类型时开始复制。
 */
func statVolume(string) (volumeInfo, error) {
	return volumeInfo{}, errors.ErrUnsupported
}

func flushFile(f *os.File) error { return f.Sync() }

func renameNoReplace(from, to string) error {
	if exists(to) {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: os.ErrExist}
	}
	return os.Rename(from, to)
}

func tryLock(*os.File) (bool, error) { return true, nil }
