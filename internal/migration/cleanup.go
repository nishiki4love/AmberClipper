package migration

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/storage"
)

/**
 * Removal 为清理旧目录的结果。
 */
type Removal struct {
	RemovedFiles int
	RemovedBytes int64
	/** Kept 为没有删除的文件及原因。 */
	Kept []SkippedFile
}

var (
	/** ErrOldDataOffline 表示旧目录当前无法访问，通常是外置磁盘没有连接。重新连接后可以继续移除。 */
	ErrOldDataOffline = errors.New("migration: previous directory is offline")
	/**
	 * ErrOldDataIndependent 表示旧目录在迁移之后又作为资料库使用过，其中可能有新资料库没有的内容。
	 * 应用不会删除它，应提示用户自行确认并处理。
	 */
	ErrOldDataIndependent = errors.New("migration: previous directory has been used as a separate library")
	/** ErrOldDataUnknown 表示该目录不在保留的旧目录之列，可能已经移除完毕。 */
	ErrOldDataUnknown = errors.New("migration: directory is not a retained previous directory")
)

/** OldData 为一个保留中的旧目录，字段说明见 storage.RetiredLibrary。 */
type OldData = storage.RetiredLibrary

/**
 * ListOldData 列出全部保留的旧目录，重启之后仍然可用，供设置页展示、提示与继续移除。
 * 默认位置还留有旧资料库时无法迁回，从这里移除之后即可恢复。需要读取旧数据库，应在后台调用。
 */
func (s *Service) ListOldData(ctx context.Context) ([]OldData, error) {
	return s.store.RetiredLibraries(ctx)
}

/**
 * RemoveOldDir 永久删除旧目录中的资料，只供用户二次确认之后调用。依据为资料库内持久保存的清单，
 * 因此不需要迁移时的 Result，可以在重启之后开始或继续。处理范围与保留规则同 RemoveOldData。
 * @returns 离线、被当作资料库使用过或没有登记时，分别为 ErrOldDataOffline、ErrOldDataIndependent 与 ErrOldDataUnknown。
 */
func (s *Service) RemoveOldDir(ctx context.Context, dir string) (*Removal, error) {
	if !filepath.IsAbs(dir) {
		return nil, fmt.Errorf("%w: previous directory is required", domain.ErrInvalidArgument)
	}
	return s.removeOld(ctx, filepath.Clean(dir), nil)
}

/**
 * RemoveOldData 与 RemoveOldDir 相同，另外报告 res 列出但没有删除的文件。
 * 仅处理迁移清单列出、且内容自迁移以来没有变化的文件；用户自己的文件、引导文件与旧目录本身都会保留。
 * 中途取消或失败后可以再次调用。全部移除之后重复调用返回空结果。
 * @returns 旧目录正在使用，或新资料库当前不可用时拒绝执行。
 */
func (s *Service) RemoveOldData(ctx context.Context, res *Result) (*Removal, error) {
	if res == nil || !filepath.IsAbs(res.SourceDir) {
		return nil, fmt.Errorf("%w: migration result is required", domain.ErrInvalidArgument)
	}
	out, err := s.removeOld(ctx, filepath.Clean(res.SourceDir), res)
	if errors.Is(err, ErrOldDataUnknown) {
		return &Removal{}, nil
	}
	return out, err
}

func (s *Service) removeOld(ctx context.Context, dir string, res *Result) (*Removal, error) {
	if !s.mu.TryLock() {
		return nil, ErrMigrationRunning
	}
	defer s.mu.Unlock()
	if err := s.checkRetired(ctx, dir); err != nil {
		return nil, err
	}
	removal, err := s.store.BeginRetiredRemoval(ctx, dir)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return nil, fmt.Errorf("%w: %s", ErrOldDataUnknown, dir)
	case errors.Is(err, storage.ErrRetiredOffline):
		return nil, fmt.Errorf("%w: %s", ErrOldDataOffline, dir)
	case errors.Is(err, storage.ErrRetiredIndependent):
		return nil, fmt.Errorf("%w: %s", ErrOldDataIndependent, dir)
	case err != nil:
		return nil, fmt.Errorf("migration: prepare removal: %w", err)
	}

	// 以目录句柄为界访问，旧目录中的符号链接无法把删除引向别处。
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("migration: open previous directory: %w", err)
	}
	defer root.Close()
	files, dirs, err := s.listOld(ctx, root, removal, res)
	if err != nil {
		return nil, err
	}

	out := &Removal{}
	buf := make([]byte, copyBufferSize)
	var errs []error
	failed := false
	// 数据库在首位，最先删除：中途停止时旧目录不会再被当作一份完整的资料库。
	for _, path := range files {
		if err := s.hook("remove-file", path); err != nil {
			return out, err
		}
		reason, size, err := s.removeListed(ctx, root, removal, path, buf)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return out, ctxErr
		}
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			failed = true
			errs = append(errs, fmt.Errorf("migration: remove %s: %w", path, err))
			out.Kept = append(out.Kept, SkippedFile{Path: path, Reason: SkipFailed})
		case reason != "":
			out.Kept = append(out.Kept, SkippedFile{Path: path, Reason: reason})
		default:
			out.RemovedFiles++
			out.RemovedBytes += size
		}
	}
	for _, dir := range slices.Backward(dirs) {
		// 只有空目录才能删除成功，仍有内容的目录自然保留。
		_ = root.Remove(dir)
	}
	if !failed {
		// 被用户改动过的文件归用户所有，不再跟踪；删除失败的则保留登记，之后可以继续。
		errs = append(errs, removal.Finish(ctx))
	}
	return out, errors.Join(errs...)
}

/**
 * listOld 返回需要处理的文件与受管子目录，数据库总在首位。
 * 以磁盘上的实际内容为准逐一对照持久清单；res 中已经不在清单里的文件一并返回，由调用方报告保留原因。
 */
func (s *Service) listOld(ctx context.Context, root *os.Root, removal *storage.RetiredRemoval, res *Result) (files, dirs []string, err error) {
	files = append(files, storage.DefaultDatabaseFileName)
	seen := map[string]struct{}{storage.DefaultDatabaseFileName: {}, storage.BootstrapFileName: {}}
	if res != nil {
		for _, f := range res.Files {
			if _, dup := seen[f.Path]; !dup {
				seen[f.Path] = struct{}{}
				files = append(files, f.Path)
			}
		}
	}
	for _, name := range s.roots {
		// fs.FS 的路径一律使用正斜杠，且不会跟随符号链接进入子目录。
		err := fs.WalkDir(root.FS(), name, func(path string, d fs.DirEntry, walkErr error) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if walkErr != nil {
				// 读不了的子目录稍后会因不为空而保留，不影响其余文件。
				return nil
			}
			local := filepath.FromSlash(path)
			listed, _, err := removal.Inspect(ctx, local, "")
			if err != nil || !listed {
				return err
			}
			if d.IsDir() {
				dirs = append(dirs, local)
			} else if _, dup := seen[local]; !dup {
				seen[local] = struct{}{}
				files = append(files, local)
			}
			return nil
		})
		if err != nil {
			return nil, nil, fmt.Errorf("migration: list previous directory: %w", err)
		}
	}
	return files, dirs, nil
}

/**
 * removeListed 核对并删除单个文件，返回保留原因或已删除的大小。
 */
func (s *Service) removeListed(ctx context.Context, root *os.Root, removal *storage.RetiredRemoval, path string, buf []byte) (SkipReason, int64, error) {
	info, err := root.Lstat(path)
	if err != nil {
		return "", 0, err
	}
	if !info.Mode().IsRegular() {
		return SkipIrregular, 0, nil
	}
	f, err := root.Open(path)
	if err != nil {
		return "", 0, err
	}
	sum, size, err := hashReader(ctx, f, buf, nil)
	if err := errors.Join(err, f.Close()); err != nil {
		return "", 0, err
	}
	// 迁移之后残留清理可能改写过旧库与旧备份，清单已随之更新，这不算用户的改动。
	if _, same, err := removal.Inspect(ctx, path, sum); err != nil {
		return "", 0, err
	} else if !same {
		return SkipModified, 0, nil
	}
	if path == storage.DefaultDatabaseFileName {
		// 日志非空说明有其他程序正在使用或写过这份旧库。
		if wal, err := root.Lstat(path + "-wal"); err == nil && wal.Size() > 0 {
			return SkipModified, 0, nil
		}
		for _, suffix := range []string{"-wal", "-shm"} {
			if err := root.Remove(path + suffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return "", 0, err
			}
		}
	}
	return "", size, root.Remove(path)
}

/**
 * checkRetired 确认 dir 已经不再使用，并且新资料库完好可读。
 */
func (s *Service) checkRetired(ctx context.Context, dir string) error {
	current := s.store.BaseDir()
	configured, err := storage.ResolveDataDir(s.bootstrapDir)
	if err != nil {
		return fmt.Errorf("migration: new library is unavailable: %w", err)
	}
	if configured != current {
		return fmt.Errorf("%w: library is not open from the configured directory", ErrRestartRequired)
	}
	old, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("migration: inspect previous directory: %w", err)
	}
	now, err := os.Stat(current)
	if err != nil {
		return fmt.Errorf("migration: inspect current directory: %w", err)
	}
	if os.SameFile(old, now) {
		return fmt.Errorf("%w: directory is still in use", ErrInvalidTarget)
	}
	if err := s.store.DB().PingContext(ctx); err != nil {
		return fmt.Errorf("migration: new library is unavailable: %w", err)
	}
	return nil
}
