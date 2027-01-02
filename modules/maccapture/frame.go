package maccapture

import (
	"context"
	"fmt"
	"sync"

	"github.com/egoist/mygo/native"
)

/** frameStripBytes 为分条搬运缓冲的大小，5K 屏单行约 20 KB，每条可容纳上百行。 */
const frameStripBytes = 2 << 20

/** strip 为进程内复用的搬运缓冲；截图同一时刻只有一次，串行使用即可。 */
var strip struct {
	sync.Mutex
	buf *native.Buffer
}

/**
 * CaptureFrame 抓取目标显示器并返回像素完整的冻结帧。
 * 整张画面若一次性穿过桥接层，会在系统分配器中留下多份 30 MB 缓冲且归还时机不可控，
 * 因此原生侧只暂存画面，由这里复用一块小缓冲逐条读入 Go 内存。
 * @param ctx 支持取消与超时的上下文。
 * @param c 原生或模拟捕获器；已自带像素的结果原样返回。
 * @param displayID 目标显示器 ID。
 * @returns 可直接解码的冻结帧。
 */
func CaptureFrame(ctx context.Context, c Capturer, displayID string) (CapturedDisplay, error) {
	frame, err := c.CaptureDisplayFrame(ctx, displayID)
	if err != nil || frame.FrameToken == 0 {
		return frame, err
	}
	defer c.ReleaseFrame(frame.FrameToken)

	strip.Lock()
	defer strip.Unlock()
	height := frame.Display.PixelHeight
	if size := max(frameStripBytes, frame.Stride); strip.buf.Len() < size {
		strip.buf = native.NewBuffer(size)
	}
	frame.ImageRGBA = make([]byte, frame.Stride*height)
	for row := 0; row < height; {
		if err := ctx.Err(); err != nil {
			return CapturedDisplay{}, err
		}
		n, err := c.CopyFrameRows(frame.FrameToken, row, strip.buf)
		if err != nil {
			return CapturedDisplay{}, err
		}
		if n <= 0 || row+n > height {
			return CapturedDisplay{}, fmt.Errorf("%w: 读取画面第 %d 行时返回 %d 行", ErrCaptureFailed, row, n)
		}
		copy(frame.ImageRGBA[row*frame.Stride:], strip.buf.Bytes()[:n*frame.Stride])
		row += n
	}
	frame.FrameToken = 0
	return frame, nil
}
