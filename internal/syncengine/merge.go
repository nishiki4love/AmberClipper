package syncengine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/storage"
)

/**
 * Summary 汇总一次同步的结果。被跳过的数量需要让用户看到，否则会误以为全部内容都已备份。
 */
type Summary struct {
	Uploaded   int
	Downloaded int
	Deleted    int
	Conflicts  int
	/** BoardsChanged 为 true 时智能分组规则可能变化，界面与规则引擎需要重新加载。 */
	BoardsChanged bool

	SkippedSensitive int
	SkippedImages    int
	SkippedTooLarge  int
	SkippedExpired   int
	MissingMedia     int
	Rejected         int
	/** SkippedClock 为时间超前本机过多而暂缓写入的记录数，通常说明某台设备的时钟不准。 */
	SkippedClock int

	/** retryAt 为暂缓的记录中最晚一条可以接受的时间。 */
	retryAt int64
}

func (s *Summary) add(o Summary) {
	s.Uploaded += o.Uploaded
	s.Downloaded += o.Downloaded
	s.Deleted += o.Deleted
	s.Conflicts += o.Conflicts
	s.BoardsChanged = s.BoardsChanged || o.BoardsChanged
	s.SkippedSensitive += o.SkippedSensitive
	s.SkippedImages += o.SkippedImages
	s.SkippedTooLarge += o.SkippedTooLarge
	s.SkippedExpired += o.SkippedExpired
	s.MissingMedia += o.MissingMedia
	s.Rejected += o.Rejected
	s.SkippedClock += o.SkippedClock
	s.retryAt = max(s.retryAt, o.retryAt)
}

/** errMediaMissing 表示传输端确认图片不存在，与网络错误区分：后者会中止本批并在下一轮重试。 */
var errMediaMissing = errors.New("syncengine: media not available")

/**
 * merger 把远端记录合并进本机资料库。
 *
 * 收敛性只依赖一条规则：同一标识的全部版本取 stamp 最大者。合并过程中派生出的新版本（复活被并发删除的条目、
 * 合并内容相同的两个标识）由输入唯一确定，并且一定会重新发布，因此各设备最终得到同一个最大值。
 */
type merger struct {
	store *storage.Store
	/** via 为记录的来源，决定写入后是否仍需上传到 WebDAV，见 SyncRepository.ApplyRemoteVia。 */
	via domain.SyncTransport
	/** now 为空时使用系统时间。 */
	now           func() time.Time
	includeImages bool
	/** keepAfter 早于该时间且不受保护的新条目不写入，见 RetentionFloor。 */
	keepAfter time.Time
	fetch     func(ctx context.Context, sum string) ([]byte, error)
	/** skipped 在一次运行内记住未写入的版本，局域网按清单对比时不会反复索取它们。 */
	skipped func(uuid string, s stamp)
}

/**
 * incoming 为通过校验、图片已经落盘的远端条目。
 */
type incoming struct {
	wireClip
	hash  string
	saved storage.SavedMedia
}

/** applyChunk 为单个事务内合并的条目数。资料库只有一条连接，长事务会让界面在首次同步期间明显停顿。 */
const applyChunk = 40

/**
 * apply 合并一批记录。条目分成多个短事务写入，合并可以重复执行，中断后整批重来即可。
 * @param extra 与最后一个事务一起提交，用于在全部内容写入之后推进游标，收到的是整批的结果。
 */
func (m *merger) apply(ctx context.Context, b body, extra func(tx *storage.SyncTx, sum Summary) error) (Summary, error) {
	var total Summary
	part := body{Boards: b.Boards}
	for len(b.Clips) > applyChunk {
		part.Clips, b.Clips = b.Clips[:applyChunk], b.Clips[applyChunk:]
		sum, err := m.applyPart(ctx, part, nil)
		total.add(sum)
		if err != nil {
			return total, err
		}
		part = body{}
	}
	// 复制时间与墓碑依赖同批条目，放在最后。
	part.Clips, part.Touches, part.Tombs = b.Clips, b.Touches, b.Tombs
	var last func(tx *storage.SyncTx, sum Summary) error
	if extra != nil {
		last = func(tx *storage.SyncTx, sum Summary) error {
			all := total
			all.add(sum)
			return extra(tx, all)
		}
	}
	sum, err := m.applyPart(ctx, part, last)
	total.add(sum)
	return total, err
}

/**
 * tooEarly 判断记录的时间是否领先本机过多，是则计入暂缓。记录没有写入，也没有被放弃：
 * WebDAV 到时会从快照重新读取，局域网每轮都会重新对比清单。
 */
func (m *merger) tooEarly(at int64, sum *Summary) bool {
	now := time.Now
	if m.now != nil {
		now = m.now
	}
	if at <= now().Add(maxClockLead).UnixNano() {
		return false
	}
	sum.SkippedClock++
	sum.retryAt = max(sum.retryAt, at-int64(maxClockLead))
	return true
}

func (m *merger) applyPart(ctx context.Context, b body, extra func(tx *storage.SyncTx, sum Summary) error) (Summary, error) {
	var sum Summary
	boards := b.Boards[:0:0]
	for _, w := range b.Boards {
		if w.validate() != nil || sensitive(w.Name, w.Rule) {
			sum.Rejected++
			continue
		}
		if !m.tooEarly(w.latest(), &sum) {
			boards = append(boards, w)
		}
	}
	tombs := b.Tombs[:0:0]
	for _, w := range b.Tombs {
		if w.validate() != nil {
			sum.Rejected++
			continue
		}
		if !m.tooEarly(w.latest(), &sum) {
			tombs = append(tombs, w)
		}
	}
	clips, err := m.prepare(ctx, b.Clips, &sum)
	used := map[string]bool{}
	defer func() {
		// 未被任何条目引用的落盘图片立即撤回。已经入库的占用由存储层结束，这里不能重复结束。
		var drop []string
		for _, c := range clips {
			for _, p := range []string{c.saved.OriginalPath, c.saved.ThumbPath} {
				if p != "" && !used[p] {
					drop = append(drop, p)
				}
			}
		}
		if len(drop) > 0 {
			_ = m.store.Clips().DiscardMedia(context.WithoutCancel(ctx), drop...)
		}
	}()
	if err != nil {
		return Summary{}, err
	}

	base := sum
	err = m.store.Sync().ApplyRemoteVia(ctx, m.via, func(tx *storage.SyncTx) error {
		sum = base
		clear(used)
		a := &applier{merger: m, tx: tx, sum: &sum, used: used}
		for _, w := range boards {
			if err := a.board(w); err != nil {
				return err
			}
		}
		for _, c := range clips {
			if err := a.clip(c); err != nil {
				return err
			}
		}
		for _, t := range b.Touches {
			if err := a.touch(t); err != nil {
				return err
			}
		}
		for _, w := range tombs {
			if err := a.tomb(w); err != nil {
				return err
			}
		}
		if extra != nil {
			return extra(tx, sum)
		}
		return nil
	})
	if err != nil {
		clear(used)
		return Summary{}, err
	}
	return sum, nil
}

/**
 * prepare 校验条目并取得图片。图片解码与写盘耗时较长，必须在事务之外完成。
 */
func (m *merger) prepare(ctx context.Context, raws []json.RawMessage, sum *Summary) ([]incoming, error) {
	var parsed []incoming
	images := map[string]bool{}
	for _, raw := range raws {
		var w wireClip
		if len(raw) > maxRecordBytes || json.Unmarshal(raw, &w) != nil || w.validate() != nil {
			sum.Rejected++
			continue
		}
		if w.sensitive() {
			sum.SkippedSensitive++
			m.skip(w.recordMeta)
			continue
		}
		if m.tooEarly(max(w.latest(), w.Copied), sum) {
			continue
		}
		if w.Media != "" {
			if !m.includeImages {
				sum.SkippedImages++
				continue
			}
			images[w.UUID] = true
		}
		parsed = append(parsed, incoming{wireClip: w, hash: w.contentHash(nil)})
	}
	if len(images) == 0 {
		return parsed, nil
	}

	// 本机对应条目已经进入私密分组时不得再把图片明文写盘，哪怕只是暂存。
	var private map[string]bool
	if err := m.store.Sync().ApplyRemoteVia(ctx, m.via, func(tx *storage.SyncTx) error {
		private = map[string]bool{}
		for uuid := range images {
			c, err := tx.Clip(uuid)
			if err != nil && !errors.Is(err, domain.ErrNotFound) {
				return err
			}
			private[uuid] = c != nil && (c.Item.IsSecret || c.Item.IsEncrypted)
		}
		return nil
	}); err != nil {
		return nil, err
	}

	out := parsed[:0]
	for _, c := range parsed {
		if c.Media == "" {
			out = append(out, c)
			continue
		}
		if private[c.UUID] {
			m.skip(c.recordMeta)
			continue
		}
		data, err := m.image(ctx, c.Media)
		switch {
		case errors.Is(err, errMediaMissing):
			sum.MissingMedia++
			continue
		case errors.Is(err, ErrTooLarge), errors.Is(err, ErrTampered):
			sum.Rejected++
			m.skip(c.recordMeta)
			continue
		case err != nil:
			return out, err
		}
		saved, err := m.store.Media().SaveImage(data)
		if errors.Is(err, domain.ErrInvalidArgument) {
			sum.Rejected++
			m.skip(c.recordMeta)
			continue
		}
		if err != nil {
			return out, err
		}
		c.saved, c.hash = saved, c.contentHash(data)
		c.Width, c.Height, c.Bytes = saved.Width, saved.Height, saved.ByteSize
		out = append(out, c)
	}
	return out, nil
}

/**
 * image 优先使用本机已有的同一张图片，缺失时才向远端索取，并核对摘要与尺寸。
 */
func (m *merger) image(ctx context.Context, sum string) ([]byte, error) {
	for _, ext := range []string{".png", ".jpg", ".gif"} {
		data, err := readImageFile(filepath.Join(m.store.Media().OriginalsDir(), sum+ext))
		if err == nil && sumHex(data) == sum {
			return data, checkImage(data)
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, ErrTooLarge) {
			return nil, err
		}
	}
	if m.fetch == nil {
		return nil, errMediaMissing
	}
	data, err := m.fetch(ctx, sum)
	if err != nil {
		return nil, err
	}
	if sumHex(data) != sum {
		return nil, fmt.Errorf("%w: media digest mismatch", ErrTampered)
	}
	return data, checkImage(data)
}

func (m *merger) skip(r recordMeta) {
	if m.skipped != nil {
		m.skipped(r.UUID, r.Stamp)
	}
}

/**
 * applier 为单个事务内的合并过程。
 */
type applier struct {
	*merger
	tx   *storage.SyncTx
	sum  *Summary
	used map[string]bool
}

/**
 * localState 为本机对某个标识当前持有的版本。
 */
type localState struct {
	exists  bool
	deleted bool
	/** merged 为墓碑由合并产生时保留下来的标识。 */
	merged string
	stamp  stamp
	causal
}

func (a *applier) state(entity domain.SyncEntity, uuid string, live *domain.SyncMeta, trashed bool) (localState, error) {
	raw, err := a.tx.State(stateCausalPrefix + uuid)
	if err != nil {
		return localState{}, err
	}
	st := localState{causal: decodeCausal(raw)}
	tomb, err := a.tx.Tombstone(entity, uuid)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return st, err
	}
	switch {
	case live != nil && !trashed:
		st.exists, st.stamp = true, stampOf(*live)
	case tomb != nil:
		st.exists, st.deleted, st.stamp = true, true, stamp{At: tomb.DeletedAt.UnixNano(), N: tomb.Version, Origin: tomb.OriginDevice}
		st.merged = tomb.MergedInto
	case live != nil:
		st.exists, st.deleted, st.stamp = true, true, stampOf(*live)
	}
	st.History = st.History.join(st.stamp.dot())
	st.Seen = st.Seen.join(st.History)
	if st.deleted {
		// 用户删除的是合并后的条目，此前处理过的落败版本同样在他的意图之内，不应由其他设备重新带回。
		st.History = st.Seen
	}
	return st, nil
}

func (a *applier) saveCausal(uuid string, history, seen clock) error {
	c := causal{History: history}
	if !history.covers(seen) {
		c.Seen = seen
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return a.tx.SetState(stateCausalPrefix+uuid, string(raw))
}

/**
 * localClip 读取本机条目并转换为线上形式，不存在时返回 nil。
 */
func (a *applier) localClip(uuid string) (*domain.SyncClip, error) {
	c, err := a.tx.Clip(uuid)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, nil
	}
	return c, err
}

func isPrivate(c *domain.SyncClip) bool { return c != nil && (c.Item.IsSecret || c.Item.IsEncrypted) }

func (a *applier) clip(r incoming) error {
	local, err := a.localClip(r.UUID)
	if err != nil {
		return err
	}
	if isPrivate(local) {
		a.skip(r.recordMeta)
		return nil
	}
	var meta *domain.SyncMeta
	if local != nil {
		meta = &local.Meta
	}
	cur, err := a.state(domain.SyncEntityClip, r.UUID, meta, local != nil && local.Item.DeletedAt != nil)
	if err != nil {
		return err
	}
	rh := r.history()
	seen := cur.Seen.join(rh)

	if !cur.exists {
		raw, err := a.tx.State(stateExpiredPrefix + r.UUID)
		if err != nil {
			return err
		}
		var newest stamp
		_ = json.Unmarshal([]byte(raw), &newest)
		if a.expired(r.wireClip) || r.Stamp.cmp(newest) < 0 {
			a.sum.SkippedExpired++
			a.skip(r.recordMeta)
			if r.Stamp.cmp(newest) <= 0 {
				return nil
			}
			data, err := json.Marshal(r.Stamp)
			if err != nil {
				return err
			}
			return a.tx.SetState(stateExpiredPrefix+r.UUID, string(data))
		}
		if raw != "" {
			if err := a.tx.DeleteState(stateExpiredPrefix + r.UUID); err != nil {
				return err
			}
		}
		return a.putClip(r, rh, seen, false)
	}
	order := r.Stamp.cmp(cur.stamp)
	if cur.deleted {
		switch {
		case order > 0:
			return a.putClip(r, rh, seen, false)
		case cur.History.covers(rh) || (order == 0):
			if cur.merged == "" {
				return nil
			}
			// 这一版已经并入另一个标识，它的复制时间同样归那一条所有。
			keep, _, _, err := a.survivor(cur.merged)
			if err != nil || keep == nil {
				return err
			}
			return a.advance(keep, time.Unix(0, r.Copied))
		}
		// 删除方没有见过这次修改。丢弃修改会造成无声的数据丢失，因此以确定的新版本恢复条目。
		r.Stamp = cur.stamp.next(r.Stamp)
		history := rh.join(cur.History, r.Stamp.dot())
		return a.putClip(r, history, seen.join(history), true)
	}

	mine := convertClip(*local)
	copied := max(r.Copied, mine.Copied)
	// 分别表示本机没见过远端这次修改、远端没见过本机这次修改。
	unseen, overwritten := !cur.Seen.covers(rh), !rh.covers(cur.History)
	if order == 0 {
		switch {
		case mine.digest() == r.digest():
			return a.reconcileSame(local, r.wireClip, copied)
		case r.digest() > mine.digest():
			order = 1
		default:
			order = -1
		}
		unseen, overwritten = true, true
	}
	if order < 0 {
		if unseen && r.differs(mine) {
			if err := a.conflict(r.wireClip, r.hash, r.saved); err != nil {
				return err
			}
		}
		if keep := incomingFromLocal(*local); unseen && keep.protect(r.wireClip) {
			keep.Stamp, keep.Copied = cur.stamp.next(r.Stamp), copied
			history := cur.History.join(rh, keep.Stamp.dot())
			return a.putClip(keep, history, seen.join(history), true)
		}
		if err := a.tx.TouchClip(r.UUID, time.Unix(0, copied)); err != nil {
			return err
		}
		return a.saveCausal(r.UUID, cur.History, seen)
	}
	if overwritten && r.differs(mine) {
		if err := a.conflictLocal(*local); err != nil {
			return err
		}
	}
	// 本机更晚的复制时间尚未发布，而写入会清除待上传标记，因此连同新内容再发布一次。
	publish := copied > r.Copied
	r.Copied = copied
	if overwritten && r.protect(mine) {
		r.Stamp = r.Stamp.next(cur.stamp)
		rh = rh.join(cur.History, r.Stamp.dot())
		seen, publish = seen.join(rh), true
	}
	return a.putClip(r, rh, seen, publish)
}

/**
 * touch 更新本机条目的复制时间，条目此刻不在本机时忽略：发送方已经对过清单，缺失的条目会另外取得正文。
 */
func (a *applier) touch(t wireTouch) error {
	if !wireUUID.MatchString(t.UUID) || t.Copied <= 0 || t.Copied >= maxStampNano || a.tooEarly(t.Copied, a.sum) {
		return nil
	}
	return a.tx.TouchClip(t.UUID, time.Unix(0, t.Copied))
}

/**
 * advance 把保留方的复制时间推进到 at 并重新发布。对方可能因保留策略已经清掉保留方，只有带着正文重发它才能再次得到。
 */
func (a *applier) advance(keep *domain.SyncClip, at time.Time) error {
	if !at.After(keep.Item.LastCopiedAt) {
		return nil
	}
	if err := a.tx.TouchClip(keep.Meta.UUID, at); err != nil {
		return err
	}
	return a.tx.MarkDirty(domain.SyncEntityClip, keep.Meta.UUID, false)
}

/**
 * survivor 沿合并关系找到最终代表这份内容的记录。
 * @returns live 为本机仍然可见的保留方；gone 为保留方被用户删除或移入私密时的墓碑；
 * 两者都为空表示本机还没有得到保留方，last 为其标识。
 */
func (a *applier) survivor(uuid string) (live *domain.SyncClip, gone *storage.Tombstone, last string, err error) {
	visited := map[string]bool{}
	for !visited[uuid] {
		visited[uuid] = true
		c, err := a.localClip(uuid)
		if err != nil {
			return nil, nil, uuid, err
		}
		if c != nil && !isPrivate(c) && c.Item.DeletedAt == nil {
			return c, nil, uuid, nil
		}
		t, err := a.tx.Tombstone(domain.SyncEntityClip, uuid)
		if errors.Is(err, domain.ErrNotFound) {
			return nil, nil, uuid, nil
		}
		if err != nil {
			return nil, nil, uuid, err
		}
		if t.MergedInto == "" {
			return nil, t, uuid, nil
		}
		uuid = t.MergedInto
	}
	return nil, nil, uuid, nil
}

/**
 * settleMerges 重新处理等待该标识的合并墓碑，在它写入或被删除之后调用。
 */
func (a *applier) settleMerges(uuid string) error {
	waiting, err := a.tx.StatesWithPrefix(stateMergePrefix + uuid + "/")
	if err != nil {
		return err
	}
	for _, key := range slices.Sorted(maps.Keys(waiting)) {
		if err := a.tx.DeleteState(key); err != nil {
			return err
		}
		var w wireTomb
		if json.Unmarshal([]byte(waiting[key]), &w) != nil || w.validate() != nil {
			continue
		}
		if err := a.tomb(w); err != nil {
			return err
		}
	}
	return nil
}

/**
 * reconcileSame 处理版本与内容都相同的重复投递：复制时间取较晚值；本机因分组尚未到达而未归组时补上归属。
 */
func (a *applier) reconcileSame(local *domain.SyncClip, r wireClip, copied int64) error {
	if err := a.tx.TouchClip(r.UUID, time.Unix(0, copied)); err != nil {
		return err
	}
	// 归属不同只可能来自本机缺少该分组，或两台设备合并了不同的重复条目，取标识较大者即可一致。
	if r.Board <= local.PinboardUUID {
		return nil
	}
	return a.linkBoard(local, r.Board)
}

/**
 * linkBoard 把本机条目归入指定分组，分组尚未到达时登记等待。归属属于同一版本的内容，因此不产生新版本。
 */
func (a *applier) linkBoard(local *domain.SyncClip, board string) error {
	target, err := a.tx.Pinboard(board)
	if errors.Is(err, domain.ErrNotFound) {
		// 分组在本机已被删除时同样登记，它可能因其他设备的并发修改而恢复。
		return a.awaitBoard(board, local.Meta)
	}
	if err != nil || target.Board.IsEncrypted {
		return err
	}
	again, err := a.tx.Clip(local.Meta.UUID)
	if err != nil {
		return err
	}
	again.PinboardUUID = board
	if _, err := a.tx.PutClip(*again); err != nil {
		return err
	}
	if again.Meta.Dirty != domain.SyncClean {
		return a.tx.MarkDirty(domain.SyncEntityClip, again.Meta.UUID, false)
	}
	return nil
}

/**
 * awaitBoard 登记条目等待归入分组，只对条目当前这一版有效。
 */
func (a *applier) awaitBoard(board string, clip domain.SyncMeta) error {
	raw, err := json.Marshal(stampOf(clip))
	if err != nil {
		return err
	}
	return a.tx.SetState(statePendingPrefix+board+"/"+clip.UUID, string(raw))
}

/**
 * protect 把并发落败一方的置顶与归组并入胜者，返回是否有变化。
 * 这两项决定条目能否免于保留策略清理，按先后取舍会让用户特意保护的内容日后无声消失。
 */
func (r *incoming) protect(loser wireClip) bool {
	changed := false
	if loser.Pinned && !r.Pinned {
		r.Pinned, changed = true, true
	}
	if r.Board == "" && loser.Board != "" {
		r.Board, changed = loser.Board, true
	}
	return changed
}

/**
 * expired 判断新条目是否会被本机保留策略立即清除。置顶与归组的条目不受保留策略影响。
 */
func (a *applier) expired(w wireClip) bool {
	return !w.Pinned && w.Board == "" && !a.keepAfter.IsZero() && w.Copied < a.keepAfter.UnixNano()
}

func toSyncClip(r incoming) domain.SyncClip {
	w := r.wireClip
	item := domain.ClipItem{
		ContentType: w.Type, Title: w.Title, ContentText: w.Text, RichHTML: w.HTML, ContentHash: r.hash, OCRText: w.OCR,
		SourceApp: w.SourceApp, SourceBundleID: w.SourceBundle, SourceType: w.SourceType,
		ContextApp: w.ContextApp, ContextBundleID: w.ContextBundle,
		MediaOriginalPath: r.saved.OriginalPath, MediaThumbPath: r.saved.ThumbPath,
		ImageWidth: w.Width, ImageHeight: w.Height, ByteSize: w.Bytes, CharCount: w.Chars, IsPinned: w.Pinned,
		CreatedAt: time.Unix(0, w.Created).UTC(), LastCopiedAt: time.Unix(0, w.Copied).UTC(),
	}
	if w.Type != domain.ContentTypeImage {
		item.ByteSize, item.CharCount = int64(len(w.Text)), utf8.RuneCountInString(w.Text)
	}
	return domain.SyncClip{Meta: w.sync(), Item: item, PinboardUUID: w.Board}
}

/**
 * incomingFromLocal 把本机条目包装为可重新写入的形式，沿用原有图片与摘要。
 */
func incomingFromLocal(c domain.SyncClip) incoming {
	return incoming{wireClip: convertClip(c), hash: c.Item.ContentHash, saved: storage.SavedMedia{
		OriginalPath: c.Item.MediaOriginalPath, ThumbPath: c.Item.MediaThumbPath,
	}}
}

/**
 * putClip 写入条目，并把内容相同的另一个标识合并进来。
 * @param publish 为 true 表示该版本由本机在合并中产生，需要上传给其他设备。
 */
func (a *applier) putClip(r incoming, history, seen clock, publish bool) error {
	row, err := a.localClip(r.UUID)
	if err != nil {
		return err
	}
	other, err := a.tx.OtherClipByHash(r.hash, r.UUID)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return err
	}
	if other == nil {
		return a.write(r, history, seen, publish)
	}

	// 两台设备各自采集过同一内容。保留字典序较小的标识，所有设备都会做出同样的选择。
	o := incomingFromLocal(*other)
	if o.Media != "" && r.saved.OriginalPath != "" {
		o.saved = r.saved
	}
	oState, err := a.state(domain.SyncEntityClip, o.UUID, &other.Meta, false)
	if err != nil {
		return err
	}
	keep, drop, keepHistory, dropHistory := r, o, history, oState.History
	if o.UUID < r.UUID {
		keep, drop, keepHistory, dropHistory = o, r, oState.History, history
	}
	merged, changed := combine(keep, drop)
	if loser := loserOf(r, o); loser.Title != merged.Title && loser.Title != "" && r.Title != "" && o.Title != "" {
		if err := a.conflict(loser.wireClip, loser.hash, loser.saved); err != nil {
			return err
		}
	}
	if changed {
		keepHistory = keepHistory.join(merged.Stamp.dot())
	}
	tomb := domain.SyncTombstone{
		Entity: domain.SyncEntityClip, UUID: drop.UUID, Version: drop.Stamp.N + 1,
		DeletedAt: time.Unix(0, drop.Stamp.At+1).UTC(), OriginDevice: mergeOrigin,
	}
	if drop.UUID == o.UUID && row == nil {
		// 沿用本机已有的行，界面与队列持有的主键保持有效，回收站里也不会多出一份。
		err = a.tx.RenameClip(drop.UUID, keep.UUID, tomb)
	} else {
		err = a.tx.MergeClip(tomb, keep.UUID)
	}
	if err != nil {
		return err
	}
	if err := a.saveCausal(drop.UUID, dropHistory.join(clock{tomb.OriginDevice: tomb.DeletedAt.UnixNano()}), nil); err != nil {
		return err
	}
	// 保留下来的条目与墓碑放进同一批发布，对端会先合并再看到墓碑，不会把自己的那份移进回收站。
	if err := a.tx.MarkDirty(domain.SyncEntityClip, drop.UUID, true); err != nil {
		return err
	}
	// 可能还有第三个标识保存着同样的内容，继续合并直到只剩一个。
	if err := a.putClip(merged, keepHistory, seen.join(keepHistory), true); err != nil {
		return err
	}
	return a.settleMerges(drop.UUID)
}

func loserOf(a, b incoming) incoming {
	if newer(a, b) {
		return b
	}
	return a
}

func newer(a, b incoming) bool {
	if c := a.Stamp.cmp(b.Stamp); c != 0 {
		return c > 0
	}
	return a.UUID < b.UUID
}

/**
 * combine 合并内容相同的两条记录：以较新的一条为准，置顶取并集，缺失的归组、识别文字与标题由另一条补齐。
 * 置顶如果按先后取舍，被保护的条目可能失去保护并被保留策略清除。
 * @returns 合并结果，以及它是否为 keep 之外的新版本。
 */
func combine(keep, drop incoming) (incoming, bool) {
	base, other := keep, drop
	if newer(drop, keep) {
		base, other = drop, keep
	}
	out := base
	out.UUID = keep.UUID
	out.Pinned = base.Pinned || other.Pinned
	if out.Board == "" {
		out.Board = other.Board
	}
	if out.OCR == "" {
		out.OCR = other.OCR
	}
	if out.Title == "" {
		out.Title = other.Title
	}
	out.Copied = max(base.Copied, other.Copied)
	if out.Pinned != base.Pinned || out.Board != base.Board || out.OCR != base.OCR || out.Title != base.Title {
		out.Stamp = base.Stamp.next(other.Stamp)
	}
	return out, out.Stamp != keep.Stamp
}

func (a *applier) write(r incoming, history, seen clock, publish bool) error {
	_, err := a.tx.PutClip(toSyncClip(r))
	if errors.Is(err, domain.ErrEncryptedItemImmutable) {
		a.skip(r.recordMeta)
		return nil
	}
	if err != nil {
		return err
	}
	a.consume(r.saved)
	a.sum.Downloaded++
	if err := a.saveCausal(r.UUID, history, seen); err != nil {
		return err
	}
	if r.Board != "" {
		if _, err := a.tx.Pinboard(r.Board); errors.Is(err, domain.ErrNotFound) {
			if err := a.linkBoard(&domain.SyncClip{Meta: r.sync()}, r.Board); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
	}
	if publish {
		if err := a.tx.MarkDirty(domain.SyncEntityClip, r.UUID, false); err != nil {
			return err
		}
	}
	return a.settleMerges(r.UUID)
}

func (a *applier) consume(saved storage.SavedMedia) {
	a.used[saved.OriginalPath], a.used[saved.ThumbPath] = true, true
}

/**
 * conflict 保存落败的内容。本机对应内容属于私密时存储层会拒绝，此时不保留也不报错。
 */
func (a *applier) conflict(w wireClip, hash string, saved storage.SavedMedia) error {
	return a.addConflict(toSyncClip(incoming{wireClip: w, hash: hash, saved: saved}), saved)
}

func (a *applier) conflictLocal(c domain.SyncClip) error {
	return a.addConflict(c, storage.SavedMedia{OriginalPath: c.Item.MediaOriginalPath, ThumbPath: c.Item.MediaThumbPath})
}

func (a *applier) addConflict(c domain.SyncClip, saved storage.SavedMedia) error {
	item := c.Item
	item.ID, item.PinboardID, item.DeletedAt = 0, nil, nil
	err := a.tx.AddConflict(&domain.SyncConflict{Meta: c.Meta, Item: item})
	if errors.Is(err, domain.ErrEncryptedItemImmutable) {
		return nil
	}
	if err != nil {
		return err
	}
	a.consume(saved)
	a.sum.Conflicts++
	return nil
}

/**
 * tomb 执行条目墓碑。
 *
 * 用户删除与标识合并分开处理。合并墓碑只说明「内容由另一个标识代表」，本机没有得到那一条时（关闭了图片同步、
 * 被保留策略跳过、图片缺失或尚未到达）执行它会删掉唯一的一份，因此先登记，等保留方写入或被删除后再处理。
 */
func (a *applier) tomb(w wireTomb) error {
	if w.Entity == domain.SyncEntityPinboard {
		return a.boardTomb(w)
	}
	var keepLive *domain.SyncClip
	var keepGone *storage.Tombstone
	if w.Keep != "" {
		live, gone, last, err := a.survivor(w.Keep)
		if err != nil {
			return err
		}
		if live == nil && gone == nil {
			raw, err := json.Marshal(w)
			if err != nil {
				return err
			}
			return a.tx.SetState(stateMergePrefix+last+"/"+w.UUID, string(raw))
		}
		keepLive, keepGone = live, gone
	}
	local, err := a.localClip(w.UUID)
	if err != nil || isPrivate(local) {
		return err
	}
	var meta *domain.SyncMeta
	if local != nil {
		meta = &local.Meta
	}
	cur, err := a.state(domain.SyncEntityClip, w.UUID, meta, local != nil && local.Item.DeletedAt != nil)
	if err != nil {
		return err
	}
	th := w.history()
	seen := cur.Seen.join(th)
	if cur.exists && w.Stamp.cmp(cur.stamp) <= 0 {
		return a.saveCausal(w.UUID, cur.History, seen)
	}
	if cur.exists && !cur.deleted {
		keep := !th.covers(cur.History)
		// 用户删除时，墓碑的时间已经晚于删除方知道的每一次复制，更晚的复制必定是他没有见过的重新使用。
		switch copied := local.Item.LastCopiedAt; {
		case keep:
		case w.Keep == "":
			keep = copied.After(w.tombstone().DeletedAt)
		case keepGone != nil:
			keep = copied.After(keepGone.DeletedAt)
		}
		if keep {
			r := incomingFromLocal(*local)
			r.Stamp = w.Stamp.next(cur.stamp)
			history := cur.History.join(th, r.Stamp.dot())
			return a.putClip(r, history, seen.join(history), true)
		}
		a.sum.Deleted++
		if keepLive != nil {
			if err := a.advance(keepLive, local.Item.LastCopiedAt); err != nil {
				return err
			}
		}
	}
	if w.Keep != "" {
		err = a.tx.MergeClip(w.tombstone(), w.Keep)
	} else {
		err = a.tx.DeleteClip(w.tombstone())
	}
	if err != nil {
		return err
	}
	// 墓碑只代表删除方见过的版本。本机另外见过的修改不能计入，否则转发之后，其他设备会连同删除方不知情的修改一起删掉。
	if err := a.saveCausal(w.UUID, th, nil); err != nil {
		return err
	}
	return a.settleMerges(w.UUID)
}

func (a *applier) localBoard(uuid string) (*domain.SyncPinboard, localState, error) {
	local, err := a.tx.Pinboard(uuid)
	if errors.Is(err, domain.ErrNotFound) {
		st, err := a.state(domain.SyncEntityPinboard, uuid, nil, false)
		return nil, st, err
	}
	if err != nil {
		return nil, localState{}, err
	}
	st, err := a.state(domain.SyncEntityPinboard, uuid, &local.Meta, false)
	return local, st, err
}

func convertBoard(b domain.SyncPinboard) wireBoard {
	return wireBoard{
		recordMeta: recordMeta{UUID: b.Meta.UUID, Stamp: stampOf(b.Meta)}, Name: b.Board.Name, Color: b.Board.ColorToken,
		Order: b.Board.SortOrder, System: b.Board.IsSystem, Rule: b.Board.SmartRuleJSON, RuleVersion: b.Board.SmartRuleVersion,
		Auto: b.Board.AutoApplyEnabled, Created: max(0, b.Board.CreatedAt.UnixNano()),
	}
}

func (a *applier) board(w wireBoard) error {
	local, cur, err := a.localBoard(w.UUID)
	if err != nil || (local != nil && local.Board.IsEncrypted) {
		return err
	}
	wh := w.history()
	seen := cur.Seen.join(wh)
	if !cur.exists {
		return a.writeBoard(w, wh, seen, false)
	}
	order := w.Stamp.cmp(cur.stamp)
	if cur.deleted {
		switch {
		case order > 0:
			return a.writeBoard(w, wh, seen, false)
		case order == 0 || cur.History.covers(wh):
			return nil
		}
		w.Stamp = cur.stamp.next(w.Stamp)
		history := wh.join(cur.History, w.Stamp.dot())
		return a.writeBoard(w, history, seen.join(history), true)
	}
	mine := convertBoard(*local)
	unseen, overwritten := !cur.Seen.covers(wh), !wh.covers(cur.History)
	if order == 0 {
		if mine.digest() == w.digest() {
			return nil
		}
		order = strings.Compare(w.digest(), mine.digest())
		unseen, overwritten = true, true
	}
	edited := w.Name != mine.Name || w.Rule != mine.Rule
	if order < 0 {
		if edited && unseen {
			if err := a.boardConflict(w); err != nil {
				return err
			}
		}
		return a.saveCausal(w.UUID, cur.History, seen)
	}
	if edited && overwritten {
		if err := a.boardConflict(mine); err != nil {
			return err
		}
	}
	return a.writeBoard(w, wh, seen, false)
}

func (a *applier) writeBoard(w wireBoard, history, seen clock, publish bool) error {
	_, err := a.tx.PutPinboard(domain.SyncPinboard{Meta: w.sync(), Board: domain.Pinboard{
		Name: w.Name, ColorToken: w.Color, SortOrder: w.Order, IsSystem: w.System, SmartRuleJSON: w.Rule,
		SmartRuleVersion: w.RuleVersion, AutoApplyEnabled: w.Auto, CreatedAt: boardCreated(w.Created),
	}})
	if errors.Is(err, domain.ErrNotFound) || errors.Is(err, domain.ErrEncryptedItemImmutable) {
		// 本机没有的系统分组不据远端新建，见 SyncTx.PutPinboard。
		return nil
	}
	if err != nil {
		return err
	}
	a.sum.BoardsChanged = true
	if err := a.saveCausal(w.UUID, history, seen); err != nil {
		return err
	}
	if publish {
		if err := a.tx.MarkDirty(domain.SyncEntityPinboard, w.UUID, false); err != nil {
			return err
		}
	}

	prefix := statePendingPrefix + w.UUID + "/"
	pending, err := a.tx.StatesWithPrefix(prefix)
	if err != nil {
		return err
	}
	for key, value := range pending {
		if err := a.tx.DeleteState(key); err != nil {
			return err
		}
		clip, err := a.localClip(strings.TrimPrefix(key, prefix))
		if err != nil {
			return err
		}
		var s stamp
		if clip == nil || isPrivate(clip) || clip.Item.DeletedAt != nil || clip.PinboardUUID >= w.UUID ||
			json.Unmarshal([]byte(value), &s) != nil || s != stampOf(clip.Meta) {
			continue
		}
		if err := a.linkBoard(clip, w.UUID); err != nil {
			return err
		}
	}
	return nil
}

func boardCreated(nano int64) time.Time {
	if nano <= 0 {
		return time.Time{}
	}
	return time.Unix(0, nano).UTC()
}

/**
 * boardConflict 把落败的分组名称与规则保存为一份文本副本。冲突表只存条目，规则原文写进正文，用户可以据此重建分组。
 */
func (a *applier) boardConflict(w wireBoard) error {
	text := strings.TrimSpace(w.Name + "\n" + w.Rule)
	at := time.Unix(0, w.Stamp.At).UTC()
	return a.addConflict(domain.SyncClip{Meta: w.sync(), Item: domain.ClipItem{
		ContentType: domain.ContentTypeText, Title: "分组「" + w.Name + "」的另一版本", ContentText: text,
		ContentHash: domain.ComputeContentHash(domain.ContentTypeText, text, "", nil, nil),
		SourceType:  domain.SourceTypeSystemCopy, CreatedAt: at, LastCopiedAt: at,
	}}, storage.SavedMedia{})
}

func (a *applier) boardTomb(w wireTomb) error {
	local, cur, err := a.localBoard(w.UUID)
	if err != nil || (local != nil && (local.Board.IsEncrypted || local.Board.IsSystem)) {
		return err
	}
	th := w.history()
	seen := cur.Seen.join(th)
	if cur.exists && w.Stamp.cmp(cur.stamp) <= 0 {
		return a.saveCausal(w.UUID, cur.History, seen)
	}
	if cur.exists && !cur.deleted && !th.covers(cur.History) {
		r := convertBoard(*local)
		r.Stamp = w.Stamp.next(cur.stamp)
		history := cur.History.join(th, r.Stamp.dot())
		return a.writeBoard(r, history, seen.join(history), true)
	}
	if local != nil {
		// 分组可能因另一台设备的并发修改而恢复。归属随删除清空却不产生新版本，不登记就只有本机丢失它。
		members, err := a.tx.PinboardClips(w.UUID)
		if err != nil {
			return err
		}
		for _, m := range members {
			if err := a.awaitBoard(w.UUID, m); err != nil {
				return err
			}
		}
		a.sum.BoardsChanged = true
	}
	if err := a.tx.DeletePinboard(w.tombstone()); err != nil {
		return err
	}
	return a.saveCausal(w.UUID, th, nil)
}
