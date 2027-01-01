package ui

import (
	"context"
	"image/color"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/capture"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/modules/macbridge"
	"github.com/nishiki4love/AmberClipper/modules/maccapture"
)

/**
 * TestOverlayBeforeAndAfterFreeze 验证遮罩先行弹出阶段即可框选，
 * 画面补齐后显示冻结底图，并执行等待期间触发的取色。
 */
func TestOverlayBeforeAndAfterFreeze(t *testing.T) {
	display := maccapture.DisplayInfo{
		DisplayID: "1", LogicalBounds: maccapture.ScreenRect{Width: 400, Height: 300},
		PixelWidth: 400, PixelHeight: 300, ScaleFactor: 1, IsPrimary: true,
	}
	pix := make([]byte, 400*300*4)
	for i := 0; i < len(pix); i += 4 {
		pix[i], pix[i+1], pix[i+2], pix[i+3] = 0x20, 0xC0, 0x40, 0xFF
	}
	fake := maccapture.NewFakeCapturer()
	fake.SetScreenRecordingPermission(true)
	fake.SetDisplays([]maccapture.DisplayInfo{display})
	fake.SetCursorLocation(maccapture.CursorInfo{X: 200, Y: 150, DisplayID: "1"})
	fake.SetDisplayFrame("1", maccapture.CapturedDisplay{Display: display, ImageRGBA: pix, Stride: 1600})
	svc := capture.NewService(capture.ServiceOptions{Capturer: fake, Bridge: macbridge.NewFakeBridge()})
	sess, freeze, err := svc.BeginSession(context.Background(), domain.CaptureRequest{Mode: domain.CaptureModeRegion})
	if err != nil {
		t.Fatal(err)
	}

	picked := ""
	st := NewCaptureOverlayState(sess, ui.NewSignal(theme.WarmJadeAmber), CaptureModeRegionOverlay, CaptureOverlayActions{
		OnPickColor: func(_ *capture.Session, sample capture.MagnifierSample, _ bool) { picked = sample.HEX },
	})
	tt := ui.NewTester(CaptureOverlayView(st), 400, 300)
	defer tt.Close()

	tt.MoveTo(ui.Point{X: 200, Y: 150})
	tt.Key(0, ui.KeyQ)
	if picked != "" {
		t.Fatalf("画面未定格前不应取到颜色: %s", picked)
	}
	tt.MoveTo(ui.Point{X: 40, Y: 40})
	tt.Press(ui.Point{X: 40, Y: 40}, 0)
	tt.MoveTo(ui.Point{X: 60, Y: 60})
	tt.MoveTo(ui.Point{X: 240, Y: 180})
	tt.Release(ui.Point{X: 240, Y: 180})
	if sel, ok := sess.Selection(); !ok || sel.Width < 150 {
		t.Fatalf("等待画面期间应可框选: %+v %v", sel, ok)
	}

	if err := freeze(); err != nil {
		t.Fatal(err)
	}
	st.FrameArrived()
	tt.Frame()
	if picked != "#20C040" {
		t.Fatalf("定格后应补上等待期间的取色，实际 %q", picked)
	}
	// 选区内部不受暗遮罩影响，应还原冻结画面的原始颜色。
	got := color.NRGBAModel.Convert(tt.Image().At(140, 110)).(color.NRGBA)
	if got != (color.NRGBA{R: 0x20, G: 0xC0, B: 0x40, A: 0xFF}) {
		t.Fatalf("选区内应显示冻结画面原色，实际 %v", got)
	}
	if n := len(tt.Untracked()); n != 0 {
		t.Fatalf("存在 %d 处未跟踪的信号读取: %v", n, tt.Untracked())
	}
}
