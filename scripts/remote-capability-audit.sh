#!/usr/bin/env bash
# Remote chat capability audit — read-only except for build/ generated files.
#
# Judgement rules (the report may only repeat what this script observed):
#   支持        = the UI has an entry, no chatIsRemote disable/hide branch, and
#                 a test exercised the remote path.
#   不支持      = there is an explicit remote message, or a hidden/disabled
#                 branch, or the remote path has no implementation to call.
#   需 host 验证 = the capability exists but depends on protocol support or a
#                 live paired host's state; only a real host can prove it.
#   "没搜到" is never 支持: absence from a search is not evidence of support.
#
# The test drives real localChatSession / remoteChatSession objects, Caps(),
# Commands(), production getters and rendered frames. It never dials a paired
# host and never touches the app data directory (t.TempDir only). The static
# section below is a second, independent read of this worktree.
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
cd "$ROOT"
mkdir -p build

TMP=$(mktemp -d "${TMPDIR:-/tmp}/jijm-remote-audit.XXXXXX")
trap 'rm -rf "$TMP"' EXIT

LOG="$TMP/test.log"
ROWS="$TMP/audit.tsv"
TABLE="$TMP/table.md"
MD="build/remote-capability-audit.md"

if ! go test ./internal/app -run TestRemoteCapabilityAudit -v -count=1 >"$LOG" 2>&1; then
  cat "$LOG"
  echo "remote capability audit: go test failed" >&2
  exit 1
fi
cp "$LOG" build/remote-capability-audit-test.log

grep -a $'^AUDIT\t' "$LOG" >"$ROWS" || true
if [ ! -s "$ROWS" ]; then
  cat "$LOG"
  echo "remote capability audit: the test printed no AUDIT rows" >&2
  exit 1
fi

# Fail closed on a malformed row instead of silently printing a partial table.
awk -F '\t' '
  $1 != "AUDIT" || NF != 6 { printf "malformed AUDIT row: %s\n", $0 > "/dev/stderr"; bad=1 }
  $4 != "supported" && $4 != "unsupported" && $4 != "needs-host" { printf "bad local status: %s\n", $0 > "/dev/stderr"; bad=1 }
  $5 != "supported" && $5 != "unsupported" && $5 != "needs-host" { printf "bad remote status: %s\n", $0 > "/dev/stderr"; bad=1 }
  END { exit bad ? 1 : 0 }
' "$ROWS"

{
  echo "| 功能 | 本地支持 | 远端支持 | 证据 |"
  echo "| --- | --- | --- | --- |"
  awk -F '\t' '
    function zh(v) {
      if (v == "supported") return "支持"
      if (v == "unsupported") return "不支持"
      if (v == "needs-host") return "需 host 验证"
      return v
    }
    {
      evidence = $6
      gsub(/\|/, "\\|", evidence)
      printf "| %s | %s | %s | %s |\n", $3, zh($4), zh($5), evidence
    }
  ' "$ROWS"
} >"$TABLE"

UNSUPPORTED=$(awk -F '\t' '$5 == "unsupported" { n++ } END { print n + 0 }' "$ROWS")
NEEDS=$(awk -F '\t' '$5 == "needs-host" { n++ } END { print n + 0 }' "$ROWS")
SUPPORTED=$(awk -F '\t' '$5 == "supported" { n++ } END { print n + 0 }' "$ROWS")
TOTAL=$(awk 'END { print NR + 0 }' "$ROWS")

# Static cross-evidence: every chatIsRemote( call site in the worktree.
FILES=$(git ls-files --cached --others --exclude-standard '*.go')
CALLS="$TMP/chatisremote.txt"
TEXTS="$TMP/remote-texts.txt"

# shellcheck disable=SC2086
awk '
  function fname(s,   x) {
    x = s
    sub(/^func[ \t]+/, "", x)
    if (x ~ /^\(/) sub(/^\([^)]*\)[ \t]*/, "", x)
    sub(/[ \t]*\(.*/, "", x)
    return x
  }
  FNR == 1 { fn = "" }
  /^func[ \t]/ { fn = fname($0) }
  !/^func / && /chatIsRemote\(/ { printf "%s:%d\t%s\t%s\n", FILENAME, FNR, fn, $0 }
' $FILES >"$CALLS"

# Remote-related "unsupported" wording. A hit is remote-related when the line
# names remote/host/pairing, or when its enclosing function calls chatIsRemote.
# shellcheck disable=SC2086
awk '
  function fname(s,   x) {
    x = s
    sub(/^func[ \t]+/, "", x)
    if (x ~ /^\(/) sub(/^\([^)]*\)[ \t]*/, "", x)
    sub(/[ \t]*\(.*/, "", x)
    return x
  }
  function emit(   i) {
    for (i = 1; i <= n; i++) {
      if (fnRemote || lines[i] ~ /(远端|远程|配对|host|remote)/)
        printf "%s:%d\t%s\t%s\n", file, nums[i], fn, lines[i]
    }
    n = 0
  }
  FNR == 1 {
    if (NR > 1) emit()
    file = FILENAME
    fn = ""
    fnRemote = 0
  }
  /^func[ \t]/ {
    emit()
    fn = fname($0)
    fnRemote = 0
  }
  {
    if ($0 ~ /chatIsRemote\(/) fnRemote = 1
    if ($0 ~ /暂不支持|暂未支持|不支持/) {
      n++
      nums[n] = FNR
      lines[n] = $0
    }
  }
  END { emit() }
' $FILES >"$TEXTS"

{
  echo "# 远端 chat 能力审计"
  echo
  echo "- 运行命令：\`bash scripts/remote-capability-audit.sh\`"
  echo "- 测试：\`go test ./internal/app -run TestRemoteCapabilityAudit -v -count=1\`"
  echo "- 原始测试输出：\`build/remote-capability-audit-test.log\`"
  echo "- 行数：${TOTAL}；远端支持 ${SUPPORTED} / 远端不支持 ${UNSUPPORTED} / 需 host 验证 ${NEEDS}"
  echo
  echo "## 能力清单"
  echo
  cat "$TABLE"
  echo
  echo "## 静态交叉证据：chatIsRemote( 调用点"
  echo
  echo '```text'
  cat "$CALLS"
  echo '```'
  echo
  echo "## 静态交叉证据：远端相关的不支持文案"
  echo
  echo '```text'
  cat "$TEXTS"
  echo '```'
  echo
  echo "## 判定规则"
  echo
  echo "- 支持：UI 有入口，且无 chatIsRemote 禁用/隐藏分支，且测试实际覆盖远端路径。"
  echo "- 不支持：存在明确的远端提示文案，或隐藏/禁用分支，或代码中没有可供远端调用的实现。"
  echo "- 需 host 验证：能力存在，但依赖协议能力或真实配对 host 的状态；只有 live host 能证明。"
  echo "- “没搜到”不等于支持；静态扫描只作交叉证据，不替代测试。"
} >"$MD"

cat "$TABLE"
printf '\n远端不支持 %s 项 / 需 host 验证 %s 项\n' "$UNSUPPORTED" "$NEEDS"
