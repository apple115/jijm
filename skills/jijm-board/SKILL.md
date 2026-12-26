---
name: jijm-board
description: Read and write jijm native collaborative paper pages (doc pages + board pages + non-destructive hand-drawn ink annotations) on demand via jijm-host CLI or MCP.
---

# jijm Board (Collaborative Paper & Document)

Use this skill only when the user asks you to read, review, annotate, or update a jijm paper/board page. Nothing is injected automatically into conversations.

## Target Resolution

- Inside a jijm chat session, `JIJM_CHAT_ID` and `JIJM_BOARD_SOCKET` are already set passively.
- Outside a jijm session, pass `--chat <id>` (or `chat_id` in MCP); if omitted, it falls back to the active desktop chat.
- Operations go through the live `jijm-host` Unix socket when running (for real-time `board.ops` push to all devices), and fall back to local disk (`boards/<chat-id>.json`) when offline.

## CLI Usage

```sh
# List pages (doc + board tabs, stroke/ask/comment counts)
jijm-host board list [--chat ID]

# Read page JSON + spatial stroke clusters + rendered PNG path
jijm-host board read [--chat ID] [--page ID] [--no-image]

# Render composite PNG (width <= 1600px) and print local path
jijm-host board render [--chat ID] --page ID

# Create or update a doc page (reads []BoardOp JSON from file or stdin)
jijm-host board write-doc [--chat ID] [--page ID] [--title "Design"] --ops ops.json

# Create or update a board page (reads []BoardOp JSON from file or stdin)
jijm-host board write-board [--chat ID] [--page ID] [--title "Arch"] --ops ops.json

# Reply / resolve / reopen a comment, or settle an <ask> block with a note
jijm-host board comment [--chat ID] --page ID --action reply --comment CID --text "..."
jijm-host board comment [--chat ID] --page ID --action settle_ask --block BID --text "..."
```

## MCP Usage (optional stdio server)

```json
{
  "mcpServers": {
    "jijm_board": {
      "command": "jijm-host",
      "args": ["board-mcp"]
    }
  }
}
```

Tools: `board_list`, `board_read` (returns structured JSON + native PNG `image` block), `board_write_doc`, `board_write_board`, `board_comment`, `board_render`.

## Safety & Non-Destructive Rules

- All writes from CLI/MCP execute as `actor: "agent"`.
- The host hard-rejects deleting `author: "human"` ink strokes or overwriting human-submitted `<ask>` answers.
- When responding to a red-pen circle on a board page, add a `callout` node (`kind: "callout"`, `tone: "red"`, `pinned_to_node_id: "<hit_node_id>"`) next to the hit node rather than erasing or moving the user's ink.
- Always include concise, readable text; keep page titles short.
