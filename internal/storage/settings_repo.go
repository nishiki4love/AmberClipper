package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

const (
	/** appSettingsStorageKey 表示完整 domain.AppSettings 在 app_settings 表中的主键名。 */
	appSettingsStorageKey = "app_settings"
)

var _ domain.SettingsRepository = (*SettingsRepository)(nil)

/**
 * SettingsRepository 基于 SQLite app_settings 表实现 domain.SettingsRepository 持久化契约。
 */
type SettingsRepository struct {
	db *sql.DB
}

/**
 * NewSettingsRepository 创建绑定指定 SQLite 连接的应用偏好设置仓储实例。
 */
func NewSettingsRepository(db *sql.DB) *SettingsRepository {
	return &SettingsRepository{db: db}
}

/**
 * LoadSettings 读取已持久化的应用偏好设置并执行归一化；尚未保存过时返回 domain.ErrNotFound。
 */
func (r *SettingsRepository) LoadSettings(ctx context.Context) (domain.AppSettings, error) {
	if r == nil || r.db == nil {
		return domain.AppSettings{}, fmt.Errorf("%w: nil database handle", domain.ErrInvalidArgument)
	}

	var raw string
	err := r.db.QueryRowContext(ctx,
		`SELECT value FROM app_settings WHERE key = ?`,
		appSettingsStorageKey,
	).Scan(&raw)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.AppSettings{}, domain.ErrNotFound
		}
		return domain.AppSettings{}, fmt.Errorf("storage: load settings: %w", err)
	}

	var loaded domain.AppSettings
	if err := json.Unmarshal([]byte(raw), &loaded); err != nil {
		return domain.AppSettings{}, fmt.Errorf("storage: decode settings json: %w", err)
	}
	return loaded.Normalize(), nil
}

/**
 * SaveSettings 对应用偏好设置执行归一化并原子写入 app_settings 表。
 */
func (r *SettingsRepository) SaveSettings(ctx context.Context, settings domain.AppSettings) error {
	if r == nil || r.db == nil {
		return fmt.Errorf("%w: nil database handle", domain.ErrInvalidArgument)
	}

	normalized := settings.Normalize()
	payload, err := json.Marshal(normalized)
	if err != nil {
		return fmt.Errorf("storage: encode settings json: %w", err)
	}

	return r.SetRaw(ctx, appSettingsStorageKey, string(payload))
}

/**
 * GetRaw 按键名读取 app_settings 表中的原始字符串值，键不存在时返回 domain.ErrNotFound。
 */
func (r *SettingsRepository) GetRaw(ctx context.Context, key string) (string, error) {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return "", fmt.Errorf("%w: empty settings key", domain.ErrInvalidArgument)
	}
	var value string
	err := r.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE key = ?`, trimmed).Scan(&value)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", domain.ErrNotFound
		}
		return "", fmt.Errorf("storage: get raw setting %q: %w", trimmed, err)
	}
	return value, nil
}

/**
 * SetRaw 按键名原子写入或更新 app_settings 表中的字符串配置项。
 */
func (r *SettingsRepository) SetRaw(ctx context.Context, key string, value string) error {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return fmt.Errorf("%w: empty settings key", domain.ErrInvalidArgument)
	}

	now := time.Now().UTC().UnixNano()
	if _, err := r.db.ExecContext(ctx, `
		INSERT INTO app_settings (key, value, updated_at)
		VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET
			value = excluded.value,
			updated_at = excluded.updated_at
	`, trimmed, value, now); err != nil {
		return fmt.Errorf("storage: save raw setting %q: %w", trimmed, err)
	}
	return nil
}
