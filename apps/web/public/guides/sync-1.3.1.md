# Existing Registry Sync 1.3.1 configuration

This historical image requires three independent secrets: HUB_TOKEN, ADMIN_TOKEN and METRICS_TOKEN. It cannot use the minimal new-candidate configuration. Current anonymous public pull access is unconfirmed; this reference does not claim that the tag is missing or publicly downloadable.

Keep administration and metrics private. Replace the registry hostnames and use least-privilege credentials. A cached image does not establish current public availability.

## .env

```dotenv
REGISTRY_SYNC_IMAGE=hub.vlb.cn/public/registry-sync:1.3.1@sha256:2ec8484e6b2d480369c38cd6e7d7a425bb913795059c27cba103b4ad1ae1daa8
METRICS_TOKEN=CHANGE_ME_METRICS_TOKEN
ADMIN_TOKEN=CHANGE_ME_ADMIN_TOKEN
HUB_TOKEN=CHANGE_ME_HUB_TOKEN
HUB_USERNAME=CHANGE_ME_HUB_READ_USER
HUB_PASSWORD=CHANGE_ME_HUB_PASSWORD
ACR_USERNAME=CHANGE_ME_ACR_WRITE_USER
ACR_PASSWORD=CHANGE_ME_ACR_PASSWORD
TCR_USERNAME=CHANGE_ME_TCR_WRITE_USER
TCR_PASSWORD=CHANGE_ME_TCR_PASSWORD
```

## config.yaml

```yaml
CONFIG_VERSION: 1
HTTP: {LISTEN: ":8080", METRICS_TOKEN_ENV: METRICS_TOKEN, ADMIN_TOKEN_ENV: ADMIN_TOKEN, MAX_BODY_BYTES: 1048576}
STORAGE: {PATH: /var/lib/registry-sync/queue.db}
WORKERS: {SYNC: 1, NOTIFY: 1, TASK_TIMEOUT: 30m, MAX_ATTEMPTS: 3, RETRY_BASE: 5s, RETRY_MAX: 1m}
RECONCILE: {ENABLED: false, INTERVAL: 10m}
SOURCES:
  - ID: hub
    REGISTRY: hub.example.invalid
    USERNAME_ENV: HUB_USERNAME
    PASSWORD_ENV: HUB_PASSWORD
    WEBHOOK_TOKEN_ENV: HUB_TOKEN
    PROVIDERS: [{TYPE: harbor}]
TARGETS:
  - {ID: acr, REGISTRY: acr.example.invalid, USERNAME_ENV: ACR_USERNAME, PASSWORD_ENV: ACR_PASSWORD}
  - {ID: tcr, REGISTRY: tcr.example.invalid, USERNAME_ENV: TCR_USERNAME, PASSWORD_ENV: TCR_PASSWORD}
POLICIES:
  - ID: public-images
    ENABLED: true
    SOURCE: hub
    REPOSITORIES: ["public/**"]
    TAGS_INCLUDE: ["*"]
    DESTINATIONS:
      - {TARGET: acr, STRIP_PREFIX: "public/", PREFIX: "public/"}
      - {TARGET: tcr, STRIP_PREFIX: "public/", PREFIX: "public/"}
```

## compose.yaml

```yaml
services:
  xfer-sync:
    image: ${REGISTRY_SYNC_IMAGE:?set REGISTRY_SYNC_IMAGE}
    platform: linux/amd64
    command: [serve]
    env_file: .env
    environment: {REGISTRY_SYNC_CONFIG: /etc/registry-sync/config.yaml}
    volumes:
      - ./config.yaml:/etc/registry-sync/config.yaml:ro
      - queue:/var/lib/registry-sync
    ports: ["127.0.0.1:18080:8080"]
    read_only: true
    tmpfs: ["/tmp:mode=1777,size=32m"]
    cap_drop: [ALL]
    security_opt: [no-new-privileges:true]
    restart: unless-stopped
    healthcheck:
      test: [CMD, /registry-sync, healthcheck]
      interval: 15s
      timeout: 5s
      retries: 3
volumes:
  queue:
```

## Start

```sh
chmod 600 .env
docker compose config --quiet
docker compose run --rm --no-deps xfer-sync check
docker compose up -d
```

Webhook routes: `/v1/events/harbor/hub` for Harbor 2.14, `/v1/events/zot/hub` for Zot 2.1.23. Select the matching provider and event-source configuration; authenticate with HUB_TOKEN only on webhook requests.
