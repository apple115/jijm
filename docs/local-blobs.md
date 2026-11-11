# 本地附件存储（M6）

图片字节与聊天文档分开保存：文档里只有内容地址，字节放在同一私有目录的
`blobs/` 下。桌面端是绑定会话的耐久副本；手机端是带上限的 LRU 缓存，并负责
把离线排队的图片在回连时送到 host。

## 布局

```text
<settings>/docs/            # 桌面文档（workspace + 每个会话）
<settings>/docs/blobs/      # 桌面 blob，文件名 = SHA-256，不淘汰
<Application Support>/JijmMobile/docs/blobs/   # 手机 blob，256 MiB LRU
```

- 文件名必须是 64 位小写十六进制 SHA-256；其他 id 一律拒绝，避免路径穿越。
- 写入顺序是临时文件 → fsync → rename；半写文件不会被读到。文件权限 0600。
- 桌面 `AppendChatItem` 先写 blob 再写任何文档 op：行永远不会引用本机拿不出
  的图片。磁盘写满返回 `ErrStorageFull`，整行被拒绝，已有 blob 仍可读。
- 手机 `BlobStore.put` 同样先落盘再排队；排队行的 blob id 在 LRU 淘汰时被
  pin 住（`keeping`），host 拿到之前不会丢。

## 字节怎么流动

- 手机在线发图：`chat.send` 带 base64 字节，host 立即落盘。
- 手机离线发图：字节进手机 blob store，行记为待同步；回连后 flush 用同一个
  item id 把文字和字节一起发出。字节缺失时整行保持排队，绝不退化成纯文字。
- 手机收图：`chat.image` 拉取成功后同时写内存缓存和 blob store；之后离线或
  请求失败时先读本地缓存，再显示占位。
- host 重启后：文档里的 blob 引用由 `blobs/` 回答，`chat.image` 不再依赖内存
  里的图片数据。

## 旧路径

- 迁移完成后 `docStore()` 指向本地文档服务；`jijm.chats` / `jijm.projects`
  只作为本地文档服务实现的兼容名被读写，不再写 hc doc。
- 本地文档层打不开时 `docStore()` 返回 nil：宁可只读实时事件，也不回退到
  hc 写入。

## 暂缓

- 独立的 `blob.check / blob.put / blob.get` 分块协议延后到文档同步真正携带
  blob 引用时再加；今天字节随 `chat.send` 走、随 `chat.image` 取，单独实现
  只会是死代码。
- `waiting_blob` / `blob_missing` 的执行前门禁同样依赖文档同步带来的 blob
  引用；当前手机发出的行总是自带字节，host 不会缺附件执行。
