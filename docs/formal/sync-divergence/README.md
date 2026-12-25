# 同步分歧死锁的 Quint 模型（2026-12-25 远程 workspace 卡死）

本目录只有建模产物。模型对象是 2026-12-25 远程 Linux workspace 上
新建会话消息一直执行不了的真实现场：本机→远程的 workspace 推送卡住
约 70 分钟后自愈。根因不是快照大小（1.08 MB 超过 1 MiB 单帧上限，
但走分块推送实测正常），也不是远程版本旧（HostAPI=14 与本机一致）。

## 死锁机制（模型动作一一对应）

| 模型元素 | 实现对应 |
|---|---|
| `va1/va2`、`vb1/vb2` | 两侧文档的版本向量（`doc.VV`，`Covers` 覆盖判定） |
| `fa*`、`fb*` | op 日志拆迁后的下界（`OpsSince` 的 floor 完整性） |
| `pullOpsToA` | 服务端 `handlePull` 日志完整时发增量 ops（修复后：不再要求 `localVV.Covers(pull.VV)`） |
| `pullSnapToA` | 日志不完整时发快照，拉取方在快照 VV 不覆盖本机 VV 时拒收（`applyResolvedPullReplies`） |
| `pushOpsToB` | 客户端 `pushLocalOps` 增量推送 |
| `pushSnapToB` | 覆盖式快照导入（`handleSnapshot` import 路径） |
| `mergeToB` | 分歧快照的合并导入（union VV；接收方日志不完整且 `SenderComplete=false` 时） |
| `NoSyncDeadlock` | 分歧状态必须存在一步同步进展；修复前三步全被门控挡住（拉被拒、推被 no-op ack、合并被完整性跳过），`exchangeDocument` 三轮后报错重拨、循环空转 |

镜像回归在 Go 侧钉住：`internal/hostcore/pairedsync_divergence_test.go`
（事故形状、双侧压实、无压实、仅远程压实四格矩阵），修复在
`internal/localsync/engine.go` 的 `handlePull`。

## 模型证明了什么、没证明什么

证明的是 VV 层协议规则（修复后）：任意分歧可达状态至少有一条同步
进展边，无死锁；旧拉取门控（变异 m1）与移除合并（变异 m2）都必须
能被 `NoSyncDeadlock` 检出，检不出即空转模型。
不证明 Go 代码逐行一致；内容合并语义、chunk 分块、zstd、分页、
1 MiB 帧限制、双向 worker（B 侧主动会话、手机中转）不在模型内。
B 侧主动会话只是同一组边的镜像，修复后不需要它也能收敛。

## 事故形状（见证 `w_IncidentShape`）

A 压实后在 devA 领先（fa1=va1），B 在 devB 有新 op 且日志完整
（fb2<vb2）。修复前：拉取被 VV 回退拒收且服务端不发 ops、推送在
"完整"分支被 no-op ack、合并被跳过 → 无进展边。修复后 `pullOpsToA`
先补齐 B 的 op，覆盖式快照随后导入成功。
