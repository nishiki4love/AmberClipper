package syncengine

import (
	"context"
	"time"
)

/**
 * Clock 抽象时间来源，配对窗口、退避与定时同步都经由它，测试无需真实等待。
 */
type Clock interface {
	Now() time.Time
	/** NewTimer 返回到期通道与停止函数。 */
	NewTimer(d time.Duration) (<-chan time.Time, func())
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

func (systemClock) NewTimer(d time.Duration) (<-chan time.Time, func()) {
	t := time.NewTimer(d)
	return t.C, func() { t.Stop() }
}

/**
 * sleep 等待 d 或 ctx 结束。
 */
func sleep(ctx context.Context, clock Clock, d time.Duration) error {
	c, stop := clock.NewTimer(d)
	defer stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c:
		return nil
	}
}
