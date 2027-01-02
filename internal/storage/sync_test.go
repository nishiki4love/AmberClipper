package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/** uuidPattern 匹配小写连字符形式的 UUID。 */
var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[45][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

/** syncRow 为测试中直接从数据库读出的同步列。 */
type syncRow struct {
	uuid, origin string
	version      int64
	updated      int64
	dirty        int
}

func readSync(t *testing.T, db *sql.DB, table string, id int64) syncRow {
	t.Helper()
	var r syncRow
	if err := db.QueryRow(`SELECT sync_uuid, sync_version, sync_updated_at, sync_origin_device, sync_dirty FROM `+table+` WHERE id = ?`, id).
		Scan(&r.uuid, &r.version, &r.updated, &r.origin, &r.dirty); err != nil {
		t.Fatalf("read sync columns of %s %d: %v", table, id, err)
	}
	return r
}

/** tombstoneVersion 返回墓碑版本，没有墓碑时为 0。 */
func tombstoneVersion(t *testing.T, db *sql.DB, entity domain.SyncEntity, uuid string) int64 {
	t.Helper()
	var v int64
	if err := db.QueryRow(`SELECT COALESCE((SELECT sync_version FROM sync_tombstones WHERE entity = ? AND sync_uuid = ?), 0)`,
		string(entity), uuid).Scan(&v); err != nil {
		t.Fatalf("read tombstone: %v", err)
	}
	return v
}

func clearDirty(t *testing.T, store *Store) {
	t.Helper()
	for _, table := range []string{"clip_items", "pinboards", "sync_tombstones"} {
		if _, err := store.DB().Exec(`UPDATE ` + table + ` SET sync_dirty = 0`); err != nil {
			t.Fatalf("clear dirty: %v", err)
		}
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

/**
 * TestLocalChangesMarkDirty 逐一覆盖写路径：内容类改动标脏并递增版本，写回相同内容不标脏，
 * 仅刷新最近复制时间只做一次轻量标记且不改变版本。
 */
func TestLocalChangesMarkDirty(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := openTestStore(t)
	repo := store.Clips()
	device, err := store.Sync().DeviceID(ctx)
	if err != nil || !uuidPattern.MatchString(device) {
		t.Fatalf("device id = %q err=%v", device, err)
	}

	item := testText("alpha")
	must(t, repo.Create(ctx, item))
	created := readSync(t, store.DB(), "clip_items", item.ID)
	if !uuidPattern.MatchString(created.uuid) || created.version != 1 || created.dirty != 1 || created.origin != device || created.updated == 0 {
		t.Fatalf("新增条目的同步元数据异常: %+v", created)
	}
	// 绕过仓储的插入由触发器补齐，结果应当一致。
	res, err := store.DB().Exec(`INSERT INTO clip_items (content_type, content_hash, created_at, last_copied_at) VALUES ('text', 'raw', 1, 1)`)
	must(t, err)
	rawID, _ := res.LastInsertId()
	if raw := readSync(t, store.DB(), "clip_items", rawID); !uuidPattern.MatchString(raw.uuid) || raw.uuid == created.uuid ||
		raw.version != 1 || raw.dirty != 1 || raw.origin != device || raw.updated == 0 {
		t.Fatalf("触发器补齐的同步元数据异常: %+v", raw)
	}

	board := &domain.Pinboard{Name: "工作"}
	must(t, repo.CreatePinboard(ctx, board))

	edits := []struct {
		name string
		run  func() error
	}{
		{"标题", func() error { return repo.UpdateTitle(ctx, item.ID, "新标题") }},
		{"识别文本", func() error { return repo.UpdateOCRText(ctx, item.ID, "ocr text") }},
		{"置顶", func() error { return repo.SetPinned(ctx, item.ID, true) }},
		{"归组", func() error { return repo.AssignPinboard(ctx, item.ID, &board.ID) }},
		{"全量更新", func() error {
			cur, err := repo.GetByID(ctx, item.ID)
			if err != nil {
				return err
			}
			cur.ContentText = "alpha edited"
			return repo.Update(ctx, cur)
		}},
		{"重复复制并补充标题来源", func() error {
			dup := testText("alpha")
			dup.SourceApp, dup.SourceBundleID = "Safari", "com.apple.Safari"
			_, err := repo.UpsertByHash(ctx, dup)
			return err
		}},
		{"删除分组时移出", func() error { return repo.DeletePinboard(ctx, board.ID, false, time.Time{}) }},
	}
	for _, e := range edits {
		clearDirty(t, store)
		before := readSync(t, store.DB(), "clip_items", item.ID)
		if err := e.run(); err != nil {
			t.Fatalf("%s: %v", e.name, err)
		}
		after := readSync(t, store.DB(), "clip_items", item.ID)
		if after.dirty != int(domain.SyncDirtyContent) || after.version != before.version+1 || after.updated <= before.updated || after.uuid != before.uuid {
			t.Errorf("%s: 应标脏并递增一次版本: %+v -> %+v", e.name, before, after)
		}
	}

	clearDirty(t, store)
	before := readSync(t, store.DB(), "clip_items", item.ID)
	cur, err := repo.GetByID(ctx, item.ID)
	must(t, err)
	must(t, repo.Update(ctx, cur))
	must(t, repo.SetPinned(ctx, item.ID, true))
	if after := readSync(t, store.DB(), "clip_items", item.ID); after != before {
		t.Errorf("写回相同内容不应产生同步流量: %+v -> %+v", before, after)
	}

	// 连续多次复制：只有第一次写入标记，版本不变。
	for i := range 5 {
		dup := *cur
		dup.LastCopiedAt = cur.LastCopiedAt.Add(time.Duration(i+1) * time.Second)
		if _, err := repo.UpsertByHash(ctx, &dup); err != nil {
			t.Fatalf("recopy: %v", err)
		}
	}
	touched := readSync(t, store.DB(), "clip_items", item.ID)
	if touched.dirty != int(domain.SyncDirtyTouch) || touched.version != before.version || touched.updated != before.updated {
		t.Errorf("仅刷新复制时间应只做轻量标记: %+v", touched)
	}
	must(t, repo.UpdateTitle(ctx, item.ID, "再次修改"))
	if got := readSync(t, store.DB(), "clip_items", item.ID); got.dirty != int(domain.SyncDirtyContent) {
		t.Errorf("轻量标记之后的内容改动应升级为内容标脏: %+v", got)
	}
}

/**
 * TestMarkCleanKeepsConcurrentChanges 验证上传期间发生的改动不会被清除标记吞掉。
 */
func TestMarkCleanKeepsConcurrentChanges(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := openTestStore(t)
	repo, sync := store.Clips(), store.Sync()
	edited, recopied, steady := testText("edited"), testText("recopied"), testText("steady")
	for _, it := range []*domain.ClipItem{edited, recopied, steady} {
		must(t, repo.Create(ctx, it))
	}
	snapshot, err := sync.ListClips(ctx, true, 0, 0)
	if err != nil || len(snapshot) != 3 {
		t.Fatalf("list dirty: n=%d err=%v", len(snapshot), err)
	}
	must(t, repo.UpdateTitle(ctx, edited.ID, "上传期间的修改"))
	dup := *recopied
	dup.LastCopiedAt = recopied.LastCopiedAt.Add(time.Minute)
	if _, err := repo.UpsertByHash(ctx, &dup); err != nil {
		t.Fatal(err)
	}
	must(t, sync.MarkClipsClean(ctx, snapshot))

	left, err := sync.ListClips(ctx, true, 0, 0)
	must(t, err)
	var ids []int64
	for _, c := range left {
		ids = append(ids, c.Item.ID)
	}
	if !slices.Equal(ids, []int64{edited.ID, recopied.ID}) {
		t.Fatalf("只有未再变化的条目应变为已同步，仍待同步: %v", ids)
	}
	if all, err := sync.ListClips(ctx, false, snapshot[0].Item.ID, 1); err != nil || len(all) != 1 || all[0].Item.ID != recopied.ID {
		t.Fatalf("全量分页异常: %+v err=%v", all, err)
	}
}

/**
 * TestDeletionSemantics 覆盖墓碑规则：用户删除写墓碑、恢复以更高版本撤销；
 * 保留策略与到期销毁只影响本机；转为敏感或密文写墓碑，移出私密分组后重新发布。
 */
func TestDeletionSemantics(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := openTestStore(t)
	repo, db := store.Clips(), store.DB()
	add := func(text string) (*domain.ClipItem, syncRow) {
		t.Helper()
		it := testText(text)
		must(t, repo.Create(ctx, it))
		return it, readSync(t, db, "clip_items", it.ID)
	}
	tomb := func(r syncRow) int64 { return tombstoneVersion(t, db, domain.SyncEntityClip, r.uuid) }

	item, was := add("soft")
	must(t, repo.SoftDelete(ctx, []int64{item.ID}, time.Now()))
	deleted := readSync(t, db, "clip_items", item.ID)
	if tomb(was) != was.version+1 || deleted.version != was.version+1 || deleted.dirty != 0 {
		t.Fatalf("软删除应写墓碑并由墓碑承载改动: tomb=%d row=%+v", tomb(was), deleted)
	}
	must(t, repo.UpdateOCRText(ctx, item.ID, "回收站内的改动"))
	if got := readSync(t, db, "clip_items", item.ID); got != deleted {
		t.Errorf("回收站中的条目不应标脏: %+v", got)
	}
	must(t, repo.Restore(ctx, []int64{item.ID}))
	if got := readSync(t, db, "clip_items", item.ID); tomb(was) != 0 || got.version <= deleted.version || got.dirty != 1 || got.updated <= deleted.updated {
		t.Errorf("恢复应撤销墓碑并以更高版本发布: tomb=%d row=%+v", tomb(was), got)
	}

	cleared, clearedWas := add("clear")
	if _, err := repo.ClearUnpinned(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	if tomb(clearedWas) == 0 {
		t.Errorf("清空历史应写墓碑")
	}
	clearedTomb := tomb(clearedWas)
	if _, err := repo.EmptyTrash(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.GetByID(ctx, cleared.ID); !errors.Is(err, domain.ErrNotFound) || tomb(clearedWas) != clearedTomb {
		t.Errorf("清空回收站后墓碑应保留")
	}

	hard, hardWas := add("hard")
	if _, err := repo.HardDelete(ctx, []int64{hard.ID}); err != nil {
		t.Fatal(err)
	}
	if tomb(hardWas) == 0 {
		t.Errorf("用户直接永久删除仍可见的条目应写墓碑")
	}

	// 保留策略：旧条目在本机消失，但不得通知其他设备。
	old, oldWas := add("retention")
	if _, err := db.Exec(`UPDATE clip_items SET last_copied_at = 1 WHERE id = ?`, old.ID); err != nil {
		t.Fatal(err)
	}
	if res, err := repo.EnforceRetention(ctx, 0, domain.RetentionDays7, time.Now()); err != nil || res.Count != 1 {
		t.Fatalf("retention: %+v err=%v", res, err)
	}
	if tomb(oldWas) != 0 {
		t.Errorf("保留策略清理不应写墓碑")
	}

	secret := testText("secret")
	expires := time.Now().Add(-time.Second)
	secret.IsSecret, secret.ExpiresAt = true, &expires
	must(t, repo.Create(ctx, secret))
	secretWas := readSync(t, db, "clip_items", secret.ID)
	must(t, repo.UpdateTitle(ctx, secret.ID, "改动敏感凭证"))
	must(t, repo.SetPinned(ctx, secret.ID, true))
	if got := readSync(t, db, "clip_items", secret.ID); got.dirty != 0 || got.version != 0 {
		t.Errorf("敏感凭证永不标脏: %+v", got)
	}
	if res, err := repo.PurgeExpiredSecrets(ctx, time.Now()); err != nil || res.Count != 1 {
		t.Fatalf("purge secrets: %+v err=%v", res, err)
	}
	if tomb(secretWas) != 0 {
		t.Errorf("敏感凭证到期销毁不应写墓碑")
	}

	// 已同步的普通文本再次以敏感凭证形式复制。
	plain, plainWas := add("turns-secret")
	dup := *plain
	dup.IsSecret = true
	if _, err := repo.UpsertByHash(ctx, &dup); err != nil {
		t.Fatal(err)
	}
	if got := readSync(t, db, "clip_items", plain.ID); tomb(plainWas) == 0 || got.dirty != 0 {
		t.Errorf("变为敏感凭证应写墓碑且不再标脏: %+v", got)
	}

	board, _ := newGuardVault(t, store, "私密")
	sealed, sealedWas := add("sealed")
	sealWithPlaceholder(t, store, board.ID, sealed)
	sealedRow := readSync(t, db, "clip_items", sealed.ID)
	if tomb(sealedWas) != sealedWas.version+1 || sealedRow.dirty != 0 {
		t.Errorf("移入私密分组应写墓碑: tomb=%d row=%+v", tomb(sealedWas), sealedRow)
	}
	if err := repo.SetPinned(ctx, sealed.ID, true); err != nil {
		t.Fatal(err)
	}
	if got := readSync(t, db, "clip_items", sealed.ID); got != sealedRow {
		t.Errorf("密文行永不标脏: %+v", got)
	}
	restored := testText("sealed")
	restored.ID = sealed.ID
	if _, err := store.Vaults().RestorePlainClip(ctx, restored); err != nil {
		t.Fatal(err)
	}
	if got := readSync(t, db, "clip_items", sealed.ID); tomb(sealedWas) != 0 || got.version <= sealedRow.version || got.dirty != 1 || got.uuid != sealedWas.uuid {
		t.Errorf("移出私密分组应重新发布: %+v", got)
	}

	var secretsListed int
	clips, err := store.Sync().ListClips(ctx, false, 0, 0)
	must(t, err)
	for _, c := range clips {
		if c.Item.IsSecret || c.Item.IsEncrypted || c.Item.DeletedAt != nil {
			secretsListed++
		}
	}
	if secretsListed != 0 {
		t.Errorf("同步列表混入 %d 条不应离开本机的内容", secretsListed)
	}
}

/**
 * TestPinboardSyncMetadata 验证系统分组跨设备标识一致且不以默认值抢占，自建分组按改动标脏，私密分组只属于本机。
 */
func TestPinboardSyncMetadata(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a, b := openTestStore(t), openTestStore(t)
	boardsA, err := a.Sync().ListPinboards(ctx, false)
	must(t, err)
	boardsB, err := b.Sync().ListPinboards(ctx, false)
	must(t, err)
	if len(boardsA) != 3 || len(boardsB) != 3 {
		t.Fatalf("system boards: %d / %d", len(boardsA), len(boardsB))
	}
	for i := range boardsA {
		if boardsA[i].Meta.UUID != boardsB[i].Meta.UUID || !uuidPattern.MatchString(boardsA[i].Meta.UUID) ||
			boardsA[i].Meta.Dirty != 0 || boardsA[i].Meta.Version != 0 {
			t.Errorf("系统分组应有一致标识且以零版本起步: %+v / %+v", boardsA[i].Meta, boardsB[i].Meta)
		}
	}
	// 固定值防止命名空间或算法被无意改动，那会让已发布的设备出现重复分组。
	if got := systemPinboardUUID(SystemPinboardBookmarks); got != boardsA[1].Meta.UUID || got != "47f7a072-3d22-5b7f-8d89-a209623aaa71" {
		t.Errorf("系统分组标识发生变化: %s", got)
	}

	db, repo := a.DB(), a.Clips()
	sys := boardsA[1].Board
	sys.SortOrder = 9
	must(t, repo.UpdatePinboard(ctx, &sys))
	if got := readSync(t, db, "pinboards", sys.ID); got.dirty != 1 || got.version != 1 {
		t.Errorf("系统分组的修改应标脏: %+v", got)
	}

	board := &domain.Pinboard{Name: "项目"}
	must(t, repo.CreatePinboard(ctx, board))
	was := readSync(t, db, "pinboards", board.ID)
	if was.dirty != 1 || was.version != 1 {
		t.Errorf("自建分组应标脏: %+v", was)
	}
	clearDirty(t, a)
	board.Name = "项目乙"
	must(t, repo.UpdatePinboard(ctx, board))
	if got := readSync(t, db, "pinboards", board.ID); got.dirty != 1 || got.version != 2 {
		t.Errorf("改名应标脏: %+v", got)
	}
	must(t, repo.DeletePinboard(ctx, board.ID, false, time.Time{}))
	if tombstoneVersion(t, db, domain.SyncEntityPinboard, was.uuid) != 3 {
		t.Errorf("删除分组应写墓碑")
	}

	private, _ := newGuardVault(t, a, "私密")
	row := readSync(t, db, "pinboards", private.ID)
	if row.dirty != 0 || tombstoneVersion(t, db, domain.SyncEntityPinboard, row.uuid) == 0 {
		t.Errorf("分组改为私密后应从其他设备移除: %+v", row)
	}
	private.Name = "私密改名"
	must(t, repo.UpdatePinboard(ctx, private))
	if got := readSync(t, db, "pinboards", private.ID); got.dirty != 0 {
		t.Errorf("私密分组不应标脏: %+v", got)
	}
	listed, err := a.Sync().ListPinboards(ctx, false)
	must(t, err)
	for _, l := range listed {
		if l.Board.ID == private.ID {
			t.Errorf("私密分组不应出现在同步列表")
		}
	}
}

/**
 * TestApplyRemoteDoesNotEcho 验证远端改动落库后可检索、不会被当作本地改动再次上传，
 * 失败整体回滚且触发器随即恢复，本机私密与敏感内容不受远端影响。
 */
func TestApplyRemoteDoesNotEcho(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := openTestStore(t)
	repo, sync, db := store.Clips(), store.Sync(), store.DB()
	at := time.Date(2027, 1, 1, 8, 0, 0, 0, time.UTC)
	meta := func(n int, version int64) domain.SyncMeta {
		return domain.SyncMeta{UUID: fmt.Sprintf("00000000-0000-4000-8000-%012d", n), Version: version, UpdatedAt: at, OriginDevice: "peer"}
	}
	remote := func(n int, text string, version int64) domain.SyncClip {
		it := testText(text)
		it.CreatedAt, it.LastCopiedAt = at, at
		return domain.SyncClip{Meta: meta(n, version), Item: *it}
	}

	var clipID, boardID int64
	must(t, sync.ApplyRemote(ctx, func(tx *SyncTx) error {
		var err error
		if boardID, err = tx.PutPinboard(domain.SyncPinboard{Meta: meta(900, 4), Board: domain.Pinboard{Name: "远端分组", ColorToken: "sage"}}); err != nil {
			return err
		}
		c := remote(1, "remoteword", 7)
		c.PinboardUUID = meta(900, 4).UUID
		clipID, err = tx.PutClip(c)
		return err
	}))
	row := readSync(t, db, "clip_items", clipID)
	if row.version != 7 || row.dirty != 0 || row.origin != "peer" || row.updated != at.UnixNano() {
		t.Fatalf("远端元数据应原样保存: %+v", row)
	}
	got, err := repo.Search(ctx, domain.SearchQuery{Keyword: "remoteword", PinboardID: &boardID})
	if err != nil || got.Total != 1 {
		t.Fatalf("远端条目应可检索并归入对应分组: %+v err=%v", got, err)
	}
	if dirty, err := sync.ListClips(ctx, true, 0, 0); err != nil || len(dirty) != 0 {
		t.Fatalf("远端改动不应回传: %+v err=%v", dirty, err)
	}

	// 远端删除：进入回收站，墓碑不回传；随后更高版本的内容可以让它重新可见。
	must(t, sync.ApplyRemote(ctx, func(tx *SyncTx) error {
		if err := tx.DeletePinboard(domain.SyncTombstone{UUID: meta(900, 0).UUID, Version: 5, DeletedAt: at}); err != nil {
			return err
		}
		return tx.DeleteClip(domain.SyncTombstone{UUID: meta(1, 0).UUID, Version: 8, DeletedAt: at, OriginDevice: "peer"})
	}))
	if n, _ := repo.CountTrash(ctx); n != 1 {
		t.Fatalf("远端删除应移入回收站: %d", n)
	}
	if tombs, err := sync.ListTombstones(ctx, true, 0); err != nil || len(tombs) != 0 {
		t.Fatalf("远端墓碑不应回传: %+v err=%v", tombs, err)
	}
	must(t, sync.ApplyRemote(ctx, func(tx *SyncTx) error {
		if tomb, err := tx.Tombstone(domain.SyncEntityClip, meta(1, 0).UUID); err != nil || tomb.Version != 8 {
			t.Errorf("应能读到墓碑: %+v err=%v", tomb, err)
		}
		_, err := tx.PutClip(remote(1, "remoteword", 9))
		return err
	}))
	if it, err := repo.GetByID(ctx, clipID); err != nil || it.DeletedAt != nil || it.PinboardID != nil {
		t.Fatalf("更高版本应让条目重新可见: %+v err=%v", it, err)
	}

	boom := errors.New("boom")
	if err := sync.ApplyRemote(ctx, func(tx *SyncTx) error {
		if _, err := tx.PutClip(remote(2, "rolledback", 1)); err != nil {
			return err
		}
		return boom
	}); !errors.Is(err, boom) {
		t.Fatalf("应返回回调错误: %v", err)
	}
	if _, err := repo.FindByHash(ctx, testText("rolledback").ContentHash); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("失败应整体回滚: %v", err)
	}
	must(t, repo.UpdateTitle(ctx, clipID, "本地修改"))
	if got := readSync(t, db, "clip_items", clipID); got.dirty != 1 || got.version != 10 {
		t.Fatalf("应用结束后本地改动应恢复标脏: %+v", got)
	}

	board, _ := newGuardVault(t, store, "私密")
	sealed, secret := testText("private"), testText("credential")
	secret.IsSecret = true
	must(t, repo.Create(ctx, sealed))
	must(t, repo.Create(ctx, secret))
	sealWithPlaceholder(t, store, board.ID, sealed)
	for _, id := range []int64{sealed.ID, secret.ID} {
		uuid := readSync(t, db, "clip_items", id).uuid
		must(t, sync.ApplyRemote(ctx, func(tx *SyncTx) error {
			local, err := tx.Clip(uuid)
			if err != nil || local.Item.ContentText != "" || local.Item.Title != "" || local.Item.ContentHash != "" {
				t.Errorf("同步接口不应读出私密内容: %+v err=%v", local, err)
			}
			c := remote(3, "overwrite", 99)
			c.Meta.UUID = uuid
			if _, err := tx.PutClip(c); !errors.Is(err, domain.ErrEncryptedItemImmutable) {
				t.Errorf("远端不得覆盖私密内容: %v", err)
			}
			if err := tx.DeleteClip(domain.SyncTombstone{UUID: uuid, Version: 99, DeletedAt: at}); !errors.Is(err, domain.ErrEncryptedItemImmutable) {
				t.Errorf("远端不得删除私密内容: %v", err)
			}
			if err := tx.AddConflict(&domain.SyncConflict{Meta: c.Meta, Item: c.Item}); !errors.Is(err, domain.ErrEncryptedItemImmutable) {
				t.Errorf("私密条目不得产生冲突副本: %v", err)
			}
			return nil
		}))
	}
	must(t, sync.ApplyRemote(ctx, func(tx *SyncTx) error {
		c := remote(4, "remote secret", 1)
		c.Item.IsSecret = true
		if _, err := tx.PutClip(c); !errors.Is(err, domain.ErrEncryptedItemImmutable) {
			t.Errorf("不接受远端的敏感凭证: %v", err)
		}
		if err := tx.AddConflict(&domain.SyncConflict{Meta: c.Meta, Item: *testText("credential")}); !errors.Is(err, domain.ErrEncryptedItemImmutable) {
			t.Errorf("与本机敏感凭证内容相同的副本不得落盘: %v", err)
		}
		return nil
	}))
}

func addConflict(t *testing.T, store *Store, uuid string, item *domain.ClipItem) *domain.SyncConflict {
	t.Helper()
	c := &domain.SyncConflict{Meta: domain.SyncMeta{UUID: uuid, Version: 3}, Item: *item}
	must(t, store.Sync().ApplyRemote(context.Background(), func(tx *SyncTx) error { return tx.AddConflict(c) }))
	return c
}

/**
 * TestConflictCopiesFollowPrivacy 验证冲突副本不会成为私密内容的明文残留：
 * 同标识或同内容的副本随移入私密分组、标记敏感与永久删除一并清除，图片文件与数据库残页同样不留。
 */
func TestConflictCopiesFollowPrivacy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	store, err := Open(dir)
	must(t, err)
	defer store.Close()
	repo := store.Clips()
	board, _ := newGuardVault(t, store, "私密")
	count := func() (n int) {
		t.Helper()
		must(t, store.DB().QueryRow(`SELECT COUNT(*) FROM sync_conflicts`).Scan(&n))
		return n
	}

	keep := testText("KEEPCONFLICT1188")
	addConflict(t, store, "other", keep)

	sealed := testText("SEALEDBODY2299")
	must(t, repo.Create(ctx, sealed))
	uuid := readSync(t, store.DB(), "clip_items", sealed.ID).uuid
	picture := testImage(t, store, 61)
	picture.OCRText = "CONFLICTOCR3311"
	addConflict(t, store, uuid, testText("OLDERVERSION4422"))
	addConflict(t, store, uuid, picture)
	addConflict(t, store, "twin", testText("SEALEDBODY2299"))
	if !fileExists(picture.MediaOriginalPath) {
		t.Fatalf("冲突副本的图片应保留")
	}
	sealWithPlaceholder(t, store, board.ID, sealed)
	for _, needle := range []string{"SEALEDBODY2299", "OLDERVERSION4422", "CONFLICTOCR3311"} {
		if hits := filesWith(t, dir, needle); len(hits) != 0 {
			t.Errorf("移入后 %s 仍在 %v", needle, hits)
		}
	}
	if fileExists(picture.MediaOriginalPath) || fileExists(picture.MediaThumbPath) {
		t.Errorf("移入后冲突副本的图片仍在磁盘上")
	}
	if count() != 1 || len(filesWith(t, dir, "KEEPCONFLICT1188")) == 0 {
		t.Errorf("无关的冲突副本应保留: %d", count())
	}

	// 从未以明文入库的新内容直接进入私密分组，同内容的副本同样要清除。
	direct := testText("DIRECTSEAL5533")
	addConflict(t, store, "direct", direct)
	pid := board.ID
	direct.PinboardID = &pid
	if _, err := store.Vaults().SealClip(ctx, direct, func(int64) error {
		direct.EncryptedPayload, direct.ContentHash = []byte{1}, domain.EncryptedContentHashPrefix+"d"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	must(t, store.Vaults().PurgePlaintextResidue(ctx))
	if hits := filesWith(t, dir, "DIRECTSEAL5533"); len(hits) != 0 || count() != 1 {
		t.Errorf("直接移入后副本仍在 %v，剩余 %d", hits, count())
	}

	secret := testText("becomes secret")
	must(t, repo.Create(ctx, secret))
	addConflict(t, store, "s", secret)
	secret.IsSecret = true
	if _, err := repo.UpsertByHash(ctx, secret); err != nil {
		t.Fatal(err)
	}
	if count() != 1 {
		t.Errorf("标记为敏感后冲突副本应清除")
	}

	gone, shot := testText("hard deleted"), testImage(t, store, 62)
	must(t, repo.Create(ctx, gone))
	addConflict(t, store, readSync(t, store.DB(), "clip_items", gone.ID).uuid, shot)
	if _, err := repo.HardDelete(ctx, []int64{gone.ID}); err != nil {
		t.Fatal(err)
	}
	if count() != 1 || fileExists(shot.MediaOriginalPath) {
		t.Errorf("永久删除后冲突副本或其图片仍存在")
	}

	lone := testImage(t, store, 63)
	c := addConflict(t, store, "lone", lone)
	list, err := store.Sync().ListConflicts(ctx, 0)
	if err != nil || len(list) != 2 || list[0].ID != c.ID || list[0].Item.ContentHash != lone.ContentHash {
		t.Fatalf("list conflicts: %+v err=%v", list, err)
	}
	must(t, store.Sync().DeleteConflict(ctx, c.ID))
	if fileExists(lone.MediaOriginalPath) || !errors.Is(store.Sync().DeleteConflict(ctx, c.ID), domain.ErrNotFound) {
		t.Errorf("删除副本应一并删除其图片")
	}
}

/**
 * TestBackupForgetsConflictCopies 验证升级备份里的冲突副本同样随内容移入私密分组而清除。
 */
func TestBackupForgetsConflictCopies(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	store, err := Open(dir)
	must(t, err)
	defer store.Close()
	item := testText("BACKUPCONFLICT7766")
	addConflict(t, store, "orphan", item)
	// 备份产生时原条目尚不存在，只有冲突副本含有该内容。
	must(t, createPreMigrationBackup(ctx, store.DB(), store.DBPath(), 5))
	if len(filesWith(t, filepath.Join(dir, "backups"), "BACKUPCONFLICT7766")) == 0 {
		t.Fatalf("前置条件不成立：备份应含有副本")
	}
	must(t, store.Clips().Create(ctx, item))
	board, _ := newGuardVault(t, store, "私密")
	sealWithPlaceholder(t, store, board.ID, item)
	if hits := filesWith(t, dir, "BACKUPCONFLICT7766"); len(hits) != 0 {
		t.Errorf("移入后备份仍含冲突副本: %v", hits)
	}
}

/**
 * TestSyncStateAndPeers 验证状态键值、保留键保护、设备增删与墓碑清理。
 */
func TestSyncStateAndPeers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := openTestStore(t)
	sync := store.Sync()
	if _, err := sync.State(ctx, "cursor"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("missing key: %v", err)
	}
	must(t, sync.SetState(ctx, "cursor", "1"))
	must(t, sync.SetState(ctx, "cursor", "2"))
	if v, err := sync.State(ctx, "cursor"); err != nil || v != "2" {
		t.Fatalf("state = %q err=%v", v, err)
	}
	for _, key := range []string{"", syncStateDeviceID, syncStateApplying} {
		if err := sync.SetState(ctx, key, "x"); !errors.Is(err, domain.ErrInvalidArgument) {
			t.Errorf("保留键 %q 不应可写: %v", key, err)
		}
	}
	seen := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	peer := domain.SyncPeer{DeviceID: "d1", Name: "书房", Transport: domain.SyncTransportLAN, CertFingerprint: "ab", PairedAt: seen}
	must(t, sync.UpsertPeer(ctx, peer))
	peer.Name, peer.LastSeenAt = "客厅", &seen
	must(t, sync.UpsertPeer(ctx, peer))
	peers, err := sync.ListPeers(ctx)
	if err != nil || len(peers) != 1 || peers[0].Name != "客厅" || peers[0].LastSeenAt == nil || !peers[0].LastSeenAt.Equal(seen) {
		t.Fatalf("peers: %+v err=%v", peers, err)
	}
	must(t, sync.DeletePeer(ctx, "d1"))
	if err := sync.DeletePeer(ctx, "d1"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("delete twice: %v", err)
	}

	item := testText("prune")
	must(t, store.Clips().Create(ctx, item))
	must(t, store.Clips().SoftDelete(ctx, []int64{item.ID}, time.Now()))
	if n, err := sync.PruneTombstones(ctx, time.Now().Add(time.Hour)); err != nil || n != 0 {
		t.Fatalf("未上传的墓碑不应清理: n=%d err=%v", n, err)
	}
	tombs, err := sync.ListTombstones(ctx, true, 0)
	must(t, err)
	must(t, sync.MarkTombstonesClean(ctx, tombs))
	if n, err := sync.PruneTombstones(ctx, time.Now().Add(time.Hour)); err != nil || n != 1 {
		t.Fatalf("已上传的墓碑应可清理: n=%d err=%v", n, err)
	}
}

/**
 * TestUpgradeRealV3Database 由前三个迁移脚本建立真实的 v3 资料库，写入私密分组、队列、回收站与敏感凭证后升级，
 * 逐列比对原有数据，并核对备份、同步回填与上下文回填。
 */
func TestUpgradeRealV3Database(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, DefaultDatabaseFileName)
	raw, err := sql.Open("sqlite", buildSQLiteDSN(dbPath))
	must(t, err)
	raw.SetMaxOpenConns(1)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := raw.Exec(query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at INTEGER NOT NULL)`)
	for _, m := range allMigrations[:3] {
		tx, err := raw.BeginTx(ctx, nil)
		must(t, err)
		must(t, m.apply(ctx, tx))
		must(t, tx.Commit())
		exec(`INSERT INTO schema_migrations VALUES (?, ?, 1)`, m.version, m.name)
	}
	exec(maintenanceJournalDDL)
	exec(`INSERT INTO pinboards (id, name, sort_order, created_at, updated_at) VALUES (10, '项目', 4, 1, 50), (11, '私密', 5, 1, 60)`)
	exec(`INSERT INTO encrypted_vaults (id, pinboard_id, kdf_salt, wrapped_dek, verifier_ciphertext, recovery_key_hash, recovery_wrapped_dek, recovery_used_at, created_at, updated_at)
		VALUES (5, 11, x'01', x'02', x'03', x'04', x'05', 77, 1, 1)`)
	exec(`UPDATE pinboards SET is_encrypted = 1, vault_id = 5, auto_apply_enabled = 0 WHERE id = 11`)
	insert := `INSERT INTO clip_items (id, content_type, title, content_text, content_hash, source_app, source_bundle_id, source_type, ocr_text,
		is_pinned, pinboard_id, is_secret, is_encrypted, encrypted_payload, expires_at, deleted_at, created_at, last_copied_at) VALUES `
	exec(insert + `
		(1, 'text', '普通', '正文 alphaword', 'h1', 'Notes', 'com.apple.Notes', 'system_copy', '', 1, 10, 0, 0, NULL, NULL, NULL, 100, 200),
		(2, 'image', '截图', '', 'h2', 'AmberClipper', 'com.amberclipper.app', 'local_screenshot', '识别 betaword', 0, NULL, 0, 0, NULL, NULL, NULL, 110, 210),
		(3, 'text', '已删', '回收站 gammaword', 'h3', 'Safari', 'com.apple.Safari', 'system_copy', '', 0, NULL, 0, 0, NULL, NULL, 300, 120, 220),
		(4, 'secret', '令牌', 'TOKENLEAK', 'h4', 'Terminal', 'com.apple.Terminal', 'system_copy', '', 0, NULL, 1, 0, NULL, 9000000000000000000, NULL, 130, 230),
		(5, 'text', '', '', 'enc:abc', 'Notes', 'com.apple.Notes', 'system_copy', '', 0, 11, 0, 1, x'0A0B0C', NULL, NULL, 140, 240)`)
	for id, text := range map[int]string{1: "alphaword", 3: "gammaword"} {
		exec(`INSERT INTO clip_items_fts (rowid, title, content_text, ocr_text, source_app) VALUES (?, '', ?, '', '')`, id, text)
	}
	exec(`INSERT INTO paste_queue_items (id, clip_item_id, title, content_text, sort_order, created_at) VALUES (1, 1, 'q', '队列正文', 1, 1)`)

	tables := []string{"pinboards", "clip_items", "encrypted_vaults", "paste_queue_items"}
	columns := map[string]string{}
	dump := func(db *sql.DB) map[string][]string {
		t.Helper()
		out := map[string][]string{}
		for _, table := range tables {
			if columns[table] == "" {
				names, err := queryStrings(ctx, db, `SELECT 'quote(' || name || ')' FROM pragma_table_info(?)`, table)
				must(t, err)
				columns[table] = strings.Join(names, " || '|' || ")
			}
			rows, err := queryStrings(ctx, db, `SELECT `+columns[table]+` FROM `+table+` ORDER BY id`)
			must(t, err)
			out[table] = rows
		}
		return out
	}
	before := dump(raw)
	must(t, raw.Close())

	store, err := Open(dir)
	must(t, err)
	defer store.Close()
	after := dump(store.DB())
	for _, table := range tables {
		if !slices.Equal(before[table], after[table]) {
			t.Errorf("%s 升级前后不一致:\n%q\n%q", table, before[table], after[table])
		}
	}
	if res, err := queryStrings(ctx, store.DB(), `SELECT * FROM pragma_integrity_check`); err != nil || !slices.Equal(res, []string{"ok"}) {
		t.Errorf("integrity: %v err=%v", res, err)
	}
	var violations, version int
	must(t, store.DB().QueryRow(`SELECT (SELECT COUNT(*) FROM pragma_foreign_key_check), (SELECT MAX(version) FROM schema_migrations)`).Scan(&violations, &version))
	if violations != 0 || version != 5 {
		t.Errorf("外键违例 %d，版本 %d", violations, version)
	}

	backups, err := os.ReadDir(filepath.Join(dir, "backups"))
	if err != nil || len(backups) != 1 || !strings.HasPrefix(backups[0].Name(), "amberclipper.v3.") {
		t.Fatalf("应生成一份 v3 备份: %v err=%v", backups, err)
	}
	if hits := filesWith(t, filepath.Join(dir, "backups"), "TOKENLEAK"); len(hits) != 0 {
		t.Errorf("敏感凭证不应进入备份")
	}
	if len(filesWith(t, filepath.Join(dir, "backups"), "alphaword")) != 1 {
		t.Errorf("备份应含完整历史")
	}

	seen := map[string]bool{}
	wantDirty := map[int64]int{1: 1, 2: 1, 3: 0, 4: 0, 5: 0}
	for id := int64(1); id <= 5; id++ {
		r := readSync(t, store.DB(), "clip_items", id)
		if !uuidPattern.MatchString(r.uuid) || seen[r.uuid] || r.dirty != wantDirty[id] || r.version != 1 || r.updated != 199+id+(id-1)*9 || r.origin == "" {
			t.Errorf("条目 %d 回填异常: %+v", id, r)
		}
		seen[r.uuid] = true
	}
	if r := readSync(t, store.DB(), "pinboards", 2); r.uuid != systemPinboardUUID(SystemPinboardBookmarks) || r.dirty != 0 {
		t.Errorf("系统分组应取得确定性标识: %+v", r)
	}
	if r := readSync(t, store.DB(), "pinboards", 10); r.dirty != 1 || r.updated != 50 {
		t.Errorf("自建分组应待同步: %+v", r)
	}
	if r := readSync(t, store.DB(), "pinboards", 11); r.dirty != 0 {
		t.Errorf("私密分组不应待同步: %+v", r)
	}
	if consumed, err := store.Vaults().IsRecoveryKeyConsumed(ctx, 5, []byte{4}); err != nil || !consumed {
		t.Errorf("升级前已用掉的恢复密钥应保持失效: %v err=%v", consumed, err)
	}

	contexts, err := queryStrings(ctx, store.DB(), `SELECT context_app || '/' || context_bundle_id FROM clip_items ORDER BY id`)
	must(t, err)
	if want := []string{"Notes/com.apple.Notes", "/", "Safari/com.apple.Safari", "/", "/"}; !slices.Equal(contexts, want) {
		t.Errorf("上下文回填 = %q，期望 %q", contexts, want)
	}
	if res, err := store.Clips().Search(ctx, domain.SearchQuery{Keyword: "alphaword"}); err != nil || res.Total != 1 {
		t.Errorf("升级后检索异常: %+v err=%v", res, err)
	}
	must(t, store.Clips().UpdateTitle(ctx, 2, "升级后修改"))
	if r := readSync(t, store.DB(), "clip_items", 2); r.version != 2 {
		t.Errorf("升级后触发器应生效: %+v", r)
	}
}
