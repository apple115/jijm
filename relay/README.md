# jijm-relay

给 jijm 移动端用的 Cloudflare 中转：一个 Worker 接 WebSocket，按 room 路由到
Durable Object。DO 只做字节透传，不解析、不落盘、不记录消息内容；聊天和终端
仍由两端的 PSK 派生 AEAD 保护。协议见
`docs/ryugi/specs/2026-11-10-cloudflare-relay-design.md` §8。

每个 room 一个 DO，最多 1 个主机和 8 台设备。主机先连、设备后连；知道 room
的人可以在 Mac 离线时抢占主机槽（TOFU），所以 room 按秘密处理。

## 部署

需要 Cloudflare 账户、已启用的 `workers.dev` 子域，以及 Node 20+。

```sh
cd relay
npm install
npx wrangler login   # 首次部署
npx wrangler deploy
```

`wrangler deploy` 输出形如：

```
https://jijm-relay.<你的子域>.workers.dev
```

把完整 URL 填到 jijm 设置（聊天头部齿轮）→ 移动端 → Cloudflare 中转 → URL，
打开开关。jijm 会自动生成 room 和 host_key；配对二维码/链接会带上中继地址，
手机无需单独设置。

- URL 用 `https://`，不带路径、不带末尾斜杠。
- 换 URL 或“重新生成房间”会让旧配对失效；重新扫码即可。
- 不需要在 Cloudflare 后台建 Durable Object 命名空间，`wrangler.toml` 里的
  `ROOMS` 绑定和 `new_sqlite_classes` 迁移会在首次部署时创建。
- 不要在 Mac 上开公网端口；主机只发起出站 WSS。

## 观察与排查

```sh
npx wrangler tail jijm-relay --format pretty
```

Worker 不打印 room、host_key 或 payload。`wrangler tail` 看到的是 Cloudflare
平台的请求元数据（时间、状态码等）；用它在配对失败时确认请求有没有到达
Worker（403 = host_key 不匹配，400 = room 格式错误，426 = 不是 WebSocket 升级）。

更细的用量看 Cloudflare 控制台 Workers & Pages → jijm-relay → Metrics。

## 免费计划限额

- 每个 WebSocket 消息（含设备的每个分片、主机的每个复用帧）都算一次 DO
  请求；免费计划的每日/每月额度以 Cloudflare 当前套餐为准，见控制台。
- 普通聊天、终端、Shell 的文本流量足够日常使用。
- 免费计划下 DO 空闲会被休眠/驱逐；本实现用 WebSocket Hibernation 和
  attachment 重建状态，重连不需要重新部署。

## Computer 镜像警告

中继模式下**默认关闭** Computer 画面（设置项“中转时允许电脑画面”）。

Computer 镜像每一帧都是一条 DO 请求，会快速消耗免费额度，也会占用移动网络
带宽。除非确实需要，不要打开；聊天、终端和 Shell 文本不受影响。

## 安全说明

- room 是 128 位秘密，随配对链接传递；泄露后请“重新生成房间”。
- host_key 只在 Mac 的 `mobile.json` 和 DO storage 的 SHA-256 哈希中出现，
  不进二维码，也不经过设备。
- 中继可见：room、设备 IP、连接时间和消息大小/频率、握手明文、之后的密文。
  中继看不到 PSK 和聊天/终端明文，也无法跨设备读流。

## 测试

```sh
cd relay
npm test
```

测试跑在 `@cloudflare/vitest-pool-workers` 里，覆盖双向转发、多设备隔离、
主机断线、错误 host_key、房间满、64 KiB 上限、休眠驱逐后的状态重建。

说明：该包 0.23.0 自带的 Miniflare 运行时只支持到 2026-08-22，而
`wrangler.toml` 按设计要求使用 `compatibility_date = "2026-11-01"`。因此
`package.json` 用 `overrides.miniflare` 固定到支持该日期的
`5.20261101.0-beta`；部署与测试使用同一兼容日期。包本身已提示更名为
`@cloudflare/vitest-plugin`，后续升级时一并迁移。
