# iOS file sheet header

Status: approved 2026-12-01 (user direction; reference: Apple's sheet chrome).
Applies to: the file preview sheet opened from a chat link and the workbench 文件 sheet.

## 1. Goal

The file sheet's top area reads as System chrome, not as a custom toolbar: the
close control is Apple's circular X, and the file identity block (icon, name,
directory) is laid out like a native document header. Both entry points — the
chat-linked sheet and the workbench 文件 sheet — draw the same header.

## 2. Rules

- Header: 56 pt tall, `Theme.surface` background, hairline underneath.
- Close: a 30 pt circle filled with `Theme.raise`, `xmark` at 12.5 pt semibold
  in `Theme.muted`, inside a 44 pt hit area, pinned to the trailing edge.
  This is the sheet's only always-present control.
- Back: the same circle with `chevron.left`, shown only when the page was
  entered from another file (`canGoBack`), pinned to the leading edge.
- File identity: 15 pt SF Symbol in a 20 pt column (`Theme.muted`; `Theme.accent`
  for directories), then the file name at `.headline` and the directory at
  `.caption2` monospaced `Theme.muted`, truncated from the head. The block takes
  the remaining width between the controls.
- Markdown files keep the 预览/源码 capsule between the identity block and the
  close control.
- Padding: leading 16 (8 when a back control is present), trailing 8.
- Code token colors are unchanged by this spec; the file body keeps its current
  palette.

## 3. Non-goals

Sheet detents, drag indicator, code highlighting colors, the file body layout,
and the chat code block styling.

## 4. Code

`ChatFilePage.fileHeader` and `ChatFilePage.circleControl` in
`ios/JijmMobile/Views/ChatFilesView.swift`. The old `workbenchFileHeader`
variant is removed; both presenters use `fileHeader`.

## 5. Evidence

- Simulator build passes; header rendered in light and dark via ImageRenderer
  (circular controls, title/path alignment).
- Device install and user check follow the same build.
