package vault

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/** encryptedMediaExt 为密文媒体文件的统一扩展名。 */
const encryptedMediaExt = ".enc"

/**
 * encryptMediaToFile 把明文媒体字节加密写入 dir 下随机命名的 .enc 文件并返回路径。
 * 随机文件名避免泄漏明文哈希，也让同一图片进入多个分组时各自拥有独立密文。
 * 本函数只新增文件，明文原件由调用方在数据库提交后再删除。
 */
func encryptMediaToFile(mediaKey, plain []byte, dir string, aad []byte) (string, error) {
	sealed, err := EncryptAEAD(mediaKey, plain, aad)
	if err != nil {
		return "", err
	}
	name, err := randomBytes(16)
	if err != nil {
		return "", err
	}
	target := filepath.Join(dir, hex.EncodeToString(name)+encryptedMediaExt)
	if err := writeFileDurably(target, sealed); err != nil {
		return "", fmt.Errorf("vault: write encrypted media: %w", err)
	}
	return target, nil
}

/**
 * mediaReservation 累计一次还原操作占用的明文媒体路径。
 * 每个路径在写盘或复用之前必须先登记：登记已经落盘，写出后崩溃会在下次启动时清理；
 * 登记期间历史清理不会删除同名的共享文件，避免提交后的条目指向已经消失的图片。
 */
type mediaReservation struct {
	ctx      context.Context
	repo     domain.VaultRepository
	paths    map[string]struct{}
	releases []func()
}

func newMediaReservation(ctx context.Context, repo domain.VaultRepository) *mediaReservation {
	return &mediaReservation{ctx: ctx, repo: repo, paths: make(map[string]struct{})}
}

/**
 * add 登记尚未登记过的路径。
 */
func (r *mediaReservation) add(paths ...string) error {
	fresh := make([]string, 0, len(paths))
	for _, p := range paths {
		if _, ok := r.paths[p]; !ok && p != "" {
			r.paths[p] = struct{}{}
			fresh = append(fresh, p)
		}
	}
	if len(fresh) == 0 {
		return nil
	}
	release, err := r.repo.ReserveMedia(r.ctx, fresh)
	if err != nil {
		return err
	}
	r.releases = append(r.releases, release)
	return nil
}

/**
 * finish 解除占用，并把登记过的路径与 released 一起交给仓储处理：已被条目引用的保留，其余删除。
 * 提交成功与失败都以数据库中的引用为准，因此两种情况使用同一入口。
 */
func (r *mediaReservation) finish(released []string) error {
	for _, release := range r.releases {
		release()
	}
	all := append([]string(nil), released...)
	for p := range r.paths {
		all = append(all, p)
	}
	return r.repo.SettleMedia(context.WithoutCancel(r.ctx), all)
}

/**
 * restoreMediaToFile 把解密后的媒体写回 dir/name 并返回最终路径。
 * 同名文件内容一致时直接复用（媒体按哈希去重，可能仍被其他明文条目引用），内容不同则改用随机名，绝不覆盖。
 */
func restoreMediaToFile(dir, name string, plain []byte, res *mediaReservation) (string, error) {
	target := filepath.Join(dir, name)
	if err := res.add(target); err != nil {
		return "", err
	}
	existing, err := os.ReadFile(target)
	switch {
	case err == nil && bytes.Equal(existing, plain):
		// 密文随后会被删除，复用的文件必须确认已经落盘。
		if err := syncFile(target); err != nil {
			return "", fmt.Errorf("vault: sync restored media: %w", err)
		}
		return target, nil
	case err == nil:
		suffix, randErr := randomBytes(8)
		if randErr != nil {
			return "", randErr
		}
		target = filepath.Join(dir, hex.EncodeToString(suffix)+"-"+name)
		if err := res.add(target); err != nil {
			return "", err
		}
	case !errors.Is(err, os.ErrNotExist):
		return "", fmt.Errorf("vault: inspect restore target: %w", err)
	}
	if err := writeFileDurably(target, plain); err != nil {
		return "", fmt.Errorf("vault: write restored media: %w", err)
	}
	return target, nil
}

func syncFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

/**
 * writeFileDurably 经临时文件写入、同步并原子重命名，最后同步目录项。
 * 明文原件会在此之后被删除，密文必须先真正落盘，断电才不会两份都丢。
 */
func writeFileDurably(target string, data []byte) error {
	dir := filepath.Dir(target)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	fail := func(err error) error {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return fail(err)
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		return fail(err)
	}
	if err := os.Rename(tmpPath, target); err != nil {
		return fail(err)
	}
	dirHandle, err := os.Open(dir)
	if err != nil {
		_ = os.Remove(target)
		return err
	}
	defer dirHandle.Close()
	if err := dirHandle.Sync(); err != nil {
		_ = os.Remove(target)
		return err
	}
	return nil
}

/**
 * removeFiles 删除本次新写出、尚未入库的密文文件并返回首个非「不存在」错误。
 * 已经入库过的文件一律交给仓储的 SettleMedia，由它确认引用与落盘顺序。
 */
func removeFiles(paths []string) error {
	var firstErr error
	for _, p := range paths {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

/**
 * sanitizedMediaName 从载荷中取出原文件名，仅保留末级名称，空值或非法值返回空串。
 */
func sanitizedMediaName(name string) string {
	base := filepath.Base(strings.TrimSpace(name))
	if base == "." || base == ".." || base == string(filepath.Separator) {
		return ""
	}
	return base
}

/**
 * fallbackMediaName 为缺少原文件名的旧载荷重新生成与媒体目录约定一致的 <sha256>.<ext> 名称。
 */
func fallbackMediaName(plain []byte) string {
	sum := sha256.Sum256(plain)
	ext := ".png"
	switch http.DetectContentType(plain) {
	case "image/jpeg":
		ext = ".jpg"
	case "image/gif":
		ext = ".gif"
	}
	return hex.EncodeToString(sum[:]) + ext
}
