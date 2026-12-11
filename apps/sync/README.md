# Xfer Sync

Xfer Sync 接收 Zot / Harbor OCI 事件，按路由复制镜像，使用 SQLite 持久队列与通知 outbox。模块名与二进制保持 `registry-sync`，Xfer 镜像名为 `xfer-sync`；VERSION/CHANGELOG 独立于 Relay 和官网。[来源与授权说明](SOURCE.md)。

需要 Go 1.27.4，容器验收另需 Docker Compose、Python 3 和 OpenSSL。从仓库根执行：

```sh
make sync-setup sync-check sync-test-race sync-build
make sync-image LOCAL_IMAGE=xfer-sync:1.3.2
REGISTRY_SYNC_TEST_IMAGE=xfer-sync:1.3.2 make sync-test-container sync-test-notification
```

也可在本目录执行 `make setup check test-race build image`。Docker build context 是 apps/sync/，二进制在 bin/registry-sync。`make test-e2e` 是本地二进制与隔离 Zot 回归；tests/e2e/container.py 验证候选镜像真实 Compose 推送与恢复，tests/e2e/notification_card.py 验证双目标 digest、outbox sent、本地 HTTPS 捕获及已批准卡片布局，只允许本地捕获，无真实群发送入口。运行证据在忽略的 artifacts/，不代表云端验收。

首次部署复制 deploy/config.example.yaml 到 deploy/config.yaml、deploy/.env.example 到 deploy/.env，修改脱敏端点并在本地注入秘密，再执行 `make up`。部署前核验固定版本与 digest；官网同时提供固定版本归档与 SHA256。

- [部署](docs/deployment.md)、[公开示例](docs/public-deployment.md)、[Compose](deploy/compose.yaml)
- [配置](docs/configuration.md)、[通知](docs/notifications.md)、[架构](docs/architecture.md)
- [第三方 API](docs/public-api.md)、[OpenAPI](contracts/openapi.yaml)、[配置 schema](contracts/config.schema.json)
- [Zot 事件](docs/zot-events.md)、[Harbor Webhook](docs/harbor-webhook.md)

`make release-image` 保留人工发布入口，需显式 REGISTRY/DOCKER_USER/DOCKER_PASSWORD/IMAGE_TAG，稳定标签必须等于 VERSION，保留原脚本的 latest 更新行为；根 `make sync-release-image` 转发此入口。CI 只验证，不调用发布、部署、登录和推送脚本。SQLite schema 4 不可直接旧版降级；回滚须停服、恢复升级前一致性备份并使用匹配镜像。
