/**
 * @file internal/app/instance_test.go
 * @description 单实例约束：真实的锁、再次启动时呼出主面板，以及加锁先于打开资料库。
 */
package app

import (
	"bufio"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"testing"

	"github.com/egoist/mygo"
)

/** fakeInstanceGuard 记录登记的回调。 */
type fakeInstanceGuard struct {
	taken    bool
	second   func([]string, string)
	activate func(bool)
}

func (g *fakeInstanceGuard) RequestSingleInstanceLock() bool { return !g.taken }
func (g *fakeInstanceGuard) OnSecondInstance(fn func([]string, string)) func() {
	g.second = fn
	return func() {}
}
func (g *fakeInstanceGuard) OnActivate(fn func(bool)) func() {
	g.activate = fn
	return func() {}
}

/** TestSecondLaunchRevealsPanel 验证再次启动会呼出主面板，启动完成之前收到的请求在就绪后补做。 */
func TestSecondLaunchRevealsPanel(t *testing.T) {
	if claimSingleInstance(&fakeInstanceGuard{taken: true}) != nil {
		t.Fatal("已有实例在运行时应当退出")
	}

	env := newBatch3Env(t, nil)
	guard := &fakeInstanceGuard{}
	instance := claimSingleInstance(guard)
	guard.second(nil, "")
	env.app.startRuntime()
	env.app.hidePanelWindow()
	instance.started(env.app)
	if !env.app.panelCtrl.IsVisible() {
		t.Error("启动期间收到的请求应在就绪后呼出主面板")
	}

	env.app.hidePanelWindow()
	guard.second([]string{"--any"}, "/")
	if !env.app.panelCtrl.IsVisible() {
		t.Error("第二个实例启动后应呼出主面板")
	}

	env.app.hidePanelWindow()
	guard.activate(true)
	if env.app.panelCtrl.IsVisible() {
		t.Error("仍有其他窗口显示时，重新激活不应弹出主面板")
	}
	guard.activate(false)
	if !env.app.panelCtrl.IsVisible() {
		t.Error("没有窗口显示时，重新激活应呼出主面板")
	}
}

const instanceHelperEnv = "AMBER_TEST_INSTANCE"

/** TestSingleInstanceLockAcrossProcesses 以两个真实进程验证后启动者拿不到锁，先启动者退出后锁随之释放。 */
func TestSingleInstanceLockAcrossProcesses(t *testing.T) {
	if name := os.Getenv(instanceHelperEnv); name != "" {
		mygo.App.SetName(name)
		if claimSingleInstance(mygo.App) == nil {
			os.Stdout.WriteString("second\n")
		} else {
			os.Stdout.WriteString("first\n")
			_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
		}
		os.Exit(0)
	}

	// 套接字路径长度有限，不使用 t.TempDir。
	dir, err := os.MkdirTemp("", "ac")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	launch := func() (answer string, finish func()) {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestSingleInstanceLockAcrossProcesses$")
		cmd.Env = append(os.Environ(), instanceHelperEnv+"=AmberClipperTest"+dir, "TMPDIR="+dir, "XDG_RUNTIME_DIR=")
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		answer, _ = bufio.NewReader(out).ReadString('\n')
		return answer, func() {
			in.Close()
			_ = cmd.Wait()
		}
	}
	first, quitFirst := launch()
	second, quitSecond := launch()
	quitSecond()
	quitFirst()
	third, quitThird := launch()
	quitThird()
	if first != "first\n" || second != "second\n" || third != "first\n" {
		t.Errorf("三次启动依次为 %q %q %q，期望 first、second、first", first, second, third)
	}
}

/** TestLockComesBeforeLibrary 验证 Run 的第一步就是取得单实例锁，失败时直接返回，不会先打开资料库。 */
func TestLockComesBeforeLibrary(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "run.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range file.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "Run" {
			continue
		}
		assign, ok := fn.Body.List[0].(*ast.AssignStmt)
		if !ok {
			t.Fatal("Run 的第一条语句应取得单实例锁")
		}
		call, ok := assign.Rhs[0].(*ast.CallExpr)
		if name, isIdent := call.Fun.(*ast.Ident); !ok || !isIdent || name.Name != "claimSingleInstance" {
			t.Fatal("Run 的第一条语句应取得单实例锁")
		}
		branch, ok := fn.Body.List[1].(*ast.IfStmt)
		if !ok || len(branch.Body.List) != 1 {
			t.Fatal("没有取得锁时应直接返回")
		}
		if _, ok := branch.Body.List[0].(*ast.ReturnStmt); !ok {
			t.Fatal("没有取得锁时应直接返回")
		}
		return
	}
	t.Fatal("没有找到 Run")
}
