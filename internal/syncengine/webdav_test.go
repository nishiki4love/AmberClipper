package syncengine

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/vault"
)

/**
 * TestTwoDevicesShareHistory 覆盖基本往返：文本、图片、分组归属与复制时间都能到达另一台设备，且第二轮不再产生流量。
 */
func TestTwoDevicesShareHistory(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := newSpace(t)
	a, b := newDevice(t, "A"), newDevice(t, "B")
	board := &domain.Pinboard{Name: "工作", SmartRuleJSON: `{"version":1,"match":"all","conditions":[{"field":"content_type","operator":"in","values":["link"]}]}`}
	must(t, a.store.Clips().CreatePinboard(ctx, board))
	it := a.addText("hello from A")
	must(t, a.store.Clips().AssignPinboard(ctx, it.ID, &board.ID))
	must(t, a.store.Clips().SetPinned(ctx, it.ID, true))
	a.addImage(7, "shot")
	s.mustSync(a, b)

	if a.state() != b.state() {
		t.Fatalf("未收敛:\n%s", diff(a.state(), b.state()))
	}
	got := b.mustFind("hello from A")
	if !got.Item.IsPinned || got.PinboardUUID == "" || got.Item.SourceApp != "SourceAppName" {
		t.Errorf("元数据丢失: %+v", got)
	}
	shot := b.mustFind("shot")
	data, err := readImageFile(shot.Item.MediaOriginalPath)
	if err != nil || string(data) != string(testPNG(t, 7)) || !strings.HasPrefix(shot.Item.MediaOriginalPath, b.dir) || shot.Item.MediaThumbPath == "" {
		t.Errorf("图片内容或路径异常: %v %+v", err, shot.Item)
	}
	if res, err := b.store.Clips().Search(ctx, domain.SearchQuery{Keyword: "hello"}); err != nil || res.Total != 1 {
		t.Errorf("同步来的条目应可检索: %+v %v", res, err)
	}

	s.mustSync(a, b)
	seqA, seqB := a.own().Seq, b.own().Seq
	s.mustSync(a, b, a, b)
	if a.own().Seq != seqA || b.own().Seq != seqB {
		t.Errorf("没有改动时不应继续产生批次: %d→%d %d→%d", seqA, a.own().Seq, seqB, b.own().Seq)
	}

	// 只刷新复制时间：时间取较晚值，版本不变，不重传正文。
	later := time.Now().Add(time.Hour).UTC().Truncate(time.Millisecond)
	again := textItem("hello from A")
	again.LastCopiedAt = later
	if dup, err := a.store.Clips().UpsertByHash(ctx, again); err != nil || !dup {
		t.Fatalf("upsert: %v %v", dup, err)
	}
	s.mustSync(a, b)
	if c := b.mustFind("hello from A"); !c.Item.LastCopiedAt.Equal(later) || c.Meta.Version != got.Meta.Version {
		t.Errorf("复制时间未传播: %v %+v", c.Item.LastCopiedAt, c.Meta)
	}
}

/**
 * TestServerSeesNoPlaintext 抓取服务器收到与保存的全部字节，确认没有正文、标题、应用名、设备名、UUID 与内容摘要，
 * 连同它们的常见编码形式。
 */
func TestServerSeesNoPlaintext(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := newSpace(t)
	a, b := newDevice(t, "DEVICENAMEALPHA"), newDevice(t, "DEVICENAMEBETA")
	a.addText("PLAINTEXTBODY1122")
	rich := textItem("PLAINTEXTBODY3344")
	rich.ContentType, rich.RichHTML = domain.ContentTypeRichText, "<b>PLAINTEXTBODY3344</b>"
	must(t, a.store.Clips().Create(ctx, rich))
	a.addImage(9, "PLAINTEXTTITLE5566")
	must(t, a.store.Clips().CreatePinboard(ctx, &domain.Pinboard{Name: "PLAINTEXTBOARD7788"}))
	s.mustSync(a, b)
	edited := b.mustFind("PLAINTEXTBODY1122")
	b.editText(edited.Item.ID, "PLAINTEXTBODY9900")
	del := b.mustFind("PLAINTEXTTITLE5566")
	must(t, b.store.Clips().SoftDelete(ctx, []int64{del.Item.ID}, time.Now()))
	s.mustSync(b, a, b)
	a.mustFind("PLAINTEXTBODY9900")

	needles := []string{"PLAINTEXT", "SourceAppName", "com.example.source", "DEVICENAME", a.id, b.id, string(testPNG(t, 9))}
	for _, d := range []*device{a, b} {
		for _, c := range d.clips() {
			needles = append(needles, c.Meta.UUID, c.Item.ContentHash)
		}
		boards, err := d.store.Sync().ListPinboards(ctx, false)
		must(t, err)
		for _, p := range boards {
			needles = append(needles, p.Meta.UUID)
		}
	}
	needles = append(needles, sumHex(testPNG(t, 9)), hex.EncodeToString(s.keys.master), string(s.keys.master), s.server.pass)

	s.server.mu.Lock()
	defer s.server.mu.Unlock()
	haystacks := map[string]string{"请求流量": s.server.wire.String()}
	for name, data := range s.server.files {
		haystacks["文件 "+name] = name + "\n" + string(data)
	}
	if len(s.server.files) < 5 {
		t.Fatalf("前置条件不成立，服务器文件过少: %d", len(s.server.files))
	}
	for where, text := range haystacks {
		for _, n := range needles {
			for _, form := range []string{n, strings.ReplaceAll(n, "-", ""), base64.StdEncoding.EncodeToString([]byte(n))[:len(n)], hex.EncodeToString([]byte(n))} {
				if strings.Contains(text, form) {
					t.Errorf("%s 中出现明文 %.24q", where, n)
				}
			}
		}
	}
}

/**
 * TestPrivateContentNeverLeaves 验证敏感凭证、密文行、私密分组及其规则、文件路径、队列与设置都不出站，
 * 并且发送前的复查能拦住未被标记的凭证。解开全部密文后扫描，才能证明不是因为加密而看不到。
 */
func TestPrivateContentNeverLeaves(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := newSpace(t)
	a, b := newDevice(t, "A"), newDevice(t, "B")
	clips := a.store.Clips()

	secret := textItem("SECRETBODY1111")
	secret.ContentType, secret.IsSecret = domain.ContentTypeSecret, true
	must(t, clips.Create(ctx, secret))

	svc := vault.NewService(vault.ServiceOptions{VaultRepo: a.store.Vaults(), KDFParams: testKDF})
	defer svc.Close()
	private := &domain.Pinboard{Name: "PRIVATEBOARD2222", SmartRuleJSON: `{"version":1,"match":"all","conditions":[{"field":"text","operator":"contains","value":"PRIVATERULE3333"}]}`}
	must(t, clips.CreatePinboard(ctx, private))
	sealed := a.addText("SEALEDBODY4444")
	_, _, err := svc.CreateVault(ctx, private.ID, []byte("vault pass"), 0)
	must(t, err)
	must(t, svc.EncryptClipItem(ctx, private.ID, sealed))

	file := textItem("/Users/somebody/FILEPATH5555")
	file.ContentType = domain.ContentTypeFile
	must(t, clips.Create(ctx, file))

	// 以下凭证没有被标记为敏感，模拟规则完善之前的历史或用户手动编辑的结果。
	token := "sk-proj-" + strings.Repeat("aB3dE6gH", 4)
	a.addText("note " + token)
	split := textItem("split")
	split.ContentType = domain.ContentTypeRichText
	split.RichHTML = "<span>" + token[:14] + "</span><span>" + token[14:] + "</span>"
	must(t, clips.Create(ctx, split))
	ocr := a.addImage(3, "scan")
	must(t, clips.UpdateOCRText(ctx, ocr.ID, "key "+token))
	titled := a.addText("harmless")
	must(t, clips.UpdateTitle(ctx, titled.ID, token))
	must(t, clips.CreatePinboard(ctx, &domain.Pinboard{Name: token}))
	a.addText("PUBLICBODY6666")

	sum := s.mustSync(a, b)
	if got := b.texts(); len(got) != 1 || got[0] != "PUBLICBODY6666" {
		t.Errorf("B 只应收到公开条目: %q", got)
	}
	if sum.SkippedSensitive < 5 {
		t.Errorf("复查拦截的数量应计入结果: %+v", sum)
	}

	all := decryptEverything(t, s)
	if !strings.Contains(all, "PUBLICBODY6666") {
		t.Fatalf("前置条件不成立：应能解开已上传的内容")
	}
	for _, needle := range []string{"SECRETBODY1111", "PRIVATEBOARD2222", "PRIVATERULE3333", "SEALEDBODY4444", "FILEPATH5555", token, token[14:]} {
		if strings.Contains(all, needle) {
			t.Errorf("%q 出现在已上传的内容中", needle)
		}
	}

	// 已同步过的条目移入私密分组后，正文不再出现，其他设备上的副本进入回收站。
	pub := a.mustFind("PUBLICBODY6666")
	must(t, svc.EncryptClipItem(ctx, private.ID, &pub.Item))
	s.mustSync(a, b)
	if len(b.texts()) != 0 || b.trash() != 1 {
		t.Errorf("移入私密分组后其他设备应移入回收站: %q %d", b.texts(), b.trash())
	}
}

/**
 * decryptEverything 用组密钥尝试解开服务器上的全部文件并拼接明文。
 */
func decryptEverything(t *testing.T, s *space) string {
	t.Helper()
	var out strings.Builder
	files, _ := s.server.snapshot()
	d := &davSync{keys: s.keys, root: davSpace + "/" + s.keys.name("root")}
	opened := 0
	for full, data := range files {
		parts := strings.Split(strings.TrimPrefix(full, "/dav/"), "/")
		if len(parts) != 4 {
			continue
		}
		dir, name := parts[2], parts[3]
		aads := []string{aadFor("head", dir)}
		for n := int64(0); n < 200; n++ {
			aads = append(aads, aadFor("batch", dir, n), aadFor("snapshot", dir, 1, n), aadFor("snapshot", dir, 2, n))
		}
		ok := false
		for _, aad := range aads {
			if plain, err := openSealed(d.keys.batch, data, aad); err == nil {
				out.Write(plain)
				ok = true
				break
			}
		}
		if !ok {
			if plain, err := openSealed(d.keys.media, data, "amberclipper:sync:media|"+name); err == nil {
				out.Write(plain)
				ok = true
			}
		}
		if ok {
			opened++
		} else {
			t.Errorf("无法解开 %s", full)
		}
	}
	if opened == 0 {
		t.Fatal("没有解开任何文件")
	}
	return out.String()
}

/**
 * TestSealedDuringUpload 验证条目在收集之后、上传之前进入私密分组时不会被送出。
 */
func TestSealedDuringUpload(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := newSpace(t)
	a := newDevice(t, "A")
	s.mustSync(a)
	victim := a.addText("RACEBODY1234")
	a.addImage(5, "slow image")
	sealed := false
	s.server.setFault(func(r *http.Request) (int, bool) {
		// 第一次写图片时动手，此刻文本条目已经进入待发送批次。
		if r.Method == http.MethodPut && !sealed {
			sealed = true
			if err := a.store.Clips().SoftDelete(ctx, []int64{victim.ID}, time.Now()); err != nil {
				t.Errorf("delete: %v", err)
			}
		}
		return 0, false
	})
	s.mustSync(a)
	if !sealed {
		t.Fatal("前置条件不成立：没有触发上传")
	}
	if strings.Contains(decryptEverything(t, s), "RACEBODY1234") {
		t.Error("发送前已不可同步的条目仍被上传")
	}
}

/**
 * TestInboundIsUntrusted 构造由组内设备发出的恶意记录，逐项确认被拒绝且不影响同批的正常内容。
 */
func TestInboundIsUntrusted(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d := newDevice(t, "A")
	origin := "11111111-1111-4111-8111-111111111111"
	uuid := func(n int) string { return fmt.Sprintf("22222222-2222-4222-8222-%012d", n) }
	now := time.Now().UnixNano()
	base := func(n int) wireClip {
		return wireClip{
			recordMeta: recordMeta{UUID: uuid(n), Stamp: stamp{At: now, N: 1, Origin: origin}},
			Type:       domain.ContentTypeText, Title: "t", Text: fmt.Sprintf("body %d", n), Created: now, Copied: now,
		}
	}
	bad := map[string]func(w *wireClip){
		"密钥类型":   func(w *wireClip) { w.Type = domain.ContentTypeSecret },
		"文件类型":   func(w *wireClip) { w.Type = domain.ContentTypeFile; w.Text = "/etc/passwd" },
		"未知类型":   func(w *wireClip) { w.Type = "weird" },
		"路径作标识":  func(w *wireClip) { w.UUID = "../../etc/passwd" },
		"保留状态键":  func(w *wireClip) { w.UUID = "device_id" },
		"标题过长":   func(w *wireClip) { w.Title = strings.Repeat("x", maxTitleBytes+1) },
		"应用名过长":  func(w *wireClip) { w.SourceApp = strings.Repeat("x", maxNameBytes+1) },
		"版本为零":   func(w *wireClip) { w.Stamp.N = 0 },
		"时间越界":   func(w *wireClip) { w.Stamp.At = maxStampNano + 1 },
		"复制时间越界": func(w *wireClip) { w.Copied = maxStampNano + 1 },
		"空正文":    func(w *wireClip) { w.Text = "" },
		"文本带图片":  func(w *wireClip) { w.Media = strings.Repeat("a", 64) },
		"图片名为路径": func(w *wireClip) { w.Type, w.Media = domain.ContentTypeImage, "../../../x" },
		"负尺寸":    func(w *wireClip) { w.Width = -1 },
		"敏感内容":   func(w *wireClip) { w.Text = "AKIA" + strings.Repeat("A1", 8) },
		"因果信息伪造": func(w *wireClip) { w.History = clock{"x/../y": 5} },
	}
	var b body
	n := 0
	add := func(w wireClip) {
		raw, err := marshal(w)
		must(t, err)
		b.Clips = append(b.Clips, raw)
	}
	for _, mutate := range bad {
		n++
		w := base(n)
		mutate(&w)
		add(w)
	}
	b.Clips = append(b.Clips, []byte(`{"u":17}`))
	images := map[string][]byte{
		"notanimage": []byte("definitely not an image"),
		"bomb":       pngHeader(50_000, 50_000),
	}
	for _, data := range images {
		n++
		w := base(n)
		w.Type, w.Text, w.Media = domain.ContentTypeImage, "", sumHex(data)
		add(w)
	}
	n++
	swapped := base(n)
	swapped.Type, swapped.Text, swapped.Media = domain.ContentTypeImage, "", strings.Repeat("ab", 32)
	add(swapped)
	good := base(999)
	add(good)

	m := &merger{store: d.store, via: domain.SyncTransportWebDAV, includeImages: true, fetch: func(_ context.Context, sum string) ([]byte, error) {
		for _, data := range images {
			if sumHex(data) == sum {
				return data, nil
			}
		}
		return testPNG(t, 1), nil
	}}
	sum, err := m.apply(ctx, b, nil)
	must(t, err)
	if got := d.texts(); len(got) != 1 || got[0] != good.Text {
		t.Errorf("只应写入合法条目: %q", got)
	}
	if sum.Rejected+sum.SkippedSensitive != len(b.Clips)-1 {
		t.Errorf("拒绝计数 %+v，共 %d 条", sum, len(b.Clips))
	}
	if hits := filesContaining(t, d.dir, "AKIA"); len(hits) != 0 {
		t.Errorf("敏感内容不得落盘: %v", hits)
	}
	if hits := filesContaining(t, d.dir+"/media", ""); len(hits) != 0 {
		t.Errorf("被拒绝的图片不应留在磁盘: %v", hits)
	}

	// 未知引用的分组不会让条目进入本机私密分组。
	svc := vault.NewService(vault.ServiceOptions{VaultRepo: d.store.Vaults(), KDFParams: testKDF})
	defer svc.Close()
	private := &domain.Pinboard{Name: "私密"}
	must(t, d.store.Clips().CreatePinboard(ctx, private))
	boards, err := d.store.Sync().ListPinboards(ctx, false)
	must(t, err)
	privateUUID := boards[len(boards)-1].Meta.UUID
	_, _, err = svc.CreateVault(ctx, private.ID, []byte("vault pass"), 0)
	must(t, err)
	w := base(1000)
	w.Board = privateUUID
	raw, err := marshal(w)
	must(t, err)
	board := wireBoard{recordMeta: recordMeta{UUID: privateUUID, Stamp: stamp{At: now + int64(time.Hour), N: 99, Origin: origin}}, Name: "改名"}
	_, err = m.apply(ctx, body{Clips: []json.RawMessage{raw}, Boards: []wireBoard{board}}, nil)
	must(t, err)
	got := d.mustFind(w.Text)
	if got.Item.PinboardID != nil {
		t.Errorf("入站条目进入了私密分组")
	}
	if p, err := d.store.Clips().GetPinboard(ctx, private.ID); err != nil || p.Name != "私密" || !p.IsEncrypted {
		t.Errorf("远端不得改动私密分组: %+v %v", p, err)
	}
}

/** pngHeader 生成只有文件头的 PNG，声明的尺寸极大。 */
func pngHeader(w, h uint32) []byte {
	chunk := append([]byte("IHDR"), make([]byte, 13)...)
	binary.BigEndian.PutUint32(chunk[4:], w)
	binary.BigEndian.PutUint32(chunk[8:], h)
	chunk[12] = 8
	out := append([]byte("\x89PNG\r\n\x1a\n"), 0, 0, 0, 13)
	return binary.BigEndian.AppendUint32(append(out, chunk...), crc32.ChecksumIEEE(chunk))
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := parseWebDAVURL(raw)
	must(t, err)
	return u
}

/**
 * TestWrongPassphraseAndKeyFile 覆盖口令包裹：错误口令、弱口令、被改动的参数与公开标识。
 */
func TestWrongPassphraseAndKeyFile(t *testing.T) {
	t.Parallel()
	keys, err := generateGroupKeys(rand.Reader)
	must(t, err)
	if _, err := sealKeyFile(keys, []byte("short"), testKDF, rand.Reader); !errors.Is(err, ErrWeakPassphrase) {
		t.Errorf("弱口令应被拒绝: %v", err)
	}
	raw, err := sealKeyFile(keys, []byte(testPassphrase), testKDF, rand.Reader)
	must(t, err)
	f, err := parseKeyFile(raw)
	must(t, err)
	got, err := openKeyFile(f, []byte(testPassphrase))
	must(t, err)
	if string(got.master) != string(keys.master) {
		t.Error("应还原同一把组密钥")
	}
	if _, err := openKeyFile(f, []byte("wrong horse battery")); !errors.Is(err, ErrWrongPassphrase) {
		t.Errorf("错误口令: %v", err)
	}
	for name, mutate := range map[string]func(*keyFile){
		"标识":  func(f *keyFile) { f.KeyID = strings.Repeat("0", 32) },
		"盐":   func(f *keyFile) { f.Salt = make([]byte, vault.SaltSize) },
		"迭代数": func(f *keyFile) { f.Iterations = 2 },
		"密文":  func(f *keyFile) { f.Wrapped = append([]byte(nil), f.Wrapped...); f.Wrapped[20] ^= 1 },
	} {
		g := f
		mutate(&g)
		if _, err := openKeyFile(g, []byte(testPassphrase)); err == nil {
			t.Errorf("改动%s后仍能解开", name)
		}
	}
	for name, mutate := range map[string]func(*keyFile){
		"内存过大": func(f *keyFile) { f.MemoryKiB = 1 << 30 },
		"内存过小": func(f *keyFile) { f.MemoryKiB = 1 },
		"迭代过多": func(f *keyFile) { f.Iterations = 1000 },
		"其他算法": func(f *keyFile) { f.KDF = "md5" },
	} {
		g := f
		mutate(&g)
		if err := g.validate(); !errors.Is(err, ErrTampered) {
			t.Errorf("%s应被拒绝: %v", name, err)
		}
	}
}

/**
 * TestTamperRollbackAndGap 逐项模拟恶意服务器：篡改、回滚、缺批、交换文件、只对部分设备隐藏新数据。
 */
func TestTamperRollbackAndGap(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	type env struct {
		s          *space
		a, b       *device
		batch      func(n int64) string
		head, full string
	}
	setup := func(t *testing.T) env {
		s := newSpace(t)
		a, b := newDevice(t, "A"), newDevice(t, "B")
		s.mustSync(a, b)
		prefix := "/dav/" + davSpace + "/" + s.keys.name("root") + "/" + a.own().Dir + "/"
		return env{s: s, a: a, b: b, head: prefix + s.keys.name(a.own().Dir, "head"), full: prefix, batch: func(n int64) string {
			return prefix + s.keys.name(a.own().Dir, "batch", fmt.Sprint(n))
		}}
	}
	write := func(e env, texts ...string) {
		for _, text := range texts {
			e.a.addText(text)
			e.s.mustSync(e.a)
		}
	}
	mutate := func(e env, fn func(files map[string][]byte)) {
		files, dirs := e.s.server.snapshot()
		fn(files)
		e.s.server.restore(files, dirs)
	}

	t.Run("篡改批次", func(t *testing.T) {
		t.Parallel()
		e := setup(t)
		write(e, "one", "two")
		mutate(e, func(f map[string][]byte) {
			data := append([]byte(nil), f[e.batch(2)]...)
			data[len(data)/2] ^= 1
			f[e.batch(2)] = data
		})
		_, err := e.s.sync(e.b)
		wantErr(t, err, ErrTampered)
		if e.b.find("one") == nil || e.b.find("two") != nil {
			t.Errorf("完好的批次应保留，被篡改的不应写入: %q", e.b.texts())
		}
	})
	t.Run("篡改 head", func(t *testing.T) {
		t.Parallel()
		e := setup(t)
		write(e, "one")
		mutate(e, func(f map[string][]byte) { f[e.head] = append([]byte(nil), f[e.head][:len(f[e.head])-1]...) })
		_, err := e.s.sync(e.b)
		wantErr(t, err, ErrTampered)
	})
	t.Run("交换批次", func(t *testing.T) {
		t.Parallel()
		e := setup(t)
		write(e, "one", "two")
		mutate(e, func(f map[string][]byte) { f[e.batch(1)], f[e.batch(2)] = f[e.batch(2)], f[e.batch(1)] })
		_, err := e.s.sync(e.b)
		wantErr(t, err, ErrTampered)
		if len(e.b.texts()) != 0 {
			t.Errorf("换位的批次不应写入: %q", e.b.texts())
		}
	})
	t.Run("分叉", func(t *testing.T) {
		t.Parallel()
		e := setup(t)
		write(e, "one")
		files, dirs := e.s.server.snapshot()
		saved := e.a.own()
		write(e, "two")
		e.s.mustSync(e.b)
		// 服务器保留了另一条由本机密钥签出的历史：序号更大、单批都能解开，但不承接已经读过的批次。
		e.s.server.restore(files, dirs)
		must(t, saveJSON(ctx, e.a.store.Sync(), stateOwn, saved))
		write(e, "fork two", "fork three")
		_, err := e.s.sync(e.b)
		wantErr(t, err, ErrTampered)
		if e.b.find("fork three") != nil {
			t.Error("分叉之后的批次不应写入")
		}
	})
	t.Run("缺批", func(t *testing.T) {
		t.Parallel()
		e := setup(t)
		write(e, "one", "two", "three")
		mutate(e, func(f map[string][]byte) { delete(f, e.batch(2)) })
		_, err := e.s.sync(e.b)
		wantErr(t, err, ErrMissingBatch)
	})
	t.Run("回滚", func(t *testing.T) {
		t.Parallel()
		e := setup(t)
		write(e, "one")
		old, _ := e.s.server.snapshot()
		write(e, "two")
		e.s.mustSync(e.b)
		mutate(e, func(f map[string][]byte) {
			for name, data := range old {
				if strings.HasPrefix(name, e.full) {
					f[name] = data
				}
			}
		})
		_, err := e.s.sync(e.b)
		wantErr(t, err, ErrRollback)
		// 写入方发现自己的目录被回滚后换用新目录，随后全部设备恢复正常。
		e.s.mustSync(e.a, e.b)
		write(e, "three")
		e.s.mustSync(e.b)
		if e.a.state() != e.b.state() || e.b.find("three") == nil {
			t.Errorf("回滚后未恢复:\n%s", diff(e.a.state(), e.b.state()))
		}
	})
	t.Run("目录消失", func(t *testing.T) {
		t.Parallel()
		e := setup(t)
		write(e, "one")
		e.s.mustSync(e.b)
		files, dirs := e.s.server.snapshot()
		for name := range files {
			if strings.HasPrefix(name, e.full) {
				delete(files, name)
			}
		}
		delete(dirs, strings.TrimSuffix(e.full, "/"))
		e.s.server.restore(files, dirs)
		_, err := e.s.sync(e.b)
		wantErr(t, err, ErrRollback)
	})
	t.Run("对新设备隐藏", func(t *testing.T) {
		t.Parallel()
		e := setup(t)
		write(e, "one")
		old, _ := e.s.server.snapshot()
		write(e, "two")
		e.b.addText("from b")
		e.s.mustSync(e.b)
		mutate(e, func(f map[string][]byte) { f[e.head] = old[e.head] })
		c := newDevice(t, "C")
		_, err := e.s.sync(c)
		wantErr(t, err, ErrRollback)
	})
	t.Run("换用其他设备的文件", func(t *testing.T) {
		t.Parallel()
		e := setup(t)
		e.b.addText("from b")
		e.s.mustSync(e.b)
		write(e, "one")
		bPrefix := strings.TrimSuffix(e.full, e.a.own().Dir+"/") + e.b.own().Dir + "/"
		mutate(e, func(f map[string][]byte) { f[e.head] = f[bPrefix+e.s.keys.name(e.b.own().Dir, "head")] })
		_, err := e.s.sync(newDevice(t, "C"))
		wantErr(t, err, ErrTampered)
	})
	_ = ctx
}

/**
 * TestCrashRecovery 在每一个写请求处中断，重启后继续同步，最终内容完整且读取方从不报错。
 */
func TestCrashRecovery(t *testing.T) {
	t.Parallel()
	for _, noMove := range []bool{false, true} {
		for stopAt := 1; stopAt <= 12; stopAt++ {
			t.Run(fmt.Sprintf("noMove=%t/%d", noMove, stopAt), func(t *testing.T) {
				t.Parallel()
				s := newSpace(t)
				s.server.noMove = noMove
				a, b := newDevice(t, "A"), newDevice(t, "B")
				a.addText("before")
				s.mustSync(a, b)
				a.addText("text one")
				a.addImage(uint8(stopAt), "image one")
				must(t, a.store.Clips().SoftDelete(context.Background(), []int64{a.mustFind("before").Item.ID}, time.Now()))

				ctx, cancel := context.WithCancel(context.Background())
				writes, cut := 0, false
				s.server.setFault(func(r *http.Request) (int, bool) {
					if r.Method == http.MethodPut || r.Method == "MOVE" || r.Method == "MKCOL" {
						writes++
					}
					if writes >= stopAt {
						cut = true
						cancel()
						return http.StatusServiceUnavailable, true
					}
					return 0, false
				})
				_, err := s.syncCtx(ctx, a)
				if cut && err == nil {
					t.Fatal("中断的一轮不应报告成功")
				}
				s.server.setFault(nil)
				if noMove && cut {
					// 直接写入会留下半个文件，读取方报告完整性错误属于预期，写入方重试后恢复。
					_, _ = s.sync(b)
				} else {
					s.mustSync(b)
				}
				a.reopen()
				s.mustSync(a, b)
				if a.state() != b.state() || b.find("text one") == nil || b.find("image one") == nil || b.find("before") != nil {
					t.Errorf("恢复后不一致:\n%s", diff(a.state(), b.state()))
				}
			})
		}
	}
}

/**
 * TestCrashAfterHeadPublished 验证 head 已经更新而本地进度没有落库时，重启后认出那是自己写的，继续使用原目录。
 */
func TestCrashAfterHeadPublished(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := newSpace(t)
	a, b := newDevice(t, "A"), newDevice(t, "B")
	s.mustSync(a, b)
	a.addText("published")
	before := a.own()
	head := s.keys.name(before.Dir, "head")
	var during string
	s.server.setFault(func(r *http.Request) (int, bool) {
		if r.Method == "MOVE" && strings.HasSuffix(r.Header.Get("Destination"), head) {
			raw, err := a.store.Sync().State(ctx, stateOwn)
			if err != nil {
				t.Errorf("state: %v", err)
			}
			during = raw
		}
		return 0, false
	})
	s.mustSync(a)
	s.server.setFault(nil)
	if during == "" {
		t.Fatal("前置条件不成立：没有更新 head")
	}
	must(t, a.store.Sync().SetState(ctx, stateOwn, during))
	a.reopen()
	a.addText("next")
	s.mustSync(a, b)
	if got := a.own(); got.Dir != before.Dir || got.Seq != before.Seq+2 {
		t.Errorf("应沿用原目录并接着写: %+v", got)
	}
	if a.state() != b.state() || b.find("next") == nil || b.find("published") == nil {
		t.Errorf("未收敛:\n%s", diff(a.state(), b.state()))
	}
}

/**
 * TestCompaction 验证压缩后旧批次被清除、新设备只读快照即可得到完整内容，落后的设备能跨过压缩继续。
 */
func TestCompaction(t *testing.T) {
	t.Parallel()
	s := newSpace(t)
	a, b := newDevice(t, "A"), newDevice(t, "B")
	const every = 4
	a.compact = every
	a.addImage(1, "kept image")
	gone := a.addImage(2, "deleted image")
	s.mustSync(a, b)
	must(t, a.store.Clips().SoftDelete(context.Background(), []int64{gone.ID}, time.Now()))
	for i := range 20 {
		a.addText(fmt.Sprintf("entry %02d", i))
		s.mustSync(a)
	}
	own := a.own()
	if own.Snap.Gen < 3 {
		t.Fatalf("应已压缩多次: %+v", own.Snap)
	}
	files, _ := s.server.snapshot()
	mine := 0
	for name := range files {
		if strings.Contains(name, own.Dir) {
			mine++
		}
	}
	// head、两份快照、上一份快照之后的批次与一张图片。
	if mine > 2+2*2+2*every {
		t.Errorf("压缩后仍有 %d 个文件", mine)
	}
	c := newDevice(t, "C")
	s.mustSync(c, b)
	if a.state() != b.state() || a.state() != c.state() || len(c.texts()) != 21 {
		t.Errorf("压缩后未收敛:\n%s\n---\n%s\n---\n%s", a.state(), b.state(), c.state())
	}
}

/**
 * TestImageToggle 验证关闭图片同步时双向都不传图片，重新开启后能补齐。
 */
func TestImageToggle(t *testing.T) {
	t.Parallel()
	s := newSpace(t)
	a, b := newDevice(t, "A"), newDevice(t, "B")
	a.images = false
	a.addImage(1, "a image")
	b.addImage(2, "b image")
	a.addText("a text")
	s.mustSync(a, b, a)
	if b.find("a image") != nil || a.find("b image") != nil || b.find("a text") == nil {
		t.Errorf("关闭图片时的结果异常: %s\n---\n%s", a.state(), b.state())
	}
	a.images = true
	s.mustSync(a, b, a)
	if a.state() != b.state() || b.find("a image") == nil || a.find("b image") == nil {
		t.Errorf("重新开启后未补齐:\n%s", diff(a.state(), b.state()))
	}
}

/**
 * TestRestoredDatabaseForksStream 验证资料库回到旧状态后换用新目录，不破坏其他设备已经读过的哈希链。
 */
func TestRestoredDatabaseForksStream(t *testing.T) {
	t.Parallel()
	s := newSpace(t)
	a, b := newDevice(t, "A"), newDevice(t, "B")
	a.addText("one")
	s.mustSync(a, b)
	saved := a.own()
	a.addText("two")
	s.mustSync(a, b)
	// 本地状态回到第一次同步之后，相当于从备份恢复了资料库。
	must(t, saveJSON(context.Background(), a.store.Sync(), stateOwn, saved))
	a.addText("three")
	s.mustSync(a, b, a, b)
	if a.own().Dir == saved.Dir {
		t.Error("应换用新的写入目录")
	}
	if a.state() != b.state() || b.find("three") == nil {
		t.Errorf("未收敛:\n%s", diff(a.state(), b.state()))
	}
}

/**
 * TestWebDAVClientSafety 覆盖地址校验、重定向、响应上限、退避与账号错误。
 */
func TestWebDAVClientSafety(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for raw, ok := range map[string]bool{
		"https://dav.example.com/x": true, "http://127.0.0.1:8080/": true, "http://[::1]/": true, "http://localhost/dav": true,
		"http://dav.example.com/": false, "http://192.168.1.5/": false, "http://127.0.0.1.example.com/": false, "ftp://127.0.0.1/": false, "": false,
		"https://user:pass@dav.example.com/": false,
	} {
		if _, err := parseWebDAVURL(raw); (err == nil) != ok {
			t.Errorf("parseWebDAVURL(%q) = %v", raw, err)
		}
	}

	stolen := make(chan string, 8)
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { stolen <- r.Header.Get("Authorization") }))
	defer other.Close()
	var hits int
	mode := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		switch mode {
		case "cross":
			http.Redirect(w, r, other.URL+"/x", http.StatusTemporaryRedirect)
		case "same":
			if r.URL.Path == "/a" {
				http.Redirect(w, r, "/b", http.StatusTemporaryRedirect)
				return
			}
			_, _ = w.Write([]byte("followed"))
		case "rewrite":
			http.Redirect(w, r, "/b", http.StatusMovedPermanently)
		case "flaky":
			if hits < 3 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write([]byte("ok"))
		case "down":
			w.WriteHeader(http.StatusBadGateway)
		case "big":
			_, _ = w.Write(make([]byte, 100))
		case "auth":
			w.WriteHeader(http.StatusUnauthorized)
		case "xml":
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = w.Write([]byte(`<D:multistatus xmlns:D="DAV:"><D:response><D:href>/a/../../etc</D:href></D:response>` +
				`<D:response><D:href>/a/` + strings.Repeat("ab", 20) + `</D:href></D:response><D:response><D:href>%zz</D:href></D:response></D:multistatus>`))
		}
	}))
	defer srv.Close()
	base, err := parseWebDAVURL(srv.URL)
	must(t, err)
	c := newDAVClient(base, "u", []byte("p"), http.DefaultTransport, instantClock{}, nil)
	get := func(m string) ([]byte, error) {
		mode, hits = m, 0
		return c.get(ctx, "a", 50)
	}
	if _, err := get("cross"); !errors.Is(err, errRedirect) || len(stolen) != 0 {
		t.Errorf("跨主机重定向应被拒绝且不带出凭证: %v", err)
	}
	if data, err := get("same"); err != nil || string(data) != "followed" {
		t.Errorf("同源重定向应可用: %q %v", data, err)
	}
	mode = "rewrite"
	if _, err := c.list(ctx, "a"); !errors.Is(err, errRedirect) {
		t.Errorf("会改变方法的重定向应被拒绝: %v", err)
	}
	if data, err := get("flaky"); err != nil || string(data) != "ok" || hits != 3 {
		t.Errorf("暂时错误应重试: %q %v %d", data, err, hits)
	}
	if _, err := get("down"); err == nil || hits != maxAttempts {
		t.Errorf("重试次数应有上限: %v %d", err, hits)
	}
	if _, err := get("big"); !errors.Is(err, ErrTooLarge) {
		t.Errorf("超限响应: %v", err)
	}
	if _, err := get("auth"); !errors.Is(err, ErrUnauthorized) || hits != 1 {
		t.Errorf("账号错误不应重试: %v %d", err, hits)
	}
	mode = "xml"
	list, err := c.list(ctx, "a")
	if err != nil || len(list) != 1 || list[0].name != strings.Repeat("ab", 20) {
		t.Errorf("列表应只保留合法名称: %+v %v", list, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := c.get(canceled, "a", 50); !errors.Is(err, context.Canceled) {
		t.Errorf("取消: %v", err)
	}
	// 错误文本会进入状态与日志，不得带上地址。
	dead := newDAVClient(mustURL(t, "http://127.0.0.1:1/SECRETPATH"), "u", []byte("p"), http.DefaultTransport, instantClock{}, nil)
	if _, err := dead.get(ctx, "a", 50); err == nil || strings.Contains(err.Error(), "SECRETPATH") {
		t.Errorf("错误文本异常: %v", err)
	}
}

/**
 * TestConcurrentInitialization 验证多台设备同时首次连接时只产生一把组密钥，用户填写的目录不存在时自动创建。
 */
func TestConcurrentInitialization(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, noMove := range []bool{false, true} {
		s := newSpace(t)
		s.server.noMove = noMove
		s.server.restore(map[string][]byte{}, map[string]bool{"/": true})
		const n = 6
		ids := make(chan string, n)
		for range n {
			d := newDevice(t, "D")
			c := s.client(t)
			go func() {
				keys, err := openSpace(ctx, c, d.store.Sync(), []byte(testPassphrase), testKDF, rand.Reader, false)
				if err != nil {
					ids <- err.Error()
					return
				}
				ids <- keys.id
			}()
		}
		first := <-ids
		for range n - 1 {
			if id := <-ids; id != first || !hexName(id) {
				t.Errorf("组密钥不一致: %q %q", first, id)
			}
		}
		if files, _ := s.server.snapshot(); len(files) != 1 {
			t.Errorf("初始化后只应有密钥文件: %d", len(files))
		}
	}
}
