#!/usr/bin/env python3
"""Audit UI copy volume, i18n consistency, hardcoded Chinese, and copy-coupled logic."""

from __future__ import annotations

import argparse
import collections
import json
import os
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
INTERNAL_DIR = ROOT / "internal"

I18N_CALL_RE = re.compile(
    r'i18n\.Tf?\(\s*"((?:\\.|[^"\\])*)"\s*,\s*"((?:\\.|[^"\\])*)"'
)
ZH_CHAR_RE = re.compile(r"[\u4e00-\u9fff]")
STRING_LIT_RE = re.compile(r'"((?:\\.|[^"\\])*)"')
LINE_COMMENT_RE = re.compile(r"//.*")
BLOCK_COMMENT_RE = re.compile(r"/\*.*?\*/", re.S)
CONTROL_FLOW_ZH_RE = re.compile(
    r'(?:case\s+[^:\n]*|==\s*|!=\s*)"((?:\\.|[^"\\])*[\u4e00-\u9fff](?:\\.|[^"\\])*)"'
)
UI_IMPORT_RE = re.compile(r'"github\.com/egoist/mygo/ui"')


def strip_comments(src: str) -> str:
    src = BLOCK_COMMENT_RE.sub(lambda m: "\n" * m.group(0).count("\n"), src)
    return LINE_COMMENT_RE.sub("", src)


def word_bucket(en: str) -> str:
    wc = len(en.split())
    if wc <= 1:
        return "1w"
    if wc <= 2:
        return "2w"
    if wc <= 4:
        return "3-4w"
    if wc <= 8:
        return "5-8w"
    return "9+w"


def scan() -> dict:
    total_calls = 0
    en_chars = 0
    zh_chars = 0
    en_words = 0
    verbose_calls = 0
    verbose_en_chars = 0
    verbose_zh_chars = 0

    buckets = collections.Counter()
    bucket_en = collections.Counter()
    bucket_zh = collections.Counter()
    by_file_calls = collections.Counter()
    by_file_chars = collections.Counter()
    pair_counts = collections.Counter()
    en_to_zh: dict[str, set[str]] = collections.defaultdict(set)
    zh_to_en: dict[str, set[str]] = collections.defaultdict(set)
    longest = []

    hardcoded_zh_ui = []
    hardcoded_zh_backend = []
    control_flow_zh = []

    for dirpath, _, files in os.walk(INTERNAL_DIR):
        for fname in sorted(files):
            if not fname.endswith(".go") or fname.endswith("_test.go"):
                continue
            path = Path(dirpath) / fname
            rel = str(path.relative_to(ROOT))
            raw = path.read_text(encoding="utf-8", errors="ignore")
            code = strip_comments(raw)
            is_ui = bool(UI_IMPORT_RE.search(code))

            for m in I18N_CALL_RE.finditer(code):
                en, zh = m.group(1), m.group(2)
                total_calls += 1
                el = len(en)
                zl = len(zh)
                en_chars += el
                zh_chars += zl
                en_words += len(en.split())
                b = word_bucket(en)
                buckets[b] += 1
                bucket_en[b] += el
                bucket_zh[b] += zl
                by_file_calls[rel] += 1
                by_file_chars[rel] += el + zl
                pair_counts[(en, zh)] += 1
                en_to_zh[en].add(zh)
                zh_to_en[zh].add(en)
                if el >= 45 or zl >= 22:
                    verbose_calls += 1
                    verbose_en_chars += el
                    verbose_zh_chars += zl
                longest.append((el + zl, rel, el, zl, en, zh))

            cleaned = I18N_CALL_RE.sub("", code)
            for lineno, line in enumerate(cleaned.splitlines(), 1):
                for m in CONTROL_FLOW_ZH_RE.finditer(line):
                    control_flow_zh.append({"file": rel, "line": lineno, "text": m.group(1)})
                for m in STRING_LIT_RE.finditer(line):
                    lit = m.group(1)
                    if ZH_CHAR_RE.search(lit):
                        entry = {"file": rel, "line": lineno, "text": lit[:80]}
                        if is_ui:
                            hardcoded_zh_ui.append(entry)
                        else:
                            hardcoded_zh_backend.append(entry)

    en_conflicts = [
        {"en": en, "zh_variants": sorted(zhs)}
        for en, zhs in sorted(en_to_zh.items())
        if len(zhs) > 1
    ]
    zh_conflicts = [
        {"zh": zh, "en_variants": sorted(ens)}
        for zh, ens in sorted(zh_to_en.items())
        if len(ens) > 1
    ]

    longest.sort(reverse=True)
    top_longest = [
        {"file": rel, "en_len": el, "zh_len": zl, "en": en, "zh": zh}
        for _, rel, el, zl, en, zh in longest[:20]
    ]
    top_files = [
        {"file": f, "calls": by_file_calls[f], "chars": by_file_chars[f]}
        for f, _ in by_file_chars.most_common(20)
    ]
    top_dups = [
        {"count": cnt, "en": en, "zh": zh}
        for (en, zh), cnt in pair_counts.most_common(15)
        if cnt > 1
    ]

    return {
        "summary": {
            "total_calls": total_calls,
            "unique_pairs": len(pair_counts),
            "files_with_i18n": len(by_file_calls),
            "en_chars": en_chars,
            "en_words": en_words,
            "zh_chars": zh_chars,
            "verbose_calls": verbose_calls,
            "verbose_en_chars": verbose_en_chars,
            "verbose_zh_chars": verbose_zh_chars,
            "en_conflicts": len(en_conflicts),
            "zh_conflicts": len(zh_conflicts),
            "hardcoded_zh_ui": len(hardcoded_zh_ui),
            "hardcoded_zh_backend": len(hardcoded_zh_backend),
            "control_flow_zh": len(control_flow_zh),
        },
        "buckets": {
            b: {
                "calls": buckets[b],
                "en_chars": bucket_en[b],
                "zh_chars": bucket_zh[b],
            }
            for b in ["1w", "2w", "3-4w", "5-8w", "9+w"]
        },
        "top_files": top_files,
        "top_longest": top_longest,
        "top_duplicates": top_dups,
        "en_conflicts_sample": en_conflicts[:20],
        "zh_conflicts_sample": zh_conflicts[:20],
        "hardcoded_zh_ui_sample": hardcoded_zh_ui[:20],
        "control_flow_zh_sample": control_flow_zh[:30],
    }


def fmt_delta(cur: int, base: int) -> str:
    diff = cur - base
    pct = (diff / base * 100.0) if base else 0.0
    sign = "+" if diff > 0 else ""
    return f"{cur} ({sign}{diff}, {sign}{pct:.1f}%)"


def print_report(data: dict, base: dict | None = None) -> None:
    s = data["summary"]
    bs = base["summary"] if base else None
    print("=== Copy & i18n Audit ===")
    fields = [
        ("i18n calls", "total_calls"),
        ("unique pairs", "unique_pairs"),
        ("files with i18n", "files_with_i18n"),
        ("EN chars", "en_chars"),
        ("EN words", "en_words"),
        ("ZH chars", "zh_chars"),
        ("verbose calls (EN>=45|ZH>=22)", "verbose_calls"),
        ("verbose EN chars", "verbose_en_chars"),
        ("verbose ZH chars", "verbose_zh_chars"),
        ("EN->multi-ZH conflicts", "en_conflicts"),
        ("ZH->multi-EN conflicts", "zh_conflicts"),
        ("hardcoded ZH (UI files)", "hardcoded_zh_ui"),
        ("hardcoded ZH (backend files)", "hardcoded_zh_backend"),
        ("control-flow ZH couplings", "control_flow_zh"),
    ]
    for label, key in fields:
        if bs is not None:
            print(f"  {label:30s}: {fmt_delta(s[key], bs[key])}")
        else:
            print(f"  {label:30s}: {s[key]}")

    print("\nBuckets (EN words):")
    tot_en = max(1, s["en_chars"])
    tot_zh = max(1, s["zh_chars"])
    for b, row in data["buckets"].items():
        print(
            f"  {b:6s}: {row['calls']:4d} calls | EN {row['en_chars']:5d} "
            f"({row['en_chars']*100.0/tot_en:4.1f}%) | ZH {row['zh_chars']:5d} "
            f"({row['zh_chars']*100.0/tot_zh:4.1f}%)"
        )

    print("\nTop 10 files by copy chars:")
    for row in data["top_files"][:10]:
        print(f"  {row['chars']:5d} chars  {row['calls']:3d} calls  {row['file']}")

    if data["en_conflicts_sample"]:
        print("\nSample EN->multi-ZH conflicts:")
        for c in data["en_conflicts_sample"][:10]:
            print(f"  {c['en']!r} -> {c['zh_variants']}")

    if data["control_flow_zh_sample"]:
        print("\nSample control-flow ZH couplings:")
        for c in data["control_flow_zh_sample"][:10]:
            print(f"  {c['file']}:{c['line']}  {c['text']!r}")

    print("\nTop 10 longest copy strings:")
    for row in data["top_longest"][:10]:
        print(
            f"  [{row['file']}] EN({row['en_len']}): {row['en'][:72]} | "
            f"ZH({row['zh_len']}): {row['zh'][:36]}"
        )


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--json", action="store_true", help="print JSON report to stdout")
    ap.add_argument("--save", help="write JSON report to path")
    ap.add_argument("--compare", help="compare against baseline JSON file")
    args = ap.parse_args()

    data = scan()
    if args.save:
        out = Path(args.save)
        out.parent.mkdir(parents=True, exist_ok=True)
        out.write_text(json.dumps(data, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")

    base = None
    if args.compare:
        base = json.loads(Path(args.compare).read_text(encoding="utf-8"))

    if args.json:
        json.dump(data, sys.stdout, ensure_ascii=False, indent=2)
        sys.stdout.write("\n")
    else:
        print_report(data, base)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
