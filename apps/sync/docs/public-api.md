# 第三方开放 API

Registry Sync 提供受认证的 HTTP JSON API，Nova Stack 和其他服务均按同一契约接入，无专用平台依赖。接口真源为 [OpenAPI 3.1](../contracts/openapi.yaml)，本次兼容新增接口，路径版本仍为 `/v1`。第三方可用该文件生成其所用语言的客户端；当前仓库尚无语言 SDK 消费方。

本地 `1.3.2-local.20261210.1` 候选可省略管理密钥：没有 `ADMIN_TOKEN_ENV` 且没有 `API_CLIENTS` 时，所有批次 API 路由关闭，返回普通 HTTP 404。独立配置 `API_CLIENTS` 仍会启用其权限范围内的批次 API；不自动启用 admin，也不授予未配置的权限。`METRICS_TOKEN_ENV` 独立控制 `/metrics`，省略返回 404。显式配置与此前版本保持相同鉴权，引用但缺失密钥会拒绝启动。默认只提供已鉴权 Webhook 与健康检查；旧 `1.3.1` 不支持此省略模型。

## 复用现有管理 Token

自己的 Nova Stack 或受信服务可以直接使用已有的 `ADMIN_TOKEN` 查询和重试，**无需新增 Token，也无需配置 `API_CLIENTS`**：

```sh
curl -fsS -H "Authorization: Bearer $ADMIN_TOKEN" \
  "$API_BASE/v1/batches?limit=20"
curl -fsS -X POST -H "Authorization: Bearer $ADMIN_TOKEN" \
  "$API_BASE/v1/batches/11/retry"
```

管理 Token 拥有全实例管理权限，只交给获准拥有该权限的服务。Webhook、Metrics 继续使用各自凭据。下方的独立客户端是可选配置，适用于外部第三方、只读接入或需要单独撤销权限的调用方。

## 可选：配置独立调用方

在现有 `HTTP` 中增加可选 `API_CLIENTS`，其他同步配置照旧：

```yaml
HTTP:
  LISTEN: ":8080"
  METRICS_TOKEN_ENV: METRICS_TOKEN
  ADMIN_TOKEN_ENV: ADMIN_TOKEN
  MAX_BODY_BYTES: 1048576
  API_CLIENTS:
    - ID: nova-stack
      TOKEN_ENV: NOVA_STACK_API_TOKEN
      PERMISSIONS: ["tasks:read", "tasks:retry"]
    - ID: observer
      TOKEN_ENV: OBSERVER_API_TOKEN
      PERMISSIONS: ["tasks:read"]
```

在服务的私有 `.env` 中注入上述环境变量。现有两个 Compose 的 `env_file` 会注入，无需修改服务定义。使用独立高熵随机 Token（例如在本地用 `openssl rand -hex 32` 生成后安全保存），通过安全渠道交给获准调用的服务，不写入仓库或访问日志。更新配置/Token 后重新创建服务，轮换或撤销不支持热加载。客户端 ID 唯一，`admin` 保留；权限必须非空，不接受未知或重复权限。与其他客户端、管理、指标、Webhook Token 的实际值均不得相同。

- `tasks:read`：列表和详情，覆盖本实例所有源和目标的仓库、Tag、Digest、结果元数据。
- `tasks:retry`：发起手动重试；不隐含查看权限。需要轮询结果时同时授予 `tasks:read`。
- 管理 Token 保留兼容并拥有这两个权限。不要把管理 Token 发给第三方。Webhook/指标 Token 不授予开放 API 权限，API Token 也不能调用 Webhook/指标。

首版是实例级授权，**没有租户或仓库级隔离**。仅向获准查看全实例同步记录、或操作全实例失败批次的服务发放相应权限。要接入权限范围不同的组织，应分别部署实例；不能用列表过滤代替授权。

不配置 `API_CLIENTS` 时旧配置仍可启动，管理查询仍兼容。回退不支持此字段的旧镜像前需删除该可选配置；数据库没有新增迁移。

## 查询批次

下面变量由调用方安全注入，`API_BASE` 例如部署方配置的 HTTPS 域名；禁止在终端使用 `set -x` 或输出 Token。

```sh
curl -fsS -H "Authorization: Bearer $NOVA_STACK_API_TOKEN" \
  "$API_BASE/v1/batches?limit=20&source=zot&repository=work%2Fregistry-sync-smoke"
curl -fsS -H "Authorization: Bearer $NOVA_STACK_API_TOKEN" \
  "$API_BASE/v1/batches/11"
```

列表参数 `limit` 默认 20、最大 100；`before_id` 为上一页的 `next_before_id`。按批次 ID 倒序，最后一页不返回游标，`items` 始终是数组。分页期间新批次不会重复混入后续页，但状态仍可改变。没有总数或跨页快照。

`source`、`target`、`repository`、`tag`、`state` 都是精确匹配并取交集；`repository` 指源仓库，不含 host。`target` 只筛选包含该目标的批次，响应仍包含该批次所有目标。`state` 为 `pending`、`running`、`succeeded`、`partial_failed`、`failed`、`superseded`、`canceled`。不支持模糊搜索；未用参数应省略，空值、重复、未知参数返回 400。

以下仅为响应格式示例，非真实同步验收数据：

```json
{
  "items": [{
    "id": 11,
    "source": "zot",
    "repository": "work/registry-sync-smoke",
    "tag": "sync-test-example",
    "digest": "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    "state": "partial_failed",
    "created_at": "2026-12-02T01:00:00Z",
    "finished_at": "2026-12-02T01:00:03Z",
    "tasks": [
      {"id": 21, "target": "acr", "repository": "ivlb/registry-sync-smoke", "state": "failed", "error": "registry_endpoint_blocked", "attempts": 1},
      {"id": 22, "target": "tcr", "repository": "ivlb/registry-sync-smoke", "state": "succeeded", "attempts": 1}
    ]
  }]
}
```

详情返回同样的批次对象。时间为 RFC 3339 UTC；未结束时省略 `finished_at`。目标 `error` 是受控错误码，无密码、Token、原始远端响应或完整通知 URL。`pending` 表示尚未执行，`running` 包含 worker 正在执行和等待短暂重试的批次；逐目标的 `pending/copying/publishing/retry_wait` 可进一步区分；`skipped` 表示已一致，也视为成功。客户端应忽略新增字段，并对未来新增错误码保留通用展示。

## 手动重试

```sh
curl -fsS -X POST -H "Authorization: Bearer $NOVA_STACK_API_TOKEN" \
  "$API_BASE/v1/batches/11/retry"
```

请求不带正文或 query。只对终态 `failed`/`partial_failed` 批次开放，且只复制尚未被后续任务取代的失败目标；已经成功的 TCR 不会因为 ACR 失败再跑一遍。当前源 Digest、generation、配置版本和目标归属均需有效。配置已变、源已更新/删除、目标冲突或有活动批次时拒绝旧批次重试；修复后如策略版本已变化，应通过新推送或显式对账走当前策略。

首次成功入队返回 202，格式为 `{"created":true,"batch_id":12}`。重试响应只包含子批次 ID 和是否新建，不泄露镜像元数据；查看详情仍需 `tasks:read`。新批次包含 `retry_of:11`，原批次包含 `retry_batch_id`；原记录及其结果保留。202 只代表落库排队，调用方需查询新 ID，直到终态。新批次保留当前策略通知渠道和 worker 的短暂重试预算，仍可能失败。失败结束至少五秒才允许开启新一轮，避免连续刷新预算。

同一个原批次永远只对应一个直接重试子批次。并发请求或超时后重放原 ID 返回 200、`created:false` 和同一个子 ID，即使子批次已结束、源已变化或暂不可用。若子批次再次失败，修复原因后对**子批次 ID** 发起重试。此语义不需要客户端另外保存幂等键。

`RECONCILE.ENABLED: false` 时没有后台失败补偿，以上显式 API 仍可使用。接口会权威读取源状态；发现源变化会记录正常观测，可能为当前版本入队，但不会重放过期版本。远端发布结果未知时仍保留等待/读回保护；手动重试不跳过这一保护。已发出的远端 PUT 无法撤回，服务仍遵守最终一致边界。

## 错误、审计与部署

错误沿用 JSON `{"status":"错误码"}`，不包含凭据或底层错误原文。所有批次 API 响应带 `Cache-Control: no-store` 和服务端生成的 `X-Request-ID`；用该 ID 关联 `api_request` 日志中的调用方 ID、操作、批次 ID 和结果。不要把 API Token 放在 URL 中。失败鉴权不回显输入的 Token 或未经验证的客户端标识。

| HTTP | 错误码与调用方处理 |
| --- | --- |
| 400 | `invalid_query`、`invalid_batch_id`、`invalid_request`；修正参数或移除正文 |
| 401 | `unauthorized`；未提供或无效 Bearer，检查独立 API Token |
| 403 | `forbidden`；身份有效但权限不足，联系部署方 |
| 404 | `not_found`；批次不存在 |
| 409 | `batch_not_retryable`、`source_changed`、`policy_changed`；刷新当前状态，不自动连续重建批次 |
| 429 | `retry_too_soon`；等待 `Retry-After` 秒后重放相同 ID |
| 503 | `source_unavailable`、`storage_unavailable`；恢复后退避重放相同 ID |

保持现有宿主机 `127.0.0.1:8080` 映射，通过可信 HTTPS 反向代理开放需要的 `/v1/batches`、`/v1/batches/<正整数>`、`/v1/batches/<正整数>/retry`。读请求只放行 GET，重试只放行 POST；Webhook 另行配置，不要通配开放 `/metrics` 或其它管理路由。代理透传单个 `Authorization`，不记录该头或请求正文；按调用方/来源限制读写速率、连接数和超时。应用分页最多 100，重试远程核验最长 25 秒，但不是公网防滥用限流器；单 SQLite 写连接与 worker 共用。

旧管理 Token 也能访问相同批次路由，需保持私有；如部署方要求公网完全禁用管理身份，须由可信入口进一步隔离。首版面向服务器调用，不启用浏览器跨域 CORS，也不内置 OAuth 或动态发放密钥系统。实际公网域名、TLS、代理限流以及 Nova Stack 联调需部署环境另行验证。
