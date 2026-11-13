# CI/CD

三条 GitHub Actions 工作流：

- `.github/workflows/ci.yml`：push / PR 的静态检查、Go 测试与 sidecar 测试。
- `.github/workflows/preview.yml`：`v*-preview*` tag 或手动触发，构建 updater-enabled 的 macOS arm64 `.app`，生成 mygo 签名更新产物与 preview manifest，发布到 public release 仓库的 **prerelease**。
- `.github/workflows/host.yml`：push 到 `master` / `main` 或手动触发，构建 Linux amd64 / arm64 的 `jijm-host`，发布到 public release 仓库的滚动 prerelease `host-latest`。

推荐布局：

| 用途 | 仓库 | 可见性 |
|---|---|---|
| 源码 | `apple115/jijm` | private |
| 产物 / releases | `apple115/jijm-releases` | public |

源码仓库保持 private；更新产物只放 public release 仓库，下载不需要源码仓库的凭据。本改动不会创建仓库、不会 push / upload、不会配置任何 secret；下面标注为“一次性配置”的步骤需要仓库管理员手动完成。

构建方式沿用 mygo v0.7.4 的 native-UI 打包命令，并固定 CLI 版本：

```sh
npm ci --prefix sidecar --os=darwin --cpu=arm64
go run github.com/egoist/mygo/cmd/mygo@v0.7.4 build \
  -platform darwin/arm64 -skip-dmg -skip-notarize -sign - -o build/preview
```

`-sign -` 是 ad-hoc 签名，`-skip-dmg` 不生成 DMG。配置了 `updates` 且提供私钥时，`mygo build` 还会写出 mygo updater 使用的签名更新归档和 `update-darwin-arm64.json`。

官方参考（固定到 mygo v0.7.4）：

- [GitHub Actions](https://github.com/egoist/mygo/blob/v0.7.4/docs/github-actions.md)
- [构建与分发](https://github.com/egoist/mygo/blob/v0.7.4/docs/distribution.md)
- [自动更新](https://github.com/egoist/mygo/blob/v0.7.4/docs/updates.md)
- [updater 插件](https://github.com/egoist/mygo/blob/v0.7.4/docs/plugins/updater.md)

## CI（`ci.yml`）

触发：

- push 到 `master` 或 `main`；
- 任意 `pull_request`。

同一 ref 的新 run 会取消旧 run。全部检查在 `macos-latest` 上运行，因为 jijm 是 macOS 原生 MyGo 应用，darwin 相关包在非 macOS runner 上无法完整编译和测试。

| 步骤 | 命令 | 说明 |
|---|---|---|
| gofmt | `git ls-files -z -- '*.go' \| xargs -0 gofmt -l` | 只检查被 git 跟踪的 Go 文件；有输出即失败 |
| 空白检查 | `git diff --check <base>...HEAD` | 与 push 前的提交或 PR base 比较；首次 push 等拿不到 base 时退回工作区检查 |
| 安装 sidecar 依赖 | `npm ci --prefix sidecar` | 按 `sidecar/package-lock.json` 安装 |
| Go 测试 | `go test -count=1 -timeout=10m ./...` | `-count=1` 禁用测试缓存 |
| sidecar 测试 | `node --test sidecar/main.test.mjs sidecar/review.test.mjs` | 测试用 loader 替换真实 SDK，不调用真实 AI |
| Go 构建 | `go build ./...` | 编译全部包 |

Go 版本来自 `go.mod`（`go 1.27.3`），Node 固定为 24（SDK 要求 `>=18.14.0`）。Go module 与 npm 依赖都有缓存。

CI 不做打包、不签名、不发布，也不需要 secret。

### 本地复现

```sh
actionlint .github/workflows/ci.yml .github/workflows/preview.yml .github/workflows/host.yml
gofmt -l $(git ls-files '*.go')
git diff --check
npm ci --prefix sidecar
go test -count=1 -timeout=10m ./...
node --test sidecar/main.test.mjs sidecar/review.test.mjs
go build ./...
```

在干净的本地工作树上 `git diff --check` 是空操作；工作流会拿 base commit 做比较。`actionlint` 只校验工作流语法和表达式静态规则，不能代替 GitHub 侧的首次真实运行。

## Preview（`preview.yml`）

### 一次性配置

#### 1. public release 仓库

创建 `apple115/jijm-releases`（public）。这是本任务之外的手动步骤，工作流不会创建仓库：

```sh
gh repo create apple115/jijm-releases --public --add-readme \
  --description "jijm preview builds"
```

`--add-readme` 保证仓库至少有初始 commit；空仓库无法创建 release tag。若仓库已存在，确认它至少有一个 commit 且默认分支可写。

若使用别的仓库，设置源码仓库的 Actions variable `PREVIEW_REPO`（`owner/repo`，不是 URL）。缺省值是 `apple115/jijm-releases`。`mygo.config.ts` 的 `updates.github` 必须与它一致。

#### 2. Ed25519 更新密钥（mygo keygen）

mygo updater 用 Ed25519 密钥验证更新。生成一次并妥善保存：

```sh
go run github.com/egoist/mygo/cmd/mygo@v0.7.4 keygen
```

默认写到 `~/Library/Application Support/mygo/update-keys/`（macOS 的 `os.UserConfigDir()`）：

- `mygo-update.key`：私钥，**不要提交**。放进密码管理器，并配置为 CI secret `MYGO_UPDATER_PRIVATE_KEY`。
- `mygo-update.pub`：公钥，**可以公开**。把内容填进 `mygo.config.ts` 的 `updates.publicKey`。

```ts
updates: {
  publicKey: "<mygo-update.pub 的内容>",
  github: "apple115/jijm-releases",
},
```

`mygo build` 会把 public key 编进 app，并用 `MYGO_UPDATER_PRIVATE_KEY` 签名更新归档；两者不匹配时构建直接失败。私钥丢失后，已安装的 app 无法再接受新更新；泄露则等于任何人都能向用户推送代码。

添加私钥 secret：

```sh
gh secret set MYGO_UPDATER_PRIVATE_KEY --repo apple115/jijm \
  < "$HOME/Library/Application Support/mygo/update-keys/mygo-update.key"
```

#### 3. 跨仓库发布 token

源码仓库的 `GITHUB_TOKEN` 只能写源码仓库，不能写 `jijm-releases`。创建一个 fine-grained PAT：

- Repository access：Only select repositories → `apple115/jijm-releases`
- Permissions：Contents → Read and write（创建 release / 上传 asset）；Metadata → Read-only（必选）
- 组织仓库按组织要求授权 / SSO

把 PAT 存为源码仓库的 secret `RELEASE_REPO_TOKEN`：

```sh
gh secret set RELEASE_REPO_TOKEN --repo apple115/jijm
```

classic PAT 的 `repo` scope 也能用，但权限过大，不推荐。PAT 会过期，需要轮换。

工作流在构建前会校验：`RELEASE_REPO_TOKEN` 与 `MYGO_UPDATER_PRIVATE_KEY` 非空；`PREVIEW_REPO` 形如 `owner/repo`；用该 token 能读取目标仓库且仓库是 public。

### tag / version 契约

mygo 把配置里的 `version` 和 feed 编进 app，更新 manifest 里的归档 URL 也是
`https://github.com/<release-repo>/releases/download/v<version>/...`。因此 preview 要求：

1. `mygo.config.ts` 的 `version` 必须是完整的 preview 版本，例如 `0.1.1-preview.1`。
2. tag 必须严格等于 `v` + `version`，例如 `v0.1.1-preview.1`。
3. 版本必须包含 `preview`；本工作流不发布稳定版。
4. 每次内容变化都要**递增版本**并打新 tag。semver 比较下同一版本不会触发更新；用同一版本替换 asset 只会让新安装者拿到不同内容。
5. `updates.tagPrefix` 保持缺省 `v`（不要改成 `preview-v` 之类），否则 manifest 的 URL 与 workflow 创建的 tag 对不上。

工作流会读取 `mygo.config.ts` 的 `version`，在 tag push 时要求 `GITHUB_REF_NAME == v<version>`，不匹配立即失败；构建后再用 `jq` 校验 `update-darwin-arm64.json` 的 `version` 和 `url` 精确等于当前版本与 tag 对应的地址。

`workflow_dispatch` 没有版本输入：它重建当前配置的版本，tag 为 `v<version>`。要发新预览，先改 `version`、提交，再手动触发或推 tag。

当前仓库的 `version` 是 `0.1.0` 且没有 `updates` 配置。在完成上面的 keygen + 配置之前，preview 工作流会明确失败——这是有意的前置条件，不会产出无法自动更新的“假”更新包。

### 触发与发布

tag 流程：

```sh
# 1. 修改 mygo.config.ts：version: "0.1.1-preview.1"，并加入 updates.publicKey / updates.github
# 2. 提交
git add mygo.config.ts
git commit -m "release: v0.1.1-preview.1"
# 3. tag 必须与 version 完全一致
git tag v0.1.1-preview.1
git push origin master
git push origin v0.1.1-preview.1
```

手动流程：Actions → Preview → Run workflow。它使用当前提交里 `mygo.config.ts` 的版本；目标 release 已存在时覆盖 asset（`--clobber`）。

发布规则：

- release 先创建为 **draft**，上传完 payload 和 manifest 后，最后显式执行 `gh release edit --draft=false --prerelease` 发布。中途失败只会留下 draft，不会让客户端看到缺文件的 prerelease。
- 重跑同一 tag 时复用已有 release，同样以 `--draft=false --prerelease` 结束；不会把 preview 变成稳定版。
- prerelease 不会成为 GitHub 的 “latest release”，因此不会影响稳定渠道。
- preview 仓库的 tag 在 preview 仓库默认分支上创建，不指向源码 commit；manifest 的 `commit` / `run_url` 记录源码位置。不要把 preview 仓库当源码镜像。

### 构建与发布流程

1. checkout、`setup-go`（`go-version-file: go.mod`）、`setup-node`（Node 24）。
2. 校验 secret、目标仓库为 public、tag/version 匹配。
3. `npm ci --prefix sidecar --os=darwin --cpu=arm64`，保证 `.app` 内的 sidecar 依赖完整，并且强制安装 arm64 的 `@anthropic-ai/claude-agent-sdk-darwin-arm64` native CLI（普通 `npm ci` 会按 runner 架构选择，x64 runner 会装成 x64）。
4. 用 `go run github.com/egoist/mygo/cmd/mygo@v0.7.4 build -platform darwin/arm64 -skip-dmg -skip-notarize -sign - -o build/preview` 构建；`MYGO_UPDATER_PRIVATE_KEY` 参与签名。
5. 校验：`.app` 存在；`lipo -archs` 输出恰好是 `arm64`；`codesign --verify --deep --strict` 通过；签名更新归档 `jijm-<version>-darwin-arm64.tar.gz` 与 `update-darwin-arm64.json` 存在；update manifest 的 `version` 和归档 `url` 与当前 tag 一致。
6. `ditto -c -k --keepParent` 压缩整个 `.app`（不用 `zip -r`，`ditto` 保留 bundle 的符号链接和扩展属性），计算 zip 与更新归档的 SHA-256 / 字节数。
7. 生成 `preview-manifest.json`。
8. 创建或复用该 tag 的 **draft** release；先上传 zip / tar.gz，再上传 `update-darwin-arm64.json` 和 `preview-manifest.json`，最后显式 `gh release edit --draft=false --prerelease` 发布。manifest 永远在文件之后可见，失败只会留下 draft。
9. 把 zip、tar.gz 和两个 manifest 作为 workflow artifact 保留 14 天（源码仓库的 artifact 仍受私有仓库权限控制）。

job 超时 45 分钟；并发组 `preview-${{ github.ref }}`，不取消进行中的 run，避免上传中途被终止。

### 产物

```text
jijm-<version>-darwin-arm64.zip              手动安装 / bootstrap 用
jijm-<version>-darwin-arm64.tar.gz          mygo updater 的签名更新归档
update-darwin-arm64.json                    mygo updater manifest（版本、notes、URL、size、签名）
preview-manifest.json                       本渠道的索引（zip 与 update 的 URL、SHA-256）
```

`mygo build` 还会在 `build/preview/` 写 `SHA256SUMS`，其中包含 `install.sh`；preview release 不发布这两个文件，校验值以 `preview-manifest.json` 为准。

`preview-manifest.json` 示例：

```json
{
  "app": "jijm",
  "version": "0.1.1-preview.1",
  "app_version": "0.1.1-preview.1",
  "channel": "preview",
  "platform": "darwin-arm64",
  "tag": "v0.1.1-preview.1",
  "asset": "jijm-0.1.1-preview.1-darwin-arm64.zip",
  "url": "https://github.com/apple115/jijm-releases/releases/download/v0.1.1-preview.1/jijm-0.1.1-preview.1-darwin-arm64.zip",
  "sha256": "<64 位十六进制>",
  "size": 123456789,
  "update": {
    "manifest": "update-darwin-arm64.json",
    "manifest_url": "https://github.com/apple115/jijm-releases/releases/download/v0.1.1-preview.1/update-darwin-arm64.json",
    "archive": "jijm-0.1.1-preview.1-darwin-arm64.tar.gz",
    "archive_url": "https://github.com/apple115/jijm-releases/releases/download/v0.1.1-preview.1/jijm-0.1.1-preview.1-darwin-arm64.tar.gz",
    "archive_sha256": "<64 位十六进制>",
    "archive_size": 12345678
  },
  "published_at": "2026-11-06T12:34:56Z",
  "notes": "<源 commit 的 subject>",
  "commit": "<源码仓库 commit SHA>",
  "run_url": "https://github.com/apple115/jijm/actions/runs/<run id>"
}
```

所有 URL 由 `GITHUB_SERVER_URL`、`PREVIEW_REPO`、tag 和文件名拼出，没有硬编码不存在的地址；默认仓库不存在或不是 public 时工作流会在构建前失败。

### Bootstrap 与更新语义

当前 `0.1.0` 没有 `updates` 配置，也没有内嵌 public key，因此它本身不能自动更新。需要手动装一次带 updates 的版本：

1. 完成 keygen / `updates.publicKey` / secret 配置，把 `version` 提升到高于已安装版本，例如 `0.1.1-preview.1`。
2. 从 prerelease 下载 zip，解压后把 `jijm.app` 拖进 `/Applications`。
3. 首次打开前清除 quarantine（见[限制](#限制)）：

   ```sh
   xattr -dr com.apple.quarantine /Applications/jijm.app
   ```

4. 这个版本内嵌了 feed 和 public key，并且当前工作树已注册 `updater/native.Plugin`、侧栏有「check for updates」入口；之后更高版本的 preview 才具备“可被 updater 接受”的条件。

需要注意的边界：

- mygo updater 是 mygo 内置能力。当前工作树已经通过 `mygo.Use(updaternative.Plugin)` 注册原生更新窗口，并在侧栏提供「check for updates」；没有 update feed 的构建会提示“未配置更新源”。本次 CI/CD 任务不改业务代码，这个集成来自工作树中的既有改动。
- preview release 显式标记为 prerelease。GitHub 的 `releases/latest` 不包含 prerelease；app 必须调用 `mygo.Updater.SetPrereleases(true)`（或插件等价设置）才会看到 preview。当前工作树没有调用它，所以即使 bootstrap 完成，默认检查仍只会看到稳定 release；预览渠道目前只能手动安装 zip，或等 app 侧打开 prerelease 开关。这个开关属于业务代码，不在本次改动范围。
- 版本比较是 semver：`0.1.1-preview.2` 大于 `0.1.1-preview.1`，但 `0.1.1-preview.1` 小于 `0.1.1`。不要让 preview 版本低于或等于已安装版本，否则不会更新。
- 预览渠道没有 delta 更新：mygo 生成 delta 时读取 `releases/latest/download/update-*.json`，而 prerelease 不进入 `latest`，所以每次 preview 都上传完整归档。等有稳定 release 后才可能产生 delta。
- `mygo build` 用 `CHANGELOG.md` 的 `## <version>` 段作为更新说明；仓库目前没有该文件，更新 manifest 的 notes 为空。若以后加入 `CHANGELOG.md`，必须为每个版本补对应段落，否则构建会失败。`preview-manifest.json` 的 `notes` 始终使用源 commit subject。

## Host release（`host.yml`）

### 触发与并发

- push 到 `master` 或 `main`；
- `workflow_dispatch`；
- 不在 `pull_request` 上运行。

runner 是 `ubuntu-latest`，job 超时 20 分钟。并发组固定为 `host-latest`，`cancel-in-progress: false`：同一时间只有一个 run 能发布滚动 release，后到的 run 排队等待；已经开始的上传不会被取消。

### 目标仓库与 token

复用 preview 的 public release 仓库和 `RELEASE_REPO_TOKEN`。目标仓库由 Actions variable `HOST_REPO` 指定，缺省是 `apple115/jijm-releases`，必须写成 `owner/repo`：

```sh
gh variable set HOST_REPO --repo apple115/jijm --body apple115/jijm-releases
```

通常不需要设置。工作流在构建前校验：`RELEASE_REPO_TOKEN` 非空；`HOST_REPO` 形如 `owner/repo`；用该 token 能读取目标仓库且仓库是 public。任一项不满足都在构建前失败。

### 构建与发布

1. checkout、`setup-go`（`go-version-file: go.mod`）。
2. 读取 `mygo.config.ts` 的 `version`。
3. 用 `CGO_ENABLED=0 GOOS=linux`，分别以 `GOARCH=amd64` / `GOARCH=arm64` 构建 `./cmd/jijm-host`，输出 `dist/jijm-host-linux-amd64` 和 `dist/jijm-host-linux-arm64`。
4. 用 `file` 校验每个产物都是非空的 x86-64 / ARM aarch64 ELF。
5. 在 `dist/` 里执行 `sha256sum <binary> > <binary>.sha256`，生成 `hash␠␠filename` 格式的校验文件，并立即用 `sha256sum -c` 自检。
6. 生成 `dist/jijm-host-manifest.json`。
7. tag `host-latest` 不存在 release 时先创建为 **draft**，已存在时直接复用。先上传两个二进制，再上传两个 `.sha256`，最后上传 manifest，随后显式执行 `gh release edit --draft=false --prerelease` 发布。
8. 把二进制、校验文件和 manifest 作为 workflow artifact 保留 14 天。

### 产物

```text
jijm-host-linux-amd64
jijm-host-linux-arm64
jijm-host-linux-amd64.sha256
jijm-host-linux-arm64.sha256
jijm-host-manifest.json
```

`jijm-host-manifest.json` 示例：

```json
{
  "app": "jijm-host",
  "version": "0.1.1-preview.4",
  "commit": "<源码仓库 commit SHA>",
  "short_commit": "<7 位短 SHA>",
  "built_at": "2026-11-13T12:34:56Z",
  "run_url": "https://github.com/apple115/jijm/actions/runs/<run id>",
  "architectures": {
    "amd64": {
      "name": "jijm-host-linux-amd64",
      "sha256": "<64 位十六进制>",
      "size": 12345678,
      "url": "https://github.com/apple115/jijm-releases/releases/download/host-latest/jijm-host-linux-amd64"
    },
    "arm64": {
      "name": "jijm-host-linux-arm64",
      "sha256": "<64 位十六进制>",
      "size": 12345678,
      "url": "https://github.com/apple115/jijm-releases/releases/download/host-latest/jijm-host-linux-arm64"
    }
  }
}
```

所有 URL 都由 `GITHUB_SERVER_URL`、`HOST_REPO`、tag `host-latest` 和 asset 名拼出，没有硬编码地址。`version` 来自 `mygo.config.ts`，`built_at` 是 UTC 时间，`commit` / `short_commit` / `run_url` 记录源码位置。

### `host-latest` 的语义

- `host-latest` 是**滚动 tag**：每次运行都复用同一个 release，用 `gh release upload --clobber` 替换同名 asset。asset 名固定，因此下载 URL 长期稳定。
- release 始终显式标记为 **prerelease**，不会成为仓库的 “latest release”。macOS updater 只查 `releases/latest`，所以 Linux host 构建不会干扰 app 的稳定更新。
- 首次运行先创建 draft，上传完 payload 和校验文件后才显式发布为 prerelease。后续运行复用的是已经发布的滚动 release，无法再退回 draft；上传顺序固定为二进制 → `.sha256` → manifest，所以中途失败最多留下版本不一致的 asset（先校验再安装，`update-host.sh` 会拒绝不匹配的下载），重跑会覆盖修复。asset 名固定，不会累积旧架构文件。
- release 仓库的 tag 不指向源码 commit；源码位置以 manifest 为准。
- 每次 push 都会覆盖 `host-latest` 的内容。需要固定版本时，保存 manifest 里的 `sha256` / `commit`，或从 workflow artifact 取那一轮的产物。

### 手动下载与校验

amd64：

```sh
base=https://github.com/apple115/jijm-releases/releases/download/host-latest
curl -fsSLO "$base/jijm-host-linux-amd64"
curl -fsSLO "$base/jijm-host-linux-amd64.sha256"
sha256sum -c jijm-host-linux-amd64.sha256
```

arm64：

```sh
base=https://github.com/apple115/jijm-releases/releases/download/host-latest
curl -fsSLO "$base/jijm-host-linux-arm64"
curl -fsSLO "$base/jijm-host-linux-arm64.sha256"
sha256sum -c jijm-host-linux-arm64.sha256
```

手动安装：

```sh
sudo install -m 0755 jijm-host-linux-amd64 /usr/local/bin/jijm-host
sudo systemctl restart jijm-host
```

已部署的 host 直接运行 [deploy/update-host.sh](../deploy/update-host.sh)：它按 `uname -m` 选择 asset，下载二进制和 `.sha256`，比对两者的 SHA-256，备份旧二进制，停服务、替换、重启；启动失败会恢复备份。`--check` 只下载 `.sha256` 并和已安装二进制比较，不做任何修改。用法和 `JIJM_HOST_BIN` 等覆盖项见 [deploy/README.md §6](../deploy/README.md#6-升级)。

### 安全说明

- 这些 asset 是**公开的、未签名的二进制**，只由同一 release 里的 SHA-256 校验文件验证。SHA-256 能发现下载损坏或被替换的单个文件，但**不是签名**：如果 release 仓库或 `RELEASE_REPO_TOKEN` 被攻破，攻击者可以同时替换二进制和校验文件。
- 没有 Sigstore / cosign 签名、SBOM 或可复现构建证明。不要从第三方镜像或非本仓库 URL 安装。
- macOS preview 的 Ed25519 更新签名只覆盖 `.app` 的更新归档，不适用于 Linux host。
- 安装前确认 URL 指向 `apple115/jijm-releases` 的 `host-latest`，并保留 `sha256sum -c` 的校验输出。

## 限制

- **ad-hoc 签名，未 notarize。** 预览包用 `-sign -`，没有 Developer ID 证书，也没有 Apple 公证。首次通过浏览器下载到其他 Mac 后会被 Gatekeeper 隔离；需要右键“打开”，或手动清除 quarantine：

  ```sh
  xattr -dr com.apple.quarantine /Applications/jijm.app
  ```

  updater 的 `.tar.gz` 有 Ed25519 签名，能防止被替换成别的归档；它不替代 Apple 的 Developer ID 签名和公证。要正式分发，需按 mygo 文档配置 `macos.signingIdentity`、`macos.notarize` 和证书/Apple ID secrets，并去掉 `-sign -` / `-skip-notarize`。本次没有配置这些 secret。

- **仅 arm64，sidecar 的 native SDK 也必须 arm64。** 目标是 `darwin/arm64`，没有 Intel 或 universal 包。Go 在 `CGO_ENABLED=0` 下交叉编译，runner 的 CPU 架构不影响 Go 产物；preview 用 `npm ci --os=darwin --cpu=arm64` 强制选 arm64 的 SDK CLI，避免 x64 runner 把 x64 native 包打进 arm64 app。构建后用 `lipo -archs` 同时检查主程序和 bundle 内 `claude-agent-sdk-darwin-arm64/claude` 恰好是 `arm64`。因此 **arm64 runner 不是必需**；固定具体 `macos-*` 标签只是为了可复现，而不是为了产物架构。

- **不生成 DMG。** 产物是 `.app` 的 zip 和 updater 归档，不是磁盘映像。

- **跨仓库 token。** `GITHUB_TOKEN` 不能写另一个仓库，必须用 `RELEASE_REPO_TOKEN`；PAT 会过期，需要轮换。目标仓库本身不需要任何 secret。

- **release 仓库的 tag 不指向源码 commit。** 两仓库历史不同，`gh release create` 只在 release 仓库默认分支上建 tag。源码 commit 和 run 记录在 manifest 里。

- **preview 渠道需要 app 侧 prerelease opt-in。** 当前工作树已接入 native updater UI（侧栏「check for updates」），但没有调用 `SetPrereleases(true)`；prerelease 不会被 `releases/latest` 命中，因此默认检查不会提供预览版本。bootstrap 后的自动更新只对稳定 release 生效，除非后续 app 代码开启 prerelease。不要把“产物已签名”误解为“当前 app 会自动升级到 preview”。

- **配置前置条件未完成。** 当前 `mygo.config.ts` 没有 `updates`，`version` 还是 `0.1.0`；在 keygen 并把 public key / `github` 写入配置之前，preview 工作流会失败。public key 可以提交；私钥只能放 secret。

- **公开产物需确认内容。** zip 和 tar.gz 含 `.app` 与 `Contents/Resources/sidecar/node_modules`（包含 `@anthropic-ai/claude-agent-sdk`），不含源码；公开再分发第三方 SDK 前应确认其许可证与使用条款。

- **CI 不覆盖打包。** `ci.yml` 只做格式、测试和 `go build`；tag 触发 preview 时不会自动先跑 CI。打 tag 前应确保目标 commit 的 CI 已通过。

- **GitHub 侧行为无法在本地完全验证。** actionlint 能校验 YAML、表达式类型和 shell 片段，但以下只能在 GitHub 上首次运行验证：`vars.PREVIEW_REPO` 求值、PAT 对 release 仓库的写权限、`macos-latest` 镜像与 Go/Node 版本、`gh release create/edit/upload` 的真实行为、上传大小/配额。本次没有创建 release 仓库、没有 push / upload、没有配置 secret，跨仓库发布路径尚未实际执行。

- **Host release 的 GitHub 侧行为同样未执行。** 本地验证覆盖 actionlint、shellcheck、两个 Linux 交叉编译、校验文件和 manifest 生成；`ubuntu-latest` 上 `file` 的具体输出、`gh release create/upload/edit` 的真实行为、PAT 对 release 仓库的写权限、`host-latest` 的 draft/prerelease 状态，只能在 push 或手动运行后确认。本次没有 push / tag，也没有创建 release。

- **运行成本。** private 仓库的 Actions 分钟数计费，macOS runner 单价高于 Linux；preview 构建包含 npm install 与约 320 MB 的 `.app` 打包。`macos-latest` 会随 GitHub 更新，若需可复现环境可固定具体 `macos-*` 标签。
