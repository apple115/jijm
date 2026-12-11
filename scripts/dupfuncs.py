#!/usr/bin/env python3
"""Report Go functions whose bodies mostly agree with another function.

One feature written twice shows up as two functions with the same token
stream. This is a token-shingle scan over non-test Go files: for every pair
of functions whose shared 12-token windows cover at least --min of the
smaller body, print the pair. No AST, no type info, so a hit is a lead, not
proof: read both bodies before merging.

    scripts/dupfuncs.py                 # internal, cmd, relay by default
    scripts/dupfuncs.py --min 0.7
    scripts/dupfuncs.py internal/app    # scan one subtree
"""
import argparse
import itertools
import os
import re
import sys
from collections import defaultdict

TOK = re.compile(r'[A-Za-z_][A-Za-z_0-9]*|"[^"]*"|`[^`]*`|\S')
FUNC = re.compile(r'^func\s+(?:\([^)]*\)\s*)?([A-Za-z_0-9]+)', re.M)
COMMENT = re.compile(r'//[^\n]*')
SKIP_DIRS = {"node_modules", "testdata", "build", "ios", ".worktrees", ".git"}
WINDOW = 12


def functions(path):
    src = COMMENT.sub("", open(path, encoding="utf-8", errors="replace").read())
    starts = [(m.start(), m.group(1)) for m in FUNC.finditer(src)]
    for i, (pos, name) in enumerate(starts):
        end = starts[i + 1][0] if i + 1 < len(starts) else len(src)
        toks = TOK.findall(src[pos:end])
        if len(toks) > WINDOW * 3:
            yield name, pos, toks


def go_files(roots):
    for root in roots:
        for dp, dn, fn in os.walk(root):
            dn[:] = [d for d in dn if d not in SKIP_DIRS]
            for f in fn:
                if f.endswith(".go") and not f.endswith("_test.go"):
                    yield os.path.join(dp, f)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("roots", nargs="*", default=["internal", "cmd", "relay"])
    ap.add_argument("--min", type=float, default=0.6, help="smallest shared fraction to report")
    args = ap.parse_args()

    pool = []
    for path in go_files(args.roots):
        for name, pos, toks in functions(path):
            pool.append((name, path, pos, toks))

    # Only a window shared by many functions is generic glue; skipping those
    # keeps the scan linear in practice and the output readable.
    windows = defaultdict(list)
    for i, (_, _, _, toks) in enumerate(pool):
        for j in set(tuple(toks[j:j + WINDOW]) for j in range(len(toks) - WINDOW + 1)):
            windows[j].append(i)

    shared = defaultdict(int)
    for holders in windows.values():
        if len(holders) > 12:
            continue
        for a, b in itertools.combinations(sorted(set(holders)), 2):
            shared[(a, b)] += 1

    rows = []
    for (a, b), n in shared.items():
        if n < 15:
            continue
        nameA, pathA, _, toksA = pool[a]
        nameB, pathB, _, toksB = pool[b]
        frac = n / min(len(toksA) - WINDOW + 1, len(toksB) - WINDOW + 1)
        if frac >= args.min:
            rows.append((frac, n, len(toksA), nameA, pathA, nameB, pathB))

    for frac, n, size, nameA, pathA, nameB, pathB in sorted(rows, reverse=True):
        print(f"{frac:4.2f} shared={n:4d} {nameA}({size}) {pathA}  <->  {nameB} {pathB}")
    print(f"{len(rows)} pairs over {len(pool)} functions", file=sys.stderr)


if __name__ == "__main__":
    main()
