//go:build darwin && !ios && desktop_e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	e2eTargetTitle   = "发布核对清单"
	e2eOtherTitle    = "会议室预订"
	e2eKeyword       = "quartzneedle"
	e2eTargetText    = e2eTargetTitle + "\n项目代号 " + e2eKeyword + "\n第二段保留中文与  两个空格。"
	e2eOtherText     = e2eOtherTitle + "\n请确认下午的空闲时段。"
	e2eTrayID        = "amberclipper.menubar"
	e2eAutomationCLI = "github.com/egoist/mygo/plugins/automation/cmd/mygo-automation"
)

func TestDesktopHistorySearchCopy(t *testing.T) {
	// macOS 的 Unix socket 路径长度有限，使用 /tmp 下权限为 0700 的短目录并保留证据。
	dir, err := os.MkdirTemp("/tmp", "amber-e2e-")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("真窗口证据: %s", dir)
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	buildDir := t.TempDir()
	e2eBuild(t, ctx, root, buildDir)
	cli := filepath.Join(buildDir, "mygo-automation")
	trace := e2eLog(t, dir, "assertions.log")
	appLog := e2eLog(t, dir, "app.log")
	app := exec.CommandContext(ctx, filepath.Join(buildDir, "AmberClipper"), dir, e2eTargetText, e2eOtherText)
	app.Dir = root
	// 断言使用中文文案，固定语言以免结果取决于本机设置。
	app.Env = append(os.Environ(), "MYGO_GENERATE=", "MYGO_LOCALE=zh-Hans")
	app.Stdout, app.Stderr = appLog, appLog
	if err := app.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	var appErr error
	go func() {
		appErr = app.Wait()
		close(exited)
	}()
	t.Cleanup(func() {
		cancel()
		<-exited
		if t.Failed() {
			if data, err := os.ReadFile(appLog.Name()); err == nil {
				t.Logf("应用日志:\n%s", data)
			}
		}
	})

	socket := filepath.Join(dir, "ui.sock")
	e2eWaitForSocket(t, exited, socket)
	session := filepath.Base(dir)
	run := func(commandCtx context.Context, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(commandCtx, cli, args...)
		cmd.Env = append(os.Environ(), "MYGO_AUTOMATION_SESSION="+session)
		out, err := cmd.CombinedOutput()
		fmt.Fprintf(trace, "%q\n%s\n", args, out)
		return out, err
	}
	drive := func(args ...string) []byte {
		t.Helper()
		out, err := run(ctx, args...)
		if err != nil {
			t.Fatalf("MyGo 操作 %q 失败: %v\n%s", args, err, out)
		}
		return out
	}
	drive("version")
	drive("open", "--socket", socket)
	t.Cleanup(func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if out, err := run(closeCtx, "close"); err != nil {
			t.Errorf("关闭本次 MyGo 会话失败: %v\n%s", err, out)
		}
	})
	windowID := e2eCheckWindow(t, trace, drive, false)
	drive("tray", "--id", e2eTrayID, "打开剪切板面板")
	if shown := e2eCheckWindow(t, trace, drive, true); shown != windowID {
		t.Fatalf("托盘呼出窗口 ID=%d，预热窗口 ID=%d", shown, windowID)
	}
	drive("window", strconv.Itoa(windowID))
	drive("wait", "--text", e2eTargetTitle)
	drive("wait", "--text", e2eOtherTitle, "--settle")
	search := e2eCheckPanel(t, trace, drive("snapshot", "--json"), "", e2eOtherTitle, e2eTargetTitle)
	e2eScreenshot(t, dir, drive, "history")

	drive("fill", search, e2eKeyword, "--settle")
	drive("wait", "--text", e2eOtherTitle, "--gone", "--settle")
	e2eCheckPanel(t, trace, drive("snapshot", "--json"), e2eKeyword, e2eTargetTitle)
	e2eScreenshot(t, dir, drive, "filtered")

	drive("key", "Enter", "--settle")
	drive("wait", "--text", "已复制到剪贴板")
	copied, err := os.ReadFile(filepath.Join(dir, "copied.txt"))
	if err != nil || string(copied) != e2eTargetText {
		t.Fatalf("复制正文与合成输入不一致: %q, err=%v", copied, err)
	}
	fmt.Fprintf(trace, "PASS 完整复制正文一致（%d 字节）\n", len(copied))
	e2eScreenshot(t, dir, drive, "copied")
	drive("key", "Escape", "--settle")
	drive("wait", "--text", e2eOtherTitle, "--settle")
	e2eCheckPanel(t, trace, drive("snapshot", "--json"), "", e2eOtherTitle, e2eTargetTitle)
	e2eScreenshot(t, dir, drive, "restored")

	// SIGTERM 走 MyGo 的正常退出流程，关闭 SQLite 和自动化 socket。
	if err := app.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-exited:
		if appErr != nil {
			t.Fatalf("应用退出失败: %v", appErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("等待应用正常退出超时")
	}
	fmt.Fprintln(trace, "PASS 应用正常退出，剪贴板写入一次，模拟粘贴零次")
}

func e2eBuild(t *testing.T, ctx context.Context, root, outDir string) {
	t.Helper()
	// 仅在这次构建中将启动注入编入 main，复用其私有挂点并让测试源码集中在 e2e。
	overlay := struct{ Replace map[string]string }{Replace: map[string]string{
		filepath.Join(root, "internal", "app", "desktop_e2e_app.go"): filepath.Join(root, "e2e", "testdata", "desktop_app.go"),
	}}
	config, err := json.Marshal(overlay)
	if err != nil {
		t.Fatal(err)
	}
	overlayPath := filepath.Join(outDir, "overlay.json")
	if err := os.WriteFile(overlayPath, config, 0o600); err != nil {
		t.Fatal(err)
	}
	build := exec.CommandContext(ctx, "go", "build", "-tags", "desktop_e2e", "-overlay", overlayPath, "-o", outDir, ".", e2eAutomationCLI)
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("构建测试应用和锁定版本的 MyGo 客户端失败: %v\n%s", err, out)
	}
}

func e2eLog(t *testing.T, dir, name string) *os.File {
	t.Helper()
	file, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	return file
}

func e2eWaitForSocket(t *testing.T, exited <-chan struct{}, socket string) {
	t.Helper()
	timeout := time.NewTimer(10 * time.Second)
	defer timeout.Stop()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		if info, err := os.Lstat(socket); err == nil && info.Mode()&os.ModeSocket != 0 {
			return
		}
		select {
		case <-tick.C:
		case <-exited:
			t.Fatal("应用在自动化 socket 就绪前退出")
		case <-timeout.C:
			t.Fatal("等待自动化 socket 超时")
		}
	}
}

func e2eCheckWindow(t *testing.T, trace *os.File, drive func(...string) []byte, visible bool) int {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		snapshot := drive("windows", "--json")
		var state struct {
			Windows []struct {
				ID          int
				Title, Kind string
				Visible     bool
			}
		}
		if err := json.Unmarshal(snapshot, &state); err != nil {
			t.Fatalf("解析窗口列表失败: %v", err)
		}
		for _, win := range state.Windows {
			if win.Title == "AmberClipper" && win.Kind == "content" && win.Visible == visible {
				fmt.Fprintf(trace, "PASS 窗口 %d 可见=%t\n", win.ID, visible)
				return win.ID
			}
		}
		// 托盘命令返回时 macOS 可能还在显示窗口，等待可见状态真正更新。
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatalf("窗口列表中缺少可见状态为 %t 的原生主面板: %s", visible, snapshot)
		}
	}
}

func e2eCheckPanel(t *testing.T, trace *os.File, snapshot []byte, query string, wantTitles ...string) string {
	t.Helper()
	var tree struct {
		Nodes []struct{ ID, Role, Label, Value string }
	}
	if err := json.Unmarshal(snapshot, &tree); err != nil {
		t.Fatalf("解析语义快照失败: %v", err)
	}
	var titles []string
	var searchID string
	for _, node := range tree.Nodes {
		if node.Role == "textField" && node.Label == "搜索剪贴板" {
			searchID = node.ID
			if node.Value != query {
				t.Fatalf("搜索框期望 %q，实际 %q", query, node.Value)
			}
		}
		if card, ok := strings.CutPrefix(node.Label, "卡片-"); ok {
			_, title, _ := strings.Cut(card, "-")
			titles = append(titles, title)
		}
	}
	if searchID == "" || !slices.Equal(titles, wantTitles) {
		t.Fatalf("搜索框 ID=%q，搜索 %q 卡片期望 %q，实际 %q", searchID, query, wantTitles, titles)
	}
	fmt.Fprintf(trace, "PASS 搜索 %q，卡片 %q\n", query, titles)
	return "id=" + searchID
}

func e2eScreenshot(t *testing.T, dir string, drive func(...string) []byte, name string) {
	t.Helper()
	path := filepath.Join(dir, name+".png")
	drive("screenshot", path)
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := png.DecodeConfig(file); err != nil {
		t.Fatalf("截图无法读取: %s: %v", path, err)
	}
}
