package storage

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"golang.org/x/image/draw"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

const (
	/** DefaultThumbnailMaxEdge 表示高质量等比缩略图的长边最大像素尺寸。 */
	DefaultThumbnailMaxEdge = 480
)

/**
 * SavedMedia 描述图片落盘与缩略图生成后的路径、校验哈希与图像尺寸元数据。
 */
type SavedMedia struct {
	OriginalPath string
	ThumbPath    string
	ContentHash  string
	Width        int
	Height       int
	ByteSize     int64
	Format       string
}

/**
 * mediaDirs 为同一资料库根目录派生的一组目录，整体替换以保证读取方不会看到新旧混合的路径。
 */
type mediaDirs struct {
	base       string
	originals  string
	thumbnails string
	ocrModels  string
}

func newMediaDirs(absBase string) *mediaDirs {
	return &mediaDirs{
		base:       absBase,
		originals:  filepath.Join(absBase, "media", "originals"),
		thumbnails: filepath.Join(absBase, "media", "thumbnails"),
		ocrModels:  filepath.Join(absBase, "models", "ocr"),
	}
}

func (d *mediaDirs) ensure() error {
	for _, dir := range []string{d.originals, d.thumbnails, d.ocrModels} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("storage: create directory %s: %w", dir, err)
		}
	}
	return nil
}

/**
 * MediaStore 管理本地媒体目录（原图、缩略图）与离线 OCR 模型目录，提供按 SHA-256 去重的图片落盘与安全清理能力。
 * 目录可以在运行中整体切换，见 FrozenStore.SwitchTo。
 */
type MediaStore struct {
	dirs         atomic.Pointer[mediaDirs]
	thumbMaxEdge int
	gate         *storageGate

	retiredMu sync.Mutex
	/** retired 为本次运行中已经切走的根目录，见 adopt。 */
	retired []string

	/** lease 与 unlease 由 residueJanitor 提供，见 residueJanitor.lease；单独使用媒体目录时为空。 */
	lease   func(paths ...string)
	unlease func(paths ...string)
}

/**
 * NewMediaStore 在 baseDir 下自动创建 media/originals、media/thumbnails 与 models/ocr 目录并返回管理器实例。
 */
func NewMediaStore(baseDir string) (*MediaStore, error) {
	trimmed := strings.TrimSpace(baseDir)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: media base directory is empty", domain.ErrInvalidArgument)
	}
	absBase, err := filepath.Abs(trimmed)
	if err != nil {
		return nil, fmt.Errorf("storage: resolve media base dir: %w", err)
	}

	ms := &MediaStore{
		thumbMaxEdge: DefaultThumbnailMaxEdge,
		gate:         &storageGate{},
		lease:        func(...string) {},
		unlease:      func(...string) {},
	}
	ms.dirs.Store(newMediaDirs(absBase))
	if err := ms.EnsureDirs(); err != nil {
		return nil, err
	}
	return ms, nil
}

/**
 * switchDirs 切换到新的根目录。调用方必须持有冻结闸门。
 */
func (m *MediaStore) switchDirs(next *mediaDirs) {
	m.retiredMu.Lock()
	defer m.retiredMu.Unlock()
	old := m.dirs.Swap(next)
	m.retired = slices.DeleteFunc(append(m.retired, old.base), func(dir string) bool { return dir == next.base })
}

/**
 * adopt 把指向已切走目录的媒体路径换成新目录中的对应路径，必要时把文件复制过去。
 * 截图落盘之后、写入数据库之前可能恰好发生目录切换，界面上的条目快照也可能仍是旧路径，
 * 不做转换就会让新库引用旧目录，用户清理旧目录后图片随之丢失。
 * 复制失败时保留旧路径，此时旧文件仍然可读。
 */
func (m *MediaStore) adopt(paths ...*string) {
	if m == nil {
		return
	}
	m.retiredMu.Lock()
	retired := slices.Clone(m.retired)
	m.retiredMu.Unlock()
	if len(retired) == 0 {
		return
	}
	base := m.BaseDir()
	for _, p := range paths {
		if *p == "" || isPathInside(base, *p) {
			continue
		}
		for _, dir := range retired {
			if !isPathInside(dir, *p) {
				continue
			}
			rel, err := filepath.Rel(dir, *p)
			if err != nil {
				continue
			}
			target := filepath.Join(base, rel)
			if !fileExistsNonEmpty(target) {
				data, err := os.ReadFile(*p)
				if err != nil || writeFileDurably(target, data) != nil {
					continue
				}
			}
			*p = target
			break
		}
	}
}

/**
 * EnsureDirs 幂等确保原图、缩略图与离线 OCR 模型目录均已存在。
 */
func (m *MediaStore) EnsureDirs() error {
	return m.dirs.Load().ensure()
}

/**
 * BaseDir 返回媒体存储所在的资料库根目录。
 */
func (m *MediaStore) BaseDir() string {
	return m.dirs.Load().base
}

/**
 * OriginalsDir 返回原图存放目录（media/originals）。
 */
func (m *MediaStore) OriginalsDir() string {
	return m.dirs.Load().originals
}

/**
 * ThumbnailsDir 返回缩略图存放目录（media/thumbnails）。
 */
func (m *MediaStore) ThumbnailsDir() string {
	return m.dirs.Load().thumbnails
}

/**
 * OCRModelsDir 返回离线增强 OCR 模型存放目录（models/ocr）。
 */
func (m *MediaStore) OCRModelsDir() string {
	return m.dirs.Load().ocrModels
}

/**
 * SaveImage 将 PNG/JPEG 等图像字节按 SHA-256 哈希去重写入原图目录，并同步生成高质量等比 PNG 缩略图。
 * 返回的文件在写入数据库之前处于占用状态：命中去重时它可能属于另一条即将被清理的历史，
 * 没有占用的话，新条目写入时文件已经被删掉。占用随条目入库或 DiscardMedia 结束，遗漏时到期自动失效。
 * 资料库冻结期间本方法会等待解冻。
 */
func (m *MediaStore) SaveImage(data []byte) (_ SavedMedia, err error) {
	if len(data) == 0 {
		return SavedMedia{}, fmt.Errorf("%w: empty image data", domain.ErrInvalidArgument)
	}

	img, format, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return SavedMedia{}, fmt.Errorf("%w: decode image: %v", domain.ErrInvalidArgument, err)
	}
	bounds := img.Bounds()
	width := bounds.Dx()
	height := bounds.Dy()
	if width <= 0 || height <= 0 {
		return SavedMedia{}, fmt.Errorf("%w: invalid image dimensions %dx%d", domain.ErrInvalidArgument, width, height)
	}

	defer m.gate.enter()()
	dirs := m.dirs.Load()
	// 根目录只在打开资料库时创建。它中途消失说明磁盘断开或目录被移走，此时重建只会得到一个空壳，
	// 图片也落在了资料库之外。
	if _, err := os.Stat(dirs.base); err != nil {
		return SavedMedia{}, fmt.Errorf("%w: %w", ErrDataDirUnavailable, err)
	}
	if err := dirs.ensure(); err != nil {
		return SavedMedia{}, err
	}

	sum := sha256.Sum256(data)
	hashHex := hex.EncodeToString(sum[:])

	ext := extensionForImageFormat(format)
	originalPath := filepath.Join(dirs.originals, hashHex+ext)
	thumbPath := filepath.Join(dirs.thumbnails, hashHex+".png")

	// 必须先占用再检查文件是否存在，否则检查之后文件仍可能被删除。
	m.lease(originalPath, thumbPath)
	defer func() {
		if err != nil {
			m.unlease(originalPath, thumbPath)
		}
	}()

	if !fileExistsWithSize(originalPath, int64(len(data))) {
		if err := writeFileAtomically(originalPath, data); err != nil {
			return SavedMedia{}, fmt.Errorf("storage: write original image: %w", err)
		}
	}

	if !fileExistsNonEmpty(thumbPath) {
		thumbBytes, err := encodeThumbnailPNG(img, m.thumbMaxEdge)
		if err != nil {
			return SavedMedia{}, fmt.Errorf("storage: encode thumbnail: %w", err)
		}
		if err := writeFileAtomically(thumbPath, thumbBytes); err != nil {
			return SavedMedia{}, fmt.Errorf("storage: write thumbnail image: %w", err)
		}
	}

	return SavedMedia{
		OriginalPath: originalPath,
		ThumbPath:    thumbPath,
		ContentHash:  hashHex,
		Width:        width,
		Height:       height,
		ByteSize:     int64(len(data)),
		Format:       strings.ToLower(format),
	}, nil
}

/**
 * SaveImageFromFile 读取本地图像文件并按哈希去重落盘到媒体目录。
 */
func (m *MediaStore) SaveImageFromFile(srcPath string) (SavedMedia, error) {
	trimmed := strings.TrimSpace(srcPath)
	if trimmed == "" {
		return SavedMedia{}, fmt.Errorf("%w: empty image path", domain.ErrInvalidArgument)
	}
	data, err := os.ReadFile(trimmed)
	if err != nil {
		return SavedMedia{}, fmt.Errorf("storage: read image file: %w", err)
	}
	return m.SaveImage(data)
}

/**
 * DeleteFiles 安全删除位于本地媒体目录内的指定磁盘文件，返回实际执行清理的文件路径列表。
 * 对非本资料库目录内的路径予以跳过，防止路径穿越误删外部用户文件。
 */
func (m *MediaStore) DeleteFiles(paths []string) ([]string, error) {
	if m != nil {
		defer m.gate.enter()()
	}
	return m.deleteFiles(paths)
}

/**
 * deleteFiles 为 DeleteFiles 的内部实现，调用方已经持有闸门。
 */
func (m *MediaStore) deleteFiles(paths []string) ([]string, error) {
	if len(paths) == 0 {
		return []string{}, nil
	}

	removed := make([]string, 0, len(paths))
	seen := make(map[string]struct{}, len(paths))
	var firstErr error

	for _, raw := range paths {
		cleaned := strings.TrimSpace(raw)
		if cleaned == "" {
			continue
		}
		absPath, err := filepath.Abs(cleaned)
		if err != nil {
			continue
		}
		if _, dup := seen[absPath]; dup {
			continue
		}
		seen[absPath] = struct{}{}

		if m != nil && !m.isManagedMediaPath(absPath) {
			continue
		}

		if err := os.Remove(absPath); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if firstErr == nil {
				firstErr = fmt.Errorf("storage: remove media file %s: %w", absPath, err)
			}
			continue
		}
		removed = append(removed, absPath)
	}

	return removed, firstErr
}

/**
 * isManagedMediaPath 校验目标绝对路径是否位于当前资料库的 media 子目录范围内。
 */
func (m *MediaStore) isManagedMediaPath(absPath string) bool {
	mediaRoot := filepath.Join(m.BaseDir(), "media")
	return isPathInside(mediaRoot, absPath)
}

/**
 * encodeThumbnailPNG 使用 CatmullRom 高质量重采样算法将原图等比缩放至 maxEdge 内并编码为 PNG。
 */
func encodeThumbnailPNG(src image.Image, maxEdge int) ([]byte, error) {
	if maxEdge <= 0 {
		maxEdge = DefaultThumbnailMaxEdge
	}
	bounds := src.Bounds()
	srcW := bounds.Dx()
	srcH := bounds.Dy()

	dstW, dstH := fitThumbnailDimensions(srcW, srcH, maxEdge)
	var outImg image.Image
	if dstW == srcW && dstH == srcH {
		outImg = src
	} else {
		dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
		draw.CatmullRom.Scale(dst, dst.Bounds(), src, bounds, draw.Over, nil)
		outImg = dst
	}

	var buf bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := encoder.Encode(&buf, outImg); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

/**
 * fitThumbnailDimensions 按最大边约束等比计算缩略图目标宽高，不放大小于阈值的原图。
 */
func fitThumbnailDimensions(srcW, srcH, maxEdge int) (int, int) {
	if srcW <= maxEdge && srcH <= maxEdge {
		return srcW, srcH
	}
	scale := float64(maxEdge) / float64(max(srcW, srcH))
	dstW := max(1, int(math.Round(float64(srcW)*scale)))
	dstH := max(1, int(math.Round(float64(srcH)*scale)))
	return dstW, dstH
}

/**
 * extensionForImageFormat 根据解码得到的标准图像格式返回文件扩展名。
 */
func extensionForImageFormat(format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "jpeg", "jpg":
		return ".jpg"
	case "gif":
		return ".gif"
	default:
		return ".png"
	}
}

/**
 * writeFileAtomically 先写入同目录临时文件再原子重命名，避免异常退出产生损坏媒体文件。
 */
func writeFileAtomically(targetPath string, data []byte) error {
	dir := filepath.Dir(targetPath)
	tmpFile, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()

	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

/**
 * fileExistsWithSize 检查文件是否存在且字节大小与预期一致。
 */
func fileExistsWithSize(path string, expectedSize int64) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	return info.Size() == expectedSize
}

/**
 * fileExistsNonEmpty 检查文件是否存在且非空。
 */
func fileExistsNonEmpty(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	return info.Size() > 0
}
