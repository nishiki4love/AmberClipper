//go:build race

package storage

/** raceEnabled 表示本次测试带竞态检测器。此时耗时被放大数十倍，不反映真实性能，耗时上限不适用。 */
const raceEnabled = true
