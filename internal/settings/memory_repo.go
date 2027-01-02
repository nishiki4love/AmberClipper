package settings

import (
	"context"
	"sync"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/**
 * MemoryRepository 是供单元测试与无持久化场景使用的线程安全内存 SettingsRepository 实现。
 */
type MemoryRepository struct {
	mu        sync.RWMutex
	hasData   bool
	data      domain.AppSettings
	saveCount int
	loadErr   error
	saveErr   error
}

/**
 * NewMemoryRepository 创建内存设置仓储；当 initial 为 nil 时，首次 LoadSettings 返回 domain.ErrNotFound。
 */
func NewMemoryRepository(initial *domain.AppSettings) *MemoryRepository {
	repo := &MemoryRepository{}
	if initial != nil {
		repo.hasData = true
		repo.data = initial.Clone()
	}
	return repo
}

/**
 * SetErrors 注入读写错误，便于单元测试验证持久化失败时的回滚与错误处理路径。
 */
func (r *MemoryRepository) SetErrors(loadErr, saveErr error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.loadErr = loadErr
	r.saveErr = saveErr
}

/**
 * SaveCount 返回成功执行 SaveSettings 的累计次数。
 */
func (r *MemoryRepository) SaveCount() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.saveCount
}

/**
 * LoadSettings 读取内存中保存的设置副本；若尚未初始化则返回 domain.ErrNotFound。
 */
func (r *MemoryRepository) LoadSettings(_ context.Context) (domain.AppSettings, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.loadErr != nil {
		return domain.AppSettings{}, r.loadErr
	}
	if !r.hasData {
		return domain.AppSettings{}, domain.ErrNotFound
	}
	return r.data.Clone(), nil
}

/**
 * SaveSettings 保存设置深拷贝到内存并递增写入计数。
 */
func (r *MemoryRepository) SaveSettings(_ context.Context, settings domain.AppSettings) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.saveErr != nil {
		return r.saveErr
	}
	r.data = settings.Clone()
	r.hasData = true
	r.saveCount++
	return nil
}
