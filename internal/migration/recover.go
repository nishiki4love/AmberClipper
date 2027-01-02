package migration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/nishiki4love/AmberClipper/internal/storage"
)

/**
 * Recovery 为一次残留清理的结果。
 */
type Recovery struct {
	/** Completed 为已经提交、但收尾被中断的迁移，现已补完。其结果可以直接用于 RemoveOldData。 */
	Completed []*Result
	/**
	 * Superseded 为已经提交、收尾被中断，随后又迁往别处的迁移，现已补完。它们的目标目录现在也是保留的旧目录，
	 * 不应当作当前位置展示；剩余的旧数据见 Service.ListOldData。
	 */
	Superseded []*Result
	/** RolledBack 为没有提交、残留副本现已清除的目标目录。 */
	RolledBack []string
	/** Kept 为登记显示没有提交、但目标中的资料库已经被使用过的目录。其中内容全部保留，只清理了暂存文件。 */
	Kept []string
	/** Offline 为磁盘没有连接、留待下次处理的目标目录。其中可能仍有资料库的明文副本。 */
	Offline []string
}

/**
 * Recover 处理上次异常退出留下的内容：已经提交的补完收尾，没有提交的删除残留副本。
 * 应在启动并按 storage.ResolveDataDir 打开资料库之后于后台调用一次。可以重复调用。
 * 正在由其他应用实例执行的迁移不受影响。
 */
func (s *Service) Recover(ctx context.Context) (*Recovery, error) {
	if !s.mu.TryLock() {
		return nil, ErrMigrationRunning
	}
	defer s.mu.Unlock()
	out, err := s.recoverLocked(ctx)
	if err != nil {
		// 其他实例正在迁移时资料库处于冻结，此时访问数据库会一直等到迁移结束。
		return out, err
	}
	// 旧目录的清理登记在资料库里，与迁移残留无关。仍然离线属于预期情况，由 ListOldData 展示。
	if retryErr := s.store.RetryRetiredCleanup(ctx); retryErr != nil && !errors.Is(retryErr, storage.ErrRetiredOffline) {
		err = errors.Join(err, retryErr)
	}
	return out, err
}

func (s *Service) recoverLocked(ctx context.Context) (*Recovery, error) {
	out := &Recovery{}
	entries, err := os.ReadDir(s.bootstrapDir)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, fmt.Errorf("migration: list pending records: %w", err)
	}
	var errs []error
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !isPendingName(entry.Name()) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return out, err
		}
		if err := s.recoverOne(ctx, filepath.Join(s.bootstrapDir, entry.Name()), out); err != nil {
			errs = append(errs, err)
		}
	}
	return out, errors.Join(errs...)
}

func (s *Service) recoverOne(ctx context.Context, path string, out *Recovery) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("migration: open pending record: %w", err)
	}
	a := &staging{pendingPath: path, lock: f}
	defer a.close()
	if ok, err := tryLock(f); err != nil {
		return fmt.Errorf("migration: lock pending record: %w", err)
	} else if !ok {
		return ErrMigrationRunning
	}
	if err := json.NewDecoder(f).Decode(&a.rec); err != nil || !a.rec.valid() {
		// 登记完整落盘之后才会创建暂存目录，内容不完整说明目标中什么都没有。
		if err := os.Remove(path); err != nil {
			return fmt.Errorf("migration: remove incomplete pending record: %w", err)
		}
		return nil
	}

	current, err := storage.ResolveDataDir(s.bootstrapDir)
	if err != nil && !errors.Is(err, storage.ErrDataDirUnavailable) {
		// 无法判断是否已经提交时不能删除任何内容，那可能正是用户唯一的新库。
		return err
	}
	// 迁移标识记录在引导文件里。只看它当前指向哪里并不够：提交之后再迁往别处，当时的目标就是用户保留的旧目录。
	committed := current == a.rec.TargetDir
	if !committed {
		if committed, err = storage.MigrationCommitted(s.bootstrapDir, a.rec.Staging); err != nil {
			return err
		}
	}
	if !committed {
		switch err := a.rollback(); {
		case err == nil:
			out.RolledBack = append(out.RolledBack, a.rec.TargetDir)
			return nil
		case errors.Is(err, errTargetInUse):
			if err := a.discard(); err != nil {
				return err
			}
			out.Kept = append(out.Kept, a.rec.TargetDir)
			return nil
		default:
			return out.noteOffline(a, err)
		}
	}

	if s.store.BaseDir() != current {
		// 资料库没有按引导文件打开，此时补写审计会写错地方。
		return fmt.Errorf("%w: %s", ErrRestartRequired, a.rec.TargetDir)
	}
	m, err := a.readManifest()
	if err != nil {
		return err
	}
	if m == nil {
		return out.noteOffline(a, a.discard())
	}
	res := m.Result
	s.finish(ctx, a, &res)
	if current == a.rec.TargetDir {
		out.Completed = append(out.Completed, &res)
	} else {
		out.Superseded = append(out.Superseded, &res)
	}
	return nil
}

/**
 * noteOffline 把磁盘没有连接归为待处理，其余错误原样返回。
 */
func (r *Recovery) noteOffline(a *staging, err error) error {
	if errors.Is(err, errTargetOffline) {
		r.Offline = append(r.Offline, a.rec.TargetDir)
		return nil
	}
	return err
}

/**
 * valid 检查登记内容。暂存目录会被整体删除，名称必须是本模块生成的单级目录名。
 */
func (r pendingRecord) valid() bool {
	return filepath.IsAbs(r.SourceDir) && filepath.IsAbs(r.TargetDir) && filepath.IsAbs(r.Anchor) &&
		strings.HasPrefix(r.Staging, stagingPrefix) && r.Staging == filepath.Base(r.Staging)
}
