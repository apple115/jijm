# Chat /btw · 临时旁白设计与实现方案

为 jijm 对话新增 host 级 `/btw` 临时旁白能力（基于主会话 `--resume --fork-session --no-session-persistence` 分叉运行，支持多轮追问、长内容展开与 local/remote 对等）。

- Design: `.ryugi/artifacts/document/chat-btw/doc.xml`
- Read: `ryugi get --artifact document/chat-btw --detail --project-dir /Users/apple115/Develop/jijm` (through the ryugi:artifacts launcher)
- Boards: `chat-btw` (`float-card`, `a1-shared-composer`, `l1-expand-fold`)
- Approved: 2026-11-22
