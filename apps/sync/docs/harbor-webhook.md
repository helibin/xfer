# Harbor 2.14 Webhook 接入

## 配置 Registry Sync

在 `SOURCES` 增加以下条目，并增加引用 `SOURCE: harbor` 的同步策略。部署时将环境变量注入 Registry Sync 容器。源仓库私有时，为应用配置有权拉取相应镜像的账号。

```yaml
- ID: harbor
  TYPE: harbor
  REGISTRY: harbor.example.internal
  WEBHOOK_TOKEN_ENV: HARBOR_WEBHOOK_TOKEN
  USERNAME_ENV: HARBOR_USERNAME
  PASSWORD_ENV: HARBOR_PASSWORD
```

`TYPE: harbor` 要求省略 `EVENT_SOURCE` 和 `EVENT_TYPE_PREFIX`。每个来源使用独立的 Token，Harbor 发来的 CloudEvents `source` 保留在数据库中参与去重。Registry Sync 根据 URL 中的 `sourceID` 和对应配置的 Token 鉴权。向错误类型的路由投递返回 `404 unknown_source`。

## 在 Harbor 添加策略

1. 以项目管理员身份进入 **Projects → 目标项目 → Webhooks**，添加并启用策略。若实例级 Webhook 已关闭，请由实例管理员启用 **Webhooks enabled**。
2. **Notify Type** 选择 **HTTP**，**Payload Format** 选择 **Default** 或 **CloudEvents**。勾选 **Artifact pushed**。
3. **Endpoint** 填 Registry Sync 的 HTTPS 地址，路径为 `/v1/events/harbor/{sourceID}`，例如 `https://sync.example.com/v1/events/harbor/harbor`。末段填写该来源的 `SOURCES[].ID`。
4. **Auth Header** 填 `Bearer <token>` 或纯 `<token>`，使用 `HARBOR_WEBHOOK_TOKEN` 的值。Harbor 原样发送 `Authorization`，Registry Sync 只接受一个该请求头。保持 **Verify Remote Certificate** 启用并使用 Harbor 信任的证书。
5. 推送一个符合策略的新标签，检查 `webhook_received` 日志及对应同步批次。`202 accepted` 表示事件已入库，同步结果以批次状态为准。

Harbor v2.14.6 的 Webhook 投递默认只允许连接公网地址，并拒绝重定向。部署前确认所用 Harbor 版本允许访问 Endpoint。证书校验开关只影响 TLS 校验。详见 [v2.14.6 Webhook 客户端源码](https://github.com/goharbor/harbor/blob/f435c95078d017ec48cd185e393a47d1ba4c6e65/src/jobservice/job/impl/notification/http_helper.go#L65-L92)。

## 处理与去重

| 格式 | Content-Type | 推送事件 | 事件标识 |
| --- | --- | --- | --- |
| Default | `application/json` | `PUSH_ARTIFACT`，数据在 `event_data` | 对类型、秒级 `occur_at`、仓库全名及规范化资源列表取 SHA-256 |
| CloudEvents | `application/cloudevents+json` | `harbor.artifact.pushed`，数据在 `data` | 使用 JSON `id`，以 JSON `source` 区分去重范围 |

CloudEvents 使用 JSON structured 格式及 `specversion: "1.0"`。`data_base64` 返回 `400 invalid_event`。鉴权通过且结构合法的其他类型返回 `200 ignored`。出站连接以配置的 `REGISTRY` 为准。`resource_url` 仅为 Harbor 元数据。

有标签的资源按标签读取当前镜像。标签缺失、为空或等于资源 digest 时，事件走仅 digest 路径。`RECONCILE.ENABLED: true` 时触发该仓库的标签对账，`false` 时事件入库后标为 `ignored`。

标准 Harbor 推送每次发送一个 resource。多 resource 请求先校验全部资源，再按顺序独立提交，事件 ID 附加资源序号。任一冲突返回 `409 event_conflict`，其次任一存储失败返回 `503 storage_unavailable`，全部重复返回 `200 duplicate`，其余返回 `202 accepted`。数据库可能已保存其中部分事件，可在存储恢复后原样重放。Default 缺少原生事件 ID，同一秒内仓库与资源均相同的两次推送会去重。

同一次推送通过不同 Harbor 策略投递时（例如同一项目分别配置 Default 和 CloudEvents），事件标识不同的投递会分别入库，每条有标签的事件各自读取源 Tag 的当前 Digest，同一源 Tag 在 Digest 和配置版本均未变化时只会创建一个自动同步批次，重复投递不会额外触发复制。

## 循环与目标归属

Zot 与 Harbor 共用端点循环检查，配置校验会拒绝源到目标的循环、自环和可确定的目标仓库与标签映射冲突。运行时还会检查具体目标标签归属。地址比较会规范化主机名和默认端口，无法判定不同 DNS 名、CNAME 或代理地址是否指向同一服务。请在配置中统一使用同一实例的端点地址。

## 协议来源与验证范围

- [Harbor 2.14 官方 Webhook 配置指南](https://goharbor.io/docs/2.14.0/working-with-projects/project-configuration/configure-webhooks/)
- v2.14.6 `f435c95078d017ec48cd185e393a47d1ba4c6e65` 源码。[Default formatter](https://github.com/goharbor/harbor/blob/f435c95078d017ec48cd185e393a47d1ba4c6e65/src/pkg/notifier/formats/default.go) · [CloudEvents formatter](https://github.com/goharbor/harbor/blob/f435c95078d017ec48cd185e393a47d1ba4c6e65/src/pkg/notifier/formats/cloudevents.go#L107-L144) · [推送资源构造](https://github.com/goharbor/harbor/blob/f435c95078d017ec48cd185e393a47d1ba4c6e65/src/controller/event/handler/webhook/artifact/artifact.go#L107-L152) · [Authorization header 投递](https://github.com/goharbor/harbor/blob/f435c95078d017ec48cd185e393a47d1ba4c6e65/src/pkg/notifier/handler/notification/http_handler.go#L73-L93)
- v2.14.0 `44a74424697a494e4fa1fa1d8d9baa240f3ad466` 上述四个源码文件与 v2.14.6 一致。真实请求覆盖两个格式的标签及仅 digest 推送。历史本地抓取记录保留在固定源提交，未迁入运行证据
