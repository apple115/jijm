#!/usr/bin/env python3
"""Snap bare numeric Padding/Gap/Radius literals onto the token scale.

Migration rule (mirrors internal/ui/tokens.go):
  spacing: nearest step of 0,2,4,8,12,16,20,24,32,40,48,64 (ties up)
  radius:  nearest multiple of 4, minimum 4 for v>0; 999 stays pill
Numeric 0 and expressions (variables, calls) are left untouched.
Height is deliberately excluded: row/text heights are type metrics, not
spacing, and move to ControlHeight tokens separately.

Files in package ui (internal/ui/*.go) get bare token names; other files
get jui.<Token> and are skipped (reported) when they do not import
jijm/internal/ui as jui.

Usage: python3 scripts/token-codemod.py [--apply] [paths...]
Default paths: internal/ui and internal/app. Without --apply, dry-run.
"""
import pathlib, re, sys

ROOT = pathlib.Path(__file__).resolve().parent.parent
SPACE_SCALE = [0, 2, 4, 8, 12, 16, 20, 24, 32, 40, 48, 64]
SPACE_TOKEN = {2: "SpaceTight", 4: "Space4", 8: "Space8", 12: "Space12",
               16: "Space16", 20: "Space20", 24: "Space24", 32: "Space32",
               40: "Space40", 48: "Space48", 64: "Space64"}
RADIUS_TOKEN = {4: "RadiusXS", 8: "RadiusSM", 12: "RadiusMD", 16: "RadiusLG", 24: "RadiusXL"}

def snap_space(v):
    best, bestd = SPACE_SCALE[-1], 1e9
    for s in SPACE_SCALE:
        d = abs(s - v)
        if d <= bestd:
            best, bestd = s, d
    return best

def snap_radius(v):
    if v == 0:
        return 0
    return max(4, int(v / 4 + 0.5) * 4)

def convert(call, args, prefix):
    """Convert only whole arguments that are bare numeric literals.
    Expressions (size/2, centerY-3, vars) pass through untouched."""
    changed = 0
    parts = []
    for part in args.split(","):
        tok = part.strip()
        if not re.fullmatch(r"-?[0-9]+(?:\.[0-9]+)?", tok):
            parts.append(part)
            continue
        v = float(tok)
        if v == 0:
            parts.append(part)
            continue
        changed += 1
        if call == "Radius":
            if v >= 999:
                parts.append(prefix + "RadiusPill")
            else:
                s = snap_radius(v)
                parts.append(prefix + RADIUS_TOKEN[s] if s in RADIUS_TOKEN else str(s))
        else:
            s = snap_space(v)
            parts.append((prefix + SPACE_TOKEN[s]) if s in SPACE_TOKEN else ((prefix + "SpaceNone") if s == 0 else str(s)))
    return ", ".join(p.strip() if re.fullmatch(r"-?[0-9]+(?:\.[0-9]+)?", p.strip()) and float(p.strip()) != 0 else p for p in parts), changed

def process(path, apply):
    text = path.read_text(errors="ignore")
    is_ui_pkg = path.parent == ROOT / "internal" / "ui"
    if not is_ui_pkg and 'jui "jijm/internal/ui"' not in text:
        return 0, True
    prefix = "" if is_ui_pkg else "jui."
    total = 0
    def repl(m):
        nonlocal total
        new_args, n = convert(m.group(1), m.group(2), prefix)
        total += n
        return f"{m.group(1)}({new_args})"
    new_text = re.sub(r"\b(Padding|Gap|Radius)\(([^()]*)\)", repl, text)
    if apply and total:
        path.write_text(new_text)
    return total, False

def main():
    apply = "--apply" in sys.argv
    args = [a for a in sys.argv[1:] if a != "--apply"]
    targets = []
    for a in args or ["internal/ui", "internal/app"]:
        p = ROOT / a
        targets += sorted(p.rglob("*.go")) if p.is_dir() else [p]
    files = changed = 0
    skipped = []
    for f in targets:
        if "_test" in f.name or f.name == "tokens.go":
            continue
        n, skip = process(f, apply)
        if skip:
            skipped.append(str(f.relative_to(ROOT)))
        if n:
            files += 1
            changed += n
            print(f"{'applied' if apply else 'would change'}: {f.relative_to(ROOT)} ({n})")
    print(f"{changed} literals in {files} files; skipped (no jui import): {len(skipped)}")
    for s in skipped:
        print(f"  skipped: {s}")
    return 0

if __name__ == "__main__":
    sys.exit(main())
