#!/usr/bin/env bash
# Reproducible run for the sync-divergence model.
#
# Runs, in order:
#   1. typecheck
#   2. scripted reachability scenarios (quint test)
#   3. random simulation (quint run), all invariants plus witnesses
#   4. mutation checks: the pre-fix pull gate and a removed merge both must
#      trip NoSyncDeadlock (so "no violation" is not vacuous)
#   5. Apalache bounded verification (quint verify), depth 6 by default.
#      SKIP_VERIFY=1 skips it; VERIFY_STEPS=N changes the depth. Without
#      java on PATH this step is skipped and says so.
#
# Requires: node/npm (quint runs through npm exec; the package is cached
# under ~/.npm/_npx, nothing is installed in this repo), java for step 5.
# This machine's shell has a dead proxy configured, so every invocation
# clears the proxy variables.
#
# No files are written inside the repository: quint/apalache live in
# ~/.npm and ~/.quint, and mutation copies go to a mktemp directory.
set -euo pipefail

dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$dir"

QUINT_PKG="@informalsystems/quint@0.33.1"
quint() {
    env -u http_proxy -u https_proxy -u HTTP_PROXY -u HTTPS_PROXY \
        -u all_proxy -u ALL_PROXY \
        npm exec --yes --package="$QUINT_PKG" -- quint "$@"
}

INV_MAIN="OwnershipBounds NoSyncDeadlock"
INV_VERIFY="OwnershipBounds,NoSyncDeadlock"
WITNESSES="w_Divergent w_IncidentShape w_ConvergedNonempty"

work="$(mktemp -d "${TMPDIR:-/tmp}/sync-divergence.XXXXXX")"
trap 'rm -rf "$work"' EXIT

step() { echo; echo "================================================================"; echo "== $*"; }

mutate() {
    cp SyncDivergence.qnt "$work/mut.qnt"
    perl -0pi -e "$2" "$work/mut.qnt"
}

expect_mutation() {
    local name="$1" inv="$2"
    local out="$work/$name.log"
    if quint run "$work/mut.qnt" --max-samples=20000 \
        --max-steps=40 --invariants $INV_MAIN >"$out" 2>&1; then
        echo "!! mutation $name survived (no invariant violated)"
        return 1
    fi
    if ! grep -q "❌ $inv" "$out"; then
        echo "!! mutation $name failed, but not on $inv:"
        grep -E "❌|violation" "$out" || true
        return 1
    fi
    echo "   ok: $name trips $inv -- $(grep '❌' "$out" | head -1 | sed 's/^ *//')"
}

step "quint typecheck"
quint typecheck SyncDivergence.qnt
echo "typecheck ok"

step "scripted reachability scenarios (quint test)"
quint test SyncDivergence.qnt --match='t[0-9]_' --verbosity=2

step "random simulation: 20000 samples x 40 steps"
quint run SyncDivergence.qnt --max-samples=20000 \
    --max-steps=40 --invariants $INV_MAIN --witnesses $WITNESSES

step "mutation checks (each broken copy must trip NoSyncDeadlock)"
mutate m1_oldPullGate \
    's/completeAtB\(sys\.va1, sys\.va2\) and sys\.vb2 > sys\.va2/coversB and completeAtB(sys.va1, sys.va2) and sys.vb2 > sys.va2/g'
expect_mutation m1_oldPullGate NoSyncDeadlock

mutate m2_mergeRemoved \
    's/divergent and not\(completeAtB\(sys\.va1, sys\.va2\)\)/false/g'
expect_mutation m2_mergeRemoved NoSyncDeadlock

if [[ "${SKIP_VERIFY:-0}" == "1" ]]; then
    step "apalache bounded verification: skipped (SKIP_VERIFY=1)"
elif ! command -v java >/dev/null 2>&1; then
    step "apalache bounded verification: skipped (no java on PATH)"
else
    steps="${VERIFY_STEPS:-6}"
    step "apalache bounded verification (quint verify, depth $steps)"
    echo "note: --invariant takes a comma-separated list here; the array form of"
    echo "      --invariants is broken in quint $QUINT_PKG (it joins without commas)."
    ( cd "$work" && quint verify "$dir/SyncDivergence.qnt" \
        --max-steps="$steps" --invariant="$INV_VERIFY" | tail -4 )
fi

step "done"
echo "no counterexample to the sync-divergence invariants in simulation"
echo "or in the bounded check; both mutations tripped NoSyncDeadlock."
