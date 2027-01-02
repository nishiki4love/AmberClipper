package storage

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/**
 * StorageMigrationRepository 读写数据目录迁移的审计记录。记录保存在资料库自身，随目录一起迁移。
 */
type StorageMigrationRepository struct {
	db *sql.DB
}

/**
 * Begin 写入一条新的迁移记录并回填主键，未指定时结果为进行中、开始时间为当前时间。
 */
func (r *StorageMigrationRepository) Begin(ctx context.Context, rec *domain.StorageMigrationRecord) error {
	if rec == nil || strings.TrimSpace(rec.SourceDir) == "" || strings.TrimSpace(rec.TargetDir) == "" {
		return fmt.Errorf("%w: migration record requires source and target", domain.ErrInvalidArgument)
	}
	if rec.Result == "" {
		rec.Result = domain.StorageMigrationRunning
	}
	if !rec.Result.Valid() {
		return fmt.Errorf("%w: invalid migration result %q", domain.ErrInvalidArgument, rec.Result)
	}
	if rec.StartedAt.IsZero() {
		rec.StartedAt = time.Now().UTC()
	}
	res, err := r.db.ExecContext(ctx, `
		INSERT INTO storage_migrations_log
			(source_dir, target_dir, phase, file_count, total_bytes, result, error, started_at, finished_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, rec.SourceDir, rec.TargetDir, string(rec.Phase), rec.FileCount, rec.TotalBytes, string(rec.Result), rec.Error,
		rec.StartedAt.UTC().UnixNano(), nullableTimeNano(rec.FinishedAt))
	if err != nil {
		return fmt.Errorf("storage: insert migration record: %w", err)
	}
	rec.ID, err = res.LastInsertId()
	return err
}

/**
 * Update 更新阶段、统计、结果与结束时间。来源、目标与开始时间不可更改。
 */
func (r *StorageMigrationRepository) Update(ctx context.Context, rec domain.StorageMigrationRecord) error {
	if !rec.Result.Valid() {
		return fmt.Errorf("%w: invalid migration result %q", domain.ErrInvalidArgument, rec.Result)
	}
	res, err := r.db.ExecContext(ctx, `
		UPDATE storage_migrations_log
		SET phase = ?, file_count = ?, total_bytes = ?, result = ?, error = ?, finished_at = ?
		WHERE id = ?
	`, string(rec.Phase), rec.FileCount, rec.TotalBytes, string(rec.Result), rec.Error, nullableTimeNano(rec.FinishedAt), rec.ID)
	if err != nil {
		return fmt.Errorf("storage: update migration record %d: %w", rec.ID, err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return domain.ErrNotFound
	}
	return nil
}

/**
 * List 按开始时间倒序返回最近的迁移记录，limit 非正值时取 20 条。
 */
func (r *StorageMigrationRepository) List(ctx context.Context, limit int) ([]domain.StorageMigrationRecord, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, source_dir, target_dir, phase, file_count, total_bytes, result, error, started_at, finished_at
		FROM storage_migrations_log ORDER BY started_at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("storage: list migration records: %w", err)
	}
	defer rows.Close()
	out := make([]domain.StorageMigrationRecord, 0, limit)
	for rows.Next() {
		var rec domain.StorageMigrationRecord
		var started int64
		var finished sql.NullInt64
		if err := rows.Scan(&rec.ID, &rec.SourceDir, &rec.TargetDir, &rec.Phase, &rec.FileCount, &rec.TotalBytes,
			&rec.Result, &rec.Error, &started, &finished); err != nil {
			return nil, fmt.Errorf("storage: scan migration record: %w", err)
		}
		rec.StartedAt = time.Unix(0, started).UTC()
		rec.FinishedAt = timeFromNull(finished)
		out = append(out, rec)
	}
	return out, rows.Err()
}

/**
 * timeFromNull 把可空的纳秒时间戳转换为时间指针。
 */
func timeFromNull(v sql.NullInt64) *time.Time {
	if !v.Valid {
		return nil
	}
	t := time.Unix(0, v.Int64).UTC()
	return &t
}
