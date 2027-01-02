package syncengine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/storage"
)

const (
	lanProtocol      = 1
	listPage         = 5000
	fetchBatch       = 200
	maxReplyBytes    = maxRecordBytes + 8<<20
	maxListedClips   = 2_000_000
	replyTargetBytes = 4 << 20
)

type lanHello struct {
	Proto  int    `json:"v"`
	Device string `json:"d"`
	Name   string `json:"n"`
}

type lanRequest struct {
	Op    string   `json:"op"`
	Page  int      `json:"page,omitempty"`
	UUIDs []string `json:"ids,omitempty"`
	Media string   `json:"media,omitempty"`
}

const (
	opList  = "list"
	opGet   = "get"
	opMedia = "media"
	opDone  = "done"
)

/**
 * clipRef 为清单中的一条，只含判断先后所需的信息，正文按需索取。
 */
type clipRef struct {
	recordMeta
	Copied int64  `json:"cp"`
	Digest string `json:"g"`
	Image  bool   `json:"i,omitempty"`
	Pinned bool   `json:"p,omitempty"`
	Board  string `json:"bd,omitempty"`
}

type listReply struct {
	Boards []wireBoard `json:"bs,omitempty"`
	Tombs  []wireTomb  `json:"ds,omitempty"`
	Clips  []clipRef   `json:"cs,omitempty"`
	More   bool        `json:"more,omitempty"`
}

type getReply struct {
	Clips []json.RawMessage `json:"cs,omitempty"`
	/** Gone 为索取期间已经不可发送的标识。 */
	Gone []string `json:"gone,omitempty"`
}

/**
 * rejected 记住本次运行中没有写入的远端版本。局域网每轮都按清单对比，不记住就会反复索取同一条内容。
 */
type rejected struct {
	mu    sync.Mutex
	items map[string]stamp
}

func (r *rejected) add(uuid string, s stamp) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.items == nil || len(r.items) > 100_000 {
		r.items = map[string]stamp{}
	}
	r.items[uuid] = s
}

func (r *rejected) has(uuid string, s stamp) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.items[uuid] == s
}

/**
 * lanExchange 在一条已认证的连接上完成双向同步。局域网不使用日志：双方交换清单后只传差异，
 * 中断后重新开始即可，也不需要为每台设备保存进度。
 */
type lanExchange struct {
	store         *storage.Store
	device        string
	name          string
	includeImages bool
	keepAfter     time.Time
	rejected      *rejected
	ring          *keyring
	/** now 为空时使用系统时间。 */
	now func() time.Time
}

/**
 * run 依次让双方各拉取一次。发起方先拉取合并，再由对端拉取合并后的结果，因此一条连接就能让两端一致。
 * @param peer 由证书指纹确定的已配对设备。
 * @returns 对端当前的设备名与设备标识。证书才是身份依据：对端发现资料库另有副本时会更换设备标识，
 * 此时以新标识继续同步，由调用方更新记录。
 */
func (l *lanExchange) run(ctx context.Context, f *frameConn, peer domain.SyncPeer) (Summary, lanHello, error) {
	mine := lanHello{Proto: lanProtocol, Device: l.device, Name: l.name}
	var theirs lanHello
	hello := func() error {
		if f.initiator {
			if err := f.send(mine); err != nil {
				return err
			}
			return f.receive(&theirs, maxHelloBytes)
		}
		if err := f.receive(&theirs, maxHelloBytes); err != nil {
			return err
		}
		return f.send(mine)
	}
	if err := hello(); err != nil {
		return Summary{}, theirs, err
	}
	switch {
	case theirs.Proto != lanProtocol:
		return Summary{}, theirs, fmt.Errorf("%w: unsupported protocol", ErrTampered)
	case theirs.Device == l.device:
		return Summary{}, theirs, ErrSameDevice
	case theirs.Device != peer.DeviceID && !wireUUID.MatchString(theirs.Device):
		return Summary{}, theirs, fmt.Errorf("%w: malformed device id", ErrTampered)
	}
	if err := agreeKey(f, l.ring); err != nil {
		return Summary{}, theirs, err
	}
	var sum Summary
	var err error
	if f.initiator {
		if sum, err = l.pull(ctx, f); err == nil {
			var sent int
			sent, err = l.serve(ctx, f)
			sum.Uploaded = sent
		}
	} else {
		var sent int
		if sent, err = l.serve(ctx, f); err == nil {
			sum, err = l.pull(ctx, f)
			sum.Uploaded = sent
		}
	}
	theirs.Name = cleanName(theirs.Name)
	return sum, theirs, err
}

// ---------- 提供数据 ----------

/**
 * offer 为本机此刻可以提供的内容。对端只能索取清单中列出的条目与图片，不能借此探测其他内容。
 */
type offer struct {
	boards []wireBoard
	tombs  []wireTomb
	clips  []clipRef
	stamps map[string]stamp
	media  map[string]string
}

func (l *lanExchange) buildOffer(ctx context.Context, x *exporter) (*offer, error) {
	repo := l.store.Sync()
	o := &offer{stamps: map[string]stamp{}, media: map[string]string{}}
	boards, err := repo.ListPinboards(ctx, false)
	if err != nil {
		return nil, err
	}
	for _, b := range boards {
		if w, reason := x.board(b); reason == sendOK {
			o.boards = append(o.boards, w)
		}
	}
	tombs, err := repo.ListTombstones(ctx, false, 1<<30)
	if err != nil {
		return nil, err
	}
	for _, t := range tombs {
		o.tombs = append(o.tombs, x.tomb(t))
	}
	for after := int64(0); ; {
		clips, err := repo.ListClips(ctx, false, after, pageSize)
		if err != nil {
			return nil, err
		}
		for _, c := range clips {
			after = c.Item.ID
			w, _, reason := x.clip(c)
			if reason != sendOK {
				continue
			}
			o.clips = append(o.clips, clipRef{
				recordMeta: w.recordMeta, Copied: w.Copied, Digest: w.digest()[:16], Image: w.Media != "", Pinned: w.Pinned, Board: w.Board,
			})
			o.stamps[w.UUID] = w.Stamp
			if w.Media != "" {
				o.media[w.Media] = w.UUID
			}
		}
		if len(clips) < pageSize {
			return o, nil
		}
	}
}

/**
 * serve 响应对端请求，直到对端结束拉取。返回发出的条目数。
 */
func (l *lanExchange) serve(ctx context.Context, f *frameConn) (int, error) {
	repo := l.store.Sync()
	x, err := newExporter(ctx, repo, l.includeImages)
	if err != nil {
		return 0, err
	}
	o, err := l.buildOffer(ctx, x)
	if err != nil {
		return 0, err
	}
	sent := 0
	for {
		var req lanRequest
		if err := f.receive(&req, maxHelloBytes+fetchBatch*64); err != nil {
			return sent, err
		}
		if err := ctx.Err(); err != nil {
			return sent, err
		}
		switch req.Op {
		case opDone:
			return sent, nil
		case opList:
			if err := f.send(o.page(req.Page)); err != nil {
				return sent, err
			}
		case opGet:
			reply, err := l.clips(ctx, repo, x, o, req.UUIDs)
			if err != nil {
				return sent, err
			}
			sent += len(reply.Clips)
			if err := f.send(reply); err != nil {
				return sent, err
			}
		case opMedia:
			data, err := l.media(ctx, repo, x, o, req.Media)
			if err != nil {
				return sent, err
			}
			if err := f.write(data); err != nil {
				return sent, err
			}
		default:
			return sent, fmt.Errorf("%w: unknown request", ErrTampered)
		}
	}
}

func (o *offer) page(n int) listReply {
	start := min(max(n, 0)*listPage, len(o.clips))
	end := min(start+listPage, len(o.clips))
	r := listReply{Clips: o.clips[start:end], More: end < len(o.clips)}
	if n == 0 {
		r.Boards, r.Tombs = o.boards, o.tombs
	}
	return r
}

func (l *lanExchange) clips(ctx context.Context, repo *storage.SyncRepository, x *exporter, o *offer, uuids []string) (getReply, error) {
	var reply getReply
	size := 0
	for i, uuid := range uuids {
		if i >= fetchBatch || size > replyTargetBytes {
			break
		}
		raw := json.RawMessage(nil)
		if _, offered := o.stamps[uuid]; offered {
			// 发送的一刻重新读取，清单生成之后进入私密分组的条目不会被送出。
			c, err := repo.Clip(ctx, uuid)
			if err != nil && !errors.Is(err, domain.ErrNotFound) {
				return reply, err
			}
			if err == nil {
				if _, data, reason := x.clip(*c); reason == sendOK {
					raw = data
				}
			}
		}
		if raw == nil {
			reply.Gone = append(reply.Gone, uuid)
			continue
		}
		reply.Clips = append(reply.Clips, raw)
		size += len(raw)
	}
	return reply, nil
}

/**
 * media 返回图片原始字节，首字节为 1 表示存在、0 表示已不可提供。
 */
func (l *lanExchange) media(ctx context.Context, repo *storage.SyncRepository, x *exporter, o *offer, sum string) ([]byte, error) {
	none := []byte{0}
	uuid, ok := o.media[sum]
	if !ok {
		return none, nil
	}
	c, err := repo.Clip(ctx, uuid)
	if errors.Is(err, domain.ErrNotFound) {
		return none, nil
	}
	if err != nil {
		return nil, err
	}
	if w, _, reason := x.clip(*c); reason != sendOK || w.Media != sum {
		return none, nil
	}
	data, err := readImageFile(c.Item.MediaOriginalPath)
	if err != nil || sumHex(data) != sum {
		return none, nil
	}
	return append([]byte{1}, data...), nil
}

// ---------- 拉取数据 ----------

/**
 * localRef 为本机某个标识的当前版本，用于与对端清单比对。
 */
type localRef struct {
	stamp   stamp
	history clock
	seen    clock
	copied  int64
	digest  string
	board   string
	deleted bool
}

func (l *lanExchange) localIndex(ctx context.Context) (map[string]localRef, map[string]localRef, error) {
	repo := l.store.Sync()
	// 比对时需要看到本机的全部图片，是否接收图片由 pull 另行判断。
	x, err := newExporter(ctx, repo, true)
	if err != nil {
		return nil, nil, err
	}
	o, err := l.buildOffer(ctx, x)
	if err != nil {
		return nil, nil, err
	}
	clips, boards := map[string]localRef{}, map[string]localRef{}
	ref := func(m recordMeta) localRef {
		h := m.history()
		return localRef{stamp: m.Stamp, history: h, seen: h.join(decodeCausal(x.causal[stateCausalPrefix+m.UUID]).Seen)}
	}
	for _, c := range o.clips {
		r := ref(c.recordMeta)
		r.copied, r.digest, r.board = c.Copied, c.Digest, c.Board
		clips[c.UUID] = r
	}
	for _, b := range o.boards {
		r := ref(b.recordMeta)
		r.digest = b.digest()
		boards[b.UUID] = r
	}
	for _, t := range o.tombs {
		r := ref(t.recordMeta)
		r.deleted = true
		if t.Entity == domain.SyncEntityClip {
			clips[t.UUID] = r
		} else {
			boards[t.UUID] = r
		}
	}
	return clips, boards, nil
}

/**
 * wanted 判断是否需要对端这一条的正文，touch 表示只有复制时间更新。
 */
func (l *lanExchange) wanted(c clipRef, local map[string]localRef) (want, touch bool) {
	if !c.valid() || (c.Image && !l.includeImages) || l.rejected.has(c.UUID, c.Stamp) {
		return false, false
	}
	cur, ok := local[c.UUID]
	if !ok {
		return c.Pinned || c.Board != "" || l.keepAfter.IsZero() || c.Copied >= l.keepAfter.UnixNano(), false
	}
	order := c.Stamp.cmp(cur.stamp)
	switch {
	case order > 0:
		return true, false
	case cur.deleted:
		// 更旧但互不知情的修改会让条目恢复，见 applier.clip。
		return order < 0 && !cur.history.covers(c.history()), false
	case order == 0:
		return c.Digest != cur.digest || c.Board > cur.board, c.Copied > cur.copied
	default:
		return !cur.seen.covers(c.history()), c.Copied > cur.copied
	}
}

func (l *lanExchange) pull(ctx context.Context, f *frameConn) (Summary, error) {
	var sum Summary
	local, localBoards, err := l.localIndex(ctx)
	if err != nil {
		return sum, err
	}
	m := &merger{
		store: l.store, via: domain.SyncTransportLAN, now: l.now, includeImages: l.includeImages, keepAfter: l.keepAfter, skipped: l.rejected.add,
		fetch: func(ctx context.Context, want string) ([]byte, error) { return l.fetchMedia(ctx, f, want) },
	}

	var tail body
	var want []string
	total := 0
	for page := 0; ; page++ {
		if err := ctx.Err(); err != nil {
			return sum, err
		}
		if err := f.send(lanRequest{Op: opList, Page: page}); err != nil {
			return sum, err
		}
		var reply listReply
		if err := f.receive(&reply, maxReplyBytes); err != nil {
			return sum, err
		}
		if total += len(reply.Clips); total > maxListedClips {
			return sum, ErrTooLarge
		}
		if page == 0 {
			var boards []wireBoard
			for _, b := range reply.Boards {
				if cur, ok := localBoards[b.UUID]; !ok || cur.stamp != b.Stamp || cur.digest != b.digest() {
					boards = append(boards, b)
				}
			}
			for _, t := range reply.Tombs {
				known := local
				if t.Entity == domain.SyncEntityPinboard {
					known = localBoards
				}
				if cur, ok := known[t.UUID]; !ok || !cur.deleted || t.Stamp.cmp(cur.stamp) > 0 {
					tail.Tombs = append(tail.Tombs, t)
				}
			}
			if len(boards) > 0 {
				// 先写入分组，随后到达的条目才能直接归入。
				got, err := m.apply(ctx, body{Boards: boards}, nil)
				if err != nil {
					return sum, err
				}
				sum.add(got)
			}
		}
		for _, c := range reply.Clips {
			need, touch := l.wanted(c, local)
			if (need || touch) && m.tooEarly(max(c.latest(), c.Copied), &sum) {
				// 先不索取正文，下一轮会再次对比。
				continue
			}
			if need {
				want = append(want, c.UUID)
			} else if touch {
				tail.Touches = append(tail.Touches, wireTouch{UUID: c.UUID, Copied: c.Copied})
			}
		}
		if !reply.More || len(reply.Clips) == 0 {
			break
		}
	}

	for len(want) > 0 {
		if err := ctx.Err(); err != nil {
			return sum, err
		}
		chunk := want[:min(fetchBatch, len(want))]
		if err := f.send(lanRequest{Op: opGet, UUIDs: chunk}); err != nil {
			return sum, err
		}
		var reply getReply
		if err := f.receive(&reply, maxReplyBytes); err != nil {
			return sum, err
		}
		// 对端按请求顺序返回，数量不足表示回复已经够大，剩余部分下次再取。
		n := len(reply.Clips) + len(reply.Gone)
		if n == 0 || n > len(chunk) {
			return sum, fmt.Errorf("%w: unexpected reply", ErrTampered)
		}
		want = want[n:]
		got, err := m.apply(ctx, body{Clips: reply.Clips}, nil)
		sum.add(got)
		if err != nil {
			return sum, err
		}
	}

	// 墓碑放在条目之后：合并同一内容的两个标识时，保留下来的那条必须先到。
	for !tail.empty() {
		part := body{
			Touches: tail.Touches[:min(1000, len(tail.Touches))],
			Tombs:   tail.Tombs[:min(1000, len(tail.Tombs))],
		}
		tail.Touches, tail.Tombs = tail.Touches[len(part.Touches):], tail.Tombs[len(part.Tombs):]
		got, err := m.apply(ctx, part, nil)
		sum.add(got)
		if err != nil {
			return sum, err
		}
	}
	return sum, f.send(lanRequest{Op: opDone})
}

func (l *lanExchange) fetchMedia(ctx context.Context, f *frameConn, sum string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := f.send(lanRequest{Op: opMedia, Media: sum}); err != nil {
		return nil, err
	}
	data, err := f.read(maxImageBytes+1, 5*time.Minute)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || data[0] != 1 {
		return nil, errMediaMissing
	}
	return data[1:], nil
}
