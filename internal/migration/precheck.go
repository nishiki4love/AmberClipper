package migration

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/storage"
)

/**
 * Plan 为预检通过后的迁移概要，可在用户确认之前展示。
 */
type Plan struct {
	SourceDir      string
	TargetDir      string
	FileCount      int
	TotalBytes     int64
	RequiredBytes  uint64
	AvailableBytes uint64
	Skipped        []SkippedFile

	/** anchor 为目标路径上已经存在的最近一级目录，目标本身存在时就是目标。 */
	anchor string
}

/**
 * Precheck 检查能否迁移到 targetDir。不冻结资料库，也不留下任何文件。
 */
func (s *Service) Precheck(ctx context.Context, targetDir string) (*Plan, error) {
	return s.precheck(ctx, targetDir)
}

func (s *Service) precheck(ctx context.Context, targetDir string) (*Plan, error) {
	trimmed := strings.TrimSpace(targetDir)
	// 相对路径取决于进程的工作目录，写进引导文件后含义不明。
	if !filepath.IsAbs(trimmed) {
		return nil, fmt.Errorf("%w: path must be absolute", ErrInvalidTarget)
	}
	target := filepath.Clean(trimmed)
	source := s.store.BaseDir()
	if source == "" || s.store.DBPath() != filepath.Join(source, storage.DefaultDatabaseFileName) {
		return nil, fmt.Errorf("%w: library does not use the standard layout", ErrSourceUnavailable)
	}

	anchor, err := existingAncestor(target)
	if err != nil {
		return nil, err
	}
	if err := checkRelation(source, target, anchor); err != nil {
		return nil, err
	}
	for _, suffix := range []string{"", "-wal", "-journal"} {
		if exists(filepath.Join(target, storage.DefaultDatabaseFileName+suffix)) {
			return nil, fmt.Errorf("%w: %s", ErrTargetHasLibrary, target)
		}
	}

	vol, err := s.volume(anchor)
	if err != nil {
		return nil, fmt.Errorf("migration: inspect target volume: %w", err)
	}
	if vol.Network {
		return nil, fmt.Errorf("%w: %s", ErrNetworkVolume, anchor)
	}
	if vol.ReadOnly {
		return nil, fmt.Errorf("%w: %s", ErrTargetReadOnly, anchor)
	}
	if err := probeWritable(anchor); err != nil {
		return nil, err
	}

	list, err := s.scan(ctx, source)
	if err != nil {
		return nil, err
	}
	if err := list.checkConflicts(target); err != nil {
		return nil, err
	}
	// 多留四分之一：改写数据库需要额外的日志空间，迁移之后也还要继续写入。
	required := uint64(list.bytes + list.bytes/4)
	if vol.Available < required {
		return nil, &SpaceError{Required: required, Available: vol.Available}
	}
	return &Plan{
		SourceDir: source, TargetDir: target, FileCount: len(list.files), TotalBytes: list.bytes,
		RequiredBytes: required, AvailableBytes: vol.Available, Skipped: list.skipped, anchor: anchor,
	}, nil
}

/**
 * existingAncestor 返回 path 上已经存在的最近一级目录。
 */
func existingAncestor(path string) (string, error) {
	for dir := path; ; dir = filepath.Dir(dir) {
		info, err := os.Stat(dir)
		switch {
		case err == nil && !info.IsDir(), errors.Is(err, syscall.ENOTDIR):
			return "", fmt.Errorf("%w: %s is not a directory", ErrInvalidTarget, dir)
		case err == nil:
			return dir, nil
		case errors.Is(err, fs.ErrPermission):
			return "", fmt.Errorf("%w: %w", ErrTargetNotWritable, err)
		case !errors.Is(err, fs.ErrNotExist):
			return "", fmt.Errorf("%w: %w", ErrInvalidTarget, err)
		case exists(dir):
			return "", fmt.Errorf("%w: %s is a broken symbolic link", ErrInvalidTarget, dir)
		case dir == filepath.Dir(dir):
			return "", fmt.Errorf("%w: %s", ErrInvalidTarget, path)
		}
	}
}

/**
 * checkRelation 拒绝与源相同或互为上下级的目标。
 * 比较的是文件系统中的同一目录而非路径字符串，符号链接与仅大小写不同的写法都能识别。
 */
func checkRelation(source, target, anchor string) error {
	inside, err := isWithin(anchor, source)
	if err != nil {
		return err
	}
	if inside {
		return fmt.Errorf("%w: target is the current data directory or inside it", ErrInvalidTarget)
	}
	if anchor != target {
		return nil
	}
	if inside, err = isWithin(source, target); err != nil {
		return err
	}
	if inside {
		return fmt.Errorf("%w: target contains the current data directory", ErrInvalidTarget)
	}
	return nil
}

/**
 * isWithin 判断 path 是否为 ancestor 本身或位于其中，两者都必须存在。
 */
func isWithin(path, ancestor string) (bool, error) {
	root, err := os.Stat(ancestor)
	if err != nil {
		return false, fmt.Errorf("migration: inspect %s: %w", ancestor, err)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false, fmt.Errorf("migration: resolve %s: %w", path, err)
	}
	for dir := resolved; ; dir = filepath.Dir(dir) {
		if info, err := os.Stat(dir); err == nil && os.SameFile(info, root) {
			return true, nil
		}
		if dir == filepath.Dir(dir) {
			return false, nil
		}
	}
}

/**
 * probeWritable 以实际写入确认权限，权限位与访问控制列表的组合无法靠查询可靠判断。
 */
func probeWritable(dir string) error {
	f, err := os.CreateTemp(dir, stagingPrefix+"probe-*")
	if err != nil {
		switch {
		case errors.Is(err, syscall.EROFS):
			return fmt.Errorf("%w: %s", ErrTargetReadOnly, dir)
		case errors.Is(err, fs.ErrPermission):
			return fmt.Errorf("%w: %s", ErrTargetNotWritable, dir)
		case errors.Is(err, syscall.ENOSPC):
			return fmt.Errorf("%w: %w", ErrInsufficientSpace, err)
		}
		return fmt.Errorf("migration: probe target: %w", err)
	}
	return errors.Join(f.Close(), os.Remove(f.Name()))
}

/**
 * sourceFile 为待复制的一个文件，rel 为相对数据目录的路径。
 */
type sourceFile struct {
	rel     string
	size    int64
	mode    fs.FileMode
	modTime time.Time
}

type sourceDir struct {
	rel  string
	mode fs.FileMode
}

/**
 * sourceList 为源目录中全部受管内容。数据库总在第一位。
 */
type sourceList struct {
	files   []sourceFile
	dirs    []sourceDir
	skipped []SkippedFile
	bytes   int64
}

/**
 * scan 列出受管文件。数据目录可能是用户自选的普通文件夹，其中的无关文件既不复制也不提及。
 */
func (s *Service) scan(ctx context.Context, base string) (*sourceList, error) {
	dbInfo, err := os.Lstat(filepath.Join(base, storage.DefaultDatabaseFileName))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSourceUnavailable, err)
	}
	if !dbInfo.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: database is not a regular file", ErrSourceUnavailable)
	}
	list := &sourceList{}
	list.addFile(storage.DefaultDatabaseFileName, dbInfo)
	for _, root := range s.roots {
		err := filepath.WalkDir(filepath.Join(base, root), func(path string, d fs.DirEntry, walkErr error) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			rel, err := filepath.Rel(base, path)
			if err != nil {
				return err
			}
			if walkErr != nil {
				if errors.Is(walkErr, fs.ErrNotExist) {
					return nil
				}
				list.skip(rel, SkipUnreadable)
				if d != nil && d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			info, err := d.Info()
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			switch {
			case err != nil:
				list.skip(rel, SkipUnreadable)
			case d.IsDir():
				list.dirs = append(list.dirs, sourceDir{rel: rel, mode: info.Mode().Perm()})
			case info.Mode()&fs.ModeSymlink != 0:
				list.skip(rel, SkipSymlink)
			case !info.Mode().IsRegular():
				list.skip(rel, SkipIrregular)
			case isTemporaryName(d.Name()):
				list.skip(rel, SkipTemporary)
			default:
				list.addFile(rel, info)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return list, nil
}

func (l *sourceList) addFile(rel string, info fs.FileInfo) {
	l.files = append(l.files, sourceFile{rel: rel, size: info.Size(), mode: info.Mode().Perm(), modTime: info.ModTime()})
	l.bytes += info.Size()
}

func (l *sourceList) skip(rel string, reason SkipReason) {
	l.skipped = append(l.skipped, SkippedFile{Path: rel, Reason: reason})
}

/**
 * checkConflicts 确认目标目录没有同名文件。受管目录已经存在时会并入，其中的无关文件保持原样。
 */
func (l *sourceList) checkConflicts(target string) error {
	for _, d := range l.dirs {
		if info, err := os.Lstat(filepath.Join(target, d.rel)); err == nil && !info.IsDir() {
			return fmt.Errorf("%w: %s", ErrTargetConflict, d.rel)
		}
	}
	for _, f := range l.files {
		if exists(filepath.Join(target, f.rel)) {
			return fmt.Errorf("%w: %s", ErrTargetConflict, f.rel)
		}
	}
	return nil
}

/**
 * isTemporaryName 识别各模块原子写入时使用的临时文件名，以及访达自动生成的文件。
 */
func isTemporaryName(name string) bool {
	return name == ".DS_Store" || strings.HasPrefix(name, ".tmp-") || strings.HasPrefix(name, ".scrub-") ||
		strings.HasPrefix(name, ".") && strings.HasSuffix(name, ".tmp")
}
