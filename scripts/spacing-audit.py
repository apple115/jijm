#!/usr/bin/env python3
"""Audit bare numeric literals in Go UI spacing/radius calls.

Counts Padding/Gap/Radius/Height arguments that are not on the token
scale (multiples of 4, plus the sanctioned tight tier 2 and 0).
Run before and after each token-migration batch; the numbers must only
ever go down. Exit code is always 0: this is a measuring tool, not a gate
(until the migration completes and archcheck takes over).
"""
import collections, pathlib, re, sys

ROOT = pathlib.Path(__file__).resolve().parent.parent
FILES = [p for p in list(ROOT.glob("internal/ui/**/*.go")) + list(ROOT.glob("internal/app/**/*.go"))
         if "_test" not in p.name]
ON_TIGHT_TIER = {0.0, 2.0}

def main():
    total = off = 0
    per_file = collections.Counter()
    worst_values = collections.Counter()
    for f in FILES:
        text = f.read_text(errors="ignore")
        for m in re.finditer(r"\b(Padding|Gap|Radius)\(([^)]*)\)", text):
            for tok in m.group(2).split(","):
                tok = tok.strip()
                if not re.fullmatch(r"-?[0-9]+(?:\.[0-9]+)?", tok):
                    continue
                v = float(tok)
                if v in ON_TIGHT_TIER or v >= 999:  # 0, tight tier, pill
                    continue
                total += 1
                if v % 4 != 0:
                    off += 1
                    per_file[str(f.relative_to(ROOT))] += 1
                    worst_values[(m.group(1), v)] += 1
    print(f"off-scale Padding/Gap/Radius literals: {off} of {total} checked "
          f"({off * 100 // max(total, 1)}%) across {len(per_file)} files")
    print("worst offenders:")
    for (call, v), n in worst_values.most_common(10):
        print(f"  {call}({v:g}): {n}")
    print("worst files:")
    for name, n in per_file.most_common(10):
        print(f"  {name}: {n}")
    return 0

if __name__ == "__main__":
    sys.exit(main())
