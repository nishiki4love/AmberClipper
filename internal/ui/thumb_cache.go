/**
 * @file internal/ui/thumb_cache.go
 * @description 图片卡片与空格速览的并发安全异步缩略图缓存层。
 * 使用 ui.DecodeBitmapScaled 在后台 goroutine 读取与缩放磁盘图片，并通过 PostUpdate 切回 UI 主线程更新，
 * 避免在主线程同步读盘造成滚动卡顿，同时在无图或读取失败时平稳回退至极简线框预览。
 */
package ui

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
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
 * evictPaths 移除指定路径的全部尺寸位图与失败标记。
 */
func (tc *thumbnailCache) evictPaths(paths []string) {
	tc.mu.Lock()
	defer tc.mu.Unlock()
	drop := func(key string) bool {
		return slices.ContainsFunc(paths, func(p string) bool {
			p = strings.TrimSpace(p)
			return p != "" && strings.HasPrefix(key, p+"#")
		})
	}
	tc.order = slices.DeleteFunc(tc.order, drop)
	maps.DeleteFunc(tc.entries, func(key string, _ *ui.Bitmap) bool { return drop(key) })
	maps.DeleteFunc(tc.failed, func(key string, _ bool) bool { return drop(key) })
}

/**
 * EvictThumbnails 清除指定磁盘路径的明文缩略图位图。条目移入私密分组后明文文件已删除，
 * 已解码的像素也不应继续留在内存里。
 */
func EvictThumbnails(paths ...string) {
	globalThumbCache.evictPaths(paths)
}

/**
 * ClearThumbnails 清空全部按路径缓存的位图与失败标记。资料库换到新目录后，旧路径的缓存不会再被命中，只会占用内存。
 */
func ClearThumbnails() {
	tc := globalThumbCache
	tc.mu.Lock()
	defer tc.mu.Unlock()
	clear(tc.entries)
	clear(tc.failed)
	tc.order = tc.order[:0]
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
	bmpSig := ui.NewSignal(cachedPathThumbnail(ui.Untrack(pathFn), maxSide))

	ui.Effect(func() {
		path := strings.TrimSpace(pathFn())
		canceled := new(atomic.Bool)
		ui.OnCleanup(func() {
			canceled.Store(true)
		})
		loadPathThumbnail(c, bmpSig, path, maxSide, canceled)
	})

	return bmpSig
}

/**
 * cachedPathThumbnail 同步查询已缓存位图，让重建的卡片首帧即可显示。
 */
func cachedPathThumbnail(path string, maxSide int) *ui.Bitmap {
	if path = strings.TrimSpace(path); path == "" {
		return nil
	}
	bmp, _, _ := globalThumbCache.get(thumbCacheKey(path, maxSide))
	return bmp
}

/**
 * postThumbnail 把位图写回信号，取消后丢弃。
 */
func postThumbnail(c *ui.Context, sig *ui.Signal[*ui.Bitmap], bmp *ui.Bitmap, canceled *atomic.Bool) {
	PostUpdate(c, func() {
		if !canceled.Load() && sig.Peek() != bmp {
			sig.Set(bmp)
		}
	})
}

/**
 * loadPathThumbnail 读取磁盘图片并解码，命中缓存时直接回写。须在 UI 线程的 Effect 内调用。
 */
func loadPathThumbnail(c *ui.Context, sig *ui.Signal[*ui.Bitmap], path string, maxSide int, canceled *atomic.Bool) {
	if path == "" {
		postThumbnail(c, sig, nil, canceled)
		return
	}
	key := thumbCacheKey(path, maxSide)
	if cached, hit, failed := globalThumbCache.get(key); hit || failed {
		postThumbnail(c, sig, cached, canceled)
		return
	}

	go func() {
		if canceled.Load() {
			return
		}
		data, err := os.ReadFile(path)
		if err != nil || len(data) == 0 {
			globalThumbCache.markFailed(key)
			postThumbnail(c, sig, nil, canceled)
			return
		}
		if canceled.Load() {
			return
		}
		bmp, err := ui.DecodeBitmapScaled(data, maxSide)
		if err != nil || bmp == nil {
			globalThumbCache.markFailed(key)
			postThumbnail(c, sig, nil, canceled)
			return
		}
		globalThumbCache.put(key, bmp)
		postThumbnail(c, sig, bmp, canceled)
	}()
}

/**
 * secureThumbKey 标识一张加密条目的解密位图。
 */
type secureThumbKey struct {
	itemID  int64
	role    string
	maxSide int
}

/**
 * secureThumbEntry 记录位图及其所属私密分组，锁定时据此清除。
 */
type secureThumbEntry struct {
	board int64
	bmp   *ui.Bitmap
}

/**
 * secureThumbCache 是加密条目专用的内存位图缓存，与按路径索引的普通缓存隔离。
 * 每个分组维护一个纪元号，锁定时递增：解码任务在启动时记下纪元，写回时纪元不符即丢弃，
 * 这样锁定之后才完成的解码既进不了缓存，也进不了界面信号。
 */
type secureThumbCache struct {
	mu      sync.Mutex
	epochs  map[int64]uint64
	entries map[secureThumbKey]secureThumbEntry
	order   []secureThumbKey
}

func newSecureThumbCache() *secureThumbCache {
	return &secureThumbCache{epochs: map[int64]uint64{}, entries: map[secureThumbKey]secureThumbEntry{}}
}

/**
 * begin 返回缓存位图与当前纪元，未命中时调用方应带着该纪元启动解码。
 */
func (sc *secureThumbCache) begin(board int64, key secureThumbKey) (*ui.Bitmap, uint64) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return sc.entries[key].bmp, sc.epochs[board]
}

/**
 * put 仅在纪元未变时写入位图，返回是否写入成功。
 */
func (sc *secureThumbCache) put(board int64, epoch uint64, key secureThumbKey, bmp *ui.Bitmap) bool {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if sc.epochs[board] != epoch {
		return false
	}
	if _, exists := sc.entries[key]; !exists {
		if len(sc.order) >= maxThumbnailCacheEntries {
			delete(sc.entries, sc.order[0])
			sc.order = sc.order[1:]
		}
		sc.order = append(sc.order, key)
	}
	sc.entries[key] = secureThumbEntry{board: board, bmp: bmp}
	return true
}

/**
 * current 判断纪元是否仍然有效。
 */
func (sc *secureThumbCache) current(board int64, epoch uint64) bool {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return sc.epochs[board] == epoch
}

/**
 * purge 清除指定分组的全部位图并使在途解码失效。
 */
func (sc *secureThumbCache) purge(board int64) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	sc.epochs[board]++
	for key, entry := range sc.entries {
		if entry.board == board {
			delete(sc.entries, key)
		}
	}
	sc.order = slices.DeleteFunc(sc.order, func(key secureThumbKey) bool {
		_, ok := sc.entries[key]
		return !ok
	})
}

/**
 * useItemThumbnail 为条目创建异步位图信号：普通条目按磁盘路径加载，加密条目经 OnLoadEncryptedMedia 取得解密字节。
 * @param state 主面板状态。
 * @param itemFn 响应式返回条目的函数。
 * @param role 加密媒体角色（thumb / original）。
 * @param maxSide 解码最长边。
 */
func useItemThumbnail(state *PanelState, itemFn func() domain.ClipItem, role string, maxSide int) *ui.Signal[*ui.Bitmap] {
	pathOf := func(item domain.ClipItem) string {
		if role == encryptedRoleOriginal {
			return resolvePreferredThumbPath(item.MediaOriginalPath, item.MediaThumbPath)
		}
		return resolvePreferredThumbPath(item.MediaThumbPath, item.MediaOriginalPath)
	}

	c := ui.Current()
	initial := ui.Untrack(itemFn)
	var initialBmp *ui.Bitmap
	if initial.IsEncrypted {
		initialBmp, _ = state.secureThumbs.begin(itemPinboardID(initial), secureThumbKey{initial.ID, role, maxSide})
	} else {
		initialBmp = cachedPathThumbnail(pathOf(initial), maxSide)
	}
	sig := ui.NewSignal(initialBmp)

	ui.Effect(func() {
		item := itemFn()
		// 锁定与解锁都要重新求值：前者撤下位图，后者重新加载。
		unlocked := state.UnlockedPinboards.Get()
		canceled := new(atomic.Bool)
		ui.OnCleanup(func() {
			canceled.Store(true)
		})

		if !item.IsEncrypted {
			loadPathThumbnail(c, sig, pathOf(item), maxSide, canceled)
			return
		}

		board := itemPinboardID(item)
		loader := state.Actions.OnLoadEncryptedMedia
		if loader == nil || itemLockedIn(item, unlocked) || (board > 0 && !unlocked[board]) {
			postThumbnail(c, sig, nil, canceled)
			return
		}
		key := secureThumbKey{item.ID, role, maxSide}
		cached, epoch := state.secureThumbs.begin(board, key)
		if cached != nil {
			postThumbnail(c, sig, cached, canceled)
			return
		}
		go func() {
			data, err := loadEncryptedMedia(loader, item, role)
			if err != nil {
				postThumbnail(c, sig, nil, canceled)
				return
			}
			if canceled.Load() {
				return
			}
			bmp, err := ui.DecodeBitmapScaled(data, maxSide)
			if err != nil || bmp == nil {
				postThumbnail(c, sig, nil, canceled)
				return
			}
			if !state.secureThumbs.put(board, epoch, key, bmp) {
				return
			}
			PostUpdate(c, func() {
				if !canceled.Load() && state.secureThumbs.current(board, epoch) {
					sig.Set(bmp)
				}
			})
		}()
	})

	return sig
}

/**
 * loadEncryptedMedia 加载指定角色的解密字节，该角色缺失时回退到另一角色。
 */
func loadEncryptedMedia(loader func(domain.ClipItem, string) ([]byte, error), item domain.ClipItem, role string) ([]byte, error) {
	data, err := loader(item, role)
	if err == nil && len(data) > 0 {
		return data, nil
	}
	fallback := encryptedRoleOriginal
	if role == encryptedRoleOriginal {
		fallback = encryptedRoleThumb
	}
	data, fallbackErr := loader(item, fallback)
	if fallbackErr == nil && len(data) > 0 {
		return data, nil
	}
	if err == nil {
		err = fallbackErr
	}
	if err == nil {
		err = errors.New("ui: encrypted media is empty")
	}
	return nil, err
}
