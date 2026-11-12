# Spike: park + wake wait resources

**Branch:** `spike/park-wake`
**Worktree:** `.claude/worktrees/park-wake`
**Base:** `fbd00db` (`master`-based sibling of `feat/local-first-sync`; the main
tree's uncommitted work was not touched)

## What was built

A normal hc terminal is a **parked wait** when its labels contain both:

- `jijm.wait=1`
- `jijm.chat=<8-hex chat id>`

When that terminal reaches `finished` or `lost`, the chat's sidecar receives
exactly one self-contained `[event]` turn:

```
[event] parked wait t7 is finished (turn 3). Name: <optional>. Read the
resource first: hc read t7 --lines 200. Then decide what to report.
```

The turn goes through `App.sendTurnFor`, the same path a typed message takes
(`append row -> pending/sidecar -> Session.Turn`). There is no new RPC,
daemon, sidecar frame, or `sidecar/main.mjs` change.

### Filter rules

| Rule | Implementation |
| --- | --- |
| Unlabeled terminal | ignored; `jijm.wait` must be exactly `"1"` |
| Missing chat id | ignored |
| Finished/lost | one wake turn |
| Dedupe | in-memory `(address, terminal turn, state)` key |
| Startup/reconnect snapshot | baseline only: already-finished/lost waits are seeded as seen; live waits are not |
| Repeated / old event | repeated key or `seq <= state.Seq` is dropped |
| Deleted chat | `chatByID` misses; dropped before injection |
| Remote-host chat | dropped (no local sidecar) |

`SupervisorPrompt` now documents the convention: launch a normal hc terminal
with the two labels, state what it waits for, end the turn; on the `[event]`
turn, `hc read` the address first.

### Files

- `internal/app/park_wake.go` (new) — filter, baseline seeding, event text.
- `internal/app/app.go` — `parkWoken` state; seed on snapshot, wake on event.
- `internal/claude/prompt.go` — park convention.
- `internal/app/park_wake_test.go` (new) — fake-sidecar tests.
- `internal/claude/claude_test.go` — prompt contract assertions.

## Test evidence (run in this worktree)

TDD red was observed before the implementation:

```
$ go test ./internal/app -run 'TestParkWake' -count=1
--- FAIL: TestParkWakeFinishedWakesTheLabelledChatOnce (2.00s)
    park_wake_test.go:126: the wait terminal finished but no turn reached the sidecar
--- FAIL: TestParkWakeLostWakesWithTheStateInTheText (2.00s)
    park_wake_test.go:160: the wait terminal finished but no turn reached the sidecar
FAIL
```

```
$ go test ./internal/claude -run TestSupervisorPromptKeepsTheContractUnambiguous -count=1
    claude_test.go:439: prompt lacks "Park and wake"
FAIL
```

Green runs:

```
$ go build ./...
BUILD-OK

$ go test ./internal/app -run 'TestParkWake' -count=1
ok  	jijm/internal/app	0.595s

$ go test ./internal/claude -run TestSupervisorPromptKeepsTheContractUnambiguous -count=1
ok  	jijm/internal/claude	0.005s

$ go test ./internal/app ./internal/claude ./internal/hc -count=1
ok  	jijm/internal/app	36.525s
ok  	jijm/internal/claude	2.342s
ok  	jijm/internal/hc	0.460s
```

The fake tests cover: no wait label (four label variants), finished wakes
exactly one turn into the labelled chat and not the active one, duplicate
and old events never wake twice, lost wakes with its state in the text, a
finished terminal already present at snapshot is not replayed, and a
deleted chat is dropped.

## Gaps / risks

- **Chat not loaded yet:** an event between the hc snapshot and the
  `jijm.chats` load is treated like a deleted chat and dropped. The window
  is the existing async document-load startup gap; deferring wakes until
  chats load was not added.
- **Remote chats:** skipped. The remote host's sidecar would need the wake
  routed through the document/host path; this spike is local-sidecar only.
- **Busy chat:** a wake uses the direct `sendTurnFor` path without the
  composer's `sending` readiness check. The sidecar queue accepts it, but a
  wake landing while another turn is being delivered is not serialized by
  the UI's usual one-turn guard.
- **Visible row:** the event turn is a normal user row in the chat (by
  design of the reused path), not a hidden system row.
- **State transitions:** `finished` then `lost` are two dedupe keys (state
  is part of the tuple), so each may wake once. This matches the task's
  stated key, not a single wake per address lifetime.
- **Memory:** `parkWoken` is process-local and never pruned. Addresses/turns
  are finite per hc session; a long-lived process accumulates one entry per
  ended wait.
