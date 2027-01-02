package migration

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/storage"
	"github.com/nishiki4love/AmberClipper/internal/vault"
)

const (
	secretText  = "SECRETCREDENTIAL4417"
	sealedText  = "SEALEDCONTENT9020"
	publicText  = "PUBLICHISTORY3306"
	vaultPass   = "CorrectHorseBatteryStaple!"
	boardSealed = "私密"
)

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

/**
 * library 为一份覆盖全部存储形态的测试资料库。
 */
type library struct {
	store   *storage.Store
	svc     *Service
	vault   *vault.VaultService
	dir     string
	shot    *domain.ClipItem
	sealed  *domain.ClipItem
	board   int64
	plain   []byte
	private []byte
}

func testPNG(t testing.TB, shade uint8) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, 16, 16))
	img.SetGray(1, 1, color.Gray{Y: shade})
	var buf bytes.Buffer
	must(t, png.Encode(&buf, img))
	return buf.Bytes()
}

func textClip(text string) *domain.ClipItem {
	return &domain.ClipItem{
		ContentType: domain.ContentTypeText, Title: text, ContentText: text,
		ContentHash: domain.ComputeContentHash(domain.ContentTypeText, text, "", nil, nil),
	}
}

func imageClip(t testing.TB, store *storage.Store, data []byte) *domain.ClipItem {
	t.Helper()
	saved, err := store.Media().SaveImage(data)
	must(t, err)
	return &domain.ClipItem{
		ContentType: domain.ContentTypeImage, Title: "截图", ContentHash: saved.ContentHash,
		MediaOriginalPath: saved.OriginalPath, MediaThumbPath: saved.ThumbPath,
	}
}

/**
 * newLibrary 在 dir 建立资料库，引导目录与数据目录相同，即首次使用自定义目录之前的状态。
 * 内容覆盖每一个保存路径的列，以及敏感凭证、私密分组、升级备份与模型文件。
 */
func newLibrary(t testing.TB, dir string) *library {
	t.Helper()
	ctx := context.Background()
	store, err := storage.Open(dir)
	must(t, err)
	t.Cleanup(func() { _ = store.Close() })
	lib := &library{store: store, dir: dir, plain: testPNG(t, 10), private: testPNG(t, 20)}

	must(t, store.Clips().Create(ctx, textClip(publicText)))
	// 正文恰好包含旧目录路径，属于用户内容，迁移不得改写。
	must(t, store.Clips().Create(ctx, textClip("cd "+filepath.Join(dir, "media"))))
	lib.shot = imageClip(t, store, lib.plain)
	must(t, store.Clips().Create(ctx, lib.shot))
	must(t, store.Queue().Enqueue(ctx, []domain.PasteQueueItem{{PayloadType: domain.ContentTypeImage, MediaPath: lib.shot.MediaOriginalPath}}))
	must(t, store.Sync().ApplyRemote(ctx, func(tx *storage.SyncTx) error {
		return tx.AddConflict(&domain.SyncConflict{
			Meta: domain.SyncMeta{UUID: "11111111-1111-4111-8111-111111111111", UpdatedAt: time.Now()},
			Item: domain.ClipItem{
				ContentType: domain.ContentTypeImage, ContentHash: lib.shot.ContentHash,
				MediaOriginalPath: lib.shot.MediaOriginalPath, MediaThumbPath: lib.shot.MediaThumbPath,
			},
		})
	}))

	board := &domain.Pinboard{Name: boardSealed, ColorToken: "amber"}
	must(t, store.Clips().CreatePinboard(ctx, board))
	lib.board = board.ID
	lib.vault = newVault(store)
	_, _, err = lib.vault.CreateVault(ctx, board.ID, []byte(vaultPass), 0)
	must(t, err)
	lib.sealed = imageClip(t, store, lib.private)
	lib.sealed.OCRText = sealedText
	must(t, store.Clips().Create(ctx, lib.sealed))
	must(t, lib.vault.EncryptClipItem(ctx, board.ID, lib.sealed))
	// 队列占用的图片会留下待清理登记，其中同样是绝对路径。
	_, err = store.DB().Exec(`INSERT INTO maintenance_journal (kind, key, created_at) VALUES ('media', ?, 1)`, lib.shot.MediaOriginalPath)
	must(t, err)

	must(t, os.MkdirAll(filepath.Join(dir, "models", "ocr", "demo"), 0o755))
	must(t, os.WriteFile(filepath.Join(dir, "models", "ocr", "demo", "det.onnx"), bytes.Repeat([]byte("model"), 900_000), 0o640))
	must(t, os.MkdirAll(filepath.Join(dir, "backups"), 0o700))
	_, err = store.DB().Exec(fmt.Sprintf(`VACUUM INTO '%s'`, strings.ReplaceAll(filepath.Join(dir, "backups", "amberclipper.v4.20270101.bak.db"), `'`, `''`)))
	must(t, err)
	// 与资料库无关的用户文件，不应被复制、删除或提及。
	must(t, os.WriteFile(filepath.Join(dir, "用户笔记.txt"), []byte("note"), 0o644))

	lib.svc = newService(t, store, dir)
	return lib
}

func newVault(store *storage.Store) *vault.VaultService {
	return vault.NewService(vault.ServiceOptions{
		VaultRepo: store.Vaults(), KDFParams: vault.KDFParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 2},
	})
}

func newService(t testing.TB, store *storage.Store, bootstrapDir string) *Service {
	t.Helper()
	svc, err := New(Options{Store: store, BootstrapDir: bootstrapDir})
	must(t, err)
	return svc
}

/**
 * settle 把日志写回主库，使之后的快照比较只反映迁移本身的改动。
 */
func settle(t testing.TB, store *storage.Store) {
	t.Helper()
	frozen, err := store.Freeze(context.Background())
	must(t, err)
	must(t, frozen.Release())
}

/**
 * snapshot 返回目录下每个文件的权限与摘要。共享内存文件由 SQLite 自行维护，不属于资料。
 */
func snapshot(t testing.TB, dir string) map[string]string {
	t.Helper()
	out := make(map[string]string)
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		info, err := d.Info()
		if err != nil || strings.HasSuffix(rel, "-shm") {
			return err
		}
		if d.IsDir() {
			out[rel] = info.Mode().String()
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			out[rel], err = os.Readlink(path)
			return err
		}
		raw, err := os.ReadFile(path)
		if err != nil || strings.HasSuffix(rel, "-wal") && len(raw) == 0 {
			return err
		}
		sum := sha256.Sum256(raw)
		out[rel] = info.Mode().String() + hex.EncodeToString(sum[:])
		return nil
	})
	must(t, err)
	return out
}

func assertSame(t testing.TB, label string, want, got map[string]string) {
	t.Helper()
	for rel, v := range want {
		if got[rel] != v {
			t.Errorf("%s: %s 发生变化（%q -> %q）", label, rel, v, got[rel])
		}
	}
	for rel := range got {
		if _, ok := want[rel]; !ok {
			t.Errorf("%s: 多出 %s", label, rel)
		}
	}
}

/**
 * filesWith 返回目录中含有 needle 的文件。
 */
func filesWith(t testing.TB, dir, needle string) []string {
	t.Helper()
	var hits []string
	must(t, filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path)
		if bytes.Contains(bytes.ToLower(raw), []byte(strings.ToLower(needle))) {
			hits = append(hits, path)
		}
		return err
	}))
	return hits
}

/**
 * assertUsable 确认资料库位于 dir，原有内容完整，可以继续写入，私密图片可以解密。
 */
func (l *library) assertUsable(t testing.TB, dir string) {
	t.Helper()
	assertLibrary(t, l.store, l.vault, dir, l)
}

func assertLibrary(t testing.TB, store *storage.Store, vaults *vault.VaultService, dir string, l *library) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if store.BaseDir() != dir {
		t.Fatalf("资料库应位于 %s，实际 %s", dir, store.BaseDir())
	}
	shot, err := store.Clips().GetByID(ctx, l.shot.ID)
	must(t, err)
	for _, p := range []string{shot.MediaOriginalPath, shot.MediaThumbPath} {
		if !pathInside(dir, p) {
			t.Errorf("图片路径应位于 %s: %s", dir, p)
		}
	}
	if raw, err := os.ReadFile(shot.MediaOriginalPath); err != nil || !bytes.Equal(raw, l.plain) {
		t.Errorf("原图内容不符: err=%v", err)
	}
	if !vaults.IsUnlocked(l.board) {
		must(t, vaults.Unlock(ctx, l.board, []byte(vaultPass)))
	}
	items, err := vaults.ListDecryptedItems(ctx, l.board)
	if err != nil || len(items) != 1 || items[0].OCRText != sealedText {
		t.Fatalf("私密条目应可解密: %+v err=%v", items, err)
	}
	if !pathInside(dir, items[0].MediaOriginalPath) {
		t.Errorf("密文图片路径应位于 %s: %s", dir, items[0].MediaOriginalPath)
	}
	raw, err := vaults.DecryptMediaFile(ctx, l.board, items[0].ID, "original", items[0].MediaOriginalPath)
	if err != nil || !bytes.Equal(raw, l.private) {
		t.Errorf("私密图片应可解密: err=%v", err)
	}
	probe := textClip(fmt.Sprintf("probe-%d", time.Now().UnixNano()))
	must(t, store.Clips().Create(ctx, probe))
	if _, err := store.Clips().HardDelete(ctx, []int64{probe.ID}); err != nil {
		t.Errorf("迁移后应能继续读写: %v", err)
	}
}

/**
 * assertNoLeftovers 确认没有遗留暂存目录与登记文件。
 */
func assertNoLeftovers(t testing.TB, dirs ...string) {
	t.Helper()
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), stagingPrefix) || strings.HasPrefix(e.Name(), pendingPrefix) {
				t.Errorf("%s 遗留 %s", dir, e.Name())
			}
		}
	}
}
