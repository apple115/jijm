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
- 文档同步路径：host 在 `blob.check/put/get` 上提供同一份耐久存储（协议见
  [sync-wire](sync-wire.md)）。`blob.put` 单块 ≤ 512 KiB、整条 ≤ 32 MiB，
  host 按 `transfer_id` 组装、校验 SHA-256 后原子落盘；`blob.get` 按 offset
  分页，单页 ≤ 256 KiB。字节落盘会重扫引用它的 chat，`waiting_blob` 的行因此
  可以开跑。
- 手机收图：`chat.image` 拉取成功后同时写内存缓存和 blob store；之后离线或
  请求失败时先读本地缓存，再显示占位。
- host 重启后：文档里的 blob 引用由 `blobs/` 回答，`chat.image` 不再依赖内存
  里的图片数据。

## 旧路径

- 迁移完成后 `docStore()` 指向本地文档服务；`jijm.chats` / `jijm.projects`
  只作为本地文档服务实现的兼容名被读写，不再写 hc doc。
- 本地文档层打不开时 `docStore()` 返回 nil：宁可只读实时事件，也不回退到
  hc 写入。

## 当前限制

- host 的 blob RPC 已接通，手机端还没有上传/下载循环：手机发图仍随
  `chat.send` 内联，字节随 `chat.image` 取。协议先由 Go 客户端使用。
- 等待门禁的时间只在 host 内存里：30 s 无来源写 `error`（`blob_missing`），
  重启后重新计时。
- `blob.get` 没有断点续传状态，客户端按 `next` 重新请求即可；`blob.put` 的
  final 一旦交给存储层，失败后要从 `seq=0` 重传。
- 桌面 store 不淘汰、无 32 MiB 单文件之外的额外配额；磁盘满时
  `blob.put` 返回 `storage_full`，已有 blob 保持可读。

## Ledger（blob 传输的取舍）

1. **单条 blob 上限 32 MiB，单块上限 512 KiB。** 32 MiB 是一条聊天附件的
   合理上限，也界定了连接内组装缓冲；512 KiB 原始字节经 base64 后仍能放进
   一个 1 MiB 加密帧。
2. **读取按窗口做，不整条载入。** `blobstore.GetRange` 只读 offset/length
   覆盖的字节，`blob.get` 的 256 KiB 页因此不会为了 32 MiB 的 blob 分配整块
   内存。offset 越过末尾返回空页 + `eof`，不是错误。
3. **落盘前先验内容地址。** `App.BlobPut` 比较 SHA-256 与 `id`，不一致按
   `bad_request` 拒绝且不写任何文件；存储层仍保留自己的 id 校验和临时文件
   → fsync → rename 的原子写。
4. **空 blob 不接受。** 零字节没有可显示的附件语义，`blob.put` 直接拒绝；
   存储层本身仍可读任意已有文件。
5. **`storage_full` 是 typed error，不是字符串匹配。** `blobstore.ErrStorageFull`
   经 `App.BlobPut` 映射为 `remote.ErrStorageFull`，wire 码是
   `storage_full`；其它存储错误仍是 `internal`，避免把磁盘故障说成配额问题。
6. **落盘后重扫引用 chat。** `blob.put` 成功后只重扫文档里真的引用该 id 的
   chat，而不是整个工作区；这与 executor 的文档变更触发器是同一条路径。
7. **配额测试用真实的小配额 store。** 测试把文档服务的 `blobs` 换成
   `blobstore.Open(dir, 8)` 的实例，走完整哈希与写入路径，而不是伪造错误。
