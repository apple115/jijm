#!/usr/bin/env bash
# Bot entry baseline: build the app, seed a bot thread into the simulator's app
# container, launch it unpaired with -jijmBotPerfTrace, drive three Bot tab
# entries, and collect the BOTPERF trace.
#
# The measurement is the phone Bot tab's entry: tap -> first display tick, the
# thread document load, the bubble passes, the row views SwiftUI materializes,
# avatar slots, scroll, and the openChat RPC. The first Bot tap after launch is
# the first entry; the following two are re-entries within the same process.
# Every tab tap also runs a chats-tab control capture (plain TabView switch).
#
# Everything it writes goes under ios/.artifacts/botperf/ (gitignored). It never
# touches internal/, never pushes, and only the simulator app is terminated,
# uninstalled and reinstalled.
#
# Usage:
#   ios/Scripts/bot-entry-perf.sh                 # build + 3 cold-launch runs
#   BOTPERF_SKIP_BUILD=1 ios/Scripts/bot-entry-perf.sh
#   BOTPERF_ITEMS=3000 BOTPERF_LABEL=V0-3000 ios/Scripts/bot-entry-perf.sh
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
IOS_DIR="$ROOT/ios"
PROJECT="$IOS_DIR/JijmMobile.xcodeproj"
SCHEME="JijmMobile"
BUNDLE_ID="dev.jijm.mobile"
UDID="${SIM_USE_DEVICE:-6E03F35C-2A01-4D5B-A840-F3958C935A51}"
DERIVED="${BOTPERF_DERIVED:-$IOS_DIR/build}"
APP="$DERIVED/Build/Products/Debug-iphonesimulator/JijmMobile.app"
ARTIFACTS="$IOS_DIR/.artifacts/botperf"
RUNS="${BOTPERF_RUNS:-3}"
ENTRIES="${BOTPERF_ENTRIES:-3}"
ITEMS="${BOTPERF_ITEMS:-1500}"
SIM_USE_BIN="${SIM_USE_BIN:-sim-use}"
XCODEGEN_BIN="${XCODEGEN_BIN:-/opt/homebrew/bin/xcodegen}"
SWIFTC_BIN="${SWIFTC_BIN:-/usr/bin/swiftc}"
CHAT_ID="bot-perf"
LOG_PREDICATE='subsystem == "dev.jijm.mobile" AND category == "botperf"'

mkdir -p "$ARTIFACTS"
STAMP="$(date +%Y%m%d-%H%M%S)${BOTPERF_LABEL:+-$BOTPERF_LABEL}"
TMP_DIR="$(mktemp -d)"
STREAM_PID=""
cleanup() {
    if [[ -n "${STREAM_PID:-}" ]]; then
        kill "$STREAM_PID" 2>/dev/null || true
        wait "$STREAM_PID" 2>/dev/null || true
    fi
    rm -rf "$TMP_DIR"
}
trap cleanup EXIT

simu() { "$SIM_USE_BIN" "$@" --device "$UDID"; }

log_step() { printf '\n==> %s\n' "$*"; }

# MARK: - Build

log_step "Simulator $UDID"
xcrun simctl boot "$UDID" >/dev/null 2>&1 || true
xcrun simctl bootstatus "$UDID" -b >/dev/null

log_step "Generate project (xcodegen)"
(cd "$IOS_DIR" && "$XCODEGEN_BIN" generate >/dev/null)

if [[ "${BOTPERF_SKIP_BUILD:-0}" != "1" ]]; then
    log_step "Build $SCHEME (derivedData=$DERIVED)"
    BUILD_LOG="$ARTIFACTS/build-$STAMP.log"
    if ! xcodebuild \
        -project "$PROJECT" \
        -scheme "$SCHEME" \
        -destination "id=$UDID" \
        -derivedDataPath "$DERIVED" \
        CODE_SIGNING_ALLOWED=NO \
        build >"$BUILD_LOG" 2>&1; then
        tail -40 "$BUILD_LOG" >&2
        echo "BUILD FAILED (full log: $BUILD_LOG)" >&2
        exit 1
    fi
    tail -2 "$BUILD_LOG"
    echo "    build log: $BUILD_LOG"
else
    echo "    skipped (BOTPERF_SKIP_BUILD=1)"
fi

[[ -d "$APP" ]] || { echo "missing app at $APP" >&2; exit 1; }

# MARK: - Install a clean, unpaired app

log_step "Terminate, uninstall, install"
xcrun simctl terminate "$UDID" "$BUNDLE_ID" >/dev/null 2>&1 || true
xcrun simctl uninstall "$UDID" "$BUNDLE_ID" >/dev/null 2>&1 || true
xcrun simctl install "$UDID" "$APP"

DATA_DIR="$(xcrun simctl get_app_container "$UDID" "$BUNDLE_ID" data)"
DOCS_DIR="$DATA_DIR/Library/Application Support/JijmMobile/docs"
echo "    container: $DATA_DIR"

# MARK: - Seed with the app's own document format

log_step "Compile host seeder from the app's document sources"
# JSONValue lives in JijmProtocol.swift, whose other types are UIKit/client
# bound; extract the definition between its MARK headers so the seeder
# type-checks against the app's exact JSON representation, not a copy.
{
    echo "import Foundation"
    echo
    awk '/^\/\/ MARK: - Minimal JSON value/{flag=1} /^\/\/ MARK: - Envelopes/{flag=0} flag' \
        "$IOS_DIR/JijmMobile/Net/JijmProtocol.swift"
} >"$TMP_DIR/JSONValue.swift"
if ! "$SWIFTC_BIN" -O \
    -o "$TMP_DIR/bot-entry-seed" \
    "$TMP_DIR/JSONValue.swift" \
    "$IOS_DIR/JijmMobile/Doc/DocCore.swift" \
    "$IOS_DIR/JijmMobile/Doc/DocStore.swift" \
    "$IOS_DIR/JijmMobile/Doc/BlobStore.swift" \
    "$IOS_DIR/JijmMobile/Doc/LocalDocs.swift" \
    "$IOS_DIR/Scripts/bot-entry-seed.swift" >"$ARTIFACTS/seed-build-$STAMP.log" 2>&1; then
    tail -30 "$ARTIFACTS/seed-build-$STAMP.log" >&2
    echo "SEEDER BUILD FAILED" >&2
    exit 1
fi

log_step "Seed $DOCS_DIR ($ITEMS items)"
"$TMP_DIR/bot-entry-seed" "$DOCS_DIR" "$ITEMS" | tee "$ARTIFACTS/seed-$STAMP.log"

# MARK: - Drive and collect

summarize() {
    /usr/bin/python3 -I - "$@" <<'PY'
import re, statistics, sys

def num(value, default=None):
    try:
        return float(value)
    except (TypeError, ValueError):
        return default

runs = []
for path in sys.argv[1:]:
    entries, chats = [], []
    current = None
    chat = None
    for line in open(path, encoding="utf-8", errors="replace"):
        if "BOTPERF ui" not in line:
            continue
        fields = {}
        for key, value in re.findall(r"([a-zA-Z0-9_]+)=([^\s]+)", line.split("BOTPERF ui", 1)[1]):
            fields[key] = value
        t = num(fields.get("t_ms"))
        if t is None:
            continue
        event = fields.get("event", "?")
        if event == "tab.bot.tap":
            current = {
                "tap_t": t,
                "loaded_before": fields.get("thread_loaded_before", "?"),
                "items": [], "map": [], "bubbles": [], "bubbles_loaded": [],
                "slots": [], "scroll_appear": [], "scroll_change": [],
                "scroll_deferred": [], "openchat": [], "openchat_skip": [],
                "apply": [], "board": 0, "goals": 0, "memory": 0,
                "rows": {}, "lines": [(t, event)],
            }
            entries.append(current)
            continue
        if event == "tab.chats.tap":
            chat = {"tap_t": t, "lines": [(t, event)]}
            chats.append(chat)
            continue
        if event in ("tab.chats.first_tick", "tab.chats.display.tick"):
            if chat is not None:
                chat["lines"].append((t, event))
                if event == "tab.chats.first_tick":
                    chat["first_tick"] = num(fields.get("ms_since_tab_tap"))
                else:
                    chat.setdefault("ticks", []).append(
                        (int(fields.get("tick", "0")), num(fields.get("ms_since_tab_tap")))
                    )
            continue
        if current is None:
            continue
        current["lines"].append((t, event))
        if event == "tab.bot.first_tick":
            current["first_tick"] = num(fields.get("ms_since_tab_tap"))
            current["first_tick_t"] = t
        if event == "tab.display.tick" and fields.get("tab") == "bot":
            current.setdefault("ticks", []).append(
                (int(fields.get("tick", "0")), num(fields.get("ms_since_tab_tap")))
            )
        if event == "loadThread.items" and fields.get("ok") == "true":
            current["items"].append(num(fields.get("ms")))
            current["item_count"] = fields.get("items", "?")
        if event == "loadThread.messages":
            current["map"].append(num(fields.get("ms")))
        if event in ("bubbles.pass", "rows.pass"):
            # `rows.pass` is the windowed view's projection read; the older
            # `bubbles.pass` name is still parsed so baseline logs compare.
            current["bubbles"].append(num(fields.get("ms")))
            current["bubbles_loaded"].append(fields.get("thread_loaded_before", "?"))
            current["bubble_count"] = fields.get("rows", fields.get("bubbles", "?"))
            if "visible" in fields:
                current["visible"] = fields["visible"]
            if "hidden" in fields:
                current["hidden"] = fields["hidden"]
        if event == "avatarSlots":
            current["slots"].append(num(fields.get("ms")))
        if event == "scroll.onAppear":
            current["scroll_appear"].append(num(fields.get("ms")))
        if event == "scroll.onChange":
            current["scroll_change"].append(num(fields.get("ms")))
        if event == "scroll.deferred":
            current["scroll_deferred"].append(num(fields.get("ms")))
        if event == "openChat.result":
            current["openchat"].append(
                (fields.get("ok", "?"), num(fields.get("ms")))
            )
        if event == "openChat.skip":
            current["openchat_skip"].append(fields.get("reason", "?"))
        if event in ("applyChat", "applyChatDelta"):
            current["apply"].append((event, num(fields.get("ms"))))
        if event == "board.load":
            current["board"] += 1
        if event == "goals.load":
            current["goals"] += 1
        if event == "memory.load":
            current["memory"] += 1
        if event == "rows.built":
            current["rows"][fields.get("at", "?")] = (
                fields.get("total", "?"), fields.get("unique", "?")
            )
    for entry in entries:
        # Only the busy window before the first committed frame: idle waits and
        # the +600ms row sample after it would otherwise dominate the gap.
        limit = entry.get("first_tick_t")
        lines = [pair for pair in entry["lines"]
                 if pair[1] not in ("rows.built", "tab.display.tick")
                 and (limit is None or pair[0] <= limit)]
        best = (-1.0, None, None)
        for (t1, e1), (t2, e2) in zip(lines, lines[1:]):
            if t2 - t1 > best[0]:
                best = (t2 - t1, e1, e2)
        entry["max_gap"] = best
        appear = [t for t, e in entry["lines"] if e == "phoneBot.onAppear"]
        openchat = [t for t, e in entry["lines"] if e == "openChat.skip"]
        if appear and openchat and openchat[-1] > appear[-1]:
            entry["appear_to_openchat"] = openchat[-1] - appear[-1]
    runs.append({"entries": entries, "chats": chats})

def med(values):
    values = [v for v in values if v is not None and v == v]
    return statistics.median(values) if values else None

def fmt(values, scale=1.0):
    value = med([v / scale for v in values])
    return "-" if value is None else "%.2f" % value

def rows(entry, label):
    pair = entry["rows"].get(label)
    if not pair:
        return "-"
    return "%s/%s" % pair

def pct(values):
    return "|".join("-" if v is None else "%.2f" % v for v in values)

def describe(entry, label):
    first_tick = entry.get("first_tick")
    openchat = entry.get("openchat", [])
    if openchat:
        oc = "|".join("%s:%.2fms" % (ok, ms) for ok, ms in openchat)
    elif entry.get("openchat_skip"):
        oc = "skip:" + ",".join(entry["openchat_skip"])
    else:
        oc = "-"
    gap, a, b = entry["max_gap"]
    appear_gap = entry.get("appear_to_openchat")
    return (
        "%s tap_t_ms=%.1f loaded_before=%s items_ms=%s map_ms=%s item_count=%s "
        "first_tick_ms=%s ticks=%s projection_passes=%d projection_ms=%s "
        "thread_rows=%s rows_visible=%s rows_hidden=%s "
        "slots_ms=%s scroll_appear_ms=%s scroll_deferred_ms=%s openChat=%s "
        "apply=%s board=%d goals=%d memory=%d "
        "rows_first_tick=%s rows_plus600=%s max_gap_before_tick_ms=%s between=%s->%s "
        "appear_to_openchat_ms=%s"
    ) % (
        label, entry["tap_t"], entry["loaded_before"],
        fmt(entry.get("items", [])), fmt(entry.get("map", [])),
        entry.get("item_count", "-"),
        ("%.2f" % first_tick) if first_tick is not None else "-",
        pct([ms for _, ms in entry.get("ticks", [])]),
        len(entry["bubbles"]), pct(entry.get("bubbles", [])),
        entry.get("bubble_count", "-"),
        entry.get("visible", "-"), entry.get("hidden", "-"),
        pct(entry.get("slots", [])), pct(entry.get("scroll_appear", [])),
        pct(entry.get("scroll_deferred", [])), oc,
        ",".join("%s:%.2fms" % pair for pair in entry.get("apply", [])),
        entry["board"], entry["goals"], entry["memory"],
        rows(entry, "first_tick"), rows(entry, "plus_600ms"),
        ("%.2f" % gap) if gap >= 0 else "-", a, b,
        ("%.2f" % appear_gap) if appear_gap is not None else "-",
    )

cold, reentry = [], []
for index, run in enumerate(runs, 1):
    print("RUN %d" % index)
    for number, entry in enumerate(run["entries"], 1):
        label = "entry%d_%s" % (number, "cold" if number == 1 else "reentry")
        print("  " + describe(entry, label))
        (cold if number == 1 else reentry).append(entry)
    for number, chat in enumerate(run["chats"], 1):
        print("  chats%d_control first_tick_ms=%s ticks=%s" % (
            number,
            ("%.2f" % chat["first_tick"]) if "first_tick" in chat else "-",
            pct([ms for _, ms in chat.get("ticks", [])]),
        ))

def medians(entries, label):
    if not entries:
        print("%s: none" % label)
        return
    def avg(key):
        return fmt([v for e in entries for v in e.get(key, [])])
    first_ticks = [e["first_tick"] for e in entries if e.get("first_tick") is not None]
    passes = [len(e["bubbles"]) for e in entries]
    items_ms = [e["items"][0] for e in entries if e.get("items")]
    rows_first = [e["rows"]["first_tick"] for e in entries if "first_tick" in e["rows"]]
    rows_600 = [e["rows"]["plus_600ms"] for e in entries if "plus_600ms" in e["rows"]]
    def row_col(pairs, index):
        values = [int(p[index]) for p in pairs if p[index].isdigit()]
        return "-" if not values else "%d" % med(values)
    print(
        "%s n=%d items_ms=%s first_tick_ms=%s projection_passes_median=%s "
        "projection_ms_sum=%s projection_per_pass=%s slots_ms=%s scroll_appear_ms=%s "
        "rows_total_median=%s rows_unique_median=%s appear_to_openchat_ms=%s"
        % (
            label, len(entries), fmt(items_ms), fmt(first_ticks),
            ("%d" % med(passes)) if passes else "-",
            ("%.2f" % med([sum(e["bubbles"]) for e in entries])) if passes else "-",
            avg("bubbles"), avg("slots"), avg("scroll_appear"),
            row_col(rows_first, 0), row_col(rows_first, 1),
            fmt([e["appear_to_openchat"] for e in entries
                 if e.get("appear_to_openchat") is not None]),
        )
    )

print("")
medians(cold, "MEDIAN first_entry")
medians(reentry, "MEDIAN re_entry")
chat_ticks = [c["first_tick"] for r in runs for c in r["chats"] if "first_tick" in c]
print("MEDIAN chats_control first_tick_ms=%s n=%d" % (fmt(chat_ticks), len(chat_ticks)))
rows_all = [int(e["rows"]["first_tick"][1]) for e in cold + reentry
            if "first_tick" in e["rows"]]
print("MEDIAN rows_unique_first_tick_all_entries=%s" % (
    ("%d" % med(rows_all)) if rows_all else "-"
))
PY
}

CAPTURES=()
for run in $(seq 1 "$RUNS"); do
    STREAM_LOG="$ARTIFACTS/run-$run-stream-$STAMP.log"
    SHOW_LOG="$ARTIFACTS/run-$run-logshow-$STAMP.log"
    DRIVE_LOG="$ARTIFACTS/run-$run-drive-$STAMP.log"

    log_step "Run $run/$RUNS: launch, ${ENTRIES} Bot entries"
    xcrun simctl terminate "$UDID" "$BUNDLE_ID" >/dev/null 2>&1 || true
    : >"$STREAM_LOG"
    # Bounded capture: the stream is killed after the drive, never left hanging.
    xcrun simctl spawn "$UDID" log stream \
        --predicate "$LOG_PREDICATE" --style compact >"$STREAM_LOG" 2>&1 &
    STREAM_PID=$!
    sleep 1

    xcrun simctl launch "$UDID" "$BUNDLE_ID" -jijmBotPerfTrace >"$DRIVE_LOG" 2>&1
    # Let LocalDocs open, restoreFromDocs run, and the first frame settle.
    sleep 2.5

    for entry in $(seq 1 "$ENTRIES"); do
        if ! simu tap --id chats.bot.bot-jijm --wait-timeout 8 >>"$DRIVE_LOG" 2>&1; then
            echo "    entry $entry: tap chats.bot.bot-jijm failed" | tee -a "$DRIVE_LOG"
        fi
        sleep 1.2
        if [[ "$entry" -lt "$ENTRIES" ]]; then
            if ! simu tap --id bot.back --wait-timeout 8 >>"$DRIVE_LOG" 2>&1; then
                echo "    entry $entry: tap bot.back failed" | tee -a "$DRIVE_LOG"
            fi
            sleep 0.8
        fi
    done
    sleep 1.5

    kill "$STREAM_PID" 2>/dev/null || true
    wait "$STREAM_PID" 2>/dev/null || true
    STREAM_PID=""

    # The log store keeps notice-level lines; this is the fallback when the
    # stream missed the window and the cross-check when it did not.
    xcrun simctl spawn "$UDID" log show --last 5m \
        --predicate "$LOG_PREDICATE" --style compact >"$SHOW_LOG" 2>&1 || true

    if grep -q "BOTPERF ui" "$STREAM_LOG"; then
        CAPTURE="$STREAM_LOG"
    elif grep -q "BOTPERF ui" "$SHOW_LOG"; then
        echo "    stream missed the trace; using log show"
        CAPTURE="$SHOW_LOG"
    else
        echo "    NO BOTPERF LINES in $STREAM_LOG or $SHOW_LOG" >&2
        tail -5 "$STREAM_LOG" >&2 || true
        CAPTURE="$STREAM_LOG"
    fi
    CAPTURES+=("$CAPTURE")
    echo "    trace: $CAPTURE ($(grep -c 'BOTPERF' "$CAPTURE" || true) lines)"
done

log_step "Summary"
summarize "${CAPTURES[@]}" | tee "$ARTIFACTS/summary-$STAMP.txt"

printf '\nRaw logs: %s\n' "$ARTIFACTS"
