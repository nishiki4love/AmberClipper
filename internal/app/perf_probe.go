//go:build perf

/**
 * @file internal/app/perf_probe.go
 * @description 真实窗口性能实测，仅在 -tags perf 构建中编入，由 scripts/perf-probe.sh 驱动。
 * 计时口径：从触发动作起，到新窗口完成首帧绘制（OnReadyToShow）或标记元素重绘为止。
 * 探针使用独立数据目录与空热键后端，不读写用户资料库，也不抢占正在运行实例的全局热键。
 */
package app

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"slices"
	"strconv"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/storage"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/internal/window"
	"github.com/nishiki4love/AmberClipper/modules/maccapture"
)

const probeRecords = 10000

func init() {
	probe.configure = configureProbe
	probe.started = func(a *amberApp) { go runProbe(a) }
}

/** probeWindow 在首帧绘制完成时上报时间，并暴露底层窗口供截图遮罩提级。 */
type probeWindow struct {
	*mygoFloatingWindow
	ready chan time.Time
}

func (w *probeWindow) MyGoWindow() *mygo.Window { return w.w }

/** opened 接收每个新建窗口的首帧通知通道。 */
var opened = make(chan chan time.Time, 8)

func probeFactory(opts mygo.WindowOptions) window.NativeWindow {
	w := &probeWindow{mygoFloatingWindow: &mygoFloatingWindow{w: mygo.NewWindow(opts)}, ready: make(chan time.Time, 1)}
	w.w.OnReadyToShow(func() { w.ready <- time.Now() })
	select {
	case opened <- w.ready:
	default:
	}
	return w
}

/** silentHotkeys 不注册任何系统热键。 */
type silentHotkeys struct{}

func (silentHotkeys) RegisterWith(string, mygo.GlobalShortcutOptions, func()) error { return nil }
func (silentHotkeys) Unregister(string)                                             {}
func (silentHotkeys) UnregisterAll()                                                {}
func (silentHotkeys) IsRegistered(string) bool                                      { return true }

/** syntheticCapturer 在缺少屏幕录制权限时以同分辨率合成帧代替系统抓帧，其余行为保持真实。 */
type syntheticCapturer struct{ maccapture.Capturer }

func (syntheticCapturer) CheckScreenRecordingPermission() bool { return true }

func (c syntheticCapturer) CaptureDisplayFrame(_ context.Context, id string) (maccapture.CapturedDisplay, error) {
	displays, err := c.ListDisplays()
	if err != nil {
		return maccapture.CapturedDisplay{}, err
	}
	i := max(0, slices.IndexFunc(displays, func(d maccapture.DisplayInfo) bool { return d.DisplayID == id }))
	d := displays[i]
	pix := make([]byte, d.PixelWidth*d.PixelHeight*4)
	for p := range pix {
		pix[p] = byte(p>>8) | 0x80
	}
	return maccapture.CapturedDisplay{Display: d, ImageRGBA: pix, Stride: d.PixelWidth * 4, CapturedAt: time.Now()}, nil
}

var syntheticFrames bool

func configureProbe(o *amberAppOptions) {
	o.DataDir = os.Getenv("AMBER_PERF_DATA")
	if o.DataDir == "" {
		log.Fatal("perf: 必须通过 AMBER_PERF_DATA 指定隔离数据目录")
	}
	if os.Getenv("AMBER_PERF_SEED") != "" {
		seedProbe(o.DataDir)
		os.Exit(0)
	}
	o.ShortcutBackend = silentHotkeys{}
	o.OverlayWindowFactory = probeFactory
	capturer, err := maccapture.NewCapturer()
	if err != nil {
		log.Fatal(err)
	}
	if syntheticFrames = !capturer.CheckScreenRecordingPermission(); syntheticFrames {
		capturer = syntheticCapturer{capturer}
	}
	o.Capturer = capturer
}

/** seedProbe 写入 10,000 条混合记录，使驻留内存与呼出耗时贴近重度用户场景。 */
func seedProbe(dir string) {
	store, err := storage.Open(dir)
	if err != nil {
		log.Fatal(err)
	}
	defer store.Close()
	types := []domain.ContentType{domain.ContentTypeText, domain.ContentTypeCode, domain.ContentTypeLink}
	now := time.Now()
	items := make([]*domain.ClipItem, probeRecords)
	for i := range items {
		at := now.Add(-time.Duration(i) * time.Second)
		body := fmt.Sprintf("https://example.com/articles/%d\n第 %d 条：离线识别、剪贴板隐私与截图标注 func Handle%d() error { return nil }", i, i, i)
		items[i] = &domain.ClipItem{ContentType: types[i%3], Title: fmt.Sprintf("记录 %05d", i), ContentText: body,
			ContentHash: strconv.Itoa(i), SourceApp: "Safari", SourceType: domain.SourceTypeSystemCopy,
			CharCount: len([]rune(body)), ByteSize: int64(len(body)), CreatedAt: at, LastCopiedAt: at}
	}
	if err := store.Clips().CreateBatch(context.Background(), items); err != nil {
		log.Fatal(err)
	}
}

/** onMain 在 UI 主线程执行 fn 并等待返回。 */
func onMain(a *amberApp, fn func()) {
	done := make(chan struct{})
	a.panelCtrl.UpdateUI(func() { fn(); close(done) })
	<-done
}

func drainOpened() {
	for {
		select {
		case <-opened:
		default:
			return
		}
	}
}

/** firstFrame 在主线程执行 open，返回从开始到新窗口首帧的毫秒数；超时返回 -1。 */
func firstFrame(a *amberApp, open func()) float64 {
	drainOpened()
	var start time.Time
	onMain(a, func() { start = time.Now(); open() })
	select {
	case ready := <-opened:
		select {
		case at := <-ready:
			return ms(at.Sub(start))
		case <-time.After(5 * time.Second):
		}
	case <-time.After(5 * time.Second):
	}
	return -1
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

func runProbe(a *amberApp) {
	idle, _ := strconv.Atoi(os.Getenv("AMBER_PERF_IDLE"))
	time.Sleep(8 * time.Second)
	fmt.Println("IDLE_BEGIN")
	time.Sleep(time.Duration(idle) * time.Second)
	fmt.Println("IDLE_END")
	time.Sleep(2 * time.Second)

	const rounds = 7
	var cursor, overlay, frozen []float64
	out := map[string]any{"synthetic_frames": syntheticFrames, "records": probeRecords}

	// 截图遮罩最先测，首个样本即应用启动后的第一次截图。
	overlayRounds := rounds + 3
	// 间隔截图更贴近真实使用：系统截屏服务空闲后可能降频或退出，连续截图测不出这部分冷启动。
	gap, _ := strconv.Atoi(os.Getenv("AMBER_PERF_GAP"))
	for i := range overlayRounds {
		if i > 0 && i <= 4 {
			time.Sleep(time.Duration(gap) * time.Second)
		}
		var start time.Time
		overlay = append(overlay, firstFrame(a, func() {
			start = time.Now()
			a.startRegionCapture(domain.CaptureRequest{Mode: domain.CaptureModeRegion, HideMainPanel: true})
		}))
		// 画面定格时间单独记录：它取决于系统截屏服务的冷热，不计入遮罩弹出指标。
		freeze := -1.0
		for time.Since(start) < 5*time.Second {
			a.mu.Lock()
			st := a.activeOverlayState
			a.mu.Unlock()
			if st != nil && !st.Session.AwaitingFrame() {
				freeze = ms(time.Since(start))
				break
			}
			time.Sleep(time.Millisecond)
		}
		frozen = append(frozen, freeze)
		time.Sleep(250 * time.Millisecond)
		onMain(a, a.closeCaptureOverlay)
		time.Sleep(250 * time.Millisecond)
	}
	cursor = append(cursor, firstFrame(a, a.toggleCursorList))
	time.Sleep(300 * time.Millisecond)
	onMain(a, a.cursorList.Hide)
	// 收尾走一次正式主面板，使内存归还路径与日常使用一致。
	onMain(a, func() { a.panelCtrl.Show() })
	time.Sleep(500 * time.Millisecond)
	onMain(a, a.panelCtrl.Hide)

	time.Sleep(12 * time.Second)
	fmt.Println("AFTER_USE")
	time.Sleep(4 * time.Second)

	// 冷呼出：每轮新建控制器与原生窗口，不使用预热，口径比日常使用更严。
	var cold, warm []float64
	for range rounds {
		var ctrl *window.PanelController
		drawn := make(chan time.Time, 64)
		var tick *ui.Signal[int]
		onMain(a, func() {
			tick = ui.NewSignal(0)
			ctrl = window.NewPanelController(window.PanelOptions{
				Vibrancy: vibrancyForTheme(a.currentTheme().Dark), CornerRadius: window.DefaultPanelCornerRadius,
				WindowFactory: probeFactory,
				Content: ui.View(func() {
					amberui.PanelView(a.state)()
					marker := ui.Box().Style(s.Position(s.Absolute), s.Left(2), s.Top(2), s.Width(1), s.Height(1)).
						DrawOver(func(*ui.Painter, ui.Rect) {
							select {
							case drawn <- time.Now():
							default:
							}
						})
					ui.Watch(tick.Get, func(_, _ int) { marker.Repaint() })
				}),
			})
		})
		cold = append(cold, firstFrame(a, func() { ctrl.Show(); a.reloadAllData() }))
		time.Sleep(400 * time.Millisecond)
		onMain(a, ctrl.Hide)
		time.Sleep(300 * time.Millisecond)
		for len(drawn) > 0 {
			<-drawn
		}
		var start time.Time
		onMain(a, func() { start = time.Now(); ctrl.Show(); a.reloadAllData(); tick.Set(1) })
		select {
		case at := <-drawn:
			warm = append(warm, ms(at.Sub(start)))
		case <-time.After(2 * time.Second):
			warm = append(warm, -1)
		}
		time.Sleep(200 * time.Millisecond)
		onMain(a, func() { ctrl.Hide(); ctrl.Destroy() })
	}
	out["freeze_ms"] = frozen
	out["panel_cold_ms"], out["panel_warm_ms"], out["overlay_ms"], out["cursor_list_cold_ms"] = cold, warm, overlay, cursor
	data, _ := json.Marshal(out)
	fmt.Println("RESULT " + string(data))
	mygo.App.Quit()
}
