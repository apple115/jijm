# Textual 0.5.0 (01b5187)

Vendored so jijm can carry two fixes:

- `UITextInteractionView` adds an activated `UITextSelectionDisplayInteraction` on iOS 17+, giving the native selection highlight, grab handles, and handle dragging. Upstream 0.5.0 relies on `UITextInteraction` alone, which draws the Copy/Share menu but no visible selection.
- `LiveTextLayoutCollection` rebases every fragment origin onto the first fragment. Navigation push transitions briefly lay content out offscreen, and the anchored origins captured during that pass stay stale, placing the selection model offscreen even though the Copy menu works.
- `.textual.copyAllText(_:)` adds a 复制整条 action to the system selection menu, so long-press stays dedicated to selection while whole-message copy remains one tap away. Markdown split into Mermaid segments passes the original message to every segment.

Only the library target is kept. Upstream tests, examples, and the snapshot-testing dependency are removed from `Package.swift`.
