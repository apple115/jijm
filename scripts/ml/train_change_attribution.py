#!/usr/bin/env python3
"""Fine-tune a small cross-encoder for change attribution on a Colab T4.

Input pairs are (shell command, candidate path) -> 0/1 (this command wrote the
path). The base model is sentence-transformers/all-MiniLM-L6-v2 (22M params);
the exported int8 ONNX model should land around 25-30MB.

Reads /content/events.jsonl.gz and /content/pairs.jsonl.gz (or --data-dir).
Writes checkpoints, metrics, tokenizer and ONNX models under --out-dir.
"""
from __future__ import annotations

import argparse
import gzip
import json
import math
import os
import random
import time
from collections import defaultdict

import numpy as np
import torch
from torch import nn
from torch.utils.data import DataLoader, Dataset

from transformers import AutoModel, AutoTokenizer


def open_text(path: str):
    if path.endswith(".gz"):
        return gzip.open(path, "rt", encoding="utf-8")
    return open(path, "r", encoding="utf-8")


def load_jsonl(path: str):
    rows = []
    with open_text(path) as fh:
        for line in fh:
            line = line.strip()
            if line:
                rows.append(json.loads(line))
    return rows


class PairDataset(Dataset):
    def __init__(self, pairs, events, tokenizer, max_length: int):
        self.items = []
        batch_texts = []
        batch_paths = []
        for p in pairs:
            ev = events.get(p["event_id"])
            if not ev:
                continue
            cmd = ev.get("command") or ""
            path = p.get("candidate_path") or ""
            if not cmd or not path:
                continue
            self.items.append((p, ev))
            batch_texts.append(cmd)
            batch_paths.append(path)
        # Tokenize in chunks to keep memory bounded.
        self.input_ids = []
        self.attention_mask = []
        self.token_type_ids = []
        chunk = 4096
        for start in range(0, len(batch_texts), chunk):
            enc = tokenizer(
                batch_texts[start:start + chunk],
                batch_paths[start:start + chunk],
                truncation="only_first",
                max_length=max_length,
                padding=False,
                return_token_type_ids=True,
            )
            self.input_ids.extend(enc["input_ids"])
            self.attention_mask.extend(enc["attention_mask"])
            tti = enc.get("token_type_ids")
            if tti is None:
                tti = [[0] * len(ids) for ids in enc["input_ids"]]
            self.token_type_ids.extend(tti)

    def __len__(self):
        return len(self.items)

    def __getitem__(self, idx):
        p, ev = self.items[idx]
        weight = float(p.get("weight", 1.0))
        # Real monitor/rule examples are fewer than synthetic; give them extra weight.
        if ev.get("source") != "synthetic":
            weight *= 2.0
        return {
            "input_ids": self.input_ids[idx],
            "attention_mask": self.attention_mask[idx],
            "token_type_ids": self.token_type_ids[idx],
            "label": int(p["label"]),
            "weight": weight,
        }


def collate(batch):
    max_len = max(len(x["input_ids"]) for x in batch)
    n = len(batch)
    input_ids = torch.zeros((n, max_len), dtype=torch.long)
    attention_mask = torch.zeros((n, max_len), dtype=torch.long)
    token_type_ids = torch.zeros((n, max_len), dtype=torch.long)
    labels = torch.zeros(n, dtype=torch.long)
    weights = torch.ones(n, dtype=torch.float32)
    for i, x in enumerate(batch):
        L = len(x["input_ids"])
        input_ids[i, :L] = torch.tensor(x["input_ids"], dtype=torch.long)
        attention_mask[i, :L] = torch.tensor(x["attention_mask"], dtype=torch.long)
        token_type_ids[i, :L] = torch.tensor(x["token_type_ids"], dtype=torch.long)
        labels[i] = int(x["label"])
        weights[i] = float(x["weight"])
    return input_ids, attention_mask, token_type_ids, labels, weights


class CrossEncoder(nn.Module):
    def __init__(self, base: str):
        super().__init__()
        self.backbone = AutoModel.from_pretrained(base)
        self.dropout = nn.Dropout(0.1)
        self.classifier = nn.Linear(self.backbone.config.hidden_size, 2)

    def forward(self, input_ids, attention_mask, token_type_ids=None):
        kwargs = {"input_ids": input_ids, "attention_mask": attention_mask}
        if token_type_ids is not None:
            kwargs["token_type_ids"] = token_type_ids
        out = self.backbone(**kwargs)
        mask = attention_mask.unsqueeze(-1).float()
        pooled = (out.last_hidden_state.float() * mask).sum(1) / mask.sum(1).clamp(min=1e-6)
        return self.classifier(self.dropout(pooled))


class OnnxCrossEncoder(nn.Module):
    def __init__(self, model: CrossEncoder):
        super().__init__()
        self.model = model

    def forward(self, input_ids, attention_mask, token_type_ids):
        return self.model(input_ids, attention_mask, token_type_ids)


def run_model(model, loader, device):
    model.eval()
    probs = []
    labels = []
    with torch.no_grad():
        for input_ids, attention_mask, token_type_ids, y, _ in loader:
            input_ids = input_ids.to(device)
            attention_mask = attention_mask.to(device)
            token_type_ids = token_type_ids.to(device)
            logits = model(input_ids, attention_mask, token_type_ids)
            p = torch.softmax(logits.float(), dim=-1)[:, 1]
            probs.append(p.cpu().numpy())
            labels.append(y.numpy())
    if not probs:
        return np.array([]), np.array([])
    return np.concatenate(probs), np.concatenate(labels)


def compute_metrics(probs, labels, threshold):
    pred = (probs >= threshold).astype(np.int64)
    labels = labels.astype(np.int64)
    tp = int(((pred == 1) & (labels == 1)).sum())
    fp = int(((pred == 1) & (labels == 0)).sum())
    fn = int(((pred == 0) & (labels == 1)).sum())
    tn = int(((pred == 0) & (labels == 0)).sum())
    precision = tp / (tp + fp) if tp + fp else 0.0
    recall = tp / (tp + fn) if tp + fn else 0.0
    f1 = 2 * precision * recall / (precision + recall) if precision + recall else 0.0
    return {
        "threshold": threshold,
        "precision": precision,
        "recall": recall,
        "f1": f1,
        "tp": tp, "fp": fp, "fn": fn, "tn": tn,
        "positives": int(labels.sum()), "negatives": int((labels == 0).sum()),
    }


def best_threshold(probs, labels, min_precision: float = 0.95):
    if len(probs) == 0:
        return 0.5, {}
    best_f1 = None
    best_prec = None
    for th in np.linspace(0.05, 0.95, 37):
        m = compute_metrics(probs, labels, float(th))
        if best_f1 is None or m["f1"] > best_f1["f1"]:
            best_f1 = m
        if m["precision"] >= min_precision and (best_prec is None or m["recall"] > best_prec["recall"]):
            best_prec = m
    return (best_f1["threshold"], best_f1), best_prec


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--data-dir", default="/content")
    ap.add_argument("--out-dir", default="/content/out")
    ap.add_argument("--base", default="sentence-transformers/all-MiniLM-L6-v2")
    ap.add_argument("--epochs", type=int, default=3)
    ap.add_argument("--batch-size", type=int, default=64)
    ap.add_argument("--lr", type=float, default=3e-5)
    ap.add_argument("--max-length", type=int, default=384)
    ap.add_argument("--seed", type=int, default=42)
    ap.add_argument("--debug-limit", type=int, default=0)
    ap.add_argument("--skip-onnx", action="store_true")
    args = ap.parse_args()

    random.seed(args.seed)
    np.random.seed(args.seed)
    torch.manual_seed(args.seed)
    os.makedirs(args.out_dir, exist_ok=True)
    device = torch.device("cuda" if torch.cuda.is_available() else "cpu")
    print(f"device={device} cuda={torch.cuda.is_available()} base={args.base}", flush=True)
    if torch.cuda.is_available():
        print("gpu:", torch.cuda.get_device_name(0), flush=True)

    events = {e["event_id"]: e for e in load_jsonl(os.path.join(args.data_dir, "events.jsonl.gz"))}
    pairs = load_jsonl(os.path.join(args.data_dir, "pairs.jsonl.gz"))
    print(f"events={len(events)} pairs={len(pairs)}", flush=True)

    def pick(splits=None, event_source=None, label=None):
        out = []
        for p in pairs:
            if splits is not None and p.get("split") not in splits:
                continue
            ev = events.get(p["event_id"])
            if not ev:
                continue
            if event_source is not None and ev.get("source") != event_source:
                continue
            if label is not None and int(p["label"]) != label:
                continue
            out.append(p)
        return out

    train_pairs = pick(splits={"train", "synthetic_train"})
    val_real = pick(splits={"val"})
    val_syn = pick(splits={"synthetic_val"})
    test_real = pick(splits={"test"})
    test_gold = pick(splits={"test"}, event_source="observed")
    if args.debug_limit:
        train_pairs = train_pairs[:args.debug_limit]
        val_real = val_real[:max(32, args.debug_limit // 4)]
        val_syn = val_syn[:max(32, args.debug_limit // 4)]
        test_real = test_real[:max(32, args.debug_limit // 4)]
        test_gold = test_gold[:max(32, args.debug_limit // 4)]
    print(
        f"train={len(train_pairs)} val_real={len(val_real)} val_syn={len(val_syn)} "
        f"test_real={len(test_real)} test_gold={len(test_gold)}",
        flush=True,
    )
    print(f"train positives={sum(p['label'] for p in train_pairs)}", flush=True)

    tokenizer = AutoTokenizer.from_pretrained(args.base)
    model = CrossEncoder(args.base).to(device)
    print(f"model params={sum(p.numel() for p in model.parameters()):,}", flush=True)

    # Pre-tokenize datasets.
    train_ds = PairDataset(train_pairs, events, tokenizer, args.max_length)
    val_real_ds = PairDataset(val_real, events, tokenizer, args.max_length)
    val_syn_ds = PairDataset(val_syn, events, tokenizer, args.max_length)
    test_real_ds = PairDataset(test_real, events, tokenizer, args.max_length)
    test_gold_ds = PairDataset(test_gold, events, tokenizer, args.max_length)
    print(
        f"tokenized sizes: train={len(train_ds)} val_real={len(val_real_ds)} "
        f"val_syn={len(val_syn_ds)} test_real={len(test_real_ds)} test_gold={len(test_gold_ds)}",
        flush=True,
    )
    train_loader = DataLoader(train_ds, batch_size=args.batch_size, shuffle=True, collate_fn=collate, num_workers=2)
    val_real_loader = DataLoader(val_real_ds, batch_size=128, shuffle=False, collate_fn=collate)
    val_syn_loader = DataLoader(val_syn_ds, batch_size=128, shuffle=False, collate_fn=collate)
    test_real_loader = DataLoader(test_real_ds, batch_size=128, shuffle=False, collate_fn=collate)
    test_gold_loader = DataLoader(test_gold_ds, batch_size=128, shuffle=False, collate_fn=collate)

    optimizer = torch.optim.AdamW(model.parameters(), lr=args.lr, weight_decay=0.01)
    total_steps = max(1, len(train_loader) * args.epochs)
    warmup = max(1, int(total_steps * 0.06))

    def lr_lambda(step):
        if step < warmup:
            return step / warmup
        progress = (step - warmup) / max(1, total_steps - warmup)
        return max(0.02, 0.5 * (1 + math.cos(math.pi * progress)))

    scheduler = torch.optim.lr_scheduler.LambdaLR(optimizer, lr_lambda)
    criterion = nn.CrossEntropyLoss(reduction="none")
    use_amp = device.type == "cuda"
    try:
        scaler = torch.amp.GradScaler("cuda", enabled=use_amp)
        autocast = lambda: torch.amp.autocast("cuda", dtype=torch.float16, enabled=use_amp)
    except Exception:
        scaler = torch.cuda.amp.GradScaler(enabled=use_amp)
        autocast = lambda: torch.cuda.amp.autocast(enabled=use_amp)

    history = []
    best_score = -1.0
    best_path = os.path.join(args.out_dir, "best.pt")
    for epoch in range(1, args.epochs + 1):
        model.train()
        t0 = time.time()
        total_loss = 0.0
        seen = 0
        for step, (input_ids, attention_mask, token_type_ids, labels, weights) in enumerate(train_loader, 1):
            input_ids = input_ids.to(device, non_blocking=True)
            attention_mask = attention_mask.to(device, non_blocking=True)
            token_type_ids = token_type_ids.to(device, non_blocking=True)
            labels = labels.to(device, non_blocking=True)
            weights = weights.to(device, non_blocking=True)
            optimizer.zero_grad(set_to_none=True)
            with autocast():
                logits = model(input_ids, attention_mask, token_type_ids)
                loss = (criterion(logits, labels) * weights).mean()
            scaler.scale(loss).backward()
            scaler.unscale_(optimizer)
            torch.nn.utils.clip_grad_norm_(model.parameters(), 1.0)
            scaler.step(optimizer)
            scaler.update()
            scheduler.step()
            total_loss += float(loss.detach().item()) * len(labels)
            seen += len(labels)
            if step % 100 == 0:
                print(f"epoch {epoch} step {step}/{len(train_loader)} loss={total_loss/max(1,seen):.4f}", flush=True)
        train_time = time.time() - t0
        val_real_p, val_real_y = run_model(model, val_real_loader, device)
        val_syn_p, val_syn_y = run_model(model, val_syn_loader, device)
        if len(val_real_p) and len(val_syn_p):
            val_p = np.concatenate([val_real_p, val_syn_p])
            val_y = np.concatenate([val_real_y, val_syn_y])
        else:
            val_p, val_y = val_real_p, val_real_y
        (best_th, m_f1), m_prec = best_threshold(val_p, val_y)
        score = m_f1.get("f1", 0.0) + (m_prec.get("recall", 0.0) if m_prec else 0.0) * 0.1
        entry = {
            "epoch": epoch,
            "train_loss": total_loss / max(1, seen),
            "train_seconds": train_time,
            "val_f1": m_f1,
            "val_high_precision": m_prec,
            "val_real_at_best": compute_metrics(val_real_p, val_real_y, best_th) if len(val_real_p) else {},
            "val_synthetic_at_best": compute_metrics(val_syn_p, val_syn_y, best_th) if len(val_syn_p) else {},
        }
        history.append(entry)
        print(
            f"epoch {epoch} done in {train_time:.1f}s loss={entry['train_loss']:.4f} "
            f"val_f1={m_f1['f1']:.3f}@{best_th:.2f} prec={m_f1['precision']:.3f} rec={m_f1['recall']:.3f}",
            flush=True,
        )
        if score > best_score:
            best_score = score
            torch.save({
                "base": args.base,
                "state_dict": model.state_dict(),
                "epoch": epoch,
                "threshold_f1": best_th,
                "threshold_high_precision": (m_prec or {}).get("threshold", 0.5),
                "metrics": entry,
            }, best_path)
            print(f"saved best checkpoint epoch={epoch} threshold_f1={best_th:.2f}", flush=True)

    ckpt = torch.load(best_path, map_location=device, weights_only=False)
    model.load_state_dict(ckpt["state_dict"])
    model.eval()
    th_f1 = float(ckpt["threshold_f1"])
    th_hp = float(ckpt.get("threshold_high_precision", 0.5))

    def eval_set(name, loader):
        probs, labels = run_model(model, loader, device)
        if len(probs) == 0:
            return {}
        (bt, bm), pm = best_threshold(probs, labels)
        return {
            "n": int(len(probs)),
            "at_threshold_f1": compute_metrics(probs, labels, th_f1),
            "at_threshold_high_precision": compute_metrics(probs, labels, th_hp),
            "best_f1": bm,
            "best_high_precision": pm,
            "thresholds": {str(t): compute_metrics(probs, labels, t) for t in (0.3, 0.5, 0.7, 0.8, 0.9)},
        }

    metrics = {
        "args": vars(args),
        "model_params": sum(p.numel() for p in model.parameters()),
        "best_epoch": ckpt["epoch"],
        "threshold_f1": th_f1,
        "threshold_high_precision": th_hp,
        "history": history,
        "eval": {
            "val_real": eval_set("val_real", val_real_loader),
            "val_synthetic": eval_set("val_synthetic", val_syn_loader),
            "test_real_all": eval_set("test_real_all", test_real_loader),
            "test_observed_gold": eval_set("test_observed_gold", test_gold_loader),
        },
    }
    with open(os.path.join(args.out_dir, "metrics.json"), "w") as fh:
        json.dump(metrics, fh, indent=2)
    print("EVAL test_observed_gold:", json.dumps(metrics["eval"]["test_observed_gold"], indent=2)[:2000], flush=True)

    # Save tokenizer + PyTorch checkpoint.
    tokenizer.save_pretrained(os.path.join(args.out_dir, "tokenizer"))
    torch.save({"base": args.base, "state_dict": model.state_dict(), "threshold_f1": th_f1, "threshold_high_precision": th_hp},
               os.path.join(args.out_dir, "model.pt"))

    if not args.skip_onnx:
        try:
            import onnx
            from onnxruntime.quantization import quantize_dynamic, QuantType
            model_cpu = OnnxCrossEncoder(model).cpu().eval()
            dummy_ids = torch.ones((2, 16), dtype=torch.long)
            dummy_mask = torch.ones((2, 16), dtype=torch.long)
            dummy_tti = torch.zeros((2, 16), dtype=torch.long)
            fp32_path = os.path.join(args.out_dir, "model_fp32.onnx")
            torch.onnx.export(
                model_cpu,
                (dummy_ids, dummy_mask, dummy_tti),
                fp32_path,
                input_names=["input_ids", "attention_mask", "token_type_ids"],
                output_names=["logits"],
                dynamic_axes={
                    "input_ids": {0: "batch", 1: "seq"},
                    "attention_mask": {0: "batch", 1: "seq"},
                    "token_type_ids": {0: "batch", 1: "seq"},
                    "logits": {0: "batch"},
                },
                opset_version=17,
                do_constant_folding=True,
                dynamo=False,
            )
            int8_path = os.path.join(args.out_dir, "model_int8.onnx")
            quantize_dynamic(fp32_path, int8_path, weight_type=QuantType.QInt8)
            sizes = {
                "fp32_bytes": os.path.getsize(fp32_path),
                "int8_bytes": os.path.getsize(int8_path),
            }
            with open(os.path.join(args.out_dir, "onnx_sizes.json"), "w") as fh:
                json.dump(sizes, fh, indent=2)
            print("ONNX sizes:", sizes, flush=True)
        except Exception as e:
            print("ONNX export failed:", repr(e), flush=True)
            with open(os.path.join(args.out_dir, "onnx_error.txt"), "w") as fh:
                fh.write(repr(e))

    print("DONE out_dir=" + args.out_dir, flush=True)


if __name__ == "__main__":
    main()
