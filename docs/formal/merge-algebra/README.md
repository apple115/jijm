# workspace 合并代数的 SMT（Z3）模型

本目录只有建模产物，不改动任何产品代码或 Go 测试。模型对象是
`internal/doc/workspace.go` 的 `localFieldWins`、`copyStamp`、
`overlayProject`、`overlayChat`、`overlayHost`、`overlayTerminalPreset`、
`mergeTombstone`、`NormalizeWorkspace`，以及 `internal/doc/doc.go` 的
`HLC.Compare`、`Stamp.After`。

- `MergeAlgebra.smt2` —— SMT-LIB2 模型与 13 条定律查询（每条查询断言定律的否定）
- `run.sh` —— 可重复执行：跑 z3 证明、校验全部结果、三条变异检验；无 z3 时打印跳过并 exit 0
- 本 README —— 证明了什么/没证明什么、SMT↔Go 对照表、定律表、真实输出、已知不对称与边界

## 这个验证证明了什么，没有证明什么

Z3 证明的是**合并代数本身**：对无界符号输入（未附加范围约束的 `Int` 与
`MaybeStamp` 构造子），每条定律写成 `(assert (not <law>))` 后得到 `unsat`，
意味着不存在任何反例赋值——这覆盖无限多个输入，而不是像 Go 属性测试那样
只抽样有限个用例。

它**不证明** Go 代码逐行实现了这个模型。JSON 编解码、`int64`/`uint32`
溢出范围、`map` 迭代顺序、并发/存储层、行级克隆与 `NormalizeWorkspace`
的 nil 清理都不在 SMT 模型里。代码与模型的符合性由 Go 测试承担：

- `internal/doc/workspace_merge_property_test.go`：
  `TestWorkspaceMergeTombstoneAbsorbing`、`TestWorkspaceMergeArchiveLWW`、
  `TestWorkspaceMergeIdempotentCommutative`、
  `TestWorkspaceMergeCharacterizationAsymmetries`、`FuzzWorkspaceMerge`
- `internal/doc/conformance_test.go` 与 `internal/doc/testdata/conformance/*.json`
  （并发字段、墓碑、乱序、相等 HLC 双向 `07`/`08`、先墓碑后创建 `09` 等向量）

模型的结论：在文档记录的合法性前提（`valid-values`）下，字段/归档合并的
值可交换；提交印章无条件可交换；合并幂等；墓碑吸收且不会复活；存在印章
压过缺失印章；缺失印章的落回规则、相等印章平局规则、`created_at`
先写者胜规则均与 Go 代码逐分支一致。同时模型**正面证明**了 Go 测试记录的
两处不对称（双方已删时保留目标侧 `deleted` 印章、相等印章两个非空值保留
目标侧），没有用前提把它们藏起来。

## 1. 模型概要

| SMT 名称 | 类型 | 对应 Go（稳定锚点，不写行号） |
|---|---|---|
| `Stamp` / `stamp-after` | datatype / Bool | `doc.HLC.Compare`（先 `MS` 后 `Counter` 字典序）与 `Stamp.After`（HLC 相等时 `s.Device > other.Device`） |
| `MaybeStamp`、`maybe-has`、`maybe-stamp` | datatype / Bool / Stamp | `Fields map[string]Stamp` 的 `stamp, ok := fields[name]` 查找与 `ok` 存在性 |
| `copy-stamp` | MaybeStamp × MaybeStamp → MaybeStamp | `copyStamp(dst, src, name)`：仅当 `src[name]` 存在时复制，否则目标不变 |
| `local-field-wins` | 6 参数 Bool | `localFieldWins(peer, local, name, peerEmpty, localEmpty)`，分支顺序逐条照搬 |
| `field-wins`、`field-merge-val`、`field-merge-stamp` | Bool / Int / MaybeStamp | `overlayProject` / `overlayChat` / `overlayHost` / `overlayTerminalPreset` 的 `mergeString` 与 int/bool 字段分支：`if localFieldWins(...) { *dst = src; copyStamp(...) }` |
| `archive-merge-val`、`archive-merge-stamp` | Int / MaybeStamp | `overlayChat` 的 `archived_at` 分支（`int64`，`ArchivedAt == 0` 视为空） |
| `created-merge-val`、`created-merge-stamp` | Int / MaybeStamp | `overlayProject` / `overlayChat` / `overlayTerminalPreset` 的 `created_at` 分支：`dst.CreatedAt == 0 && src.CreatedAt != 0` 才复制 |
| `tombstone-merge-deleted`、`tombstone-merge-stamp` | Bool / MaybeStamp | `mergeTombstone(dstFields, srcFields, &dst.Deleted, src.Deleted)` |
| `tie-shape`、`valid-values` | Bool | `workspace_merge_property_test.go` 的 `tieShape` 与生成器值选择前提，以及 `FuzzWorkspaceMerge` 对相等印章非空值的约束 |
| `dstStamp`、`srcStamp`、`dstVal`、`srcVal`、`dstDeleted`、`srcDeleted` | 自由常量 | 单个字段/墓碑的任意两方状态；不附加约束，由 z3 对所有取值证明 |
| —（无 SMT 对应） | — | `NormalizeWorkspace` 只修 nil map/slice、补行 ID、丢弃 nil 行，不合并字段值；`OverlayLocalState` 的行级判决（src 为 nil 跳过、dst 为 nil 直接克隆）与 map 迭代不在逐对建模范围内 |

### 编码要点

- **Go 参数命名与方向**：`localFieldWins` 形参名是 `(peer, local)`，但所有
  overlay 调用点传入 `(dst.Fields, src.Fields, ...)`：`peer` 实为**目标
  (dst)**，`local` 实为**传入方 (src)**。返回 `true` 表示传入方（第二参数）
  获胜，调用方执行 `*dstValue = srcValue` 与 `copyStamp(dst, src, name)`。
  因此 SMT 中：
  - 合并值 = `(ite field-wins srcVal dstVal)`；
  - 合并印章 = `(ite field-wins (copy-stamp dstStamp srcStamp) dstStamp)`。
- **存在性**：`MaybeStamp` 有 `absent` / `present(Stamp)` 两个构造子；不存在
  时 `maybe-stamp` 给出不影响比较的哑值，所有分支都由 `peerHas` / `localHas`
  守卫，与 Go 只在 `ok` 为真时访问 stamp 等价。
- **设备与 HLC 范围**：`Device` 建模为无约束 `Int`。Go 的字符串 `>` 是某个
  全序；合并定律只依赖“严格全序”的形态，对任意全序同构都成立。`MS`、
  `Counter` 也建模为无约束 `Int`（未加 `counter >= 0` / `ms >= 0` 约束），
  证明域比 Go 的 `int64`/`uint32` 更大，是更强的结论；范围限制不影响任何
  定律，故无需约束。
- **字段值抽象**：字段值统一抽象为 `Int`，`0` 表示各调用方的空值
  （字符串 `""`、`int64` 的 `0`、bool 的 `false`（调用方传 `!bool`）、
  slice/map/pointer 的 `len==0`/`nil`）；非零整数代表互不相同的非空值。
  合并只做空判断、整值复制与相等比较；对 `archived_at` 的 `int64` 值就是
  字面值，空即 `0`。
- **全称量化方式**：每条定律用自由常量写成一个断言
  `(assert (not <law>))` 后 `(check-sat)`。自由常量无任何约束，`unsat`
  等价于对所有取值该定律成立，规避了量词造成的 `unknown`，也不同于有界抽样。

## 2. 定律表（全部期望 `unsat`）

| SMT 定律 | 内容 | 对应实现分支 |
|---|---|---|
| `L01_tombstone_absorbing` | `merged.deleted = dstDeleted ∨ srcDeleted`（双向）；任一侧已删则合并结果已删；一旦已删，与任何对端双向合并都不复活 | `mergeTombstone` 的 `*dstDeleted = true` 与提前返回 |
| `L02_tombstone_stamp_rule` | 仅当 `!dstDeleted && srcDeleted` 时按 `copyStamp` 复制 `deleted` 印章；否则目标印章不变 | `mergeTombstone` 的守卫与 `copyStamp` |
| `L03_tombstone_deleted_stamp_keeps_destination` | 双方都已删时保留目标侧 `deleted` 印章（**已知不对称**） | `mergeTombstone` 在 `*dstDeleted` 为真时提前返回 |
| `L04_archive_newer_stamp_wins` | 双方都有 `archived_at` 印章：`src > dst` 取 src 值与印章；`dst > src` 取 dst 值与印章 | `overlayChat` 的 `archived_at` 分支 + `Stamp.After` |
| `L05_archive_equal_stamp_both_nonempty_keeps_destination` | 相等印章、两个非空值：保留目标侧值与印章（无条件；在 `valid-values` 下两值相等，故等于共同值） | `localFieldWins` 平局落回 `peerEmpty && !localEmpty` 为假 |
| `L06_archive_equal_stamp_one_zero_nonempty_wins` | 相等印章、一侧 0 一侧非 0：非空侧赢得值与印章（lossy replica 形状）；两侧都为 0 保持 0 与目标印章 | `localFieldWins` 平局落回：目标空且源非空才复制 |
| `L07_missing_vs_present` | 一侧有印章、另一侧缺失：有印章侧赢得值与印章，与值/空否无关（双向；通用字段，含 `archived_at`） | `localFieldWins` 前两条分支 |
| `L08_both_absent_fallback` | 双方都无 `archived_at` 印章：合并印章仍缺失；值按平局落回——仅 `dst==0 && src!=0` 取 src，否则取 dst（含双方都缺失且为不同非空值时保留目标） | `localFieldWins` 末行 `peerEmpty && !localEmpty` 与 `copyStamp` 无键不复制 |
| `L09_commutativity_value_valid` | 在 `valid-values` 下，字段与 `archived_at` 的合并值双向相等 | `localFieldWins` 在前提排除“平局+两个不同非空值”后可交换 |
| `L10_commutativity_stamp_unconditional` | 字段合并提交的印章条目无条件可交换（较晚印章双向胜、相等即同印章、存在胜缺失、双缺失仍缺失） | `localFieldWins` + `copyStamp` |
| `L11_idempotence` | `merge(x,x)` 保持值、`deleted` 标志与印章存在性（字段、`archived_at`、墓碑、`created_at` 均无条件幂等） | 各合并函数在双方为同侧状态时不变 |
| `L12_created_first_writer_wins` | `created_at` 分支：`dst==0 && src!=0` 复制值与 `copyStamp`；`dst!=0` 保留 dst 值与印章；两侧 0 保持 0 与目标印章（两个不同非零值保留目标，故一般不交换） | `overlayProject` / `overlayChat` / `overlayTerminalPreset` 的 `created_at` 分支 |
| `L13_created_commutes_single_write` | 至多一侧有创建写（另一侧为 0）且印章只出现在非零值上时，`created_at` 的值与印章双向可交换 | 同上 |

## 3. 已知不对称与前提

`TestWorkspaceMergeCharacterizationAsymmetries` 文档化的两处不对称在模型里
都被**正面证明**（不是假设掉）：

1. **双方已删时 `deleted` 印章保留目标侧**（`L03`）：`merge(a,b)` 保留
   `a.Fields["deleted"]`，`merge(b,a)` 保留 `b` 的，即使一侧印章更晚。
   `Deleted` 标志本身仍双向吸收（`L01`）。原因是 `mergeTombstone` 在
   `*dstDeleted` 为真时直接返回，不比较 `deleted` 印章。
2. **相等印章且两个非空值保留目标侧**（`L05`）：`merge(a,b)` 得 `a` 值，
   `merge(b,a)` 得 `b` 值。`localFieldWins` 只在平局时比较空值
   （`peerEmpty && !localEmpty`），非空对非空直接保留目标。双方都缺失印章
   且为不同非空值时同样保留目标（`L08` 的精确落回式）。
3. **`created_at` 两个非零值保留目标侧**（`L12`）：代码只看 `dst == 0`
   且不做印章比较，`merge(a,b)`/`merge(b,a)` 在两个不同非零值时各得目标值，
   因此一般不交换；仅在至多一侧有写（且印章与值一致）时可交换（`L13`）。

因此可交换性定律 `L09` 必须带前提 `valid-values`（与 Go 属性测试生成器
`tieShape` 一致）：

> 若两枚印章结构相同（都存在且相等）或都不存在，则
> `dstVal == 0 ∨ srcVal == 0 ∨ dstVal == srcVal`（等价于
> `dstEmpty || srcEmpty || dstVal == srcVal`）。

这个前提同时排除了“双缺失 + 两个不同非空值”（两者印章同属平局形态，
且两个值都非空且不等，条件为假），也排除了“相等印章 + 两个不同非空值”。
`FuzzWorkspaceMerge` 对相等印章非空归档值也做了同样修正（改为相等或一侧为
0）。`L10` 则说明提交印章的可交换性**不需要**前提。

## 4. 如何运行

```sh
cd docs/formal/merge-algebra
bash -n run.sh
./run.sh                      # 也可从仓库根目录 bash docs/formal/merge-algebra/run.sh

# 无 z3 跳过分支（exit 0，打印 skipped (no z3 on PATH)）
env PATH=/usr/bin:/bin bash docs/formal/merge-algebra/run.sh
```

`run.sh` 是 `set -euo pipefail`，会自动 `cd` 到脚本所在目录，因此从任何目录
调用都可以。z3 查找顺序：先 `command -v z3`，缺失时回退到
`/opt/homebrew/bin/z3`（若可执行）；为了能在装有 Homebrew z3 的机器上按上面
的最小 PATH 探针演示跳过分支，`PATH` 恰为 `/usr/bin:/bin` 时不走 Homebrew
回退。所有 z3 调用前清掉失效代理变量（`env -u http_proxy …`）。z3 只读取
`MergeAlgebra.smt2`；变异副本只写到 `mktemp -d` 目录并在退出时删除，仓库内
不落任何生成文件。

真实输出（本机实测 z3 5.1.0，`bash docs/formal/merge-algebra/run.sh`，exit 0）：

```
================================================================
== z3 proof: MergeAlgebra.smt2 (13 laws, each must be unsat)
   L01_tombstone_absorbing                                    unsat
   L02_tombstone_stamp_rule                                   unsat
   L03_tombstone_deleted_stamp_keeps_destination              unsat
   L04_archive_newer_stamp_wins                               unsat
   L05_archive_equal_stamp_both_nonempty_keeps_destination    unsat
   L06_archive_equal_stamp_one_zero_nonempty_wins             unsat
   L07_missing_vs_present                                     unsat
   L08_both_absent_fallback                                   unsat
   L09_commutativity_value_valid                              unsat
   L10_commutativity_stamp_unconditional                      unsat
   L11_idempotence                                            unsat
   L12_created_first_writer_wins                              unsat
   L13_created_commutes_single_write                          unsat

================================================================
== mutation checks (each broken copy must flip its target law to sat)
   ok: m1_equal_stamp_tie_dropped breaks L06_archive_equal_stamp_one_zero_nonempty_wins (sat); sat laws: L06_archive_equal_stamp_one_zero_nonempty_wins L08_both_absent_fallback L09_commutativity_value_valid
   ok: m2_tombstone_merge_nonabsorbing breaks L01_tombstone_absorbing (sat); sat laws: L01_tombstone_absorbing
   ok: m3_non_lexicographic_stamp_compare breaks L10_commutativity_stamp_unconditional (sat); sat laws: L09_commutativity_value_valid L10_commutativity_stamp_unconditional

================================================================
== done
all 13 laws are unsat over unconstrained symbolic inputs;
every mutation flipped its target law to sat.
```

无 z3 探针输出（exit 0）：

```
merge-algebra proof: skipped (no z3 on PATH)
```

## 5. 变异检验

| 变异 | 破坏点 | 目标定律翻转 |
|---|---|---|
| `m1_equal_stamp_tie_dropped` | `local-field-wins` 平局落回 `(and peerEmpty (not localEmpty))` 改为 `false` | `L06`（连带 `L08`、`L09`）变 `sat`：相等印章下非空不再填满空值，双方都缺失时也不复制 |
| `m2_tombstone_merge_nonabsorbing` | `tombstone-merge-deleted` 的 `or` 改为 `and`（须双方都删才删） | `L01` 变 `sat`：一侧删除不再吸收 |
| `m3_non_lexicographic_stamp_compare` | `stamp-after` 退化为仅比较 `MS`（丢掉 `Counter`/`Device` 的字典序决胜） | `L10`（连带 `L09`）变 `sat`：同 MS 不同印章不再全序，提交印章不再可交换 |

三条变异副本由 `perl -0pi` 在 mktemp 目录修改；`run.sh` 校验每条变异确实改动
了文件、且目标定律结果翻转为 `sat`，否则打印失败并 exit 1。变异结果说明
“全部 `unsat`”不是空转。

## 6. 已知边界

- **单字段/单行抽象**：每次定律只建模一个字段（或 `archived_at`、`created_at`、
  墓碑）在两份行状态间的合并；行级 map 合并、`OverlayLocalState` 的 nil
  dst 克隆/nil src 跳过、多字段组合与顺序不在模型里，由 Go 属性测试覆盖。
- **值域抽象**：字符串/bool/指针等值被单射抽象为非零 `Int`，只保留“空 vs
  非空”和相等关系；不建模真实字符串内容、bool 只取真/假（true 用 1，false
  用 0 即空）、slice 元素或 JSON 编码。
- **范围与全序**：`MS`、`Counter`、`Device` 均为无约束 `Int`，未编码
  `int64`/`uint32` 上下界，也未编码 HLC 时钟生成器的单调性；`Device` 仅用
  全序比较，不涉及字符串逐字节比较的实现细节。
- **印章合法性不假设**：模型允许任意“无印章但值非零”或“有印章但值为 0”
  的组合；`L13` 显式加入了 `created_at` 印章只出现在非零值上的良构前提，
  其余定律对任意印章存在性组合成立。
- **不证明 Go 实现一致**：SMT 与 Go 的对应是人工对照表；若 Go 分支改动，
  `MergeAlgebra.smt2` 需同步人工更新（本目录的 `run.sh` 只验证模型内部定律，
  不读取 Go 源码）。
