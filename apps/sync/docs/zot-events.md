# Zot Events 契约核实

2026-11-29。固定 Zot `v2.1.23`，tag commit `d7915e82e6693255338ef7fa9bb15300c82db020`。官方 latest API 当日指向该稳定版（2026-11-02 发布）。

官方镜像实测：`ghcr.io/project-zot/zot-linux-amd64@sha256:b68f727fe35c1eb45b2ae91519dfb0e33192d69b5104882c3e7809b7146c4a02`。此 digest 是该 amd64 镜像证据，不用于声称其它架构已验证。

## 样本来源

固定源提交保留了原采集来源描述；旧运行证据未迁入。解析 fixture 位于 `contracts/fixtures/`。当前容器验收从本模块运行 `python3 tests/e2e/container.py`，输出在本地 `artifacts/`。

实际更新事件的关键字段（原始记录见 `webhook.jsonl`，这里是节选）：

```http
Content-Type: application/json
Ce-Specversion: 1.0
Ce-Id: 42ba68c9-b2b7-421b-8005-d538f0a51624
Ce-Source: https://registry-sync-fixture.example
Ce-Type: zotregistry.image.updated
Authorization: Bearer fixture-only-token
```

```json
{
  "name": "space/probe",
  "reference": "latest",
  "digest": "sha256:dff9de10919148711140d349bf03f1a99eb06f94b03e51715ccebfa7cdc518e2",
  "mediaType": "application/vnd.oci.image.index.v1+json",
  "manifest": "{\"schemaVersion\":2,\"mediaType\":\"application/vnd.oci.image.index.v1+json\",\"manifests\":[]}"
}
```

`manifest` 是 JSON 字符串，不能假定为对象。`actor`、`request` 是可选附加信息，不进入同步身份，也不保存请求 IP 等不必要信息。

## 接收规则

- Zot v2.1.23 HTTP sink 实测是 CloudEvents 1.0 binary：上下文在 Ce-* headers，body 为 data JSON。Structured 的 `application/cloudevents+json` 接收支持是 Registry Sync 自身功能，必须单独测试；此 Zot HTTP sink 没有 structured 发送配置。
- 要求 specversion=1.0、非空 id/source/type、合法 name/reference/digest/mediaType；精确接受配置的 typePrefix 对应 `image.updated`。`ce-source` 只做已配置 allowlist 验证和去重，不用作可请求地址。
- 默认 `typePrefix=zotregistry`，默认 source 为 `zotregistry.dev`。多源服务依赖路由 sourceID 和配置绑定，不能信任 payload 自报 registry。
- 默认事件还有 repository.created、image.deleted、image.lint_failed、image.scanned；经鉴权后记录 ignored，不传播删除。
- reference 可以是 Tag 或 Digest。Tag 更新触发该 Tag 权威读取；Digest 更新用于触发该 repository 的有界标签对账，不能创建名为 sha256:... 的 Tag，也不能仅忽略所有 digest 事件而错过工具写入。
- `ce-time` 和抵达时间均不是可靠 Tag 版本序号。同一次双 Tag 更新观测到到达顺序反转；按源 Tag 串行 HEAD 当前状态，不能直接执行事件里的旧 Digest。
- 去重键为配置 sourceID + ce-source + ce-id。不同 sink 转发同一事件 ID 不产生重复任务；同内容不同事件仍由期望状态层幂等。
- 媒体类型允许 OCI image manifest/index 和 Docker schema2 manifest/list；schema1/未知 artifact 类型不做隐式转换，明确忽略/拒绝并记原因。

## Token 配置

实际验证两条独立路径均有效：

```json
{"type":"http","address":"https://sync.example/v1/events/zot/zot","credentials":{"token":"<运行时注入>"}}
```

或 `headers.Authorization` 配置 Bearer 值。只用其中一种；SDK Header.Add 叠加会产生重复值。配置 username 时 credentials 优先使用 Basic，不能误认为 token 仍生效。Registry Sync 对重复 Authorization 拒绝，不取首个值猜测。

Zot JSON 的 `<运行时注入>` 只是文档占位，不代表 Zot 会展开环境变量。部署时通过权限受限的生成配置/secret挂载注入，日志禁止输出完整配置；接入文档需验证实际启动路径。

## 投递与补偿

真实实验中两个接收端返回503，Zot manifest PUT仍返回201，随后HEAD200。观察2.5秒未重投；这个短窗口不能证明永远不重试。官方源码显示发布为异步 Emit，失败日志记录，没有持久事件重放队列。因此设计必须独立定期扫描当前 catalog/tags/digest。

`GET /v2/_catalog`、`GET /v2/<name>/tags/list`、`HEAD /v2/<name>/manifests/<reference>` 已在探针中调用；分页请求返回见原始API记录。完整多页与受限账号可见性仍待验收，不能用单页探针声称补偿完整。

## 官方源码依据

- [Events 文档](https://zotregistry.dev/v2.1.23/articles/events/)
- [common.go 事件类型/数据](https://github.com/project-zot/zot/blob/v2.1.23/pkg/extensions/events/common.go)
- [http_sink.go 编码/鉴权](https://github.com/project-zot/zot/blob/v2.1.23/pkg/extensions/events/http_sink.go)
- [events.go 构造/发布](https://github.com/project-zot/zot/blob/v2.1.23/pkg/extensions/events/events.go)
- [imagestore.go 存储触发](https://github.com/project-zot/zot/blob/v2.1.23/pkg/storage/imagestore/imagestore.go)
- [官方黑盒测试](https://github.com/project-zot/zot/blob/v2.1.23/test/blackbox/events_http.bats)

## Docker schema2兼容（真实Docker Push后核实）

Zot2.1.23默认拒绝Docker schema2的manifest（HTTP415，Docker显示manifest invalid）。需要在源Zot及作为目标的Zot配置中添加 `"http": {"compat": ["docker2s2"]}`（与既有http字段合并）。官方示例为[config-docker-compat.json](https://github.com/project-zot/zot/blob/v2.1.23/examples/config-docker-compat.json)。未修改Zot源码。独立探针验证开关开启后标准docker push/pull成功、原媒体类型与Digest保持；完整双目标验收另记录。
