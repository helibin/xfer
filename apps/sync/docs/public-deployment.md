# Xfer Sync 公开部署指南

本页完整配置对应已发布的 `registry-sync:1.3.1`，该版本要求显式管理和指标密钥。本地 `xfer-sync:1.3.2-local.20261210.1` 候选增加仅 HUB_TOKEN 启动模式，公开新标签尚未证实；请使用[本地首用页](http://127.0.0.1:4174/#sync)的候选归档和匹配示例，勿将最简配置套用到旧镜像。当前公网 Registry 返回 Basic 鉴权挑战，没有匿名 Bearer token 端点；这不能证明标签缺失。

Xfer Sync（镜像名仍为 `registry-sync`）接收 Hub 的 Zot Events 或 Harbor Webhook，按策略复制到第三方 OCI Registry，并把批次结果写入 SQLite outbox 后发送通知。它是单实例服务：Hub 是事件和镜像来源，目标 Registry 只由 Xfer Sync 写入。

## 架构

```text
Hub (Zot / Harbor) --webhook--> Xfer Sync :8080 --OCI--> 第三方 Registry
                                      |-- SQLite queue.db
                                      `-- 飞书/钉钉（可选）
```

Xfer Relay 是另一条独立入口：中转机上传七牛 Kodo，本机取回文件；它不属于 Xfer Sync 的镜像同步链路，也不共用本服务配置或数据库。

## 最小部署

```sh
export XFER_SYNC_IMAGE='registry.example.invalid/public/registry-sync:1.3.1@sha256:2ec8484e6b2d480369c38cd6e7d7a425bb913795059c27cba103b4ad1ae1daa8'
mkdir -p xfer-sync
cd xfer-sync
```

保存为 `compose.yaml`：

```yaml
services:
  xfer-sync:
    image: ${XFER_SYNC_IMAGE:?set XFER_SYNC_IMAGE}
    command: [serve]
    env_file: .env
    environment: {REGISTRY_SYNC_CONFIG: /etc/registry-sync/config.yaml}
    volumes:
      - ./config.yaml:/etc/registry-sync/config.yaml:ro
      - queue:/var/lib/registry-sync
    ports: ["127.0.0.1:18080:8080"]
    read_only: true
    tmpfs: [/tmp:mode=1777,size=32m]
    cap_drop: [ALL]
    security_opt: [no-new-privileges:true]
    restart: unless-stopped
    healthcheck: {test: [CMD, /registry-sync, healthcheck], interval: 15s, timeout: 5s, retries: 3}
volumes:
  queue:
```

保存为 `config.yaml`（端点和环境变量名是公开占位符）：

```yaml
CONFIG_VERSION: 1
HTTP: {LISTEN: ":8080", METRICS_TOKEN_ENV: METRICS_TOKEN, ADMIN_TOKEN_ENV: ADMIN_TOKEN, MAX_BODY_BYTES: 1048576}
STORAGE: {PATH: /var/lib/registry-sync/queue.db}
WORKERS: {SYNC: 1, NOTIFY: 1, TASK_TIMEOUT: 30m, MAX_ATTEMPTS: 3, RETRY_BASE: 5s, RETRY_MAX: 1m}
RECONCILE: {ENABLED: false, INTERVAL: 10m}
SOURCES:
  - {ID: hub, REGISTRY: hub.example.invalid, USERNAME_ENV: HUB_USERNAME, PASSWORD_ENV: HUB_PASSWORD, WEBHOOK_TOKEN_ENV: HUB_TOKEN,
     PROVIDERS: [{TYPE: zot, EVENT_SOURCE: https://hub.example.invalid, EVENT_TYPE_PREFIX: zotregistry}]}
TARGETS: [{ID: destination, REGISTRY: target.example.invalid, USERNAME_ENV: TARGET_USERNAME, PASSWORD_ENV: TARGET_PASSWORD}]
POLICIES:
  - {ID: public-images, ENABLED: true, SOURCE: hub, REPOSITORIES: ["public/**"], TAGS_INCLUDE: ["*"], DESTINATIONS: [{TARGET: destination, STRIP_PREFIX: "public/", PREFIX: "public/"}]}
```

该最小配置启用 Zot provider。若 Hub 是 Harbor，将 `PROVIDERS` 替换为下面这一段（Harbor provider 不填写 `EVENT_SOURCE`/`EVENT_TYPE_PREFIX`），其余 source、策略和 token 环境变量保持一致：

```yaml
PROVIDERS:
  - TYPE: harbor
```

创建未提交的 `.env`：

```dotenv
XFER_SYNC_IMAGE=registry.example.invalid/public/registry-sync:1.3.1@sha256:2ec8484e6b2d480369c38cd6e7d7a425bb913795059c27cba103b4ad1ae1daa8
METRICS_TOKEN=CHANGE_ME_METRICS_TOKEN
ADMIN_TOKEN=CHANGE_ME_ADMIN_TOKEN
HUB_TOKEN=CHANGE_ME_HUB_TOKEN
HUB_USERNAME=CHANGE_ME_HUB_USERNAME
HUB_PASSWORD=CHANGE_ME_HUB_PASSWORD
TARGET_USERNAME=CHANGE_ME_TARGET_USERNAME
TARGET_PASSWORD=CHANGE_ME_TARGET_PASSWORD
```

## 启动、Webhook 与验证

先创建 `.env` 和 `config.yaml`，再执行命令；命名卷由 Docker 创建，容器内 UID 65532 可直接写入，避免宿主机 `./data` bind mount 的所有权差异。若必须使用 bind mount，先创建目录并让 Docker 容器用户可写（例如 `mkdir -p data && chmod 0700 data`，按实际 UID/GID 调整），再启动服务。

```sh
docker compose --env-file .env -f compose.yaml config --quiet
docker compose --env-file .env -f compose.yaml pull
docker compose --env-file .env -f compose.yaml up -d
docker compose --env-file .env -f compose.yaml exec -T xfer-sync /registry-sync healthcheck
curl -fsS http://127.0.0.1:18080/health/live
curl -fsS http://127.0.0.1:18080/health/ready
```

首次 `up -d` 后等待 healthcheck（通常 15–30 秒，数据库迁移完成后才会 ready）；若立即查询返回失败，重复 `docker compose ... ps` 和两个 curl，不要删除 queue 卷。容器只监听 loopback；要让 Zot/Harbor 远端投递，使用现有可达的 HTTPS 反向代理把公开地址转发到宿主机 `127.0.0.1:18080`，保留 TLS、限制 `/v1/events/` 路径并禁止记录 Authorization。不要把 loopback 地址直接填写到远端 Registry 的 Webhook。

Zot sink 使用代理后的 `https://<xfer-host>/v1/events/zot/hub`，事件 source 必须与 `EVENT_SOURCE` 一致，并只发送一个 `Authorization: Bearer <HUB_TOKEN>`。Harbor provider 切换后，项目 Webhook 使用 HTTP、Default 或 CloudEvents、Artifact pushed，地址为 `https://<xfer-host>/v1/events/harbor/hub`，Authorization 使用同一来源 token；详见 [Zot Events](zot-events.md) 与 [Harbor Webhook](harbor-webhook.md)。日志事件名为 `webhook_received`、`sync_task_started`、`sync_task_finished`；`accepted` 只表示入队，最终状态以任务日志和目标 digest 为准。

用测试 Registry 推送 `public/smoke:v1`，查看 `webhook_received` 和 `sync_task_finished`，再从目标读取同一 tag 的 digest。完整真实本地 Zot 推送/同步命令见 [本仓验收入口](../README.md) 与 `tests/e2e`；公开示例不含真实 token、通知 URL、私有仓库、生产网络或 Relay 实现。
