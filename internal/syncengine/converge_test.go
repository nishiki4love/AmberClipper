package syncengine

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/**
 * simulation 在多台设备上执行随机操作，并跟踪哪些正文仍然「有效」：
 * 被某台设备看着旧内容改掉或删掉的正文算作用户主动放弃，其余正文在任何情况下都不得消失。
 */
type simulation struct {
	t         *testing.T
	rng       *rand.Rand
	devices   []*device
	written   map[string]bool
	abandoned map[string]bool
	next      int
}

func newSimulation(t *testing.T, seed uint64, devices int) *simulation {
	sim := &simulation{t: t, rng: rand.New(rand.NewPCG(seed, 42)), written: map[string]bool{}, abandoned: map[string]bool{}}
	for i := range devices {
		sim.devices = append(sim.devices, newDevice(t, string(rune('A'+i))))
	}
	return sim
}

/** contentKey 标识一份内容：文本取正文，图片取文件摘要。 */
func contentKey(it *domain.ClipItem) string {
	if it.ContentType == domain.ContentTypeImage {
		sum, _ := mediaSum(it.MediaOriginalPath)
		return sum
	}
	return it.ContentText
}

func (sim *simulation) text() string {
	sim.next++
	text := fmt.Sprintf("text %04d", sim.next)
	sim.written[text] = true
	return text
}

/** step 在随机设备上执行一次随机操作。 */
func (sim *simulation) step() { sim.stepOn(sim.devices[sim.rng.IntN(len(sim.devices))]) }

/** stepOn 在指定设备上执行一次随机操作。 */
func (sim *simulation) stepOn(d *device) {
	t, ctx := sim.t, context.Background()
	repo := d.store.Clips()
	clips := d.clips()
	pick := func() *domain.ClipItem {
		if len(clips) == 0 {
			return nil
		}
		return &clips[sim.rng.IntN(len(clips))].Item
	}
	boards, err := repo.ListPinboards(ctx)
	must(t, err)
	custom := slices.DeleteFunc(boards, func(b domain.Pinboard) bool { return b.IsSystem })

	switch op := sim.rng.IntN(20); {
	case op < 5:
		d.addText(sim.text())
	case op < 7:
		// 两台设备各自采集到同一内容。
		text := sim.text()
		for _, other := range []*device{d, sim.devices[sim.rng.IntN(len(sim.devices))]} {
			if _, err := other.store.Clips().UpsertByHash(ctx, textItem(text)); err != nil {
				t.Fatal(err)
			}
		}
	case op < 11:
		if it := pick(); it != nil && it.ContentType == domain.ContentTypeText {
			sim.abandoned[it.ContentText] = true
			d.editText(it.ID, sim.text())
		}
	case op < 13:
		if it := pick(); it != nil {
			sim.abandoned[contentKey(it)] = true
			must(t, repo.SoftDelete(ctx, []int64{it.ID}, time.Now()))
		}
	case op == 13:
		if it := pick(); it != nil {
			must(t, repo.SetPinned(ctx, it.ID, !it.IsPinned))
		}
	case op == 14:
		must(t, repo.CreatePinboard(ctx, &domain.Pinboard{Name: fmt.Sprintf("board %d", sim.rng.IntN(1000))}))
	case op == 15:
		if it := pick(); it != nil && len(custom) > 0 {
			must(t, repo.AssignPinboard(ctx, it.ID, &custom[sim.rng.IntN(len(custom))].ID))
		}
	case op == 16:
		if len(custom) > 0 {
			must(t, repo.DeletePinboard(ctx, custom[sim.rng.IntN(len(custom))].ID, false, time.Now()))
		}
	case op == 17:
		if len(custom) > 0 {
			b := custom[sim.rng.IntN(len(custom))]
			b.Name = fmt.Sprintf("renamed %d", sim.rng.IntN(1000))
			must(t, repo.UpdatePinboard(ctx, &b))
		}
	case op == 18:
		if it := pick(); it != nil {
			it.LastCopiedAt = time.Now()
			if _, err := repo.UpsertByHash(ctx, it); err != nil {
				t.Fatal(err)
			}
		}
	default:
		if it := pick(); it != nil {
			must(t, repo.UpdateTitle(ctx, it.ID, "title "+fmt.Sprint(sim.rng.IntN(1000))))
		}
	}
}

/** check 确认全部设备一致，且没有任何有效正文消失。 */
func (sim *simulation) check() {
	t := sim.t
	t.Helper()
	first := sim.devices[0].state()
	for _, d := range sim.devices[1:] {
		if got := d.state(); got != first {
			t.Fatalf("%s 与 %s 未收敛:\n%s", sim.devices[0].name, d.name, diff(first, got))
		}
	}
	kept := map[string]bool{}
	for _, d := range sim.devices {
		for _, text := range d.texts() {
			kept[text] = true
		}
		for _, c := range d.conflicts() {
			kept[c.Item.ContentText] = true
		}
	}
	missing := 0
	clipTexts := 0
	for text := range sim.written {
		if sim.abandoned[text] {
			continue
		}
		clipTexts++
		if !kept[text] {
			missing++
			t.Errorf("正文 %q 无声消失", text)
		}
	}
	if clipTexts < 5 {
		t.Fatalf("前置条件不成立：有效正文过少 %d", clipTexts)
	}
}

/** keptContent 汇总除 except 之外各设备仍然可见的内容与冲突副本。 */
func (sim *simulation) keptContent(except *device) map[string]bool {
	kept := map[string]bool{}
	for _, d := range sim.devices {
		if d == except {
			continue
		}
		for _, c := range d.clips() {
			kept[contentKey(&c.Item)] = true
		}
		for _, c := range d.conflicts() {
			kept[contentKey(&c.Item)] = true
		}
	}
	return kept
}

/**
 * skewed 执行 fn，并把期间产生的时间改写成时钟偏差为 by 的设备会写下的值。触发器使用数据库的当前时间，无法直接注入。
 */
func (d *device) skewed(by time.Duration, fn func()) {
	d.t.Helper()
	if by == 0 {
		fn()
		return
	}
	db := d.store.DB()
	_, err := db.Exec(`CREATE TEMP TABLE was AS
		SELECT 'c' AS k, sync_uuid, sync_version, last_copied_at AS copied FROM clip_items
		UNION ALL SELECT 'b', sync_uuid, sync_version, 0 FROM pinboards
		UNION ALL SELECT 't' || entity, sync_uuid, sync_version, 0 FROM sync_tombstones`)
	must(d.t, err)
	fn()
	now := time.Now().Add(by).UnixNano()
	tx, err := db.Begin()
	must(d.t, err)
	defer func() { _ = tx.Rollback() }()
	unchanged := func(k string) string {
		return ` NOT EXISTS (SELECT 1 FROM was WHERE k = ` + k + ` AND was.sync_uuid = r.sync_uuid AND was.sync_version = r.sync_version)`
	}
	for _, stmt := range []string{
		`INSERT INTO sync_state (key, value, updated_at) VALUES ('applying_remote', '1', 0)`,
		`UPDATE clip_items AS r SET last_copied_at = MAX(last_copied_at, ?1)
			WHERE NOT EXISTS (SELECT 1 FROM was WHERE k = 'c' AND was.sync_uuid = r.sync_uuid AND was.copied = r.last_copied_at)`,
		`UPDATE clip_items AS r SET sync_updated_at = MAX(sync_updated_at, ?1) WHERE` + unchanged(`'c'`),
		`UPDATE pinboards AS r SET sync_updated_at = MAX(sync_updated_at, ?1) WHERE` + unchanged(`'b'`),
		`UPDATE sync_tombstones AS r SET deleted_at = MAX(deleted_at, ?1) WHERE` + unchanged(`'t' || r.entity`),
		`DELETE FROM sync_state WHERE key = 'applying_remote'`,
		`DROP TABLE was`,
	} {
		args := []any{now}
		if !strings.Contains(stmt, "?1") {
			args = nil
		}
		_, err := tx.Exec(stmt, args...)
		must(d.t, err)
	}
	must(d.t, tx.Commit())
}

/**
 * TestRandomConvergenceMixed 在随机操作之上叠加真实使用中会同时出现的条件：图片开关来回切换、一台设备保留条数很少、
 * 一台设备时钟偏快、局域网与 WebDAV 交替使用、资料库中途被复制到另一台电脑。
 *
 * 结束后没有保留策略的设备必须完全一致，有保留策略的设备只能少、不能不同；仍然有效的内容不得消失；
 * 看着最终状态执行的删除必须在全部设备上生效；再次复制的内容必须到达已经清掉它的设备。
 */
func TestRandomConvergenceMixed(t *testing.T) {
	t.Parallel()
	for seed := uint64(1); seed <= 4; seed++ {
		t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			sim := newSimulation(t, seed, 3)
			a, fast, small := sim.devices[0], sim.devices[1], sim.devices[2]
			skew := map[*device]time.Duration{fast: time.Duration(sim.rng.IntN(20)) * time.Hour}
			const keep = 6
			s := newSpace(t)
			for _, d := range sim.devices {
				d.compact = 5
				d.bind("machine-" + d.name)
			}
			act := func(d *device, fn func()) { d.skewed(skew[d], fn) }
			pick := func() *device { return sim.devices[sim.rng.IntN(len(sim.devices))] }
			addImage := func(d *device, shade uint8) {
				sum := sumHex(testPNG(t, shade))
				sim.written[sum] = true
				act(d, func() {
					for _, c := range d.clips() {
						if contentKey(&c.Item) == sum {
							return
						}
					}
					d.addImage(shade, fmt.Sprintf("shot %d", shade))
				})
			}
			for i := range 110 {
				if i == 60 {
					other := a.clone("D")
					if seed%2 == 0 {
						other.bind("machine-D")
					}
					sim.devices = append(sim.devices, other)
					// 两份各自继续使用。取不到硬件标识时由写入流分叉识别，局域网没有这种依据，因此先经过 WebDAV。
					for range 4 {
						sim.stepOn(a)
						sim.stepOn(other)
					}
					a.images = true
					a.addText(sim.text())
					s.mustSync(a, other)
					if a.id == other.id {
						t.Fatal("两份资料库必须使用不同的设备标识")
					}
				}
				d := sim.devices[sim.rng.IntN(len(sim.devices))]
				act(d, func() { sim.stepOn(d) })
				switch op := sim.rng.IntN(12); {
				case op < 2:
					shade := uint8(1 + sim.rng.IntN(200))
					addImage(pick(), shade)
					addImage(pick(), shade)
				case op == 2:
					d := pick()
					d.images = !d.images
				case op == 3:
					// 其他设备还没有收到的内容随清理消失，属于用户设置的结果。
					kept := sim.keptContent(small)
					var held []domain.ClipItem
					for _, c := range small.clips() {
						held = append(held, c.Item)
					}
					for _, c := range small.conflicts() {
						held = append(held, c.Item)
					}
					for _, it := range held {
						if key := contentKey(&it); !kept[key] {
							sim.abandoned[key] = true
						}
					}
					if _, err := small.store.Clips().EnforceRetention(ctx, keep, 0, time.Now()); err != nil {
						t.Fatal(err)
					}
				case op < 6:
					x, y := pick(), pick()
					if x.id != y.id {
						exchangeLAN(t, x, y)
					}
				case op < 9:
					s.mustSync(pick())
				}
				floor, err := small.store.Sync().RetentionFloor(ctx, keep)
				must(t, err)
				small.keepAfter = floor
			}
			small.keepAfter = time.Time{}
			for _, d := range sim.devices {
				d.images = true
			}
			settle := func() {
				t.Helper()
				for range 5 {
					s.mustSync(sim.devices...)
				}
			}
			// 时间超前的条目在本机再次复制会回到当前时间，先后顺序因设备而异，不影响内容。
			copied := regexp.MustCompile(` copied=\d+`)
			view := func(d *device) string { return copied.ReplaceAllString(d.state(), "") }
			compare := func(stage string) {
				t.Helper()
				want := view(a)
				lines := strings.Split(want, "\n")
				for _, d := range sim.devices[1:] {
					got := view(d)
					if d != small && got != want {
						t.Fatalf("%s：%s 未收敛:\n%s", stage, d.name, diff(want, got))
					}
					for _, l := range strings.Split(got, "\n") {
						if !slices.Contains(lines, l) {
							t.Fatalf("%s：%s 的内容与其他设备不同:\n%s", stage, d.name, diff(want, got))
						}
					}
				}
			}
			for _, d := range sim.devices {
				// 让每台设备都重写一次快照，落后的设备才能从其他设备那里补齐来源方已经清掉的内容。
				d.clock = offsetClock{by: snapshotMaxAge + time.Hour}
			}
			settle()
			compare("最终状态")
			kept := sim.keptContent(nil)
			for key := range sim.written {
				if !sim.abandoned[key] && !kept[key] {
					t.Errorf("内容 %q 无声消失", key)
				}
			}

			gone := map[string]bool{}
			for _, d := range sim.devices {
				clips := d.clips()
				c := clips[sim.rng.IntN(len(clips))]
				gone[contentKey(&c.Item)] = true
				act(d, func() { must(t, d.store.Clips().SoftDelete(ctx, []int64{c.Item.ID}, time.Now())) })
			}
			settle()
			compare("删除之后")
			for _, d := range sim.devices {
				for _, c := range d.clips() {
					if gone[contentKey(&c.Item)] {
						t.Errorf("%s 上重新出现了已删除的内容 %q", d.name, contentKey(&c.Item))
					}
				}
			}

			have := map[string]bool{}
			for _, c := range small.clips() {
				have[c.Meta.UUID] = true
			}
			for _, c := range a.clips() {
				if c.Item.ContentType == domain.ContentTypeText && !have[c.Meta.UUID] {
					a.recopy(c.Item.ContentText, time.Now())
					s.mustSync(a, small)
					small.mustFind(c.Item.ContentText)
					break
				}
			}
		})
	}
}

/**
 * TestRandomConvergenceWebDAV 以固定种子执行随机操作、随机同步时机、随机网络故障与中途取消，
 * 最终全部设备必须一致，且并发修改都有去处。
 */
func TestRandomConvergenceWebDAV(t *testing.T) {
	t.Parallel()
	for _, devices := range []int{2, 3} {
		for seed := uint64(1); seed <= 4; seed++ {
			t.Run(fmt.Sprintf("devices=%d/seed=%d", devices, seed), func(t *testing.T) {
				t.Parallel()
				sim := newSimulation(t, seed, devices)
				for _, d := range sim.devices {
					d.compact = 6
				}
				s := newSpace(t)
				s.server.noMove = seed%4 == 0
				faults := rand.New(rand.NewPCG(seed, 7))
				for range 90 {
					sim.step()
					if sim.rng.IntN(3) != 0 {
						continue
					}
					d := sim.devices[sim.rng.IntN(len(sim.devices))]
					ctx, cancel := context.WithCancel(context.Background())
					budget := 1 << 30
					if sim.rng.IntN(3) == 0 {
						budget = sim.rng.IntN(25)
					}
					s.server.setFault(func(r *http.Request) (int, bool) {
						if budget--; budget < 0 {
							cancel()
							return http.StatusServiceUnavailable, true
						}
						if faults.IntN(15) == 0 {
							return http.StatusServiceUnavailable, faults.IntN(2) == 0
						}
						return 0, false
					})
					_, _ = s.syncCtx(ctx, d)
					cancel()
					if sim.rng.IntN(12) == 0 {
						d.reopen()
					}
				}
				s.server.setFault(nil)
				for range 4 {
					for _, d := range sim.devices {
						_, _ = s.sync(d)
					}
				}
				s.mustSync(sim.devices...)
				sim.check()
				{
					want := sim.devices[0].texts()
					fresh := newDevice(t, "fresh")
					s.mustSync(fresh)
					if got := fresh.texts(); !slices.Equal(got, want) {
						t.Errorf("新设备的条目不同: %q，期望 %q", got, want)
					}
					// 新设备以另一种顺序合并同样的历史，可能补充置顶等状态，交换后仍须一致。
					s.mustSync(append(sim.devices, fresh)...)
					s.mustSync(append(sim.devices, fresh)...)
					if got := fresh.state(); got != sim.devices[0].state() {
						t.Errorf("新设备读取后不一致:\n%s", diff(sim.devices[0].state(), got))
					}
				}
			})
		}
	}
}

/**
 * TestShuffledDuplicateDelivery 绕过传输，直接把各设备的全部历史版本以随机顺序、随机重复投递给多个接收方，
 * 它们必须得到相同结果。
 */
func TestShuffledDuplicateDelivery(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for seed := uint64(1); seed <= 4; seed++ {
		t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) {
			t.Parallel()
			sim := newSimulation(t, seed, 3)
			type message struct {
				boards []wireBoard
				clips  []json.RawMessage
				tombs  []wireTomb
			}
			var log []message
			capture := func(d *device) {
				repo := d.store.Sync()
				x, err := newExporter(ctx, repo, true)
				must(t, err)
				boards, err := repo.ListPinboards(ctx, false)
				must(t, err)
				var m message
				for _, b := range boards {
					if w, reason := x.board(b); reason == sendOK {
						m.boards = append(m.boards, w)
					}
				}
				for _, c := range d.clips() {
					if _, raw, reason := x.clip(c); reason == sendOK {
						m.clips = append(m.clips, raw)
					}
				}
				tombs, err := repo.ListTombstones(ctx, false, 1<<20)
				must(t, err)
				for _, tomb := range tombs {
					m.tombs = append(m.tombs, x.tomb(tomb))
				}
				log = append(log, m)
			}
			for i := range 48 {
				sim.step()
				if i%4 == 0 {
					capture(sim.devices[sim.rng.IntN(3)])
				}
			}
			for _, d := range sim.devices {
				capture(d)
			}
			deliver := func(d *device, m message) {
				mg := &merger{store: d.store, via: domain.SyncTransportWebDAV, includeImages: true}
				if _, err := mg.apply(ctx, body{Boards: m.boards, Clips: m.clips, Tombs: m.tombs}, nil); err != nil {
					t.Fatal(err)
				}
			}
			receivers := []*device{newDevice(t, "R1"), newDevice(t, "R2")}
			for _, r := range receivers {
				order := sim.rng.Perm(len(log))
				for _, i := range order {
					m := log[i]
					m.clips = slices.Clone(m.clips)
					sim.rng.Shuffle(len(m.clips), func(a, b int) { m.clips[a], m.clips[b] = m.clips[b], m.clips[a] })
					deliver(r, m)
					if sim.rng.IntN(3) == 0 {
						deliver(r, log[order[sim.rng.IntN(len(order))]])
					}
				}
			}
			// 合并中产生的新版本需要互相交换，直到不再变化。
			all := append(slices.Clone(sim.devices), receivers...)
			for range 4 {
				log = nil
				for _, d := range all {
					capture(d)
				}
				for _, d := range all {
					for _, m := range log {
						deliver(d, m)
					}
				}
			}
			for _, d := range all[1:] {
				if d.state() != all[0].state() {
					t.Fatalf("seed %d: %s 未收敛:\n%s", seed, d.name, diff(all[0].state(), d.state()))
				}
			}
			before := len(receivers[0].conflicts())
			for _, m := range log {
				deliver(receivers[0], m)
			}
			if after := len(receivers[0].conflicts()); after != before {
				t.Errorf("重复投递产生了新的冲突副本: %d→%d", before, after)
			}
		})
	}
}

/**
 * TestConflictKeptAndRestorable 验证双方都改过时胜者一致、落败内容可以恢复为独立条目并继续同步。
 */
func TestConflictKeptAndRestorable(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := newSpace(t)
	a, b := newDevice(t, "A"), newDevice(t, "B")
	a.addText("base")
	s.mustSync(a, b)
	a.editText(a.mustFind("base").Item.ID, "edit from A")
	time.Sleep(2 * time.Millisecond)
	b.editText(b.mustFind("base").Item.ID, "edit from B")
	s.mustSync(a, b, a)
	for _, d := range []*device{a, b} {
		if got := d.texts(); !slices.Equal(got, []string{"edit from B"}) {
			t.Errorf("%s 应以较晚修改为准: %q", d.name, got)
		}
		if c := d.conflicts(); len(c) != 1 || c[0].Item.ContentText != "edit from A" {
			t.Fatalf("%s 应保留落败内容: %+v", d.name, c)
		}
	}
	s.mustSync(a, b, a, b)
	if len(a.conflicts()) != 1 || len(b.conflicts()) != 1 {
		t.Errorf("后续同步不应重复登记冲突")
	}

	e := newTestEngine(t, a, Config{})
	conflict := a.conflicts()[0]
	id, err := e.RestoreConflict(ctx, conflict.ID)
	must(t, err)
	if it, err := a.store.Clips().GetByID(ctx, id); err != nil || it.ContentText != "edit from A" {
		t.Errorf("恢复结果: %+v %v", it, err)
	}
	if len(a.conflicts()) != 0 {
		t.Error("恢复后副本应移除")
	}
	_, err = e.RestoreConflict(ctx, conflict.ID)
	wantErr(t, err, domain.ErrNotFound)
	s.mustSync(a, b, a)
	if !slices.Equal(b.texts(), []string{"edit from A", "edit from B"}) || a.state() != b.state() {
		t.Errorf("恢复的条目应同步到其他设备: %q", b.texts())
	}

	// 先后相继的修改没有冲突。
	b.editText(b.mustFind("edit from B").Item.ID, "sequential")
	s.mustSync(b, a)
	if len(a.conflicts()) != 0 || a.find("sequential") == nil {
		t.Errorf("正常修改不应产生冲突: %+v", a.conflicts())
	}
}

/**
 * TestDeletePropagation 覆盖删除的三种关系：普通删除进入对端回收站，与修改并发时保留修改，删除后在对端又被复制过时保留。
 */
func TestDeletePropagation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := newSpace(t)
	a, b := newDevice(t, "A"), newDevice(t, "B")
	for _, text := range []string{"plain", "edited", "reused"} {
		a.addText(text)
	}
	board := &domain.Pinboard{Name: "组"}
	must(t, a.store.Clips().CreatePinboard(ctx, board))
	s.mustSync(a, b)

	del := func(d *device, text string) {
		c := d.mustFind(text)
		must(t, d.store.Clips().SoftDelete(ctx, []int64{c.Item.ID}, time.Now()))
	}
	del(a, "plain")
	del(a, "edited")
	del(a, "reused")
	b.editText(b.mustFind("edited").Item.ID, "edited on B")
	time.Sleep(2 * time.Millisecond)
	again := textItem("reused")
	again.LastCopiedAt = time.Now()
	if _, err := b.store.Clips().UpsertByHash(ctx, again); err != nil {
		t.Fatal(err)
	}
	must(t, a.store.Clips().DeletePinboard(ctx, board.ID, false, time.Now()))
	s.mustSync(a, b, a, b)
	for _, d := range []*device{a, b} {
		if got := d.texts(); !slices.Equal(got, []string{"edited on B", "reused"}) {
			t.Errorf("%s 删除结果: %q", d.name, got)
		}
		if strings.Contains(d.state(), "组") {
			t.Errorf("%s 分组删除未传播", d.name)
		}
	}
	if b.trash() != 1 {
		t.Errorf("远端删除应进入回收站: %d", b.trash())
	}
	// 从回收站恢复同样会传播。
	ids := trashIDs(t, b)
	must(t, b.store.Clips().Restore(ctx, ids))
	s.mustSync(b, a)
	if a.find("plain") == nil || a.state() != b.state() {
		t.Errorf("恢复未传播: %q", a.texts())
	}
}

func trashIDs(t *testing.T, d *device) []int64 {
	t.Helper()
	rows, err := d.store.DB().Query(`SELECT id FROM clip_items WHERE deleted_at IS NOT NULL`)
	must(t, err)
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		must(t, rows.Scan(&id))
		ids = append(ids, id)
	}
	return ids
}

/**
 * TestSameContentMerges 验证两台设备升级前各自采集的相同历史在首次同步时合并为一条：
 * 保留置顶与归组，沿用本机主键，回收站不增加条目。
 */
func TestSameContentMerges(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for i := range 6 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			s := newSpace(t)
			a, b, c := newDevice(t, "A"), newDevice(t, "B"), newDevice(t, "C")
			ids := map[*device]int64{}
			for _, d := range []*device{a, b, c} {
				ids[d] = d.addText("shared").ID
				d.addText("only " + d.name)
			}
			must(t, a.store.Clips().SetPinned(ctx, ids[a], true))
			board := &domain.Pinboard{Name: "组"}
			must(t, b.store.Clips().CreatePinboard(ctx, board))
			must(t, b.store.Clips().AssignPinboard(ctx, ids[b], &board.ID))
			s.mustSync(a, b, c, a, b, c, a, b, c)
			for _, d := range []*device{a, b, c} {
				if d.state() != a.state() || len(d.texts()) != 4 {
					t.Fatalf("%s 未合并:\n%s", d.name, diff(a.state(), d.state()))
				}
				got := d.mustFind("shared")
				if !got.Item.IsPinned || got.PinboardUUID == "" {
					t.Errorf("%s 置顶或归组丢失: %+v", d.name, got)
				}
				if got.Item.ID != ids[d] || d.trash() != 0 || len(d.conflicts()) != 0 {
					t.Errorf("%s 合并应沿用本机行: id=%d 原=%d 回收站=%d 冲突=%d", d.name, got.Item.ID, ids[d], d.trash(), len(d.conflicts()))
				}
			}
		})
	}
}

/**
 * TestBoardArrivesLate 验证条目先于所属分组到达时先不归组，分组到达后自动归入，期间本机快照不会抹掉归属。
 */
func TestBoardArrivesLate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a, b, c := newDevice(t, "A"), newDevice(t, "B"), newDevice(t, "C")
	board := &domain.Pinboard{Name: "晚到"}
	must(t, a.store.Clips().CreatePinboard(ctx, board))
	it := a.addText("in board")
	must(t, a.store.Clips().AssignPinboard(ctx, it.ID, &board.ID))

	export := func(d *device) body {
		x, err := newExporter(ctx, d.store.Sync(), true)
		must(t, err)
		var out body
		boards, err := d.store.Sync().ListPinboards(ctx, false)
		must(t, err)
		for _, p := range boards {
			if w, reason := x.board(p); reason == sendOK {
				out.Boards = append(out.Boards, w)
			}
		}
		for _, clip := range d.clips() {
			_, raw, reason := x.clip(clip)
			if reason != sendOK {
				t.Fatalf("export: %v", reason)
			}
			out.Clips = append(out.Clips, raw)
		}
		return out
	}
	apply := func(d *device, in body) {
		_, err := (&merger{store: d.store, via: domain.SyncTransportWebDAV, includeImages: true}).apply(ctx, in, nil)
		must(t, err)
	}
	full := export(a)
	apply(b, body{Clips: full.Clips})
	if got := b.mustFind("in board"); got.PinboardUUID != "" {
		t.Fatalf("分组未到时不应归组")
	}
	// C 先从 B 得到条目，再得到分组。
	apply(c, export(b))
	apply(c, body{Boards: full.Boards})
	apply(b, body{Boards: full.Boards})
	for _, d := range []*device{b, c} {
		if d.state() != a.state() {
			t.Errorf("%s 归属未恢复:\n%s", d.name, diff(a.state(), d.state()))
		}
	}
	pending, err := c.store.Sync().StatesWithPrefix(ctx, statePendingPrefix)
	if err != nil || len(pending) != 0 {
		t.Errorf("等待记录应已清除: %v %v", pending, err)
	}
}

/**
 * TestRetentionFilter 验证接收方按自己的保留策略跳过过旧条目，受保护的条目除外。
 */
func TestRetentionFilter(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a, b := newDevice(t, "A"), newDevice(t, "B")
	old := time.Now().Add(-100 * 24 * time.Hour)
	for _, text := range []string{"old", "old pinned"} {
		it := textItem(text)
		it.CreatedAt, it.LastCopiedAt, it.IsPinned = old, old, text == "old pinned"
		must(t, a.store.Clips().Create(ctx, it))
	}
	a.addText("new")
	x, err := newExporter(ctx, a.store.Sync(), true)
	must(t, err)
	var in body
	for _, c := range a.clips() {
		_, raw, _ := x.clip(c)
		in.Clips = append(in.Clips, raw)
	}
	sum, err := (&merger{store: b.store, via: domain.SyncTransportWebDAV, keepAfter: time.Now().Add(-30 * 24 * time.Hour)}).apply(ctx, in, nil)
	must(t, err)
	if got := b.texts(); !slices.Equal(got, []string{"new", "old pinned"}) || sum.SkippedExpired != 1 {
		t.Errorf("保留策略过滤: %q %+v", got, sum)
	}

	for i := range 5 {
		it := textItem(fmt.Sprintf("n%d", i))
		it.LastCopiedAt = time.Unix(int64(1000+i), 0)
		must(t, a.store.Clips().Create(ctx, it))
	}
	fresh := newDevice(t, "F")
	for i := range 4 {
		it := textItem(fmt.Sprintf("f%d", i))
		it.LastCopiedAt = time.Unix(int64(1000+i), 0)
		must(t, fresh.store.Clips().Create(ctx, it))
	}
	if floor, err := fresh.store.Sync().RetentionFloor(ctx, 3); err != nil || floor.Unix() != 1001 {
		t.Errorf("条数下限: %v %v", floor, err)
	}
	if floor, err := fresh.store.Sync().RetentionFloor(ctx, 5); err != nil || !floor.IsZero() {
		t.Errorf("条数未满时没有下限: %v %v", floor, err)
	}
}

/** TestStateKeysHoldNoContent 确认新写入的状态表只含标识与版本，不会成为私密内容的明文副本。 */
func TestStateKeysHoldNoContent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := newSpace(t)
	a, b := newDevice(t, "A"), newDevice(t, "B")
	a.addText("STATEBODY7711")
	a.addImage(4, "STATETITLE7722")
	s.mustSync(a, b, a)
	b.editText(b.mustFind("STATEBODY7711").Item.ID, "STATEBODY7733")
	s.mustSync(b, a)
	for _, d := range []*device{a, b} {
		var dump []string
		rows, err := d.store.DB().QueryContext(ctx, `SELECT key || '=' || value FROM sync_state`)
		must(t, err)
		for rows.Next() {
			var line string
			must(t, rows.Scan(&line))
			dump = append(dump, line)
		}
		must(t, rows.Close())
		all := strings.Join(dump, "\n")
		for _, needle := range []string{"STATEBODY", "STATETITLE", string(s.keys.master), s.server.pass, testPassphrase} {
			if strings.Contains(all, needle) {
				t.Errorf("%s 的同步状态含有 %q", d.name, needle)
			}
		}
		if !strings.Contains(all, stateOwn) {
			t.Fatal("前置条件不成立：应有同步状态")
		}
		for _, c := range d.clips() {
			if c.Item.ContentHash != "" && strings.Contains(all, c.Item.ContentHash) {
				t.Errorf("%s 的同步状态含有内容摘要", d.name)
			}
		}
	}
}
