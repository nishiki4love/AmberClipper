package window

import (
	"testing"

	"github.com/egoist/mygo"

	"github.com/nishiki4love/AmberClipper/internal/i18ntest"
)

/** titledMockWindow 在叠加窗替身上记录标题更新。 */
type titledMockWindow struct {
	*overlayMockWindow
	title string
}

func (w *titledMockWindow) SetTitle(title string) { w.title = title }

/**
 * TestDefaultWindowTitlesFollowLanguage 验证默认窗口标题取当前语言，复用的队列窗口再次展示时更新标题，自定义标题保持不变。
 */
func TestDefaultWindowTitlesFollowLanguage(t *testing.T) {
	titles := func() []string {
		return []string{
			NewImageViewerOptions("", mygo.VibrancyHUD, nil).Title,
			NewTextWorkshopOptions("", mygo.VibrancyHUD, nil).Title,
			NewQueueCapsuleController(QueueCapsuleOptions{ScreenProvider: &mockScreenProvider{}}).WindowOptions().Title,
		}
	}
	check := func(want ...string) {
		t.Helper()
		for i, got := range titles() {
			if got != want[i] {
				t.Errorf("标题=%q 期望=%q", got, want[i])
			}
		}
	}
	check("AmberClipper 图片预览", "AmberClipper 文本工坊", "AmberClipper 顺序粘贴队列")

	open := func(title string) (*QueueCapsuleController, *titledMockWindow) {
		win := &titledMockWindow{}
		ctrl := NewQueueCapsuleController(QueueCapsuleOptions{
			Title:          title,
			ScreenProvider: &mockScreenProvider{},
			WindowFactory: func(opts mygo.WindowOptions) NativeWindow {
				win.overlayMockWindow, win.title = &overlayMockWindow{opts: opts}, opts.Title
				return win
			},
		})
		ctrl.Show()
		return ctrl, win
	}
	ctrl, win := open("")
	defer ctrl.Destroy()
	custom, customWin := open("我的队列")
	defer custom.Destroy()

	i18ntest.Use(t, "en")
	check("AmberClipper · Image preview", "AmberClipper · Text workshop", "AmberClipper · Paste queue")
	ctrl.Show()
	custom.RefreshTitle()
	if win.title != "AmberClipper · Paste queue" || customWin.title != "我的队列" {
		t.Errorf("切换后标题=%q，自定义标题=%q", win.title, customWin.title)
	}
}
