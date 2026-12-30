#!/bin/sh
set -eu

root=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root"

export PATH="/opt/homebrew/bin:/usr/local/go/bin:${HOME}/go/bin:${PATH}"

cmd=${1:-baseline}
if [ $# -gt 0 ]; then
  shift
fi

base_dir=".cache/verify/baseline"

run_copy() {
  python3 scripts/copy-audit.py "$@"
}

run_vet() {
  echo "=== mygo vet ./internal/ui ==="
  ui_out=$(./.cache/bin/mygo vet ./internal/ui 2>&1 || true)
  printf '%s\n' "$ui_out" | head -n 40
  ui_count=$(printf '%s\n' "$ui_out" | grep -c '^/' || true)
  echo "ui diagnostics: $ui_count"

  echo "=== mygo vet ./internal/app ==="
  app_out=$(./.cache/bin/mygo vet ./internal/app 2>&1 || true)
  app_count=$(printf '%s\n' "$app_out" | grep -c '^/' || true)
  echo "app diagnostics: $app_count"
  printf '%s\n' "$app_out" | grep '^/' | sed -E 's/^[^:]+:[0-9]+:[0-9]+: //' | sed -E 's/:.*//' | sort | uniq -c | sort -rn | head -n 10 || true

  echo "=== archcheck ./... ==="
  arch_out=$(./.cache/bin/archcheck ./... 2>&1 || true)
  arch_count=$(printf '%s\n' "$arch_out" | grep -c '^/' || true)
  echo "archcheck diagnostics: $arch_count"
  printf '%s\n' "$arch_out" | head -n 30

  echo "=== spacing-audit.py ==="
  python3 scripts/spacing-audit.py

  echo "=== dupfuncs.py (top 25) ==="
  python3 scripts/dupfuncs.py | head -n 25
}

run_responsive() {
  go test -v -count=1 -run 'TestVerifyResponsive' ./internal/app
}

run_perf() {
  go test -v -count=1 -run 'TestVerifyReactiveHygiene|TestVerifyWorkBudgets' ./internal/app
  go test -run=^$ -bench='BenchmarkViewFrame|BenchmarkGit' -benchmem -count=1 -benchtime=300ms ./internal/app
}

run_damage() {
  MYGO_CHECK_DAMAGE=1 go test -v -count=1 -run 'TestVerifyDamageClean|TestWorkbenchHistory' ./internal/app
}

run_race() {
  echo "Running targeted race tests (full repo race suite: make test-race)"
  go test -race -count=1 -run 'TestVerify|TestWorkbenchHistory|TestMobileMode' ./internal/app
}

run_shots() {
  JIJM_VERIFY_SHOTS=1 go test -v -count=1 -run 'TestVerifyResponsiveMatrix' ./internal/app
}

case "$cmd" in
  copy)
    run_copy "$@"
    ;;
  vet)
    run_vet
    ;;
  responsive)
    run_responsive
    ;;
  perf)
    run_perf
    ;;
  damage)
    run_damage
    ;;
  race)
    run_race
    ;;
  shots)
    run_shots
    ;;
  baseline)
    mkdir -p "$base_dir"
    run_copy --save "$base_dir/copy.json" | tee "$base_dir/copy.log"
    run_vet 2>&1 | tee "$base_dir/vet.log"
    run_responsive 2>&1 | tee "$base_dir/responsive.log"
    run_perf 2>&1 | tee "$base_dir/perf.log"
    run_damage 2>&1 | tee "$base_dir/damage.log"
    run_shots 2>&1 | tee "$base_dir/shots.log"
    echo "=== baseline summary ==="
    ls -lh "$base_dir"
    shot_count=$(find .cache/verify/shots -name '*.png' 2>/dev/null | wc -l | tr -d ' ')
    echo "screenshots written: $shot_count (.cache/verify/shots)"
    ;;
  *)
    echo "usage: $0 {copy|vet|responsive|perf|damage|race|shots|baseline} [args...]" >&2
    exit 2
    ;;
esac
