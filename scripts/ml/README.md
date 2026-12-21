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

## Training

Data and model artifacts are archived in Google Drive:
<https://drive.google.com/drive/folders/1jcKxDmZttJFsHZdb8VaZHtrwFvbJtHCU>
(`jijm-change-attribution-v1.tar.gz`, `jijm-change-attribution-model-v0.tar.gz`).

On a Colab T4 session, upload `events.jsonl.gz` and `pairs.jsonl.gz` to
`/content`, then run:

```bash
python3 train_change_attribution.py --out-dir /content/out --epochs 3
```

The script fine-tunes `sentence-transformers/all-MiniLM-L6-v2` with a binary
head on `[command] [SEP] [candidate_path]`, selects a threshold on real `val`
+ `synthetic_val`, reports real observed `test` metrics, and exports fp32/int8
ONNX plus the tokenizer and `metrics.json`.

### Baseline v0

- 22,713,986 parameters; 3 epochs, batch 64, max length 384, lr 3e-5.
- Exported ONNX: fp32 90.4MB, int8 22.9MB (`model_int8.onnx`).
- Threshold 0.575 selected on validation.
- Observed gold test (562 pairs: 171 positive, 391 negative):
  - PyTorch best checkpoint: precision 0.877, recall 0.795, F1 0.834.
  - int8 ONNX: precision 0.915, recall 0.760, F1 0.831.
- Test set is only 125 observed events / 14 chats, all newest chats; rerun the
exporter as more monitor-observed events accumulate before tuning further.
