# 投屏管线 Benchmark（基线与改后对比）

目的：远程桌面优化（编码器 GOP/码率策略、包级拥塞反馈、帧丢弃语义）改动前后
在同一 harness、同一条件下对比。基线数值必须先于改动记录，改动后复测同表。

设计参考：TailRemote / TailRTC（TWCC-GCC 包级 BWE + 近无限 GOP 按需关键帧 +
整帧准入丢弃）。本 benchmark 只测 jijm 自身行为，不引用其自测数字。

## 两个 harness

### 1. Delivery bench（端到端，合成帧）

`internal/remote/cast_bench_test.go`，`JIJM_CAST_BENCH=1` 门控，真实时运行。

```sh
JIJM_CAST_BENCH=1 go test ./internal/remote/ -run TestCastDeliveryBenchmark -count=1 -v
# 可选：JIJM_CAST_BENCH_SECS=20s 拉长每场景（默认 12s）
```

- 合成后端（`castBenchBackend`）以 60fps（relay 30fps）产生帧，大小按目标码率
  模型化（关键帧约 10× P 帧，2s 周期关键帧)，模拟连接见下。
- `paced` 模式走真实 `serveScreenCast`（token-bucket pacer + viewer-stats
  速率控制器）；`direct` 模式绕过 pacer 直写，作为下限对照。
- 链路模型：接收端按 `size×8/linkBps` 串行化延迟读帧，模拟瓶颈链路。
  场景：`lan_50mbps`、`constrained_4mbps`、`severe_relay_1.2mbps`、
  `step_20_4_15`（链路按三分之一时长在 20→4→15 Mbps 台阶变化）。
- 接收端每 2s 回报 `cast_stats`（frames/seq_gaps/freezes/keyframe_requests），
  驱动速率控制器；帧龄 = 写入时间戳到到达时间。

局限（如实记录）：`net.Pipe` 无丢包/抖动/RTT，串行化模型仅近似瓶颈；
合成帧大小分布是模型而非真实编码输出（真实编码器见下）；帧龄从打包时
起算，不含采集与编码耗时。

### 2. Encoder bench（真实 VideoToolbox 编码器）

`internal/screencast/encoder_bench_test.go`，同门控，darwin only。

```sh
GOGC=off JIJM_CAST_BENCH=1 go test ./internal/screencast/ -run TestEncoderDeliveryBenchmark -count=1 -v
```

2560×1440@60fps、12Mbps（直连生产预置），360 帧，内容：static（静止纹理）/
scroll（匀速滚动）/noise（高熵噪声）× H.264/HEVC。测：关键帧次数与大小、
P 帧均大小、关键帧尖峰倍数（KF 均值/P 均值）、实际总码率、单帧编码耗时
p50/p95/p99/max。

注意：基线阶段因下文「发现 1」的 refcon bug 需 `GOGC=off` 才能不触发
fatal；第 1 步修复后已去掉该要求（见「改后结果」）。

## 基线结果（改动前，commit fe9f3d97，Apple Silicon / macOS arm64）

### Delivery bench（paced = 当前生产路径；direct = 无 pacer 对照）

| scenario | mode | produced | fps | last2s_fps | freezes | max_gap_ms | age_p50 | age_p95 | age_p99 | keyframes | final_bitrate |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| lan_50mbps | direct | 710 | 59.17 | 59.50 | 0 | 54.8 | 0 | 1 | 7 | 6 | 12,000,000 |
| lan_50mbps | paced | 717 | 59.75 | 59.50 | 0 | 49.9 | 0 | 1 | 2 | 6 | 12,000,000 |
| constrained_4mbps | direct | 181 | 15.08 | 14.00 | 6 | 632.7 | 53 | 66 | 618 | 6 | 12,000,000 |
| constrained_4mbps | paced | 413 | 34.42 | 55.50 | 5 | 632.6 | 19 | 48 | 192 | 6 | 3,000,000 |
| severe_relay_1.2mbps | direct | 157 | 13.08 | 14.50 | 6 | 723.8 | 59 | 74 | 627 | 6 | 2,000,000 |
| severe_relay_1.2mbps | paced | 265 | 22.08 | 25.50 | 5 | 543.4 | 2 | 63 | 231 | 6 | 500,000 |
| step_20_4_15 | direct | 474 | 39.50 | 55.50 | 3 | 561.8 | 1 | 67 | 164 | 6 | 12,000,000 |
| step_20_4_15 | paced | 543 | 45.25 | 59.00 | 2 | 505.5 | 0 | 48 | 67 | 6 | 7,425,000 |
| constrained_4mbps (HEVC) | paced | 494 | 41.17 | 43.50 | 3 | 282.7 | 19 | 42 | 145 | 6 | 6,125,000 |

（年龄单位 ms；age 为去掉首 1s 稳态段后的分位。`seq_dropped` 恒为 0：
pacer 以等待代替丢弃为主，合成场景未触发整帧拒绝。）

### Encoder bench（12Mbps 目标，6s/360 帧）

| pattern | codec | keyframes | implied_mbps | avg_p_bytes | avg_kf_bytes | kf_spike | enc_p50_ms | enc_p95_ms | enc_p99_ms |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|
| static | h264 | 3 | 3.29 | 6,792 | 15,364 | 2.3× | 9.6 | 11.3 | 14.8 |
| static | hevc | 3 | 0.67 | 923 | 57,319 | 62.1× | 7.2 | 11.5 | 21.7 |
| scroll | h264 | 3 | 2.20 | 4,359 | 30,851 | 7.1× | 9.9 | 13.4 | 28.6 |
| scroll | hevc | 3 | 1.04 | 1,647 | 63,281 | 38.4× | 7.5 | 10.7 | 24.7 |
| noise | h264 | 3 | 112.87 | 229,774 | 874,558 | 3.8× | 10.1 | 22.5 | 34.4 |
| noise | hevc | 3 | 47.81 | 95,634 | 571,512 | 6.0× | 8.2 | 31.8 | 202.4 |

（errors 恒为 0。）

## 基线发现（按修复顺序）

1. **编码器回调 refcon 是野指针隐患（已复现 fatal）**：
   `h264_darwin.go` 把自增小整数 id 转 `unsafe.Pointer` 作 VT 回调 refcon，
   GC 在回调栈上发现小整数（0x5）当作非法指针，引 fatal：
   `invalid pointer found on stack`。修复：refcon 指向真实堆分配的 box 对象。
2. **周期关键帧尖峰**：GOP = 2s（`MaxKeyFrameInterval` + 时长上限），
   6s 内必有 3 个关键帧；HEVC 尖峰 38–62× P 帧均值。受限链路下单个
   关键帧串行化就达 ~500ms（delivery bench max_gap 与此吻合）。
   修复方向：近无限 GOP，仅按需 IDR（丢帧/接收端请求/会话开始/尺寸变化）。
3. **编码器不遵守码率上限**：noise 内容下实际码率达目标的 4–9 倍
   （H.264 112Mbps / 目标 12Mbps）。只有 `AverageBitRate` 是软约束，
   缺 `DataRateLimits` 窗口硬限。修复方向：0.8 系数留头 + DataRateLimits，
   overshoot 仍由 pacer 兜底。
4. **生产环境没有 `cast_stats` 发送方**：仓库内只有 bench/测试发送该
   消息（iOS Swift 接收端与 Mac GUI 客户端均不发），故速率控制器在
   生产中从不被驱动，码率恒为初始值（直连 12M / relay 2M），pacer 亦用
   固定值。修复方向：接收端补帧计数回报（与第 2 步的包级反馈一并做），
   或先补帧级回报让现有控制器真正生效。
5. **速率恢复太慢**：step 场景第三段链路恢复到 15Mbps 后 4s 内码率只从
   低点爬到 7.4M（+10%/2s 的 AIMD）。修复方向随包级 BWE 一并解决。
6. **编码本身吃掉帧预算**：1440p60 编码 p50 约 7–10ms（帧间隔 16.7ms），
   且现有编码调用在采集循环内同步完成。优化时留意不要加剧。

## 改后结果

### 第 1 步：编码器策略（近无限 GOP + 0.8 码率留头 + DataRateLimits 硬限 + refcon 修复 + 编码器丢帧可恢复）

Encoder bench 复测（不需 `GOGC=off`，refcon bug 已消除）：

| pattern | codec | keyframes | implied_mbps | avg_p_bytes | enc_p50_ms | enc_p99_ms | errors* |
|---|---|---:|---:|---:|---:|---:|---:|
| static | h264 | 1 | 4.70 | 9,799 | 9.5 | 12.7 | 0 |
| static | hevc | 1 | 4.16 | 8,664 | 6.4 | 10.3 | 0 |
| scroll | h264 | 1 | 5.19 | 10,832 | 9.4 | 11.2 | 0 |
| scroll | hevc | 1 | 2.17 | 4,518 | 6.4 | 8.0 | 0 |
| noise | h264 | 1 | 35.22 | 69,716 | 9.6 | 14.8 | 0 |
| noise | hevc | 1 | 9.69 | 17,415 | 6.3 | 7.8 | 2 |

对比基线：

- 关键帧：每场景 3 → **1**（仅会话起始），周期 IDR 尖峰消除
  （kf_spike 在静止/滚动内容下已无意义，仅剩起始帧）。
- noise 超发：H.264 112.9 → 35.2 Mbps（-69%），HEVC 47.8 → 9.7 Mbps
  （-80%，已达目标内）。H.264 硬件编码器对 DataRateLimits 执行较软，
  仍超发约 3× 目标，靠 pacer 兜底；HEVC 执行严格，超限时选择丢帧
  （errors=2 即编码器丢帧计数，生产路径已改为「丢帧+下帧强制关键帧」
  可恢复，不再掐断投屏）。
- 静止/滚动内容码率上升（HEVC static 0.67→4.16Mbps）：长 GOP 下编码器
  把省下的关键帧预算用于 P 帧质量，总码率仍远低于目标。属预期行为
  （质量↑、尖峰↓），不是回归。
- 编码延迟无退化（p50/p95/p99 与基线同量级，后半程多数略降）。

Delivery bench 复测：与基线基本一致（合成后端不走真实编码器，
paced 各场景 fps/age_p99/final_bitrate 在运行间方差内；如 constrained
paced age_p99 192→153ms、fps 34.4→34.5）。端到端真实收益需在生产
接收端补 `cast_stats`（发现 4）并走真实编码路径后另测，列入第 2 步。

发现处置：1（refcon）已修复并验证；2（周期尖峰）已修复（仅按需 IDR）；
3（DataRateLimits）已加，H.264 软执行靠 pacer 兜底；4、5、6 待第 2/3 步。
实机虚拟显示捕获冒烟测试在测试二进制身份下因 TCC 超时未跑通
（失败于创建虚拟显示 helper，非本次改动）；编码器路径由本 bench 与
`TestEncodeNativeNV12Buffer`/`TestHEVCEncoderSessionAndBitrateRetune`
覆盖，实机投屏需在应用内人工验收。

### 第 2 步：接收端回报接通 + 延迟感知速率控制

改动：`ScreenCastClient` 新增统计器（Mac/iOS 共用同一 client），1s 窗口
回报 frames/seq_gaps/freezes/keyframe_requests + 帧龄 min/p95；seq 跳变
时主动请求关键帧。host 速率控制器改延迟感知：`qdelay≈age_p95−age_min`
（min 为滚动基线，抵消跨机时钟偏差），>75ms 提前砍（不等 freeze），
25–75ms 停涨，<10ms 快涨 25%，无帧龄数据时回退原 AIMD。bench 接收端
同步改：1s 回报周期 + 同名字段（与生产统计器逻辑镜像）。

Delivery bench paced 对比（基线 → 第 2 步，单次运行，含运行方差）：

| scenario | fps | max_gap_ms | age_p99 | keyframes | final_bitrate |
|---|---:|---:|---:|---:|---:|
| constrained_4mbps | 34.4 → 32.8 | 633 → 457 | 192 → 170 | 6 → 6 | 3.00M → 6.11M |
| severe_relay_1.2mbps | 22.1 → 23.1 | 543 → 559 | 231 → 271 | 6 → 6 | 0.50M → 0.67M |
| step_20_4_15 | 45.3 → 46.2 | 505 → 370 | 67 → 66 | 6 → 6 | 7.43M → **12.00M** |
| constrained_4mbps (HEVC) | 41.2 → 35.6 | 283 → 264 | 145 → 119 | 6 → 6 | 6.13M → 7.40M |

主要收益在台阶场景恢复（发现 5）：第三段链路恢复后码率回到上限，
而非停在 7.4M。受限场景呈现码率↔fps 权衡（延迟停涨避免反复切到低点，
稳态码率更高、fps 更低、尾延迟与 max_gap 更低、freeze 更少）。
发现 4 已修复：生产接收端现在真实发送 cast_stats。帧龄统计器有单元
测试覆盖（TestCastStatsTrackerWindowsAndAges）。

### 第 3 步：编码前门控 + 陈旧帧跳过

改动：`framePacer.wouldReject`（不消耗 token 的预检）→ `FrameControl.EncodeGate`；
采集循环编码前检查：帧龄（capture deliver 时刻）>250ms 直接跳过，或
pacer 必然丢弃（预估大小=上一帧编码大小）时不编码；两种情况都强制
下一帧关键帧恢复 P 链。bench 合成后端同步接入门控。

Delivery bench paced 与第 2 步基本一致（方差内：constrained fps
32.8→32.2、produced 393→386、final 6.11M→5.04M、age_p99 170→197；
step final 仍 12.00M）。门控在 bench 中极少触发（pacer 以等待为主、
拒绝为辅），且合成帧没有编码成本——其收益（省下被丢弃帧的编码
CPU 与延迟，1440p 单帧编码约 7–10ms）在本 harness 不可见，需在
真实编码路径的受限链路下另测。防回归由单元测试保证
（TestFramePacerWouldRejectMatchesReserve、TestFrameControlShouldEncodeGate）
与 bench 无退化确认。发现 6（编码吃帧预算）因此得到缓解但未根治：
同步编码仍在采集循环内，异步编码管线不在本次范围。

### 第 4 步：慢启动 + pacer 突发自适应 + 编码器帧延迟归零

改动：速率控制器初始码率改为上限一半（clean 窗口 +25% 约 4 个窗口
爬满），pacer 与编码器初始值同步；pacer burst 时长按接收端排队延迟
自适应（qdelay>25ms 收紧到 10ms，<10ms 恢复 30ms）；VideoToolbox
MaxFrameDelayCount 改为 H.264=0、HEVC 上 1440p=0、4K HEVC=1。

Delivery bench paced（第 3 步 → 第 4 步，单次运行）：

| scenario | fps | max_gap_ms | age_p99 | freezes | final_bitrate |
|---|---:|---:|---:|---:|---:|
| constrained_4mbps | 32.2 → 37.8 | 434 → 310 | 197 → 155 | 5 → 3 | 5.04M → 4.93M |
| severe_relay_1.2mbps | 23.2 → 27.8 | 558 → 231 | 280 → 106 | 6 → 3 | 0.67M → 1.25M |
| step_20_4_15 | 45.6 → 46.1 | 505 → 333 | 68 → 82 | 2 → 2 | 12.00M → 12.00M |
| constrained_4mbps (HEVC) | 32.8 → 46.2 | 344 → 284 | 176 → 30 | 4 → 3 | 7.40M → 7.01M |
| lan_50mbps | 59.6 → 59.8 | 50 → 52 | 3 → 1 | 0 → 0 | 12.00M → 12.00M |

Encoder bench：MaxFrameDelayCount 归零后字节数与延迟分布与改前
一致（RealTime 模式下 VT 本就基本不缓冲），无退化保留改动。
慢启动主要消除首秒以满码率灌未知链路的队列建立过程；burst 收紧
让 pacer 在拥塞时滴灌而非整包倾倒。注意 delivery bench 单次运行
方差不小（同配置复跑的 constrained fps 在 32–44 间波动），趋势以
多场景一致改善为准。

### 第 5 步：QUIC datagram 帧传输（直连路径）

改动：直连 QUIC 且双方协商 datagram 时，帧改为 header+chunk 分片
datagram（900B/片，AEAD nonce 由 (seq32,chunkIdx) 派生）；接收端
重组器只保留最新未完成帧，丢片整帧丢弃并请求关键帧，不完整帧
永不交付解码器；超限帧回退可靠流；relay 路径不变（无 datagram）。
可靠流的队头阻塞与陈旧字节重传自此只存在于 relay 路径。

验证：新增重组器/加密单元测试与真实 QUIC 回环集成测试
（TestCastDatagramLoopbackQUIC：100B / 300KB(334 片) / 5KB 三帧
完整性与序号）；delivery bench 走 stream 路径（net.Pipe 无
datagram），复测与第 4 步一致，确认无回归。datagram 路径的
受限链路收益（无队头阻塞、无陈旧重传）需要带损伤的真实 UDP
代理才能量化，未纳入本轮 harness，列为后续项。

### 第 6 步：datagram RTX + 自适应门控 + 逐片 pacing（损伤代理 bench）

新增带损伤 UDP 代理 harness（JIJM_CAST_TRANSPORT_BENCH=1）：真实 QUIC
回环 + 代理限速(串行化)/固定时延/种子随机丢包，接收端走生产
ScreenCastClient（统计闭环、慢启动、门控全部真实生效），合成后端
无周期关键帧（仅按需）。stream/datagram 同条件 A/B。

迭代中测得并依次修复的问题：
1. 无 RTX 时 loss2% 下 datagram 大败：帧=28..139 片，整帧完整率
   0.98^28≈56%、关键帧 0.98^140≈6%，恢复空转（delivered 86/115）。
2. RTX 定时宽限 30ms > 帧间隔 16ms：修复到达时帧已被顶掉。
   改为 chunk 序号跳变立即 NACK + 发送端保留最近 4 帧供补发。
3. 整帧 reserve 后把数百片倾倒进 quic-go 发送队列形成双重排队：
   改为逐片 pacer（每片 reserve+等待）。
4. 每 10s 试探 datagram 反复吃亏：改保守门控——默认关，连续 3 个
   干净统计窗口才开，丢帧窗口(>=3)立刻关并冷却 30s。

最终对比（8s/场景，paced；transport bench）：

| scenario | stream fps / max_gap / age_p95 | datagram fps / max_gap / age_p95 |
|---|---|---|
| clean_50mbps | 59.9 / 27ms / 7ms | 59.9 / 29ms / 7ms |
| 4mbps_loss0_rtt30 | 55.3 / 38ms / 263ms | 51.0 / 166ms / 281ms |
| 4mbps_loss2_rtt30 | 46.9 / 345ms / 169ms | 43.6 / 290ms / 221ms（送达 349/364） |

结论（如实）：在本 harness 中 datagram 路径 ≈ 流式（干净时持平、
低丢包时近似、丢包时门控兜住不灾难化），**未测出决定性优势**——
主导因素是代理瓶颈队列的串行化（双方同受 floor 码率下 pacer 速率
>链路速率造成的站立队列）与合成帧尺寸，掩盖了传输层差异。
datagram 保留但默认保守门控：结构收益（过期字节永不重传、无队头
阻塞）在真实大帧+高码率下存在，量化需按帧截止时间计分（迟到帧
计废弃）与更真实的帧尺寸分布，列为后续项。

### 第 7 步：帧率自适应（帧级拥塞控制）+ 编码前跳帧不强制关键帧 + 按时送达计分

发现并修正：第 3 步门控跳过未编码帧时强制了下一帧关键帧——错误。
未进编码器的帧不在参考链上，跳过后下一 P 帧仍引用上一已发送帧，
不需要关键帧（编码后丢弃才需要）。拥塞期频繁误打关键帧正是尖峰来源。

新增双重控制的"帧"维度：host 按接收端 qdelay 设 FrameSkipMod
（>200ms 跳 3/4、>100ms 跳 1/2、<25ms 恢复全帧），采集循环与 bench
后端在编码前跳过（不消耗 seq、不进编码器）。transport bench 新增
按时送达指标 ontime150（帧龄<=150ms 计有效，迟到帧计浪费）与
rateFactor=0.8（镜像编码器留头）。

Transport bench（8s/场景，stream vs datagram）：

| scenario | stream delivered/ontime | datagram delivered/ontime |
|---|---|---|
| clean_50mbps | 479/479 | 478/478 |
| 4mbps_loss0_rtt30 | 386/283 (age_p50 35ms) | 387/284 (age_p50 35ms) |
| 4mbps_loss2_rtt30 | 192/161 | 276/247 |

帧率自适应使 loss0 的 age_p50 从 113–181ms 降到 35ms（站立队列被
跳帧主动排空，而非只等码率降）；loss2 本轮 datagram 在送达与按时
率上反超流式（单次运行方差较大，流式 fps 24 为低离群值，不做强宣称）。
Delivery bench 复测稳态无回归（constrained/severe/step 与第 4 步同量级；
LAN 一次运行出现启动段抖动，last2s 仍满 60fps）。

### 第 8 步：异步编码管线（提交/编码/投递三段流水）

改动：VideoToolbox 提交与取帧分离——submit 只提交不等待，出帧回调
非阻塞投递到缓冲通道（满则丢弃+强制下一帧关键帧），每编码器一个
deliver goroutine 独立做 pacer+写帧；采集循环只做采集/裁剪/门控/
提交。原先三段串行在同一循环：编码 7–10ms 等待期间 pacer 与写帧
全停，pacer 睡眠期间编码器停，转速被最慢一段卡死。
同步 encode() 保留（测试/bench 用），字节数与基线逐字节一致。

并发约束（易错点）：同一时刻只有一个 deliver goroutine 调用
deliver 回调；编码器替换时先停旧 goroutine 并等待退出再建新
goroutine（否则序号计数与写帧会并发竞态）；会话结束时用子 context
取消 pacer 睡眠、停编码器、等 goroutine 退出后才返回。
新测试 TestEncoderSubmitAsyncDeliversOutput（以 -race 通过）。

量化边界：encoder bench 为同步测量（数字不变，符合预期）；
delivery/transport bench 用合成后端不经真实采集循环，异步收益
（60fps 源下编码与发送重叠、不再串行等待）在现有 harness 不可见，
需实机投屏验收（本环境 TCC 不允许虚拟显示捕获冒烟）。

### 第 9 步：接收端解码队列设界（Swift 侧）

VideoRenderer 入队计数：decodeQueue 待处理块 >4 且非关键帧时直接
丢弃该帧并置 waitingForKeyframe、请求关键帧（与既有失败恢复同一
回调），防止弱设备上 VT 解码/显示背压把陈旧帧无限积压成延迟
（原先无界 async 队列：落后只会越来越落后）。关键帧永不被此门
丢弃。另验证了 AVSampleBufferDisplayLayer.enqueue 在当前 SDK
返回 Void（无拒收信号），该路拒收处理未做（编译器实证）。

验证：swift build（iPhoneOS arm64）通过；Go 侧无改动。
量化（弱设备回放延迟）需真机长时投屏观察，列为验收项。

### 第 10 步：片级单程时延反馈（TWCC-lite）

协议：datagram 明文新增 8B 发送时间戳（unix nano，sender 时钟），
发送端在每次封包/RTX 重发前盖 stamp（反映真实出线时刻）；接收端
逐片计算单程时延样本，以滚动最小值做基线（抵消时钟偏差），汇入
cast_stats 的 AgeMin/AgeP95——控制器接口不变，信号源从帧级
（打包时刻）细化到片级（出线时刻）。本窗口有片级样本时抑制帧龄
样本避免双分布混算（门控期走流时仍用帧龄，见回归修复记录）。

与经典 TWCC 的差异：TWCC 由发送端用反馈逐包算趋势线；这里基线
在接收端算、只报聚合值——对现有 1s 窗口控制器等价，省去逐包
回包通道。后续若要 slope-based 提前降速，可在同一 stamp 通道上
上报逐片到达间隔。

Transport bench（8s，stream vs datagram）与第 7 步一致：
clean 持平；loss0 datagram 387帧/ontime284 vs 流 376/273（p50 同为
32ms）；loss2 datagram 224/189 vs 流 246/211（门控保护，无灾难化）。
片级反馈的收益是信号不劣化于帧级且更贴近真实出线时刻。
回归插曲：首版按"接收循环启动即抑制帧龄"实现，导致门控期（走流）
统计窗口无年龄样本、控制器盲目涨码率、启用瞬间灌爆队列；
改为按窗口内片级样本计数抑制后消除。
