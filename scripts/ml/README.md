# Change-attribution local model dataset

The local model's job is narrow: score whether one shell tool call wrote one
candidate path that actually changed on disk. It does not detect changes and
never generates before/after text; the file monitor and snapshots own those.

## Build

```bash
export PATH=/opt/homebrew/bin:$PATH
OUT="$HOME/Library/Application Support/jijm/ml/change-attribution"
mkdir -p "$OUT"
go build -o /tmp/jijm-export-claims scripts/ml/export_claims.go
/tmp/jijm-export-claims \
  --docs "$HOME/Library/Application Support/jijm/docs" \
  --root /Users/apple115/Develop/jijm \
  --out "$OUT/weak_claims.jsonl"
python3 scripts/ml/build_change_attribution_dataset.py \
  --docs "$HOME/Library/Application Support/jijm/docs" \
  --root /Users/apple115/Develop/jijm \
  --weak-claims "$OUT/weak_claims.jsonl" \
  --out "$OUT" \
  --synthetic-events 20000
```

Outputs under `$OUT`:

- `events_real.jsonl` / `events_synthetic.jsonl` / `events.jsonl`: one row per
  shell tool call or synthetic command, with the command, positive paths and
  negative candidate paths.
- `pairs_real.jsonl` / `pairs_synthetic.jsonl` / `pairs.jsonl`: cross-encoder
  records (`event_id`, `candidate_path`, `label`, `weight`, `source`, `split`).
  Join with events for the command text.
- `weak_claims.jsonl`: deterministic parser claims from
  `internal/hostcore` for every shell tool call.
- `summary.json`: counts and split sizes.

## Label sources

- `observed`: host file-monitor refs (before/after snapshots + patch). Gold.
- `rule_scoped`: deterministic parser resolved concrete write targets, but the
  command has no observed ref (older docs); weaker positive (`weight=0.65`).
- `command_token`: candidate named in the command but not a write target.
- `same_chat_other` / `other_chat_file`: hard negatives from the same turn/chat.
- `readonly_negative`: conservatively recognized read-only commands mentioning
  candidate paths (all labels 0).
- `synthetic`: generated dynamic shell/Python shapes + read-only/outside-repo
  hard negatives.

## Training notes

- Model: small cross-encoder such as `all-MiniLM-L6-v2` (22M params), fine-tune
  a binary head on `[command] [SEP] [candidate_path]`, export int8 ONNX (~25-30MB).
- Train on `synthetic_train` + real `train`; select threshold on `synthetic_val`
  + real `val`; report real observed `test` precision/recall at high precision
  (never trade wrong attribution for recall).
- Rerun the exporter whenever docs accumulate more monitor-observed events.
  All observed gold currently sits in `test` because monitor snapshots only
  exist for the newest chats; keep collecting until test has a few hundred
  observed events before trusting fine-grained threshold tuning.
