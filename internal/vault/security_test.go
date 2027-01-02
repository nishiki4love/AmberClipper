package vault

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/storage"
)

type vaultFixture struct {
	t     *testing.T
	store *storage.Store
	svc   *VaultService
	board *domain.Pinboard
}

var fixturePass = []byte("FixturePass#1")

func newVaultFixture(t *testing.T) *vaultFixture {
	t.Helper()
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	f := &vaultFixture{t: t, store: store}
	f.svc = NewService(ServiceOptions{VaultRepo: store.Vaults(), KDFParams: fastTestKDFParams()})
	f.board = f.newVault("私密")
	return f
}

func (f *vaultFixture) newVault(name string) *domain.Pinboard {
	f.t.Helper()
	board := &domain.Pinboard{Name: name, ColorToken: "amber"}
	if err := f.store.Clips().CreatePinboard(context.Background(), board); err != nil {
		f.t.Fatalf("create pinboard: %v", err)
	}
	if _, _, err := f.svc.CreateVault(context.Background(), board.ID, fixturePass, 300); err != nil {
		f.t.Fatalf("create vault: %v", err)
	}
	return board
}

func (f *vaultFixture) createText(text string) *domain.ClipItem {
	f.t.Helper()
	item := &domain.ClipItem{
		ContentType: domain.ContentTypeText,
		Title:       "标题 " + text,
		ContentText: text,
		ContentHash: domain.ComputeContentHash(domain.ContentTypeText, text, "", nil, nil),
	}
	if err := f.store.Clips().Create(context.Background(), item); err != nil {
		f.t.Fatalf("create clip: %v", err)
	}
	return item
}

/**
 * createImage 经媒体目录落盘一张真实 PNG 并写入历史，相同 shade 会命中同一份去重文件。
 */
func (f *vaultFixture) createImage(shade uint8) (*domain.ClipItem, storage.SavedMedia) {
	f.t.Helper()
	img := image.NewGray(image.Rect(0, 0, 8, 8))
	img.SetGray(1, 1, color.Gray{Y: shade})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		f.t.Fatalf("encode png: %v", err)
	}
	saved, err := f.store.Media().SaveImage(buf.Bytes())
	if err != nil {
		f.t.Fatalf("save image: %v", err)
	}
	item := &domain.ClipItem{
		ContentType:       domain.ContentTypeImage,
		Title:             "截图",
		OCRText:           "识别文字",
		ContentHash:       domain.ComputeContentHash(domain.ContentTypeImage, "", "", buf.Bytes(), nil),
		MediaOriginalPath: saved.OriginalPath,
		MediaThumbPath:    saved.ThumbPath,
	}
	if err := f.store.Clips().Create(context.Background(), item); err != nil {
		f.t.Fatalf("create image clip: %v", err)
	}
	return item, saved
}

func (f *vaultFixture) mediaFiles() []string {
	f.t.Helper()
	var out []string
	err := filepath.WalkDir(filepath.Join(f.store.BaseDir(), "media"), func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out = append(out, path)
		}
		return err
	})
	if err != nil {
		f.t.Fatalf("walk media: %v", err)
	}
	return out
}

func mustExist(t *testing.T, want bool, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Stat(p); (err == nil) != want {
			t.Errorf("文件 %s 存在性应为 %v，stat err=%v", p, want, err)
		}
	}
}

/**
 * TestMovedHistoryLeavesNoPlaintextOnDisk 覆盖「先入库、后移入私密分组」的真实路径。
 * 语料在移入前经历大量增长型更新与删除，迫使 B 树反复分裂，单靠 secure_delete 会在页内空隙留下副本。
 * 标题、正文、HTML、OCR、队列快照以及 FTS 小写词元在运行中和关闭后都不得出现在任何数据库文件里。
 */
func TestMovedHistoryLeavesNoPlaintextOnDisk(t *testing.T) {
	// 种子经过挑选：去掉 VACUUM 时，每一个都会在 B 树分裂后的页内空隙留下至少三处机密副本。
	// 多个小语料比单个大语料检出的残留更多，又能并行；改动规模或种子后必须重新确认这一点。
	for _, seed := range []int64{10, 11, 12, 16} {
		t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) {
			t.Parallel()
			assertMovedHistoryIsGone(t, seed)
		})
	}
}

func assertMovedHistoryIsGone(t *testing.T, seed int64) {
	t.Helper()
	ctx := context.Background()
	f := newVaultFixture(t)
	repo := f.store.Clips()
	rng := rand.New(rand.NewSource(seed))

	const total = 202
	isSecret := func(i int) bool { return i%7 == 3 }
	// FTS5 段按前缀压缩词元，相邻词元只保存不同的后缀。这里用摘要生成离散词元并扫描尾部 8 字节，
	// 确保段内残留也能被找到；中文按整串扫描原文列，二元词元另由词表查询核对。
	token := func(kind string, i int) string {
		sum := sha256.Sum256(fmt.Appendf(nil, "%s-%d", kind, i))
		return "Q" + strings.ToUpper(hex.EncodeToString(sum[:8]))
	}
	tail := func(kind string, i int) string { return strings.ToLower(token(kind, i))[9:] }
	han := func(i int) string {
		return string([]rune{rune(0x5000 + i*4), rune(0x5001 + i*4), rune(0x5002 + i*4), rune(0x5003 + i*4)})
	}
	items := make([]*domain.ClipItem, 0, total)
	needles := make([]string, 0)
	for i := range total {
		item := &domain.ClipItem{
			ContentType: domain.ContentTypeText,
			Title:       token("title", i) + " 机密" + han(i),
			ContentText: token("body", i),
			RichHTML:    "<b>" + token("html", i) + "</b>",
			OCRText:     token("ocr", i),
			ContentHash: fmt.Sprintf("h-%d", i),
		}
		if err := repo.Create(ctx, item); err != nil {
			t.Fatalf("create %d: %v", i, err)
		}
		items = append(items, item)
		if isSecret(i) {
			needles = append(needles, tail("title", i), tail("body", i), tail("html", i), tail("ocr", i), han(i))
		}
		if i > 5 && rng.Intn(2) == 0 {
			// 机密行同样会增长：只有被搬移过的单元格才会在旧页空隙留下副本。
			k := rng.Intn(i)
			grown := token("ocr", k) + strings.Repeat(fmt.Sprintf(" ocr%d", k), 1+rng.Intn(120))
			if err := repo.UpdateOCRText(ctx, items[k].ID, grown); err == nil {
				items[k].OCRText = grown
			} else if !errors.Is(err, domain.ErrNotFound) {
				t.Fatalf("grow %d: %v", k, err)
			}
		}
		if i > 20 && rng.Intn(10) == 0 {
			if k := rng.Intn(i); !isSecret(k) {
				if _, err := repo.HardDelete(ctx, []int64{items[k].ID}); err != nil {
					t.Fatalf("delete %d: %v", k, err)
				}
			}
		}
	}

	var secrets []*domain.ClipItem
	var queued []domain.PasteQueueItem
	for i, item := range items {
		if !isSecret(i) {
			continue
		}
		secrets = append(secrets, item)
		id := item.ID
		queued = append(queued, domain.PasteQueueItem{ClipItemID: &id, Title: item.Title, ContentText: item.ContentText, RichHTML: item.RichHTML})
	}
	bystander := domain.PasteQueueItem{ContentText: "unrelated queue row"}
	if err := f.store.Queue().Enqueue(ctx, append(queued, bystander)); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if err := f.store.Queue().MarkDequeued(ctx, 1, time.Now()); err != nil {
		t.Fatalf("mark dequeued: %v", err)
	}

	wantOCR := items[3].OCRText
	n, err := f.svc.EncryptClipItems(ctx, f.board.ID, secrets)
	if err != nil || n != len(secrets) {
		t.Fatalf("EncryptClipItems: n=%d err=%v", n, err)
	}
	pending, err := f.store.Queue().ListPending(ctx)
	if err != nil || len(pending) != 1 || pending[0].ContentText != bystander.ContentText {
		t.Fatalf("应只清除引用密文条目的队列行: %+v err=%v", pending, err)
	}

	scan := func(stage string) {
		t.Helper()
		for _, suffix := range []string{"", "-wal", "-shm"} {
			raw, err := os.ReadFile(f.store.DBPath() + suffix)
			if err != nil {
				if suffix == "" {
					t.Fatalf("read db: %v", err)
				}
				continue
			}
			raw = bytes.ToLower(raw)
			for _, needle := range needles {
				if at := bytes.Index(raw, []byte(needle)); at >= 0 {
					t.Errorf("%s: %q 残留在 db%s 第 %d 页", stage, needle, suffix, at/4096+1)
				}
			}
		}
	}
	scan("运行中")

	if _, err := f.store.DB().Exec(`CREATE VIRTUAL TABLE temp.vocab USING fts5vocab(main, clip_items_fts, 'row')`); err != nil {
		t.Fatalf("create vocab: %v", err)
	}
	termCount := func(term string) (n int) {
		t.Helper()
		if err := f.store.DB().QueryRow(`SELECT COUNT(*) FROM temp.vocab WHERE term = ?`, term).Scan(&n); err != nil {
			t.Fatalf("query vocab: %v", err)
		}
		return n
	}
	if termCount(strings.ToLower(token("body", total-1))) != 1 {
		t.Fatalf("词表查询失效：普通条目的词元未被找到")
	}
	for i := range total {
		if !isSecret(i) {
			continue
		}
		for _, term := range []string{strings.ToLower(token("body", i)), strings.ToLower(token("ocr", i)), string([]rune(han(i))[:2])} {
			if termCount(term) != 0 {
				t.Errorf("FTS 词表仍含机密词元 %q", term)
			}
		}
	}

	// 明文语料仍可被同一扫描方法找到，证明扫描本身有效。
	raw, _ := os.ReadFile(f.store.DBPath())
	if !bytes.Contains(bytes.ToLower(raw), []byte(tail("title", total-1))) {
		t.Fatalf("扫描方法失效：普通条目的明文未被找到")
	}
	found, err := f.svc.SearchUnlocked(ctx, f.board.ID, token("body", 3))
	if err != nil || len(found) != 1 || !strings.HasSuffix(found[0].Title, han(3)) ||
		!strings.Contains(found[0].RichHTML, token("html", 3)) || found[0].OCRText != wantOCR {
		t.Fatalf("移入后内容应可解密: %+v err=%v", found, err)
	}
	if err := f.store.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	scan("关闭后")
}

/**
 * TestContentHashIsKeyed 验证密文行不保留可离线验证的明文摘要，且同一内容在不同分组得到不同标识。
 */
func TestContentHashIsKeyed(t *testing.T) {
	ctx := context.Background()
	f := newVaultFixture(t)
	other := f.newVault("另一组")
	a, b := f.createText("pin 1234"), f.createText("pin 1234")
	plainHash := a.ContentHash
	if err := f.svc.EncryptClipItem(ctx, f.board.ID, a); err != nil {
		t.Fatalf("encrypt a: %v", err)
	}
	if err := f.svc.EncryptClipItem(ctx, other.ID, b); err != nil {
		t.Fatalf("encrypt b: %v", err)
	}
	rowA, _ := f.store.Clips().GetByID(ctx, a.ID)
	rowB, _ := f.store.Clips().GetByID(ctx, b.ID)
	if !strings.HasPrefix(rowA.ContentHash, "enc:") || strings.Contains(rowA.ContentHash, plainHash) || rowA.ContentHash == rowB.ContentHash {
		t.Fatalf("哈希未按密钥隔离: %q / %q", rowA.ContentHash, rowB.ContentHash)
	}
	raw, err := os.ReadFile(f.store.DBPath())
	if err != nil || bytes.Contains(raw, []byte(plainHash)) {
		t.Fatalf("数据库文件仍含明文 SHA-256, err=%v", err)
	}
	again := &domain.ClipItem{ContentType: domain.ContentTypeText, ContentText: "pin 1234", ContentHash: plainHash}
	if deduped, err := f.store.Clips().UpsertByHash(ctx, again); err != nil || deduped {
		t.Fatalf("再次复制应生成新历史: deduped=%v err=%v", deduped, err)
	}
}

/**
 * TestSharedMediaEncryption 验证同一图片被多条记录引用时，
 * 加密其中一条不破坏其他卡片，进入两个分组的密文互不覆盖，全部移走后明文才被删除，永久删除会清理 .enc。
 */
func TestSharedMediaEncryption(t *testing.T) {
	ctx := context.Background()
	f := newVaultFixture(t)
	other := f.newVault("另一组")
	a, saved := f.createImage(10)
	b, _ := f.createImage(10)
	c, _ := f.createImage(10)
	original, err := os.ReadFile(saved.OriginalPath)
	if err != nil {
		t.Fatalf("read original: %v", err)
	}

	if err := f.svc.EncryptClipItem(ctx, f.board.ID, a); err != nil {
		t.Fatalf("encrypt a: %v", err)
	}
	mustExist(t, true, saved.OriginalPath, saved.ThumbPath)
	if err := f.svc.EncryptClipItem(ctx, other.ID, b); err != nil {
		t.Fatalf("encrypt b: %v", err)
	}
	mustExist(t, true, saved.OriginalPath, saved.ThumbPath)
	if err := f.svc.EncryptClipItem(ctx, other.ID, c); err != nil {
		t.Fatalf("encrypt c: %v", err)
	}
	mustExist(t, false, saved.OriginalPath, saved.ThumbPath)

	stem := strings.TrimSuffix(filepath.Base(saved.OriginalPath), ".png")
	for _, p := range f.mediaFiles() {
		if strings.Contains(p, stem) || filepath.Ext(p) != ".enc" {
			t.Errorf("媒体目录文件名泄漏或残留明文: %s", p)
		}
	}
	for _, tc := range []struct {
		board int64
		item  *domain.ClipItem
	}{{f.board.ID, a}, {other.ID, b}, {other.ID, c}} {
		got, err := f.svc.DecryptMediaFile(ctx, tc.board, tc.item.ID, "original", tc.item.MediaOriginalPath)
		if err != nil || !bytes.Equal(got, original) {
			t.Errorf("条目 %d 原图无法还原: %v", tc.item.ID, err)
		}
		if _, err := f.svc.DecryptMediaFile(ctx, tc.board, tc.item.ID, "thumb", tc.item.MediaThumbPath); err != nil {
			t.Errorf("条目 %d 缩略图无法还原: %v", tc.item.ID, err)
		}
	}

	if _, err := f.store.Clips().HardDelete(ctx, []int64{a.ID}); err != nil {
		t.Fatalf("hard delete: %v", err)
	}
	mustExist(t, false, a.MediaOriginalPath, a.MediaThumbPath)
	mustExist(t, true, b.MediaOriginalPath, b.MediaThumbPath)
}

/**
 * TestQueueReferenceKeepsPlainMedia 验证其他队列行仍引用同一图片时保留明文文件。
 */
func TestQueueReferenceKeepsPlainMedia(t *testing.T) {
	ctx := context.Background()
	f := newVaultFixture(t)
	item, saved := f.createImage(20)
	if err := f.store.Queue().Enqueue(ctx, []domain.PasteQueueItem{{PayloadType: domain.ContentTypeImage, MediaPath: saved.OriginalPath}}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if err := f.svc.EncryptClipItem(ctx, f.board.ID, item); err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	mustExist(t, true, saved.OriginalPath)
	mustExist(t, false, saved.ThumbPath)
}

/**
 * faultyRepo 在指定步骤注入失败，用于验证中途出错时不丢数据。
 */
type faultyRepo struct {
	domain.VaultRepository
	sealErr, restoreErr, releaseErr, rotateErr, purgeErr error
}

func (r *faultyRepo) SealClip(ctx context.Context, item *domain.ClipItem, seal func(int64) error) (domain.SealResult, error) {
	if r.sealErr == nil {
		return r.VaultRepository.SealClip(ctx, item, seal)
	}
	// 密文文件已经写出后事务才失败，对应磁盘满或提交出错。
	return r.VaultRepository.SealClip(ctx, item, func(id int64) error {
		if err := seal(id); err != nil {
			return err
		}
		return r.sealErr
	})
}

func (r *faultyRepo) RestorePlainClip(ctx context.Context, item *domain.ClipItem) ([]string, error) {
	if r.restoreErr != nil {
		return nil, r.restoreErr
	}
	return r.VaultRepository.RestorePlainClip(ctx, item)
}

func (r *faultyRepo) ReleaseVault(ctx context.Context, id int64, items []domain.ClipItem) ([]string, error) {
	if r.releaseErr != nil {
		return nil, r.releaseErr
	}
	return r.VaultRepository.ReleaseVault(ctx, id, items)
}

func (r *faultyRepo) RotateRecoveryKey(ctx context.Context, rotation domain.RecoveryKeyRotation) error {
	if r.rotateErr != nil {
		return r.rotateErr
	}
	return r.VaultRepository.RotateRecoveryKey(ctx, rotation)
}

func (r *faultyRepo) PurgePlaintextResidue(ctx context.Context) error {
	if r.purgeErr != nil {
		return r.purgeErr
	}
	return r.VaultRepository.PurgePlaintextResidue(ctx)
}

func (f *vaultFixture) injectFaults() *faultyRepo {
	repo := &faultyRepo{VaultRepository: f.store.Vaults()}
	f.svc.repo = repo
	return repo
}

/**
 * TestEncryptFailureKeepsPlaintext 验证落库失败时明文行与明文图片完好、密文孤儿被清理、传入对象不被改写；
 * 清理残留失败时条目已加密且返回可识别的错误。
 */
func TestEncryptFailureKeepsPlaintext(t *testing.T) {
	ctx := context.Background()
	f := newVaultFixture(t)
	item, saved := f.createImage(30)
	before := f.mediaFiles()
	faults := f.injectFaults()
	boom := errors.New("disk full")

	faults.sealErr = boom
	if err := f.svc.EncryptClipItem(ctx, f.board.ID, item); !errors.Is(err, boom) {
		t.Fatalf("期望注入错误，实际 %v", err)
	}
	mustExist(t, true, saved.OriginalPath, saved.ThumbPath)
	if after := f.mediaFiles(); len(after) != len(before) {
		t.Fatalf("失败后残留孤儿文件: %v", after)
	}
	row, err := f.store.Clips().GetByID(ctx, item.ID)
	if err != nil || row.IsEncrypted || row.OCRText != "识别文字" || item.IsEncrypted || item.Title != "截图" {
		t.Fatalf("失败后明文应保持原样: row=%+v item=%+v err=%v", row, item, err)
	}
	fresh := &domain.ClipItem{ContentType: domain.ContentTypeText, ContentText: "new", ContentHash: "n"}
	if err := f.svc.EncryptClipItem(ctx, f.board.ID, fresh); !errors.Is(err, boom) || fresh.ID != 0 {
		t.Fatalf("新条目失败后不应占用主键: id=%d err=%v", fresh.ID, err)
	}
	if rows, _ := f.store.Vaults().ListAllEncryptedItems(ctx, f.board.ID); len(rows) != 0 {
		t.Fatalf("失败后不应留下密文空壳: %+v", rows)
	}

	faults.sealErr = nil
	faults.purgeErr = boom
	if err := f.svc.EncryptClipItem(ctx, f.board.ID, item); !errors.Is(err, domain.ErrPlaintextResidue) || !item.IsEncrypted {
		t.Fatalf("清理失败应返回 ErrPlaintextResidue 且条目已加密: %v", err)
	}
	faults.purgeErr = nil
	if err := f.svc.PurgePlaintextResidue(ctx); err != nil {
		t.Fatalf("重试清理: %v", err)
	}
}

/**
 * TestReencryptKeepsContent 验证把未解密的原始密文行再次传入不会用空白覆盖内容，
 * 组内编辑会更新明文哈希，转入另一分组后媒体与正文仍可解密。
 */
func TestReencryptKeepsContent(t *testing.T) {
	ctx := context.Background()
	f := newVaultFixture(t)
	other := f.newVault("另一组")
	item, _ := f.createImage(40)
	if err := f.svc.EncryptClipItem(ctx, f.board.ID, item); err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	oldEnc := []string{item.MediaOriginalPath, item.MediaThumbPath}

	raw, _ := f.store.Clips().GetByID(ctx, item.ID)
	if err := f.svc.EncryptClipItem(ctx, other.ID, raw); err != nil {
		t.Fatalf("move to other vault: %v", err)
	}
	got, err := f.svc.DecryptClipItem(ctx, *raw)
	if err != nil || got.Title != "截图" || got.OCRText != "识别文字" {
		t.Fatalf("转组后正文丢失: %+v err=%v", got, err)
	}
	if _, err := f.svc.DecryptMediaFile(ctx, other.ID, raw.ID, "original", raw.MediaOriginalPath); err != nil {
		t.Fatalf("转组后原图无法解密: %v", err)
	}
	mustExist(t, false, oldEnc...)

	text := f.createText("v1")
	if err := f.svc.EncryptClipItem(ctx, f.board.ID, text); err != nil {
		t.Fatalf("encrypt text: %v", err)
	}
	edited, err := f.svc.DecryptClipItem(ctx, *text)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	edited.ContentText = "v2"
	if err := f.svc.EncryptClipItem(ctx, f.board.ID, &edited); err != nil {
		t.Fatalf("save edit: %v", err)
	}
	if err := f.svc.DecryptItemToPlain(ctx, f.board.ID, text.ID, nil); err != nil {
		t.Fatalf("restore: %v", err)
	}
	row, _ := f.store.Clips().GetByID(ctx, text.ID)
	if row.ContentText != "v2" || row.ContentHash != domain.ComputeContentHash(domain.ContentTypeText, "v2", "", nil, nil) {
		t.Fatalf("编辑后哈希应随正文更新: %+v", row)
	}

	f.svc.Lock(f.board.ID)
	locked := f.createText("needs source key")
	if err := f.svc.EncryptClipItem(ctx, f.board.ID, locked); !errors.Is(err, domain.ErrVaultLocked) {
		t.Fatalf("锁定时应拒绝加密: %v", err)
	}
}

/**
 * TestDecryptItemToPlain 验证移出分组后正文、媒体、去重哈希与全文检索全部恢复，
 * 目标为私密分组时拒绝，落库失败时不留下明文文件。
 */
func TestDecryptItemToPlain(t *testing.T) {
	ctx := context.Background()
	f := newVaultFixture(t)
	target := &domain.Pinboard{Name: "普通"}
	if err := f.store.Clips().CreatePinboard(ctx, target); err != nil {
		t.Fatalf("create target: %v", err)
	}
	item, saved := f.createImage(50)
	plainHash := item.ContentHash
	original, _ := os.ReadFile(saved.OriginalPath)
	if err := f.svc.EncryptClipItem(ctx, f.board.ID, item); err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	sealedFiles := f.mediaFiles()

	if err := f.svc.DecryptItemToPlain(ctx, f.board.ID, item.ID, &f.board.ID); !errors.Is(err, domain.ErrEncryptedItemImmutable) {
		t.Fatalf("目标为私密分组应拒绝: %v", err)
	}
	faults := f.injectFaults()
	faults.restoreErr = errors.New("commit failed")
	if err := f.svc.DecryptItemToPlain(ctx, f.board.ID, item.ID, nil); !errors.Is(err, faults.restoreErr) {
		t.Fatalf("期望注入错误: %v", err)
	}
	if after := f.mediaFiles(); strings.Join(after, "|") != strings.Join(sealedFiles, "|") {
		t.Fatalf("失败后媒体目录应保持原样: %v", after)
	}
	faults.restoreErr = nil

	if err := f.svc.DecryptItemToPlain(ctx, f.board.ID, item.ID, &target.ID); err != nil {
		t.Fatalf("DecryptItemToPlain: %v", err)
	}
	row, err := f.store.Clips().FindByHash(ctx, plainHash)
	if err != nil || row.ID != item.ID || row.IsEncrypted || row.MediaEncrypted || len(row.EncryptedPayload) != 0 ||
		row.Title != "截图" || row.PinboardID == nil || *row.PinboardID != target.ID {
		t.Fatalf("还原后的条目异常: %+v err=%v", row, err)
	}
	if row.MediaOriginalPath != saved.OriginalPath || row.MediaThumbPath != saved.ThumbPath {
		t.Fatalf("媒体应恢复原路径以继续去重: %q %q", row.MediaOriginalPath, row.MediaThumbPath)
	}
	if got, _ := os.ReadFile(row.MediaOriginalPath); !bytes.Equal(got, original) {
		t.Fatalf("原图内容不一致")
	}
	mustExist(t, false, sealedFiles...)
	res, err := f.store.Clips().Search(ctx, domain.SearchQuery{Keyword: "识别文字"})
	if err != nil || res.Total != 1 {
		t.Fatalf("应恢复全文检索: total=%d err=%v", res.Total, err)
	}
	if err := f.svc.DecryptItemToPlain(ctx, f.board.ID, item.ID, nil); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("重复移出应返回 ErrNotFound: %v", err)
	}
}

/**
 * TestLegacyPayloadRestoresHash 验证缺少 content_hash 与文件名的旧载荷仍能还原并重新计算哈希。
 */
func TestLegacyPayloadRestoresHash(t *testing.T) {
	ctx := context.Background()
	f := newVaultFixture(t)
	item, saved := f.createImage(60)
	wantHash := item.ContentHash
	if err := f.svc.EncryptClipItem(ctx, f.board.ID, item); err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	vaultID, dek, err := f.svc.copySessionDEK(f.board.ID)
	if err != nil {
		t.Fatalf("dek: %v", err)
	}
	legacyJSON, _ := json.Marshal(map[string]string{"title": "旧载荷"})
	key, _ := DeriveSubkey(dek, hkdfInfoPayload)
	payload, err := EncryptAEAD(key, legacyJSON, vaultItemPayloadAAD(vaultID, item.ID))
	if err != nil {
		t.Fatalf("seal legacy: %v", err)
	}
	if _, err := f.store.DB().Exec(`UPDATE clip_items SET encrypted_payload = ? WHERE id = ?`, payload, item.ID); err != nil {
		t.Fatalf("write legacy payload: %v", err)
	}
	if err := f.svc.DecryptItemToPlain(ctx, f.board.ID, item.ID, nil); err != nil {
		t.Fatalf("restore legacy: %v", err)
	}
	row, _ := f.store.Clips().GetByID(ctx, item.ID)
	if row.Title != "旧载荷" || row.ContentHash != wantHash || row.MediaOriginalPath != saved.OriginalPath {
		t.Fatalf("旧载荷还原异常: %+v want hash %s", row, wantHash)
	}
}

/**
 * TestReleaseVault 验证解除加密时回收站条目一并还原且仍留在回收站；
 * 任何一条损坏或落库失败都保持加密库、密文与媒体目录不变。
 */
func TestReleaseVault(t *testing.T) {
	ctx := context.Background()
	f := newVaultFixture(t)
	img, saved := f.createImage(70)
	active, trashed := f.createText("active"), f.createText("trashed")
	if _, err := f.svc.EncryptClipItems(ctx, f.board.ID, []*domain.ClipItem{img, active, trashed}); err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if err := f.store.Clips().SoftDelete(ctx, []int64{trashed.ID}, time.Now()); err != nil {
		t.Fatalf("soft delete: %v", err)
	}
	sealedFiles := strings.Join(f.mediaFiles(), "|")
	assertIntact := func(stage string) {
		t.Helper()
		rows, err := f.store.Vaults().ListAllEncryptedItems(ctx, f.board.ID)
		if err != nil || len(rows) != 3 {
			t.Fatalf("%s: 密文条目应保持 3 条，实际 %d err=%v", stage, len(rows), err)
		}
		if _, err := f.store.Vaults().GetVaultByPinboardID(ctx, f.board.ID); err != nil {
			t.Fatalf("%s: 加密库被删除: %v", stage, err)
		}
		if got := strings.Join(f.mediaFiles(), "|"); got != sealedFiles {
			t.Fatalf("%s: 媒体目录变化: %s", stage, got)
		}
	}

	tamper := func(payload []byte) {
		if _, err := f.store.DB().Exec(`UPDATE clip_items SET encrypted_payload = ? WHERE id = ?`, payload, trashed.ID); err != nil {
			t.Fatalf("tamper: %v", err)
		}
	}
	tamper([]byte("broken ciphertext that cannot authenticate"))
	if n, err := f.svc.ReleaseVault(ctx, f.board.ID); err == nil || n != 0 {
		t.Fatalf("单条损坏应整体失败: n=%d err=%v", n, err)
	}
	assertIntact("单条损坏")
	tamper(trashed.EncryptedPayload)

	faults := f.injectFaults()
	faults.releaseErr = errors.New("commit failed")
	if _, err := f.svc.ReleaseVault(ctx, f.board.ID); !errors.Is(err, faults.releaseErr) {
		t.Fatalf("期望注入错误: %v", err)
	}
	assertIntact("落库失败")
	faults.releaseErr = nil

	// 漏传条目时仓储层自身也必须拒绝。
	meta, _ := f.store.Vaults().GetVaultByPinboardID(ctx, f.board.ID)
	if _, err := f.store.Vaults().ReleaseVault(ctx, meta.ID, nil); !errors.Is(err, domain.ErrVaultNotEmpty) {
		t.Fatalf("漏传条目应返回 ErrVaultNotEmpty: %v", err)
	}

	f.svc.Lock(f.board.ID)
	if _, err := f.svc.ReleaseVault(ctx, f.board.ID); !errors.Is(err, domain.ErrVaultLocked) {
		t.Fatalf("锁定时应拒绝: %v", err)
	}
	if err := f.svc.Unlock(ctx, f.board.ID, fixturePass); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	dek := f.svc.sessionDEKPointerForTest(f.board.ID)
	n, err := f.svc.ReleaseVault(ctx, f.board.ID)
	if err != nil || n != 3 {
		t.Fatalf("ReleaseVault: n=%d err=%v", n, err)
	}
	assertZeroed(t, "ReleaseVault", dek)
	board, _ := f.store.Clips().GetPinboard(ctx, f.board.ID)
	if board.IsEncrypted || board.VaultID != nil {
		t.Fatalf("分组应恢复为普通分组: %+v", board)
	}
	if _, err := f.store.Vaults().GetVaultByPinboardID(ctx, f.board.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("加密库应已删除: %v", err)
	}
	rowTrash, _ := f.store.Clips().GetByID(ctx, trashed.ID)
	rowActive, _ := f.store.Clips().GetByID(ctx, active.ID)
	if rowTrash.ContentText != "trashed" || !rowTrash.IsDeleted() || rowActive.ContentText != "active" || rowActive.IsDeleted() {
		t.Fatalf("还原结果异常: trash=%+v active=%+v", rowTrash, rowActive)
	}
	mustExist(t, true, saved.OriginalPath, saved.ThumbPath)
	if files := f.mediaFiles(); len(files) != 2 {
		t.Fatalf("解除加密后应只剩明文原图与缩略图: %v", files)
	}
}

/**
 * TestRecoveryRotationSurvivesFailure 验证轮换写入失败时原恢复密钥仍可使用，
 * 并发使用同一密钥恰好一次成功，且失败方得到 ErrRecoveryKeyUsed。
 */
func TestRecoveryRotationSurvivesFailure(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	board := &domain.Pinboard{Name: "恢复"}
	if err := store.Clips().CreatePinboard(ctx, board); err != nil {
		t.Fatalf("create board: %v", err)
	}
	faults := &faultyRepo{VaultRepository: store.Vaults()}
	svc := NewService(ServiceOptions{VaultRepo: faults, KDFParams: fastTestKDFParams()})
	_, recovery, err := svc.CreateVault(ctx, board.ID, fixturePass, 300)
	if err != nil {
		t.Fatalf("create vault: %v", err)
	}
	svc.LockAll()

	faults.rotateErr = errors.New("power loss")
	if _, err := svc.RecoverWithKey(ctx, board.ID, recovery, []byte("lost-attempt")); !errors.Is(err, faults.rotateErr) {
		t.Fatalf("期望注入错误: %v", err)
	}
	if svc.IsUnlocked(board.ID) {
		t.Fatalf("轮换失败不应解锁")
	}
	faults.rotateErr = nil
	if err := svc.Unlock(ctx, board.ID, fixturePass); err != nil {
		t.Fatalf("轮换失败后旧口令应仍有效: %v", err)
	}

	type outcome struct {
		pass []byte
		next string
		err  error
	}
	results := make([]outcome, 2)
	var wg sync.WaitGroup
	for i := range results {
		wg.Go(func() {
			// 两个服务实例共享同一仓储，绕开进程内串行锁，直接检验数据库条件写入。
			peer := NewService(ServiceOptions{VaultRepo: store.Vaults(), KDFParams: fastTestKDFParams()})
			pass := []byte(fmt.Sprintf("new-pass-%d", i))
			next, err := peer.RecoverWithKey(ctx, board.ID, recovery, pass)
			results[i] = outcome{pass, next, err}
		})
	}
	wg.Wait()
	winner, loser := results[0], results[1]
	if winner.err != nil {
		winner, loser = loser, winner
	}
	if winner.err != nil || winner.next == "" || !errors.Is(loser.err, domain.ErrRecoveryKeyUsed) {
		t.Fatalf("应恰好一次成功: %+v / %+v", winner.err, loser.err)
	}
	svc.LockAll()
	if err := svc.Unlock(ctx, board.ID, winner.pass); err != nil {
		t.Fatalf("成功方的新口令应生效: %v", err)
	}
	if err := svc.Unlock(ctx, board.ID, loser.pass); !errors.Is(err, domain.ErrInvalidPassphrase) {
		t.Fatalf("失败方的口令不得生效: %v", err)
	}
}

func assertZeroed(t *testing.T, stage string, dek []byte) {
	t.Helper()
	if len(dek) != DEKSize || !bytes.Equal(dek, make([]byte, DEKSize)) {
		t.Errorf("%s 后 DEK 未清零 (len=%d)", stage, len(dek))
	}
}

/**
 * TestEveryLockPathZeroesKeys 逐一验证各锁定入口都会把底层 DEK 切片覆写为全 0x00。
 */
func TestEveryLockPathZeroesKeys(t *testing.T) {
	ctx := context.Background()
	f := newVaultFixture(t)
	paths := map[string]func(){
		"Lock":             func() { f.svc.Lock(f.board.ID) },
		"LockAll":          f.svc.LockAll,
		"CheckAutoLock":    func() { f.svc.CheckAutoLock(time.Now().Add(time.Hour)) },
		"StopAutoLockLoop": func() { f.svc.StartAutoLockLoop(ctx); f.svc.StopAutoLockLoop() },
	}
	for name, lock := range paths {
		if err := f.svc.Unlock(ctx, f.board.ID, fixturePass); err != nil {
			t.Fatalf("%s unlock: %v", name, err)
		}
		dek := f.svc.sessionDEKPointerForTest(f.board.ID)
		if bytes.Equal(dek, make([]byte, DEKSize)) {
			t.Fatalf("%s: 解锁后 DEK 不应为零", name)
		}
		lock()
		assertZeroed(t, name, dek)
		if f.svc.IsUnlocked(f.board.ID) {
			t.Errorf("%s 后仍处于解锁态", name)
		}
	}

	// 「隐藏即锁」必须原样保存 0，不受空闲巡检影响，仅在面板隐藏时清零。
	if err := f.svc.UpdateAutoLockSeconds(ctx, f.board.ID, 0); err != nil {
		t.Fatalf("set 0: %v", err)
	}
	if meta, _ := f.store.Vaults().GetVaultByPinboardID(ctx, f.board.ID); meta.AutoLockAfterSeconds != 0 {
		t.Fatalf("0 被归一化为 %d", meta.AutoLockAfterSeconds)
	}
	if err := f.svc.Unlock(ctx, f.board.ID, fixturePass); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	dek := f.svc.sessionDEKPointerForTest(f.board.ID)
	if ids := f.svc.CheckAutoLock(time.Now().Add(24 * time.Hour)); len(ids) != 0 {
		t.Fatalf("隐藏即锁的分组不应被空闲巡检锁定: %v", ids)
	}
	f.svc.LockHideOnPanelSessions()
	assertZeroed(t, "LockHideOnPanelSessions", dek)
}

/**
 * TestLateUnlockIsDiscarded 在密钥派生完成、会话装入之前触发锁定或关闭，验证迟到的密钥不会进入内存。
 * 时钟回调恰好位于 Argon2 派生之后，以此获得确定的交错顺序。
 */
func TestLateUnlockIsDiscarded(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	board := &domain.Pinboard{Name: "竞态"}
	if err := store.Clips().CreatePinboard(ctx, board); err != nil {
		t.Fatalf("create board: %v", err)
	}
	var hook func()
	var notified []bool
	svc := NewService(ServiceOptions{
		VaultRepo: store.Vaults(),
		KDFParams: fastTestKDFParams(),
		Clock: func() time.Time {
			if run := hook; run != nil {
				hook = nil
				run()
			}
			return time.Now()
		},
		OnLockStateChanged: func(_ int64, unlocked bool) { notified = append(notified, unlocked) },
	})
	_, recovery, err := svc.CreateVault(ctx, board.ID, fixturePass, 0)
	if err != nil {
		t.Fatalf("create vault: %v", err)
	}
	svc.LockAll()
	notified = nil

	for name, interrupt := range map[string]func(){
		"LockAll": svc.LockAll,
		"Lock":    func() { svc.Lock(board.ID) },
		"面板隐藏":    svc.LockHideOnPanelSessions,
	} {
		hook = interrupt
		if err := svc.Unlock(ctx, board.ID, fixturePass); !errors.Is(err, domain.ErrVaultLocked) {
			t.Errorf("%s: 迟到的解锁应返回 ErrVaultLocked，实际 %v", name, err)
		}
		if svc.IsUnlocked(board.ID) || len(notified) != 0 {
			t.Errorf("%s: 迟到的密钥被装入 notified=%v", name, notified)
		}
	}

	// 恢复密钥轮换已经提交时，即使会话作废也必须交还新密钥。
	hook = svc.LockAll
	next, err := svc.RecoverWithKey(ctx, board.ID, recovery, fixturePass)
	if err != nil || next == "" || svc.IsUnlocked(board.ID) {
		t.Fatalf("轮换结果应返回且保持锁定: next=%q err=%v unlocked=%v", next, err, svc.IsUnlocked(board.ID))
	}

	hook = svc.Close
	if err := svc.Unlock(ctx, board.ID, fixturePass); !errors.Is(err, domain.ErrVaultClosed) {
		t.Fatalf("关闭期间的解锁应返回 ErrVaultClosed，实际 %v", err)
	}
	if svc.IsUnlocked(board.ID) {
		t.Fatalf("关闭后密钥被重新装入")
	}
	if err := svc.Unlock(ctx, board.ID, fixturePass); !errors.Is(err, domain.ErrVaultClosed) {
		t.Fatalf("关闭后应拒绝解锁，实际 %v", err)
	}
	if _, err := svc.RecoverWithKey(ctx, board.ID, next, fixturePass); !errors.Is(err, domain.ErrVaultClosed) {
		t.Fatalf("关闭后应拒绝恢复，实际 %v", err)
	}
	svc.Close()
}

/**
 * TestCallbackMayReenterService 验证状态回调在内部锁之外触发，回调内再次调用服务不会死锁。
 */
func TestCallbackMayReenterService(t *testing.T) {
	ctx := context.Background()
	f := newVaultFixture(t)
	item := f.createText("reentrant")
	var mu sync.Mutex
	now := time.Now()
	f.svc.clock = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	f.svc.onLockStateChanged = func(pid int64, unlocked bool) {
		_, _ = f.svc.EncryptClipItems(ctx, pid, nil)
		_, _ = f.store.Clips().CountTrash(ctx)
	}
	mu.Lock()
	now = now.Add(time.Hour)
	mu.Unlock()

	done := make(chan error, 1)
	go func() { done <- f.svc.EncryptClipItem(ctx, f.board.ID, item) }()
	select {
	case err := <-done:
		if !errors.Is(err, domain.ErrVaultLocked) {
			t.Fatalf("空闲超时后应返回 ErrVaultLocked，实际 %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("回调重入导致死锁")
	}
}
