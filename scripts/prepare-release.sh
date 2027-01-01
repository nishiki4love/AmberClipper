#!/bin/bash
# 准备发版：决定版本号，更新 mygo.json，并在 CHANGELOG.md 写入本次更新日志。
# 用法：scripts/prepare-release.sh [版本号]
# 只修改这两个文件，不提交、不推送、不发布。标准输出只打印最终版本号，供工作流读取。
#
# 未指定版本号时：
#   - mygo.json 的版本还没发布过：直接使用，首次发版和重新准备都走这里。
#   - 已发布过：有不兼容改动升主版本（0.x 阶段升中间位），有 feat 升中间位，其余升末位。
# 是否发布过以 git 标签 v* 为准，草稿 Release 公开后才会产生标签。
set -euo pipefail
cd "$(dirname "$0")/.."

fail() { echo "错误：$*" >&2; exit 1; }
semver='^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'
# newer A B：A 的版本号高于 B 时成立。
newer() { [ "$1" != "$2" ] && [ "$(printf '%s\n%s\n' "$1" "$2" | sort -V | tail -n 1)" = "$1" ]; }

[ -f mygo.json ] || fail "找不到 mygo.json，请确认应用代码已合并到当前分支"
current="$(jq -er .version mygo.json)" || fail "mygo.json 缺少 version"
[[ "$current" =~ $semver ]] || fail "mygo.json 的版本号 $current 不符合 X.Y.Z 格式"

latest="$(git tag --list 'v*' | sed 's/^v//' | grep -E "$semver" | sort -V | tail -n 1 || true)"
range="HEAD"
[ -z "$latest" ] || range="v$latest..HEAD"
subjects="$(git log --no-merges --reverse --format=%s "$range")"
[ -n "$subjects" ] || fail "v$latest 之后没有新提交，无需发版"

requested="${1:-}"
if [ -n "$requested" ]; then
  version="${requested#v}"
  [[ "$version" =~ $semver ]] || fail "版本号 $version 不符合 X.Y.Z 格式"
  [ -z "$latest" ] || newer "$version" "$latest" || fail "版本号 $version 必须高于已发布的 $latest"
elif [ -z "$latest" ] || newer "$current" "$latest"; then
  version="$current"
else
  IFS=. read -r major minor patch <<<"$latest"
  messages="$(git log --no-merges --format=%B "$range")"
  if grep -qE '^BREAKING CHANGE: |^[a-z]+(\([^)]*\))?!(:|：)' <<<"$messages"; then
    if [ "$major" -eq 0 ]; then version="0.$((minor + 1)).0"; else version="$((major + 1)).0.0"; fi
  elif grep -qE '^feat(\([^)]*\))?(:|：)' <<<"$subjects"; then
    version="$major.$((minor + 1)).0"
  else
    version="$major.$minor.$((patch + 1))"
  fi
fi

# 按行替换以保留 mygo.json 的原有排版，再确认除版本号外没有其他变化。
expected="$(jq -S --arg v "$version" '.version = $v' mygo.json)"
work="$(mktemp -d "${TMPDIR:-/tmp}/amber-release.XXXXXX")"
trap 'rm -rf "$work"' EXIT
sed -E "s/^([[:space:]]*\"version\"[[:space:]]*:[[:space:]]*\")[^\"]*\"/\1$version\"/" mygo.json >"$work/mygo.json"
[ "$(jq -S . "$work/mygo.json")" = "$expected" ] || fail "无法安全更新 mygo.json 的版本号，请手动修改"

# group 提交类型 标题：把该类提交整理成一组更新条目，没有则不输出。
group() {
  local lines
  lines="$(sed -nE "s/^$1(\([^)]*\))?!?(:|：) *(.+)$/- \3/p" <<<"$subjects" | awk '!seen[$0]++')"
  [ -z "$lines" ] || printf '### %s\n\n%s\n\n' "$2" "$lines"
}
notes="$(group feat 新功能; group fix 修复; group perf 性能优化)"
[ -n "$notes" ] || notes="- 例行维护更新。"

# 标题沿用 MyGo 更新器能识别的格式。同版本的旧条目会被重新生成的内容替换。
[ -f CHANGELOG.md ] || printf '# 更新日志\n\n' >CHANGELOG.md
{
  awk '/^## /{exit} {print}' CHANGELOG.md
  printf '## [%s] - %s\n\n%s\n\n' "$version" "$(TZ=Asia/Shanghai date +%F)" "$notes"
  awk -v title="## [$version]" '/^## /{started=1; skip=(index($0, title)==1)} started && !skip' CHANGELOG.md
} >"$work/CHANGELOG.md"

cat "$work/mygo.json" >mygo.json
cat "$work/CHANGELOG.md" >CHANGELOG.md
echo "上次发布：${latest:-无}，本次版本：$version" >&2
echo "$version"
