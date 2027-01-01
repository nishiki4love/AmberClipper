//go:build darwin && !ios && desktop_e2e

package main

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/egoist/mygo"
	_ "github.com/egoist/mygo/plugins/automation"

	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/modules/macbridge"
	"github.com/nishiki4love/AmberClipper/modules/maccapture"
	"github.com/nishiki4love/AmberClipper/modules/macvision"
)

func init() {
	if len(os.Args) != 4 || !filepath.IsAbs(os.Args[1]) {
		log.Fatal("桌面 E2E 应用需要绝对路径的隔离目录和两条合成剪贴板文本")
	}
	dir := os.Args[1]
	dataDir := filepath.Join(dir, "data")
	// 必须新建资料库，防止误用已有目录。MyGo 自身的可写路径同样落在本次目录内。
	if err := os.Mkdir(dataDir, 0o700); err != nil {
		log.Fatalf("创建隔离资料库失败: %v", err)
	}
	if err := os.Setenv("MYGO_AUTOMATION", filepath.Join(dir, "ui.sock")); err != nil {
		log.Fatal(err)
	}
	mygo.App.SetName("AmberClipper E2E")
	for _, path := range []mygo.PathName{mygo.PathUserData, mygo.PathCache, mygo.PathLogs} {
		mygo.App.SetPath(path, dataDir)
	}

	bridge := macbridge.NewFakeBridge()
	bridge.SetAccessibility(true) // 即使模拟为已授权，仅复制模式也必须跳过粘贴。
	probe.configure = func(opts *amberAppOptions) {
		*opts = amberAppOptions{
			DataDir:         dataDir,
			Bridge:          e2eClipboard{bridge, filepath.Join(dir, "copied.txt")},
			Capturer:        maccapture.NewFakeCapturer(),
			Recognizer:      macvision.NewFakeRecognizer(),
			ShortcutBackend: e2eHotkeys{},
			SetOpenAtLogin:  func(bool) error { return nil },
			PollInterval:    25 * time.Millisecond,
		}
	}
	probe.started = func(app *amberApp) {
		if _, err := app.settingsSvc.Update(app.ctx, func(cfg *domain.AppSettings) {
			cfg.PasteMode = domain.PasteModeCopyOnly
		}); err != nil {
			log.Fatalf("设置仅复制模式失败: %v", err)
		}
		mygo.App.OnQuit(func() {
			if writes, pastes := bridge.CallCount("WriteText"), bridge.CallCount("SimulatePaste"); writes != 1 || pastes != 0 {
				log.Fatalf("仅复制桥接断言失败: WriteText=%d SimulatePaste=%d", writes, pastes)
			}
			log.Print("仅复制桥接断言通过: WriteText=1 SimulatePaste=0")
		})
		app.goBackground(func() { seedDesktopE2EHistory(app, bridge, os.Args[2:]) })
	}
}

// 仅在 FakeBridge 成功回写后保存其剪贴板快照，供父进程校验完整正文。
type e2eClipboard struct {
	*macbridge.FakeBridge
	copiedPath string
}

func (b e2eClipboard) WriteText(text, html string, transient bool) error {
	if err := b.FakeBridge.WriteText(text, html, transient); err != nil {
		return err
	}
	snapshot, err := b.ReadPasteboardSnapshot()
	if err != nil {
		return err
	}
	return os.WriteFile(b.copiedPath, []byte(snapshot.Text), 0o600)
}

func seedDesktopE2EHistory(app *amberApp, bridge *macbridge.FakeBridge, texts []string) {
	ctx, cancel := context.WithTimeout(app.ctx, 10*time.Second)
	defer cancel()
	stored := make(chan clip.ChangeEvent)
	unsubscribe := app.monitor.Subscribe(func(event clip.ChangeEvent) {
		select {
		case stored <- event:
		case <-ctx.Done():
		}
	})
	defer unsubscribe()
	// 等待监听器确认当前记录已入库后，再模拟下一次复制，避免轮询合并两次变更。
	for _, body := range texts {
		bridge.SimulateTextCopy(body, "", "example.amberclipper.e2e", "测试来源")
		select {
		case event := <-stored:
			if event.Item.ID == 0 || event.Item.ContentText != body {
				log.Fatalf("监听器返回了意外的入库记录: ID=%d 文本=%q", event.Item.ID, event.Item.ContentText)
			}
			log.Printf("真实监听器已入库: ID=%d 标题=%s", event.Item.ID, event.Item.Title)
		case <-ctx.Done():
			log.Fatalf("等待剪贴板记录入库失败: %v", ctx.Err())
		}
	}
}

// e2eHotkeys 让正常启动流程完成热键装配，注册请求仅停留在测试进程内。
type e2eHotkeys struct{}

func (e2eHotkeys) RegisterWith(string, mygo.GlobalShortcutOptions, func()) error { return nil }
func (e2eHotkeys) Unregister(string)                                             {}
func (e2eHotkeys) UnregisterAll()                                                {}
func (e2eHotkeys) IsRegistered(string) bool                                      { return false }
