# 本地附件存储（M6）

图片字节与聊天文档分开保存：文档里只有内容地址，字节放在同一私有目录的
`blobs/` 下。桌面端是耐久副本；手机端是带上限的 LRU 缓存。两端都通过文档
同步用的那条连接补传和补取缺失的附件。

## 布局

```text
<settings>/docs/            # 桌面文档（workspace + 每个会话）
<settings>/docs/blobs/      # 桌面 blob，文件名 = SHA-256，不淘汰
<Application Support>/JijmMobile/docs/blobs/   # 手机 blob，256 MiB LRU
```

- 文件名必须是 64 位小写十六进制 SHA-256；其他 id 一律拒绝，避免路径穿越。
- 写入顺序是临时文件 → rename，半写文件不会被读到（桌面端在 rename 前
  fsync）。文件权限 0600。
- 桌面 `AppendChatItem` 先写 blob 再写任何文档 op：行永远不会引用本机拿不出
  的图片。磁盘写满返回 `ErrStorageFull`，整行被拒绝，已有 blob 仍可读。
- 手机 `BlobStore.put` 同样先落盘再排队；排队行的 blob id 在 LRU 淘汰时被
  pin 住（`keeping`），host 拿到之前不会丢。

## 字节怎么流动

- 手机在线发图：`chat.send` 带 base64 字节，host 立即落盘。在线发送不走 blob
  RPC；只剩内容地址的行由 `chat.image` 从同一份存储取图。
- 手机离线发图：字节进手机 blob store，行记为待同步；回连后 flush 用同一个
  item id 把文字和字节一起发出。字节缺失时整行保持排队，绝不退化成纯文字。
  排队行的 blob id 在 LRU 淘汰时被 pin 住（`keeping`）。
- 连接内的补传：host 把一条缺附件的 item 停在 `waiting_blob` 时推
  `blob.wanted`。手机在事件里把本机持有的 id 逐个 `blob.put`
  （`BlobUpload.upload`），按 host+id 去重，同一 host 的多个上传串行；桌面
  客户端在连接存续期间用一个 pump goroutine 消费同一事件，按 id 去重后逐个
  上传。
- 会话后的附件通道：手机每次 `sync` 会话成功后，先扫描本 host 绑定的 chat，
  把文档引用而本机缺失的附件按 `blob.get` 取回（256 KiB 一页，按 `next`
  读到 `eof`），再对 `kind=user`、作者是本机、exec 为
  `""`/`queued`/`waiting_blob` 的行做 `blob.check`（每批 ≤ 256 个 id），上传
  host 报告缺失且本机仍持有的 id。
  桌面客户端在每次成功会话后跑同样的两步；桌面端 pump 与 pass 共用一把
  per-host 锁，两个方向不会交错。连接断开期间错过的 `blob.wanted` 只要行还
  在 `queued`/`waiting_blob`，由这一步补上；已经超时成 `error` 的行要等
  `item.retry` 重新排队。
- 两端的传输参数一致：上传按 512 KiB 分块、单条 ≤ 32 MiB；下载按 256 KiB
  分页并从 offset 0 拼到 `eof`，落盘前重算 SHA-256，与 id 不符就丢弃。
  `storage_full` 或 `bad_request` 时用新的 `transfer_id` 从 `seq=0` 重试一次，
  第二次失败留给下一次会话。附件失败只记录在内部（桌面端 `lastErr`、手机端
  日志），不会让同步失败，也不写设置里的 `LastError`。
- 文档同步路径：host 在 `blob.check/put/get` 上提供同一份耐久存储（协议见
  [sync-wire](sync-wire.md)）。`blob.put` 单块 ≤ 512 KiB、整条 ≤ 32 MiB，
  host 按 `transfer_id` 组装、校验 SHA-256 后原子落盘；`blob.get` 按 offset
  分页，单页 ≤ 256 KiB。字节落盘会重扫引用它的 chat，`waiting_blob` 的行因此
  可以开跑。
- 手机收图：`chat.image` 拉取成功后同时写内存缓存和 blob store 的页缓存；
  之后离线或请求失败时先读本地缓存，再显示占位。
- host 重启后：文档里的 blob 引用由 `blobs/` 回答，`chat.image` 不再依赖内存
  里的图片数据。

## 桌面端的文档图片

聊天文档里的 `item.blob` 只带内容地址、名字和 media type，不带字节；投影出
的 `ChatImage` 带 `Placeholder` 标记（`internal/app/chatdocs.go`）。消息气泡的
`messageImageThumb` 在 `Source` 为空且 `BlobID` 非空时调用 `chatBlobImage`：

- 读取和解码在 UI 线程之外（`readChatBlobImage`），结果经 `submit` 回到 UI
  线程；解码后的图片按 blob id 进 LRU 缓存，上限 64 条 / 128 MiB，字节数按
  压缩字节加 RGBA 像素计。
- 存储里暂时没有的 blob 记为 waiting，不会每帧重读；再次进入该会话时重试
  一次。字节无法解码的 blob 记为 failed，本次运行不再重试。
- `putBlob` 存下新字节后调用 `blobStoredHook`；`forgetChatBlobImage` 丢掉该
  id 的缓存和两个负面标记并投递一次 UI 更新，正在画占位的气泡因此重绘为
  图片。手机上传和会话后的 `blob.get` 都走 `putBlob`，两条来路都会触发重绘。

## 旧路径

- 迁移完成后 `docStore()` 指向本地文档服务；`jijm.chats` / `jijm.projects`
  只作为本地文档服务实现的兼容名被读写，不再写 hc doc。
- 本地文档层打不开时 `docStore()` 返回 nil：宁可只读实时事件，也不回退到
  hc 写入。

## 当前限制

- 等待门禁的时间只在 host 内存里：30 s 无来源写 `error`（`blob_missing`），
  重启后重新计时。
- `blob.get` 没有断点续传状态，客户端从 offset 0 重新分页即可；`blob.put` 的
  final 一旦交给存储层，失败后要从 `seq=0` 重传，客户端因此换一个新的
  `transfer_id` 重来一次。
- `blob.wanted` 只投递给在线的作者设备；作者离线时事件丢失，行在超时前仍靠
  下一次成功会话的 `blob.check` 补送。
- 桌面 store 不淘汰、无 32 MiB 单文件之外的额外配额；磁盘满时
  `blob.put` 返回 `storage_full`，已有 blob 保持可读。
- 手机 store 是 256 MiB LRU：已取回但未排队的附件可能被淘汰，下一次成功会话
  会按文档引用重新取回；排队行的 id 不会被淘汰。
- 桌面图片缓存只覆盖消息气泡：缺失的 blob 在字节到达或重新进入会话前显示
  占位图标；无法解码的 blob 在本次运行内一直显示占位。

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
8. **客户端去重按连接、按 host，不做内容级全局去重。** 桌面端的 `uploaded`
   只记本连接已经送过的 id：重复的 `blob.wanted` 不再传，因为 host 的存储是
   内容寻址且耐久；下一次会话的主动 `blob.check` 不查这个集合，host 真丢字节
   时仍能修复。手机端在会话内用 `fetchingBlobIDs` / `uploadingBlobIDs` 去重，
   `AppModel` 的上传键是 `(host, id)`，同一份字节可以同时满足另一台 host。
   代价是换连接或下一次会话可能重复 `blob.check`/上传，内容寻址让重复写不占
   新空间。
9. **`storage_full` 或 `bad_request` 从 `seq=0` 重来一次，且只重来一次。**
   客户端为每次尝试换新的 `transfer_id`，避免继承 host 可能保留的旧块；第二次
   拒绝不再循环，留给下一次会话。代价是最多多传一条 blob 的字节；持续失败
   通常意味着存储或协议状态需要人工处理，无限重试只会放大它。
10. **附件失败不进用户界面。** 桌面端只写连接内的 `lastErr`，手机端只写
    `ConnectionLog`；会话成败和 `RemoteHostState.LastError` 都不受影响。代价
    是长期失败在设置里不可见，只能从日志发现；换来的是同步不会为一张图片
    反复报错或重连。
11. **桌面文档图片异步解码并单独缓存。** `chatBlobImage` 在 UI 线程只查缓存，
    未命中才起一个后台读取和解码，缓存上限 64 条 / 128 MiB；缺失的 blob 记为
    waiting，再次进入会话时重试一次，解码失败的 blob 本次运行不再重试。代价
    是首帧只有占位图标，且图片缓存预算与 blob store 的磁盘预算分开计算。
