package storage

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/**
 * TestSyncEngineHelpers 覆盖同步引擎使用的辅助接口：按标识读取、改名合并、复制时间推进、重新标脏与按前缀读取状态。
 */
func TestSyncEngineHelpers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := openTestStore(t)
	repo, sync := store.Clips(), store.Sync()
	visible, trashed, secret := testText("visible"), testText("trashed"), testText("secret")
	secret.IsSecret = true
	sealed := testText("sealed")
	for _, it := range []*domain.ClipItem{visible, trashed, secret, sealed} {
		must(t, repo.Create(ctx, it))
	}
	must(t, repo.SoftDelete(ctx, []int64{trashed.ID}, time.Now()))
	board, _ := newGuardVault(t, store, "私密")
	sealWithPlaceholder(t, store, board.ID, sealed)
	uuid := func(it *domain.ClipItem) string { return readSync(t, store.DB(), "clip_items", it.ID).uuid }

	if c, err := sync.Clip(ctx, uuid(visible)); err != nil || c.Item.ContentText != "visible" {
		t.Fatalf("可同步条目: %+v %v", c, err)
	}
	for name, id := range map[string]string{"回收站": uuid(trashed), "敏感": uuid(secret), "密文": uuid(sealed), "空": "", "不存在": "nope"} {
		if _, err := sync.Clip(ctx, id); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("%s条目不应返回: %v", name, err)
		}
	}

	clearDirty(t, store)
	id, taken, sealedID, renamed := uuid(visible), uuid(trashed), uuid(sealed), "99999999-0000-4000-8000-000000000001"
	hash := visible.ContentHash
	tomb := domain.SyncTombstone{Version: 5, DeletedAt: time.Unix(9, 0), OriginDevice: "d"}
	later := time.Now().Add(time.Hour).UTC()
	must(t, sync.ApplyRemote(ctx, func(tx *SyncTx) error {
		if err := tx.RenameClip(id, taken, tomb); !errors.Is(err, domain.ErrInvalidArgument) {
			t.Errorf("目标标识已占用: %v", err)
		}
		if err := tx.RenameClip(sealedID, renamed, tomb); !errors.Is(err, domain.ErrEncryptedItemImmutable) {
			t.Errorf("密文行不得改名: %v", err)
		}
		if _, err := tx.OtherClipByHash(hash, id); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("不应返回自身: %v", err)
		}
		must(t, tx.RenameClip(id, renamed, tomb))
		if c, err := tx.OtherClipByHash(hash, id); err != nil || c.Meta.UUID != renamed {
			t.Errorf("应按内容找到另一标识: %+v %v", c, err)
		}
		must(t, tx.TouchClip(renamed, later))
		must(t, tx.TouchClip(renamed, later.Add(-2*time.Hour)))
		must(t, tx.TouchClip(sealedID, later))
		must(t, tx.SetState("p/1", "a"))
		must(t, tx.SetState("p/2", "b"))
		must(t, tx.SetState("p0", "c"))
		must(t, tx.DeleteState("p/2"))
		if v, err := tx.State("p/2"); err != nil || v != "" {
			t.Errorf("删除后应为空: %q %v", v, err)
		}
		for _, key := range []string{"", syncStateDeviceID, syncStateApplying} {
			if tx.SetState(key, "x") == nil || tx.DeleteState(key) == nil {
				t.Errorf("保留键 %q 不应可改", key)
			}
		}
		return nil
	}))
	row := readSync(t, store.DB(), "clip_items", visible.ID)
	if row.uuid != renamed || row.dirty != 0 || tombstoneVersion(t, store.DB(), domain.SyncEntityClip, id) != 5 {
		t.Errorf("改名结果: %+v", row)
	}
	if it, err := repo.GetByID(ctx, visible.ID); err != nil || !it.LastCopiedAt.Equal(later.Truncate(0)) || it.DeletedAt != nil {
		t.Errorf("复制时间应只向后推进: %+v %v", it, err)
	}
	if it, err := repo.GetByID(ctx, sealed.ID); err != nil || it.LastCopiedAt.Equal(later) {
		t.Errorf("密文行不受影响: %v", err)
	}
	if n, _ := repo.CountTrash(ctx); n != 1 {
		t.Errorf("改名不应产生回收站条目: %d", n)
	}
	if states, err := sync.StatesWithPrefix(ctx, "p/"); err != nil || len(states) != 1 || states["p/1"] != "a" {
		t.Errorf("按前缀读取: %v %v", states, err)
	}

	must(t, sync.ApplyRemote(ctx, func(tx *SyncTx) error {
		must(t, tx.MarkDirty(domain.SyncEntityClip, renamed, false))
		must(t, tx.MarkDirty(domain.SyncEntityClip, id, true))
		return tx.MarkDirty(domain.SyncEntityClip, sealedID, false)
	}))
	if readSync(t, store.DB(), "clip_items", visible.ID).dirty != 1 || readSync(t, store.DB(), "clip_items", sealed.ID).dirty != 0 {
		t.Error("只有可同步条目能重新标脏")
	}
	if tombs, err := sync.ListTombstones(ctx, true, 0); err != nil || len(tombs) != 1 || tombs[0].UUID != id {
		t.Errorf("墓碑应重新待上传: %+v %v", tombs, err)
	}
}

/**
 * TestApplyViaLANStaysPending 验证经局域网写入的条目、分组、复制时间与墓碑仍待上传到 WebDAV，
 * 待上传的内容改动不会被降级；来自 WebDAV 的则不需要再上传。
 */
func TestApplyViaLANStaysPending(t *testing.T) {
	ctx := context.Background()
	for via, want := range map[domain.SyncTransport]int{domain.SyncTransportLAN: 1, domain.SyncTransportWebDAV: 0} {
		store := openTestStore(t)
		sync, db := store.Sync(), store.DB()
		local := testText("local")
		must(t, store.Clips().Create(ctx, local))
		clearDirty(t, store)
		at := time.Now().UTC()
		meta := func(n byte) domain.SyncMeta {
			return domain.SyncMeta{UUID: "00000000-0000-4000-8000-00000000000" + string('0'+n), Version: 2, UpdatedAt: at, OriginDevice: "peer"}
		}
		var clip, board int64
		must(t, sync.ApplyRemoteVia(ctx, via, func(tx *SyncTx) (err error) {
			if board, err = tx.PutPinboard(domain.SyncPinboard{Meta: meta(1), Board: domain.Pinboard{Name: "远端"}}); err != nil {
				return err
			}
			item := testText("remote")
			item.CreatedAt, item.LastCopiedAt = at, at
			if clip, err = tx.PutClip(domain.SyncClip{Meta: meta(2), Item: *item}); err != nil {
				return err
			}
			if err := tx.DeleteClip(domain.SyncTombstone{UUID: meta(3).UUID, Version: 2, DeletedAt: at}); err != nil {
				return err
			}
			return tx.TouchClip(readUUID(t, tx, local.ID), at.Add(time.Hour))
		}))
		if got := readSync(t, db, "clip_items", clip).dirty; got != want {
			t.Errorf("%s 条目待上传标记 = %d", via, got)
		}
		if got := readSync(t, db, "pinboards", board).dirty; got != want {
			t.Errorf("%s 分组待上传标记 = %d", via, got)
		}
		if got := readSync(t, db, "clip_items", local.ID).dirty; got != want*int(domain.SyncDirtyTouch) {
			t.Errorf("%s 复制时间待上传标记 = %d", via, got)
		}
		if tombs, err := sync.ListTombstones(ctx, true, 0); err != nil || len(tombs) != want {
			t.Errorf("%s 墓碑待上传 %d 条 %v", via, len(tombs), err)
		}
		must(t, sync.ApplyRemoteVia(ctx, domain.SyncTransportLAN, func(tx *SyncTx) error {
			must(t, tx.MarkDirty(domain.SyncEntityClip, meta(2).UUID, false))
			return tx.TouchClip(meta(2).UUID, at.Add(time.Hour))
		}))
		if got := readSync(t, db, "clip_items", clip).dirty; got != int(domain.SyncDirtyContent) {
			t.Errorf("内容改动不应降级为轻量标记: %d", got)
		}
	}
}

func readUUID(t *testing.T, tx *SyncTx, id int64) string {
	t.Helper()
	var uuid string
	must(t, tx.tx.QueryRowContext(tx.ctx, `SELECT sync_uuid FROM clip_items WHERE id = ?`, id).Scan(&uuid))
	return uuid
}

/**
 * TestTombstoneFollowsKnownCopies 验证墓碑晚于本机见过的每一次复制，包括随后被改小的时间；恢复又晚于墓碑；
 * 用户删除会清除此前的合并标记。
 */
func TestTombstoneFollowsKnownCopies(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t)
	repo, sync, db := store.Clips(), store.Sync(), store.DB()
	item := testText("skewed")
	must(t, repo.Create(ctx, item))
	uuid := readSync(t, db, "clip_items", item.ID).uuid
	ahead := time.Now().Add(6 * time.Hour).UTC()
	must(t, sync.ApplyRemote(ctx, func(tx *SyncTx) error { return tx.TouchClip(uuid, ahead) }))
	again := *item
	again.LastCopiedAt = time.Now()
	if _, err := repo.UpsertByHash(ctx, &again); err != nil {
		t.Fatal(err)
	}
	must(t, repo.SoftDelete(ctx, []int64{item.ID}, time.Now()))
	tombs, err := sync.ListTombstones(ctx, true, 0)
	if err != nil || len(tombs) != 1 || !tombs[0].DeletedAt.After(ahead) || tombs[0].MergedInto != "" {
		t.Fatalf("墓碑应晚于已知的复制时间 %v: %+v %v", ahead, tombs, err)
	}
	must(t, repo.Restore(ctx, []int64{item.ID}))
	if got := readSync(t, db, "clip_items", item.ID); got.updated <= tombs[0].DeletedAt.UnixNano() {
		t.Errorf("恢复应晚于墓碑: %d", got.updated)
	}

	must(t, sync.ApplyRemote(ctx, func(tx *SyncTx) error {
		if err := tx.MergeClip(domain.SyncTombstone{UUID: uuid, Version: 9, DeletedAt: time.Now()}, uuid); !errors.Is(err, domain.ErrInvalidArgument) {
			t.Errorf("不能合并到自身: %v", err)
		}
		must(t, tx.AddConflict(&domain.SyncConflict{Meta: domain.SyncMeta{UUID: uuid, Version: 1}, Item: *testText("loser")}))
		return tx.MergeClip(domain.SyncTombstone{UUID: uuid, Version: 9, DeletedAt: time.Now()}, "keeper")
	}))
	if list, err := sync.ListConflicts(ctx, 0); err != nil || len(list) != 1 || list[0].Meta.UUID != "keeper" {
		t.Errorf("冲突副本应改归保留方: %+v %v", list, err)
	}
	must(t, repo.Restore(ctx, []int64{item.ID}))
	must(t, repo.SoftDelete(ctx, []int64{item.ID}, time.Now()))
	if tombs, err := sync.ListTombstones(ctx, false, 0); err != nil || len(tombs) != 1 || tombs[0].MergedInto != "" {
		t.Errorf("用户删除不应沿用合并标记: %+v %v", tombs, err)
	}
}

/**
 * TestSyncUUIDLookupsUseIndex 防止按同步标识的读写退化为全表扫描：首次同步会逐条执行它们，
 * 万条历史会多花数十秒，且全程占用唯一的数据库连接。
 */
func TestSyncUUIDLookupsUseIndex(t *testing.T) {
	t.Parallel()
	store := openTestStore(t)
	for _, query := range []string{selectSyncClipByUUID, markClipCleanSQL, touchClipSQL, markClipDirtySQL} {
		args := make([]any, strings.Count(query, "?"))
		for i := range args {
			args[i] = 1
		}
		rows, err := store.DB().Query(`EXPLAIN QUERY PLAN `+query, args...)
		must(t, err)
		var plan []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			must(t, rows.Scan(&id, &parent, &unused, &detail))
			plan = append(plan, detail)
		}
		must(t, rows.Close())
		if all := strings.Join(plan, "\n"); !strings.Contains(all, "idx_clip_items_sync_uuid (sync_uuid=?)") {
			t.Errorf("未使用标识索引:\n%s\n%s", query, all)
		}
	}
}
