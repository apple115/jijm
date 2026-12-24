#!/usr/bin/env bash
# Reproducible run for the workspace merge algebra model (Z3).
#
# Runs, in order:
#   1. z3 on MergeAlgebra.smt2: every law query must print unsat. Each query
#      asserts the negation of a law over free symbolic constants, so unsat
#      means the law holds for all values of those sorts (unbounded, not
#      sampled).
#   2. mutation checks: three deliberately broken copies under mktemp -d;
#      each must flip its targeted law query from unsat to sat, proving the
#      law encoding is not vacuous.
#
# Requires z3 (command -v z3 first; falls back to /opt/homebrew/bin/z3 on
# macOS). When z3 is not available this prints "skipped (no z3 on PATH)" and
# exits 0. The documented skip probe is:
#   env PATH=/usr/bin:/bin bash docs/formal/merge-algebra/run.sh
# That minimal PATH is treated as the no-z3 probe even on machines where the
# Homebrew fallback exists.
#
# This machine's shell has dead proxy variables configured, so every z3
# invocation clears them. No files are written inside the repository: z3 only
# reads MergeAlgebra.smt2, and mutation copies live in a mktemp directory that
# is removed on exit.
set -euo pipefail

dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$dir"

if command -v z3 >/dev/null 2>&1; then
    Z3="$(command -v z3)"
elif [[ "${PATH:-}" != "/usr/bin:/bin" && -x /opt/homebrew/bin/z3 ]]; then
    Z3=/opt/homebrew/bin/z3
else
    echo "merge-algebra proof: skipped (no z3 on PATH)"
    exit 0
fi

z3_run() {
    env -u http_proxy -u https_proxy -u HTTP_PROXY -u HTTPS_PROXY \
        -u all_proxy -u ALL_PROXY "$Z3" "$@"
}

LAWS=(
    L01_tombstone_absorbing
    L02_tombstone_stamp_rule
    L03_tombstone_deleted_stamp_keeps_destination
    L04_archive_newer_stamp_wins
    L05_archive_equal_stamp_both_nonempty_keeps_destination
    L06_archive_equal_stamp_one_zero_nonempty_wins
    L07_missing_vs_present
    L08_both_absent_fallback
    L09_commutativity_value_valid
    L10_commutativity_stamp_unconditional
    L11_idempotence
    L12_created_first_writer_wins
    L13_created_commutes_single_write
)

work="$(mktemp -d "${TMPDIR:-/tmp}/merge-algebra.XXXXXX")"
trap 'rm -rf "$work"' EXIT

first_step=1
step() {
    if [[ "$first_step" -eq 0 ]]; then
        echo
    fi
    first_step=0
    echo "================================================================"
    echo "== $*"
}

# run_check MODEL LOG RES: run z3, require exactly one result line per law,
# and store the result lines (sat/unsat/unknown) in RES.
run_check() {
    local model="$1" log="$2" res="$3" n
    if ! z3_run "$model" >"$log" 2>&1; then
        echo "!! z3 failed on $model:"
        cat "$log"
        return 1
    fi
    n=$(wc -l < "$log" | tr -d ' ')
    if [[ "$n" -ne "${#LAWS[@]}" ]]; then
        echo "!! expected ${#LAWS[@]} result lines, got $n:"
        cat "$log"
        return 1
    fi
    if grep -Ev '^(sat|unsat|unknown)$' "$log" >/dev/null; then
        echo "!! unexpected z3 output:"
        cat "$log"
        return 1
    fi
    cp "$log" "$res"
}

mutate() {
    local name="$1" expr="$2"
    cp MergeAlgebra.smt2 "$work/$name.smt2"
    perl -0pi -e "$expr" "$work/$name.smt2"
    if cmp -s MergeAlgebra.smt2 "$work/$name.smt2"; then
        echo "!! mutation $name did not change the model copy"
        return 1
    fi
}

expect_mutation() {
    local name="$1" target="$2"
    run_check "$work/$name.smt2" "$work/$name.log" "$work/$name.res"
    local tindex=0 i idx got failed
    for i in "${!LAWS[@]}"; do
        if [[ "${LAWS[$i]}" == "$target" ]]; then
            tindex=$((i + 1))
        fi
    done
    if [[ "$tindex" -eq 0 ]]; then
        echo "!! unknown target law $target"
        return 1
    fi
    got=$(sed -n "${tindex}p" "$work/$name.res")
    if [[ "$got" != "sat" ]]; then
        echo "!! mutation $name did not break $target (got $got)"
        nl -ba "$work/$name.res"
        return 1
    fi
    failed=""
    for i in "${!LAWS[@]}"; do
        idx=$((i + 1))
        if [[ "$(sed -n "${idx}p" "$work/$name.res")" == "sat" ]]; then
            failed="${failed}${LAWS[$i]} "
        fi
    done
    echo "   ok: $name breaks $target (sat); sat laws: ${failed% }"
}

step "z3 proof: MergeAlgebra.smt2 (${#LAWS[@]} laws, each must be unsat)"
run_check MergeAlgebra.smt2 "$work/main.log" "$work/main.res"
proof_ok=1
for i in "${!LAWS[@]}"; do
    idx=$((i + 1))
    got=$(sed -n "${idx}p" "$work/main.res")
    printf '   %-58s %s\n' "${LAWS[$i]}" "$got"
    if [[ "$got" != "unsat" ]]; then
        echo "!! law ${LAWS[$i]} is not proved (got $got)"
        proof_ok=0
    fi
done
if [[ "$proof_ok" -ne 1 ]]; then
    echo "!! proof failed"
    exit 1
fi

step "mutation checks (each broken copy must flip its target law to sat)"

mutate m1_equal_stamp_tie_dropped \
    's/\(and peerEmpty \(not localEmpty\)\)/false/'
expect_mutation m1_equal_stamp_tie_dropped \
    L06_archive_equal_stamp_one_zero_nonempty_wins

mutate m2_tombstone_merge_nonabsorbing \
    's/\(define-fun tombstone-merge-deleted \(\(dstDeleted Bool\) \(srcDeleted Bool\)\) Bool\n  \(or dstDeleted srcDeleted\)\)/(define-fun tombstone-merge-deleted ((dstDeleted Bool) (srcDeleted Bool)) Bool\n  (and dstDeleted srcDeleted))/'
expect_mutation m2_tombstone_merge_nonabsorbing \
    L01_tombstone_absorbing

mutate m3_non_lexicographic_stamp_compare \
    's/\(define-fun stamp-after \(\(a Stamp\) \(b Stamp\)\) Bool\n  \(or \(> \(stamp-ms a\) \(stamp-ms b\)\)\n      \(and \(= \(stamp-ms a\) \(stamp-ms b\)\)\n           \(or \(> \(stamp-counter a\) \(stamp-counter b\)\)\n               \(and \(= \(stamp-counter a\) \(stamp-counter b\)\)\n                    \(> \(stamp-device a\) \(stamp-device b\)\)\)\)\)\)\)/(define-fun stamp-after ((a Stamp) (b Stamp)) Bool\n  (> (stamp-ms a) (stamp-ms b)))/'
expect_mutation m3_non_lexicographic_stamp_compare \
    L10_commutativity_stamp_unconditional

step "done"
echo "all ${#LAWS[@]} laws are unsat over unconstrained symbolic inputs;"
echo "every mutation flipped its target law to sat."
