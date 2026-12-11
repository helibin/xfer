# Registry Sync 技术方案

状态：独立审查后修订，用户已确认 Zot 2.1.23、目标Tag独占写入与最终一致。核实日期：2026-11-29。
规范真源及差异见 [根 AISTD 接入报告](../../../AISTD-ADOPTION.md)；迁入边界见 [来源说明](../SOURCE.md)。

## 1. 范围与基本决策

- 单个 Go 模块化单体，`net/http`、SQLite、regclient、YAML/环境变量、`slog`、Prometheus。
- 逻辑 source 持有唯一 ID、Registry 地址与 OCI 凭据；`PROVIDERS` 声明 Zot/Harbor 入口和事件参数。Provider 只负责解析/鉴权，策略、generation、复制与通知继续引用逻辑 source。Provider token 引用显式覆盖 source 默认引用，先选择引用再读取环境值；缺失/空覆盖禁止回落。同源允许共享有效 token，不同 source 与管理/指标/API token 仍隔离。旧单 TYPE 配置兼容。
- 所有推送工具经过 Zot 的 Registry 写入路径触发同步，不在 CI 或 Docker 客户端安装插件。
- 第一版单个活动进程、单个本地 SQLite 数据卷；不同镜像并行，同一目标 Tag 串行发布。多副本写同一 SQLite 文件不受支持；启动须取得数据目录的进程独占锁。
- 外部依赖仅源/目标 Registry、通知机器人。服务不挂载 Docker Socket，不依赖 NovaStack，不修改 Zot。
- 第一版不提供 Web UI；HTTP 契约和内部应用服务是未来集成入口，不提前实现 NovaStack SDK。
- 第三方开放 API 复用 `/v1/batches`，提供分页查询、详情和显式失败重试；配置独立客户端 Token 及实例级 `tasks:read`/`tasks:retry` 权限。重试在原失败批次下只建一个子批次，使用现有 `recovery_of` 保留历史，不新增 schema；每个目标需仍为最新失败任务且符合当前源 generation、策略和归属，保留发布不确定期。协议见 [公开 API](public-api.md)；不实现租户隔离或 NovaStack 专用逻辑。
- 只同步镜像及多架构索引引用的内容。删除不传播；OCI referrers/签名附件、转换镜像格式、平台裁剪不在首版范围。外部 URL layer 必须单独验证目标可拉取性，不把 manifest 存在等同于镜像完整。

## 2. 工程结构与模块边界

Sync 为单仓 apps/sync 下的独立 Go module，不创建共享 packages。

| 路径（待实现） | 职责/所有权 |
| --- | --- |
| `cmd/registry-sync` | 配置、依赖装配、信号、退出；迁移/检查/运行子命令 |
| `internal/config` | 严格 YAML 解码、环境变量取值、语义验证；不保存 secret 展开结果 |
| `internal/httpapi`（事件解析） | 两种 CloudEvents 编码归一化、字段验证；不调用 Registry |
| `internal/config`（策略） | Repository/Tag 匹配、映射、冲突检测；纯逻辑 |
| `internal/service`（持久化） | SQLite 迁移、事务、幂等键、抢占、状态聚合、通知 outbox |
| `internal/service`（调度） | 源观测、目标任务执行、Digest 发布、超时/重试和对账 |
| `internal/service`（registry适配） | regclient 适配，连接/认证/错误分类和固定版本行为封装 |
| `internal/notify` | 飞书/钉钉 payload、签名、业务响应解析、独立重试 |
| `internal/httpapi` | Webhook、受保护的查询、健康检查、Metrics；OpenAPI 对齐 |
| `contracts/` | HTTP OpenAPI、配置 JSON Schema、实际事件样本和来源元数据 |
| `internal/service/001.sql`、`002.sql` | 版本化 SQL，编译内嵌；不创建第二份 SQL 真源 |
| `deploy/`, `scripts/`, `tests/e2e/` | 固定镜像 Compose、统一 Make 命令、真实运行验收 |

表中 `internal/` 均在 `apps/sync/` 下。接口只在真实边界引入：Registry I/O、通知发送和需要控制的时钟；不为每个包创建 interface。

## 3. 端到端流程

1. HTTP 验证 method、来源路由、Token、大小和 CloudEvents 结构，归一化为已配置源 Registry 的事件。事件中的 host 不可决定出站地址。
2. SQLite 短事务持久化 inbox；成功提交后返回 202。重复事件返回 200；磁盘满、锁超时、事务失败返回 503。不能先返回成功再内存排队。
3. 持久化 inbox worker 读取事件。事件只是需要重新观测的提示；按源 repository/tag 串行 HEAD/GET 获取当前 Digest。禁止按事件抵达顺序或 CloudEvents 时间判定版本新旧。
4. 策略匹配后，在同一短事务更新期望状态、创建 batch 和各 target task。所有目标共享一次源 Digest 观测，各目标独立推进；事件处理状态在事务内提交。
5. worker 领取目标任务，以不可变 Digest 复制内容。网络 I/O 不持有 SQLite 写事务。
6. 进入目标 Tag 发布串行区，复查源 Tag、期望 generation、策略版本。过期任务终止为 superseded；有效任务发布并读取目标 Digest 验证。
7. 最后一个目标进入终态时，事务聚合 batch 并产生通知 outbox。通知失败仅更新通知任务，不修改镜像任务结果。
8. 周期对账枚举源 repository/tag，走同一观测和入队服务；同时检查目标漂移与不完整内容。启动、定时及手动 CLI 触发均复用该路径。

## 4. SQLite 数据模型

采用 WAL、`foreign_keys=ON`、`synchronous=FULL`、有界 `busy_timeout`；初期一个写连接，短事务串行化。时间以 UTC epoch 毫秒存储，API 输出 RFC3339 UTC。数据库不存密码、Token、完整 Webhook URL或原始响应体。

| 表 | 核心字段与约束 |
| --- | --- |
| `schema_migrations` | version PK、checksum、applied_at；未知更高版本拒绝启动 |
| `events` | id PK、source_id、provider、ce_source、ce_id、type、repo、tag、event_digest（若有）、payload_hash、state、attempt、next_attempt_at；UNIQUE(source_id, provider, ce_source, ce_id) |
| `source_tags` | PK(source_id, repo, tag)、observed_digest、generation、observed_at；每次不同的权威观测递增 generation，包括 A→B→A |
| `batches` | id PK、source_tag、generation、policy_revision、digest、state、recovery_of、created_at、finished_at；同一观测/策略版本幂等 |
| `target_tasks` | id PK、batch_id FK、destination_key、digest、generation、state、attempt、next_attempt_at、started_at、deadline_at、error_class、error_code；UNIQUE(batch_id,destination_key) |
| `destinations` | destination_key PK（registry_id/repo/tag）、owner_source_tag、desired_digest/generation、applied_digest/generation、policy_revision |
| `notifications` | id PK、batch_id、channel_id、kind、revision、state、attempt、next_attempt_at、last_error_code、template_snapshot；UNIQUE(batch_id,channel_id,kind,revision) |
| `reconcile_runs` | id PK、source_id、state、started_at、finished_at、cursor、counts、last_error_code；失败不能标为完整扫描 |

事件去重与任务幂等是两层：相同 `(source,provider,ce-source,id)` 不重复消费，不同 provider 或事件 ID 指向相同当前内容也不重复创建任务。相同事件身份携带不同规范化 payload 返回 409 并告警，不覆盖原记录。Schema 4 保留历史事件 ID/重试字段，按历史 push 类型回填 provider；批次、任务与通知身份不变。

不能永久按 `(repo,tag,digest)` 去重：合法回滚 A→B→A 必须创建新 generation。已成功的相同 generation 若发现目标漂移，需要新的 repair batch；并发补偿通过唯一活动 repair 键合并。失败批次保留审计记录，恢复创建链接原失败批次的新批次。

源和目标映射必须单一归属。配置交叠导致两个源写入同一目标 Tag 时拒绝该映射；静态可判定的启动失败，运行时才发现的隔离并告警，不能依赖策略顺序覆盖。

## 5. 状态机与恢复

| 对象 | 状态/转移 |
| --- | --- |
| inbox | pending → processing → processed / ignored；暂时失败 → retry_wait → processing；重试耗尽 → failed |
| target task | pending → copying → publishing → succeeded / skipped；暂时失败 → retry_wait → copying；终止 → failed / superseded / canceled |
| batch | pending → running → succeeded / partial_failed / failed / superseded / canceled |
| notification | pending → sending → sent；失败 → retry_wait → sending → dead |

`skipped` 表示目标验证一致，计成功；`superseded` 表示被新 generation 替代，不计成功/失败通知。混合 superseded 批次标为 superseded 并保留每目标结果，不能伪报全部成功。全部目标终结后：有失败且有成功为 partial_failed，全部有效目标失败为 failed。

进程独占锁取得后恢复上次的 processing/copying/publishing/sending。镜像发布结果未知时先读回目标，不盲目重发。使用任务 context 和总超时，关闭时停止领取、关闭 readiness、取消工作、有限等待；杀进程的恢复依靠持久化状态。

重试采用有上限的指数退避 + full jitter，`next_attempt_at` 持久化；尊重合法且有界的 Retry-After。网络错误、超时、429、5xx 可重试；凭据失败/权限不足和配置错误快速终止并展示脱敏类别，等待配置修复后补偿恢复。配额错误按实际供应商状态/错误码分类，未知错误不可一概当 404。

SDK 内层重试应设小上限，避免与队列重试相乘。regclient v0.11.7 的 token 认证 HTTP 请求取消路径有限，必须配置 HTTP 客户端超时并做取消实测。

## 6. Digest、多架构和 Tag 一致性

候选 SDK 锁定 `github.com/regclient/regclient v0.11.7`，官方 tag commit `36abda84830dae07db00bf9e5cec95d97b78222a`，最低 Go 1.26.0。具体工具链 patch、SQLite/YAML/Prometheus 依赖、容器 digest 在 M0 构建门禁核实并锁定；不能用 `latest`。

1. 每次任务执行（含持久重试）先 `ManifestHead(..., WithManifestRequireDigest())` 复查源 Tag，观测到新 digest 时持久入队并终结旧任务；随后使用 `ref.SetDigest()` 固定实际读取输入，检查后 tag 移动不会令复制读取另一个版本。
2. 基于 regclient 的 ManifestGet/ManifestPut 与 BlobGet/BlobPut 递归复制 `source@digest` 至 `target@digest`，不做平台选择和格式改写。源与目标使用独立传输及凭据边界；递归 index，layer 流式传输，不配置长期 layer 缓存。
3. 首次复制/完整性验收必须确认 index 下全部 manifest/config/layer。根 Digest 一样不代表子内容完整；补偿完整性检查使用强制递归或逐引用检查，不能只 HEAD 根对象。
4. 发布前重读源 Tag 和本地 generation，采用目标 Tag 串行区。通过目标 `ManifestGet(@digest)` + `ManifestPut(:tag)` 发布，写后核验目标 Tag Digest。Digest 不一致是失败，不接受转换后的近似内容。
5. 同一目标 Tag 上，较老 generation 不得在已知更新 generation 发布之后主动发起 PUT。不同目标可独立进展。

**保证边界（用户已确认）**：OCI 通用 manifest PUT 没有跨仓库通用 CAS。客户端超时不证明远端停止执行，源 Tag 在检查与发布之间也可能变化。单实例串行锁、generation 和写后验证可以阻止本服务已知旧任务回写，不能证明在任意网络故障/外部写入下 Tag 每一瞬间单调。目标 Tag 必须由本服务独占写入；遇到响应不确定时阻止该 Tag 的后续并发发布、读回并对账。若远端旧请求任意延迟执行，仍只能保证持续可用条件下最终收敛。要求绝对不倒退时必须改为不可变 Tag 或采用支持条件写入的目标；不能通过增加 Redis/数据库消除这个问题。

## 7. 补偿和配置变更

- `RECONCILE.ENABLED` 省略时为 `true`，保持既有行为；设置 `false` 进入仅推送模式，不启动扫描或周期对账，digest 引用事件标记 `ignored`，标签事件只观测该标签。开关不改变策略 revision，不因切换模式新建批次；已入队任务与通知继续处理，单批内部重试不受影响。关闭后不保证丢失 Webhook、目标漂移或最终失败的自动恢复。
- 按源 Registry API 分页遍历 catalog 和 tags，遵循返回的下一页链接且限制同一已配置源，逐 Tag 解析 Digest。Zot 的 catalog 权限属于部署前提；不完整/禁止枚举必须令补偿健康指标失败，不能静默成功。
- 对账以当前源状态为准；丢失期间出现又被覆盖的历史镜像无法从当前 catalog 恢复，不承诺历史事件重放。
- 源暂时不存在或被删除时不删除目标，也不将旧任务当作成功；记录 source_missing，后续扫描可恢复。
- 每次完整扫描有速率/并发上限，防止业务 Registry 过载。局部失败不推进全局成功游标；下一轮重扫失败项。
- YAML 不热加载，修改后重启生效。计算不含 secret 值的策略 revision；任务保存目标映射/策略身份快照。新配置停用策略时停止旧策略未开始的发布；更改凭据不改变期望 Digest，可修复失败任务。已开始远程请求不能撤回。
- 不活跃 source、target、channel 的旧任务保留并进入可诊断状态，不猜测替代地址。

## 8. 通知与可观测性

- 同一 batch 的目标全部进入终态后，按渠道合并结果。策略交叠时对 channel_id 去重；只发送相关目标，避免跨策略信息泄露。
- 三类通知：同步成功、部分/全部最终失败、恢复成功。恢复须关联此前已失败 batch，且新批次所有有效目标成功。源已变更时文案明确是新版本恢复可用，不声称旧版本已修复。
- 服务层构建无凭据的 `model.Notification`，仅含当前渠道授权的结果；`internal/notify` 独立渲染平台载荷，发送器继续负责签名、限流与供应商响应判定。默认 standard 样式、中文、UTC，飞书 Interactive Card、钉钉 Markdown，可选纯文本、compact/detailed 与英文。完整镜像引用合并域名、仓库与 Tag；结果区分成功、部分失败、失败、冲突和已恢复，展示可用的真实耗时、重试数、完成时间和摘要。未知错误统一为 `unknown_error`，不回显原始错误。
- 事件与批次去重沿用现有逻辑。全部可见结果为 `skipped` 且无恢复关联时，发送阶段将 outbox 标为 canceled；混合批次中 skipped 仍计成功，恢复确认不被静默。旧 schema 的缺失耗时自动隐藏，不回填。时间采集为 schema 3 的 `first_started_at/finished_at` 可空字段，不改变任务状态机、队列或通知幂等键。
- outbox 与 batch 终态同事务写入，网络发送在独立 worker。解析 HTTP 状态和供应商 JSON 业务码；HTTP 200 不能直接认定成功。
- 飞书/钉钉签名算法、限流、消息长度及业务码在 M4 从官方资料核实并留来源，不共用猜测的签名算法。测试发送到真实群需要明确群和授权；凭据使用安全输入，不进入聊天、仓库或 SQLite。
- 飞书签名按渠道是否配置 `SIGNING_SECRET_ENV` 决定；省略时不发送签名字段，已配置但缺少环境变量时失败，不允许静默降级。钉钉仍要求签名。
- 通知为至少一次投递：供应商已接收而本地未落库时可能重复，消息带稳定 batch 标识。没有供应商幂等协议不能宣称恰好一次。
- 日志仅输出稳定错误类别/允许字段。禁止直接日志输出 SDK error、机器人 URL、HTTP headers/body、配置结构体；底层日志适配也须脱敏测试。request_id/合法 traceparent 用于关联。
- 配置读取与校验失败保留 `reason=invalid_configuration`，通过受控错误类型附加 `field` 和 `error`；语义校验精确到字段及数组索引，环境变量缺失通过引用字段定位，禁止回显引用值、凭据或原始解析错误。无法确定字段的文档级错误省略 `field`。
- `/health/live` 检查进程；`/health/ready` 检查迁移、SQLite 可用和活动调度器，不把目标短时故障变为整体重启条件。关机先撤 readiness。
- `/metrics` 使用独立 Token/内部网络访问控制；标签仅使用有限的 source/target/channel ID、状态和错误类别，不使用 Tag、Digest、任务 ID、任意 URL。
- 指标：接收/拒绝/重复事件、队列深度和最老等待、同步计数/耗时/失败、重试、最后成功补偿时间、通知积压和 dead、数据库错误。部署文档提供 PromQL 比率与积压告警。

## 9. 安全、部署和失败路径

- HTTPS 验证默认开启，自定义 CA 允许，测试专用明文须显式声明。禁止通过事件 payload 请求任意 URL；Registry/通知目标只能来自可信配置，重定向不能泄露认证头。
- Webhook Token 恒定时间比较，限制请求大小和读取时间，错误不泄露配置信息；收到删除/无关事件验证后记录 ignored，返回成功以免重试风暴。
- SQLite 数据目录最小权限，默认镜像和命名卷 Compose 非 root、只读 rootfs、临时目录 tmpfs、本地持久卷、无 Docker Socket。用户现有 Zot 的 bind 部署通过 `user: 0:0` 和唯一附加能力 `DAC_OVERRIDE` 访问不同所有者的目录，不递归改所有权，见 AISTD 接入报告 A-08。副本数固定 1，磁盘空间监控。
- 2026-12-02按用户要求改为启动时自动创建和升级数据库：在同一把目录锁内、HTTP/worker启动前事务执行内置 SQL；失败回滚，更高版本或checksum异常拒绝，兼容保留独立 `migrate` 命令。升级前备份并验证恢复。备份必须 SQLite 一致性备份或停服务后完整备份，不能只复制活动 WAL 数据库主文件。
- 应用回滚到已验证镜像 Digest，不自动回滚 schema；首版只做向前兼容新增结构。恢复演练验证任务/通知状态与远端读回，避免重复误判。
- RPO/RTO、备份位置/保留周期与负责人为上线填写项，不能由本地测试推断生产承诺。

## 10. 官方依据

- AISTD 工程原文：仓库 `.aistd/standards/engineering/v1.0/`；来源与 SHA256 见接入报告。
- regclient 固定源码：[image.go](https://github.com/regclient/regclient/blob/v0.11.7/image.go)、[manifest.go](https://github.com/regclient/regclient/blob/v0.11.7/manifest.go)、[config/host.go](https://github.com/regclient/regclient/blob/v0.11.7/config/host.go)、[认证](https://github.com/regclient/regclient/blob/v0.11.7/internal/auth/auth.go)、[传输](https://github.com/regclient/regclient/blob/v0.11.7/scheme/reg/reg.go)。
- [OCI Distribution v1.1.1](https://github.com/opencontainers/distribution-spec/blob/v1.1.1/spec.md)。
- Zot 的版本、事件字段、Token 注入方式和实际样本另记在 `docs/zot-events.md`；未验证前不冻结事件 parser。

## 11. 独立审查修订（实现必须遵守）

1. Webhook、补偿、发布前复查共用按源Tag串行的观测路径，锁覆盖远程HEAD到状态事务提交。发布复查看到新Digest必须同样写入期望状态并入队，不能仅取消旧任务；确保观测到A→B→A时合法回滚不被去重挡住。
2. 每次可变Tag PUT之前持久化发布意图；超时/崩溃标记结果未知并跨重启保留。最终一致模式按有限冷却等待、读回和新generation重试恢复，后续扫描修复迟到PUT漂移。不声称冷却证明远端已停；发布用专用无SDK自动重试客户端，重试回到应用观测路径。
3. 初批键(sourceTag,generation,policyRevision,initial)，repair/recovery另有轮次及活动唯一键。永久失败不能每次扫描新建批次刷新重试预算；保存跨轮次cooldown，只有凭据/配置变更、显式重试或有界恢复探测可重开。恢复保留原失败关联。
4. 策略匹配保留channel→destination白名单，发送前复核现有授权；撤销渠道的outbox取消。恢复按渠道可见目标判断。混合superseded与失败时，仅已被新批次接管的目标免旧通知，不吞掉未接管故障。本节覆盖第5节过于简单的聚合描述。
5. 首版拒绝含descriptor.urls的镜像并记录unsupported_external_layer；复制前递归检查，不请求其URL。Registry正常认证服务/对象存储重定向只能去部署显式授信的主机，跨host不转发秘密。此处替代首版外部URL layer兼容性承诺。
6. Webhook Token 按 sourceID/provider 选择有效引用；同源可继承 source 默认 token，显式覆盖时只接受覆盖值，不跨源授权。Zot 额外绑定 ce-source；Harbor payload 不得决定 Registry 连接地址。
7. 回滚只允许已验证支持当前schema的镜像；未知schema的旧镜像不能直接回滚。其它情况走经演练的备份恢复，记录RPO/RTO、异故障域加密备份/保留期/负责人/定期演练。
