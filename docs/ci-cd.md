# CI/CD

四层验证体系的组成与边界见 [verification.md](verification.md)。

四条 GitHub Actions 工作流：

- `.github/workflows/ci.yml`：push / PR 的静态检查、CalVer 脚本自测、Go 检查与测试、形式化模型（`formal` job）与 Chat E2E；同时以 `workflow_call` 作为 `release.yml` 的发布门禁。
- `.github/workflows/release.yml`：统一发版流水线，覆盖 **macOS（arm64）**、**iOS & iPadOS（Universal arm64）** 与 **Linux/macOS `jijm-host`（amd64/arm64）**；发布前 `needs` 整套 `ci.yml` 门禁。
- `.github/workflows/verify-nightly.yml`：每日定时（UTC 19:23）与手动触发，跑 `make test-race`、`make fuzz` 与深度 `make formal`；不属于发布门禁。
- `.github/workflows/chat-e2e.yml`：`workflow_call` 可复用的 Chat E2E 检查，被 `ci.yml` 调用。

推荐布局：

| 用途 | 仓库 | 可见性 |
|---|---|---|
| 源码 | `apple115/jijm` | private |
| 产物 / releases | `apple115/jijm-releases` | public |

源码仓库保持 private；发布产物放 public release 仓库，客户端与 `jijm-host` 下载更新不需要源码仓库凭据。

## 版本规范（CalVer：`YY.MMDD.R`）

所有平台（macOS、iOS、iPadOS、macOS 内置 `jijm-host`、Linux/macOS 独立 `jijm-host`）统一使用日期版本 `YY.MMDD.R`（例如 `26.0105.1`，对应 tag `v26.0105.1`），由 [scripts/app-version.sh](../scripts/app-version.sh) 作为唯一版本源：

- **`YY`**：两位年份（如 `26`）。
- **`MMDD`**：补零的四位月日（如 `0105`、`1225`），默认时区 `Asia/Shanghai`（可通过 `JIJM_VERSION_TZ` 覆盖）。
- **`R`**：当日**正式发布**的递增序号，从 `1` 开始（`26.0105.1`、`26.0105.2`……），只随已发布的版本递增，与当天内部构建次数完全脱钩。
  - 当天内部构建或提交再多次，首次正式发布依然是 `v26.0105.1`；当天补发才递增为 `v26.0105.2`。
  - 失败中断留下的 draft release 不会占用序号，重跑复用同一版本号。
- **本地开发构建**：未显式传入 `JIJM_APP_VERSION` 时，[scripts/app-version.sh](../scripts/app-version.sh) 返回 `YY.MMDD.0`（如 `26.0105.0`）。它是合法的三段式 Apple `CFBundleShortVersionString`，在 `mygo` 自动更新比较中严格小于当日正式版 `26.0105.1`、大于前一日正式版 `26.0104.x`。
- **iOS / iPadOS `CFBundleVersion`（Build Number）**：由 `sh scripts/app-version.sh build-number <version>` 派生为单调递增纯整数 `YYMMDD` + 三位补零序号（如 `26.0105.1` → `260105001`，`26.0105.2` → `260105002`），满足 Apple / TestFlight 严格递增要求。
- **版本升级平滑过渡**：`mygo` updater 按段数值比较版本号，`26.0105.1` 严格大于历史 `0.1.1-preview.*`，旧预览版客户端可无痛升级到新的 CalVer 正式版。

## 本地快速构建与安装

- **macOS**：`sh scripts/install-local.sh`（经 `scripts/build-mygo-cli.sh` 用 `go.mod` 固定版本的 mygo CLI 构建，使用本机 Apple Development 证书签名后原子替换 `/Applications/jijm.app` 并重启 GUI 与托管 host，保留录屏 / 辅助功能 TCC 授权）。
- **iPhone / iPad 真机**：`sh scripts/install-ios-device.sh`（自动探测可用 iPhone 或 iPad，支持 `--iphone` / `--ipad` 或显式传入 CoreDevice ID；自动使用 `YY.MMDD.0` 与对应整数 build number）。
- **iOS / iPadOS 模拟器**：`sh scripts/build-ios-sim.sh`。

## CI（`ci.yml`）

触发：

- push 到 `master` 或 `main`；
- 任意 `pull_request`；
- `workflow_dispatch` / `workflow_call`。

普通提交只运行 `ci.yml`，**不会消耗正式发布序号 `R`**。工作流包含四个 job：

| Job | Runner | 命令 | 说明 |
|---|---|---|---|
| `lint` | `ubuntu-latest` | `make fmt-check`、`git diff --check`、`sh scripts/app-version_test.sh`、`archcheck` 测试 | 含 CalVer 脚本自测 |
| `checks` | `macos-latest` | `make vet`、`make archcheck`、`go test -count=1 ./...`、`go build ./...` | 覆盖全部 darwin 原生包 |
| `formal` | `ubuntu-latest` | `make formal` | 仅受影响路径变更时运行 |
| `chat-e2e` | `ubuntu-latest` | `uses: ./.github/workflows/chat-e2e.yml` | 真实 `jijm-host` 端到端测试 |

### Document channel deposits（文档通道投递契约）

`chat.doc_append` 投递一条 user item 不是历史导入，而是一次**投递（deposit）**：通道强制把该行标记为 `exec=queued`（`ChatRuntime.AppendChatDocItem`，`internal/hostcore/chat_doc_channel.go`），随后由绑定到该 chat 的 host 的文档执行器领取并执行恰好一轮。

- 没有通过此 RPC 导入历史的用法：经文档通道追加的任何 user 行都会被当作待执行投递。需要留档的历史请走正常发送/同步路径，不要用 `chat.doc_append` 写 user item 充当历史镜像（只读历史走文档通道的 `docs.get` 读聊天文档）。
- 执行归属由 chat 的 host 绑定决定，不由行决定：投递落进文档后，只有绑定 host 的执行器（`ChatExecCandidates` 的 bound 门）会运行它；绑定到其他 host 的 chat 即使已有 queued 行，本机驻留的副本也永不执行，行保持 queued 等待其绑定 host。
- 配对即执行信任：能通过配对通道向某个 bound chat 投递的客户端，等价于被信任在本机执行引擎上运行任意文本的一轮。保护配对凭据就是保护本机执行权，不要把文档通道暴露给不可信客户端。
- 与之相对，直接 `chat.send`（不带 itemID）是同一进程内的直发：行故意不标记 queued、由发送方自行入队执行，执行器不会再领取同一行。

### Nightly（`verify-nightly.yml`）

每日 UTC 19:23（北京时间 03:23）以及手动触发，跑 `make test-race`、`FUZZ_TIME=5m make fuzz` 与 `VERIFY_STEPS=8 make formal`，不属于发布门禁。

## 统一发布（`release.yml`）

### 触发方式

1. **一键脚本（推荐）**：

   ```sh
   sh scripts/release.sh --dry-run   # 预览本次自动计算的 CalVer（如 26.0105.1）
   sh scripts/release.sh             # 自动计算当日下一个 R 并触发 release.yml
   sh scripts/release.sh --targets host          # 仅补发 Linux/macOS host
   sh scripts/release.sh --targets ios           # 仅补发 iOS/iPadOS IPA
   sh scripts/release.sh --tag                   # 打带注解的 Git tag vYY.MMDD.R 并推送
   ```

2. **GitHub Actions 手动触发**：Actions → **Release** → Run workflow。
   - `version` 留空时自动查询 `RELEASE_REPO` 当日已发布的非 draft release，取 `max(R) + 1`（当日首次为 `.1`）。
   - `targets` 可选 `all`（默认，三端并行构建）、`macos`、`ios`、`host`、`windows`（仅 Windows host + `jijm-wincast.exe`，不构建 Linux/macOS/iOS 产物，也不会刷新 `host-latest` 滚动 feed）。
   - `ios_distribution` 可选 `auto`（有 iOS 签名 secret 时自动签名，否则生成 `unsigned` 通用 IPA）、`unsigned`、`ad-hoc`、`development`、`app-store`。
   - `upload_testflight` 为 `true` 时，在 `app-store` 签名模式下自动通过 `xcrun altool` 上传 TestFlight。

3. **Git Tag 推送**：推送符合 `vYY.MMDD.R` 格式的 tag（如 `v26.0105.1`）自动触发全平台发布。

### 流水线结构

```text
ci (lint + checks + formal + chat-e2e)
 └─► prepare (校验公开仓库 + 解析统一 CalVer + 创建/复用 draft release vYY.MMDD.R)
      ├─► macos (darwin/arm64 签名 .app + 内置 jijm-host + updater .tar.gz / .delta + update-darwin-arm64.json)
      ├─► ios   (Universal iPhone + iPad arm64 .ipa，校验 UIDeviceFamily=[1,2] 与多窗口，可选签名与 TestFlight)
      └─► host  (Linux & macOS amd64/arm64 jijm-host + .sha256 + jijm-host-manifest.json)
           └─► publish (转正 vYY.MMDD.R → 刷新滚动 app-latest 与 host-latest)
```

- **并发串行化**：`concurrency: group: release, cancel-in-progress: false`，避免同时触发的两次发布争抢同一个当日序号 `R` 或互相覆盖滚动 feed。
- **原子发布**：所有平台产物先上传到 **draft** release `vYY.MMDD.R`；全部选定平台成功并校验通过后，`publish` 才将其转正并刷新 `app-latest` / `host-latest`。任一平台失败只会留下不可见的 draft，不影响线上客户端。
- **不占 Actions 制品存储**：不额外上传重复的 workflow artifact，release 资产即为唯一交付物。

### 一次性配置（Secrets & Variables）

| 名称 | 类型 | 必需 | 用途 |
|---|---|---|---|
| `RELEASE_REPO_TOKEN` | Secret | 必需 | 写入 `apple115/jijm-releases` 的 fine-grained PAT（Contents R/W + Metadata R） |
| `MYGO_UPDATER_PRIVATE_KEY` | Secret | macOS 必需 | `mygo keygen` 私钥，签发更新归档与 delta |
| `APPLE_DEVELOPMENT_CERT_P12` | Secret | macOS 必需 | base64 编码的 Apple Development `.p12`（保持 TCC 授权跨更新存活） |
| `APPLE_DEVELOPMENT_CERT_PASSWORD` | Secret | macOS 必需 | 上述 `.p12` 密码 |
| `IOS_CERT_P12` | Secret | iOS 签名可选 | base64 编码的 Apple/iPhone Distribution（或 Development）`.p12` |
| `IOS_CERT_PASSWORD` | Secret | iOS 签名可选 | iOS `.p12` 密码 |
| `IOS_PROVISIONING_PROFILE` | Secret | iOS 签名可选 | base64 编码的 `.mobileprovision` |
| `IOS_TEAM_ID` | Secret | iOS 签名可选 | Apple Developer Team ID |
| `APP_STORE_CONNECT_API_KEY_ID` | Secret | TestFlight 可选 | App Store Connect API Key ID |
| `APP_STORE_CONNECT_API_ISSUER_ID` | Secret | TestFlight 可选 | App Store Connect Issuer ID |
| `APP_STORE_CONNECT_API_PRIVATE_KEY` | Secret | TestFlight 可选 | `.p8` 私钥全文 |
| `RELEASE_REPO` | Variable | 可选 | 公开 release 仓库，缺省 `apple115/jijm-releases`（兼容旧 `PREVIEW_REPO` / `HOST_REPO`） |
| `JIJM_VERSION_TZ` | Variable | 可选 | 计算 `YY.MMDD` 的时区，缺省 `Asia/Shanghai` |

未配置 iOS 签名 secret 时，`ios` job 在默认的 `auto` 模式下会自动构建并校验通用未签名 IPA（`jijm-<ver>-ios-arm64-unsigned.ipa`，可用于 AltStore / SideStore / Sideloadly 重签安装），不会阻塞 macOS 和 Linux host 发布。

### 发布产物与滚动 Feed

每个正式版本 tag `v<YY.MMDD.R>`（如 `v26.0105.1`）下包含：

```text
jijm-<ver>-darwin-arm64.zip                 macOS arm64 手动安装包 + .sha256
jijm-<ver>-darwin-arm64.tar.gz              macOS mygo updater 签名更新归档
jijm-<prev>-to-<ver>-darwin-arm64.delta     macOS 增量更新包（有上一版正式 release 时自动生成）
update-darwin-arm64.json                    macOS mygo updater manifest
jijm-<ver>-ios-arm64[-unsigned].ipa         iOS & iPadOS 通用安装包 + .sha256
jijm-host-linux-{amd64,arm64}               Linux host 二进制 + .sha256
jijm-host-darwin-{amd64,arm64}              macOS 独立 host 二进制 + .sha256
jijm-host-manifest.json                     Linux host 更新清单
```

同时维护两个标记为 prerelease 的滚动 feed（因此 GitHub `releases/latest` 永远指向最新的正式 CalVer 版本 `vYY.MMDD.R`）：

- **`app-latest`**：存放最新 `update-darwin-arm64.json`；macOS 客户端（`main.go`）直接读取该固定 URL，不触碰 GitHub 匿名 API 限流，并兼容旧 `0.1.1-preview.*` 客户端升级。
- **`host-latest`**：存放最新 `jijm-host` 二进制、`.sha256` 与 `jijm-host-manifest.json`；`sudo jijm-host update`、`deploy/install-host.sh` 与 `deploy/update-host.sh` 直接消费该地址。

### 本地复现检查

```sh
actionlint .github/workflows/ci.yml .github/workflows/release.yml .github/workflows/chat-e2e.yml .github/workflows/verify-nightly.yml
shellcheck scripts/app-version.sh scripts/app-version_test.sh scripts/release.sh scripts/ci-import-p12.sh scripts/install-local.sh scripts/install-ios-device.sh scripts/build-ios-sim.sh scripts/build-bundled-host.sh
sh scripts/app-version_test.sh
make check
```
