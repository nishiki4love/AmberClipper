package migration

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"github.com/nishiki4love/AmberClipper/internal/storage"
)

/** copyBufferSize 为流式读写的块大小，也决定取消的响应粒度。 */
const copyBufferSize = 1 << 20

/** hashedMediaName 匹配以内容哈希命名的原图，复制时计算的摘要可以顺带发现早已损坏的文件。 */
var hashedMediaName = regexp.MustCompile(`^([0-9a-f]{64})\.(png|jpg|gif)$`)

/**
 * readError 标记读取源文件时的错误，与写入目标的错误区分：前者可能只是个别文件损坏，后者必须中止。
 */
type readError struct{ err error }

func (e *readError) Error() string { return e.err.Error() }
func (e *readError) Unwrap() error { return e.err }

/**
 * copyAll 把清单中的全部文件复制到暂存目录并记录摘要。
 */
func (r *run) copyAll(ctx context.Context, list *sourceList, area *staging, res *Result) error {
	r.progress.start(PhaseCopy, list.bytes, len(list.files))
	for _, d := range list.dirs {
		if err := os.MkdirAll(area.path(d.rel), 0o700); err != nil {
			return fmt.Errorf("migration: create %s: %w", d.rel, err)
		}
		res.Dirs = append(res.Dirs, d.rel)
	}
	buf := make([]byte, copyBufferSize)
	for _, f := range list.files {
		r.progress.file(f.rel)
		if err := r.s.hook("copy-file", f.rel); err != nil {
			return err
		}
		rec, err := copyFile(ctx, filepath.Join(res.SourceDir, f.rel), area.path(f.rel), f, buf, r.progress.add)
		var readErr *readError
		if errors.As(err, &readErr) && ctx.Err() == nil {
			// 个别图片早已损坏不应让迁移永远无法完成；但整块磁盘断开时每个文件都会读取失败，必须中止。
			if err := checkSourceAlive(res.SourceDir, f.rel, readErr); err != nil {
				return err
			}
			res.Skipped = append(res.Skipped, SkippedFile{Path: f.rel, Reason: SkipUnreadable})
			r.progress.fileDone()
			continue
		}
		if err != nil {
			return fmt.Errorf("migration: copy %s: %w", f.rel, err)
		}
		if isDamagedMedia(rec) {
			res.DamagedMedia = append(res.DamagedMedia, f.rel)
		}
		res.Files = append(res.Files, rec)
		res.TotalBytes += rec.Size
		r.progress.fileDone()
	}
	for _, d := range list.dirs {
		// 所有者总要保留写权限，否则暂存目录无法移入正式位置，也无法撤回。
		if err := applyMode(area.path(d.rel), d.mode|0o700); err != nil {
			return err
		}
		if err := syncDir(area.path(d.rel)); err != nil {
			return fmt.Errorf("migration: sync %s: %w", d.rel, err)
		}
	}
	return syncDir(area.path(""))
}

/**
 * checkSourceAlive 在单个文件读取失败时确认源资料库本身仍可访问。
 */
func checkSourceAlive(base, rel string, cause error) error {
	if rel == storage.DefaultDatabaseFileName {
		return fmt.Errorf("%w: %w", ErrSourceUnavailable, cause)
	}
	f, err := os.Open(filepath.Join(base, storage.DefaultDatabaseFileName))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrSourceUnavailable, errors.Join(cause, err))
	}
	defer f.Close()
	if _, err := io.ReadFull(f, make([]byte, 16)); err != nil {
		return fmt.Errorf("%w: %w", ErrSourceUnavailable, errors.Join(cause, err))
	}
	return nil
}

/**
 * copyFile 流式复制单个文件，同时计算摘要。失败时删除写到一半的副本。
 */
func copyFile(ctx context.Context, src, dst string, f sourceFile, buf []byte, onBytes func(int64)) (rec FileRecord, err error) {
	in, err := os.Open(src)
	if err != nil {
		return rec, &readError{err}
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return rec, err
	}
	defer func() {
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			_ = os.Remove(dst)
		}
	}()

	digest := sha256.New()
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return rec, err
		}
		n, readErr := in.Read(buf)
		if n > 0 {
			if _, err := out.Write(buf[:n]); err != nil {
				return rec, err
			}
			digest.Write(buf[:n])
			total += int64(n)
			onBytes(int64(n))
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return rec, &readError{readErr}
		}
	}
	// 修改时间用于升级备份的先后排序，一并保留。
	if err := errors.Join(applyMode(dst, f.mode), os.Chtimes(dst, f.modTime, f.modTime)); err != nil {
		return rec, err
	}
	if err := flushFile(out); err != nil {
		return rec, err
	}
	sum := hex.EncodeToString(digest.Sum(nil))
	return FileRecord{Path: f.rel, Size: total, SHA256: sum, TargetSize: total, TargetSHA256: sum}, nil
}

/**
 * applyMode 设置权限位。exFAT 等格式没有权限概念，这类失败不影响数据。
 */
func applyMode(path string, mode fs.FileMode) error {
	err := os.Chmod(path, mode)
	if errors.Is(err, syscall.ENOTSUP) || errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.EPERM) {
		return nil
	}
	return err
}

/**
 * hashFile 重新读取文件并返回摘要与大小。
 */
func hashFile(ctx context.Context, path string, buf []byte, onBytes func(int64)) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	return hashReader(ctx, f, buf, onBytes)
}

func hashReader(ctx context.Context, in io.Reader, buf []byte, onBytes func(int64)) (string, int64, error) {
	digest := sha256.New()
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return "", total, err
		}
		n, err := in.Read(buf)
		digest.Write(buf[:n])
		total += int64(n)
		if onBytes != nil && n > 0 {
			onBytes(int64(n))
		}
		if errors.Is(err, io.EOF) {
			return hex.EncodeToString(digest.Sum(nil)), total, nil
		}
		if err != nil {
			return "", total, err
		}
	}
}

/**
 * isDamagedMedia 判断图片是否早已损坏。缩略图的文件名是原图的哈希，只能判断是否为空；密文图片解密时自有校验。
 */
func isDamagedMedia(rec FileRecord) bool {
	dir, name := filepath.Split(rec.Path)
	if !strings.HasPrefix(dir, "media"+string(os.PathSeparator)) {
		return false
	}
	if rec.Size == 0 {
		return true
	}
	m := hashedMediaName.FindStringSubmatch(name)
	return filepath.Base(filepath.Clean(dir)) == "originals" && m != nil && m[1] != rec.SHA256
}
