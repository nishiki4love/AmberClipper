/**
 * @file internal/ui/thumb_cache.go
 * @description 图片卡片与空格速览的并发安全异步缩略图缓存层。
 * 使用 ui.DecodeBitmapScaled 在后台 goroutine 读取与缩放磁盘图片，并通过 PostUpdate 切回 UI 主线程更新，
 * 避免在主线程同步读盘造成滚动卡顿，同时在无图或读取失败时平稳回退至极简线框预览。
 */
package ui

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo/ui"
)

const (
	/** maxThumbnailCacheEntries 限制内存缩略图缓存最大条数，控制后台驻留内存占用。 */
	maxThumbnailCacheEntries = 64
	/** cardThumbnailMaxSide 卡片内缩略图解码最长边（2x Retina 下保持锐利且节省显存）。 */
	cardThumbnailMaxSide = 480
	/** quickLookImageMaxSide 空格速览高清图像解码最长边。 */
	quickLookImageMaxSide = 1280
)

/**
 * thumbnailCache 维护按 "路径#最长边" 索引的解码位图内存缓存。
 */
type thumbnailCache struct {
	mu      sync.Mutex
	entries map[string]*ui.Bitmap
	order   []string
	failed  map[string]bool
}

var globalThumbCache = &thumbnailCache{
	entries: make(map[string]*ui.Bitmap, maxThumbnailCacheEntries),
	order:   make([]string, 0, maxThumbnailCacheEntries),
	failed:  make(map[string]bool, 32),
}

/**
 * cacheKey 组合图片路径与目标缩放边长生成唯一缓存键。
 * @param path 图片本地绝对路径。
 * @param maxSide 目标解码最长边像素。
 * @returns 规范化缓存键。
 */
func thumbCacheKey(path string, maxSide int) string {
	return fmt.Sprintf("%s#%d", strings.TrimSpace(path), maxSide)
}

/**
 * get 从内存缓存查询已解码位图与是否已标记读取失败。
 * @param key 缓存键。
 * @returns 位图指针、是否命中位图、是否已判定失败。
 */
func (tc *thumbnailCache) get(key string) (*ui.Bitmap, bool, bool) {
	tc.mu.Lock()
	defer tc.mu.Unlock()
	if bmp, ok := tc.entries[key]; ok {
		return bmp, true, false
	}
	if tc.failed[key] {
		return nil, false, true
	}
	return nil, false, false
}

/**
 * put 将新解码的位图写入缓存并在超限时按 FIFO 驱逐最旧条目。
 * @param key 缓存键。
 * @param bmp 已解码位图指针。
 */
func (tc *thumbnailCache) put(key string, bmp *ui.Bitmap) {
	if bmp == nil {
		return
	}
	tc.mu.Lock()
	defer tc.mu.Unlock()
	delete(tc.failed, key)
	if _, exists := tc.entries[key]; !exists {
		if len(tc.order) >= maxThumbnailCacheEntries {
			oldest := tc.order[0]
			tc.order = tc.order[1:]
			delete(tc.entries, oldest)
		}
		tc.order = append(tc.order, key)
	}
	tc.entries[key] = bmp
}

/**
 * markFailed 记录读取或解码失败的路径键，避免重复触发无效磁盘 I/O。
 * @param key 缓存键。
 */
func (tc *thumbnailCache) markFailed(key string) {
	tc.mu.Lock()
	defer tc.mu.Unlock()
	if len(tc.failed) >= maxThumbnailCacheEntries*2 {
		clear(tc.failed)
	}
	tc.failed[key] = true
}

/**
 * resolvePreferredThumbPath 根据卡片字段优先选取缩略图路径，缺失时回退原图路径。
 * @param thumbPath 缩略图路径。
 * @param originalPath 原图路径。
 * @returns 优先尝试加载的本地文件路径。
 */
func resolvePreferredThumbPath(thumbPath, originalPath string) string {
	if p := strings.TrimSpace(thumbPath); p != "" {
		return p
	}
	return strings.TrimSpace(originalPath)
}

/**
 * useAsyncThumbnail 为组件创建响应式的异步位图信号，并在路径变化时自动于后台解码缩放。
 * 严格遵循 MyGo 线程与信号规范：不在绑定求值中同步写入信号，后台结果统一经 PostUpdate 回到 UI 线程；
 * 组件销毁或路径切换时通过原子取消标记丢弃过时结果。
 * @param pathFn 响应式返回待加载本地图片路径的函数。
 * @param maxSide 解码缩放最长边像素值。
 * @returns 响应式 *ui.Signal[*ui.Bitmap]，加载中或无图时值为 nil。
 */
func useAsyncThumbnail(pathFn func() string, maxSide int) *ui.Signal[*ui.Bitmap] {
	c := ui.Current()
	initialPath := ui.Untrack(func() string {
		return strings.TrimSpace(pathFn())
	})
	var initialBmp *ui.Bitmap
	if initialPath != "" {
		if bmp, hit, _ := globalThumbCache.get(thumbCacheKey(initialPath, maxSide)); hit {
			initialBmp = bmp
		}
	}
	bmpSig := ui.NewSignal[*ui.Bitmap](initialBmp)

	ui.Effect(func() {
		path := strings.TrimSpace(pathFn())
		var canceled atomic.Bool
		ui.OnCleanup(func() {
			canceled.Store(true)
		})

		if path == "" {
			if bmpSig.Peek() != nil {
				PostUpdate(c, func() {
					if !canceled.Load() {
						bmpSig.Set(nil)
					}
				})
			}
			return
		}

		key := thumbCacheKey(path, maxSide)
		if cached, hit, failed := globalThumbCache.get(key); hit {
			if bmpSig.Peek() != cached {
				PostUpdate(c, func() {
					if !canceled.Load() {
						bmpSig.Set(cached)
					}
				})
			}
			return
		} else if failed {
			if bmpSig.Peek() != nil {
				PostUpdate(c, func() {
					if !canceled.Load() {
						bmpSig.Set(nil)
					}
				})
			}
			return
		}

		go func(targetPath, cacheKey string) {
			if canceled.Load() {
				return
			}
			data, err := os.ReadFile(targetPath)
			if err != nil || len(data) == 0 {
				globalThumbCache.markFailed(cacheKey)
				return
			}
			if canceled.Load() {
				return
			}
			bmp, err := ui.DecodeBitmapScaled(data, maxSide)
			if err != nil || bmp == nil {
				globalThumbCache.markFailed(cacheKey)
				return
			}
			globalThumbCache.put(cacheKey, bmp)
			if canceled.Load() {
				return
			}
			PostUpdate(c, func() {
				if !canceled.Load() {
					bmpSig.Set(bmp)
				}
			})
		}(path, key)
	})

	return bmpSig
}
