package storage

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

var _ domain.VaultRepository = (*VaultRepository)(nil)

/**
 * VaultRepository 基于 SQLite 实现本地加密私密分组元信息（encrypted_vaults 表）与密文条目持久化。
 * 写入密文记录时在单事务内强制清空所有明文列并从 clip_items_fts 移除，确保磁盘零明文落盘。
 */
type VaultRepository struct {
	db    *sql.DB
	nowFn func() time.Time

	/** janitor 负责旧明文与旧密文文件的清理，见 residueJanitor。 */
	janitor *residueJanitor
}

/**
 * NewVaultRepository 创建绑定指定 SQLite 连接的加密私密分组仓储实例。
 * @param db 已完成 v3 迁移的 SQLite 数据库连接。
 * @returns 初始化完成的 VaultRepository 指针。
 */
func NewVaultRepository(db *sql.DB) *VaultRepository {
	return &VaultRepository{
		db:      db,
		nowFn:   time.Now,
		janitor: newResidueJanitor(db, nil),
	}
}

/**
 * CreateVault 写入本地加密私密分组元信息，并在同一事务内绑定 pinboards.vault_id 与关闭该分组自动规则归类。
 * @param ctx 上下文对象。
 * @param meta 待持久化的加密库元信息，成功后回填主键 ID。
 * @returns 参数非法、目标分组不存在或数据库写入失败时返回错误。
 */
func (r *VaultRepository) CreateVault(ctx context.Context, meta *domain.EncryptedVaultMeta) error {
	if meta == nil || meta.PinboardID <= 0 {
		return fmt.Errorf("%w: invalid vault pinboard id", domain.ErrInvalidArgument)
	}
	if len(meta.KDFSalt) == 0 || len(meta.WrappedDEK) == 0 || len(meta.VerifierCiphertext) == 0 {
		return fmt.Errorf("%w: incomplete vault cryptographic material", domain.ErrInvalidArgument)
	}
	if strings.TrimSpace(meta.KDFAlgorithm) == "" {
		meta.KDFAlgorithm = "argon2id"
	}
	now := r.nowFn().UTC()
	if meta.CreatedAt.IsZero() {
		meta.CreatedAt = now
	}
	if meta.UpdatedAt.IsZero() {
		meta.UpdatedAt = meta.CreatedAt
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("storage: begin create vault tx: %w", err)
	}

	var boardExists int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pinboards WHERE id = ?`, meta.PinboardID).Scan(&boardExists); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("storage: verify pinboard for vault: %w", err)
	}
	if boardExists == 0 {
		_ = tx.Rollback()
		return domain.ErrNotFound
	}

	res, err := tx.ExecContext(ctx, `
		INSERT INTO encrypted_vaults (
			pinboard_id, kdf_algorithm, kdf_salt,
			kdf_memory_kib, kdf_iterations, kdf_parallelism,
			wrapped_dek, verifier_ciphertext,
			recovery_key_hash, recovery_wrapped_dek, recovery_used_at,
			touch_id_enabled, auto_lock_after_seconds,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		meta.PinboardID,
		meta.KDFAlgorithm,
		meta.KDFSalt,
		int(meta.KDFMemoryKiB),
		int(meta.KDFIterations),
		int(meta.KDFParallelism),
		meta.WrappedDEK,
		meta.VerifierCiphertext,
		meta.RecoveryKeyHash,
		meta.RecoveryWrappedDEK,
		nullableTimeNano(meta.RecoveryUsedAt),
		boolToInt(meta.TouchIDEnabled),
		meta.AutoLockAfterSeconds,
		meta.CreatedAt.UTC().UnixNano(),
		meta.UpdatedAt.UTC().UnixNano(),
	)
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("storage: insert encrypted vault: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("storage: vault last insert id: %w", err)
	}
	meta.ID = id

	// 加密私密分组强制关闭智能规则自动归类并绑定 vault_id。
	if _, err := tx.ExecContext(ctx, `
		UPDATE pinboards SET
			is_encrypted = 1,
			vault_id = ?,
			auto_apply_enabled = 0,
			smart_rule_json = '',
			smart_rule_version = 0,
			updated_at = ?
		WHERE id = ?
	`, meta.ID, meta.UpdatedAt.UTC().UnixNano(), meta.PinboardID); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("storage: bind pinboard %d to vault %d: %w", meta.PinboardID, meta.ID, err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: commit create vault tx: %w", err)
	}
	return nil
}

const selectVaultColumns = `
SELECT
	id, pinboard_id, kdf_algorithm, kdf_salt,
	kdf_memory_kib, kdf_iterations, kdf_parallelism,
	wrapped_dek, verifier_ciphertext,
	recovery_key_hash, recovery_wrapped_dek, recovery_used_at,
	touch_id_enabled, auto_lock_after_seconds,
	created_at, updated_at`

/**
 * GetVaultByID 按加密库主键查询元信息。
 */
func (r *VaultRepository) GetVaultByID(ctx context.Context, id int64) (*domain.EncryptedVaultMeta, error) {
	if id <= 0 {
		return nil, domain.ErrNotFound
	}
	row := r.db.QueryRowContext(ctx, selectVaultColumns+` FROM encrypted_vaults WHERE id = ?`, id)
	meta, err := scanVaultMeta(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("storage: get vault %d: %w", id, err)
	}
	return &meta, nil
}

/**
 * GetVaultByPinboardID 按关联分组主键查询加密库元信息。
 */
func (r *VaultRepository) GetVaultByPinboardID(ctx context.Context, pinboardID int64) (*domain.EncryptedVaultMeta, error) {
	if pinboardID <= 0 {
		return nil, domain.ErrNotFound
	}
	row := r.db.QueryRowContext(ctx, selectVaultColumns+` FROM encrypted_vaults WHERE pinboard_id = ?`, pinboardID)
	meta, err := scanVaultMeta(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("storage: get vault by pinboard %d: %w", pinboardID, err)
	}
	return &meta, nil
}

/**
 * ListVaults 按主键升序返回全部本地加密私密分组元信息。
 */
func (r *VaultRepository) ListVaults(ctx context.Context) ([]domain.EncryptedVaultMeta, error) {
	rows, err := r.db.QueryContext(ctx, selectVaultColumns+` FROM encrypted_vaults ORDER BY id ASC`)
	if err != nil {
		return nil, fmt.Errorf("storage: list vaults: %w", err)
	}
	defer rows.Close()

	out := make([]domain.EncryptedVaultMeta, 0, 4)
	for rows.Next() {
		meta, err := scanVaultMeta(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan vault: %w", err)
		}
		out = append(out, meta)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: iterate vaults: %w", err)
	}
	return out, nil
}

/**
 * UpdateVault 更新加密库的盐值、口令包裹密钥、验证密文与自动锁定参数。
 * 恢复密钥三列刻意不在此更新：调用方可能持有轮换前的旧快照，整行写回会让已消费的恢复密钥重新生效。
 */
func (r *VaultRepository) UpdateVault(ctx context.Context, meta *domain.EncryptedVaultMeta) error {
	if meta == nil || meta.ID <= 0 {
		return fmt.Errorf("%w: invalid vault id", domain.ErrInvalidArgument)
	}
	meta.UpdatedAt = r.nowFn().UTC()

	res, err := r.db.ExecContext(ctx, `
		UPDATE encrypted_vaults SET
			kdf_algorithm = ?,
			kdf_salt = ?,
			kdf_memory_kib = ?,
			kdf_iterations = ?,
			kdf_parallelism = ?,
			wrapped_dek = ?,
			verifier_ciphertext = ?,
			touch_id_enabled = ?,
			auto_lock_after_seconds = ?,
			updated_at = ?
		WHERE id = ?
	`,
		meta.KDFAlgorithm,
		meta.KDFSalt,
		int(meta.KDFMemoryKiB),
		int(meta.KDFIterations),
		int(meta.KDFParallelism),
		meta.WrappedDEK,
		meta.VerifierCiphertext,
		boolToInt(meta.TouchIDEnabled),
		meta.AutoLockAfterSeconds,
		meta.UpdatedAt.UTC().UnixNano(),
		meta.ID,
	)
	if err != nil {
		return fmt.Errorf("storage: update vault %d: %w", meta.ID, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

/**
 * MarkRecoveryKeyUsed 原子标记指定加密库的一次性恢复密钥已被消费；
 * 若恢复密钥此前已消费，则通过 WHERE recovery_used_at IS NULL 拒绝重复使用并返回 ErrRecoveryKeyUsed。
 */
func (r *VaultRepository) MarkRecoveryKeyUsed(ctx context.Context, vaultID int64, usedAt time.Time) error {
	if vaultID <= 0 {
		return domain.ErrNotFound
	}
	if usedAt.IsZero() {
		usedAt = r.nowFn().UTC()
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("storage: begin mark recovery key tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `
		UPDATE encrypted_vaults
		SET recovery_used_at = ?, updated_at = ?
		WHERE id = ? AND recovery_used_at IS NULL
	`, usedAt.UTC().UnixNano(), usedAt.UTC().UnixNano(), vaultID)
	if err != nil {
		return fmt.Errorf("storage: mark recovery key used: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected > 0 {
		if _, err := tx.ExecContext(ctx, `
			INSERT OR IGNORE INTO vault_consumed_recovery_keys (vault_id, key_hash, consumed_at)
			SELECT id, recovery_key_hash, ? FROM encrypted_vaults WHERE id = ?
		`, usedAt.UTC().UnixNano(), vaultID); err != nil {
			return fmt.Errorf("storage: record consumed recovery key: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("storage: commit mark recovery key tx: %w", err)
		}
		return nil
	}

	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM encrypted_vaults WHERE id = ?`, vaultID).Scan(&exists); err != nil {
		return fmt.Errorf("storage: check vault existence: %w", err)
	}
	if exists == 0 {
		return domain.ErrNotFound
	}
	return domain.ErrRecoveryKeyUsed
}

/**
 * RotateRecoveryKey 用单条 UPDATE 完成旧恢复密钥的消费与新包裹的写入。
 * WHERE 子句同时校验旧摘要与 recovery_used_at，写入要么整体生效，要么库内保持原样，
 * 因此任何时刻崩溃都至少有一把恢复密钥可用。并发提交同一旧密钥时只有一次能匹配。
 * 旧摘要在同一事务内写入消费记录，重启后再次使用仍得到 ErrRecoveryKeyUsed。
 */
func (r *VaultRepository) RotateRecoveryKey(ctx context.Context, rotation domain.RecoveryKeyRotation) error {
	next := rotation.Next
	if rotation.VaultID <= 0 || len(rotation.ExpectedKeyHash) == 0 {
		return fmt.Errorf("%w: invalid recovery rotation target", domain.ErrInvalidArgument)
	}
	if len(next.KDFSalt) == 0 || len(next.WrappedDEK) == 0 || len(next.VerifierCiphertext) == 0 ||
		len(next.RecoveryKeyHash) == 0 || len(next.RecoveryWrappedDEK) == 0 {
		return fmt.Errorf("%w: incomplete recovery rotation material", domain.ErrInvalidArgument)
	}
	rotatedAt := rotation.RotatedAt
	if rotatedAt.IsZero() {
		rotatedAt = r.nowFn()
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("storage: begin rotate recovery key tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `
		UPDATE encrypted_vaults SET
			kdf_algorithm = ?,
			kdf_salt = ?,
			kdf_memory_kib = ?,
			kdf_iterations = ?,
			kdf_parallelism = ?,
			wrapped_dek = ?,
			verifier_ciphertext = ?,
			recovery_key_hash = ?,
			recovery_wrapped_dek = ?,
			recovery_used_at = NULL,
			updated_at = ?
		WHERE id = ? AND recovery_key_hash = ? AND recovery_used_at IS NULL
	`,
		next.KDFAlgorithm,
		next.KDFSalt,
		int(next.KDFMemoryKiB),
		int(next.KDFIterations),
		int(next.KDFParallelism),
		next.WrappedDEK,
		next.VerifierCiphertext,
		next.RecoveryKeyHash,
		next.RecoveryWrappedDEK,
		rotatedAt.UTC().UnixNano(),
		rotation.VaultID,
		rotation.ExpectedKeyHash,
	)
	if err != nil {
		return fmt.Errorf("storage: rotate recovery key of vault %d: %w", rotation.VaultID, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM encrypted_vaults WHERE id = ?`, rotation.VaultID).Scan(&exists); err != nil {
			return fmt.Errorf("storage: check vault existence: %w", err)
		}
		if exists == 0 {
			return domain.ErrNotFound
		}
		return domain.ErrRecoveryKeyUsed
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT OR IGNORE INTO vault_consumed_recovery_keys (vault_id, key_hash, consumed_at) VALUES (?, ?, ?)`,
		rotation.VaultID, rotation.ExpectedKeyHash, rotatedAt.UTC().UnixNano(),
	); err != nil {
		return fmt.Errorf("storage: record consumed recovery key: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: commit rotate recovery key tx: %w", err)
	}
	return nil
}

/**
 * IsRecoveryKeyConsumed 判断恢复密钥摘要是否曾在该加密库上成功消费过，重启后仍然有效。
 */
func (r *VaultRepository) IsRecoveryKeyConsumed(ctx context.Context, vaultID int64, keyHash []byte) (bool, error) {
	var consumed int
	if err := r.db.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM vault_consumed_recovery_keys WHERE vault_id = ? AND key_hash = ?)`, vaultID, keyHash,
	).Scan(&consumed); err != nil {
		return false, fmt.Errorf("storage: check consumed recovery key: %w", err)
	}
	return consumed != 0, nil
}

/**
 * DeleteVault 删除加密库元信息并在同一事务内解除对应分组的加密标记。
 * 组内（含回收站）仍有密文条目时返回 domain.ErrVaultNotEmpty，避免销毁仍被依赖的密钥。
 */
func (r *VaultRepository) DeleteVault(ctx context.Context, vaultID int64) error {
	if vaultID <= 0 {
		return domain.ErrNotFound
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("storage: begin delete vault tx: %w", err)
	}

	var pinboardID int64
	if err := tx.QueryRowContext(ctx, `SELECT pinboard_id FROM encrypted_vaults WHERE id = ?`, vaultID).Scan(&pinboardID); err != nil {
		_ = tx.Rollback()
		if errors.Is(err, sql.ErrNoRows) {
			return domain.ErrNotFound
		}
		return fmt.Errorf("storage: lookup vault %d: %w", vaultID, err)
	}

	if err := deleteVaultTx(ctx, tx, vaultID, pinboardID, r.nowFn().UTC()); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: commit delete vault tx: %w", err)
	}
	return nil
}

/**
 * deleteVaultTx 确认分组内已无密文行后删除加密库并解除分组标记。
 */
func deleteVaultTx(ctx context.Context, tx *sql.Tx, vaultID, pinboardID int64, now time.Time) error {
	var remaining int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM clip_items WHERE pinboard_id = ? AND is_encrypted = 1`, pinboardID,
	).Scan(&remaining); err != nil {
		return fmt.Errorf("storage: count encrypted items of pinboard %d: %w", pinboardID, err)
	}
	if remaining > 0 {
		return domain.ErrVaultNotEmpty
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE pinboards SET is_encrypted = 0, vault_id = NULL, updated_at = ? WHERE id = ?`,
		now.UnixNano(), pinboardID,
	); err != nil {
		return fmt.Errorf("storage: clear pinboard vault binding: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM encrypted_vaults WHERE id = ?`, vaultID); err != nil {
		return fmt.Errorf("storage: delete vault %d: %w", vaultID, err)
	}
	return nil
}

/**
 * GetClipItem 按主键读取条目原始行，密文条目不做任何解密。
 */
func (r *VaultRepository) GetClipItem(ctx context.Context, itemID int64) (*domain.ClipItem, error) {
	item, err := scanClipItem(r.db.QueryRowContext(ctx, selectClipColumns+` FROM clip_items WHERE id = ?`, itemID))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("storage: get clip %d for vault: %w", itemID, err)
	}
	return &item, nil
}

/**
 * ListEncryptedItems 按置顶优先、最近复制时间降序返回指定加密私密分组内的全部未删除密文记录。
 */
func (r *VaultRepository) ListEncryptedItems(ctx context.Context, pinboardID int64) ([]domain.ClipItem, error) {
	return r.listEncrypted(ctx, pinboardID, " AND deleted_at IS NULL")
}

/**
 * ListAllEncryptedItems 返回指定私密分组内的全部密文记录，包含仍在回收站中的条目。
 */
func (r *VaultRepository) ListAllEncryptedItems(ctx context.Context, pinboardID int64) ([]domain.ClipItem, error) {
	return r.listEncrypted(ctx, pinboardID, "")
}

func (r *VaultRepository) listEncrypted(ctx context.Context, pinboardID int64, extraWhere string) ([]domain.ClipItem, error) {
	if pinboardID <= 0 {
		return []domain.ClipItem{}, nil
	}
	rows, err := r.db.QueryContext(ctx,
		selectClipColumns+` FROM clip_items WHERE pinboard_id = ? AND is_encrypted = 1`+extraWhere+` ORDER BY is_pinned DESC, last_copied_at DESC, id DESC`,
		pinboardID,
	)
	if err != nil {
		return nil, fmt.Errorf("storage: list encrypted items for pinboard %d: %w", pinboardID, err)
	}
	defer rows.Close()

	items := make([]domain.ClipItem, 0, 16)
	for rows.Next() {
		it, scanErr := scanClipItem(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("storage: scan encrypted item: %w", scanErr)
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: iterate encrypted items: %w", err)
	}
	return items, nil
}

/**
 * SaveEncryptedClip 保存已经生成好密文的条目，并在明文曾入库时立即清除磁盘残留。
 * 需要绑定新主键或处理媒体文件时使用 SealClip。
 */
func (r *VaultRepository) SaveEncryptedClip(ctx context.Context, item *domain.ClipItem) error {
	res, err := r.SealClip(ctx, item, nil)
	if err != nil {
		return err
	}
	if res.HadPlaintext {
		if err := r.PurgePlaintextResidue(context.WithoutCancel(ctx)); err != nil {
			return fmt.Errorf("%w: %w", domain.ErrPlaintextResidue, err)
		}
	}
	return nil
}

/**
 * SealClip 在单事务内把条目落为密文行：
 * 1. 尚无主键时先插入零明文占位行取得主键，随后的 seal 才能把密文绑定到该主键；
 *    占位行与正式密文同属一个事务，崩溃不会留下无法解密的空壳。
 * 2. 强制清空全部明文业务列并删除 clip_items_fts 对应行。
 * 3. 删除引用该条目的粘贴队列行，队列表保存着正文明文。
 * 4. 计算已无任何引用的旧媒体路径并登记删除，由调用方在提交后执行 SettleMedia 或 PurgePlaintextResidue。
 *    明文曾入库时同时登记一次完整清理，提交后崩溃也会在下次启动时补做。
 */
func (r *VaultRepository) SealClip(ctx context.Context, item *domain.ClipItem, seal func(itemID int64) error) (domain.SealResult, error) {
	var result domain.SealResult
	if item == nil || item.PinboardID == nil || *item.PinboardID <= 0 {
		return result, fmt.Errorf("%w: encrypted clip requires valid pinboard_id", domain.ErrInvalidArgument)
	}
	if !item.ContentType.Valid() {
		return result, fmt.Errorf("%w: invalid content type %q", domain.ErrInvalidArgument, item.ContentType)
	}
	if item.SourceType == "" {
		item.SourceType = domain.SourceTypeSystemCopy
	}
	now := r.nowFn().UTC()
	if item.CreatedAt.IsZero() {
		item.CreatedAt = now
	}
	if item.LastCopiedAt.IsZero() {
		item.LastCopiedAt = item.CreatedAt
	}

	originalID := item.ID
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return result, fmt.Errorf("storage: begin seal clip tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
			item.ID = originalID
		}
	}()

	boardEncrypted, err := pinboardEncryptedTx(ctx, tx, *item.PinboardID)
	if err != nil {
		return result, err
	}
	if !boardEncrypted {
		return result, fmt.Errorf("%w: pinboard %d is not an encrypted vault", domain.ErrInvalidArgument, *item.PinboardID)
	}

	candidates := []string{item.MediaOriginalPath, item.MediaThumbPath}
	plainHash := journalRebuildKey
	var plainMedia []string
	if item.ID > 0 {
		prev, scanErr := scanClipItem(tx.QueryRowContext(ctx, selectClipColumns+` FROM clip_items WHERE id = ?`, item.ID))
		if scanErr != nil {
			if errors.Is(scanErr, sql.ErrNoRows) {
				return result, domain.ErrNotFound
			}
			return result, fmt.Errorf("storage: load clip %d for sealing: %w", item.ID, scanErr)
		}
		candidates = append(candidates, prev.MediaOriginalPath, prev.MediaThumbPath)
		if !prev.IsEncrypted {
			result.HadPlaintext = true
			plainHash = prev.ContentHash
			plainMedia = mediaStems(prev.MediaOriginalPath, prev.MediaThumbPath)
		}
	} else {
		res, execErr := tx.ExecContext(ctx, `
			INSERT INTO clip_items (content_type, content_hash, pinboard_id, is_encrypted, created_at, last_copied_at)
			VALUES (?, ?, ?, 1, ?, ?)
		`, string(item.ContentType), domain.EncryptedContentHashPrefix, *item.PinboardID,
			item.CreatedAt.UTC().UnixNano(), item.LastCopiedAt.UTC().UnixNano())
		if execErr != nil {
			return result, fmt.Errorf("storage: reserve encrypted clip row: %w", execErr)
		}
		if item.ID, err = res.LastInsertId(); err != nil {
			return result, fmt.Errorf("storage: encrypted clip last insert id: %w", err)
		}
	}

	// seal 会把 ContentHash 换成密钥摘要，同内容的冲突副本要在此之前按明文哈希清除。
	if conflicts, err := tx.ExecContext(ctx, `DELETE FROM sync_conflicts WHERE content_hash IN (?, ?)`,
		item.ContentHash, plainHash); err != nil {
		return result, fmt.Errorf("storage: clear conflict copies of encrypted clip %d: %w", item.ID, err)
	} else if removed, affErr := conflicts.RowsAffected(); affErr == nil && removed > 0 {
		result.HadPlaintext = true
		if plainHash == journalRebuildKey && looksLikePlainSHA256(item.ContentHash) {
			plainHash = item.ContentHash
		}
	}

	if seal != nil {
		if err := seal(item.ID); err != nil {
			return result, err
		}
		r.janitor.media.adopt(&item.MediaOriginalPath, &item.MediaThumbPath)
	}
	if len(item.EncryptedPayload) == 0 {
		return result, fmt.Errorf("%w: empty encrypted payload", domain.ErrInvalidArgument)
	}
	if strings.TrimSpace(item.ContentHash) == "" {
		return result, fmt.Errorf("%w: empty content hash", domain.ErrInvalidArgument)
	}
	if looksLikePlainSHA256(item.ContentHash) {
		return result, fmt.Errorf("%w: encrypted clip must not keep a plain sha-256 content hash", domain.ErrInvalidArgument)
	}

	// 强制归零全部明文列，杜绝调用方遗漏清零导致磁盘明文泄露。
	item.Title = ""
	item.ContentText = ""
	item.RichHTML = ""
	item.OCRText = ""
	item.ContextApp, item.ContextBundleID = "", ""
	item.IsEncrypted = true

	if _, err := tx.ExecContext(ctx, `
		UPDATE clip_items SET
			content_type = ?,
			title = '',
			content_text = '',
			rich_html = '',
			content_hash = ?,
			source_app = ?,
			source_bundle_id = ?,
			source_type = ?,
			context_app = '',
			context_bundle_id = '',
			media_original_path = ?,
			media_thumb_path = ?,
			image_width = ?,
			image_height = ?,
			byte_size = ?,
			char_count = ?,
			ocr_text = '',
			is_pinned = ?,
			pinboard_id = ?,
			is_secret = ?,
			is_encrypted = 1,
			encrypted_payload = ?,
			media_encrypted = ?,
			expires_at = ?,
			deleted_at = ?,
			last_copied_at = ?
		WHERE id = ?
	`,
		string(item.ContentType),
		item.ContentHash,
		item.SourceApp,
		item.SourceBundleID,
		string(item.SourceType),
		item.MediaOriginalPath,
		item.MediaThumbPath,
		item.ImageWidth,
		item.ImageHeight,
		item.ByteSize,
		item.CharCount,
		boolToInt(item.IsPinned),
		*item.PinboardID,
		boolToInt(item.IsSecret),
		item.EncryptedPayload,
		boolToInt(item.MediaEncrypted),
		nullableTimeNano(item.ExpiresAt),
		nullableTimeNano(item.DeletedAt),
		item.LastCopiedAt.UTC().UnixNano(),
		item.ID,
	); err != nil {
		return result, fmt.Errorf("storage: write encrypted clip %d: %w", item.ID, err)
	}

	if err := deleteFTSTx(ctx, tx, item.ID); err != nil {
		return result, err
	}
	queueRes, err := tx.ExecContext(ctx, `DELETE FROM paste_queue_items WHERE clip_item_id = ?`, item.ID)
	if err != nil {
		return result, fmt.Errorf("storage: clear queue rows of encrypted clip %d: %w", item.ID, err)
	}
	if removed, affErr := queueRes.RowsAffected(); affErr == nil && removed > 0 {
		result.HadPlaintext = true
	}

	// 媒体按内容哈希去重，同一文件可能仍属于其他历史行或队列行，只有零引用时才允许删除。
	if result.ReleasedMedia, err = releaseMediaTx(ctx, tx, candidates); err != nil {
		return result, err
	}
	if result.HadPlaintext {
		if err := addJournal(ctx, tx, journalKindSealed, append(plainMedia, plainHash)...); err != nil {
			return result, err
		}
	}

	if err := tx.Commit(); err != nil {
		return result, fmt.Errorf("storage: commit seal clip tx: %w", err)
	}
	committed = true
	return result, nil
}

/**
 * RestorePlainClip 在单事务内把密文行还原为普通条目并重建 FTS5 索引。
 */
func (r *VaultRepository) RestorePlainClip(ctx context.Context, item *domain.ClipItem) ([]string, error) {
	if item == nil || item.ID <= 0 {
		return nil, fmt.Errorf("%w: invalid clip item id", domain.ErrInvalidArgument)
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("storage: begin restore plain clip tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if item.PinboardID != nil {
		encrypted, err := pinboardEncryptedTx(ctx, tx, *item.PinboardID)
		if err != nil {
			return nil, err
		}
		if encrypted {
			return nil, domain.ErrEncryptedItemImmutable
		}
	}
	released, err := r.restorePlainClipTx(ctx, tx, item)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("storage: commit restore plain clip tx: %w", err)
	}
	return released, nil
}

/**
 * ReleaseVault 在单事务内还原全部条目、删除加密库并解除分组加密标记。
 * 删除前会再次确认组内没有剩余密文行，调用方漏传条目时整体回滚并返回 domain.ErrVaultNotEmpty。
 */
func (r *VaultRepository) ReleaseVault(ctx context.Context, vaultID int64, items []domain.ClipItem) ([]string, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("storage: begin release vault tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var pinboardID int64
	if err := tx.QueryRowContext(ctx, `SELECT pinboard_id FROM encrypted_vaults WHERE id = ?`, vaultID).Scan(&pinboardID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("storage: lookup vault %d: %w", vaultID, err)
	}

	released := make([]string, 0, len(items)*2)
	for i := range items {
		item := items[i]
		item.PinboardID = &pinboardID
		media, err := r.restorePlainClipTx(ctx, tx, &item)
		if err != nil {
			return nil, err
		}
		released = append(released, media...)
	}
	if err := deleteVaultTx(ctx, tx, vaultID, pinboardID, r.nowFn().UTC()); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("storage: commit release vault tx: %w", err)
	}
	return released, nil
}

/**
 * PurgePlaintextResidue 清除全部已登记的旧明文，见 residueJanitor.purge。可重复调用，未完成的部分会再次尝试。
 */
func (r *VaultRepository) PurgePlaintextResidue(ctx context.Context) error {
	return r.janitor.purge(ctx)
}

/**
 * restorePlainClipTx 改写单条密文行为明文行，返回因此失去引用并已登记删除的密文媒体路径。
 * 只匹配 is_encrypted = 1 的行，已被删除或已还原的条目返回 domain.ErrNotFound。
 */
func (r *VaultRepository) restorePlainClipTx(ctx context.Context, tx *sql.Tx, item *domain.ClipItem) ([]string, error) {
	if strings.TrimSpace(item.ContentHash) == "" || strings.HasPrefix(item.ContentHash, domain.EncryptedContentHashPrefix) {
		return nil, fmt.Errorf("%w: restored clip requires a plain content hash", domain.ErrInvalidArgument)
	}
	var oldOriginal, oldThumb string
	err := tx.QueryRowContext(ctx,
		`SELECT media_original_path, media_thumb_path FROM clip_items WHERE id = ? AND is_encrypted = 1`, item.ID,
	).Scan(&oldOriginal, &oldThumb)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("storage: load encrypted clip %d: %w", item.ID, err)
	}

	r.janitor.media.adopt(&item.MediaOriginalPath, &item.MediaThumbPath)
	plain := *item
	plain.IsEncrypted = false
	normalizeContext(&plain)
	if _, err := tx.ExecContext(ctx, `
		UPDATE clip_items SET
			title = ?,
			content_text = ?,
			rich_html = ?,
			ocr_text = ?,
			content_hash = ?,
			context_app = ?,
			context_bundle_id = ?,
			media_original_path = ?,
			media_thumb_path = ?,
			pinboard_id = ?,
			is_encrypted = 0,
			encrypted_payload = NULL,
			media_encrypted = 0,
			expires_at = ?
		WHERE id = ?
	`,
		item.Title, item.ContentText, item.RichHTML, item.OCRText, item.ContentHash,
		plain.ContextApp, plain.ContextBundleID,
		item.MediaOriginalPath, item.MediaThumbPath, nullableInt64(item.PinboardID),
		nullableTimeNano(item.ExpiresAt), item.ID,
	); err != nil {
		return nil, fmt.Errorf("storage: restore plain clip %d: %w", item.ID, err)
	}
	if err := upsertFTSTx(ctx, tx, item.ID, item.Title, item.ContentText, item.OCRText, item.SourceApp); err != nil {
		return nil, err
	}
	return releaseMediaTx(ctx, tx, []string{oldOriginal, oldThumb})
}

/**
 * looksLikePlainSHA256 判断去重标识是否为裸 SHA-256 摘要，此类值可被离线猜测内容后逐一比对。
 */
func looksLikePlainSHA256(hash string) bool {
	if len(hash) != 64 {
		return false
	}
	_, err := hex.DecodeString(hash)
	return err == nil
}

/**
 * scanVaultMeta 将单行 encrypted_vaults 查询结果映射为 domain.EncryptedVaultMeta。
 */
func scanVaultMeta(scanner rowScanner) (domain.EncryptedVaultMeta, error) {
	var m domain.EncryptedVaultMeta
	var memKiB, iters, parallelism, touchID int
	var recoveryUsedAt sql.NullInt64
	var createdAt, updatedAt int64

	err := scanner.Scan(
		&m.ID,
		&m.PinboardID,
		&m.KDFAlgorithm,
		&m.KDFSalt,
		&memKiB,
		&iters,
		&parallelism,
		&m.WrappedDEK,
		&m.VerifierCiphertext,
		&m.RecoveryKeyHash,
		&m.RecoveryWrappedDEK,
		&recoveryUsedAt,
		&touchID,
		&m.AutoLockAfterSeconds,
		&createdAt,
		&updatedAt,
	)
	if err != nil {
		return domain.EncryptedVaultMeta{}, err
	}
	m.KDFMemoryKiB = uint32(memKiB)
	m.KDFIterations = uint32(iters)
	m.KDFParallelism = uint8(parallelism)
	m.TouchIDEnabled = touchID != 0
	if recoveryUsedAt.Valid {
		t := time.Unix(0, recoveryUsedAt.Int64).UTC()
		m.RecoveryUsedAt = &t
	}
	m.CreatedAt = time.Unix(0, createdAt).UTC()
	m.UpdatedAt = time.Unix(0, updatedAt).UTC()
	return m, nil
}
