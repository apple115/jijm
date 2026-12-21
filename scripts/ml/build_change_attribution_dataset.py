#!/usr/bin/env python3
"""Build the change-attribution candidate dataset from jijm chat documents.

The local model task is: given one shell tool call and one candidate path that
changed on disk, decide whether this command is responsible for that path.
Ground-truth positives come from the host-observed `files` refs in chat docs.
Commands without observed refs but with a confident rule-parsed write scope are
kept as weaker positives; safe read-only commands and mentions of other files
supply hard negatives. Synthetic events cover dynamic shell/Python shapes that
the deterministic parser deliberately leaves unknown.
"""
from __future__ import annotations

import argparse
import fnmatch
import glob
import hashlib
import json
import os
import posixpath
import random
import re
import time
from collections import Counter, defaultdict

SHELL_TOOLS = {"bash", "shell", "exec", "run_command", "codemode", "terminal"}
REPO_DEFAULT = os.path.expanduser("~/Develop/jijm")
DOCS_DEFAULT = os.path.expanduser("~/Library/Application Support/jijm/docs")
OUT_DEFAULT = os.path.expanduser("~/Library/Application Support/jijm/ml/change-attribution")

EXTENSIONS = (
    "go|mod|sum|swift|ts|tsx|js|jsx|mjs|cjs|py|rs|md|json|yaml|yml|toml|sql|css|scss|"
    "html|htm|sh|bash|zsh|txt|m|mm|h|hh|c|cc|cpp|java|kt|kts|rb|php|vue|svelte|lock|"
    "log|csv|xml|proto|graphql|gql|cfg|conf|ini|env|dart|lua|pl|scala|gradle|groovy|"
    "cs|fs|vb|asm|plist|storyboard|xib|pbxproj|xcscheme|xcworkspacedata|xcconfig|"
    "patch|diff|png|jpg|jpeg|gif|svg|pdf|webp|zip|gz"
)
PATH_RE = re.compile(
    rf"(?<![\w./@+\-])((?:\.{{1,2}}/|/)?(?:[\w.@+~\-]+/)*[\w.@+~\-]+\.(?:{EXTENSIONS}))(?![A-Za-z0-9_])"
)
SPECIAL_FILE_RE = re.compile(r"(?<![\w./\-])(Makefile|Dockerfile|README|LICENSE|Podfile|Gemfile|go\.mod|go\.sum)(?![\w./\-])")
WRITE_HINT_RE = re.compile(
    r"write_text|write_bytes|\.write\(|open\s*\(|cat\s*>>?|sed\s+-i|gofmt|go\s+fmt|"
    r"\brm\s|\bmv\s|\bcp\s|\btee\s|\btouch\s|truncate|git\s+(?:apply|checkout|restore|reset)|"
    r"\binstall\s|\bditto\s|unlink|shutil\.|os\.(?:remove|rename|replace)|\b(?:printf|echo)\b[^\n]*>"
)
READONLY_HINT_RE = re.compile(
    r"^\s*(?:cd\s+\S+\s*&&\s*)?(?:sed\s+-n|cat\s+(?!>)|rg\s|grep\s|git\s+(?:diff|status|log|show|branch)|"
    r"ls\s|find\s|head\s|tail\s|nl\s|wc\s|go\s+(?:test|vet|build)|node\s+--check|"
    r"xcodebuild\s|strings\s|stat\s|file\s|ls\s)"
)
BACKUP_SUFFIXES = (".bak", ".orig", ".tmp", ".temp", ".swp", ".swo", "~")


def norm_rel(raw: str, root: str) -> str | None:
    if not raw:
        return None
    s = raw.strip().strip("\"'`")
    s = s.rstrip(".,;:)")
    if not s or "://" in s or s.startswith("~"):
        return None
    root = root.rstrip("/")
    if s.startswith(root + "/"):
        s = s[len(root) + 1:]
    if s.startswith("/") or s.startswith("../") or s == "..":
        return None
    s = s.replace("\\", "/")
    s = posixpath.normpath(s)
    if s in ("", ".", "..") or s.startswith("../") or s.startswith("/"):
        return None
    low = s.lower()
    if any(low.endswith(x) for x in BACKUP_SUFFIXES):
        return None
    if s.startswith(".git/"):
        return None
    return s


def extract_path_tokens(text: str, root: str) -> list[str]:
    out: list[str] = []
    seen: set[str] = set()
    for m in PATH_RE.finditer(text):
        raw = m.group(1)
        # Skip URLs such as https://example.com/foo.js
        pre = text[max(0, m.start() - 3):m.start()]
        if "://" in pre:
            continue
        p = norm_rel(raw, root)
        if p and p not in seen:
            seen.add(p)
            out.append(p)
    for m in SPECIAL_FILE_RE.finditer(text):
        p = norm_rel(m.group(1), root)
        if p and p not in seen:
            seen.add(p)
            out.append(p)
    return out


def shell_tool_name(name: str) -> str:
    return str(name or "").lower().removeprefix("functions.")


def tool_command(inp) -> str:
    if isinstance(inp, str):
        try:
            inp = json.loads(inp)
        except Exception:
            return ""
    if not isinstance(inp, dict):
        return ""
    for key in ("command", "cmd", "commandline"):
        v = inp.get(key)
        if isinstance(v, str) and v.strip():
            return v
    return ""


def observed_paths(item: dict, root: str) -> list[str]:
    out: set[str] = set()
    for ref in item.get("files") or []:
        if not isinstance(ref, dict):
            continue
        if not (ref.get("tool") and not ref.get("dir")):
            continue
        if not (ref.get("patch") or ref.get("before_snapshot") or ref.get("after_snapshot")):
            continue
        p = norm_rel(str(ref.get("path") or ""), root)
        if p:
            out.add(p)
    return sorted(out)


def matches_claimed(path: str, claim: dict, root: str) -> bool:
    if not claim:
        return False
    exact = {norm_rel(x, root) for x in claim.get("exact") or []}
    if path in exact:
        return True
    for d in claim.get("dirs") or []:
        d = str(d).strip("/")
        if d in ("", ".") or path == d or path.startswith(d + "/"):
            return True
    for g in claim.get("globs") or []:
        if fnmatch.fnmatch(path, g) or fnmatch.fnmatch(posixpath.basename(path), g):
            return True
    return False


def load_docs(docs_dir: str, root: str):
    chats: dict[str, dict] = {}
    shell_total = 0
    for p in sorted(glob.glob(os.path.join(docs_dir, "chat-*.ops.jsonl"))):
        cid = os.path.basename(p)[len("chat-"):-len(".ops.jsonl")]
        try:
            mtime_ms = int(os.path.getmtime(p) * 1000)
        except OSError:
            mtime_ms = 0
        items: dict[str, dict] = {}
        with open(p, errors="ignore") as fh:
            for line in fh:
                if '"item.' not in line:
                    continue
                try:
                    o = json.loads(line)
                except Exception:
                    continue
                typ = o.get("type")
                pl = o.get("payload") or {}
                if typ == "item.add":
                    if pl.get("kind") != "tool":
                        continue
                    it = dict(pl)
                    it["id"] = pl.get("id", "")
                    items[it["id"]] = it
                elif typ == "item.field":
                    iid = pl.get("id")
                    it = items.get(iid)
                    if it is not None:
                        it[pl.get("field", "")] = pl.get("value")
        tools: list[dict] = []
        chat_time = mtime_ms
        for it in items.values():
            name = shell_tool_name(it.get("tool_name", ""))
            if name not in SHELL_TOOLS:
                continue
            shell_total += 1
            cmd = tool_command(it.get("tool_input"))
            if not cmd.strip():
                continue
            ts = it.get("created_ms") or 0
            if isinstance(ts, (int, float)) and ts > 0:
                chat_time = max(chat_time, int(ts))
            tools.append({
                "id": it.get("id", ""),
                "tool_name": name,
                "command": cmd,
                "observed": observed_paths(it, root),
                "done": bool(it.get("tool_done")),
                "ok": bool(it.get("tool_ok")),
                "created_ms": int(ts) if isinstance(ts, (int, float)) and ts else 0,
            })
        if tools:
            chats[cid] = {"id": cid, "time_ms": chat_time, "tools": tools}
    return chats, shell_total


def load_weak(path: str) -> dict[tuple[str, str], dict]:
    out: dict[tuple[str, str], dict] = {}
    with open(path, errors="ignore") as fh:
        for line in fh:
            try:
                o = json.loads(line)
            except Exception:
                continue
            key = (str(o.get("chat", "")), str(o.get("id", "")))
            out[key] = o
    return out


def readonly_eligible(cmd: str) -> bool:
    if "\n" in cmd or "<<" in cmd:
        return False
    if WRITE_HINT_RE.search(cmd):
        return False
    return bool(READONLY_HINT_RE.search(cmd))


def stable_hash(*parts: str) -> str:
    h = hashlib.sha1("|".join(parts).encode("utf-8", "ignore")).hexdigest()
    return h


def build_real_events(chats: dict, weak: dict, root: str):
    raw_events: list[dict] = []
    chat_positive_pool: dict[str, set[str]] = defaultdict(set)
    observed_total = scoped_total = 0
    for cid, chat in chats.items():
        for t in chat["tools"]:
            wi = weak.get((cid, t["id"])) or {}
            claim = wi.get("claim") or {}
            kind = claim.get("kind", "") if isinstance(claim, dict) else ""
            scope_unknown = bool(wi.get("scope_unknown"))
            observed = list(t["observed"])
            exact = sorted({p for p in (norm_rel(x, root) for x in (claim.get("exact") or [])) if p})

            if observed:
                positives = observed
                source = "observed"
                weight = 1.0
                observed_total += 1
            elif kind == "scoped" and exact:
                positives = exact
                source = "rule_scoped"
                weight = 0.65
                scoped_total += 1
            elif kind in ("scoped", "inferred") or scope_unknown:
                # A write the parser could not resolve; no trustworthy labels.
                continue
            elif readonly_eligible(t["command"]):
                positives = []
                source = "readonly_negative"
                weight = 0.45
            else:
                continue

            if positives:
                for p in positives:
                    chat_positive_pool[cid].add(p)

            raw_events.append({
                "chat_id": cid,
                "item_id": t["id"],
                "tool_name": t["tool_name"],
                "command": t["command"],
                "created_ms": t["created_ms"],
                "chat_time_ms": chat["time_ms"],
                "observed": bool(observed),
                "claim_kind": kind,
                "claim_exact": exact,
                "scope_unknown": scope_unknown,
                "positives": positives,
                "source": source,
                "weight": weight,
            })
    return raw_events, chat_positive_pool, observed_total, scoped_total


def assign_splits(events: list[dict]):
    # Group by chat so no chat leaks across train/val/test. The newest chats
    # are reserved for validation/test as a temporal holdout.
    by_chat: dict[str, list[int]] = defaultdict(list)
    chat_time: dict[str, int] = {}
    for i, ev in enumerate(events):
        by_chat[ev["chat_id"]].append(i)
        chat_time[ev["chat_id"]] = max(chat_time.get(ev["chat_id"], 0), ev["chat_time_ms"])
    total = len(events)
    target = max(1, total // 7)
    ordered = sorted(by_chat, key=lambda c: (chat_time[c], c), reverse=True)
    split_by_chat: dict[str, str] = {}
    val_n = test_n = 0
    for cid in ordered:
        n = len(by_chat[cid])
        if test_n < target:
            split_by_chat[cid] = "test"
            test_n += n
        elif val_n < target:
            split_by_chat[cid] = "val"
            val_n += n
        else:
            split_by_chat[cid] = "train"
    for ev in events:
        ev["split"] = split_by_chat[ev["chat_id"]]


def add_real_candidates(events: list[dict], chat_pool: dict[str, set[str]], root: str):
    all_positive = sorted({p for s in chat_pool.values() for p in s})
    global_rng = random.Random(20261221)
    for ev in events:
        cid = ev["chat_id"]
        ev_id = f"{cid}:{ev['item_id']}"
        positives = set(ev["positives"])
        claim = {"exact": ev.get("claim_exact") or []}
        negatives: dict[str, tuple[float, str]] = {}

        # 1. Paths mentioned by the command but not in the positive set. Only
        # trusted when the command has observed/rule positives or is a
        # conservatively recognized read-only command.
        tokens = extract_path_tokens(ev["command"], root)
        trusting_mentions = bool(positives) or ev["source"] == "readonly_negative"
        if trusting_mentions:
            for p in tokens:
                if len(negatives) >= (4 if ev["source"] == "readonly_negative" else 3):
                    break
                if p in positives:
                    continue
                if ev["positives"] and matches_claimed(p, claim, root):
                    continue
                neg_weight = 0.55 if ev["source"] == "readonly_negative" else 0.75
                negatives.setdefault(p, (neg_weight, "command_token"))

        if ev["source"] != "readonly_negative" and positives:
            # 2. Other files this same conversation touched: hard cross-command
            # negatives that teach selectivity during long agent turns.
            others = sorted(p for p in chat_pool.get(cid, set()) if p not in positives and p not in negatives)
            if others:
                others.sort(key=lambda p: stable_hash(ev_id, p))
                for p in others[:2]:
                    negatives[p] = (1.0, "same_chat_other")

            # 3. A small global negative keeps the model from treating a
            # candidate list of "all files this conversation changed" as
            # independent.
            if len(negatives) < 3 and all_positive:
                for _ in range(2):
                    p = all_positive[global_rng.randrange(len(all_positive))]
                    if p not in positives and p not in negatives:
                        negatives[p] = (0.3, "other_chat_file")
                    if len(negatives) >= 3:
                        break

        ev["event_id"] = ev_id
        ev["negatives"] = [
            {"path": p, "weight": w, "source": src}
            for p, (w, src) in sorted(negatives.items())
        ]


# --- synthetic generator -------------------------------------------------

SYN_DIRS = [
    "internal/app", "internal/hostcore", "internal/engine", "internal/remote",
    "internal/screencast", "cmd/jijm-host", "ios/JijmMobile/Views",
    "ios/JijmMobile/Model", "ios/JijmMobile/App", "ios/JijmMobileTests",
    "game-web-admin/src/views", "game-web-admin/src/api", "src/components",
    "pkg/util", "docs/design", "scripts",
]
SYN_EXTS = ["go", "swift", "ts", "tsx", "js", "py", "md", "json", "yaml", "yml", "html", "css", "sh", "rs", "vue"]
SYN_STEMS = [
    "session", "workbench", "sidebar", "status", "layout", "router", "parser",
    "attribution", "changes", "settings", "capture", "display", "chat", "client",
    "server", "model", "view", "test", "fixture", "pipeline", "config", "index",
]


def syn_paths(rng: random.Random, n: int) -> list[str]:
    out: list[str] = []
    seen: set[str] = set()
    while len(out) < n:
        d = rng.choice(SYN_DIRS)
        stem = rng.choice(SYN_STEMS) + rng.choice(["", "_util", "_panel", "_state", "_test", "_v2"])
        ext = rng.choice(SYN_EXTS)
        p = f"{d}/{stem}.{ext}"
        if p not in seen:
            seen.add(p)
            out.append(p)
    return out


def py_quote(s: str) -> str:
    return "'" + s.replace("'", "\\'") + "'"


def generate_synthetic(n_events: int, seed: int = 20261221):
    rng = random.Random(seed)
    events: list[dict] = []
    for idx in range(n_events):
        n_pos = rng.choice([1, 1, 1, 2, 2, 3])
        n_decoy = rng.choice([1, 1, 2, 2, 3])
        paths = syn_paths(rng, n_pos + n_decoy)
        pos, decoy = paths[:n_pos], paths[n_pos:]
        template = rng.randrange(14)
        cmd = ""
        if template == 0:
            # Classic Python in-place edit with a quoted fixture decoy.
            p = pos[0]
            d = decoy[0]
            cmd = (
                "python3 - <<'PY'\nfrom pathlib import Path\n"
                f"p = Path({py_quote(p)})\ns = p.read_text()\n"
                f"old = '''{d}\\nopen({py_quote(d)}, 'w').write('fixture')\\n'''\n"
                "s = s.replace('old', 'new')\np.write_text(s)\nPY\n"
                f"sed -n 1,20p {d}"
            )
        elif template == 1:
            # Multi-line path list + loop: dynamic for rule parsing.
            ps = "\n".join(f"    {py_quote(p)}," for p in pos)
            reads = "\n".join(f"print(open({py_quote(d)}).read())" for d in decoy)
            cmd = (
                "python3 - <<'PY'\nfrom pathlib import Path\n"
                f"paths = [\n{ps}\n]\n"
                "for p in paths:\n    s = Path(p).read_text()\n    Path(p).write_text(s.replace('a', 'b'))\n"
                f"{reads}\nPY"
            )
        elif template == 2:
            # Dict iteration + explicit mode variable.
            items = ", ".join(f"{py_quote(p)}: 'x'" for p in pos)
            dec = ", ".join(py_quote(d) for d in decoy)
            cmd = (
                "python3 - <<'PY'\nfrom pathlib import Path\n"
                f"files = {{{items}}}\nfor path, body in files.items():\n"
                "    with open(path, 'w') as f:\n        f.write(body)\n"
                f"for p in [{dec}]:\n    print(Path(p).read_text())\nPY"
            )
        elif template == 3:
            # Helper function calls carrying paths as arguments.
            body = "    Path(path).write_text(text)\n"
            calls = "\n".join(f"write({py_quote(p)}, {py_quote('v')})" for p in pos)
            reads = " ".join(f"cat {d};" for d in decoy)
            cmd = (
                f"python3 - <<'PY'\nfrom pathlib import Path\ndef write(path, text):\n{body}\n"
                f"{calls}\nPY\n{reads} echo done"
            )
        elif template == 4:
            # with open handle + sed read-only decoy.
            ps = [f"with open({py_quote(p)}, 'a') as f:\n    f.write('x\\n')" for p in pos]
            reads = [f"sed -n 's/foo/bar/p' {d}" for d in decoy]
            cmd = "python3 - <<'PY'\n" + "\n".join(ps) + "\nPY\n" + "\n".join(reads)
        elif template == 5:
            # io.open write + grep decoy.
            p = pos[0]
            d = decoy[0]
            cmd = (
                "python3 - <<'PY'\nimport io\n"
                f"p={py_quote(p)}\ns=io.open(p,encoding='utf-8').read()\n"
                "io.open(p,'w',encoding='utf-8').write(s.replace('x','y'))\n"
                "PY\n"
                f"rg -n 'x' {d} | head -5"
            )
        elif template == 6:
            # cat heredoc creating a file; decoy path appears in content.
            p = pos[0]
            d = decoy[0]
            cmd = (
                f"cat > {p} <<'EOF'\n"
                f"// mentions {d} and {pos[-1] if len(pos) > 1 else p}\n"
                "package demo\nfunc main() {}\nEOF"
            )
        elif template == 7:
            # Multiple shell writes + read-only decoy.
            parts = []
            for p in pos:
                parts.append(f"printf 'x\\n' >> {p}")
            for d in decoy:
                parts.append(f"sed -n 1,10p {d}")
            cmd = " && ".join(parts)
        elif template == 8:
            # sed -i (BSD empty suffix), backup removal, decoy read.
            p = pos[0]
            d = decoy[0]
            cmd = f"sed -i '' 's/old/new/' {p} && rm -f {p}.bak && grep -n old {d}"
        elif template == 9:
            # gofmt -w multiple .go targets plus read-only go test mentions decoy.
            go_pos = [p.rsplit(".", 1)[0] + ".go" for p in pos]
            d = decoy[0]
            cmd = "gofmt -w " + " ".join(go_pos) + f" && go test ./internal/app -run TestNothing && rg foo {d}"
            pos = go_pos
        elif template == 10:
            # shell loop variable + cd into a subdirectory.
            sub = pos[0].split("/", 1)[0]
            rels = [p.split("/", 1)[1] if "/" in p else p for p in pos]
            files = " ".join(rels)
            body = "\n".join(f"  printf 'x\\n' > \"$f\"" for _ in rels[:1])
            cmd = f"cd {sub} && for f in {files}; do\n{body}\ndone && sed -n 1,5p {decoy[0]}"
        elif template == 11:
            # rm / mv / cp mutations.
            if template == 11 and len(pos) >= 2:
                cmd = f"mv {pos[0]} {pos[1]} && rm -f {decoy[0]} && ls {decoy[-1]}"
            else:
                cmd = f"rm -f {pos[0]} && cat {decoy[0]} | head -5"
        elif template == 12:
            # Read-only hard negatives: command mentions candidate files only.
            cmd = rng.choice([
                f"cd /repo && sed -n 1,200p {decoy[0]} && rg -n foo {decoy[-1]} | head -20",
                f"git diff -- {decoy[0]} {decoy[-1]} | head -120",
                f"cat {decoy[0]}; echo ---; ls -la {decoy[-1]}",
                f"python3 - <<'PY'\nprint(open({py_quote(decoy[0])}).read())\nPY",
            ])
            pos = []
            n_decoy = len(decoy)
        else:
            # Write outside workspace only; repo paths are read-only decoys.
            p = "/tmp/demo/" + posixpath.basename(pos[0])
            reads = " && ".join(f"sed -n 1,10p {d}" for d in decoy)
            cmd = f"mkdir -p /tmp/demo && cat > {p} <<'EOF'\nhello\nEOF\n{reads}"
            pos = []
        events.append({
            "event_id": f"syn:{idx:07d}",
            "chat_id": f"syn-{idx // 25:05d}",
            "item_id": f"{idx:07d}",
            "source": "synthetic",
            "tool_name": "Bash",
            "command": cmd,
            "created_ms": 0,
            "chat_time_ms": 0,
            "positives": pos,
            "negatives": [{"path": d, "weight": 1.0, "source": "synthetic_decoy"} for d in decoy],
            "split": "synthetic_val" if idx % 20 == 0 else "synthetic_train",
        })
    return events


def event_pairs(events: list[dict], synthetic: bool = False) -> list[dict]:
    pairs: list[dict] = []
    for ev in events:
        for p in ev.get("positives") or []:
            pairs.append({
                "event_id": ev["event_id"],
                "chat_id": ev["chat_id"],
                "item_id": ev["item_id"],
                "candidate_path": p,
                "label": 1,
                "weight": ev.get("weight", 1.0),
                "source": ev.get("source", "synthetic"),
                "split": ev["split"],
            })
        for neg in ev.get("negatives") or []:
            p = neg.get("path") if isinstance(neg, dict) else neg
            if not p:
                continue
            pairs.append({
                "event_id": ev["event_id"],
                "chat_id": ev["chat_id"],
                "item_id": ev["item_id"],
                "candidate_path": p,
                "label": 0,
                "weight": float(neg.get("weight", 1.0)) if isinstance(neg, dict) else 1.0,
                "source": (neg.get("source", "negative") if isinstance(neg, dict) else "negative"),
                "split": ev["split"],
            })
    return pairs


def downsample_and_clean(events: list[dict]):
    # Drop negative-only events with no usable candidate, then cap how many
    # read-only negative events each split carries relative to positives so the
    # pair dataset is not swamped by trivial negatives.
    by_split: dict[str, list[dict]] = defaultdict(list)
    kept: list[dict] = []
    for ev in events:
        if not ev["positives"] and not ev["negatives"]:
            continue
        if not ev["positives"]:
            by_split[ev["split"]].append(ev)
        else:
            kept.append(ev)
    for split, negs in by_split.items():
        pos_events = sum(1 for ev in kept if ev["split"] == split and ev["positives"])
        limit = max(200, 4 * max(1, pos_events))
        if len(negs) > limit:
            negs.sort(key=lambda ev: stable_hash(ev["event_id"]))
            negs = negs[:limit]
        kept.extend(negs)
    kept.sort(key=lambda ev: (ev.get("chat_time_ms", 0), ev["event_id"]))
    return kept


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--docs", default=DOCS_DEFAULT)
    ap.add_argument("--weak-claims", required=True, help="JSONL from scripts/ml/export_claims.go")
    ap.add_argument("--root", default=REPO_DEFAULT)
    ap.add_argument("--out", default=OUT_DEFAULT)
    ap.add_argument("--synthetic-events", type=int, default=20000)
    ap.add_argument("--seed", type=int, default=20261221)
    args = ap.parse_args()
    os.makedirs(args.out, exist_ok=True)

    chats, shell_total = load_docs(args.docs, args.root)
    weak = load_weak(args.weak_claims)
    real_events, chat_pool, observed_total, scoped_total = build_real_events(chats, weak, args.root)
    assign_splits(real_events)
    add_real_candidates(real_events, chat_pool, args.root)
    real_events = downsample_and_clean(real_events)

    synth_events = generate_synthetic(args.synthetic_events, args.seed) if args.synthetic_events > 0 else []
    real_pairs = event_pairs(real_events, synthetic=False)
    synth_pairs = event_pairs(synth_events, synthetic=True)

    def dump(name: str, rows: list[dict]):
        with open(os.path.join(args.out, name), "w", encoding="utf-8") as fh:
            for row in rows:
                fh.write(json.dumps(row, ensure_ascii=False, separators=(",", ":")))
                fh.write("\n")

    dump("events.jsonl", real_events + synth_events)
    dump("pairs.jsonl", real_pairs + synth_pairs)
    dump("events_real.jsonl", real_events)
    dump("pairs_real.jsonl", real_pairs)
    dump("events_synthetic.jsonl", synth_events)
    dump("pairs_synthetic.jsonl", synth_pairs)

    def split_count(rows):
        return dict(Counter(r["split"] for r in rows))

    summary = {
        "generated_at": time.strftime("%Y-%m-%d %H:%M:%S"),
        "docs_dir": args.docs,
        "root": args.root,
        "docs_chats": len(chats),
        "shell_tool_calls": shell_total,
        "real": {
            "events": len(real_events),
            "pairs": len(real_pairs),
            "positive_pairs": sum(1 for p in real_pairs if p["label"] == 1),
            "negative_pairs": sum(1 for p in real_pairs if p["label"] == 0),
            "observed_gold_events": sum(1 for e in real_events if e["source"] == "observed"),
            "observed_gold_positive_pairs": sum(
                1 for e in real_events if e["source"] == "observed" for _ in e["positives"]
            ),
            "observed_gold_events_by_split": dict(Counter(
                e["split"] for e in real_events if e["source"] == "observed"
            )),
            "observed_gold_chats": len({e["chat_id"] for e in real_events if e["source"] == "observed"}),
            "positive_events": sum(1 for e in real_events if e["positives"]),
            "positive_events_by_split": dict(Counter(
                e["split"] for e in real_events if e["positives"]
            )),
            "rule_scoped_events": sum(1 for e in real_events if e["source"] == "rule_scoped"),
            "rule_scoped_positive_pairs": sum(
                1 for e in real_events if e["source"] == "rule_scoped" for _ in e["positives"]
            ),
            "readonly_negative_events": sum(1 for e in real_events if e["source"] == "readonly_negative"),
            "splits": split_count(real_events),
            "pair_splits": split_count(real_pairs),
            "label_sources": dict(Counter(p["source"] for p in real_pairs)),
        },
        "synthetic": {
            "events": len(synth_events),
            "pairs": len(synth_pairs),
            "positive_pairs": sum(1 for p in synth_pairs if p["label"] == 1),
            "negative_pairs": sum(1 for p in synth_pairs if p["label"] == 0),
            "splits": split_count(synth_events),
        },
        "total_pairs": len(real_pairs) + len(synth_pairs),
    }
    with open(os.path.join(args.out, "summary.json"), "w", encoding="utf-8") as fh:
        json.dump(summary, fh, ensure_ascii=False, indent=2)
    print(json.dumps(summary, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()
