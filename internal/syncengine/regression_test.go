package syncengine

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/storage"
)

// 本文件收录独立审查发现的缺陷，每个用例对应一种曾经造成内容丢失、重新出现或误配对的情形。

/** offsetClock 为偏离真实时间的时钟。 */
type offsetClock struct {
	instantClock
	by time.Duration
}

func (c offsetClock) Now() time.Time { return time.Now().Add(c.by) }

/** exchangeLAN 让两台设备在真实 TLS 连接上完成一次局域网同步。 */
func exchangeLAN(t testing.TB, x, y *device) (Summary, Summary) {
	t.Helper()
	fx, fy := framePipe(t, testIdentity(t), testIdentity(t))
	defer fx.Close()
	defer fy.Close()
	run := func(d, peer *device, f *frameConn) (Summary, error) {
		l := &lanExchange{
			store: d.store, device: d.id, name: d.name, includeImages: d.images, keepAfter: d.keepAfter,
			rejected: &rejected{}, ring: &keyring{random: rand.Reader}, now: d.clock.Now,
		}
		sum, _, err := l.run(context.Background(), f, domain.SyncPeer{DeviceID: peer.id})
		if err != nil {
			_ = f.Close()
		}
		return sum, err
	}
	var theirs Summary
	done := make(chan error, 1)
	go func() {
		var err error
		theirs, err = run(y, x, fy)
		done <- err
	}()
	mine, err := run(x, y, fx)
	must(t, errors.Join(err, <-done))
	return mine, theirs
}

/** recopy 在设备上再次复制同一内容。 */
func (d *device) recopy(text string, at time.Time) {
	d.t.Helper()
	it := textItem(text)
	it.LastCopiedAt = at
	if _, err := d.store.Clips().UpsertByHash(context.Background(), it); err != nil {
		d.t.Fatal(err)
	}
}

func (d *device) remove(text string) {
	d.t.Helper()
	c := d.mustFind(text)
	must(d.t, d.store.Clips().SoftDelete(context.Background(), []int64{c.Item.ID}, time.Now()))
}

/** seal 直接把条目置为密文行，只用于触发移入私密分组时的同步行为。 */
func (d *device) seal(text string) {
	d.t.Helper()
	c := d.mustFind(text)
	_, err := d.store.DB().Exec(`UPDATE clip_items SET is_encrypted = 1, content_text = '', title = '', content_hash = 'enc:' || id WHERE id = ?`, c.Item.ID)
	must(d.t, err)
}

/** assignUUID 指定条目的同步标识，让合并时的取舍可以预期。 */
func (d *device) assignUUID(text, uuid string) {
	d.t.Helper()
	c := d.mustFind(text)
	_, err := d.store.DB().Exec(`UPDATE clip_items SET sync_uuid = ? WHERE id = ?`, uuid, c.Item.ID)
	must(d.t, err)
}

const (
	smallUUID  = "00000000-0000-4000-8000-000000000001"
	middleUUID = "77777777-0000-4000-8000-000000000001"
	largeUUID  = "ffffffff-0000-4000-8000-000000000001"
)

func wantTexts(t testing.TB, d *device, want ...string) {
	t.Helper()
	slices.Sort(want)
	if got := d.texts(); !slices.Equal(got, want) {
		t.Errorf("%s 的条目为 %q，期望 %q", d.name, got, want)
	}
}

// ---------- 配对 ----------

/**
 * TestPairingConfirmBoundToCode 重现局域网攻击：用户在两端核对过相同的码之后，攻击者切断连接并冒名顶替。
 * 窗口必须随中断关闭，用户对旧码的确认也不能用在新的连接上。
 */
func TestPairingConfirmBoundToCode(t *testing.T) {
	t.Parallel()
	bus := newBus()
	a, b := newNode(t, bus, "Alpha"), newNode(t, bus, "Beta")
	codeA, codeB, result := begin(t, a, b)
	verified := *b.engine.Status().Pairing
	if codeA != codeB || verified.ID == "" {
		t.Fatalf("前置条件不成立: %q %q %+v", codeA, codeB, verified)
	}
	must(t, a.confirm(true))
	a.waitPairing(PairingConfirmed)
	must(t, a.engine.ClosePairing())
	if err := <-result; err == nil {
		t.Error("中断的配对不应成功")
	}
	closed := b.waitPairing(PairingClosed)
	if !errors.Is(closed.Err, ErrPairingInterrupted) || closed.Code != "" || closed.ID != "" {
		t.Errorf("核对期间断开应关闭窗口并说明原因: %+v", closed)
	}
	wantErr(t, b.engine.ConfirmPairing(verified.ID, verified.Code, true), ErrPairingClosed)

	// 攻击者使用同样的名称。窗口已经关闭，它连不进来。
	evil := newNode(t, bus, "Alpha")
	must(t, evil.engine.OpenPairing())
	id := evil.nearbyID("Beta")
	if err := evil.engine.PairWith(id); err == nil {
		t.Fatal("窗口关闭后不应接受新的连接")
	}

	// 即使用户随后重新打开窗口，仍停留在界面上的旧确认也不能落到攻击者身上。
	must(t, b.engine.OpenPairing())
	attack := make(chan error, 1)
	go func() { attack <- evil.engine.PairWith(id) }()
	now := b.waitPairing(PairingComparing)
	if now.ID == verified.ID {
		t.Fatal("每次比对的编号必须不同")
	}
	wantErr(t, b.engine.ConfirmPairing(verified.ID, verified.Code, true), ErrPairingChanged)
	wantErr(t, b.engine.ConfirmPairing(now.ID, "", true), ErrPairingChanged)
	wantErr(t, b.engine.ConfirmPairing(verified.ID, now.Code, true), ErrPairingChanged)
	evil.waitPairing(PairingComparing)
	must(t, evil.confirm(true))
	time.Sleep(30 * time.Millisecond)
	if len(b.peers()) != 0 || b.keyID() != "" || b.pairingState() != PairingComparing {
		t.Fatalf("用户没有核对过的设备不得配对: %+v", b.peers())
	}
	must(t, b.confirm(false))
	wantErr(t, <-attack, ErrPairingRejected)
}

// ---------- WebDAV 写入流 ----------

/**
 * TestCompactionKeepsConcurrentChanges 验证上传压缩快照期间采集的内容仍会进入下一批，
 * 已经读到最新批次的设备不会再打开快照，只能从批次得到它。
 */
func TestCompactionKeepsConcurrentChanges(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := newSpace(t)
	a, b := newDevice(t, "A"), newDevice(t, "B")
	items := make([]*domain.ClipItem, 2*pageSize+1)
	for i := range items {
		items[i] = textItem(fmt.Sprintf("history %03d", i))
	}
	must(t, a.store.Clips().CreateBatch(ctx, items))
	s.mustSync(a, b)
	before := a.own()
	// 快照超过最长使用时间，本轮没有新批次，只重写快照。
	a.clock = offsetClock{by: snapshotMaxAge + time.Hour}
	added := false
	s.server.setFault(func(r *http.Request) (int, bool) {
		if r.Method == http.MethodPut && !added {
			added = true
			a.addText("captured during snapshot")
		}
		return 0, false
	})
	s.mustSync(a)
	s.server.setFault(nil)
	if own := a.own(); !added || own.Snap.Gen != before.Snap.Gen+1 || own.Snap.Seq != b.cursor(a).Seq {
		t.Fatalf("前置条件不成立: %t %+v %+v", added, before.Snap, own.Snap)
	}
	if a.mustFind("captured during snapshot").Meta.Dirty == domain.SyncClean {
		t.Error("只进入快照的内容不应标为已上传")
	}
	s.mustSync(a, b)
	b.mustFind("captured during snapshot")
}

func (d *device) cursor(of *device) streamCursor {
	d.t.Helper()
	var c streamCursor
	_, err := loadJSON(context.Background(), d.store.Sync(), cursorKey+of.own().Dir, &c)
	must(d.t, err)
	return c
}

/** TestMissingMediaSurvivesLaterFailure 验证某批缺少图片的记录与游标一起提交，随后的批次读取失败时不会遗忘。 */
func TestMissingMediaSurvivesLaterFailure(t *testing.T) {
	t.Parallel()
	s := newSpace(t)
	a, b := newDevice(t, "A"), newDevice(t, "B")
	s.mustSync(a, b)
	a.addImage(9, "shot")
	s.mustSync(a)
	prefix := "/dav/" + davSpace + "/" + s.keys.name("root") + "/" + a.own().Dir + "/"
	files, dirs := s.server.snapshot()
	delete(files, prefix+s.keys.name("media", sumHex(testPNG(t, 9))))
	s.server.restore(files, dirs)
	a.addText("later")
	s.mustSync(a)
	last := prefix + s.keys.name(a.own().Dir, "batch", fmt.Sprint(a.own().Seq))
	s.server.setFault(func(r *http.Request) (int, bool) {
		if r.Method == http.MethodGet && r.URL.Path == last {
			return http.StatusServiceUnavailable, false
		}
		return 0, false
	})
	if _, err := s.sync(b); err == nil {
		t.Fatal("前置条件不成立：第二批应读取失败")
	}
	s.server.setFault(nil)
	if c := b.cursor(a); c.Reload != reloadNext {
		t.Errorf("缺少的图片应留待新快照补取: %+v", c)
	}
}

/**
 * TestRecopyReachesDeviceAfterRetention 验证对端按自己的保留策略清掉条目之后，再次复制仍能把完整内容送达，
 * 图片与文本相同。
 */
func TestRecopyReachesDeviceAfterRetention(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := newSpace(t)
	a, b := newDevice(t, "A"), newDevice(t, "B")
	a.addText("snippet")
	shot := a.addImage(7, "shot")
	s.mustSync(a, b)
	old := b.mustFind("snippet").Meta.Version
	_, err := b.store.DB().Exec(`UPDATE clip_items SET last_copied_at = 1`)
	must(t, err)
	b.addText("newer on b")
	if _, err := b.store.Clips().EnforceRetention(ctx, 1, 0, time.Now()); err != nil {
		t.Fatal(err)
	}
	b.keepAfter = time.Now()
	s.mustSync(b, a)
	wantTexts(t, b, "newer on b")

	a.recopy("snippet", time.Now().Add(time.Second))
	shot.LastCopiedAt = time.Now().Add(time.Second)
	if dup, err := a.store.Clips().UpsertByHash(ctx, shot); err != nil || !dup {
		t.Fatalf("upsert: %t %v", dup, err)
	}
	s.mustSync(a, b)
	if got := b.mustFind("snippet"); got.Meta.Version != old {
		t.Errorf("重新复制不应产生新版本: %+v", got.Meta)
	}
	b.mustFind("shot")
	if seq := a.own().Seq; s.mustSync(a, b, a, b).Downloaded != 0 || a.own().Seq != seq {
		t.Error("送达之后不应继续产生流量")
	}
}

// ---------- 标识合并 ----------

/**
 * TestMergeTombWaitsForSurvivor 验证接收方没有保留下来的条目时不执行合并墓碑。
 * 关闭图片同步的设备只有自己截取的那一份，删除它就等于丢失；重新开启后两个标识正常合并。
 */
func TestMergeTombWaitsForSurvivor(t *testing.T) {
	t.Parallel()
	for _, transport := range []string{"webdav", "lan"} {
		t.Run(transport, func(t *testing.T) {
			t.Parallel()
			s := newSpace(t)
			a, c := newDevice(t, "A"), newDevice(t, "C")
			sync := func(devices ...*device) {
				t.Helper()
				if transport == "lan" {
					exchangeLAN(t, a, c)
					return
				}
				s.mustSync(devices...)
			}
			c.addImage(5, "shot")
			c.assignUUID("shot", largeUUID)
			s.mustSync(c)
			c.images = false
			a.addImage(5, "shot")
			a.assignUUID("shot", smallUUID)
			// A 合并两个标识，为 C 的标识发布墓碑。
			s.mustSync(a)
			if got := a.mustFind("shot"); got.Meta.UUID != smallUUID {
				t.Fatalf("前置条件不成立: %+v", got.Meta)
			}
			sync(a, c)
			if got := c.find("shot"); got == nil || got.Meta.UUID != largeUUID || c.trash() != 0 {
				t.Fatalf("C 唯一的一份被合并墓碑删除，回收站 %d", c.trash())
			}
			sync(c, a)
			c.images = true
			sync(c, a, c)
			if a.state() != c.state() || c.mustFind("shot").Meta.UUID != smallUUID || c.trash() != 0 {
				t.Errorf("开启图片后应合并为一条:\n%s\n回收站 %d", diff(a.state(), c.state()), c.trash())
			}
		})
	}
}

/**
 * TestMergedThenDeleted 验证合并之后用户删除或移入私密时，只持有被合并标识的设备同样跟随，
 * 与两份墓碑的到达顺序无关；那台设备随后又复制过同一内容时则保留。
 */
func TestMergedThenDeleted(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		act   func(a *device)
		reuse bool
	}{
		"删除":     {act: func(a *device) { a.remove("shared") }},
		"移入私密":   {act: func(a *device) { a.seal("shared") }},
		"删除后又复制": {act: func(a *device) { a.remove("shared") }, reuse: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newSpace(t)
			a, c := newDevice(t, "A"), newDevice(t, "C")
			c.addText("shared")
			c.assignUUID("shared", largeUUID)
			s.mustSync(c)
			a.addText("shared")
			a.assignUUID("shared", smallUUID)
			s.mustSync(a)
			tc.act(a)
			if tc.reuse {
				c.recopy("shared", time.Now().Add(time.Minute))
			}
			s.mustSync(a, c, a, c, a)
			if tc.reuse {
				c.mustFind("shared")
				if a.state() != c.state() {
					t.Errorf("未收敛:\n%s", diff(a.state(), c.state()))
				}
				return
			}
			if a.find("shared") != nil || c.find("shared") != nil {
				t.Errorf("已删除的内容不应再出现: A=%q C=%q", a.texts(), c.texts())
			}
			fresh := newDevice(t, "F")
			s.mustSync(fresh)
			wantTexts(t, fresh)
		})
	}
}

/**
 * TestMergeTombBeforeSurvivor 直接投递乱序的记录：合并墓碑先到时登记等待，保留方写入后再执行，沿合并链同样成立。
 */
func TestMergeTombBeforeSurvivor(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d := newDevice(t, "A")
	origin := "11111111-1111-4111-8111-111111111111"
	now := time.Now().UnixNano()
	clip := func(uuid, text string, at int64) []byte {
		w := wireClip{recordMeta: recordMeta{UUID: uuid, Stamp: stamp{At: at, N: 1, Origin: origin}},
			Type: domain.ContentTypeText, Title: text, Text: text, Created: now, Copied: now}
		raw, err := marshal(w)
		must(t, err)
		return raw
	}
	merged := func(uuid, keep string) wireTomb {
		return wireTomb{recordMeta: recordMeta{UUID: uuid, Stamp: stamp{At: now + 1, N: 2, Origin: origin}}, Entity: domain.SyncEntityClip, Keep: keep}
	}
	apply := func(b body) {
		t.Helper()
		_, err := (&merger{store: d.store, via: domain.SyncTransportWebDAV}).apply(ctx, b, nil)
		must(t, err)
	}
	waiting := func() int {
		states, err := d.store.Sync().StatesWithPrefix(ctx, stateMergePrefix)
		must(t, err)
		return len(states)
	}
	apply(body{Clips: rawList(clip(largeUUID, "old text", now))})
	apply(body{Tombs: []wireTomb{merged(largeUUID, middleUUID)}})
	apply(body{Tombs: []wireTomb{merged(middleUUID, smallUUID)}})
	wantTexts(t, d, "old text")
	if waiting() != 2 {
		t.Errorf("两份墓碑都应登记等待: %d", waiting())
	}
	// 保留方已经被编辑过，内容不同，只能凭墓碑认出两者的关系。
	apply(body{Clips: rawList(clip(smallUUID, "edited text", now+5))})
	wantTexts(t, d, "edited text")
	if waiting() != 0 {
		t.Errorf("处理后不应留下登记: %d", waiting())
	}

	// 指向自己、指向分组或标识不合法的合并关系一律拒绝。
	board := merged(middleUUID, smallUUID)
	board.Entity = domain.SyncEntityPinboard
	sum, err := (&merger{store: d.store, via: domain.SyncTransportWebDAV}).apply(ctx, body{Tombs: []wireTomb{
		merged(smallUUID, smallUUID), merged(smallUUID, "../x"), board,
	}}, nil)
	must(t, err)
	if sum.Rejected != 3 {
		t.Errorf("应拒绝不合法的合并关系: %+v", sum)
	}
	wantTexts(t, d, "edited text")
}

func rawList(items ...[]byte) (out []json.RawMessage) {
	for _, it := range items {
		out = append(out, it)
	}
	return out
}

/**
 * TestConflictFollowsMerge 验证条目合并改用新标识后，旧标识下的冲突副本随之转移，条目移入私密分组时一并清除。
 */
func TestConflictFollowsMerge(t *testing.T) {
	t.Parallel()
	s := newSpace(t)
	a, b, c := newDevice(t, "A"), newDevice(t, "B"), newDevice(t, "C")
	a.addText("base")
	a.assignUUID("base", largeUUID)
	s.mustSync(a, b)
	a.editText(a.mustFind("base").Item.ID, "SECRETDRAFT")
	time.Sleep(2 * time.Millisecond)
	b.editText(b.mustFind("base").Item.ID, "final")
	s.mustSync(a, b, a)
	c.addText("final")
	c.assignUUID("final", smallUUID)
	s.mustSync(c, a, b)
	for _, d := range []*device{a, b} {
		if got := d.mustFind("final"); got.Meta.UUID != smallUUID || len(d.conflicts()) != 1 {
			t.Fatalf("前置条件不成立: %+v %d", got.Meta, len(d.conflicts()))
		}
		if got := d.conflicts()[0].Meta.UUID; got != smallUUID {
			t.Errorf("%s 的冲突副本应归属新标识: %s", d.name, got)
		}
		d.seal("final")
		if list := d.conflicts(); len(list) != 0 {
			t.Errorf("%s 移入私密后仍留有明文副本: %q", d.name, list[0].Item.ContentText)
		}
	}
}

// ---------- 切换传输方式 ----------

/**
 * TestLANThenWebDAV 验证经局域网收到的条目、修改、复制时间、分组与删除，在切回 WebDAV 后继续送达其他设备。
 */
func TestLANThenWebDAV(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := newSpace(t)
	a, b, c := newDevice(t, "A"), newDevice(t, "B"), newDevice(t, "C")
	for _, text := range []string{"edited", "removed", "recopied"} {
		a.addText(text)
	}
	s.mustSync(a, c)
	exchangeLAN(t, a, b)
	b.addText("from b over lan")
	b.editText(b.mustFind("edited").Item.ID, "edited on b")
	b.remove("removed")
	later := time.Now().Add(time.Minute).UTC()
	b.recopy("recopied", later)
	must(t, b.store.Clips().CreatePinboard(ctx, &domain.Pinboard{Name: "来自 B"}))
	// A 有一项还没有上传的修改，在局域网上被更新的版本覆盖。
	must(t, a.store.Clips().UpdateTitle(ctx, a.mustFind("edited").Item.ID, "pending"))
	time.Sleep(2 * time.Millisecond)
	b.editText(b.mustFind("edited on b").Item.ID, "edited twice on b")
	exchangeLAN(t, a, b)
	if mine, theirs := exchangeLAN(t, a, b); mine.Downloaded+theirs.Downloaded != 0 {
		t.Errorf("待上传标记不应引起局域网重复传输: %+v %+v", mine, theirs)
	}
	s.mustSync(a, c, a)
	if a.state() != c.state() || a.state() != b.state() {
		t.Errorf("切回 WebDAV 后未收敛:\n%s\n---\n%s", diff(a.state(), c.state()), diff(a.state(), b.state()))
	}
	if got := c.mustFind("recopied"); !got.Item.LastCopiedAt.Equal(later) {
		t.Errorf("复制时间未送达: %v", got.Item.LastCopiedAt)
	}
	seq := a.own().Seq
	if s.mustSync(a, c); a.own().Seq != seq {
		t.Error("上传后不应继续产生批次")
	}
}

// ---------- 复制的资料库 ----------

/** clone 复制资料库目录，得到内容与标识完全相同的另一份。 */
func (d *device) clone(name string) *device {
	d.t.Helper()
	must(d.t, d.store.Close())
	dir := d.t.TempDir()
	must(d.t, os.CopyFS(dir, os.DirFS(d.dir)))
	store, err := storage.Open(d.dir)
	must(d.t, err)
	d.store = store
	d.t.Cleanup(func() { _ = store.Close() })
	other, err := storage.Open(dir)
	must(d.t, err)
	d.t.Cleanup(func() { _ = other.Close() })
	return &device{t: d.t, name: name, dir: dir, store: other, images: d.images, id: d.id, compact: d.compact, clock: d.clock}
}

/** bind 以给定的硬件标识启动一次引擎，返回设备标识是否更换。 */
func (d *device) bind(machine string) bool {
	d.t.Helper()
	e, err := New(Config{Store: d.store, Settings: domain.DefaultAppSettings, MachineID: func() (string, error) { return machine, nil }})
	must(d.t, err)
	must(d.t, e.Stop(context.Background()))
	id, err := d.store.Sync().DeviceID(context.Background())
	must(d.t, err)
	changed := id != d.id
	d.id = id
	return changed
}

/**
 * TestClonedLibrary 验证资料库被复制后两份并发编辑同一条时双方内容都保留：换到另一台电脑时在启动时更换标识，
 * 取不到硬件标识或在同一台电脑上恢复旧资料库时，由写入流分叉识别。先后相继的编辑不产生多余的冲突。
 */
func TestClonedLibrary(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		machine     string
		cloneFirst  bool
		wantRebound bool
	}{
		"另一台电脑":     {machine: "machine-2", wantRebound: true},
		"同一台电脑":     {machine: "machine-1"},
		"取不到硬件标识":   {machine: ""},
		"复制的一方先行同步": {machine: "", cloneFirst: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newSpace(t)
			a, peer := newDevice(t, "A"), newDevice(t, "P")
			a.bind("machine-1")
			a.addText("shared")
			a.addText("sequential")
			a.addText("untouched")
			s.mustSync(a, peer)
			b := a.clone("B")
			if changed := b.bind(tc.machine); changed != tc.wantRebound {
				t.Fatalf("更换设备标识 = %t", changed)
			}
			a.editText(a.mustFind("shared").Item.ID, "edit on old mac")
			time.Sleep(2 * time.Millisecond)
			b.editText(b.mustFind("shared").Item.ID, "edit on new mac")
			b.addText("only on new mac")
			first, second := a, b
			if tc.cloneFirst {
				first, second = b, a
			}
			s.mustSync(first, second, first, peer)
			if a.id == b.id {
				t.Fatal("两份资料库必须使用不同的设备标识")
			}
			s.mustSync(a, b, peer, a, b)
			a.mustFind("edit on new mac")
			b.mustFind("edit on new mac")
			keepers := []*device{a, b}
			if tc.cloneFirst {
				// 落败的修改没有上传过，由持有它的那台保留副本。
				keepers = keepers[:1]
			}
			for _, d := range keepers {
				if list := d.conflicts(); len(list) != 1 || list[0].Item.ContentText != "edit on old mac" {
					t.Errorf("%s 应保留较早的修改: %+v", d.name, list)
				}
			}
			if a.state() != b.state() || a.state() != peer.state() || peer.find("only on new mac") == nil {
				t.Errorf("未收敛:\n%s\n---\n%s", diff(a.state(), b.state()), diff(a.state(), peer.state()))
			}

			// 更换标识之后，各设备依次编辑属于正常使用。
			last := "sequential"
			for i, d := range []*device{b, a, peer, b} {
				next := fmt.Sprintf("sequential %d", i+1)
				d.editText(d.mustFind(last).Item.ID, next)
				s.mustSync(d, a, b, peer)
				last = next
			}
			for _, d := range []*device{a, b, peer} {
				d.mustFind("sequential 4")
				for _, c := range d.conflicts() {
					if strings.HasPrefix(c.Item.ContentText, "sequential") {
						t.Errorf("%s 把先后相继的编辑当作冲突: %q", d.name, c.Item.ContentText)
					}
				}
			}
		})
	}
}

/** TestClonedBeforeFirstSync 验证资料库在首次同步之前就被复制、又取不到硬件标识时，凭目录中的设备标识认出。 */
func TestClonedBeforeFirstSync(t *testing.T) {
	t.Parallel()
	s := newSpace(t)
	a := newDevice(t, "A")
	a.addText("shared")
	b := a.clone("B")
	a.editText(a.mustFind("shared").Item.ID, "edit on A")
	time.Sleep(2 * time.Millisecond)
	b.editText(b.mustFind("shared").Item.ID, "edit on B")
	s.mustSync(a, b, a)
	if a.id == b.id {
		t.Fatal("两份资料库必须使用不同的设备标识")
	}
	for _, d := range []*device{a, b} {
		d.mustFind("edit on B")
		if list := d.conflicts(); len(list) != 1 || list[0].Item.ContentText != "edit on A" {
			t.Errorf("%s 应保留较早的修改: %+v", d.name, list)
		}
	}
	if a.state() != b.state() {
		t.Errorf("未收敛:\n%s", diff(a.state(), b.state()))
	}
}

/**
 * TestMachineBinding 验证绑定只保存加盐摘要，取不到硬件标识时不更换标识，局域网身份随电脑更换。
 */
func TestMachineBinding(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d := newDevice(t, "A")
	const machine = "9D5E3F10-AAAA-BBBB-CCCC-0123456789AB"
	if d.bind("") || d.bind(machine) || d.bind(machine) || d.bind("") {
		t.Error("首次绑定与取不到标识时都不应更换")
	}
	saved, err := d.store.Sync().State(ctx, stateMachine)
	must(t, err)
	if strings.Contains(strings.ToLower(saved), strings.ToLower(machine)) || len(saved) < 64 {
		t.Errorf("不得保存硬件标识本身: %q", saved)
	}
	if !d.bind("other") || d.bind("other") || !d.bind(machine) {
		t.Error("所在电脑变化时应更换一次")
	}
	if id, err := systemMachineID(); err == nil && id == "" {
		t.Error("系统标识不应为空")
	}

	dir := filepath.Join(t.TempDir(), "id")
	print := func(machine string) string {
		t.Helper()
		id, err := loadIdentity(dir, machine, rand.Reader)
		must(t, err)
		info, err := os.Stat(filepath.Join(dir, identityFileName))
		must(t, err)
		if info.Mode().Perm() != 0o600 {
			t.Errorf("权限 %v", info.Mode())
		}
		return id.fingerprint
	}
	unbound := print("")
	if print("one") != unbound || print("one") != unbound || print("") != unbound {
		t.Error("补记所属电脑不应更换身份")
	}
	if moved := print("two"); moved == unbound || print("two") != moved {
		t.Error("复制到另一台电脑的身份应重新生成一次")
	}
}

/**
 * TestLANPeerRenewsDeviceID 验证已配对设备更换设备标识后凭证书继续同步，记录随之更新且不重复。
 */
func TestLANPeerRenewsDeviceID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	bus := newBus()
	a, b := newNode(t, bus, "Alpha"), newNode(t, bus, "Beta")
	pairNodes(t, a, b)
	must(t, b.engine.Stop(ctx))
	id, err := renewDevice(ctx, b.store.Sync(), sharedAll, func(*storage.SyncTx) error { return nil })
	must(t, err)
	must(t, b.engine.Start(ctx, Credentials{}))
	b.addText("after renewal")
	b.nearbyID("Alpha")
	must(t, b.engine.SyncNow(ctx))
	a.mustFind("after renewal")
	if p := a.peers(); len(p) != 1 || p[0].DeviceID != id {
		t.Errorf("配对记录应更新为新标识: %+v", p)
	}
}

// ---------- 时钟偏差 ----------

/**
 * TestClockSkewKeepsDeletion 验证一台设备时钟偏快时，其他设备看着它的内容执行的删除与移入私密仍然生效，
 * 从回收站恢复也能传播。
 */
func TestClockSkewKeepsDeletion(t *testing.T) {
	t.Parallel()
	s := newSpace(t)
	a, b := newDevice(t, "A"), newDevice(t, "B")
	for _, text := range []string{"removed", "sealed", "restored"} {
		a.addText(text)
	}
	s.mustSync(a, b)
	// B 的时钟快十分钟，并在 B 上再次复制过这些条目。
	for _, text := range []string{"removed", "sealed", "restored"} {
		b.recopy(text, time.Now().Add(10*time.Minute))
	}
	s.mustSync(b, a)
	a.remove("removed")
	a.seal("sealed")
	s.mustSync(a, b, a, b, a)
	for _, d := range []*device{a, b} {
		wantTexts(t, d, "restored")
	}
	fresh := newDevice(t, "F")
	s.mustSync(fresh)
	wantTexts(t, fresh, "restored")

	a.remove("restored")
	s.mustSync(a, b)
	wantTexts(t, b)
	ids := trashIDs(t, a)
	must(t, a.store.Clips().Restore(context.Background(), ids))
	s.mustSync(a, b, a)
	wantTexts(t, b, "restored", "removed")
	if a.state() != b.state() {
		t.Errorf("恢复未传播:\n%s", diff(a.state(), b.state()))
	}
}

/**
 * TestFutureRecordsArePostponed 验证时间超前过多的记录暂不写入，也不会推高本机的逻辑时钟，
 * 时间到达后自动取回；两种传输规则一致。
 */
func TestFutureRecordsArePostponed(t *testing.T) {
	t.Parallel()
	s := newSpace(t)
	a, b := newDevice(t, "A"), newDevice(t, "B")
	a.addText("normal")
	s.mustSync(a, b)
	const ahead = 3 * 24 * time.Hour
	b.editText(b.mustFind("normal").Item.ID, "from a broken clock")
	b.addText("another")
	_, err := b.store.DB().Exec(`UPDATE clip_items SET sync_updated_at = ?, last_copied_at = ?, sync_dirty = 1`,
		time.Now().Add(ahead).UnixNano(), time.Now().Add(ahead).UnixNano())
	must(t, err)
	s.mustSync(b)
	if sum := s.mustSync(a); sum.SkippedClock != 2 || sum.Rejected != 0 {
		t.Errorf("应暂缓两条并如实计数: %+v", sum)
	}
	wantTexts(t, a, "normal")
	if mine, _ := exchangeLAN(t, a, b); mine.SkippedClock != 2 {
		t.Errorf("局域网应同样暂缓: %+v", mine)
	}
	wantTexts(t, a, "normal")
	a.editText(a.mustFind("normal").Item.ID, "edited meanwhile")
	if at := a.mustFind("edited meanwhile").Meta.UpdatedAt; at.After(time.Now().Add(time.Minute)) {
		t.Errorf("本机时钟不应被推高: %v", at)
	}

	// 时间到达之后不需要对方再做任何事。
	a.clock = offsetClock{by: ahead}
	s.mustSync(a)
	wantTexts(t, a, "from a broken clock", "another")
	if list := a.conflicts(); len(list) != 1 || list[0].Item.ContentText != "edited meanwhile" {
		t.Errorf("期间的修改应保留为冲突副本: %+v", list)
	}
	if c := a.cursor(b); c.RetryAt != 0 {
		t.Errorf("取回后不应继续重读: %+v", c)
	}
}

/** aheadClip 让设备持有一条时间领先真实时间的记录。 */
func (d *device) aheadClip(text string, by time.Duration) {
	d.t.Helper()
	d.addText(text)
	at := time.Now().Add(by).UnixNano()
	_, err := d.store.DB().Exec(`UPDATE clip_items SET sync_updated_at = ?, last_copied_at = ?, sync_dirty = 1 WHERE id = ?`, at, at, d.mustFind(text).Item.ID)
	must(d.t, err)
}

/**
 * TestClockProblemStaysVisible 验证时钟不准的提示持续到缺少的记录补齐为止。Summary.SkippedClock 只在读到记录的那一轮非零，
 * 界面若只看最近一轮的结果，下一轮之后就会显示一切正常。两种传输都要成立，WebDAV 在重启之后也要成立。
 */
func TestClockProblemStaysVisible(t *testing.T) {
	t.Parallel()
	const ahead = 3 * 24 * time.Hour
	ctx := context.Background()
	t.Run("WebDAV", func(t *testing.T) {
		t.Parallel()
		server := newDAVServer(t)
		a, b := newDevice(t, "A"), newDevice(t, "B")
		a.aheadClip("from the future", ahead)
		clock := newManualClock()
		start := func(d *device, clock Clock) *Engine {
			e := newTestEngine(t, d, Config{Settings: davSettings(server), HTTPTransport: http.DefaultTransport, Clock: clock})
			must(t, e.Start(ctx, davCred(server)))
			must(t, e.SyncNow(ctx))
			return e
		}
		start(a, nil)
		e := start(b, clock)
		for range 2 {
			must(t, e.SyncNow(ctx))
		}
		st := e.Status()
		if st.LastSummary.SkippedClock != 0 || b.find("from the future") != nil {
			t.Fatalf("前提不成立: %+v", st.LastSummary)
		}
		if until := time.Until(st.ClockHeldUntil); until < ahead-25*time.Hour || until > ahead {
			t.Errorf("应持续说明仍有记录没有写入: %v", st.ClockHeldUntil)
		}
		must(t, e.Stop(ctx))
		if e = start(b, clock); e.Status().ClockHeldUntil.IsZero() {
			t.Error("重启之后仍应说明")
		}
		clock.advance(ahead)
		must(t, e.SyncNow(ctx))
		if b.find("from the future") == nil || !e.Status().ClockHeldUntil.IsZero() {
			t.Errorf("补齐之后应恢复正常: %v", e.Status().ClockHeldUntil)
		}
	})
	t.Run("局域网", func(t *testing.T) {
		t.Parallel()
		bus := newBus()
		a, b := newNode(t, bus, "Alpha"), newNode(t, bus, "Beta")
		a.aheadClip("from the future", ahead)
		pairNodes(t, a, b)
		must(t, b.engine.SyncNow(ctx))
		must(t, b.engine.SyncNow(ctx))
		if b.find("from the future") != nil || b.engine.Status().ClockHeldUntil.IsZero() {
			t.Errorf("局域网同样应说明: %+v", b.engine.Status())
		}
	})
}

// ---------- 随机化测试发现的相邻缺陷 ----------

/** enforce 让设备只保留最近 keep 条。 */
func (d *device) enforce(keep domain.RetentionCount) {
	d.t.Helper()
	_, err := d.store.Clips().EnforceRetention(context.Background(), keep, 0, time.Now())
	must(d.t, err)
}

/** TestImagesSentBeforeToggleAreNotLost 验证关闭图片同步后重写快照，重新开启时会补发此前上传过的图片。 */
func TestImagesSentBeforeToggleAreNotLost(t *testing.T) {
	t.Parallel()
	s := newSpace(t)
	a, b := newDevice(t, "A"), newDevice(t, "B")
	s.mustSync(a)
	a.addImage(6, "shot")
	s.mustSync(a)
	a.images = false
	a.clock = offsetClock{by: snapshotMaxAge + time.Hour}
	s.mustSync(a, b)
	if b.find("shot") != nil {
		t.Fatal("前置条件不成立：新快照不应含图片")
	}
	a.images = true
	s.mustSync(a, b)
	b.mustFind("shot")
}

/** TestExpiredVersionIsNotReplacedByOlder 验证因保留策略跳过最新版本之后，不会接受其他设备转来的更旧版本。 */
func TestExpiredVersionIsNotReplacedByOlder(t *testing.T) {
	t.Parallel()
	d := newDevice(t, "A")
	now := time.Now()
	version := func(text string, n int64, copied time.Time) []byte {
		raw, err := marshal(wireClip{
			recordMeta: recordMeta{UUID: middleUUID, Stamp: stamp{At: now.UnixNano() + n, N: n, Origin: "11111111-1111-4111-8111-111111111111"}},
			Type:       domain.ContentTypeText, Title: text, Text: text, Created: 1, Copied: copied.UnixNano(),
		})
		must(t, err)
		return raw
	}
	apply := func(keepAfter time.Time, raw []byte) Summary {
		sum, err := (&merger{store: d.store, via: domain.SyncTransportWebDAV, keepAfter: keepAfter}).apply(context.Background(), body{Clips: rawList(raw)}, nil)
		must(t, err)
		return sum
	}
	old := now.Add(-time.Hour)
	apply(now.Add(-time.Minute), version("v2", 2, old))
	if sum := apply(time.Time{}, version("v1", 1, old)); sum.SkippedExpired != 1 || len(d.texts()) != 0 {
		t.Errorf("更旧的版本不应写入: %+v %q", sum, d.texts())
	}
	apply(time.Time{}, version("v2", 2, now))
	wantTexts(t, d, "v2")
	if states, err := d.store.Sync().StatesWithPrefix(context.Background(), stateExpiredPrefix); err != nil || len(states) != 0 {
		t.Errorf("写入之后不应留下登记: %v %v", states, err)
	}
}

/** TestBoardRevivalKeepsMembers 验证分组被一台设备删除、又因另一台的并发改名恢复时，期间归入的条目仍在组内。 */
func TestBoardRevivalKeepsMembers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := newSpace(t)
	a, b, c := newDevice(t, "A"), newDevice(t, "B"), newDevice(t, "C")
	must(t, a.store.Clips().CreatePinboard(ctx, &domain.Pinboard{Name: "组"}))
	a.addText("member")
	s.mustSync(a, b, c)
	board := func(d *device) domain.Pinboard {
		boards, err := d.store.Clips().ListPinboards(ctx)
		must(t, err)
		return boards[len(boards)-1]
	}
	own := board(a)
	must(t, a.store.Clips().AssignPinboard(ctx, a.mustFind("member").Item.ID, &own.ID))
	s.mustSync(a, c)
	must(t, b.store.Clips().DeletePinboard(ctx, board(b).ID, false, time.Now()))
	renamed := board(c)
	renamed.Name = "改名后的组"
	must(t, c.store.Clips().UpdatePinboard(ctx, &renamed))
	s.mustSync(b, a, c, a, b, a)
	if got := a.mustFind("member"); got.PinboardUUID == "" || a.state() != c.state() || a.state() != b.state() {
		t.Errorf("归属丢失:\n%s\n---\n%s", diff(a.state(), c.state()), diff(a.state(), b.state()))
	}
}

/**
 * TestLaggingDeviceRecoversPurgedContent 验证来源方已按保留策略清掉、但其他设备仍保留的内容，
 * 能够送达错过了那几批的落后设备。
 */
func TestLaggingDeviceRecoversPurgedContent(t *testing.T) {
	t.Parallel()
	s := newSpace(t)
	lag, holder, origin := newDevice(t, "A"), newDevice(t, "B"), newDevice(t, "C")
	origin.compact = 2
	s.mustSync(lag, holder, origin, lag, holder)
	origin.addText("precious")
	s.mustSync(origin, holder)
	for i := range 8 {
		origin.addText(fmt.Sprintf("filler %d", i))
		origin.enforce(1)
		s.mustSync(origin)
	}
	s.mustSync(lag)
	if lag.find("precious") != nil {
		t.Fatal("前置条件不成立：来源方应已清掉该内容")
	}
	holder.clock = offsetClock{by: snapshotMaxAge + time.Hour}
	s.mustSync(holder, lag)
	lag.mustFind("precious")
	if c := lag.cursor(holder); c.Reload != "" {
		t.Errorf("补取之后不应继续重读: %+v", c)
	}
}

/** TestDeletionAfterCopyTimeRewind 验证本机再次复制把超前的复制时间改回当前之后，删除仍然排在其他设备见过的时间之后。 */
func TestDeletionAfterCopyTimeRewind(t *testing.T) {
	t.Parallel()
	s := newSpace(t)
	a, b := newDevice(t, "A"), newDevice(t, "B")
	a.addText("snippet")
	s.mustSync(a, b)
	b.recopy("snippet", time.Now().Add(10*time.Minute))
	s.mustSync(b, a)
	a.recopy("snippet", time.Now())
	a.remove("snippet")
	s.mustSync(a, b, a, b)
	wantTexts(t, a)
	wantTexts(t, b)
}

/**
 * TestDerivedVersionDoesNotHideEdits 验证合并中派生的版本不冒用作者的设备标识：派生版本的时间来自时钟偏快的设备，
 * 若以作者署名，作者随后的编辑会被当作已经包含在内而悄悄丢弃。
 */
func TestDerivedVersionDoesNotHideEdits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := newSpace(t)
	a, fast := newDevice(t, "A"), newDevice(t, "B")
	a.addText("draft")
	s.mustSync(a, fast)
	// 快两小时的设备删除它，同时 A 改了标题，合并结果是以新版本恢复。
	fast.skewed(2*time.Hour, func() { fast.remove("draft") })
	must(t, a.store.Clips().UpdateTitle(ctx, a.mustFind("draft").Item.ID, "title"))
	s.mustSync(a, fast)
	a.editText(a.mustFind("draft").Item.ID, "edited by A")
	s.mustSync(fast, a, fast)
	kept := a.find("edited by A") != nil
	for _, c := range append(a.conflicts(), fast.conflicts()...) {
		kept = kept || c.Item.ContentText == "edited by A"
	}
	if !kept || a.state() != fast.state() {
		t.Errorf("A 的编辑无声消失，现有 %q，冲突 %d 份\n%s", a.texts(), len(a.conflicts()), diff(a.state(), fast.state()))
	}
}

/** TestRelayedTombKeepsUnseenEdits 验证转发删除时不扩大其范围：删除方不知情的修改不会因为转发方见过它而一并删除。 */
func TestRelayedTombKeepsUnseenEdits(t *testing.T) {
	t.Parallel()
	s := newSpace(t)
	a, c, d := newDevice(t, "A"), newDevice(t, "C"), newDevice(t, "D")
	a.addText("base")
	s.mustSync(a, c, d)
	a.editText(a.mustFind("base").Item.ID, "edited by A")
	s.mustSync(a, c)
	c.addText("newer")
	c.recopy("newer", time.Now().Add(time.Minute))
	c.enforce(1)
	wantTexts(t, c, "newer")
	time.Sleep(2 * time.Millisecond)
	d.remove("base")
	exchangeLAN(t, d, c)
	exchangeLAN(t, c, a)
	a.mustFind("edited by A")
}
