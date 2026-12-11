# 配置协议

`CONFIG_VERSION: 1`。YAML 字段采用大写 SCREAMING_SNAKE_CASE，与 AISTD 配置命名一致。未知键、重复键、空 secret、非法 duration/URL/glob、重复 ID、无效引用及循环源目标必须启动失败。配置中只引用 secret 环境变量名，不进行任意文本插值。

示例启用 `METRICS_TOKEN`、`ADMIN_TOKEN`、`HUB_TOKEN` 时，三个值必须不同；同一 source 的 provider 可以共享有效 token。`*_TOKEN_ENV` 字段填写对应的环境变量名；名称可以自定义，旧名称仍兼容。改名时同步修改 `.env` 和 YAML 引用，不需要更换 Token 的值，也不会改变同步策略版本。

本地候选 `xfer-sync:1.3.2-local.20261210.1` 新增可选 HTTP 功能：省略 `METRICS_TOKEN_ENV` 时 `/metrics` 不注册，返回 404；省略 `ADMIN_TOKEN_ENV` 且没有 `API_CLIENTS` 时批次 API 不注册，返回 404。配置独立 API 客户端时保留其有限权限路由，未配置的 admin 身份不会获得权限。显式引用但环境变量缺失、为空或 token 不合法仍拒绝启动；所有已启用功能的密钥继续必须互异，不复用 Webhook 密钥。旧发布镜像 `1.3.1` 仍需要原来的两项 HTTP 密钥，不能套用新候选最简示例。

Registry 的 `USERNAME_ENV` / `PASSWORD_ENV` 仅在对应私有源或目标需要登录时设置；省略要求既有授权访问策略支持匿名访问。不要为减少配置而开放仓库匿名写入。Webhook 的 `WEBHOOK_TOKEN_ENV` 始终必填。

```yaml
CONFIG_VERSION: 1
HTTP:
  LISTEN: ":8080"
  METRICS_TOKEN_ENV: METRICS_TOKEN
  ADMIN_TOKEN_ENV: ADMIN_TOKEN
  MAX_BODY_BYTES: 1048576
STORAGE:
  PATH: /var/lib/registry-sync/queue.db
WORKERS:
  SYNC: 4
  NOTIFY: 1
  TASK_TIMEOUT: 30m
  MAX_ATTEMPTS: 6
  RETRY_BASE: 5s
  RETRY_MAX: 15m
RECONCILE:
  ENABLED: false
  INTERVAL: 10m
SOURCES:
  - ID: hub
    REGISTRY: hub.example.invalid
    USERNAME_ENV: HUB_USERNAME
    PASSWORD_ENV: HUB_PASSWORD
    WEBHOOK_TOKEN_ENV: HUB_TOKEN
    PROVIDERS:
      - TYPE: zot
        EVENT_SOURCE: https://hub.example.invalid
        EVENT_TYPE_PREFIX: zotregistry
        # Optional override; omit to inherit HUB_TOKEN.
        # WEBHOOK_TOKEN_ENV: ZOT_TOKEN
      - TYPE: harbor
        # WEBHOOK_TOKEN_ENV: HARBOR_TOKEN
TARGETS:
  - ID: acr
    REGISTRY: registry.cn-hangzhou.aliyuncs.com
    USERNAME_ENV: ACR_USERNAME
    PASSWORD_ENV: ACR_PASSWORD
  - ID: tcr
    REGISTRY: tenant.tencentcloudcr.com
    USERNAME_ENV: TCR_USERNAME
    PASSWORD_ENV: TCR_PASSWORD
CHANNELS:
  - ID: releases
    TYPE: feishu
    WEBHOOK_ENV: FEISHU_WEBHOOK_URL
    SIGNING_SECRET_ENV: FEISHU_SIGNING_SECRET
  - ID: operations
    TYPE: dingtalk
    WEBHOOK_ENV: DINGTALK_WEBHOOK_URL
    SIGNING_SECRET_ENV: DINGTALK_SIGNING_SECRET
POLICIES:
  - ID: release
    ENABLED: true
    SOURCE: hub
    REPOSITORIES: ["team/**"]
    TAGS_INCLUDE: ["v*", "latest"]
    TAGS_EXCLUDE: ["*-rc*", "*-dev*"]
    DESTINATIONS:
      - TARGET: acr
        STRIP_PREFIX: "team/"
        PREFIX: "company/"
      - TARGET: tcr
        STRIP_PREFIX: "team/"
        PREFIX: "production/"
    NOTIFY: [releases, operations]
```

以上是协议示例，不是已验证可运行配置；域名和命名空间需替换为真实已授权值。ACR/TCR 仓库创建、可写权限、配额及多层 repository 支持必须预检；不自动开通云资源。

## 逻辑来源与 Provider

`SOURCES[].ID` 唯一标识逻辑仓库，Registry 地址和 OCI 凭据仅放在 source；work/public 等策略仅按 `SOURCE: hub` 匹配。`PROVIDERS` 启用 `zot` / `harbor`，每种最多一次，对应 `/v1/events/zot/hub`、`/v1/events/harbor/hub`；未启用的 provider 返回 404。Zot 的 `EVENT_SOURCE` 必须与事件完全一致，Harbor 禁止 `EVENT_*`。

先选择 provider 的 `WEBHOOK_TOKEN_ENV` 引用，省略时继承 source 的同名字段，然后才解析环境变量。显式覆盖为空、引用不存在或值为空均启动失败，不能回落。逐 provider 验证最终 token 的格式；不同 source 及 Admin/Metrics/API token 不能共用值。同一 source 的 provider 可共享默认 token，也可分别设置 `ZOT_TOKEN` / `HARBOR_TOKEN`。全部 provider 都覆盖时无需设置 source 默认引用。

旧顶层 `TYPE`（省略默认 zot）、`WEBHOOK_TOKEN_ENV`、`EVENT_SOURCE`、`EVENT_TYPE_PREFIX` 继续运行；`PROVIDERS` 不能与旧顶层 `TYPE` / `EVENT_*` 混用。修改 provider / token 不改变策略 revision，历史持久任务继续按逻辑 source 执行；不复用 provider 身份作为 Registry 地址或策略标识。事件身份按 source/provider/事件来源/事件 ID 去重，任务按 source/tag generation 和策略 revision 原子合并，跨 provider 并发重复通知不会重复创建复制任务；合法 A→B→A 回滚仍产生新 generation。

每次任务（含持久重试）在复制前检查源 tag 当前 digest，实际递归读取固定 `source@digest`，发布前仍复查 generation 和当前 tag；旧 digest 任务被替代后不会把旧内容发布到目标 tag。OCI 没有通用跨系统 CAS，源在最后检查后变化、远端超时迟到 PUT 仍遵守架构说明的最终一致边界。

## 规则语义

- `RECONCILE.ENABLED: false` 关闭启动扫描和周期对账，仅由 Webhook 触发同步，不补扫历史标签或自动创建失败补偿批次。省略该字段保持旧版行为（`true`）；`INTERVAL` 仍须为正 duration。关闭后，丢失的 Webhook、目标漂移和最终失败不会自动修复，已入队任务仍继续处理。`WORKERS.MAX_ATTEMPTS` 控制单次任务内部重试，独立于对账开关。
- 仅推送模式只处理 `reference` 为标签的事件；digest 形式的 `reference` 无法定位标签，持久化后标为 `ignored`，不会枚举该仓库的其他标签。Zot 和 Harbor 的有标签推送按标签读取当前 Digest；同一标签的快速连续推送仍遵循当前版本最终一致规则。
- Repository 是不含 registry host 的规范路径；`*` 不跨 `/`，`?` 匹配单个非 `/` 字符，`**` 只允许作为整段并跨零或多段。禁止隐式正则；语法错误启动失败。
- Tag 使用 `*`/`?`，区分大小写；include 空列表表示所有 Tag，exclude 优先。Repository 列表为 OR，多条启用策略取并集。
- `STRIP_PREFIX` 必须与实际路径前缀吻合，去除后加 `PREFIX`，不做隐式字符串替换。`team/api:v1` 在示例中变成 `company/api:v1` 和 `production/api:v1`。
- 相同目标映射去重；不同源映射到同一目的 Tag 为冲突。最终路径必须符合 OCI 名称约束；不能以 `..`、协议前缀或空路径逃出配置命名空间。
- registry 身份通过明确 ID 引用，拒绝循环/自身同步；端点比较会规范化主机名和默认端口，无法识别经 DNS 或反向代理指向同一实例的不同主机名。
- 环境变量只从显式 `*_ENV` 引用取值；缺失即失败。`REGISTRY_SYNC_CONFIG` 指定 YAML 文件路径。配置中不得接受明文密码或机器人 URL。
- 飞书机器人未开启签名校验时，省略渠道的 `SIGNING_SECRET_ENV`，发送的 JSON 不含 `timestamp`、`sign`。开启签名校验时填写该字段，并注入对应非空密钥环境变量；显式空引用（`SIGNING_SECRET_ENV: ""`）、已配置引用但变量缺失或为空仍启动失败，不自动退回无签名。钉钉渠道仍要求签名密钥。
- 默认生产必须 HTTPS；开发专用 HTTP/自签 CA 配置在 M0 契约中明确，不能隐式关闭 TLS 验证。

## 配置错误日志

配置读取或校验失败时退出码为 1，输出一条 JSON 错误日志。`reason` 保持 `invalid_configuration`；`field` 使用配置字段路径和零起始数组索引，`error` 说明失败原因。例如：

```json
{"level":"ERROR","msg":"command_failed","reason":"invalid_configuration","field":"CHANNELS[0].WEBHOOK_ENV","error":"required field is missing"}
```

```json
{"level":"ERROR","msg":"command_failed","reason":"invalid_configuration","field":"TARGETS[0].PASSWORD_ENV","error":"referenced environment variable is missing or empty"}
```

字段路径用于定位；即使 `*_ENV` 的值符合变量名语法，也可能是误填的明文凭据，因此不回显引用值。密码、Token、签名密钥、完整 Webhook URL、配置值和底层原始错误不得输出。YAML 类型、非法标签/键类型、未知字段和重复字段错误提供可确定的字段路径或父路径及行号；未知键名也不回显。无法定位字段的 YAML 语法或多文档错误省略 `field`，提供受控原因，不转发 YAML 解析器原文。

## 通知展示配置

`CHANNELS` 的原有必填项和签名规则保持兼容。新增可选项均不改变策略 revision，不会因为切换模板重新同步镜像：

| 配置 | 默认 | 允许值/说明 |
| --- | --- | --- |
| `STYLE` | `standard` | `compact`、`standard`、`detailed` |
| `FORMAT` | `native` | 飞书卡片、钉钉 Markdown；`text` 使用纯文本 |
| `LANGUAGE` | `zh-CN` | `zh-CN`、`en-US` |
| `TIMEZONE` | `UTC` | IANA 时区，如 `Asia/Shanghai`；不接受依赖运行环境的 `Local` |
| `SOURCE_URLS` | 无 | 按源 ID 配置的 HTTPS 仓库页面链接，仅飞书卡片显示 |
| `TARGET_URLS` | 无 | 按目标 ID 配置的 HTTPS 仓库页面链接，仅显示当前渠道可见目标 |

链接禁止用户信息、query、fragment 和机器人路径；字段中不得填写 Webhook 地址或秘密。全跳过且没有恢复关联的通知自动取消；没有提供强制通知重复任务的配置。通知格式、耗时口径和 schema 3 升级边界见 [通知模板](notifications.md)。

## HTTP 契约范围

| Endpoint | 认证与语义 |
| --- | --- |
| `POST /v1/events/zot/{sourceID}` | Token；Binary / Structured CloudEvents；提交后 202，重复 200，非法 400，未授权 401，未知 source 404，冲突 409，过大 413，存储失败 503 |
| `GET /v1/batches` | 客户端 `tasks:read` 或管理 Token；游标分页、精确过滤 |
| `GET /v1/batches/{id}` | 客户端 `tasks:read` 或管理 Token；批次与目标结果只读查询，响应无密钥 |
| `POST /v1/batches/{id}/retry` | 客户端 `tasks:retry` 或管理 Token；保留历史，只重试未恢复的失败目标 |
| `GET /health/live` | 无 secret 的存活结果 |
| `GET /health/ready` | 无 secret 的就绪结果；未就绪 503 |
| `GET /metrics` | 独立 Metrics Token；Prometheus 文本格式 |

接口真源为 `contracts/openapi.yaml`，配置真源为 `contracts/config.schema.json`。可选 `HTTP.API_CLIENTS` 的 `ID`、`TOKEN_ENV`、`PERMISSIONS` 以及独立环境变量注入见 [第三方接入](public-api.md)。权限覆盖全实例，不提供仓库级隔离；省略该配置保持旧版兼容。各来源的 Token 传输方式见 [Zot 事件契约](zot-events.md) 和 [Harbor Webhook 接入](harbor-webhook.md)。

## 已实现的冲突与恢复边界

字面仓库目标和相同映射后的通配仓库表达式在启动时检测归属冲突。Tag 包含集合为字面值时可证明互不相交；两边均为复杂通配表达式时保守拒绝共享目标，应改用独立目标路径或字面 Tag 集合。不同仓库表达式的潜在交集可能只能在观测后发现；运行时持久隔离冲突目标，其它目标继续执行。

瞬时错误达到本轮重试预算后，按 `WORKERS.RETRY_MAX` 冷却再由补偿恢复；认证/权限等永久分类错误至少冷却一小时。通知任务重试与镜像状态独立。v2 迁移保留按渠道和目标的失败关联，只有该渠道当前授权目标全部恢复后才发送恢复通知。

服务初始化、迁移、数据库锁及运行时故障仍按原有受控错误码输出；字段诊断适用于配置读取与校验阶段。
