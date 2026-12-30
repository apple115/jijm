# Windows 版 jijm-host（Windows + WSL 双环境与高清 GPU 投屏）

以运行在 Windows 交互桌面会话的单一 `jijm-host.exe` 为宿主机 Host，通过 `//go:embed` 内嵌轻量 Linux 执行器在 WSL 内原生提供 ext4、`inotify`、`hc` 与编程引擎，并以独立 Rust sidecar `jijm-wincast.exe`（DXGI/WGC + D3D11 GPU 零拷贝裁切/NV12 + Media Foundation 硬件 H.264/HEVC + `SendInput`）补齐高清低延迟 Windows 投屏与远控。

- Design: `.ryugi/artifacts/document/windows-jijm-host/doc.xml`
- Read: `/opt/homebrew/bin/node /Users/apple115/.gemini/config/skills/artifacts-innei/app/adeck.cjs get --artifact document/windows-jijm-host --detail --project-dir /Users/apple115/Develop/jijm`
- Boards: none
- Approved: 2026-12-30
