package storage

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/**
 * BenchmarkSearch10k 在 10,000 条记录上度量全文检索延迟。
 * 额外上报 p99_ms 与 max_ms，因为 50 ms 红线约束的是用户感知的最差体验，平均值无法反映。
 */
func BenchmarkSearch10k(b *testing.B) {
	ctx := context.Background()
	store, err := Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	defer store.Close()
	now := time.Now()
	items := make([]*domain.ClipItem, 10000)
	for i := range items {
		at := now.Add(-time.Duration(i) * time.Second)
		items[i] = &domain.ClipItem{
			ContentType: domain.ContentTypeText, Title: fmt.Sprintf("记录 %05d", i),
			ContentText: fmt.Sprintf("第 %d 条：离线识别与剪贴板隐私策略 func HandlePasteboard%d() error", i, i),
			ContentHash: strconv.Itoa(i), SourceType: domain.SourceTypeSystemCopy, CreatedAt: at, LastCopiedAt: at,
		}
	}
	items[8888].ContentText = "饕餮架构评审"
	if err := store.Clips().CreateBatch(ctx, items); err != nil {
		b.Fatal(err)
	}

	for _, bc := range []struct{ name, keyword string }{
		{"中文短语全量命中", "剪贴板隐私"},
		{"英文前缀全量命中", "HandlePasteboard"},
		{"中英混合", "HandlePasteboard 离线识别"},
		{"稀有单字", "饕"},
		{"无命中", "不存在的关键词"},
	} {
		b.Run(bc.name, func(b *testing.B) {
			var samples []time.Duration
			for b.Loop() {
				start := time.Now()
				if _, err := store.Clips().Search(ctx, domain.SearchQuery{Keyword: bc.keyword}); err != nil {
					b.Fatal(err)
				}
				samples = append(samples, time.Since(start))
			}
			slices.Sort(samples)
			b.ReportMetric(float64(samples[len(samples)*99/100].Microseconds())/1000, "p99_ms")
			b.ReportMetric(float64(samples[len(samples)-1].Microseconds())/1000, "max_ms")
		})
	}
}
