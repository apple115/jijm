#!/usr/bin/env python3
"""One-time migration from the retired projection cache to the
document library's durable local write queue.

Reads a pre-retirement gui-cache/projection.db and appends replay
entries to local-write-queue.jsonl in the same gui-cache directory:

  - outbox rows queued by older builds become append_chat_item
    entries (queued/sending as queued deposits, failed as plain
    history; sent rows are dropped -- they already executed).
  - kv pending_presentations become create_chat_row entries with
    the title/archived changes folded into the cached chat row.
  - kv pending_doc_deletes become remove_chat entries.

Everything is idempotent on replay (document ids dedup in the doc
core, tombstones absorb), so running this twice is safe. The
projection.db itself is left untouched; delete it by hand once the
queue has drained.

Usage: migrate-projection.py PROJECTION_DB [GUI_CACHE_DIR]
GUI_CACHE_DIR defaults to the db file's directory.
"""

import base64
import json
import sqlite3
import sys
import time
from datetime import datetime, timezone
from pathlib import Path


def kv_get(con, key):
    row = con.execute("SELECT value FROM kv WHERE key = ?", (key,)).fetchone()
    if row is None:
        return None
    return row[0]


def rfc3339(ms):
    return datetime.fromtimestamp(ms / 1000.0, tz=timezone.utc).isoformat().replace("+00:00", "Z")


def b64(data):
    if not data:
        return None
    if isinstance(data, str):
        data = data.encode()
    return base64.b64encode(data).decode()


def main():
    if len(sys.argv) < 2:
        print(__doc__)
        return 2
    db_path = Path(sys.argv[1])
    cache_dir = Path(sys.argv[2]) if len(sys.argv) > 2 else db_path.parent
    con = sqlite3.connect(f"file:{db_path}?mode=ro", uri=True)
    now_ms = int(time.time() * 1000)

    entries = []

    # Pending presentations: fold title/archived into the cached chat row.
    chats_by_id = {}
    raw_chats = kv_get(con, "chats")
    if raw_chats:
        try:
            for chat in json.loads(raw_chats).get("chats", []):
                chats_by_id[chat.get("id", "")] = chat
        except Exception as exc:
            print(f"warning: cannot parse kv chats: {exc}", file=sys.stderr)
    raw_pres = kv_get(con, "pending_presentations")
    presentations = json.loads(raw_pres) if raw_pres else []
    seen_pres_chats = []
    for pres in presentations:
        cid = pres.get("chat_id", "")
        if cid in seen_pres_chats:
            continue
        seen_pres_chats.append(cid)
    for cid in seen_pres_chats:
        chat = chats_by_id.get(cid)
        if chat is None:
            print(f"warning: pending presentation for unknown chat {cid}, skipped", file=sys.stderr)
            continue
        merged = dict(chat)
        for pres in presentations:
            if pres.get("chat_id") != cid:
                continue
            if pres.get("title") is not None:
                merged["title"] = pres["title"]
                merged["title_locked"] = True
                merged["auto_title"] = False
            if pres.get("archived") is not None:
                if pres["archived"]:
                    merged["archived_at"] = now_ms
                else:
                    merged.pop("archived_at", None)
        entries.append({"op": "create_chat_row", "chat_id": cid, "chat": merged, "queued_at_ms": now_ms})

    # Pending doc deletes become tombstone ops.
    raw_dels = kv_get(con, "pending_doc_deletes")
    for cid in (json.loads(raw_dels) if raw_dels else []):
        entries.append({"op": "remove_chat", "chat_id": cid, "queued_at_ms": now_ms})

    # Legacy outbox rows need their chat rows landed first: the
    # append replays against the document library, which routes by
    # the workspace binding row.
    outbox_chat_ids = []
    for (cid,) in con.execute(
        "SELECT DISTINCT chat_id FROM outbox WHERE state != 'sent' ORDER BY chat_id"
    ).fetchall():
        if cid and cid not in seen_pres_chats:
            outbox_chat_ids.append(cid)
    for cid in outbox_chat_ids:
        chat = chats_by_id.get(cid)
        if chat is None:
            print(f"warning: outbox chat {cid} missing from cached chats, its rows will not migrate", file=sys.stderr)
            continue
        entries.append({"op": "create_chat_row", "chat_id": cid, "chat": chat, "queued_at_ms": now_ms})

    rows = con.execute(
        "SELECT id, chat_id, item_id, text, images, attachments, created_ms, state "
        "FROM outbox ORDER BY created_ms, id"
    ).fetchall()
    skipped_sent = 0
    known_outbox_chats = {cid for cid in outbox_chat_ids if cid in chats_by_id}
    for _id, chat_id, item_id, text, images_json, attachments_json, created_ms, state in rows:
        if state == "sent":
            skipped_sent += 1
            continue
        if chat_id not in known_outbox_chats:
            skipped_sent += 1
            continue
        images = []
        for img in json.loads(images_json or "[]"):
            images.append({
                "Name": img.get("name", ""),
                "MediaType": img.get("media_type", ""),
                "Data": b64(img.get("data")),
                "Source": None,
                "Placeholder": False,
                "BlobID": img.get("blob_id", ""),
            })
        attachments = []
        for att in json.loads(attachments_json or "[]"):
            attachments.append({
                "Name": att.get("name", ""),
                "MediaType": att.get("media_type", ""),
                "Size": att.get("size", 0),
                "BlobID": att.get("blob_id", ""),
                "Data": b64(att.get("data")),
                "Placeholder": False,
            })
        item = {
            "ID": item_id,
            "DocID": item_id,
            "ReplyTo": "",
            "Kind": "user",
            "Text": text,
            "RunID": "",
            "Time": rfc3339(created_ms),
            "Subagent": False,
            "Images": images,
            "Attachments": attachments,
        }
        if state in ("queued", "sending"):
            item["ExecState"] = "queued"
        entries.append({
            "op": "append_chat_item",
            "chat_id": chat_id,
            "item": item,
            "queued_at_ms": now_ms,
        })

    if entries:
        cache_dir.mkdir(parents=True, exist_ok=True)
        out_path = cache_dir / "local-write-queue.jsonl"
        with open(out_path, "a", encoding="utf-8") as fh:
            for entry in entries:
                fh.write(json.dumps(entry, ensure_ascii=False, separators=(",", ":")) + "\n")

    kinds = {}
    for e in entries:
        kinds[e["op"]] = kinds.get(e["op"], 0) + 1
    print(f"migrated {sum(kinds.values())} entries {kinds} (skipped {skipped_sent} sent outbox rows)")
    print(f"queue file: {cache_dir / 'local-write-queue.jsonl'}")
    print("projection.db left untouched; delete it once the queue has drained.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
