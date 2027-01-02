package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/**
 * SyncRepository 提供同步引擎需要的全部持久化操作。
 * 敏感凭证与密文行在这一层就被排除：读取接口不会返回它们的内容，写入接口不接受它们，也不会改动本机的对应行。
 */
type SyncRepository struct {
	db      *sql.DB
	janitor *residueJanitor
}

/**
 * Tombstone 为一条墓碑及其来由。MergedInto 非空表示它由合并相同内容的两个标识产生，值为保留下来的标识；
 * 为空表示用户删除或移入私密。两者必须区分：接收方没有保留下来的条目时执行合并墓碑，会删掉唯一的一份内容。
 */
type Tombstone struct {
	domain.SyncTombstone
	MergedInto string
}

const syncMetaColumns = `sync_uuid, sync_version, sync_updated_at, sync_origin_device, sync_dirty`

// ---------- 状态与设备 ----------

/**
 * DeviceID 返回本机设备标识，由迁移生成，随资料库一起保存。
 */
func (r *SyncRepository) DeviceID(ctx context.Context) (string, error) {
	return r.State(ctx, syncStateDeviceID)
}

/**
 * State 读取一项同步状态（例如传输游标），不存在时返回 domain.ErrNotFound。
 */
func (r *SyncRepository) State(ctx context.Context, key string) (string, error) {
	var value string
	err := r.db.QueryRowContext(ctx, `SELECT value FROM sync_state WHERE key = ?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", domain.ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("storage: read sync state: %w", err)
	}
	return value, nil
}

/**
 * SetState 写入一项同步状态。该表为明文，口令与密钥必须存放在系统钥匙串。
 * 设备标识与触发器抑制标志由存储层管理，不能经此修改。
 */
func (r *SyncRepository) SetState(ctx context.Context, key, value string) error {
	if key = strings.TrimSpace(key); reservedSyncStateKey(key) {
		return fmt.Errorf("%w: reserved or empty sync state key", domain.ErrInvalidArgument)
	}
	return setSyncState(ctx, r.db, key, value)
}

/**
 * StatesWithPrefix 返回键以 prefix 开头的全部同步状态，供引擎一次性读取逐条记录的因果信息与各设备游标。
 */
func (r *SyncRepository) StatesWithPrefix(ctx context.Context, prefix string) (map[string]string, error) {
	return syncStatesWithPrefix(ctx, r.db, prefix)
}

/**
 * DeleteState 删除一项同步状态，不存在时不报错。
 */
func (r *SyncRepository) DeleteState(ctx context.Context, key string) error {
	return deleteSyncState(ctx, r.db, key)
}

func syncStatesWithPrefix(ctx context.Context, q sqlQueryer, prefix string) (map[string]string, error) {
	if prefix == "" {
		return nil, fmt.Errorf("%w: empty sync state prefix", domain.ErrInvalidArgument)
	}
	// 键是主键，按前缀上界做范围查询才能走索引，LIKE 还会把下划线当作通配符。
	rows, err := q.QueryContext(ctx, `SELECT key, value FROM sync_state WHERE key >= ? AND key < ?`, prefix, prefix+"\U0010FFFF")
	if err != nil {
		return nil, fmt.Errorf("storage: list sync states: %w", err)
	}
	pairs, err := collectRows(rows, func(s rowScanner) ([2]string, error) {
		var kv [2]string
		err := s.Scan(&kv[0], &kv[1])
		return kv, err
	})
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(pairs))
	for _, kv := range pairs {
		out[kv[0]] = kv[1]
	}
	return out, nil
}

func deleteSyncState(ctx context.Context, ex sqlExecer, key string) error {
	if reservedSyncStateKey(key) {
		return fmt.Errorf("%w: reserved or empty sync state key", domain.ErrInvalidArgument)
	}
	if _, err := ex.ExecContext(ctx, `DELETE FROM sync_state WHERE key = ?`, key); err != nil {
		return fmt.Errorf("storage: delete sync state: %w", err)
	}
	return nil
}

func reservedSyncStateKey(key string) bool {
	return key == "" || key == syncStateDeviceID || key == syncStateApplying
}

func setSyncState(ctx context.Context, ex sqlExecer, key, value string) error {
	if _, err := ex.ExecContext(ctx, `
		INSERT INTO sync_state (key, value, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at
	`, key, value, time.Now().UTC().UnixNano()); err != nil {
		return fmt.Errorf("storage: write sync state: %w", err)
	}
	return nil
}

/**
 * UpsertPeer 新增或更新一台已配对设备。
 */
func (r *SyncRepository) UpsertPeer(ctx context.Context, p domain.SyncPeer) error {
	if strings.TrimSpace(p.DeviceID) == "" || !p.Transport.Valid() {
		return fmt.Errorf("%w: invalid sync peer", domain.ErrInvalidArgument)
	}
	if p.PairedAt.IsZero() {
		p.PairedAt = time.Now()
	}
	if _, err := r.db.ExecContext(ctx, `
		INSERT INTO sync_peers (device_id, name, transport, address, cert_fingerprint, sync_cursor, paired_at, last_seen_at, last_synced_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (device_id) DO UPDATE SET
			name = excluded.name, transport = excluded.transport, address = excluded.address,
			cert_fingerprint = excluded.cert_fingerprint, sync_cursor = excluded.sync_cursor,
			paired_at = excluded.paired_at, last_seen_at = excluded.last_seen_at, last_synced_at = excluded.last_synced_at
	`, p.DeviceID, p.Name, string(p.Transport), p.Address, p.CertFingerprint, p.Cursor,
		p.PairedAt.UTC().UnixNano(), nullableTimeNano(p.LastSeenAt), nullableTimeNano(p.LastSyncedAt)); err != nil {
		return fmt.Errorf("storage: save sync peer: %w", err)
	}
	return nil
}

/**
 * ListPeers 按配对时间升序返回全部已配对设备。
 */
func (r *SyncRepository) ListPeers(ctx context.Context) ([]domain.SyncPeer, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT device_id, name, transport, address, cert_fingerprint, sync_cursor, paired_at, last_seen_at, last_synced_at
		FROM sync_peers ORDER BY paired_at, device_id`)
	if err != nil {
		return nil, fmt.Errorf("storage: list sync peers: %w", err)
	}
	return collectRows(rows, func(s rowScanner) (domain.SyncPeer, error) {
		var p domain.SyncPeer
		var paired int64
		var seen, synced sql.NullInt64
		err := s.Scan(&p.DeviceID, &p.Name, &p.Transport, &p.Address, &p.CertFingerprint, &p.Cursor, &paired, &seen, &synced)
		p.PairedAt = time.Unix(0, paired).UTC()
		p.LastSeenAt, p.LastSyncedAt = timeFromNull(seen), timeFromNull(synced)
		return p, err
	})
}

/**
 * DeletePeer 解除与一台设备的配对，设备不存在时返回 domain.ErrNotFound。
 */
func (r *SyncRepository) DeletePeer(ctx context.Context, deviceID string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM sync_peers WHERE device_id = ?`, deviceID)
	if err != nil {
		return fmt.Errorf("storage: delete sync peer: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return domain.ErrNotFound
	}
	return nil
}

// ---------- 待上传的本地改动 ----------

/**
 * ListClips 按主键升序返回可同步的条目，敏感凭证、密文行与回收站内容永不返回。
 * @param dirtyOnly 为 true 时只返回有待上传改动的条目，为 false 时用于新设备首次全量同步。
 * @param afterID 分页游标，取上一页最后一条的 Item.ID，首页传 0。
 */
func (r *SyncRepository) ListClips(ctx context.Context, dirtyOnly bool, afterID int64, limit int) ([]domain.SyncClip, error) {
	if limit <= 0 {
		limit = 200
	}
	where := ""
	if dirtyOnly {
		where = " AND c.sync_dirty != 0"
	}
	rows, err := r.db.QueryContext(ctx, selectSyncClip+`
		WHERE c.id > ? AND `+clipSyncable("c")+where+`
		ORDER BY c.id LIMIT ?`, afterID, limit)
	if err != nil {
		return nil, fmt.Errorf("storage: list sync clips: %w", err)
	}
	return collectRows(rows, scanSyncClip)
}

/**
 * Clip 按 UUID 读取一条此刻仍可离开本机的条目，敏感凭证、密文行、回收站内容一律返回 domain.ErrNotFound。
 * 引擎在发送前用它复核：收集改动与实际上传之间，用户可能已经把条目移入私密分组。
 */
func (r *SyncRepository) Clip(ctx context.Context, uuid string) (*domain.SyncClip, error) {
	c, err := scanSyncClip(r.db.QueryRowContext(ctx,
		selectSyncClip+` WHERE c.sync_uuid = ? AND c.sync_uuid != '' AND `+clipSyncable("c"), uuid))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: read syncable clip: %w", err)
	}
	return &c, nil
}

/**
 * RetentionFloor 返回按条数保留时最旧一条仍会留下的未受保护记录的复制时间，条数未满时返回零值。
 * 早于该时间的远端条目写入后会立刻被保留策略清掉，下一轮又被重新拉取，因此应在接收时跳过。
 */
func (r *SyncRepository) RetentionFloor(ctx context.Context, maxCount domain.RetentionCount) (time.Time, error) {
	if maxCount <= 0 {
		return time.Time{}, nil
	}
	var nano int64
	err := r.db.QueryRowContext(ctx, `
		SELECT last_copied_at FROM clip_items
		WHERE deleted_at IS NULL AND is_pinned = 0 AND pinboard_id IS NULL
		ORDER BY last_copied_at DESC, id DESC LIMIT 1 OFFSET ?`, int(maxCount)-1).Scan(&nano)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("storage: read retention floor: %w", err)
	}
	return time.Unix(0, nano).UTC(), nil
}

/**
 * ListPinboards 返回可同步的普通分组，私密分组永不返回。
 */
func (r *SyncRepository) ListPinboards(ctx context.Context, dirtyOnly bool) ([]domain.SyncPinboard, error) {
	where := ""
	if dirtyOnly {
		where = " AND sync_dirty != 0"
	}
	rows, err := r.db.QueryContext(ctx, selectSyncPinboard+` WHERE is_encrypted = 0`+where+` ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("storage: list sync pinboards: %w", err)
	}
	return collectRows(rows, scanSyncPinboard)
}

/**
 * ListTombstones 按删除时间升序返回墓碑，limit 非正值时取 500 条。
 */
func (r *SyncRepository) ListTombstones(ctx context.Context, dirtyOnly bool, limit int) ([]Tombstone, error) {
	if limit <= 0 {
		limit = 500
	}
	where := ""
	if dirtyOnly {
		where = " WHERE sync_dirty != 0"
	}
	rows, err := r.db.QueryContext(ctx, selectTombstone+where+` ORDER BY deleted_at, sync_uuid LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("storage: list tombstones: %w", err)
	}
	return collectRows(rows, scanTombstone)
}

/**
 * MarkClipsClean 在上传到 WebDAV 同步空间成功后清除待上传标记，局域网同步不得调用。传入上传时读到的快照：
 * 上传期间又被修改或再次复制的条目版本或时间已经变化，会继续保持待同步。
 */
func (r *SyncRepository) MarkClipsClean(ctx context.Context, clips []domain.SyncClip) error {
	return r.inTx(ctx, "mark clips clean", func(tx *sql.Tx) error {
		stmt, err := tx.PrepareContext(ctx, markClipCleanSQL)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, c := range clips {
			if _, err := stmt.ExecContext(ctx,
				c.Meta.UUID, c.Meta.Version, c.Item.LastCopiedAt.UTC().UnixNano()); err != nil {
				return err
			}
		}
		return nil
	})
}

/**
 * MarkClipsPending 把条目重新标为待上传。写入流的新快照没有包含它们时使用：更早的批次随后会被清除，
 * 若仍算作已上传，之后才读取的设备就再也得不到。
 */
func (r *SyncRepository) MarkClipsPending(ctx context.Context, uuids []string) error {
	return r.inTx(ctx, "mark clips pending", func(tx *sql.Tx) error {
		for _, uuid := range uuids {
			if _, err := tx.ExecContext(ctx, markClipDirtySQL, uuid); err != nil {
				return err
			}
		}
		return nil
	})
}

/**
 * MarkPinboardsClean 在上传成功后清除分组的脏标记，语义同 MarkClipsClean。
 */
func (r *SyncRepository) MarkPinboardsClean(ctx context.Context, boards []domain.SyncPinboard) error {
	return r.inTx(ctx, "mark pinboards clean", func(tx *sql.Tx) error {
		for _, b := range boards {
			if _, err := tx.ExecContext(ctx,
				`UPDATE pinboards SET sync_dirty = 0 WHERE sync_uuid = ? AND sync_version = ?`, b.Meta.UUID, b.Meta.Version); err != nil {
				return err
			}
		}
		return nil
	})
}

/**
 * MarkTombstonesClean 在上传成功后清除墓碑的脏标记。
 */
func (r *SyncRepository) MarkTombstonesClean(ctx context.Context, tombstones []Tombstone) error {
	return r.inTx(ctx, "mark tombstones clean", func(tx *sql.Tx) error {
		for _, t := range tombstones {
			if _, err := tx.ExecContext(ctx,
				`UPDATE sync_tombstones SET sync_dirty = 0 WHERE entity = ? AND sync_uuid = ? AND sync_version = ?`,
				string(t.Entity), t.UUID, t.Version); err != nil {
				return err
			}
		}
		return nil
	})
}

/**
 * PruneTombstones 清理 before 之前且已经上传的墓碑，返回清理条数。
 * 长期离线的设备仍可能带回更早删除的内容，保留时长应明显大于预期的最长离线时间。
 */
func (r *SyncRepository) PruneTombstones(ctx context.Context, before time.Time) (int64, error) {
	res, err := r.db.ExecContext(ctx,
		`DELETE FROM sync_tombstones WHERE sync_dirty = 0 AND deleted_at < ?`, before.UTC().UnixNano())
	if err != nil {
		return 0, fmt.Errorf("storage: prune tombstones: %w", err)
	}
	return res.RowsAffected()
}

func (r *SyncRepository) inTx(ctx context.Context, op string, fn func(tx *sql.Tx) error) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("storage: %s: %w", op, err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return fmt.Errorf("storage: %s: %w", op, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: %s: %w", op, err)
	}
	return nil
}

// ---------- 冲突副本 ----------

/**
 * ListConflicts 按产生时间倒序返回冲突副本。
 */
func (r *SyncRepository) ListConflicts(ctx context.Context, limit int) ([]domain.SyncConflict, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, sync_uuid, sync_version, sync_updated_at, origin_device, content_type, title, content_text, rich_html, ocr_text,
			content_hash, source_app, source_bundle_id, media_original_path, media_thumb_path, image_width, image_height, created_at
		FROM sync_conflicts ORDER BY created_at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("storage: list sync conflicts: %w", err)
	}
	return collectRows(rows, func(s rowScanner) (domain.SyncConflict, error) {
		var c domain.SyncConflict
		var updated, created int64
		err := s.Scan(&c.ID, &c.Meta.UUID, &c.Meta.Version, &updated, &c.Meta.OriginDevice, &c.Item.ContentType, &c.Item.Title,
			&c.Item.ContentText, &c.Item.RichHTML, &c.Item.OCRText, &c.Item.ContentHash, &c.Item.SourceApp, &c.Item.SourceBundleID,
			&c.Item.MediaOriginalPath, &c.Item.MediaThumbPath, &c.Item.ImageWidth, &c.Item.ImageHeight, &created)
		c.Meta.UpdatedAt, c.CreatedAt = time.Unix(0, updated).UTC(), time.Unix(0, created).UTC()
		return c, err
	})
}

/**
 * DeleteConflict 删除一份冲突副本，并清理只被它引用的图片。
 */
func (r *SyncRepository) DeleteConflict(ctx context.Context, id int64) error {
	var released []string
	err := r.inTx(ctx, "delete sync conflict", func(tx *sql.Tx) error {
		var original, thumb string
		err := tx.QueryRowContext(ctx,
			`DELETE FROM sync_conflicts WHERE id = ? RETURNING media_original_path, media_thumb_path`, id).Scan(&original, &thumb)
		if errors.Is(err, sql.ErrNoRows) {
			return domain.ErrNotFound
		}
		released = []string{original, thumb}
		return err
	})
	if err != nil {
		return err
	}
	_, err = r.janitor.settle(context.WithoutCancel(ctx), released, false)
	return err
}

// ---------- 应用远端改动 ----------

/**
 * preparedTx 在事务内复用编译好的语句。合并一条记录要执行十余条语句，clip_items 上又挂有多个触发器，
 * 逐次编译占去首次同步的大部分时间。语句随事务结束由 database/sql 统一关闭。
 */
type preparedTx struct {
	*sql.Tx
	stmts map[string]*sql.Stmt
}

func (p *preparedTx) stmt(ctx context.Context, query string) (*sql.Stmt, error) {
	if s := p.stmts[query]; s != nil {
		return s, nil
	}
	s, err := p.Tx.PrepareContext(ctx, query)
	if err == nil {
		p.stmts[query] = s
	}
	return s, err
}

func (p *preparedTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	s, err := p.stmt(ctx, query)
	if err != nil {
		return nil, err
	}
	return s.ExecContext(ctx, args...)
}

func (p *preparedTx) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	s, err := p.stmt(ctx, query)
	if err != nil {
		return nil, err
	}
	return s.QueryContext(ctx, args...)
}

func (p *preparedTx) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	s, err := p.stmt(ctx, query)
	if err != nil {
		// 由直接查询给出同样的错误，*sql.Row 无法在包外构造。
		return p.Tx.QueryRowContext(ctx, query, args...)
	}
	return s.QueryRowContext(ctx, args...)
}

/**
 * SyncTx 为应用远端改动的事务句柄，期间的写入不会被标记为本地改动。
 */
type SyncTx struct {
	ctx      context.Context
	tx       *preparedTx
	media    *MediaStore
	saved    []string
	released []string
	/** pending 为写入记录的待上传标记。 */
	pending domain.SyncDirty
}

/**
 * ApplyRemote 应用来自 WebDAV 同步空间的改动，等同于以 domain.SyncTransportWebDAV 调用 ApplyRemoteVia。
 */
func (r *SyncRepository) ApplyRemote(ctx context.Context, fn func(tx *SyncTx) error) error {
	return r.ApplyRemoteVia(ctx, domain.SyncTransportWebDAV, fn)
}

/**
 * ApplyRemoteVia 在单个事务内应用一批远端改动，fn 返回错误时整体回滚。
 * 事务内标脏触发器停用，否则刚收到的内容会被当作本地改动再次上传，两台设备将无休止地互相推送。
 * fn 内只能使用 SyncTx：访问其他仓储会等待同一条数据库连接而死锁，MediaStore.SaveImage 也可能在等待持有该连接的清理任务。
 * 图片应在调用本方法之前落盘；回滚后调用方应使用 ClipRepository.DiscardMedia 撤回。
 * @param via 改动的来源。sync_dirty 记录的是相对 WebDAV 同步空间的待上传程度：来自该空间的改动已经在服务器上，
 * 写入后无需上传；经局域网收到的改动对该空间仍是新内容，必须标为待上传，否则切回 WebDAV 后其他设备收不到。
 */
func (r *SyncRepository) ApplyRemoteVia(ctx context.Context, via domain.SyncTransport, fn func(tx *SyncTx) error) error {
	pending := domain.SyncDirtyContent
	if via == domain.SyncTransportWebDAV {
		pending = domain.SyncClean
	}
	var st *SyncTx
	err := r.inTx(ctx, "apply remote changes", func(tx *sql.Tx) error {
		if err := setSyncState(ctx, tx, syncStateApplying, "1"); err != nil {
			return err
		}
		st = &SyncTx{ctx: ctx, tx: &preparedTx{Tx: tx, stmts: map[string]*sql.Stmt{}}, media: r.janitor.media, pending: pending}
		if err := fn(st); err != nil {
			return err
		}
		var err error
		if st.released, err = releaseMediaTx(ctx, tx, st.released); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM sync_state WHERE key = ?`, syncStateApplying)
		return err
	})
	if err != nil {
		return err
	}
	r.janitor.unlease(st.saved...)
	// 内容已经提交，文件删除失败会保留登记，由之后的清理重试，不应让引擎误以为本批没有应用。
	_, _ = r.janitor.settle(context.WithoutCancel(ctx), st.released, false)
	return nil
}

/**
 * Clip 按 UUID 读取本机条目，包含回收站中的条目，不存在时返回 domain.ErrNotFound。
 * 敏感凭证与密文行只返回标识和状态位，正文、摘要与媒体路径一律为空。
 */
func (t *SyncTx) Clip(uuid string) (*domain.SyncClip, error) {
	c, err := scanSyncClip(t.tx.QueryRowContext(t.ctx, selectSyncClipByUUID, uuid))
	if errors.Is(err, sql.ErrNoRows) || uuid == "" {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: read sync clip: %w", err)
	}
	return &c, nil
}

/**
 * ClipByHash 查找内容相同的可同步条目，用于合并两台设备各自采集的同一内容。
 */
func (t *SyncTx) ClipByHash(contentHash string) (*domain.SyncClip, error) {
	c, err := scanSyncClip(t.tx.QueryRowContext(t.ctx,
		selectSyncClipByHash, contentHash))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: read sync clip by hash: %w", err)
	}
	return &c, nil
}

/**
 * State 在事务内读取同步状态，不存在时返回空字符串。因果信息与游标必须和内容同事务更新，
 * 否则崩溃后会把已经合并过的改动误判为新的冲突。
 */
func (t *SyncTx) State(key string) (string, error) {
	var value string
	err := t.tx.QueryRowContext(t.ctx, `SELECT value FROM sync_state WHERE key = ?`, key).Scan(&value)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("storage: read sync state: %w", err)
	}
	return value, nil
}

/**
 * SetState 在事务内写入同步状态，保留键规则同 SyncRepository.SetState。
 */
func (t *SyncTx) SetState(key, value string) error {
	if reservedSyncStateKey(key) {
		return fmt.Errorf("%w: reserved or empty sync state key", domain.ErrInvalidArgument)
	}
	return setSyncState(t.ctx, t.tx, key, value)
}

/**
 * DeleteState 在事务内删除同步状态。
 */
func (t *SyncTx) DeleteState(key string) error { return deleteSyncState(t.ctx, t.tx, key) }

/**
 * StatesWithPrefix 在事务内返回键以 prefix 开头的全部同步状态。
 */
func (t *SyncTx) StatesWithPrefix(prefix string) (map[string]string, error) {
	return syncStatesWithPrefix(t.ctx, t.tx, prefix)
}

/**
 * OtherClipByHash 查找内容相同、标识不同的可同步条目，用于合并两台设备各自采集的同一内容。
 */
func (t *SyncTx) OtherClipByHash(contentHash, excludeUUID string) (*domain.SyncClip, error) {
	c, err := scanSyncClip(t.tx.QueryRowContext(t.ctx, selectSyncClip+` INDEXED BY idx_clip_items_hash
		WHERE c.content_hash = ? AND c.sync_uuid != ? AND `+clipSyncable("c")+`
		ORDER BY c.sync_uuid LIMIT 1`, contentHash, excludeUUID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: read sync clip by hash: %w", err)
	}
	return &c, nil
}

/**
 * RenameClip 把本机条目改用另一个同步标识，并为旧标识留下合并墓碑，旧标识下的冲突副本一并改归新标识。
 * 合并同一内容的两个标识时使用：直接删除再新建会让条目出现在回收站，也会让界面上持有的主键失效。
 * 目标标识已被占用时返回 domain.ErrInvalidArgument。
 */
func (t *SyncTx) RenameClip(from, to string, tomb domain.SyncTombstone) error {
	local, err := t.Clip(from)
	if err != nil {
		return err
	}
	if local.Item.IsSecret || local.Item.IsEncrypted {
		return domain.ErrEncryptedItemImmutable
	}
	if _, err := t.Clip(to); err == nil || to == "" {
		return fmt.Errorf("%w: sync uuid already in use", domain.ErrInvalidArgument)
	} else if !errors.Is(err, domain.ErrNotFound) {
		return err
	}
	if _, err := t.tx.ExecContext(t.ctx, `UPDATE clip_items SET sync_uuid = ? WHERE id = ?`, to, local.Item.ID); err != nil {
		return fmt.Errorf("storage: rename sync clip: %w", err)
	}
	tomb.UUID = from
	return t.absorb(tomb, to)
}

/**
 * MergeClip 应用一次标识合并：tomb 所指的条目移入回收站，它的内容由 into 代表。
 */
func (t *SyncTx) MergeClip(tomb domain.SyncTombstone, into string) error {
	if into == "" || into == tomb.UUID {
		return fmt.Errorf("%w: invalid merge target", domain.ErrInvalidArgument)
	}
	if err := t.DeleteClip(tomb); err != nil {
		return err
	}
	return t.absorb(tomb, into)
}

/**
 * absorb 写入合并墓碑，并把旧标识下的冲突副本改归保留下来的标识。副本是明文，随条目移入私密分组而清除时按标识查找，
 * 留在旧标识下就再也清不掉，界面上也会失去归属。
 */
func (t *SyncTx) absorb(tomb domain.SyncTombstone, into string) error {
	if err := t.putTombstone(domain.SyncEntityClip, tomb, into); err != nil {
		return err
	}
	if _, err := t.tx.ExecContext(t.ctx, `UPDATE sync_conflicts SET sync_uuid = ? WHERE sync_uuid = ?`, into, tomb.UUID); err != nil {
		return fmt.Errorf("storage: move sync conflicts: %w", err)
	}
	return nil
}

/**
 * TouchClip 把最近复制时间推进到 at，较早的时间忽略。不改变版本，也不会清除待上传标记：
 * 本机尚未上传的改动如果因此被当作已同步，就再也不会发出去。来自局域网的新时间另记一次轻量标记。
 */
func (t *SyncTx) TouchClip(uuid string, at time.Time) error {
	if _, err := t.tx.ExecContext(t.ctx,
		touchClipSQL,
		at.UTC().UnixNano(), t.pending != domain.SyncClean, uuid, at.UTC().UnixNano()); err != nil {
		return fmt.Errorf("storage: touch sync clip: %w", err)
	}
	return nil
}

/**
 * MarkDirty 把合并过程中由本机产生的新版本重新标记为待上传，其他设备才能得到相同结果。
 */
func (t *SyncTx) MarkDirty(entity domain.SyncEntity, uuid string, tombstone bool) error {
	query, args := markClipDirtySQL, []any{uuid}
	switch {
	case !entity.Valid():
		return fmt.Errorf("%w: invalid sync entity", domain.ErrInvalidArgument)
	case tombstone:
		query, args = `UPDATE sync_tombstones SET sync_dirty = 1 WHERE entity = ? AND sync_uuid = ?`, []any{string(entity), uuid}
	case entity == domain.SyncEntityPinboard:
		query = `UPDATE pinboards SET sync_dirty = 1 WHERE sync_uuid = ? AND is_encrypted = 0`
	}
	if _, err := t.tx.ExecContext(t.ctx, query, args...); err != nil {
		return fmt.Errorf("storage: mark sync record dirty: %w", err)
	}
	return nil
}

/**
 * PutClip 以远端内容新增或覆盖条目并重建全文索引，返回本地主键。回收站中的条目会恢复可见，对应墓碑同时撤销。
 * 版本取舍由调用方决定，本方法直接写入给定的同步元数据。
 * 目标分组不存在或在本机是私密分组时，条目落在无分组中，不会因此被加密或丢弃。
 * @returns 内容敏感或已加密、或本机对应条目是敏感凭证与密文行时返回 domain.ErrEncryptedItemImmutable。
 */
func (t *SyncTx) PutClip(c domain.SyncClip) (int64, error) {
	item := c.Item
	if c.Meta.UUID == "" || c.Meta.Version <= 0 || !item.ContentType.Valid() || strings.TrimSpace(item.ContentHash) == "" {
		return 0, fmt.Errorf("%w: incomplete remote clip", domain.ErrInvalidArgument)
	}
	if !item.SourceType.Valid() {
		item.SourceType = domain.SourceTypeSystemCopy
	}
	if item.IsSecret || item.IsEncrypted || len(item.EncryptedPayload) > 0 || item.ContentType == domain.ContentTypeSecret {
		return 0, domain.ErrEncryptedItemImmutable
	}
	local, err := t.Clip(c.Meta.UUID)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return 0, err
	}
	if local != nil && (local.Item.IsSecret || local.Item.IsEncrypted) {
		return 0, domain.ErrEncryptedItemImmutable
	}
	t.saved = append(t.saved, item.MediaOriginalPath, item.MediaThumbPath)
	t.media.adopt(&item.MediaOriginalPath, &item.MediaThumbPath)

	var id int64
	if local == nil {
		if err := t.tx.QueryRowContext(t.ctx,
			`INSERT INTO clip_items (content_type, content_hash, created_at, last_copied_at, sync_uuid) VALUES (?, ?, ?, ?, ?) RETURNING id`,
			string(item.ContentType), item.ContentHash, item.CreatedAt.UTC().UnixNano(), item.LastCopiedAt.UTC().UnixNano(), c.Meta.UUID,
		).Scan(&id); err != nil {
			return 0, fmt.Errorf("storage: insert remote clip: %w", err)
		}
	} else {
		id = local.Item.ID
		t.released = append(t.released, local.Item.MediaOriginalPath, local.Item.MediaThumbPath)
	}
	if _, err := t.tx.ExecContext(t.ctx, `
		UPDATE clip_items SET
			content_type = ?, title = ?, content_text = ?, rich_html = ?, content_hash = ?,
			source_app = ?, source_bundle_id = ?, source_type = ?, context_app = ?, context_bundle_id = ?,
			media_original_path = ?, media_thumb_path = ?, image_width = ?, image_height = ?,
			byte_size = ?, char_count = ?, ocr_text = ?, is_pinned = ?,
			pinboard_id = (SELECT id FROM pinboards WHERE sync_uuid = ? AND sync_uuid != '' AND is_encrypted = 0),
			deleted_at = NULL, created_at = ?, last_copied_at = ?,
			sync_version = ?, sync_updated_at = ?, sync_origin_device = ?, sync_dirty = ?
		WHERE id = ?`,
		string(item.ContentType), item.Title, item.ContentText, item.RichHTML, item.ContentHash,
		item.SourceApp, item.SourceBundleID, string(item.SourceType), item.ContextApp, item.ContextBundleID,
		item.MediaOriginalPath, item.MediaThumbPath, item.ImageWidth, item.ImageHeight,
		item.ByteSize, item.CharCount, item.OCRText, boolToInt(item.IsPinned),
		c.PinboardUUID,
		item.CreatedAt.UTC().UnixNano(), item.LastCopiedAt.UTC().UnixNano(),
		c.Meta.Version, c.Meta.UpdatedAt.UTC().UnixNano(), c.Meta.OriginDevice, t.pending, id,
	); err != nil {
		return 0, fmt.Errorf("storage: write remote clip: %w", err)
	}
	if err := upsertFTSTx(t.ctx, t.tx.Tx, id, item.Title, item.ContentText, item.OCRText, item.SourceApp); err != nil {
		return 0, err
	}
	return id, t.dropTombstone(domain.SyncEntityClip, c.Meta.UUID)
}

/**
 * DeleteClip 应用远端删除：本机条目移入回收站，用户在保留期内仍可找回，并记录墓碑。
 * 本机没有该条目时只记录墓碑。敏感凭证与密文行不受远端影响，返回 domain.ErrEncryptedItemImmutable。
 */
func (t *SyncTx) DeleteClip(tomb domain.SyncTombstone) error {
	local, err := t.Clip(tomb.UUID)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return err
	}
	if local != nil {
		if local.Item.IsSecret || local.Item.IsEncrypted {
			return domain.ErrEncryptedItemImmutable
		}
		// 回收站按移入时间计算保留期，使用本机当前时间，晚到的删除才不会立即被彻底清除。
		if _, err := t.tx.ExecContext(t.ctx, `
			UPDATE clip_items SET deleted_at = COALESCE(deleted_at, ?),
				sync_version = ?, sync_updated_at = ?, sync_origin_device = ?, sync_dirty = 0
			WHERE id = ?`,
			time.Now().UTC().UnixNano(), tomb.Version, tomb.DeletedAt.UTC().UnixNano(), tomb.OriginDevice, local.Item.ID,
		); err != nil {
			return fmt.Errorf("storage: apply remote clip deletion: %w", err)
		}
	}
	return t.putTombstone(domain.SyncEntityClip, tomb, "")
}

/**
 * Pinboard 按 UUID 读取本机分组，不存在时返回 domain.ErrNotFound。私密分组只返回标识与加密标记。
 */
func (t *SyncTx) Pinboard(uuid string) (*domain.SyncPinboard, error) {
	b, err := scanSyncPinboard(t.tx.QueryRowContext(t.ctx, selectSyncPinboard+` WHERE sync_uuid = ?`, uuid))
	if errors.Is(err, sql.ErrNoRows) || uuid == "" {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: read sync pinboard: %w", err)
	}
	return &b, nil
}

/**
 * PinboardClips 返回归入该分组的可同步条目的元数据，不含内容。
 */
func (t *SyncTx) PinboardClips(uuid string) ([]domain.SyncMeta, error) {
	rows, err := t.tx.QueryContext(t.ctx, `SELECT `+syncMetaColumns+` FROM clip_items
		WHERE pinboard_id = (SELECT id FROM pinboards WHERE sync_uuid = ? AND sync_uuid != '') AND sync_uuid != '' AND `+clipSyncable("clip_items"), uuid)
	if err != nil {
		return nil, fmt.Errorf("storage: list pinboard clips: %w", err)
	}
	return collectRows(rows, func(s rowScanner) (domain.SyncMeta, error) {
		var m domain.SyncMeta
		var at int64
		err := s.Scan(&m.UUID, &m.Version, &at, &m.OriginDevice, &m.Dirty)
		m.UpdatedAt = time.Unix(0, at).UTC()
		return m, err
	})
}

/**
 * PutPinboard 以远端内容新增或覆盖普通分组，返回本地主键。
 * 系统分组由各设备自行预置，只接受对已有系统分组的修改，不会据此新建。
 */
func (t *SyncTx) PutPinboard(b domain.SyncPinboard) (int64, error) {
	board := b.Board
	if b.Meta.UUID == "" || strings.TrimSpace(board.Name) == "" {
		return 0, fmt.Errorf("%w: incomplete remote pinboard", domain.ErrInvalidArgument)
	}
	if board.IsEncrypted {
		return 0, domain.ErrEncryptedItemImmutable
	}
	local, err := t.Pinboard(b.Meta.UUID)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return 0, err
	}
	now := time.Now().UTC().UnixNano()
	var id int64
	switch {
	case local != nil && local.Board.IsEncrypted:
		return 0, domain.ErrEncryptedItemImmutable
	case local != nil:
		id = local.Board.ID
	case board.IsSystem:
		return 0, domain.ErrNotFound
	default:
		created := now
		if !board.CreatedAt.IsZero() {
			created = board.CreatedAt.UTC().UnixNano()
		}
		if err := t.tx.QueryRowContext(t.ctx,
			`INSERT INTO pinboards (name, created_at, updated_at, sync_uuid) VALUES (?, ?, ?, ?) RETURNING id`,
			board.Name, created, now, b.Meta.UUID).Scan(&id); err != nil {
			return 0, fmt.Errorf("storage: insert remote pinboard: %w", err)
		}
	}
	if _, err := t.tx.ExecContext(t.ctx, `
		UPDATE pinboards SET
			name = ?, color_token = ?, sort_order = ?, smart_rule_json = ?, smart_rule_version = ?, auto_apply_enabled = ?, updated_at = ?,
			sync_version = ?, sync_updated_at = ?, sync_origin_device = ?, sync_dirty = ?
		WHERE id = ?`,
		strings.TrimSpace(board.Name), board.ColorToken, board.SortOrder, board.SmartRuleJSON, board.SmartRuleVersion,
		boolToInt(board.AutoApplyEnabled), now,
		b.Meta.Version, b.Meta.UpdatedAt.UTC().UnixNano(), b.Meta.OriginDevice, t.pending, id,
	); err != nil {
		return 0, fmt.Errorf("storage: write remote pinboard: %w", err)
	}
	return id, t.dropTombstone(domain.SyncEntityPinboard, b.Meta.UUID)
}

/**
 * DeletePinboard 应用远端的分组删除，组内条目保留并移出分组；随分组一起删除的条目另有各自的墓碑。
 */
func (t *SyncTx) DeletePinboard(tomb domain.SyncTombstone) error {
	local, err := t.Pinboard(tomb.UUID)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return err
	}
	if local != nil {
		if local.Board.IsSystem {
			return domain.ErrSystemPinboardProtected
		}
		if local.Board.IsEncrypted {
			return domain.ErrEncryptedItemImmutable
		}
		if _, err := t.tx.ExecContext(t.ctx, `DELETE FROM pinboards WHERE id = ?`, local.Board.ID); err != nil {
			return fmt.Errorf("storage: apply remote pinboard deletion: %w", err)
		}
	}
	return t.putTombstone(domain.SyncEntityPinboard, tomb, "")
}

/**
 * Tombstone 读取本机记录的墓碑，不存在时返回 domain.ErrNotFound。
 */
func (t *SyncTx) Tombstone(entity domain.SyncEntity, uuid string) (*Tombstone, error) {
	tomb, err := scanTombstone(t.tx.QueryRowContext(t.ctx,
		selectTombstone+` WHERE entity = ? AND sync_uuid = ?`, string(entity), uuid))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: read tombstone: %w", err)
	}
	return &tomb, nil
}

/**
 * AddConflict 保存合并时落败一方的完整内容并回填主键。
 * 敏感与加密内容、以及本机对应条目已是敏感凭证或密文行时拒绝写入，返回 domain.ErrEncryptedItemImmutable，
 * 否则冲突表会成为私密内容的明文副本。
 */
func (t *SyncTx) AddConflict(c *domain.SyncConflict) error {
	if c == nil || c.Meta.UUID == "" || !c.Item.ContentType.Valid() || strings.TrimSpace(c.Item.ContentHash) == "" {
		return fmt.Errorf("%w: incomplete sync conflict", domain.ErrInvalidArgument)
	}
	item := &c.Item
	if item.IsSecret || item.IsEncrypted || len(item.EncryptedPayload) > 0 || item.ContentType == domain.ContentTypeSecret {
		return domain.ErrEncryptedItemImmutable
	}
	// 以内容摘要再次核对：同一内容可能以另一个标识作为敏感凭证保存在本机。
	var private int
	if err := t.tx.QueryRowContext(t.ctx, `
		SELECT EXISTS(SELECT 1 FROM clip_items WHERE sync_uuid = ? AND sync_uuid != '' AND (is_secret != 0 OR is_encrypted != 0))
			OR EXISTS(SELECT 1 FROM clip_items WHERE content_hash = ? AND is_secret != 0)`,
		c.Meta.UUID, item.ContentHash).Scan(&private); err != nil {
		return fmt.Errorf("storage: inspect conflict target: %w", err)
	}
	if private != 0 {
		return domain.ErrEncryptedItemImmutable
	}
	t.saved = append(t.saved, item.MediaOriginalPath, item.MediaThumbPath)
	t.media.adopt(&item.MediaOriginalPath, &item.MediaThumbPath)
	if c.CreatedAt.IsZero() {
		c.CreatedAt = time.Now().UTC()
	}
	if err := t.tx.QueryRowContext(t.ctx, `
		INSERT INTO sync_conflicts (
			sync_uuid, sync_version, sync_updated_at, origin_device, content_type, title, content_text, rich_html, ocr_text,
			content_hash, source_app, source_bundle_id, media_original_path, media_thumb_path, image_width, image_height, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
		c.Meta.UUID, c.Meta.Version, c.Meta.UpdatedAt.UTC().UnixNano(), c.Meta.OriginDevice, string(item.ContentType), item.Title,
		item.ContentText, item.RichHTML, item.OCRText, item.ContentHash, item.SourceApp, item.SourceBundleID,
		item.MediaOriginalPath, item.MediaThumbPath, item.ImageWidth, item.ImageHeight, c.CreatedAt.UTC().UnixNano(),
	).Scan(&c.ID); err != nil {
		return fmt.Errorf("storage: save sync conflict: %w", err)
	}
	return nil
}

func (t *SyncTx) putTombstone(entity domain.SyncEntity, tomb domain.SyncTombstone, mergedInto string) error {
	if tomb.UUID == "" || tomb.Version <= 0 {
		return fmt.Errorf("%w: incomplete tombstone", domain.ErrInvalidArgument)
	}
	if _, err := t.tx.ExecContext(t.ctx, `
		INSERT INTO sync_tombstones (entity, sync_uuid, sync_version, deleted_at, origin_device, merged_into, sync_dirty)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (entity, sync_uuid) DO UPDATE SET
			sync_version = excluded.sync_version, deleted_at = excluded.deleted_at,
			origin_device = excluded.origin_device, merged_into = excluded.merged_into, sync_dirty = excluded.sync_dirty
	`, string(entity), tomb.UUID, tomb.Version, tomb.DeletedAt.UTC().UnixNano(), tomb.OriginDevice, mergedInto, t.pending); err != nil {
		return fmt.Errorf("storage: save tombstone: %w", err)
	}
	return nil
}

func (t *SyncTx) dropTombstone(entity domain.SyncEntity, uuid string) error {
	if _, err := t.tx.ExecContext(t.ctx, `DELETE FROM sync_tombstones WHERE entity = ? AND sync_uuid = ?`, string(entity), uuid); err != nil {
		return fmt.Errorf("storage: revoke tombstone: %w", err)
	}
	return nil
}

// ---------- 设备标识 ----------

/**
 * SyncRecord 为一条带同步元数据的记录，不含任何内容。Tombstone 为 true 时 Meta 取自墓碑。
 */
type SyncRecord struct {
	Entity    domain.SyncEntity
	Tombstone bool
	Meta      domain.SyncMeta
}

/**
 * Records 返回全部参与同步的记录的元数据。已经由墓碑代表的回收站条目只返回墓碑。
 */
func (t *SyncTx) Records() ([]SyncRecord, error) {
	var out []SyncRecord
	for _, q := range []struct {
		entity domain.SyncEntity
		tomb   bool
		query  string
	}{
		{domain.SyncEntityClip, false, `SELECT '` + string(domain.SyncEntityClip) + `', ` + syncMetaColumns + ` FROM clip_items
			WHERE sync_uuid != '' AND ` + clipSyncable("clip_items")},
		{domain.SyncEntityPinboard, false, `SELECT '` + string(domain.SyncEntityPinboard) + `', ` + syncMetaColumns + ` FROM pinboards
			WHERE sync_uuid != '' AND sync_version > 0 AND is_encrypted = 0`},
		{"", true, `SELECT entity, sync_uuid, sync_version, deleted_at, origin_device, sync_dirty FROM sync_tombstones`},
	} {
		rows, err := t.tx.QueryContext(t.ctx, q.query)
		if err != nil {
			return nil, fmt.Errorf("storage: list sync records: %w", err)
		}
		list, err := collectRows(rows, func(s rowScanner) (SyncRecord, error) {
			r := SyncRecord{Tombstone: q.tomb}
			var at int64
			err := s.Scan(&r.Entity, &r.Meta.UUID, &r.Meta.Version, &at, &r.Meta.OriginDevice, &r.Meta.Dirty)
			r.Meta.UpdatedAt = time.Unix(0, at).UTC()
			return r, err
		})
		if err != nil {
			return nil, err
		}
		out = append(out, list...)
	}
	return out, nil
}

/**
 * RenewDeviceID 生成并启用新的设备标识，之后的本地改动都以它署名。已有记录的署名不变，由调用方按需用 Reassign 更正。
 */
func (t *SyncTx) RenewDeviceID() (string, error) {
	id, err := newSyncUUID()
	if err != nil {
		return "", err
	}
	return id, setSyncState(t.ctx, t.tx, syncStateDeviceID, id)
}

/**
 * Reassign 把一条记录当前版本的署名改为 device，内容、时间、版本与待上传标记都不变。
 */
func (t *SyncTx) Reassign(r SyncRecord, device string) error {
	query, args := `UPDATE clip_items SET sync_origin_device = ? WHERE sync_uuid = ? AND sync_uuid != ''`, []any{device, r.Meta.UUID}
	switch {
	case r.Tombstone:
		query, args = `UPDATE sync_tombstones SET origin_device = ? WHERE sync_uuid = ? AND entity = ?`, append(args, string(r.Entity))
	case r.Entity == domain.SyncEntityPinboard:
		query = `UPDATE pinboards SET sync_origin_device = ? WHERE sync_uuid = ? AND sync_uuid != ''`
	}
	if _, err := t.tx.ExecContext(t.ctx, query, args...); err != nil {
		return fmt.Errorf("storage: reassign sync record: %w", err)
	}
	return nil
}

// ---------- 行映射 ----------

const selectSyncClip = selectClipColumnsAliased + `,
	c.sync_uuid, c.sync_version, c.sync_updated_at, c.sync_origin_device, c.sync_dirty,
	COALESCE((SELECT p.sync_uuid FROM pinboards p WHERE p.id = c.pinboard_id AND p.is_encrypted = 0), '')
	FROM clip_items c`

/** selectSyncClipByHash 指定哈希索引的原因见 selectClipByHash。 */
const selectSyncClipByHash = selectSyncClip + ` INDEXED BY idx_clip_items_hash
	WHERE c.content_hash = ? AND c.deleted_at IS NULL AND c.is_secret = 0 AND c.is_encrypted = 0
	ORDER BY c.last_copied_at DESC, c.id DESC LIMIT 1`

/**
 * 按 sync_uuid 读写 clip_items 的语句都带有 sync_uuid != ''：唯一索引是部分索引，
 * 缺少该条件时规划器无法使用它，万条历史的首次同步会变成逐条全表扫描。
 */
const selectSyncClipByUUID = selectSyncClip + ` WHERE c.sync_uuid = ? AND c.sync_uuid != ''`

const markClipCleanSQL = `UPDATE clip_items SET sync_dirty = 0
	WHERE sync_uuid = ? AND sync_uuid != '' AND sync_version = ? AND last_copied_at = ?`

var (
	touchClipSQL = `UPDATE clip_items SET last_copied_at = ?, sync_dirty = CASE WHEN ? AND sync_dirty = 0 THEN 2 ELSE sync_dirty END
		WHERE sync_uuid = ? AND sync_uuid != '' AND last_copied_at < ? AND ` + clipSyncable("clip_items")
	markClipDirtySQL = `UPDATE clip_items SET sync_dirty = 1
		WHERE sync_uuid = ? AND sync_uuid != '' AND ` + clipSyncable("clip_items")
)

const selectSyncPinboard = `
	SELECT id, name, color_token, sort_order, is_system, smart_rule_json, smart_rule_version, auto_apply_enabled,
		is_encrypted, vault_id, created_at, updated_at, ` + syncMetaColumns + `
	FROM pinboards`

const selectTombstone = `SELECT entity, sync_uuid, sync_version, deleted_at, origin_device, merged_into, sync_dirty FROM sync_tombstones`

/**
 * extraColumns 让既有的行扫描函数继续负责前面的列，把附加列交给 extra。
 */
type extraColumns struct {
	rowScanner
	extra []any
}

func (s extraColumns) Scan(dest ...any) error {
	return s.rowScanner.Scan(append(dest, s.extra...)...)
}

func scanSyncClip(s rowScanner) (domain.SyncClip, error) {
	var c domain.SyncClip
	var updated int64
	item, err := scanClipItem(extraColumns{s, []any{
		&c.Meta.UUID, &c.Meta.Version, &updated, &c.Meta.OriginDevice, &c.Meta.Dirty, &c.PinboardUUID,
	}})
	if err != nil {
		return c, err
	}
	c.Meta.UpdatedAt = time.Unix(0, updated).UTC()
	if item.IsSecret || item.IsEncrypted {
		item = domain.ClipItem{
			ID: item.ID, ContentType: item.ContentType, IsSecret: item.IsSecret, IsEncrypted: item.IsEncrypted,
			DeletedAt: item.DeletedAt, CreatedAt: item.CreatedAt, LastCopiedAt: item.LastCopiedAt,
		}
	}
	c.Item = item
	return c, nil
}

func scanSyncPinboard(s rowScanner) (domain.SyncPinboard, error) {
	var b domain.SyncPinboard
	var updated int64
	board, err := scanPinboard(extraColumns{s, []any{
		&b.Meta.UUID, &b.Meta.Version, &updated, &b.Meta.OriginDevice, &b.Meta.Dirty,
	}})
	if err != nil {
		return b, err
	}
	b.Meta.UpdatedAt = time.Unix(0, updated).UTC()
	if board.IsEncrypted {
		board = domain.Pinboard{ID: board.ID, IsSystem: board.IsSystem, IsEncrypted: true}
	}
	b.Board = board
	return b, nil
}

func scanTombstone(s rowScanner) (Tombstone, error) {
	var t Tombstone
	var deleted int64
	err := s.Scan(&t.Entity, &t.UUID, &t.Version, &deleted, &t.OriginDevice, &t.MergedInto, &t.Dirty)
	t.DeletedAt = time.Unix(0, deleted).UTC()
	return t, err
}

/**
 * collectRows 读取并关闭整个结果集。
 */
func collectRows[T any](rows *sql.Rows, scan func(rowScanner) (T, error)) ([]T, error) {
	defer rows.Close()
	out := make([]T, 0)
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan row: %w", err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: iterate rows: %w", err)
	}
	return out, nil
}
