package syncengine

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/storage"
	"github.com/nishiki4love/AmberClipper/internal/vault"
)

/**
 * WebDAV 目录布局。除 key 外的名称全部由组密钥派生：
 *
 *	amberclipper-sync-v1/
 *	  key               口令包裹的组密钥
 *	  <根目录>/          随组密钥变化，更换密钥后旧设备的数据自然隔离
 *	    <设备目录>/      只有该设备写入，其他设备只读，因此不存在多写者冲突
 *	      head          最新序号、哈希链末端、快照清单
 *	      批次、快照分片、图片
 *
 * 写入顺序固定为：图片、批次、head。head 是提交点，中断时多出来的文件没有任何引用，由下次整理清除。
 */
const (
	davSpace     = "amberclipper-sync-v1"
	davKeyPath   = davSpace + "/key"
	davFormat    = 1
	batchTarget  = 1 << 20
	batchRecords = 200
	pageSize     = 200
	maxHeadBytes = 4 << 20
	maxBatchFile = maxRecordBytes + 4<<20
	maxMediaFile = maxImageBytes + 4<<10
	maxDevices   = 64

	stateOwn    = "dav/own"
	stateGroup  = "dav/group"
	stateImages = "dav/images"
	cursorKey   = "dav/cursor/"

	/** tombstoneKeep 为墓碑保留时长。离线更久的设备可能把已删除的内容带回来。 */
	tombstoneKeep = 180 * 24 * time.Hour
	/**
	 * snapshotMaxAge 为快照的最长使用时间。其他设备清理目录后，本机快照引用的图片可能已经不在服务器上，
	 * 定期重写会重新检查并补传。
	 */
	snapshotMaxAge = 30 * 24 * time.Hour
	/** compactEvery 为触发快照压缩的批次数。 */
	compactEvery = 64
)

/**
 * ownStream 为本机写入流的本地状态。Pending 在写 head 之前落库：
 * 崩溃后若 head 已经更新而本地状态没有，凭它认出那是自己写的，不会误判为另一台设备。
 */
type ownStream struct {
	Dir      string       `json:"dir"`
	Seq      int64        `json:"seq"`
	Hash     string       `json:"hash"`
	Snap     *snapshotRef `json:"snap,omitempty"`
	PrevSnap *snapshotRef `json:"prev,omitempty"`
	Pending  *streamHead  `json:"pending,omitempty"`
	Retired  []string     `json:"retired,omitempty"`
	/**
	 * At 为最近一次提交的时间。资料库被复制或恢复到旧备份后，两份的修改从某一刻起分开，
	 * 不晚于 At 的修改一定双方都有，见 renewDevice。
	 */
	At int64 `json:"at,omitempty"`
}

/**
 * snapshotRef 描述一份快照：它包含序号 Seq 及之前全部批次的结果，Hash 为该处的哈希链值。
 */
type snapshotRef struct {
	Gen   int64    `json:"gen"`
	At    int64    `json:"at"`
	Seq   int64    `json:"seq"`
	Hash  string   `json:"hash"`
	Parts []string `json:"parts"`
}

type streamHead struct {
	Format  int              `json:"v"`
	Seq     int64            `json:"seq"`
	Hash    string           `json:"hash"`
	Snap    *snapshotRef     `json:"snap,omitempty"`
	Seen    map[string]int64 `json:"seen,omitempty"`
	Retired []string         `json:"retired,omitempty"`
	Device  string           `json:"device"`
	Name    string           `json:"name"`
	At      int64            `json:"at"`
}

/**
 * streamCursor 为本机对其他设备写入流的读取进度，同时是检测回滚的依据。
 */
type streamCursor struct {
	Seq    int64  `json:"seq"`
	Hash   string `json:"hash"`
	Gen    int64  `json:"gen"`
	Device string `json:"device"`
	Name   string `json:"name"`
	At     int64  `json:"at"`
	/** Reload 为 now 时从快照重新读取，为 next 时等对方发布新快照后再读，用于补回当时没有得到的内容。 */
	Reload string `json:"reload,omitempty"`
	/** RetryAt 非零时，到达该时间后从快照重新读取，用于取回因时间超前而暂缓的记录。 */
	RetryAt int64 `json:"retry,omitempty"`
}

/**
 * postpone 把本批没有写入的内容记入进度，游标前进之后才能再回来取。
 */
func (c *streamCursor) postpone(sum Summary) {
	if sum.MissingMedia > 0 {
		c.Reload = reloadNext
	}
	c.RetryAt = max(c.RetryAt, sum.retryAt)
}

const (
	reloadNow  = "now"
	reloadNext = "next"
	/** reloadBoth 先从当前快照重新读取，再等对方的下一份快照，见 davSync.reloadOthers。 */
	reloadBoth = "both"
)

/** batchFile 为批次与快照分片的明文外层。 */
type batchFile struct {
	Prev string `json:"prev,omitempty"`
	Body body   `json:"body"`
}

/**
 * davSync 为一轮 WebDAV 同步。
 */
type davSync struct {
	dav           *davClient
	keys          *groupKeys
	store         *storage.Store
	clock         Clock
	random        io.Reader
	device        string
	name          string
	includeImages bool
	keepAfter     time.Time
	/** compact 为触发快照压缩的批次数，零值使用 compactEvery。 */
	compact int64

	root string
	sum  Summary
	/** media 记录各目录中已有的图片名，按需列出一次。 */
	media map[string]mediaFile
	dirs  []string
	seen  map[string]int64
	/** cursors 为本轮各设备的读取进度，只在 pullAll 期间使用。 */
	cursors map[string]streamCursor

	ownDir  string
	retired []string
	/** keep 为本机快照仍在引用的图片，整理目录时保留。 */
	keep map[string]bool
}

type mediaFile struct {
	dir  string
	size int64
}

/** sealedOverhead 为密文相对明文增加的字节数：随机数与认证标签。 */
const sealedOverhead = vault.GCMNonceSize + 16

func (d *davSync) randomName() (string, error) {
	b := make([]byte, 20)
	if _, err := io.ReadFull(d.random, b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func loadJSON(ctx context.Context, repo *storage.SyncRepository, key string, v any) (bool, error) {
	raw, err := repo.State(ctx, key)
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// 状态只由本机写入，损坏时按不存在处理并重新建立，远端数据不受影响。
	return json.Unmarshal([]byte(raw), v) == nil, nil
}

func saveJSON(ctx context.Context, repo *storage.SyncRepository, key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return repo.SetState(ctx, key, string(raw))
}

/**
 * openSpace 取得组密钥：服务器上已有密钥文件时用口令解开，没有时新建。
 * 曾经同步过而服务器上的密钥文件消失时，必须由用户确认才重建，否则服务器可以借此让各设备悄悄分裂成互不相通的几组。
 */
func openSpace(ctx context.Context, dav *davClient, repo *storage.SyncRepository, passphrase []byte, params vault.KDFParams, random io.Reader, allowReset bool) (*groupKeys, error) {
	data, err := dav.get(ctx, davKeyPath, maxKeyFileBytes)
	if err == nil {
		f, err := parseKeyFile(data)
		if err != nil {
			return nil, err
		}
		if len(passphrase) == 0 {
			return nil, ErrPassphraseRequired
		}
		return openKeyFile(f, passphrase)
	}
	if !errors.Is(err, errRemoteNotFound) {
		return nil, err
	}
	group, err := repo.State(ctx, stateGroup)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return nil, err
	}
	if group != "" && !allowReset {
		return nil, ErrRemoteReset
	}
	if len(passphrase) == 0 {
		return nil, ErrPassphraseRequired
	}
	keys, err := generateGroupKeys(random)
	if err != nil {
		return nil, err
	}
	defer keys.zero()
	file, err := sealKeyFile(keys, passphrase, params, random)
	if err != nil {
		return nil, err
	}
	if err := ensureSpace(ctx, dav); err != nil {
		return nil, err
	}
	// 两台设备可能同时初始化。条件写入让先到者生效，不支持条件写入的服务器则以随后读回的内容为准。
	if err := dav.putNew(ctx, davKeyPath, file); err != nil && !errors.Is(err, errPrecondition) {
		return nil, err
	}
	if data, err = dav.get(ctx, davKeyPath, maxKeyFileBytes); err != nil {
		return nil, err
	}
	f, err := parseKeyFile(data)
	if err != nil {
		return nil, err
	}
	return openKeyFile(f, passphrase)
}

func ensureSpace(ctx context.Context, dav *davClient) error {
	err := dav.mkdir(ctx, davSpace)
	if errors.Is(err, errRemoteNotFound) {
		// 用户填写的目录本身还不存在。
		if err := dav.mkdir(ctx, ""); err != nil {
			return err
		}
		return dav.mkdir(ctx, davSpace)
	}
	return err
}

/**
 * verifyGroup 在使用钥匙串中保存的组密钥时核对服务器，口令被更换后旧密钥不应继续写入。
 */
func verifyGroup(ctx context.Context, dav *davClient, keys *groupKeys) error {
	data, err := dav.get(ctx, davKeyPath, maxKeyFileBytes)
	if errors.Is(err, errRemoteNotFound) {
		return ErrRemoteReset
	}
	if err != nil {
		return err
	}
	f, err := parseKeyFile(data)
	if err != nil {
		return err
	}
	if f.KeyID != keys.id {
		return ErrPassphraseRequired
	}
	return nil
}

/**
 * run 执行一轮同步：先读后写。读取失败的设备不影响其他设备，也不阻止本机上传。
 */
func (d *davSync) run(ctx context.Context) (Summary, error) {
	repo := d.store.Sync()
	d.root = davSpace + "/" + d.keys.name("root")
	if err := d.adoptGroup(ctx, repo); err != nil {
		return d.sum, err
	}
	entries, err := d.dav.list(ctx, d.root)
	if errors.Is(err, errRemoteNotFound) {
		if err = ensureSpace(ctx, d.dav); err == nil {
			err = d.dav.mkdir(ctx, d.root)
		}
		entries = nil
	}
	if err != nil {
		return d.sum, err
	}
	for _, e := range entries {
		if e.dir {
			d.dirs = append(d.dirs, e.name)
		}
	}
	slices.Sort(d.dirs)
	if len(d.dirs) > maxDevices {
		return d.sum, fmt.Errorf("%w: too many device folders", ErrTooLarge)
	}

	own, err := d.loadOwn(ctx, repo)
	if err != nil {
		return d.sum, err
	}
	d.ownDir, d.retired = own.Dir, own.Retired
	pullErr := d.pullAll(ctx, repo, own)
	if ctx.Err() != nil {
		return d.sum, ctx.Err()
	}
	return d.sum, errors.Join(pullErr, d.push(ctx, repo, own))
}

/**
 * adoptGroup 在组密钥变化或重新启用图片时重置读取进度。
 */
func (d *davSync) adoptGroup(ctx context.Context, repo *storage.SyncRepository) error {
	group, err := repo.State(ctx, stateGroup)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return err
	}
	cursors, err := repo.StatesWithPrefix(ctx, cursorKey)
	if err != nil {
		return err
	}
	if group != d.keys.id {
		for key := range cursors {
			if err := repo.DeleteState(ctx, key); err != nil {
				return err
			}
		}
		if err := repo.DeleteState(ctx, stateOwn); err != nil {
			return err
		}
		if err := repo.SetState(ctx, stateGroup, d.keys.id); err != nil {
			return err
		}
		cursors = nil
	}
	images, err := repo.State(ctx, stateImages)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return err
	}
	now := strconv.FormatBool(d.includeImages)
	if images == now {
		return nil
	}
	if d.includeImages {
		// 关闭期间跳过的图片只存在于已经读过的批次里。
		for key, raw := range cursors {
			var c streamCursor
			if json.Unmarshal([]byte(raw), &c) == nil {
				c.Reload = reloadNow
				if err := saveJSON(ctx, repo, key, c); err != nil {
					return err
				}
			}
		}
	}
	return repo.SetState(ctx, stateImages, now)
}

// ---------- 文件命名与加解密 ----------

func (d *davSync) file(dir, kind string, n ...int64) string {
	parts := []string{dir, kind}
	for _, v := range n {
		parts = append(parts, strconv.FormatInt(v, 10))
	}
	return d.root + "/" + dir + "/" + d.keys.name(parts...)
}

func (d *davSync) mediaName(sum string) string { return d.keys.name("media", sum) }

func aadFor(kind, dir string, n ...int64) string {
	return fmt.Sprintf("amberclipper:sync:%s:%d|%s|%v", kind, davFormat, dir, n)
}

func (d *davSync) readHead(ctx context.Context, dir string) (*streamHead, error) {
	for attempt := 0; ; attempt++ {
		data, err := d.dav.get(ctx, d.file(dir, "head"), maxHeadBytes)
		if err != nil {
			return nil, err
		}
		h, err := d.openHead(dir, data)
		// 不支持 MOVE 的服务器上可能读到写了一半的 head，稍候重读一次再下结论。
		if err == nil || attempt > 0 {
			return h, err
		}
		if err := sleep(ctx, d.clock, time.Second); err != nil {
			return nil, err
		}
	}
}

func (d *davSync) openHead(dir string, data []byte) (*streamHead, error) {
	plain, err := openSealed(d.keys.batch, data, aadFor("head", dir))
	if err != nil {
		return nil, err
	}
	var h streamHead
	if json.Unmarshal(plain, &h) != nil || h.Format != davFormat || h.Seq < 0 || (h.Snap == nil) || h.Snap.Seq > h.Seq {
		return nil, fmt.Errorf("%w: malformed head", ErrTampered)
	}
	return &h, nil
}

// ---------- 读取 ----------

func (d *davSync) pullAll(ctx context.Context, repo *storage.SyncRepository, own *ownStream) error {
	var errs []error
	raw, err := repo.StatesWithPrefix(ctx, cursorKey)
	if err != nil {
		return err
	}
	cursors := map[string]streamCursor{}
	for key, value := range raw {
		var c streamCursor
		if json.Unmarshal([]byte(value), &c) == nil {
			cursors[key[len(cursorKey):]] = c
		}
	}

	heads := map[string]*streamHead{}
	retired := map[string]bool{}
	for _, dir := range own.Retired {
		retired[dir] = true
	}
	for _, dir := range d.dirs {
		if dir == own.Dir || retired[dir] {
			continue
		}
		h, err := d.readHead(ctx, dir)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, errRemoteNotFound) {
			// 新设备刚建好目录、尚未提交 head 时属于正常情况；读过之后消失才是异常。
			if _, known := cursors[dir]; known {
				errs = append(errs, fmt.Errorf("%w: head disappeared", ErrRollback))
			}
			continue
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		heads[dir] = h
		for _, r := range h.Retired {
			retired[r] = true
		}
	}
	for dir := range cursors {
		switch {
		case retired[dir]:
			if err := repo.DeleteState(ctx, cursorKey+dir); err != nil {
				return err
			}
			delete(cursors, dir)
		case !slices.Contains(d.dirs, dir) && dir != own.Dir:
			errs = append(errs, fmt.Errorf("%w: device folder disappeared", ErrRollback))
		}
	}

	for dir, h := range heads {
		if retired[dir] || h.Device != d.device {
			continue
		}
		// 资料库在首次同步之前就被复制，两份各自建立了目录，只能凭相同的设备标识认出。
		// 无从得知两份何时分开，因此尚未上传的修改全部视为本机独有，宁可多留一份冲突副本。
		id, err := renewDevice(ctx, repo, 0, func(*storage.SyncTx) error { return nil })
		if err != nil {
			return err
		}
		d.device = id
		break
	}

	// 其他设备见过的进度可以揭穿只对本机隐藏的回滚，新加入的设备同样受益。
	witness := map[string]int64{}
	for _, h := range heads {
		for dir, seq := range h.Seen {
			witness[dir] = max(witness[dir], seq)
		}
	}

	for dir, h := range heads {
		if cur, known := cursors[dir]; known && !retired[dir] && cur.Seq < h.Snap.Seq {
			if err := d.reloadOthers(ctx, repo, cursors, dir); err != nil {
				return err
			}
		}
	}

	d.seen = map[string]int64{}
	d.cursors = cursors
	for _, dir := range slices.Sorted(maps.Keys(heads)) {
		if retired[dir] {
			continue
		}
		cur, known := cursors[dir]
		next, err := d.pullStream(ctx, repo, dir, heads[dir], cur, known, witness[dir])
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			errs = append(errs, err)
		}
		if next.Seq > 0 || next.Hash != "" || known || err == nil {
			d.seen[dir] = next.Seq
		}
	}
	return errors.Join(errs...)
}

/**
 * reloadOthers 在本机落后到只能改读某台设备的快照时调用。被跳过的批次里可能有它随后按保留策略清掉的内容，
 * 快照已经不再包含。其他设备当时收到过，却不会主动转发，因此从它们的快照补取；
 * 它们也许是在上一份快照之后才收到，所以下一份快照同样要读。
 */
func (d *davSync) reloadOthers(ctx context.Context, repo *storage.SyncRepository, cursors map[string]streamCursor, except string) error {
	for dir, c := range cursors {
		if dir == except || c.Reload == reloadBoth {
			continue
		}
		c.Reload = reloadBoth
		cursors[dir] = c
		if err := saveJSON(ctx, repo, cursorKey+dir, c); err != nil {
			return err
		}
	}
	return nil
}

/**
 * pullStream 读取一台设备的新批次。每批与游标同事务提交，中断后从下一批继续。
 */
func (d *davSync) pullStream(ctx context.Context, repo *storage.SyncRepository, dir string, h *streamHead, cur streamCursor, known bool, witness int64) (streamCursor, error) {
	refetched := false
	refetch := func() error {
		if refetched {
			return nil
		}
		refetched = true
		next, err := d.readHead(ctx, dir)
		if err == nil {
			h = next
		}
		return err
	}
	now := d.clock.Now().UnixNano()
	if h.Seq < witness {
		// 见证者可能在本机读取 head 之后才看到新批次，重读一次排除这种情况。
		if err := refetch(); err != nil {
			return cur, err
		}
		if h.Seq < witness {
			return cur, fmt.Errorf("%w: another device has seen newer data", ErrRollback)
		}
	}
	if known && (h.Seq < cur.Seq || (h.Seq == cur.Seq && h.Hash != cur.Hash) || h.Snap.Gen < cur.Gen) {
		return cur, fmt.Errorf("%w: sequence moved backwards", ErrRollback)
	}
	floor := cur.Seq
	for {
		fresh := !known || cur.Seq < h.Snap.Seq || cur.Reload == reloadNow || cur.Reload == reloadBoth || (cur.Reload == reloadNext && h.Snap.Gen > cur.Gen) ||
			(cur.RetryAt > 0 && cur.RetryAt <= now)
		if fresh {
			if err := d.pullSnapshot(ctx, repo, dir, h, &cur); err != nil {
				return cur, err
			}
			known = true
		}
		restart, err := d.pullBatches(ctx, repo, dir, h, &cur)
		if err != nil {
			return cur, err
		}
		if !restart {
			break
		}
		// 读取期间对方完成了压缩并删除旧批次，按新的 head 重新开始。
		before := h.Snap.Seq
		if err := refetch(); err != nil {
			return cur, err
		}
		if h.Snap.Seq <= before {
			return cur, fmt.Errorf("%w: sequence %d", ErrMissingBatch, cur.Seq+1)
		}
		if err := d.reloadOthers(ctx, repo, d.cursors, dir); err != nil {
			return cur, err
		}
	}
	if cur.Hash != h.Hash || cur.Seq != h.Seq || cur.Seq < floor {
		return cur, fmt.Errorf("%w: hash chain does not match head", ErrTampered)
	}
	cur.Device, cur.Name, cur.At = h.Device, h.Name, h.At
	return cur, saveJSON(ctx, repo, cursorKey+dir, cur)
}

func (d *davSync) pullSnapshot(ctx context.Context, repo *storage.SyncRepository, dir string, h *streamHead, cur *streamCursor) error {
	var skipped Summary
	for i, want := range h.Snap.Parts {
		data, err := d.dav.get(ctx, d.file(dir, "snapshot", h.Snap.Gen, int64(i)), maxBatchFile)
		if errors.Is(err, errRemoteNotFound) {
			return fmt.Errorf("%w: snapshot part", ErrMissingBatch)
		}
		if err != nil {
			return err
		}
		if sumHex(data) != want {
			return fmt.Errorf("%w: snapshot part does not match head", ErrTampered)
		}
		f, err := d.openBatch(data, aadFor("snapshot", dir, h.Snap.Gen, int64(i)))
		if err != nil {
			return err
		}
		sum, err := d.merger(dir).apply(ctx, f.Body, nil)
		d.sum.add(sum)
		if err != nil {
			return err
		}
		skipped.add(sum)
	}
	next := *cur
	next.Seq, next.Hash, next.Gen, next.Reload, next.RetryAt = h.Snap.Seq, h.Snap.Hash, h.Snap.Gen, "", 0
	if cur.Reload == reloadBoth {
		next.Reload = reloadNext
	}
	next.postpone(skipped)
	// 重新读取快照时不得降低已经见过的最高序号，否则中途崩溃会让回滚检测失效；此时保留旧游标，下次重来。
	if next.Seq >= cur.Seq {
		if err := saveJSON(ctx, repo, cursorKey+dir, next); err != nil {
			return err
		}
	}
	*cur = next
	return nil
}

func (d *davSync) pullBatches(ctx context.Context, repo *storage.SyncRepository, dir string, h *streamHead, cur *streamCursor) (restart bool, err error) {
	floor := int64(0)
	var saved streamCursor
	if ok, err := loadJSON(ctx, repo, cursorKey+dir, &saved); err != nil {
		return false, err
	} else if ok {
		floor = saved.Seq
	}
	for cur.Seq < h.Seq {
		n := cur.Seq + 1
		data, err := d.dav.get(ctx, d.file(dir, "batch", n), maxBatchFile)
		if errors.Is(err, errRemoteNotFound) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		f, err := d.openBatch(data, aadFor("batch", dir, n))
		if err != nil {
			return false, err
		}
		if f.Prev != cur.Hash {
			return false, fmt.Errorf("%w: batch %d breaks the hash chain", ErrTampered, n)
		}
		next := *cur
		next.Seq, next.Hash = n, sumHex(data)
		sum, err := d.merger(dir).apply(ctx, f.Body, func(tx *storage.SyncTx, sum Summary) error {
			// 与游标一起提交，随后的批次读取失败时也不会忘记这里还缺内容。
			next.postpone(sum)
			if next.Seq < floor {
				return nil
			}
			raw, err := json.Marshal(next)
			if err != nil {
				return err
			}
			return tx.SetState(cursorKey+dir, string(raw))
		})
		d.sum.add(sum)
		if err != nil {
			return false, err
		}
		*cur = next
	}
	return false, nil
}

func (d *davSync) openBatch(data []byte, aad string) (batchFile, error) {
	var f batchFile
	plain, err := openSealed(d.keys.batch, data, aad)
	if err != nil {
		return f, err
	}
	if json.Unmarshal(plain, &f) != nil {
		return f, fmt.Errorf("%w: malformed batch", ErrTampered)
	}
	return f, nil
}

func (d *davSync) merger(dir string) *merger {
	return &merger{
		store: d.store, via: domain.SyncTransportWebDAV, now: d.clock.Now, includeImages: d.includeImages, keepAfter: d.keepAfter,
		fetch: func(ctx context.Context, sum string) ([]byte, error) { return d.fetchMedia(ctx, dir, sum) },
	}
}

/**
 * fetchMedia 先在发布该批次的设备目录中查找图片，再查其他设备的目录：快照会引用由别的设备上传的图片。
 */
func (d *davSync) fetchMedia(ctx context.Context, dir, sum string) ([]byte, error) {
	name := d.mediaName(sum)
	data, err := d.dav.get(ctx, d.root+"/"+dir+"/"+name, maxMediaFile)
	if errors.Is(err, errRemoteNotFound) {
		if err := d.indexMedia(ctx); err != nil {
			return nil, err
		}
		holder, ok := d.media[name]
		if !ok {
			return nil, errMediaMissing
		}
		data, err = d.dav.get(ctx, d.root+"/"+holder.dir+"/"+name, maxMediaFile)
		if errors.Is(err, errRemoteNotFound) {
			return nil, errMediaMissing
		}
	}
	if err != nil {
		return nil, err
	}
	plain, err := openSealed(d.keys.media, data, "amberclipper:sync:media|"+name)
	if err != nil {
		// 损坏的图片与缺失同样处理：条目暂不写入，等对方的新快照补传后再取。
		return nil, errMediaMissing
	}
	return plain, nil
}

func (d *davSync) indexMedia(ctx context.Context) error {
	if d.media != nil {
		return nil
	}
	index := map[string]mediaFile{}
	for _, dir := range d.dirs {
		// 已作废的目录会在新快照发布后删除，里面的图片需要重新上传。
		if slices.Contains(d.retired, dir) {
			continue
		}
		entries, err := d.dav.list(ctx, d.root+"/"+dir)
		if errors.Is(err, errRemoteNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		for _, e := range entries {
			if !e.dir {
				index[e.name] = mediaFile{dir, e.size}
			}
		}
	}
	d.media = index
	return nil
}

// ---------- 写入 ----------

/**
 * loadOwn 核对服务器上的本机写入流。发现它与本地记录不一致时换用新目录：
 * 落后说明服务器被恢复到旧备份；超前说明资料库另有一份副本在使用（复制到了另一台电脑，或本机恢复了旧的资料库），
 * 此时还要更换设备标识，否则两份资料库的并发修改无法区分。继续写入原目录都会破坏其他设备看到的哈希链。
 */
func (d *davSync) loadOwn(ctx context.Context, repo *storage.SyncRepository) (*ownStream, error) {
	var own ownStream
	ok, err := loadJSON(ctx, repo, stateOwn, &own)
	if err != nil {
		return nil, err
	}
	if !ok || !hexName(own.Dir) {
		return d.newStream(ctx, repo, nil)
	}
	h, err := d.readHead(ctx, own.Dir)
	switch {
	case errors.Is(err, errRemoteNotFound):
		if own.Snap == nil {
			return &own, nil
		}
		return d.newStream(ctx, repo, append(own.Retired, own.Dir))
	case errors.Is(err, ErrTampered):
		return d.newStream(ctx, repo, append(own.Retired, own.Dir))
	case err != nil:
		return nil, err
	case own.Snap != nil && h.Seq == own.Seq && h.Hash == own.Hash && h.Snap.Gen == own.Snap.Gen:
		own.Pending = nil
		return &own, nil
	case own.Pending != nil && h.Seq == own.Pending.Seq && h.Hash == own.Pending.Hash && h.Snap.Gen == own.Pending.Snap.Gen:
		own.commit(own.Pending)
		return &own, saveJSON(ctx, repo, stateOwn, own)
	case own.Snap == nil, h.Seq > own.Seq, h.Seq == own.Seq && (h.Hash != own.Hash || h.Snap.Gen > own.Snap.Gen):
		// 旧目录仍由另一份资料库使用，不得声明作废，改为当作其他设备读取。
		id, err := renewDevice(ctx, repo, own.At, func(tx *storage.SyncTx) error { return tx.DeleteState(stateOwn) })
		if err != nil {
			return nil, err
		}
		d.device = id
		return d.newStream(ctx, repo, own.Retired)
	default:
		return d.newStream(ctx, repo, append(own.Retired, own.Dir))
	}
}

func (o *ownStream) commit(h *streamHead) {
	o.Seq, o.Hash, o.At, o.Pending = h.Seq, h.Hash, h.At, nil
	if o.Snap == nil || o.Snap.Gen != h.Snap.Gen {
		o.PrevSnap, o.Snap = o.Snap, h.Snap
	}
}

func (d *davSync) newStream(ctx context.Context, repo *storage.SyncRepository, retired []string) (*ownStream, error) {
	writer, err := d.randomName()
	if err != nil {
		return nil, err
	}
	if len(retired) > maxDevices {
		retired = retired[len(retired)-maxDevices:]
	}
	own := &ownStream{Dir: d.keys.name("writer", writer), Retired: retired}
	return own, saveJSON(ctx, repo, stateOwn, own)
}

/**
 * publish 上传 head 并提交本地状态。此前写入的批次与快照在 head 更新之前对其他设备不可见。
 */
func (d *davSync) publish(ctx context.Context, repo *storage.SyncRepository, own *ownStream, seq int64, hash string, snap *snapshotRef) error {
	h := &streamHead{
		Format: davFormat, Seq: seq, Hash: hash, Snap: snap, Seen: d.seen, Retired: own.Retired,
		Device: d.device, Name: d.name, At: d.clock.Now().UnixNano(),
	}
	own.Pending = h
	if err := saveJSON(ctx, repo, stateOwn, own); err != nil {
		return err
	}
	plain, err := json.Marshal(h)
	if err != nil {
		return err
	}
	sealed, err := vault.EncryptAEAD(d.keys.batch, plain, []byte(aadFor("head", own.Dir)))
	if err != nil {
		return err
	}
	if err := d.dav.put(ctx, d.file(own.Dir, "head"), sealed); err != nil {
		return err
	}
	own.commit(h)
	return saveJSON(ctx, repo, stateOwn, own)
}

/**
 * sentRecords 记录一批已写出的本机快照，head 提交后据此清除待上传标记。
 */
type sentRecords struct {
	clips  []domain.SyncClip
	boards []domain.SyncPinboard
	tombs  []storage.Tombstone
	/** omitted 为此刻无法写出、以后可能恢复的图片条目，见 writeSnapshot。 */
	omitted []string
}

func (s *sentRecords) clip(c domain.SyncClip) {
	// 清除标记只需要标识、版本与复制时间，不保留正文，避免首次全量上传时占用大量内存。
	s.clips = append(s.clips, domain.SyncClip{Meta: c.Meta, Item: domain.ClipItem{LastCopiedAt: c.Item.LastCopiedAt}})
}

func (s *sentRecords) markClean(ctx context.Context, repo *storage.SyncRepository) error {
	if err := repo.MarkPinboardsClean(ctx, s.boards); err != nil {
		return err
	}
	for clips := range slices.Chunk(s.clips, 500) {
		if err := repo.MarkClipsClean(ctx, clips); err != nil {
			return err
		}
	}
	return repo.MarkTombstonesClean(ctx, s.tombs)
}

/**
 * outbox 把记录攒成大小适中的分片。
 */
type outbox struct {
	body  body
	size  int
	sent  sentRecords
	metas []recordMeta
	/** check 在分片即将加密发送时复核条目，见 exporter.stillSendable。 */
	check func(recordMeta) (bool, error)
	flush func(body, *sentRecords) error
}

func (o *outbox) room(ctx context.Context, n int) error {
	count := len(o.body.Boards) + len(o.body.Clips) + len(o.body.Touches) + len(o.body.Tombs)
	if count > 0 && (o.size+n > batchTarget || count >= batchRecords) {
		return o.done(ctx)
	}
	return nil
}

func (o *outbox) done(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// 攒批与上传图片期间，条目也许已经进入私密分组或被删除。
	clips := o.body.Clips[:0:0]
	for i, raw := range o.body.Clips {
		ok, err := o.check(o.metas[i])
		if err != nil {
			return err
		}
		if ok {
			clips = append(clips, raw)
		}
	}
	o.body.Clips = clips
	if err := o.flush(o.body, &o.sent); err != nil {
		return err
	}
	o.body, o.size, o.sent, o.metas = body{}, 0, sentRecords{}, nil
	return nil
}

func (d *davSync) push(ctx context.Context, repo *storage.SyncRepository, own *ownStream) error {
	if err := d.dav.mkdir(ctx, d.root+"/"+own.Dir); err != nil {
		return err
	}
	x, err := newExporter(ctx, repo, d.includeImages)
	if err != nil {
		return err
	}
	if own.Snap == nil {
		if err := d.writeSnapshot(ctx, repo, x, own); err != nil {
			return err
		}
	}
	check := func(m recordMeta) (bool, error) { return x.stillSendable(ctx, m) }
	box := &outbox{check: check, flush: func(b body, sent *sentRecords) error {
		if !b.empty() {
			if err := d.writeBatch(ctx, repo, own, b); err != nil {
				return err
			}
		}
		return sent.markClean(ctx, repo)
	}}
	if err := d.collect(ctx, repo, x, box, true); err != nil {
		return err
	}
	if err := box.done(ctx); err != nil {
		return err
	}
	age := d.clock.Now().Sub(time.Unix(0, own.Snap.At))
	limit := d.compact
	if limit == 0 {
		limit = compactEvery
	}
	if own.Seq-own.Snap.Seq < limit && age < snapshotMaxAge {
		return nil
	}
	if err := d.writeSnapshot(ctx, repo, x, own); err != nil {
		return err
	}
	_, err = repo.PruneTombstones(ctx, d.clock.Now().Add(-tombstoneKeep))
	return err
}

func (d *davSync) writeBatch(ctx context.Context, repo *storage.SyncRepository, own *ownStream, b body) error {
	n := own.Seq + 1
	plain, err := marshal(batchFile{Prev: own.Hash, Body: b})
	if err != nil {
		return err
	}
	sealed, err := vault.EncryptAEAD(d.keys.batch, plain, []byte(aadFor("batch", own.Dir, n)))
	if err != nil {
		return err
	}
	if err := d.dav.put(ctx, d.file(own.Dir, "batch", n), sealed); err != nil {
		return err
	}
	return d.publish(ctx, repo, own, n, sumHex(sealed), own.Snap)
}

/**
 * collect 把本机记录依次放入 box。
 * @param dirtyOnly 为 false 时用于生成快照。
 */
func (d *davSync) collect(ctx context.Context, repo *storage.SyncRepository, x *exporter, box *outbox, dirtyOnly bool) error {
	boards, err := repo.ListPinboards(ctx, dirtyOnly)
	if err != nil {
		return err
	}
	for _, b := range boards {
		w, reason := x.board(b)
		if reason == skipSensitive {
			d.sum.SkippedSensitive++
		}
		if err := box.room(ctx, len(w.Rule)+256); err != nil {
			return err
		}
		if reason == sendOK {
			box.body.Boards = append(box.body.Boards, w)
			box.size += len(w.Rule) + 256
		}
		box.sent.boards = append(box.sent.boards, domain.SyncPinboard{Meta: b.Meta})
	}

	for after := int64(0); ; {
		clips, err := repo.ListClips(ctx, dirtyOnly, after, pageSize)
		if err != nil {
			return err
		}
		for _, c := range clips {
			after = c.Item.ID
			if err := d.collectClip(ctx, x, box, c, dirtyOnly); err != nil {
				return err
			}
		}
		if len(clips) < pageSize {
			break
		}
	}

	limit := 500
	if !dirtyOnly {
		limit = 1 << 30
	}
	for {
		tombs, err := repo.ListTombstones(ctx, dirtyOnly, limit)
		if err != nil {
			return err
		}
		for _, t := range tombs {
			if err := box.room(ctx, 256); err != nil {
				return err
			}
			box.body.Tombs = append(box.body.Tombs, x.tomb(t))
			box.size += 256
			box.sent.tombs = append(box.sent.tombs, t)
		}
		if !dirtyOnly || len(tombs) < limit {
			return nil
		}
		// 待上传列表在清除标记后才会缩短，先提交再取下一页。
		if err := box.done(ctx); err != nil {
			return err
		}
	}
}

func (d *davSync) collectClip(ctx context.Context, x *exporter, box *outbox, c domain.SyncClip, dirtyOnly bool) error {
	w, raw, reason := x.clip(c)
	switch reason {
	case sendOK:
	case skipSensitive:
		d.sum.SkippedSensitive++
		box.sent.clip(c)
		return nil
	case skipType:
		box.sent.clip(c)
		return nil
	case skipImages:
		// 保留待上传标记，重新开启图片同步后会自动补传。
		d.sum.SkippedImages++
		if sum, err := mediaSum(c.Item.MediaOriginalPath); err == nil {
			d.keepMedia(sum)
		}
		box.sent.omitted = append(box.sent.omitted, c.Meta.UUID)
		return nil
	case skipMissingFile:
		box.sent.omitted = append(box.sent.omitted, c.Meta.UUID)
		return nil
	case skipTooLarge:
		d.sum.SkippedTooLarge++
		return nil
	default:
		return nil
	}
	// 只刷新了复制时间的条目同样发送完整内容：其他设备可能已按自己的保留策略清掉它，只收到时间就无从恢复。
	if w.Media != "" {
		if ok, err := d.uploadMedia(ctx, x, w, c.Item.MediaOriginalPath); err != nil || !ok {
			box.sent.omitted = append(box.sent.omitted, c.Meta.UUID)
			return err
		}
	}
	if err := box.room(ctx, len(raw)); err != nil {
		return err
	}
	box.body.Clips = append(box.body.Clips, raw)
	box.metas = append(box.metas, w.recordMeta)
	box.size += len(raw)
	box.sent.clip(c)
	if dirtyOnly && c.Meta.Dirty != domain.SyncDirtyTouch {
		d.sum.Uploaded++
	}
	return nil
}

/**
 * uploadMedia 确保图片已经在服务器上。任一设备目录已有同名密文时不重复上传。
 * @returns 本机文件缺失或条目已不可发送时返回 false，条目保持待上传。
 */
func (d *davSync) uploadMedia(ctx context.Context, x *exporter, w wireClip, file string) (bool, error) {
	if err := d.indexMedia(ctx); err != nil {
		return false, err
	}
	name := d.mediaName(w.Media)
	d.keepMedia(w.Media)
	if have, ok := d.media[name]; ok {
		// 不支持 MOVE 的服务器上，中断会留下写了一半的同名文件，长度不符时重新上传。
		info, err := os.Stat(file)
		if err != nil || have.size < 0 || have.size == info.Size()+sealedOverhead {
			return true, nil
		}
	}
	data, err := readImageFile(file)
	if err != nil || sumHex(data) != w.Media {
		return false, nil
	}
	if checkImage(data) != nil {
		d.sum.SkippedTooLarge++
		return false, nil
	}
	if same, err := x.stillSendable(ctx, w.recordMeta); err != nil || !same {
		return false, err
	}
	sealed, err := vault.EncryptAEAD(d.keys.media, data, []byte("amberclipper:sync:media|"+name))
	if err != nil {
		return false, err
	}
	if err := d.dav.put(ctx, d.root+"/"+d.ownDir+"/"+name, sealed); err != nil {
		return false, err
	}
	d.media[name] = mediaFile{d.ownDir, int64(len(sealed))}
	return true, nil
}

func (d *davSync) keepMedia(sum string) {
	if d.keep != nil {
		d.keep[d.mediaName(sum)] = true
	}
}

/**
 * writeSnapshot 把本机全部可同步内容写成一份快照，新设备只需读取它与之后的批次。
 * 保留上一份快照之后的批次，让正在读取的设备有时间跟上，更早的文件随后清除。
 */
func (d *davSync) writeSnapshot(ctx context.Context, repo *storage.SyncRepository, x *exporter, own *ownStream) error {
	snap := &snapshotRef{Gen: 1, At: d.clock.Now().UnixNano(), Seq: own.Seq, Hash: own.Hash, Parts: []string{}}
	if own.Snap != nil {
		snap.Gen = own.Snap.Gen + 1
	}
	var all sentRecords
	d.keep = map[string]bool{}
	defer func() { d.keep = nil }()
	box := &outbox{check: func(m recordMeta) (bool, error) { return x.stillSendable(ctx, m) }}
	box.flush = func(b body, sent *sentRecords) error {
		if !b.empty() {
			i := int64(len(snap.Parts))
			plain, err := marshal(batchFile{Body: b})
			if err != nil {
				return err
			}
			sealed, err := vault.EncryptAEAD(d.keys.batch, plain, []byte(aadFor("snapshot", own.Dir, snap.Gen, i)))
			if err != nil {
				return err
			}
			if err := d.dav.put(ctx, d.file(own.Dir, "snapshot", snap.Gen, i), sealed); err != nil {
				return err
			}
			snap.Parts = append(snap.Parts, sumHex(sealed))
		}
		all.clips = append(all.clips, sent.clips...)
		all.boards = append(all.boards, sent.boards...)
		all.tombs = append(all.tombs, sent.tombs...)
		all.omitted = append(all.omitted, sent.omitted...)
		return nil
	}
	// 首份快照提交之前，其他设备看不到这个目录，随后必然从它开始读，因此可以清除待上传标记。
	// 之后的快照是已有批次的汇总，读到最新批次的设备不会再打开它，期间新增的内容必须留待下一批发送。
	first := own.Snap == nil
	if err := d.collect(ctx, repo, x, box, false); err != nil {
		return err
	}
	if err := box.done(ctx); err != nil {
		return err
	}
	// 关闭图片同步之前上传过的图片只存在于即将清除的旧批次里，标为待上传后，重新开启时会补进新的批次。
	if err := repo.MarkClipsPending(ctx, all.omitted); err != nil {
		return err
	}
	if err := d.publish(ctx, repo, own, own.Seq, own.Hash, snap); err != nil {
		return err
	}
	if first {
		d.sum.Uploaded += len(all.clips)
		if err := all.markClean(ctx, repo); err != nil {
			return err
		}
	}
	return d.sweep(ctx, own)
}

/**
 * sweep 清理本机目录中不再需要的文件：旧批次、旧快照、不再引用的图片与中断留下的临时文件。只处理自己的目录。
 */
func (d *davSync) sweep(ctx context.Context, own *ownStream) error {
	for _, dir := range own.Retired {
		if slices.Contains(d.dirs, dir) {
			if err := d.dav.delete(ctx, d.root+"/"+dir+"/"); err != nil {
				return err
			}
		}
	}
	keep := maps.Clone(d.keep)
	entries, err := d.dav.list(ctx, d.root+"/"+own.Dir)
	if err != nil {
		return err
	}
	base := func(kind string, n ...int64) string {
		f := d.file(own.Dir, kind, n...)
		return f[len(d.root)+len(own.Dir)+2:]
	}
	keep[base("head")] = true
	from := own.Snap.Seq
	for _, s := range []*snapshotRef{own.Snap, own.PrevSnap} {
		if s == nil {
			continue
		}
		from = min(from, s.Seq)
		for i := range s.Parts {
			keep[base("snapshot", s.Gen, int64(i))] = true
		}
	}
	for n := from + 1; n <= own.Seq; n++ {
		keep[base("batch", n)] = true
	}
	for _, e := range entries {
		if e.dir || keep[e.name] {
			continue
		}
		if err := d.dav.delete(ctx, d.root+"/"+own.Dir+"/"+e.name); err != nil {
			return err
		}
		delete(d.media, e.name)
	}
	return nil
}
