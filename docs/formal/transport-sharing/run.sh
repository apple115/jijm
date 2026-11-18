#!/usr/bin/env bash
# Reproducible run for the transport-sharing model.
#
# Runs, in order:
#   1. typecheck
#   2. scripted reachability scenarios (quint test)
#   3. random simulation of the direct and relay modules, all I1..I8
#      invariants plus witnesses
#   4. the three "expectation probes" that are *supposed* to fail (they are how
#      the findings in README.md show up as counterexample traces)
#   5. mutation checks: six deliberately broken copies under $TMPDIR, each must
#      trip the invariant it targets (so "no violation" is not vacuous)
#   6. Apalache bounded verification (quint verify), depth 6 by default.
#      SKIP_VERIFY=1 skips it; VERIFY_STEPS=N changes the depth.
#
# Requires: node/npm (quint runs through npm exec; the package is cached under
# ~/.npm/_npx, nothing is installed in this repo), java for step 6.
# This machine's shell has a dead proxy configured, so every invocation clears
# the proxy variables.
#
# No files are written inside the repository: quint/apalache live in ~/.npm and
# ~/.quint, and mutation copies plus traces go to a mktemp directory.
set -euo pipefail

dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$dir"

QUINT_PKG="@informalsystems/quint@0.33.1"
quint() {
    env -u http_proxy -u https_proxy -u HTTP_PROXY -u HTTPS_PROXY \
        -u all_proxy -u ALL_PROXY \
        npm exec --yes --package="$QUINT_PKG" -- quint "$@"
}

INV_MAIN="I1_SingleLiveTransport I1_NoTransportReuse I1_PublishedIsLive \
I1_DirectAttachLive I1_StreamCap I2_LiveCarrier I3_HostConnectedImpliesSyncOnline \
I3_ChatOnlineNeedsCarrier I4_ProjectionCurrent I4_ProjectionWatched \
I4_ProjectionNotFuture I5_SlotCap I5_GroupOneSlot I5_NoSlotLeak \
I5_SocketsMatchClients I6_SingleClose I6_LiveClientNotClosed \
I6_NoDeliveryAfterClose I6_LinkClosedOffline I6_SendLockImpliesInflight \
I7_ElapsedWithinBudget I7_ExpiredOnlyAtBudget I8_OneWorkerDial \
I8_NoDialDuringBackoff I8_OneChatDial"

INV_VERIFY="I1_SingleLiveTransport,I1_NoTransportReuse,I1_PublishedIsLive,\
I1_DirectAttachLive,I1_StreamCap,I2_LiveCarrier,I3_HostConnectedImpliesSyncOnline,\
I3_ChatOnlineNeedsCarrier,I4_ProjectionCurrent,I4_ProjectionWatched,\
I4_ProjectionNotFuture,I5_SlotCap,I5_GroupOneSlot,I5_NoSlotLeak,\
I5_SocketsMatchClients,I6_SingleClose,I6_LiveClientNotClosed,\
I6_NoDeliveryAfterClose,I6_LinkClosedOffline,I6_SendLockImpliesInflight,\
I7_ElapsedWithinBudget,I7_ExpiredOnlyAtBudget,I8_OneWorkerDial,\
I8_NoDialDuringBackoff,I8_OneChatDial"

WITNESSES="w_BothOnline w_SharedOneConn w_TwoCarriers w_BothInFlight \
w_ChatDoneWhileSyncInflight w_SyncExpired w_ChatDone w_AfterBreakBothOffline \
w_StaleEventDropped w_StaleOpenDropped w_ProjectionInstalled \
w_TwoSocketsOneSlot w_GroupedJoinAtCap w_RelayRefused w_SyncSurvivesChatClose \
w_ChatSurvivedRetire w_RetireKilledChat"

work="$(mktemp -d "${TMPDIR:-/tmp}/transport-sharing.XXXXXX")"
trap 'rm -rf "$work"' EXIT

step() { echo; echo "================================================================"; echo "== $*"; }

# One compact line per state, decoded from the ITF trace quint writes.
cat >"$work/trace.jq" <<'JQ'
def big: if type == "object" and has("#bigint") then (.["#bigint"] | tonumber) else . end;
def bigs: map(big) | map(tostring);
def setof: if type == "object" and has("#set") then .["#set"] else [] end;
def mapof: .["#map"] | map({key: .[0], value: .[1]}) | from_entries;
.states[]
| .["#meta"].index as $i
| .["KEEP::sys"] as $s
| ($s.cls | mapof) as $c
| "  step \($i): w=\($s.w.phase)/dials=\($s.w.dials | big)/backoff=\($s.w.backoff | big)/pub=\($s.w.pub | big)/live=\($s.w.live | setof | bigs | join("+"))/retired=\($s.w.retired | setof | bigs | join("+")) connected=\($s.w.connected) carriers=\($s.net.carriers | setof | bigs | join("+"))"
+ "\n           sync: on=\($c.sync.online) carrier=\($c.sync.carrier | big) onT=\($c.sync.onT | big) gen=\($c.sync.gen | big) req=\($c.sync.req)/\($c.sync.elapsed | big) sd=\($c.sync.sd)"
+ "\n           chat: on=\($c.chat.online) carrier=\($c.chat.carrier | big) onT=\($c.chat.onT | big) gen=\($c.chat.gen | big) req=\($c.chat.req)/\($c.chat.elapsed | big) closes=\($c.chat.closes | big)"
+ "\n           link: phase=\($s.l.phase)/dials=\($s.l.dials | big)/backoff=\($s.l.backoff | big) closed=\($s.l.closed) watch=\($s.l.watch) proj=\($s.l.projChat)@\($s.l.projGen | big) pendingGen=\($s.l.pendingGen | big) staleDrops=\($s.l.staleDrops | big) staleOpens=\($s.l.staleOpens | big)"
+ "\n           relay: sockets=\($s.room.sockets | setof | join("+")) other=\($s.room.other | big) refused=\($s.room.refused | big) | probes: killedChat=\($s.w.retireKilledChat) survivedRetire=\($s.w.chatSurvivedRetire)"
JQ

# probe NAME MAIN INVARIANT: an expectation probe must be violated. Prints the
# decoded counterexample (last 8 states) and fails loudly if it instead holds.
probe() {
    local name="$1" main="$2" inv="$3"
    local itf="$work/$name.itf.json"
    local out="$work/$name.log"
    echo
    echo "-- probe $name on $main (expected: violation of $inv)"
    if quint run TransportSharing.qnt --main="$main" --max-samples=20000 \
        --max-steps=40 --invariant="$inv" >"$out" 2>&1; then
        echo "!! UNEXPECTED: $inv held; the finding in README.md no longer reproduces"
        return 1
    fi
    grep -E "violation|❌" "$out" || true
    quint run TransportSharing.qnt --main="$main" --max-samples=20000 \
        --max-steps=40 --invariant="$inv" --out-itf="$itf" >/dev/null 2>&1 || true
    if command -v jq >/dev/null 2>&1; then
        sed "s/KEEP::sys/$main::TransportSharing::sys/" "$work/trace.jq" >"$work/t.jq"
        echo "   counterexample (last 6 states):"
        jq -r -f "$work/t.jq" "$itf" | tail -n 30
    else
        echo "   (jq not found; see $out for the console trace)"
    fi
}

# mutation FILE SED-EXPR: apply one deliberate model bug to a scratch copy.
mutate() {
    cp TransportSharing.qnt "$work/mut.qnt"
    perl -0pi -e "$2" "$work/mut.qnt"
}

expect_mutation() {
    local name="$1" main="$2" inv="$3"
    local out="$work/$name.log"
    if quint run "$work/mut.qnt" --main="$main" --max-samples=20000 \
        --max-steps=40 --invariants $INV_MAIN >"$out" 2>&1; then
        echo "!! mutation $name survived (no invariant violated)"
        return 1
    fi
    if ! grep -q "$inv" "$out"; then
        echo "!! mutation $name failed, but not on $inv:"
        grep -E "❌|violation" "$out" || true
        return 1
    fi
    echo "   ok: $name trips $inv"
}

step "quint typecheck"
quint typecheck TransportSharing.qnt
echo "typecheck ok"

step "scripted reachability scenarios (quint test)"
quint test TransportSharing.qnt --main=DirectShare --match='i[0-9]_' --verbosity=2
quint test TransportSharing.qnt --main=RelayShare --match='i[0-9]_' --verbosity=2

step "random simulation: DirectShare, 20000 samples x 40 steps"
quint run TransportSharing.qnt --main=DirectShare --max-samples=20000 \
    --max-steps=40 --invariants $INV_MAIN --witnesses $WITNESSES

step "random simulation: RelayShare, 20000 samples x 40 steps"
quint run TransportSharing.qnt --main=RelayShare --max-samples=20000 \
    --max-steps=40 --invariants $INV_MAIN --witnesses $WITNESSES

step "expectation probes (findings): each must be violated"
probe i8_oneCarrier DirectShare Expect_OneCarrier
probe i2_syncRetireKeepsChat DirectShare Expect_SyncRetireKeepsChat
probe i3_retireOfflinesBoth RelayShare Expect_RetireOfflinesBoth

step "mutation checks (each broken copy must trip the invariant it targets)"
mutate m1_slotCapIgnored \
    's/def canJoinGroup: bool = not\(sys\.room\.sockets\.size\(\) == 0\) or slotCount < MAX_SLOTS/def canJoinGroup: bool = true/'
expect_mutation m1_slotCapIgnored RelayShare I5_SlotCap

mutate m2_slotPerSocket \
    's/def slotCount: int = sys\.room\.other \+ \(if \(sys\.room\.sockets\.size\(\) == 0\) 0 else 1\)/def slotCount: int = sys.room.other + sys.room.sockets.size()/'
expect_mutation m2_slotPerSocket RelayShare I5_GroupOneSlot

mutate m3_eventGenGuardRemoved \
    's/    and sys\.l\.evGen == sys\.cls\.get\("chat"\)\.gen\n//'
expect_mutation m3_eventGenGuardRemoved DirectShare I4_ProjectionCurrent

mutate m4_closedGuardRemoved \
    's/def eventMatches: bool =\n    not\(sys\.l\.closed\)\n    and /def eventMatches: bool =\n    /'
expect_mutation m4_closedGuardRemoved DirectShare I6_NoDeliveryAfterClose

mutate m5_siblingCarrierFreed \
    's/\.with\("net", if \(siblingShares\("chat"\)\) sys\.net else dropCarriers\(Set\(carOf\("chat"\)\)\)\)/.with("net", dropCarriers(Set(carOf("chat"))))/'
expect_mutation m5_siblingCarrierFreed DirectShare I2_LiveCarrier

mutate m6_dialsKeptAcrossRetire \
    's/\.with\("phase", "backoff"\)\.with\("dials", 0\)\n      \.with\("pub", 0\)/.with("phase", "backoff").with("dials", 1)\n      .with("pub", 0)/'
expect_mutation m6_dialsKeptAcrossRetire DirectShare I8_NoDialDuringBackoff

if [[ "${SKIP_VERIFY:-0}" == "1" ]]; then
    step "apalache bounded verification: skipped (SKIP_VERIFY=1)"
elif ! command -v java >/dev/null 2>&1; then
    step "apalache bounded verification: skipped (no java on PATH)"
else
    steps="${VERIFY_STEPS:-6}"
    step "apalache bounded verification (quint verify, depth $steps)"
    echo "note: --invariant takes a comma-separated list here; the array form of"
    echo "      --invariants is broken in quint $QUINT_PKG (it joins without commas)."
    # Apalache writes ./_apalache-out next to its working directory, so run it
    # from the scratch directory to keep the repository clean.
    for main in DirectShare RelayShare; do
        echo
        echo "-- quint verify $main --max-steps=$steps"
        ( cd "$work" && quint verify "$dir/TransportSharing.qnt" --main="$main" \
            --max-steps="$steps" --invariant="$INV_VERIFY" | tail -4 )
    done
fi

step "done"
echo "no counterexample to I1..I8 in simulation or in the bounded check;"
echo "the three expectation probes are violated on purpose (see README.md)."
