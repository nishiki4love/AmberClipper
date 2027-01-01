package maccapture

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/egoist/mygo/native"
)

/** stripCapturer 模拟原生侧暂存画面，第 y 行全部填充字节 y%251，便于校验拼接位置。 */
type stripCapturer struct {
	*FakeCapturer
	width, height int
	calls         int
	failAt        int
	released      []int64
}

func (c *stripCapturer) CaptureDisplayFrame(context.Context, string) (CapturedDisplay, error) {
	return CapturedDisplay{
		Display: DisplayInfo{DisplayID: "1", PixelWidth: c.width, PixelHeight: c.height},
		Stride:  c.width * 4, FrameToken: 7,
	}, nil
}

func (c *stripCapturer) CopyFrameRows(token int64, first int, into *native.Buffer) (int, error) {
	c.calls++
	if token != 7 || c.calls == c.failAt {
		return 0, ErrInvalidArgument
	}
	stride := c.width * 4
	rows := min(into.Len()/stride, c.height-first)
	for y := range rows {
		row := into.Bytes()[y*stride : (y+1)*stride]
		for i := range row {
			row[i] = byte((first + y) % 251)
		}
	}
	return rows, nil
}

func (c *stripCapturer) ReleaseFrame(token int64) { c.released = append(c.released, token) }

/**
 * TestCaptureFrameAssemblesStrips 验证分条读取能还原整帧，并且成功或失败都释放原生暂存画面。
 */
func TestCaptureFrameAssemblesStrips(t *testing.T) {
	c := &stripCapturer{FakeCapturer: NewFakeCapturer(), width: 1600, height: 1000}
	frame, err := CaptureFrame(context.Background(), c, "1")
	if err != nil {
		t.Fatal(err)
	}
	if c.calls < 2 || len(frame.ImageRGBA) != 1600*4*1000 || frame.FrameToken != 0 || len(c.released) != 1 {
		t.Fatalf("分条读取异常: calls=%d len=%d token=%d released=%v", c.calls, len(frame.ImageRGBA), frame.FrameToken, c.released)
	}
	for y := range 1000 {
		if row := frame.ImageRGBA[y*6400 : (y+1)*6400]; !bytes.Equal(row, bytes.Repeat([]byte{byte(y % 251)}, 6400)) {
			t.Fatalf("第 %d 行错位", y)
		}
	}

	failing := &stripCapturer{FakeCapturer: NewFakeCapturer(), width: 1600, height: 1000, failAt: 2}
	if _, err := CaptureFrame(context.Background(), failing, "1"); !errors.Is(err, ErrInvalidArgument) || len(failing.released) != 1 {
		t.Fatalf("读取中断时应返回错误并释放画面: err=%v released=%v", err, failing.released)
	}
}
