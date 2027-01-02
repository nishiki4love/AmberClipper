#!/bin/bash
# AmberClipper 性能实测：FTS5 基准 + 真实窗口首帧耗时 + 静默内存与空闲 CPU。
# 用法：scripts/perf-probe.sh [空闲采样秒数，默认 60]
# 环境变量：AMBER_PERF_GAP=两次截图的间隔秒数（默认 30，模拟零散使用）；AMBER_PERF_VERBOSE=1 打印内存分类。
# 结果字段（毫秒）：overlay 遮罩首帧，freeze 画面定格，panel_cold 无预热冷呼出，panel_warm 热呼出，
# cursor_list_cold 极速列表首次呼出。首个样本即启动后的第一次；-1 表示窗口被遮挡或超时，系统未绘制。
# 运行期间会短暂弹出主面板与截图遮罩；数据写入临时目录，结束后自动清理。
set -euo pipefail
cd "$(dirname "$0")/.."
idle="${1:-60}"
work="$(mktemp -d "${TMPDIR:-/tmp}/amber-perf.XXXXXX")"
pid=""
cleanup() {
  [ -n "$pid" ] && kill "$pid" 2>/dev/null || true
  rm -rf "$work"
}
trap cleanup EXIT

echo "== FTS5 10,000 条检索 =="
go test ./internal/storage -run '^$' -bench 'BenchmarkSearch10k' -benchtime 200x

echo "== 真实窗口实测（10,000 条历史） =="
go build -tags "perf mygo_noinspector" -ldflags "-s -w" -o "$work/probe" .
export AMBER_PERF_DATA="$work/data" AMBER_PERF_IDLE="$idle" AMBER_PERF_GAP="${AMBER_PERF_GAP:-30}"
AMBER_PERF_SEED=1 "$work/probe"
"$work/probe" >"$work/out.log" 2>"$work/err.log" &
pid=$!

wait_for() {
  for _ in $(seq 1 1800); do
    grep -q "^$1" "$work/out.log" && return 0
    kill -0 "$pid" 2>/dev/null || { cat "$work/err.log"; echo "探针提前退出"; exit 1; }
    sleep 0.2
  done
  echo "等待 $1 超时"; exit 1
}
# 累计 CPU 秒数（ps 输出形如 分:秒.百分秒）。
cpu_seconds() { ps -o time= -p "$pid" | awk -F: '{s=0; for(i=1;i<=NF;i++) s=s*60+$i; printf "%.2f", s}'; }
memory() {
  echo "$1 常驻内存 RSS: $(ps -o rss= -p "$pid" | awk '{printf "%.1f MB", $1/1024}')"
  echo "$1 物理占用（活动监视器“内存”口径）: $(footprint -p "$pid" 2>/dev/null | awk '/phys_footprint:/ {print $2, $3; exit}')"
  [ -z "${AMBER_PERF_VERBOSE:-}" ] || footprint -p "$pid" | sed -n '5,20p'
}

wait_for IDLE_BEGIN
c0="$(cpu_seconds)"; t0="$(date +%s)"
wait_for IDLE_END
c1="$(cpu_seconds)"; t1="$(date +%s)"
echo "空闲 CPU: $(echo "$c0 $c1 $t0 $t1" | awk '{printf "%.3f%%（%d 秒内累计 %.2f 秒）", ($2-$1)/($4-$3)*100, $4-$3, $2-$1}')"
memory "静默驻留"
wait_for AFTER_USE
memory "连续截图 10 次并呼出面板后"
wait_for RESULT
grep "^RESULT" "$work/out.log" | sed 's/^RESULT //'
wait "$pid" || true
pid=""
