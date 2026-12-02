# Xfer 技术方案 v1.0

> Universal Resource Transfer CLI — 通用跨网络资源传输、中转与分发工具

> **文档状态：历史评审稿（非当前 CLI 契约）**。本文记录设计阶段的候选目录、命令和迁移方案；当前实现以根目录 `Makefile`、`apps/xfer/`、`README.md` 和 `docs/development.md` 为准。当前仓库是单 Go module 的 monorepo 式应用布局，入口为 `apps/xfer`，并已提供 `install.sh`。

- 文档状态：历史设计评审稿
- 产品名称 / 项目名称 / CLI：`Xfer` / `xfer` / `xfer`
- 产品形态：独立品牌、CLI First、开源、自托管（用户自有资源）
- 技术基线：Go、模块化单体、单二进制、无中心服务
- 适用平台：Linux、macOS、Windows

当前实现快照（2026-11-19）：

- 构建入口：根目录 `Makefile`；安装入口：根目录 `install.sh`。
- Go 应用：`apps/xfer/`，使用根 `go.mod` 的单模块布局；兼容工作流脚本位于 `apps/xfer/internal/workflows/` 并通过 `go:embed` 嵌入。
- 当前兼容命令：`xfer upload`、`xfer download`、`xfer harbor`；当前 Go Provider 命令：`xfer put`、`xfer get`、`xfer doctor`、`xfer task`、`xfer config`。
- 兼容工作流登记 `workflow.json` 并读取可信 `.env`；Go Provider 读取 `XFER_HOME/config.yaml`。两套配置和验收路径保持独立。


## 1. 背景与目标

现有 `qiniu-kit` 通过七牛对象存储实现文件、目录和 Docker 镜像的跨网络中转，并支持 Harbor 镜像分发。现有三个命令为 `qiniu-upload`、`qiniu-download`、`qiniu-harbor`，依赖 Shell、qshell、Docker、zstd 等工具，适合已有环境中的个人使用，但对跨平台安装、其他存储接入和统一任务管理存在限制。

Xfer 在保留现有可用能力的基础上，提供独立的、易于安装和使用的通用资源传输 CLI。七牛是首个中转适配器，不是产品的边界。

### 1.1 核心价值

- 普通用户只安装一个 CLI，不需要注册 Xfer 账号、搭建 Web 后台、数据库或消息队列。
- 可以直接从源站下载，或利用用户自有对象存储在不同网络之间中转。
- 支持本地文件、目录、HTTP 资源、OCI/Docker 镜像；未来扩展软件包、模型和通用制品。
- 一次配置，重复使用；交互式和自动化模式同时可用。
- 不依赖 NovaStack，后者可以作为普通第三方调用 Xfer。

### 1.2 范围与非目标

| 范围 | v0.1 MVP | 后续 |
|---|---|---|
| 本地文件、目录 | 上传、下载、打包、校验 | 增量目录同步 |
| HTTP/HTTPS | 下载到本地或上传中转存储 | 更多鉴权、批量资源源 |
| OCI 镜像 | 中转、批量、导入本机、推送 Registry | 仓库增量同步、签名及关联制品 |
| 中转存储 | 七牛 Kodo、S3 Compatible | OSS/COS 原生适配（按需） |
| 可靠性 | 有界重试、校验、单任务恢复、磁盘控制 | 跨任务缓存、并发优化 |
| 管理 | 初始化、配置、任务状态、对象列表和精确删除 | 定时调度、远端执行节点 |
| 发行 | Linux/macOS/Windows 二进制、安装脚本 | 包管理器、SDK、可选 Web |

非目标：提供公共镜像站或免费 CDN；保证所有网络均可访问；替代 Harbor、对象存储、CI/CD；构建通用代理或网络隧道；首版引入常驻 Agent、多租户和集中调度。

## 2. 典型使用场景与运行模式

### 2.1 直接传输（无需中转存储）

```text
HTTP / OCI Registry / Local → Xfer → Local / OCI Registry
```

网络可达时直接下载或复制，不要求配置云存储。

### 2.2 对象存储中转（核心）

```text
源站 → 可访问源站的机器 A（Xfer put）
     → 对象存储（七牛 / S3）
     → 目标机器 B（Xfer get）
     → 本地文件 / Docker Engine / Harbor
```

A、B 使用同一个存储配置（或同一 bucket/prefix 的不同最小权限凭证），无需彼此直连，也无需 Xfer 服务端。A 可以是海外 VPS、CI Runner 或其他网络可达设备。

**限制：** 对象存储不会自动替代 A 拉取 Docker 镜像。仅在目标端安装 CLI、配置七牛，并不能保证获得尚未中转的镜像。首版不自动启动远端执行机器。跨境传输速度、费用和可达性取决于存储地域及实际链路。

### 2.3 跨平台复制

```text
源 Storage / Registry → Xfer → 目标 Storage / Registry
```

首版支持单资源复制；默认经执行机器传输，不承诺跨云服务端复制。整仓库扫描、增量同步与计划任务后续实现。支持服务端复制的同一存储适配器可作为优化，不改变一致性语义。

## 3. 总体架构

```mermaid
flowchart TD
    CLI[CLI / Cobra] --> APP[Application / Use Cases]
    APP --> ENG[Transfer Engine]
    APP --> CAT[Artifact Catalog]
    ENG --> SRC[Source Adapters]
    ENG --> STO[Storage Adapters]
    ENG --> DST[Target Adapters]
    ENG --> ART[Artifact Codecs]
    ENG --> ST[Local Task State]
    CAT --> STO
    SRC --> A[Local / HTTP / OCI]
    STO --> B[Qiniu / S3]
    DST --> C[Local / Docker / OCI]
    ART --> D[File / tar.zst / OCI Layout]
    ST --> E[Config / Credentials / Filesystem / Logs]
```

### 3.1 模块边界

| 模块 | 职责 |
|---|---|
| CLI | 参数解析、帮助、交互式配置、进度及机器可读输出 |
| Application | 将命令转换为明确的传输计划，解析资源与目标，编排用例 |
| Transfer Engine | 执行计划、并发限制、取消、重试、校验、恢复、资源清理 |
| Artifact | 文件、目录归档、OCI 制品的格式定义、编解码和安全解包 |
| Catalog | 存储端制品清单、内容地址、引用解析及可见性提交 |
| Source | 本地文件、HTTP、远程 Registry 等资源读取 |
| Storage | 对象存储读写、分片上传、列表、删除与能力声明 |
| Target | 本地文件写入、Docker 导入、OCI Registry 推送 |
| State | 本地任务状态、恢复记录与进程锁 |
| Credential | 环境变量、系统凭证库、受限本地凭证文件 |
| Infrastructure | HTTP 客户端、配置、日志、磁盘和跨平台路径工具 |

依赖方向：CLI → Application → Domain contracts；各外部适配器实现契约，由入口组装注入。核心模块不直接依赖七牛或 AWS SDK。首版采用静态注册，不开发动态插件 ABI、RPC 插件系统或脚本 Provider。

## 4. 技术选型

| 项目 | 选型建议 |
|---|---|
| 语言 | Go，采用立项时维护中的稳定版本并锁定工具链 |
| CLI | `github.com/spf13/cobra` |
| 配置 | YAML，严格字段校验与 schema 版本 |
| 交互 | `github.com/charmbracelet/huh`，非 TTY 时回退到参数模式 |
| 进度 | `github.com/schollz/progressbar/v3` 或简洁自定义 renderer |
| 并发 | `context`、`errgroup`、加权 semaphore |
| HTTP | `net/http`，显式超时与自定义 Transport |
| 七牛 Kodo | 官方 Go SDK（`github.com/qiniu/go-sdk/v7`） |
| S3 | AWS SDK for Go v2；S3 兼容服务逐项验证 |
| OCI 镜像 | `github.com/google/go-containerregistry`，必要时补充受维护的 OCI 工具库 |
| 压缩 | `archive/tar`、`github.com/klauspost/compress/zstd` |
| 校验 | Go `crypto/sha256` |
| 日志 | 标准库 `log/slog` |
| 本地状态 | JSON 文件 + 原子替换 + 跨平台进程锁 |
| 发行 | GoReleaser、CI，多平台静态或尽可能无额外依赖的二进制 |
| 测试 | `testing`、`httptest`、真实兼容存储及 Registry 集成测试 |

库版本在实现阶段按兼容性、维护状态和许可证评审后固定，禁止浮动依赖。首版不得依赖 qshell、外部 curl 或 zstd 命令。仅本机 Docker 导入场景需要可访问的 Docker Engine；必要时调用 Docker CLI 作为明确声明的可选依赖。直接 Registry 复制不依赖本机 Docker。

## 5. CLI 规范

### 5.1 核心命令

采用 `put/get` 表达中转存储的写入和读取，`fetch` 表达直接下载，`copy` 表达端点复制。文件和镜像使用显式子命令，不猜测不存在的本地路径是否为镜像名。`upload/download` 可作为兼容别名，不增加第二套行为语义。

| 命令 | 语义 |
|---|---|
| `xfer init` | 初始化默认 profile，交互选择存储；支持无交互配置 |
| `xfer config list/show/use/set` | 配置管理（敏感字段脱敏） |
| `xfer storage add/list/test` | 管理命名存储连接 |
| `xfer storage ls/rm` | 查看、精确删除中转对象或引用 |
| `xfer put <path>` | 上传本地文件或目录至中转存储 |
| `xfer get <key>` | 从中转存储下载文件或目录 |
| `xfer fetch <url>` | 从 HTTP/HTTPS 源站获取资源 |
| `xfer image put <ref>` | 读取远端镜像并中转 |
| `xfer image get <ref>` | 下载镜像至本地归档，或显式导入/推送 |
| `xfer image copy <src> <dst>` | 直接复制 OCI 镜像 |
| `xfer copy <src> <dst>` | 直接复制文件或对象（首版限定支持的端点） |
| `xfer task list/show/resume` | 查看与恢复未完成任务 |
| `xfer cache gc` | 安全清理本地已完成任务临时文件 |
| `xfer doctor` | 检查环境、磁盘、存储及可选运行时 |
| `xfer version` | 查看版本、构建信息 |

### 5.2 使用示例

以下为拟实现的 CLI 契约，不是当前 qiniu-kit 已支持的命令。

```bash
# 初始化，可配置七牛或 S3
xfer init
xfer doctor

# 文件及目录
xfer put ./release.zip --key releases/v1/release.zip
xfer put ./dist --key releases/v1/dist
xfer get releases/v1/release.zip -o ./release.zip
xfer get releases/v1/dist -o ./dist

# HTTP 直接下载或中转
xfer fetch https://example.com/release.zip -o ./release.zip
xfer fetch https://example.com/release.zip --to relay --key releases/v1/release.zip

# A：网络可达的机器，读取镜像并上传中转存储
xfer image put nginx:1.28.0 --platform linux/amd64
xfer image put -f images.txt --platform linux/amd64

# B：目标机器，获取归档或导入 Docker / 推送指定 Registry
xfer image get nginx:1.28.0 --platform linux/amd64 -o ./nginx.tar.zst
xfer image get nginx:1.28.0 --platform linux/amd64 --load
xfer image get nginx:1.28.0 --platform linux/amd64 --to registry.example.com/mirror/nginx:1.28.0
xfer image get -f images.txt --platform linux/amd64 --load

# Registry 直接复制（不经过对象存储）
xfer image copy docker.io/library/nginx:1.28.0 registry.example.com/mirror/nginx:1.28.0

# 精确查看及恢复
xfer storage ls --prefix releases/v1/
xfer task list
xfer task resume <task-id>
```

`get` 不在中转缺失时隐式直接拉取；应提示资源未中转并给出对应 `put` 操作。`--load`、`--to`、`-o` 按目标模式互斥。批量镜像文件每行一条镜像引用，支持空行、整行 `#` 注释；失败项单独报告并保留恢复状态。

### 5.3 全局参数与输出

| 参数 | 规则 |
|---|---|
| `--profile <name>` | 选择配置组 |
| `--storage <name>` | 覆盖当前中转存储 |
| `--concurrency <n>` | 有界并发，建议默认 4，区分任务与分片并发 |
| `--timeout <duration>` | 单任务总超时（默认无总时限，网络操作仍有超时） |
| `--non-interactive` | 禁止交互；缺少必需输入直接失败 |
| `--json` | stdout 输出稳定 JSON/JSONL，进度与日志走 stderr |
| `--verbose` | 调试日志，仍须脱敏 |
| `--dry-run` | 对产生副作用的操作输出计划（不写入、不删除） |
| `--overwrite` | 显式许可覆盖，默认不覆盖不相同内容 |

退出码：`0` 全部成功，`1` 执行失败，`2` 参数或配置错误，`3` 批量部分成功，`130` 用户中断。机器输出带 `schemaVersion`、`taskId`、`status`、`bytes`、`digest`、`errorCode`；内部错误映射到稳定错误码，例如 `AUTH_FAILED`、`NOT_FOUND`、`CHECKSUM_MISMATCH`、`DISK_LIMIT`、`CONFLICT`。

## 6. 配置与凭证

### 6.1 路径

默认使用操作系统惯例：Linux 使用 XDG 配置、数据和缓存目录；macOS 使用 `~/Library/Application Support/xfer` 与 `~/Library/Caches/xfer`；Windows 使用 `%APPDATA%/xfer` 与 `%LOCALAPPDATA%/xfer`。可用 `XFER_HOME` 把全部数据放入指定目录（便于便携部署）。不向 `/opt` 或 `/data` 隐式写入。

逻辑布局：

```text
xfer-home/
├── config.yaml
├── credentials.yaml   # 仅在明确启用文件凭证模式时存在
├── tasks/
├── tmp/
├── cache/
├── locks/
└── logs/
```

### 6.2 配置示例

```yaml
version: 1
currentProfile: default
profiles:
  default:
    storage: relay-cn
    concurrency: 4
    platform: linux/amd64
    maxWorkingBytes: 10737418240  # 10 GiB，仅作示例
    retries: 3
    http:
      connectTimeout: 15s
      responseHeaderTimeout: 60s
      idleReadTimeout: 120s
storages:
  relay-cn:
    type: qiniu
    bucket: my-relay
    region: z0
    prefix: xfer/v1
    credentialRef: env:qiniu
  relay-s3:
    type: s3
    endpoint: https://s3.example.com
    region: us-east-1
    bucket: relay
    prefix: xfer/v1
    forcePathStyle: true
    credentialRef: env:s3
registries:
  harbor:
    host: registry.example.com
    credentialRef: docker-config
```

该示例的域名、地域、bucket 和容量均为占位或示例值。S3 的 endpoint、region、寻址方式必须按具体服务配置。七牛下载域名、签名下载方式以 bucket 实际配置为准。

优先级：CLI 参数 > 环境变量 > profile > 内置默认。凭证优先采用显式环境变量或 OS keyring，其次为用户主动启用的本地凭证文件；Registry 可复用 Docker credential helper。文件凭证应由 POSIX `0600` 或 Windows ACL 保护，不能声称明文文件已加密。配置展示、日志、异常及任务文件严禁输出 token/secret、带签名 URL 的查询参数。

`init` 支持 local（无存储）、qiniu、s3；交互中先验证配置，用户确认后才执行临时对象写入/读取/删除探针；失败不覆盖有效旧配置。CI 可通过环境变量和无交互参数完成配置。

## 7. Provider 契约

首版统一面向 Go interface，显式声明能力，不要求所有存储提供全部高级功能。

```go
// 示意契约：具体错误类型和上传会话协议在实现评审中确定。
type ObjectStore interface {
    Capabilities() Capabilities
    Stat(ctx context.Context, key string) (ObjectInfo, error)
    Get(ctx context.Context, key string, opts GetOptions) (io.ReadCloser, error)
    Put(ctx context.Context, key string, r io.Reader, opts PutOptions) (ObjectInfo, error)
    List(ctx context.Context, prefix, cursor string, limit int) (Page, error)
    Delete(ctx context.Context, key string, opts DeleteOptions) error
}

type ResumableStore interface {
    BeginUpload(ctx context.Context, key string, opts PutOptions) (UploadSession, error)
    UploadPart(ctx context.Context, session UploadSession, part Part) (PartReceipt, error)
    CompleteUpload(ctx context.Context, session UploadSession, parts []PartReceipt) (ObjectInfo, error)
    AbortUpload(ctx context.Context, session UploadSession) error
}

type Source interface {
    Resolve(ctx context.Context, ref ResourceRef) (ResolvedResource, error)
    Open(ctx context.Context, resource ResolvedResource, opts ReadOptions) (io.ReadCloser, error)
}

type Target interface {
    Deliver(ctx context.Context, artifact VerifiedArtifact, target TargetRef) error
}
```

OCI 的 manifest、index、blob DAG 不能简单等同于一个普通字节流；OCI Source 使用独立镜像读取/复制契约，生成标准 OCI Layout 后再接入通用传输层。分片、Range、原子条件写、服务端复制等均经 capability 判断；不支持时使用安全降级或报告不可用，不伪造能力。接口测试对七牛、S3 和本地 mock 共用测试套件。

## 8. 资源格式与存储布局

### 8.1 设计原则

资源引用（可读名称）和内容身份（不可变摘要）分离。单文件直接存字节，目录用 tar.zst，OCI 镜像用 OCI Image Layout 归档后中转。读取端根据清单决定转换和导入操作。SHA-256 对精确的存储字节计算；OCI 自有 manifest digest 另行记录，两者不可混用。

```text
<prefix>/
├── blobs/sha256/<64-hex>             # 不可变归档或文件内容
├── manifests/<artifact-id>.json      # 不可变制品清单
└── refs/
    ├── file/<encoded-key>.json       # 文件/目录逻辑引用
    └── image/<encoded-ref-platform>.json
```

`artifact-id` 由规范化清单的稳定内容计算（创建时间等非身份字段不纳入）；路径编码必须可逆、无歧义，禁止路径穿越，Registry 域名含端口时也不能冲突。

### 8.2 制品清单示例

```json
{
  "schemaVersion": 1,
  "kind": "oci-image",
  "source": "docker.io/library/nginx:1.28.0",
  "platform": "linux/amd64",
  "sourceManifestDigest": "sha256:<manifest-digest>",
  "payload": {
    "format": "oci-layout-tar-zstd",
    "digest": "sha256:<archive-digest>",
    "size": 123456789,
    "objectKey": "blobs/sha256/<archive-digest-hex>"
  }
}
```

先提交内容对象、再提交不可变清单、最后更新引用；消费者只读取已提交引用。失败可能留下孤立对象，不允许发布指向不完整内容的引用。相同引用且摘要相同则幂等成功，摘要不同默认冲突，需要 `--overwrite`。多写者更新应使用服务端条件写；不具备可靠 CAS 的 Provider 在首版限制同一逻辑引用为单写者，并明确提示无法保证跨机器并发更新安全。不能用本地锁冒充分布式锁。

首版仅支持本地缓存 GC，不自动删除远端共享内容对象。远端清理需要独立可达性扫描和协调机制，避免误删仍被引用的 blob。

## 9. OCI 镜像处理

### 9.1 规范化与平台语义

- `nginx:1.28.0` 解析为 `docker.io/library/nginx:1.28.0`；保留源 Registry、repository、tag 或 digest。
- 默认要求显式 tag 或 digest，不隐式使用 `latest`；明确传入 `latest` 时显示可变标签提示。
- 单平台中转以显式 `--platform` 优先，否则使用已配置的目标平台，而非海外执行机的架构；未设定且遇到多架构 index 时要求明确选择或显式 `--all-platforms`（后续）。
- 首版保证单平台 Linux 镜像中转；多架构完整复制作为后续功能专项验证，不将单平台制品伪装成多架构 index。
- 源标签可能变化，`put` 固化解析到的 manifest digest；支持按 digest 获取，下载时展示实际源 digest、平台和归档摘要。

### 9.2 执行流程

```text
解析镜像名 → 获取 manifest/index → 选择目标平台 → 拉取 blobs
→ 校验 descriptor digest/size → 生成 OCI Layout → tar.zst
→ 上传内容 → 提交清单与引用
```

目标端：读取引用与清单 → 下载并校验归档 → 安全解包 OCI Layout → 校验 descriptor → 导出归档 / Docker 导入 / Registry 推送。

OCI Layout tar.zst 并非可直接 `docker load` 的传统 Docker archive，`--load` 需要转换为 Docker 可接受的归档或通过 Docker API 导入。转换后的镜像身份可能与源 Registry manifest digest 不同，输出中明确区分源摘要、传输摘要和目标摘要。直接 Registry 复制尽量保留 manifest 原始内容，遇到目标不支持的媒体类型须报错或显式转换。镜像签名、SBOM、attestation、OCI referrers 不在首版保真承诺内。

### 9.3 Harbor 兼容及命名映射

Harbor 作为 OCI Registry 目标，无需为基本推送编写独立专用协议。默认要求目标项目已存在且凭证有推送权限。模板映射建议保留完整源 Registry 防止同名镜像冲突，如 `registry.example.com/mirror/docker.io/library/nginx:1.28.0`。可选 legacy 映射复用原 `docker/nginx` 规则，但需明确冲突风险；Registry 名称编码需符合 OCI repository 命名规则。

## 10. 传输与任务引擎

### 10.1 执行模型

```text
pending → running → verifying → committing → succeeded
              ├→ retry_wait → running
              ├→ failed
              └→ interrupted → resume → running
```

每次 CLI 前台执行，不依赖常驻守护进程。每任务记录 ID、类型、端点、阶段、已完成分片、校验摘要、时间及错误；记录中不保存认证信息。任务状态使用临时文件写入、同步与原子替换（按平台实现），同一任务通过进程锁互斥。

### 10.2 重试与恢复

- 网络超时、连接中断、429、可重试 5xx：指数退避加 jitter，遵守 Retry-After，限制次数与最大间隔。
- 鉴权失败、参数错误、摘要不匹配、权限不足、写入冲突：不盲目重试；可针对已损坏分片重新获取，但不可提交错误数据。
- 下载先写 `.part`；支持 Range 时以 ETag/版本或其他稳定标识验证源未变化，验证 Content-Range 后续传；否则重新下载。ETag 不是通用 SHA-256 校验。
- 分片上传记录 Provider session、已上传分片与源文件身份；恢复前确认源未改变、会话有效。过期则重新初始化，中止废弃会话按权限及生命周期执行。
- `Ctrl+C` 停止调度，取消活跃请求，保存可恢复状态，保留必要临时文件，释放锁；二次强制退出后启动时执行状态核查。
- 完成文件校验后才发布到目标路径；默认不覆盖已有不同内容。失败无需回滚已提交的其他批量项。

### 10.3 大文件与磁盘控制

适配低磁盘容量机器，禁止无限缓存。可流式复制的文件尽量流式处理；必须可重试、打包或多次读取时使用有界 staging。提前计算或保守估算 OCI blob、归档、解包及输出的峰值空间；运行中按写入量进行配额计数与并发预留，同时检查实际剩余空间。

`maxWorkingBytes` 限制工作区；额外用户输出目录空间单独检查。资源大小未知时动态计数并在达到上限前停止。磁盘不足返回 `DISK_LIMIT`，不自动删除用户文件。成功后清除可重建临时资源；失败保留必要恢复数据并设置可配置 TTL，GC 跳过活动任务及共享引用。

## 11. 安全设计

| 风险 | 处理措施 |
|---|---|
| 凭证泄露 | 最小权限、凭证引用、日志脱敏、默认私有 bucket |
| 下载篡改 | HTTPS、证书验证、SHA-256 校验；可信预期摘要可由用户显式提供 |
| 清单替换 | 校验内容一致性不等于来源认证；依赖可信存储权限，后续增加签名清单 |
| 恶意归档 | 禁止绝对路径、`..`、越界链接、设备文件；限制条目数和解包大小 |
| 本地覆盖 | 临时文件写入、完整校验、默认不覆盖；无确认不执行破坏操作 |
| 恶意重定向 | 限制跳转次数、跨 origin 不传认证头；非 HTTP/S 协议默认拒绝 |
| 错误删除 | 默认精确键；批量前缀删除必须预览、显式确认且受配置 prefix 约束 |
| 同名程序 | 安装前检查现有 `xfer`，默认不覆盖其他项目的二进制 |
| 隐私 | 无账号、无默认遥测、不向项目方上传任务或凭证 |

本地目录归档首版不跟随符号链接，不还原设备文件、所有者或 setuid 位；常规权限和 mtime 的跨平台保真范围通过测试确定。下载内容本身不自动执行。用户自行遵守源站许可和存储服务条款，不公开分发无授权私有制品。

## 12. 工程结构

```text
xfer/
├── cmd/xfer/main.go
├── internal/
│   ├── cli/
│   ├── app/                 # 用例与计划编排
│   ├── domain/              # 引用、清单、任务、接口及错误
│   ├── transfer/            # 传输引擎
│   ├── catalog/             # 对象布局与引用提交
│   ├── artifact/{file,archive,oci}/
│   ├── source/{local,http,registry}/
│   ├── storage/{qiniu,s3}/
│   ├── target/{local,docker,registry}/
│   ├── config/
│   ├── credential/
│   ├── state/
│   └── infra/{fs,httpclient,logging}/
├── scripts/
│   ├── install.sh
│   └── install.ps1
├── examples/
├── docs/
├── tests/{integration,fixtures}/
├── .github/workflows/
├── .goreleaser.yaml
├── go.mod
├── go.sum
├── LICENSE
└── README.md
```

当前实现使用仓库级 `apps/xfer/` 应用目录和单 Go module；本文原先“首版不引入 Monorepo”的表述属于设计时假设，不能覆盖当前实现。Web frontend、独立数据库或动态插件仍不在当前范围。

## 13. 安装、构建与发行

- GitHub Releases 提供 Linux amd64/arm64、macOS amd64/arm64、Windows amd64/arm64 的版本化二进制或压缩包；实际矩阵以 CI 测试结果为准。
- Linux/macOS 提供可审阅的安装脚本，默认安装用户可写目录，支持固定版本、平台识别、校验和验证与卸载说明，不默认提权、不自动覆盖同名命令。
- Windows 提供 ZIP 和 PowerShell 安装方式；Homebrew、Scoop 在包名与发布渠道核查后增加。
- 发布制品附 SHA-256 校验清单，正式发布建议签名或可验证构建证明。源码依赖锁定、CI 执行测试及漏洞扫描。
- 不使用未固定的容器镜像标签进行构建发布；如提供容器镜像，按版本发行，作为可选形态而非用户必需依赖。

本文原稿中的安装入口描述已过时；当前安装入口是根目录 `Makefile` 和 `install.sh`，以下命令仍是未来通用 CLI 设计示意：

```bash
# 从正式发布页取得并验证归档后，将 xfer 放入 PATH
xfer version
xfer init
xfer doctor
```

## 14. 现有 qiniu-kit 迁移

原 README 记录了现有功能与安装依赖，但未提供实际脚本、对象清单格式或环境变量全集。不能直接假定旧归档、对象键和新格式天然兼容。

| 原功能 | 新功能 |
|---|---|
| `qiniu-upload init` | `xfer init` |
| `qiniu-upload /root/a.zip` | `xfer put /root/a.zip` |
| `qiniu-upload /root/release` | `xfer put /root/release` |
| `qiniu-upload nginx:alpine` | `xfer image put nginx:alpine --platform linux/amd64` |
| `qiniu-upload @/root/images.txt` | `xfer image put -f /root/images.txt` |
| `qiniu-download login` | `xfer storage test` / 存储凭证配置 |
| `qiniu-download nginx:alpine` | `xfer image get nginx:alpine --platform linux/amd64` |
| `qiniu-download prefix ...` | `xfer storage ls` + 显式批量下载，兼容下载命令需专项确认 |
| `qiniu-harbor login` | 配置或复用 Registry 凭证 |
| `qiniu-harbor nginx:alpine` | `xfer image copy <src> <dst>`（直接模式）或 `xfer image get ... --to <dst>`（中转模式） |
| `qiniu-harbor ./xxx.tar.zst` | 拟提供 `xfer image import ./xxx.tar.zst --to <dst>`；需核查旧归档格式 |
| `qiniu-upload delete-prefix ...` | 受限前缀删除，默认预览，确认后执行 |

迁移步骤：

1. 获取三个脚本、`lib.sh`、脱敏 `.env.example` 及实物归档样本，整理旧协议和命名规则。
2. 编写只读 legacy 适配器与迁移工具，对旧数据进行资源识别、摘要校验和转换；未识别数据拒绝自动迁移。
3. 新格式写入独立 `xfer/v1` prefix，不覆盖或删除旧路径。
4. 使用旧脚本与新 CLI 并行验证文件、目录、镜像、批量和 Harbor 分发，确认一致性后再切换。
5. 保留旧路径及备份直到用户主动完成清理；不强制自动迁移、不改写原 `.env`。

迁移兼容性是待确认项，不应阻碍新存储格式的单独开发，但必须在宣称替代旧工具前通过验收。

## 15. 测试矩阵与验收标准

| 测试项 | 验收要求 |
|---|---|
| 安装 | 每个正式支持平台可运行 `version`、`help`、`doctor`；无额外运行时依赖（可选 Docker 除外） |
| 初始化 | 交互与 CI 无交互均可使用；错误配置不覆盖有效配置；无凭证泄露 |
| 文件 | 空文件、小文件、大文件、Unicode 路径上传下载，SHA-256 一致 |
| 目录 | 目录嵌套、空目录、文件名、安全解包和目标覆盖策略符合规范 |
| HTTP | 正常下载、Range 支持/不支持、源变更、重定向、超时均正确处理 |
| 七牛/S3 | 真实测试 bucket 通过 CRUD、分片/恢复（按能力）、权限失败、分页 |
| OCI | 单平台镜像内容校验、海外到国内中转、Docker 导入及 Harbor/OCI 推送 |
| 批量 | 部分失败可见，成功项保留，恢复失败项不破坏成功项 |
| 任务恢复 | 模拟网络中断、进程中止、磁盘不足，无未校验内容发布 |
| 并发 | 同任务锁、磁盘预留、并发限制；无 CAS 的存储明确单写者限制 |
| 安全 | 恶意 tar、越界路径、错误 digest、凭证脱敏、删除预览与权限边界 |
| 兼容迁移 | 旧样本可读/转换或输出明确不支持原因；原数据不被改写 |

建议用于性能评估的样本：1 MiB、100 MiB、1 GiB 文件，单个及批量 OCI 镜像；记录吞吐、峰值内存、峰值临时磁盘、失败恢复成本。首版不凭经验宣称固定加速倍数，采用真实国内外链路实测。

## 16. 研发里程碑

| 阶段 | 工作内容 | 完成条件 |
|---|---|---|
| M0：设计收口 | CLI/RFC、清单格式、Provider 能力、旧脚本核查及技术 POC | 形成可执行契约，确认 OCI 转换与两类存储可行性 |
| M1：文件核心 | CLI、配置、凭证、七牛/S3、本地与 HTTP、任务状态及校验 | 两类存储可完成文件和目录中转 |
| M2：镜像闭环 | OCI 解析、单平台归档、批量、Docker 导入、Registry 复制 | 镜像跨网络中转及 Harbor 分发成功 |
| M3：可靠性与发行 | 恢复、重试、磁盘上限、跨平台测试、迁移验收、安装与文档 | 满足 MVP 测试矩阵，发布 v0.1.0 |
| v0.2+ | 多平台镜像、同步、缓存优化、更多 Provider、GitHub Releases | 以独立能力增量发布 |
| 远期 | SSH 远程执行或可选 Agent、定时任务、SDK/Web | 仅在用户需求明确后建设，保持 CLI 独立 |

## 17. 评审决策与开放问题

已确定：产品名 `xfer`、完全独立品牌、CLI 优先。基于这些决策，本方案建议 Go 单二进制、静态适配器、七牛 + S3、OCI Layout 归档及内容寻址、无常驻服务；其余均为待评审技术提案，不是已完成的实现。

需要实施前验证的主要事项：

1. 现有 `qiniu-kit` 脚本、环境变量及实际镜像包格式（当前仅基于 README）。
2. 七牛和目标 S3 兼容服务的条件写、分片恢复、Range 及对象删除权限差异；无法保证的能力应明确降级。
3. OCI Layout 到 Docker archive 的转换保真范围、Harbor 对目标 media type 的支持，以及多平台复制的后续策略。
4. `xfer` 存在同名工具的可能，正式发布前核查 Git 仓库、CLI 包管理器名称及商标；安装器避免覆盖其他工具。Apache-2.0 为建议许可，最终需项目所有者确认并审查依赖许可证。
5. 本方案未执行代码实现、SDK 版本兼容 POC、真实跨网络传输或性能测试；不应把示例命令视为当前可运行功能。

**最终建议：先把现有七牛中转能力抽象成一个独立、可靠、易安装的 Xfer CLI，完成文件与 OCI 镜像的双端传输闭环，再按实际需求扩展资源种类和远端自动化。**
