import './style.css'

const repository = 'https://github.com/helibin/xfer'
const syncVersion = '1.3.2'
const syncImage = `xfer-sync:${syncVersion}`
const syncArchive = `xfer-sync-linux-amd64.tar.gz`
const syncArchiveURL = new URL(`/releases/xfer-sync/${syncVersion}/${syncArchive}`, location.origin).href
const releaseVersion = import.meta.env.VITE_XFER_VERSION || '0.2.0'
const releaseBase = (import.meta.env.VITE_XFER_RELEASE_BASE_URL || '/releases').replace(/\/$/, '')
const installerURL = new URL('/install.sh', location.origin).href
const install = `curl -fsSL ${installerURL} | sh`
const escapeHTML = (text) => text.replaceAll('&', '&amp;').replaceAll('<', '&lt;').replaceAll('>', '&gt;').replaceAll('"', '&quot;')
const snippet = (id, label, text, kind = 'sh') => `
  <div class="snippet" data-kind="${kind}">
    <div class="snippet-heading"><span>${label}</span><span class="copy"><button type="button" command="--copy" commandfor="${id}">复制<span class="sr-only">${label}</span></button><span class="copy-status" role="status"></span></span></div>
    <pre tabindex="0" role="region" aria-label="${label}"><code id="${id}">${escapeHTML(text)}</code></pre>
  </div>`

const upload = 'xfer upload ./hello.txt'
const download = 'xfer download ./received'
const syncEnv = `REGISTRY_SYNC_IMAGE=${syncImage}
HUB_TOKEN=CHANGE_ME_HUB_TOKEN

# Optional: uncomment only with matching YAML references.
# Private source: read access; private targets: scoped write access.
# HUB_USERNAME=CHANGE_ME_HUB_USERNAME
# HUB_PASSWORD=CHANGE_ME_HUB_PASSWORD
# ACR_USERNAME=CHANGE_ME_ACR_USERNAME
# ACR_PASSWORD=CHANGE_ME_ACR_PASSWORD
# TCR_USERNAME=CHANGE_ME_TCR_USERNAME
# TCR_PASSWORD=CHANGE_ME_TCR_PASSWORD
# Notifications: HTTPS URLs; signing secrets are separate from HTTP tokens.
# FEISHU_WEBHOOK_URL=https://open.feishu.cn/open-apis/bot/v2/hook/CHANGE_ME
# FEISHU_SIGNING_SECRET=CHANGE_ME_FEISHU_SIGNING_SECRET
# DINGTALK_WEBHOOK_URL=https://oapi.dingtalk.com/robot/send?access_token=CHANGE_ME
# DINGTALK_SIGNING_SECRET=CHANGE_ME_DINGTALK_SIGNING_SECRET
# Healthcheck command only; default shown, no override needed.
# REGISTRY_SYNC_HEALTH_URL=http://127.0.0.1:8080/health/ready`
const syncConfig = `CONFIG_VERSION: 1
HTTP:
  LISTEN: ":8080"
  MAX_BODY_BYTES: 1048576
STORAGE: {PATH: /var/lib/registry-sync/queue.db}
WORKERS: {SYNC: 1, NOTIFY: 1, TASK_TIMEOUT: 30m, MAX_ATTEMPTS: 3, RETRY_BASE: 5s, RETRY_MAX: 1m}
RECONCILE: {ENABLED: false, INTERVAL: 10m}
SOURCES:
  - ID: hub
    REGISTRY: hub.example.invalid
    # USERNAME_ENV: HUB_USERNAME
    # PASSWORD_ENV: HUB_PASSWORD
    WEBHOOK_TOKEN_ENV: HUB_TOKEN
    PROVIDERS:
      - TYPE: harbor
      # Optional Zot provider; match the Hub event source exactly.
      # - TYPE: zot
      #   EVENT_SOURCE: https://hub.example.invalid
      #   EVENT_TYPE_PREFIX: zotregistry
TARGETS:
  - ID: acr
    REGISTRY: acr.example.invalid
    # USERNAME_ENV: ACR_USERNAME
    # PASSWORD_ENV: ACR_PASSWORD
  - ID: tcr
    REGISTRY: tcr.example.invalid
    # USERNAME_ENV: TCR_USERNAME
    # PASSWORD_ENV: TCR_PASSWORD
# Optional notifications: enable channel(s), .env values AND policy NOTIFY.
# CHANNELS:
#   - ID: releases
#     TYPE: feishu
#     WEBHOOK_ENV: FEISHU_WEBHOOK_URL
#     SIGNING_SECRET_ENV: FEISHU_SIGNING_SECRET
#     STYLE: standard
#     FORMAT: native
#     LANGUAGE: zh-CN
#     TIMEZONE: UTC
#   - ID: operations
#     TYPE: dingtalk
#     WEBHOOK_ENV: DINGTALK_WEBHOOK_URL
#     SIGNING_SECRET_ENV: DINGTALK_SIGNING_SECRET
POLICIES:
  - ID: public-images
    ENABLED: true
    SOURCE: hub
    REPOSITORIES: ["public/**"]
    TAGS_INCLUDE: ["*"]
    # NOTIFY: [releases, operations]
    DESTINATIONS:
      - {TARGET: acr, STRIP_PREFIX: "public/", PREFIX: "public/"}
      - {TARGET: tcr, STRIP_PREFIX: "public/", PREFIX: "public/"}`
const compose = `services:
  xfer-sync:
    image: \${REGISTRY_SYNC_IMAGE:?set REGISTRY_SYNC_IMAGE}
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
  queue:`

const syncHTTPEnv = `# Optional: uncomment only the tokens you enable in HTTP.
# Each enabled token must differ from HUB_TOKEN and each other.
# ADMIN_TOKEN=CHANGE_ME_ADMIN_TOKEN
# METRICS_TOKEN=CHANGE_ME_METRICS_TOKEN
# NOVA_STACK_API_TOKEN=CHANGE_ME_API_CLIENT_TOKEN`
const syncHTTPConfig = `  # ADMIN_TOKEN_ENV: ADMIN_TOKEN
  # METRICS_TOKEN_ENV: METRICS_TOKEN
  # API_CLIENTS:
  #   - ID: nova-stack
  #     TOKEN_ENV: NOVA_STACK_API_TOKEN
  #     PERMISSIONS: ["tasks:read"]`

const verifyRegistry = (target) => `(\n  set -eu
  source_image='hub.example.invalid/public/smoke:v1'
  target_image='${target}.example.invalid/public/smoke:v1'
  docker login hub.example.invalid
  docker login ${target}.example.invalid
  source_digest=$(docker buildx imagetools inspect "$source_image" --format '{{.Manifest.Digest}}')
  target_digest=$(docker buildx imagetools inspect "$target_image" --format '{{.Manifest.Digest}}')
  printf '%s\\n' "$source_digest" | grep -Eq '^sha256:[0-9a-f]{64}$'
  printf '%s\\n' "$target_digest" | grep -Eq '^sha256:[0-9a-f]{64}$'
  printf 'Source: %s@%s\\nTarget: %s@%s\\n' "$source_image" "$source_digest" "$target_image" "$target_digest"
  if [ "$source_digest" != "$target_digest" ]; then
    printf 'FAIL: top-level digests differ\\n' >&2
    exit 1
  fi
  printf 'PASS: identical top-level manifest/index digest\\n'
)`

document.querySelector('#app').innerHTML = `
  <a class="skip-link" href="#hero-title">跳到主要内容</a>
  <header class="site-header">
    <a class="brand" href="#top" aria-label="Xfer 首页"><span class="brand-mark" aria-hidden="true">↗</span>Xfer</a>
    <nav aria-label="主导航"><a href="#relay">Relay 指南</a><a href="#sync">Sync 指南</a><a href="#install">安装</a><a href="#docs">文档</a></nav>
    <button class="theme-toggle" type="button" aria-label="切换浅色主题" aria-pressed="false">◐</button>
    <button class="locale-toggle" type="button" aria-label="Switch to English">EN</button>
  </header>
  <main id="top">
    <section class="hero">
      <div class="hero-inner">
        <p class="eyebrow">自己掌控存储，连接不同网络</p>
        <h1 id="hero-title" tabindex="-1"><span class="wordmark">Xfer<span aria-hidden="true">↗</span></span><span class="hero-title">跨网络传文件，<br>向多仓库分发镜像。</span></h1>
        <p class="hero-lede">先选你要完成的任务，按指南走完第一次传输。</p>
        <div class="paths" id="workflows">
          <a class="path" href="#relay"><div class="path-top"><span>01 / Xfer Relay</span><b aria-hidden="true">↗</b></div><h2>把文件带回本机</h2><p>中转机 <span aria-hidden="true">→</span> 七牛 Kodo <span aria-hidden="true">→</span> 本机</p><span class="path-action">开始 Relay 指南 <span aria-hidden="true">↓</span></span></a>
          <a class="path" href="#sync"><div class="path-top"><span>02 / Xfer Sync</span><b aria-hidden="true">↗</b></div><h2>推送一次，分发镜像</h2><p>Hub 收镜像 <span aria-hidden="true">→</span> Sync <span aria-hidden="true">→</span> ACR / TCR</p><span class="path-action">开始 Sync 指南 <span aria-hidden="true">↓</span></span></a>
        </div>
        <p class="hero-foot">Relay 是命令行工具 · Sync 是独立 Docker 服务</p>
      </div>
    </section>

    <section class="guide section-pad" id="relay">
      <div class="guide-heading"><p class="eyebrow">01 / Xfer Relay</p><h2>从中转机出发，<br><span>在本机拿到文件。</span></h2><p>两台设备都能访问七牛 Kodo 或你的 SSH 服务器，就能开始。</p></div>
      <ol class="flow" aria-label="Relay 入门三步"><li><a href="#install"><strong>下载</strong><span>两端只需安装 xfer</span></a></li><li><a href="#configure"><strong>配置中转</strong><span>七牛 Kodo 或自有 SSH 服务器</span></a></li><li><a href="#transfer"><strong>收发文件</strong><span>上传端发送 · 接收端取回</span></a></li></ol>
      <ol class="steps">
        <li id="install"><div class="step-label">两台设备 · 终端</div><h3>下载 xfer</h3><p>选择平台下载 Relay 0.2.0，或用下方 HTTPS 命令自动选包并校验安装。无需 Go 或 sudo。</p>
          <div class="inline-links downloads">${[['darwin-amd64', 'macOS Intel'], ['darwin-arm64', 'macOS Apple Silicon'], ['linux-amd64', 'Linux amd64'], ['linux-arm64', 'Linux arm64']].map(([platform, label]) => `<a download href="${escapeHTML(releaseBase)}/${escapeHTML(releaseVersion)}/xfer-${platform}.tar.gz">${label} ↓</a>`).join('')}</div>
          <p class="note">默认安装到 <code>~/.local/bin</code>。已有 PATH 可直接运行；缺少时安装器为默认 Bash/Zsh 保存配置，打开新终端后生效。当前终端可使用安装器打印的完整路径；其他 Shell 按提示自行配置。</p>
          ${snippet('source-install', '自动安装', install)}
          <p class="note"><span>候选版本：</span><code>${escapeHTML(releaseVersion)}</code></p>
        </li>
        <li id="configure"><div class="step-label">两台设备 · 终端</div><h3>配置中转</h3><p>两端运行向导，选择相同的中转方式。</p>
          ${snippet('relay-init', '配置向导', 'xfer init')}
          <p><strong>七牛 Kodo：</strong>填入各自 AK/SK、同一个 Bucket 与前缀；暂不用 Harbor 可直接回车。向导自动准备所需工具。</p>
          <p><strong>自有 SSH 服务器：</strong>填入地址、用户名、已存在的目录、私钥和可信 known_hosts；两端使用同一个远端目录。</p>
          <p class="note">凭据只在本机输入和保存，请勿分享配置文件。配置后可选检查连接；检查不会上传或删除文件，也不证明读写权限。</p>
          ${snippet('relay-test', '可选连接检查', 'xfer test')}
        </li>
        <li id="transfer"><div class="step-label">上传端 → 接收端</div><h3>收发文件</h3><p>两端可以在不同本地目录运行。SSH 使用文件名收发，共用向导中配置的服务器目录。</p>
          <details class="legacy" open><summary>自有服务器 SSH/SFTP</summary>
            ${snippet('ssh-upload', '上传端', "printf 'hello xfer\\n' > hello.txt\nxfer upload hello.txt")}
            ${snippet('ssh-download', '接收端', 'xfer download hello.txt\ncat hello.txt')}
            <p class="result">文件下载到当前目录并自动核对 SHA256；服务器目录中的 hello.txt 也可直接读取。同名文件拒绝覆盖。</p>
          </details>
          <details class="legacy"><summary>七牛 Kodo</summary>
            ${snippet('relay-upload', '上传端', upload)}
            ${snippet('relay-download', '接收端', download)}
            <p class="note">先在上传端准备 hello.txt。两端沿用已配置的 Bucket 与前缀；./received 是接收方的本地目的目录，文件保存为 ./received/hello.txt，同名文件拒绝覆盖。普通文件无需 Docker。</p>
          </details>
          <p class="note">旧版 put/get 参数和旧对象仍可读取。服务器须支持 SFTP 硬链接；不支持时原文件保持不变，安装或上传失败请按错误提示处理，不要删除 objects 元数据目录。</p>
        </li>
      </ol>
      <a class="next-guide" href="#sync">需要自动分发镜像？继续看 Sync 指南 <span aria-hidden="true">↗</span></a>
    </section>

    <section class="guide sync-section section-pad" id="sync">
      <div class="guide-heading"><p class="eyebrow">02 / Xfer Sync</p><h2>镜像推到 Hub，<br><span>再分发到 ACR / TCR。</span></h2><p>Sync 接收推送事件，按策略从 Hub 读取镜像并写入目标仓库。它使用独立的 Docker 镜像与配置，不使用 Relay CLI 或 Kodo。</p></div>
      <ol class="flow" aria-label="Sync 镜像分发流程"><li><strong>Hub · Harbor / Zot</strong><span>接收 docker push · 发送 Webhook</span></li><li><strong>Xfer Sync</strong><span>Linux Docker 服务 · 持久队列</span></li><li><strong>ACR / TCR</strong><span>目标仓库 · 核对相同 digest</span></li></ol>
      <div class="prepare"><h3>先准备好</h3><ul><li>源 Hub 的读取权限、目标仓库的写入权限，以及已创建的命名空间；本例匹配 public/**，保留 public/。</li><li>Docker Compose 主机可访问源与目标；Hub 可通过受信任 HTTPS 地址投递到 Sync 的事件路径。仅代理该路径，不开放管理接口和 metrics。</li><li>Sync 1.3.2 固定 linux/amd64，仅需 HUB_TOKEN，管理与指标默认关闭。</li></ul></div>
      <ol class="steps">
        <li><div class="step-label">Docker 主机 · 任意工作目录</div><h3>下载 Sync 镜像归档</h3>
          <details class="legacy" id="sync-local" open><summary>Sync 1.3.2 归档与兼容说明</summary>
          <p><strong>固定版本归档：</strong>下载、校验并加载已验证的 linux/amd64 归档，继续使用下方 .env 和最简配置。</p>
          ${snippet('sync-build', '加载与检查 Sync 镜像', `mkdir -p xfer-sync && cd xfer-sync &&\n  curl -fsSLO ${syncArchiveURL} &&\n  curl -fsSLO ${syncArchiveURL}.sha256 &&\n  (if command -v sha256sum >/dev/null; then sha256sum -c ${syncArchive}.sha256; else shasum -a 256 -c ${syncArchive}.sha256; fi) &&\n  gzip -dc ${syncArchive} | docker load &&\n  docker image inspect ${syncImage} --format '{{.Os}}/{{.Architecture}}'`)}
          <p class="note">后续命令都在此主机的 <code>xfer-sync</code> 目录运行。Sync 是独立容器，不使用 Relay 安装器。</p>
          <p class="note">已有 registry-sync:1.3.1 的用户请使用其完整鉴权配置，不能套用下方最简示例。</p><a href="/guides/sync-1.3.1.md">旧 1.3.1 完整配置与兼容说明 ↗</a>
          </details>
        </li>
        <li id="sync-files"><div class="step-label">Docker 主机 · xfer-sync</div><h3>分别保存三个文件</h3><p>在同一个 xfer-sync 目录分别保存 .env、config.yaml、compose.yaml；每个复制按钮仅复制该文件的完整内容。最小启动只需替换 HUB_TOKEN，其余可选项默认注释。</p><p>只需把 HUB_TOKEN 换成独立的事件密钥。管理与 metrics 默认关闭，未配置时返回 404；不要复用其他管理密钥，也不要提交真实 .env。</p>
          ${snippet('sync-env', '保存为 .env', syncEnv, 'dotenv')}
          <p>把 config.yaml 的 <code>hub.example.invalid</code>、<code>acr.example.invalid</code>、<code>tcr.example.invalid</code> 替换成各 Registry 的主机名，不含协议或命名空间。按实际 ACR/TCR 命名空间修改策略的 PREFIX；本例两边均为 public。</p>
          ${snippet('sync-config', '保存为 config.yaml', syncConfig, 'yaml')}
          <details class="legacy" id="sync-options"><summary>可选变量与功能启用方式</summary><p>配置省略 Registry 登录，仅适用于既有授权环境允许匿名访问的源和目标。私有 Hub、ACR/TCR 需要各自的最小读写权限账号；不要为简化配置而开放仓库匿名写入。</p>
            <p>REGISTRY_SYNC_IMAGE 必填，用于 Compose 的 image 插值；env_file 将 .env 传给容器。应用只固定读取 REGISTRY_SYNC_CONFIG（Compose 已指定挂载路径）与 REGISTRY_SYNC_HEALTH_URL（仅 healthcheck，默认 /health/ready）。YAML 不做文本插值，端口、并发、策略和通知展示选项直接改 YAML，没有对应的通用环境开关。</p>
            <p>仅在 .env 添加密钥不会开启路由或登录。私有 Registry 要同时取消对应 USERNAME_ENV、PASSWORD_ENV 及 .env 两项的注释；必须成对填写。宿主机 docker login 不会传入 Sync 容器。</p>
            <p>需要管理、指标或独立 API 客户端时，将下方变量追加到已有 .env，将 YAML 字段合并到已有 HTTP 下并保留 LISTEN、MAX_BODY_BYTES；这两个片段不能覆盖完整文件。仅取消所需功能的注释并填写独立密钥。</p>
            ${snippet('sync-http-env', '追加到 .env（可选）', syncHTTPEnv, 'dotenv')}
            ${snippet('sync-http-config', '合并到 config.yaml 的 HTTP 下（可选）', syncHTTPConfig, 'yaml')}
            <p>管理与指标需分别启用 HTTP.ADMIN_TOKEN_ENV、HTTP.METRICS_TOKEN_ENV。API_CLIENTS 需启用整个列表、独立 TOKEN_ENV 与 PERMISSIONS，可只授予 tasks:read 或 tasks:retry；权限覆盖全实例。关闭 admin 不影响独立客户端，所有启用的 HTTP、客户端与不同 source 令牌值必须互异，不能与 Webhook 合并为单一令牌。</p>
            <p>HUB_TOKEN 是必填事件令牌。Harbor 和 Zot 均继承 source 的 HUB_TOKEN，无需独立 provider 令牌。启用 Zot 时取消对应列表与字段的注释，EVENT_SOURCE 须与 Hub 一致；不要在 Harbor 上加 EVENT_*。</p>
            <p>通知需取消 CHANNELS、所选渠道字段及策略 NOTIFY 的注释，再填各自 WEBHOOK_ENV 引用的 HTTPS URL。飞书开启签名校验才需 SIGNING_SECRET_ENV；未开启时删除该字段。钉钉必须填写签名密钥。显式引用缺失或空值会使 check / 启动失败，不会自动降级；通知与登录不复用管理密钥。</p>
          </details>
          <p>Compose 只监听本机回环地址，用命名卷保存 SQLite 队列，单实例运行。不要让两个实例共用活动队列，也不要用删卷来处理启动失败。</p>
          ${snippet('sync-compose', '保存为 compose.yaml', compose, 'yaml')}
        </li>
        <li><div class="step-label">Docker 主机 · xfer-sync</div><h3>检查配置并启动</h3>
          ${snippet('sync-start', '启动与健康检查', 'chmod 600 .env\ndocker compose --env-file .env -f compose.yaml config --quiet &&\n  docker compose run --rm --no-deps xfer-sync check &&\n  docker compose --env-file .env -f compose.yaml up -d\ndocker compose ps\ndocker compose exec -T xfer-sync /registry-sync healthcheck\ncurl -fsS http://127.0.0.1:18080/health/live\ncurl -fsS http://127.0.0.1:18080/health/ready')}
          <p class="result">等待约 15–30 秒并重试检查，直到容器 healthy、两项健康检查成功。它们只证明服务就绪；还没有验证 Hub 投递或 ACR/TCR 复制。</p>
        </li>
        <li><div class="step-label">反向代理主机 + Harbor 管理界面</div><h3>让 Hub 的 Webhook 找到 Sync</h3><p>在你的 HTTPS 代理上将事件路径转发到 Docker 主机的 <code>127.0.0.1:18080</code>（代理同机时）。代理异机时需单独配置受保护的可达上游。保留 TLS，不记录 Authorization，不把 loopback URL 填给远端 Hub。</p>
          <p>在 Harbor 的 <strong>Projects → public → Webhooks</strong> 添加策略：HTTP，Default 或 CloudEvents，勾选 <strong>Artifact pushed</strong>，保持证书校验开启。Endpoint 填下方地址并替换域名；Auth Header 填 <code>Bearer </code> 加 .env 中实际的 <code>HUB_TOKEN</code>。末段 <code>hub</code> 对应配置的 SOURCES.ID。</p>
          ${snippet('sync-webhook', 'Harbor Webhook Endpoint', 'https://sync.example.invalid/v1/events/harbor/hub', 'text')}
          <figure class="webhook-diagram"><img src="/guides/harbor-webhook.svg" alt="Harbor 2.14 Webhook 配置示意图" width="760" height="360" loading="lazy"><figcaption>Harbor 2.14 配置示意图，非产品截图。小屏可左右滑动查看完整图。</figcaption></figure>
          <p class="note">依据 Harbor 2.14 官方文档配置；Default 与 CloudEvents 均支持。认证令牌只用于事件路径，不复用管理密钥。</p>
          <details class="legacy"><summary>Zot 2.1.23 Hub 配置</summary><p>在 Sync 的 SOURCES 中将 PROVIDERS 改为 [{TYPE: zot, EVENT_SOURCE: "https://hub.example.invalid", EVENT_TYPE_PREFIX: zotregistry}]，保持 ID: hub 和 WEBHOOK_TOKEN_ENV: HUB_TOKEN。将下方片段合并到 Zot 配置文件，保留原有存储、端口与鉴权。</p>
            ${snippet('zot-config', 'Zot 配置文件片段', JSON.stringify({extensions:{events:{enable:true,source:'https://hub.example.invalid',typePrefix:'zotregistry',sinks:[{type:'http',address:'https://sync.example.invalid/v1/events/zot/hub',credentials:{token:'REPLACE_WITH_HUB_TOKEN'}}]}}}, null, 2), 'json')}
            <p class="note">将 REPLACE_WITH_HUB_TOKEN 替换为 .env 中同一个 HUB_TOKEN；Zot 不会在 JSON 内展开环境变量。只配置 credentials.token，避免重复 Authorization。Zot 发送 CloudEvents binary；Sync 接受 image.updated，忽略其他已鉴权事件。重启 Zot 后推送测试标签并检查投递日志。</p>
            <figure class="webhook-diagram"><img src="/guides/zot-webhook.svg" alt="Zot 2.1.23 HTTP sink 配置示意图" width="760" height="360" loading="lazy"><figcaption>Zot 2.1.23 配置示意图，非产品截图。小屏可左右滑动查看完整图。</figcaption></figure>
          </details>
          <p class="inline-links"><a href="https://goharbor.io/docs/2.14.0/working-with-projects/project-configuration/configure-webhooks/">Harbor 2.14 官方文档 ↗</a><a href="https://zotregistry.dev/v2.1.23/articles/events/">Zot 2.1.23 官方文档 ↗</a></p>
        </li>
        <li><div class="step-label">能访问 Registry 的终端 + Docker 主机</div><h3>推送测试标签，核对两端结果</h3><p>把下面三个主机名换成与你 config.yaml 一致的值。使用你已有且获准分发的本地镜像，先替换 <code>YOUR_LOCAL_IMAGE:TAG</code>；登录时交互输入凭据。</p>
          ${snippet('sync-push', '推送测试镜像', 'docker login hub.example.invalid &&\n  docker tag YOUR_LOCAL_IMAGE:TAG hub.example.invalid/public/smoke:v1 &&\n  docker push hub.example.invalid/public/smoke:v1')}
          <p>在 Docker 主机查看 <code>webhook_received</code>、<code>sync_task_started</code> 与 <code>sync_task_finished</code>。分别运行下方验证块，每块只需要源 Hub 与当前目标的权限。</p>
          ${snippet('sync-logs', '检查 Sync 日志', 'docker compose logs --tail=100 xfer-sync')}
          <p>需要 Docker buildx 和 grep。每块独立设置完整源镜像:tag 与目标镜像:tag；按 config.yaml 的 PREFIX 替换主机、路径和标签，登录时交互输入各自凭据。源已获准匿名读取时可删去该块的 Hub 登录行；私有源必须保留。终端登录仅供本次检查，不替代 Sync 的 YAML 登录配置。</p>
          <h3>验证 TCR</h3>
          ${snippet('sync-verify-tcr', '验证 TCR', verifyRegistry('tcr'))}
          <h3>验证 ACR</h3>
          ${snippet('sync-verify-acr', '验证 ACR', verifyRegistry('acr'))}
          <p class="result">每块打印 PASS 且退出 0，表示查询时两个标签指向完全相同的顶层 manifest / index 字节；还需在日志确认该目标任务成功。202 accepted 只代表入队。相同 digest 不证明所有平台可运行、镜像可信或复制由 Sync 完成；本页示例不是实际云验收证据。</p>
          <p class="note">登录、读取或摘要格式错误会非零退出，FAIL 表示顶层摘要不一致：先查任务结果、标签变动和目标是否改写清单。多架构必须两边都比较完整 index，不能拿平台子 manifest 或 docker image inspect 的多条 RepoDigests 混比；单平台清单与 index 也不能混比。验证期间勿改标签，必要时用已记录 digest 复查；目标不支持多架构或发生格式转换时，本检查不判为一致。真实 ACR/TCR 权限、Webhook 和各平台拉取运行仍需另验。</p>
        </li>
      </ol>
    </section>

    <section class="docs-section section-pad" id="docs"><p class="eyebrow">继续查阅</p><h2>需要细节时，回到指南。</h2><div class="docs-links"><a href="${repository}/blob/main/README.md">Relay 快速开始 <span>安装、配置与常见报错 ↗</span></a><a href="${repository}/blob/main/docs/xfer-kodo-test.md">Kodo 验收 <span>两台设备的真实环境检查 ↗</span></a><a href="#sync">Sync 部署 <span>本页公开镜像部署与运行边界 ↑</span></a><a href="#sync-config">Sync 配置 <span>本页 Harbor 与双目标示例 ↑</span></a></div></section>
  </main>
  <footer class="site-footer"><a class="brand" href="#top"><span class="brand-mark" aria-hidden="true">↗</span>Xfer</a><span>你的网络，你的存储。</span><a href="${repository}">GitHub ↗</a></footer>
`

const timers = new WeakMap()
let lastMessage = ''
async function copy(button, target) {
  const status = button.nextElementSibling
  clearTimeout(timers.get(button))
  let message
  try {
    await navigator.clipboard.writeText(target.textContent)
    message = document.documentElement.lang === 'en' ? 'Copied' : '已复制'
  } catch {
    message = document.documentElement.lang === 'en' ? 'Copy failed; select the content below manually' : '复制失败，请手动选择下方内容'
  }
  if (message === lastMessage) message += '\u00a0'
  lastMessage = message
  status.textContent = message
  timers.set(button, setTimeout(() => { status.textContent = '' }, 3000))
}
document.addEventListener('command', (event) => {
  if (event.command === '--copy') copy(event.source, event.target)
}, true)
// Keep horizontal code navigation reliable when the browser selects another scroller.
document.addEventListener('keydown', (event) => {
  const region = event.target
  if (!region.matches?.('pre[tabindex="0"][role="region"]') || region.scrollWidth <= region.clientWidth) return
  if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey || !getSelection().isCollapsed) return
  if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return
  event.preventDefault()
  region.scrollLeft += event.key === 'ArrowRight' ? 40 : -40
})
if (!('CommandEvent' in window)) {
  document.addEventListener('click', (event) => {
    if (event.defaultPrevented) return
    const button = event.target.closest('button[command="--copy"]')
    if (button) copy(button, document.getElementById(button.getAttribute('commandfor')))
  })
}
document.querySelector('.theme-toggle').addEventListener('click', (event) => {
  const light = document.documentElement.classList.toggle('light-mode')
  event.currentTarget.setAttribute('aria-pressed', String(light))
  updateThemeLabel()
})

function updateThemeLabel() {
  const label = document.documentElement.classList.contains('light-mode') ? '切换深色主题' : '切换浅色主题'
  document.querySelector('.theme-toggle').setAttribute('aria-label', document.documentElement.lang === 'en' ? localeText[label] : label)
}

const localeText = {
  "在同一个 xfer-sync 目录分别保存 .env、config.yaml、compose.yaml；每个复制按钮仅复制该文件的完整内容。最小启动只需替换 HUB_TOKEN，其余可选项默认注释。": "Save .env, config.yaml and compose.yaml separately in the same xfer-sync directory. Each copy button copies that complete file only. For minimal startup, replace HUB_TOKEN; optional settings stay commented out.",
  "可选变量与功能启用方式": "Optional variables and how to enable features",
  "REGISTRY_SYNC_IMAGE 必填，用于 Compose 的 image 插值；env_file 将 .env 传给容器。应用只固定读取 REGISTRY_SYNC_CONFIG（Compose 已指定挂载路径）与 REGISTRY_SYNC_HEALTH_URL（仅 healthcheck，默认 /health/ready）。YAML 不做文本插值，端口、并发、策略和通知展示选项直接改 YAML，没有对应的通用环境开关。": "REGISTRY_SYNC_IMAGE is required for Compose image interpolation; env_file passes .env into the container. The application reads only REGISTRY_SYNC_CONFIG (the mounted path set by Compose) and REGISTRY_SYNC_HEALTH_URL (healthcheck only, default /health/ready) by fixed names. YAML has no text interpolation: edit ports, workers, policies and notification presentation directly in YAML; there are no generic environment switches for these settings.",
  "仅在 .env 添加密钥不会开启路由或登录。私有 Registry 要同时取消对应 USERNAME_ENV、PASSWORD_ENV 及 .env 两项的注释；必须成对填写。宿主机 docker login 不会传入 Sync 容器。": "Adding secrets to .env alone does not enable routes or registry login. For a private registry, uncomment its USERNAME_ENV and PASSWORD_ENV fields and both matching .env entries; the pair is required together. Host docker login credentials are not passed into the Sync container.",
  "需要管理、指标或独立 API 客户端时，将下方变量追加到已有 .env，将 YAML 字段合并到已有 HTTP 下并保留 LISTEN、MAX_BODY_BYTES；这两个片段不能覆盖完整文件。仅取消所需功能的注释并填写独立密钥。": "For administration, metrics or independent API clients, append the variables below to the existing .env and merge the YAML fields into its existing HTTP section, keeping LISTEN and MAX_BODY_BYTES. These two fragments must not replace the complete files. Uncomment only the features you need and set distinct secrets.",
  "追加到 .env（可选）": "Append to .env (optional)",
  "合并到 config.yaml 的 HTTP 下（可选）": "Merge into config.yaml HTTP (optional)",
  "管理与指标需分别启用 HTTP.ADMIN_TOKEN_ENV、HTTP.METRICS_TOKEN_ENV。API_CLIENTS 需启用整个列表、独立 TOKEN_ENV 与 PERMISSIONS，可只授予 tasks:read 或 tasks:retry；权限覆盖全实例。关闭 admin 不影响独立客户端，所有启用的 HTTP、客户端与不同 source 令牌值必须互异，不能与 Webhook 合并为单一令牌。": "For administration or metrics, enable HTTP.ADMIN_TOKEN_ENV or HTTP.METRICS_TOKEN_ENV respectively. API_CLIENTS needs the complete list, its own TOKEN_ENV and PERMISSIONS; grant tasks:read or tasks:retry as needed. Permissions cover the whole instance. Disabling admin leaves independent clients active. Enabled HTTP, client and different-source tokens must have distinct values; they cannot share one token with Webhooks.",
  "HUB_TOKEN 是必填事件令牌。Harbor 和 Zot 均继承 source 的 HUB_TOKEN，无需独立 provider 令牌。启用 Zot 时取消对应列表与字段的注释，EVENT_SOURCE 须与 Hub 一致；不要在 Harbor 上加 EVENT_*。": "HUB_TOKEN is the required event token. Harbor and Zot both inherit HUB_TOKEN from their source and need no separate provider token. To enable Zot, uncomment its list entry and fields; EVENT_SOURCE must match Hub. Do not add EVENT_* fields to Harbor.",
  "通知需取消 CHANNELS、所选渠道字段及策略 NOTIFY 的注释，再填各自 WEBHOOK_ENV 引用的 HTTPS URL。飞书开启签名校验才需 SIGNING_SECRET_ENV；未开启时删除该字段。钉钉必须填写签名密钥。显式引用缺失或空值会使 check / 启动失败，不会自动降级；通知与登录不复用管理密钥。": "For notifications, uncomment CHANNELS, the selected channel fields and policy NOTIFY, then set each WEBHOOK_ENV reference to its HTTPS URL. Feishu needs SIGNING_SECRET_ENV only when signature verification is enabled; otherwise remove that field. DingTalk requires a signing secret. Missing or empty explicit references fail check / startup without fallback; do not reuse administration keys for notifications or registry login.",
  "。分别运行下方验证块，每块只需要源 Hub 与当前目标的权限。": ". Run the verification blocks separately; each needs access only to source Hub and its own target.",
  "需要 Docker buildx 和 grep。每块独立设置完整源镜像:tag 与目标镜像:tag；按 config.yaml 的 PREFIX 替换主机、路径和标签，登录时交互输入各自凭据。源已获准匿名读取时可删去该块的 Hub 登录行；私有源必须保留。终端登录仅供本次检查，不替代 Sync 的 YAML 登录配置。": "Requires Docker buildx and grep. Each block sets its own complete source image:tag and target image:tag. Replace hosts, paths and tags according to PREFIX in config.yaml; enter each registry's credentials interactively. Remove that block's Hub login line only if anonymous source reads are already authorized; keep it for private sources. Terminal login is for this check and does not replace Sync's YAML credential references.",
  "验证 TCR": "Verify TCR",
  "验证 ACR": "Verify ACR",
  "每块打印 PASS 且退出 0，表示查询时两个标签指向完全相同的顶层 manifest / index 字节；还需在日志确认该目标任务成功。202 accepted 只代表入队。相同 digest 不证明所有平台可运行、镜像可信或复制由 Sync 完成；本页示例不是实际云验收证据。": "PASS with exit 0 means the two tags resolved to identical top-level manifest / index bytes at query time. Also confirm that target task succeeded in the logs. 202 accepted means queued only. Equal digests do not prove every platform runs, the image is trusted, or Sync performed the copy; these examples are not actual cloud acceptance evidence.",
  "登录、读取或摘要格式错误会非零退出，FAIL 表示顶层摘要不一致：先查任务结果、标签变动和目标是否改写清单。多架构必须两边都比较完整 index，不能拿平台子 manifest 或 docker image inspect 的多条 RepoDigests 混比；单平台清单与 index 也不能混比。验证期间勿改标签，必要时用已记录 digest 复查；目标不支持多架构或发生格式转换时，本检查不判为一致。真实 ACR/TCR 权限、Webhook 和各平台拉取运行仍需另验。": "Login, read or digest format errors exit nonzero. FAIL means different top-level digests: check task results, tag changes and target manifest rewriting. For multi-arch images, compare the complete index on both sides, never a platform child manifest or multiple RepoDigests from docker image inspect; a single-platform manifest and an index are different levels too. Keep tags stable during verification and recheck recorded digests if needed. Unsupported multi-arch targets or format conversion do not pass this equality check. Real ACR/TCR permissions, webhooks and per-platform pull/run still need separate verification.",
  "下载 Sync 镜像归档": "Download the Sync image archive",
  "先将 REPLACE_WITH_PUBLISHED_VERSION 换成已发布版本；该占位标签不可直接拉取。": "Replace REPLACE_WITH_PUBLISHED_VERSION with a published version first; this placeholder tag cannot be pulled as written.",
  "公开镜像地址": "Public image address",
  "Sync 1.3.2 归档与兼容说明": "Sync 1.3.2 archive and compatibility",
  "先在上传端准备 hello.txt。两端沿用已配置的 Bucket 与前缀；./received 是接收方的本地目的目录，文件保存为 ./received/hello.txt，同名文件拒绝覆盖。普通文件无需 Docker。": "Prepare hello.txt on the sending machine first. Both machines use the configured bucket and prefix; ./received is the receiver’s local destination directory, saving ./received/hello.txt without overwriting existing files. Plain files need no Docker.",
  "Harbor 2.14 配置示意图，非产品截图。小屏可左右滑动查看完整图。": "Harbor 2.14 configuration diagram; not a product screenshot. On small screens, swipe horizontally to see the complete diagram.",
  "Zot 2.1.23 配置示意图，非产品截图。小屏可左右滑动查看完整图。": "Zot 2.1.23 configuration diagram; not a product screenshot. On small screens, swipe horizontally to see the complete diagram.",
  "Sync 接收推送事件，按策略从 Hub 读取镜像并写入目标仓库。它使用独立的 Docker 镜像与配置，不使用 Relay CLI 或 Kodo。": "Sync receives push events, reads images from Hub and writes them to target registries according to policy. It uses an independent Docker image and configuration, without the Relay CLI or Kodo.",
  "Sync 1.3.2 固定 linux/amd64，仅需 HUB_TOKEN，管理与指标默认关闭。": "Sync 1.3.2 targets linux/amd64 and needs only HUB_TOKEN. Administration and metrics are disabled by default.",
  "选择 Sync 镜像来源": "Choose a Sync image source",
  "已发布镜像：": "Published image: ",
  "将 VERSION 占位值换成发布方确认的版本。当前尚未证实新名称有可匿名拉取的标签；公开镜像请按对应版本文档配置。": "Replace the VERSION placeholder with a publisher-confirmed version. Anonymous pull access to a tag under the new name is unconfirmed; follow that release's configuration documentation.",
  "公开镜像地址 · 先替换 VERSION": "Public image address · replace VERSION first",
  "固定版本归档：": "Fixed-version archive: ",
  "下载、校验并加载已验证的 linux/amd64 归档，继续使用下方 .env 和最简配置。": "Download, verify and load the validated linux/amd64 archive, then use the .env and minimal configuration below.",
  "加载与检查 Sync 镜像": "Load and inspect the Sync image",
  "已有 registry-sync:1.3.1 的用户请使用其完整鉴权配置，不能套用下方最简示例。": "For registry-sync:1.3.1, keep its complete authentication configuration. The minimal example below requires the new candidate.",
  "旧 1.3.1 完整配置与兼容说明 ↗": "Version 1.3.1 configuration and compatibility notes ↗",
  "只需把 HUB_TOKEN 换成独立的事件密钥。管理与 metrics 默认关闭，未配置时返回 404；不要复用其他管理密钥，也不要提交真实 .env。": "Set HUB_TOKEN to a dedicated event secret. Administration and metrics are disabled by default and return 404 when omitted. Never reuse an administration key or commit a real .env.",
  "可选：私有 Registry 登录、管理与指标": "Optional: private registry credentials, administration and metrics",
  "配置省略 Registry 登录，仅适用于既有授权环境允许匿名访问的源和目标。私有 Hub、ACR/TCR 需要各自的最小读写权限账号；不要为简化配置而开放仓库匿名写入。": "Registry credentials are omitted for existing authorized environments that permit anonymous access. Private Hub, ACR and TCR registries need their own least-privilege accounts. Do not enable anonymous writes to simplify setup.",
  "为需要登录的 SOURCES 或 TARGETS 条目添加 USERNAME_ENV 与 PASSWORD_ENV，再在 .env 中填写它们引用的环境变量。源 Hub 仅授予读权限，目标仅授予所需命名空间写权限。": "Add USERNAME_ENV and PASSWORD_ENV to each SOURCES or TARGETS entry that requires login, then set those environment variables in .env. Grant source read access and target write access only to the required namespaces.",
  "私有仓库配置示例": "Private registry configuration example",
  "仅在需要管理或指标时，在 HTTP 中加入对应引用，并在 .env 设置独立密钥；显式引用但缺少密钥会拒绝启动。API_CLIENTS 可独立启用有限权限，关闭 admin 不影响已有客户端权限。反向代理仍只公开事件路径。": "Enable administration or metrics only when needed by adding the corresponding HTTP references and distinct secrets in .env. Missing referenced secrets prevent startup. Scoped API_CLIENTS work independently of admin. Keep the reverse proxy limited to event paths.",
  "可选 HTTP 密钥配置": "Optional HTTP secret configuration",
  "默认安装到 ": "Installs into ",
  "。已有 PATH 可直接运行；缺少时安装器为默认 Bash/Zsh 保存配置，打开新终端后生效。当前终端可使用安装器打印的完整路径；其他 Shell 按提示自行配置。": ". If it is already on PATH, run xfer directly. Otherwise the installer saves the default Bash/Zsh configuration for new terminals. Use the printed full path in this terminal; configure other shells as instructed.",
  "填入各自 AK/SK、同一个 Bucket 与前缀；暂不用 Harbor 可直接回车。向导自动准备所需工具。": "Enter your AK/SK, the same bucket and prefix; press Enter to skip Harbor. The wizard prepares the required tools automatically.",
  "两端可以在不同本地目录运行。SSH 使用文件名收发，共用向导中配置的服务器目录。": "Run from different local directories on each device. SSH sends and receives by filename through the server directory configured in the wizard.",
  "文件下载到当前目录并自动核对 SHA256；服务器目录中的 hello.txt 也可直接读取。同名文件拒绝覆盖。": "Downloads go into the current directory and verify SHA256 automatically. The server directory also contains a directly readable hello.txt. Existing filenames are protected from overwrite.",
  "旧版 put/get 参数和旧对象仍可读取。服务器须支持 SFTP 硬链接；不支持时原文件保持不变，安装或上传失败请按错误提示处理，不要删除 objects 元数据目录。": "Existing put/get options and legacy objects remain supported. The server must support SFTP hard links. On failure, existing files stay intact; follow the error message and keep the objects metadata directory.",
  "源 Hub 的读取权限、目标仓库的写入权限，以及已创建的命名空间；本例匹配 public/**，保留 public/。": "Read access to the source Hub, write access to the targets, and existing namespaces. This example matches public/** and retains public/.",
  "Docker Compose 主机可访问源与目标；Hub 可通过受信任 HTTPS 地址投递到 Sync 的事件路径。仅代理该路径，不开放管理接口和 metrics。": "The Docker Compose host can reach the source and targets. Hub can deliver to the Sync event path over trusted HTTPS. Proxy only that path; keep administration and metrics private.",
  "本地已有候选为 registry-sync:1.3.1，固定 linux/amd64。新名称 xfer-sync 的公开固定标签尚未证实；下方保留已有版本的完整鉴权配置，不能当作仅 HUB_TOKEN 的新版本。": "The available local candidate is registry-sync:1.3.1 for linux/amd64. A public fixed tag under xfer-sync is unconfirmed. The complete authentication configuration below belongs to the existing version and cannot be used as a HUB_TOKEN-only release.",
  "检查固定版本的 Sync 镜像": "Check the pinned Sync image",
  "已有 1.3.1 候选以 SHA256 固定；本次公网读取未确认可匿名下载。先检查拉取结果，失败则保留配置并等待授权发布，不替换成臆造标签。": "The existing 1.3.1 candidate is pinned by SHA256; anonymous public download could not be confirmed in this run. Check the pull result first. If it fails, keep the configuration and wait for an authorized release.",
  "Harbor 2.14 配置示意图，非产品截图。": "Harbor 2.14 configuration diagram; not a product screenshot.",
  "依据 Harbor 2.14 官方文档配置；Default 与 CloudEvents 均支持。认证令牌只用于事件路径，不复用管理密钥。": "Based on Harbor 2.14 official documentation. Both Default and CloudEvents are supported. Use the event token only for webhooks; never reuse an administration secret.",
  "Zot 2.1.23 Hub 配置": "Configure a Zot 2.1.23 Hub",
  "在 Sync 的 SOURCES 中将 PROVIDERS 改为 [{TYPE: zot, EVENT_SOURCE: \"https://hub.example.invalid\", EVENT_TYPE_PREFIX: zotregistry}]，保持 ID: hub 和 WEBHOOK_TOKEN_ENV: HUB_TOKEN。将下方片段合并到 Zot 配置文件，保留原有存储、端口与鉴权。": "In Sync SOURCES, set PROVIDERS to [{TYPE: zot, EVENT_SOURCE: \"https://hub.example.invalid\", EVENT_TYPE_PREFIX: zotregistry}], retaining ID: hub and WEBHOOK_TOKEN_ENV: HUB_TOKEN. Merge the following fragment into the Zot configuration, retaining storage, ports and authentication.",
  "Zot 配置文件片段": "Zot configuration fragment",
  "将 REPLACE_WITH_HUB_TOKEN 替换为 .env 中同一个 HUB_TOKEN；Zot 不会在 JSON 内展开环境变量。只配置 credentials.token，避免重复 Authorization。Zot 发送 CloudEvents binary；Sync 接受 image.updated，忽略其他已鉴权事件。重启 Zot 后推送测试标签并检查投递日志。": "Replace REPLACE_WITH_HUB_TOKEN with the same HUB_TOKEN from .env. Zot does not expand environment variables in JSON. Use credentials.token alone to avoid duplicate Authorization. Zot sends binary CloudEvents; Sync accepts image.updated and ignores other authenticated events. Restart Zot, push a test tag and check delivery logs.",
  "Zot 2.1.23 配置示意图，非产品截图。": "Zot 2.1.23 configuration diagram; not a product screenshot.",
  "Harbor 2.14 官方文档 ↗": "Harbor 2.14 official documentation ↗",
  "Zot 2.1.23 官方文档 ↗": "Zot 2.1.23 official documentation ↗",
  "Harbor 2.14 Webhook 配置示意图": "Harbor 2.14 webhook configuration diagram",
  "Zot 2.1.23 HTTP sink 配置示意图": "Zot 2.1.23 HTTP sink configuration diagram",
  "两台设备都能访问七牛 Kodo 或你的 SSH 服务器，就能开始。": "Start when both devices can reach Qiniu Kodo or your SSH server.",
  "Relay 入门三步": "Three steps to start Relay",
  "下载": "Download",
  "两端只需安装 xfer": "Install only xfer on both devices",
  "配置中转": "Configure a relay",
  "七牛 Kodo 或自有 SSH 服务器": "Qiniu Kodo or your SSH server",
  "收发文件": "Send and receive files",
  "上传端发送 · 接收端取回": "Send on one device · receive on the other",
  "下载 xfer": "Download xfer",
  "选择平台下载 Relay 0.2.0，或用下方 HTTPS 命令自动选包并校验安装。无需 Go 或 sudo。": "Download Relay 0.2.0 for your platform, or let the HTTPS command below select and verify the package. No Go or sudo required.",
  "解压后把 xfer 放到 PATH 中，或使用自动安装命令。默认安装到 ": "Extract xfer into your PATH, or use the automatic installer. The default directory is ",
  "自动安装": "Automatic install",
  "候选版本：": "Candidate version: ",
  "两端运行向导，选择相同的中转方式。": "Run the wizard on both devices and choose the same relay type.",
  "配置向导": "Configuration wizard",
  "七牛 Kodo：": "Qiniu Kodo: ",
  "填入各自 AK/SK、同一个 Bucket 与前缀；暂不用 Harbor 可直接回车。向导自动准备官方 qshell，无需另外安装。": "Enter your AK/SK, the same bucket and prefix; press Enter to skip Harbor. The wizard prepares official qshell automatically.",
  "自有 SSH 服务器：": "Your SSH server: ",
  "填入地址、用户名、已存在的目录、私钥和可信 known_hosts；两端使用同一个远端目录。": "Enter the address, user, existing directory, private key and trusted known_hosts. Use the same remote directory on both devices.",
  "凭据只在本机输入和保存，请勿分享配置文件。配置后可选检查连接；检查不会上传或删除文件，也不证明读写权限。": "Enter and store credentials locally; keep configuration private. Optionally check the connection after setup. This does not upload or delete files, or verify read/write permissions.",
  "可选连接检查": "Optional connection check",
  "上传端 → 接收端": "Sender → receiver",
  "按你在第 2 步选择的方式操作。把示例前缀或 key 换成这次传输的唯一名称。": "Use the relay type chosen in step 2. Replace the example prefix or key with a unique name for this transfer.",
  "上传端": "Sender",
  "接收端": "Receiver",
  "接收文件在 received 目录内，保留对象路径；下载后核对内容。": "Files arrive under received with their object paths preserved. Check the contents after downloading.",
  "自有服务器 SSH/SFTP": "Your SSH/SFTP server",
  "SSH 下载自动核对摘要；看到 hello xfer 即完成第一次传输。": "SSH downloads verify the digest automatically. Seeing hello xfer completes your first transfer.",

  "新增流程尚未公开发布。请在已提供的当前候选源码根目录运行下方命令，需要 make、Bash 和 Go 1.24+。默认安装到 ": "The new flow is not published yet. Run this command from the supplied current candidate checkout with make, Bash and Go 1.24+. The default install directory is ",
  "，无需 sudo；下方旧预览包的 curl 命令不包含本节新向导。": "; no sudo is required. The legacy preview curl command below does not include this new wizard.",
  "主导航": "Primary navigation",
  "Relay 指南": "Relay guide",
  "Sync 指南": "Sync guide",
  "安装": "Install",
  "文档": "Docs",
  "跳到主要内容": "Skip to main content",
  "切换浅色主题": "Switch to light theme",
  "切换深色主题": "Switch to dark theme",
  "自己掌控存储，连接不同网络": "Own your storage. Connect different networks.",
  "跨网络传文件，": "Files across networks,",
  "向多仓库分发镜像。": "images across registries.",
  "先选你要完成的任务，按指南走完第一次传输。": "Choose a task and complete your first transfer with the guide.",
  "把文件带回本机": "Bring files back home",
  "推送一次，分发镜像": "Push once, distribute images",
  "开始 Relay 指南 ": "Start Relay guide ",
  "开始 Sync 指南 ": "Start Sync guide ",
  "Relay 是命令行工具 · Sync 是独立 Docker 服务": "Relay is a CLI · Sync is an independent Docker service",
  "从中转机出发，": "Start on the relay host,",
  "在本机拿到文件。": "get the files on your machine.",
  "继续查阅": "Continue reading",
  "需要细节时，回到指南。": "Return to the guide when you need details.",
  "你的网络，你的存储。": "Your network, your storage.",
  "已复制": "Copied",
  "复制失败，请手动选择下方内容": "Copy failed; select the content below manually",
  "保存为 .env": "Save as .env",
  "保存为 config.yaml": "Save as config.yaml",
  "保存为 compose.yaml": "Save as compose.yaml",
  "检查 Relay 安装": "Check Relay installation",
  "源码安装完整命令": "Complete source install command",
  "中转机上传命令": "Relay host upload command",
  "本机下载与校验命令": "Download and verify on this machine",
  "安装当前 Relay，配置各自凭据": "Install Relay and configure credentials",
  "用一个小文件跑通上传": "Run an upload with a small file",
  "按同一对象前缀下载，再验证": "Download by the same object prefix and verify",
  "镜像推到 Hub，": "Push images to Hub,",
  "再分发到 ACR / TCR。": "then distribute to ACR / TCR.",
  "Xfer Relay": "Xfer Relay",
  "Xfer Sync": "Xfer Sync",
  "中转机": "Relay host",
  "本机": "This machine",
  "七牛 Kodo": "Qiniu Kodo",
  "能访问源文件 · 运行上传": "Can access source files · runs upload",
  "同一个 Bucket · 临时存放对象": "Same bucket · temporary objects",
  "运行下载 · 校验文件": "Runs download · verifies files",
  "先准备好": "Prepare first",
  "两端安装当前 Xfer Relay、七牛 ": "Install current Xfer Relay on both machines; ",
  "；先用 ": "; first check with ",
  " 检查。": ".",
  "同一个测试 Bucket 与可访问的网络；中转机凭据可写，本机凭据可读。AK/SK 只在各自设备的向导输入。": "Use one test bucket and reachable network. The relay credentials need write access; this machine needs read access. Enter AK/SK only in each local wizard.",
  "第一次只传小文件，无需 Docker 或 zstd；传 Docker 镜像时才额外需要这两项。": "Start with a small file. Docker and zstd are only needed for Docker image archives.",
  "两台设备 · 终端": "Two machines · terminal",
  "中转机 · 终端": "Relay host · terminal",
  "适合两台设备无法直接互传，但都能访问七牛 Kodo 的情况。": "Use this when two devices cannot connect directly but both can reach Qiniu Kodo.",
  "需要 Git、make、Bash 和 Go 1.24+。在尚未克隆仓库的目录执行完整命令；已有仓库时在仓库根运行 ": "Requires Git, make, Bash and Go 1.24+. Run the complete command in a directory without a checkout; run ",
  "。默认安装到 ": ". The default install directory is ",
  "，无需 sudo。": "; no sudo is required.",
  "在 ": "In ",
  " 中选「七牛 Kodo」，填 AK/SK、同一个 Bucket 和对象前缀；暂不用 Harbor 就直接回车跳过。密钥按当前用户保存在本机权限 0600 的明文配置中，请勿分享；保存成功不代表联网鉴权已通过。": ", choose Qiniu Kodo and enter AK/SK, bucket and prefix. Press Enter to skip Harbor. Credentials are stored locally with mode 0600; do not share them. Saving does not verify network authentication.",
  "以下命令创建独立临时目录和前缀，上传 ": "These commands create an isolated temporary directory and prefix, then upload ",
  " 与校验文件。记下最后输出的前缀，交给本机。": " and a checksum file. Give the final prefix to the receiving machine.",
  "对象位置：": "Object location: ",
  "本机下载时使用这个前缀：": "Use this prefix on the receiving machine: ",
  "完成标志：看到 ": "Done when you see ",
  " 和 ": " and ",
  "。前缀下载本身不自动校验；这里显式检查 SHA256。确认后只在七牛控制台清理本次测试前缀，保留其他对象。": ". Prefix downloads do not verify automatically; this checks SHA256 explicitly. Delete only this test prefix in Qiniu after confirmation.",
  "需要自动分发镜像？继续看 Sync 指南": "Need automatic image distribution? Continue to the Sync guide",
  "拉取固定版本的公开 Sync 镜像": "Pull the pinned public Sync image",
  "分别保存三个文件": "Save the three files separately",
  "检查配置并启动": "Validate configuration and start",
  "让 Hub 的 Webhook 找到 Sync": "Point the Hub webhook at Sync",
  "推送测试标签，核对两端结果": "Push a test tag and compare both sides",
  "Hub 收镜像 ": "Hub receives images ",
  "接收 docker push · 发送 Webhook": "Receives docker push · sends webhook",
  "Linux Docker 服务 · 持久队列": "Linux Docker service · durable queue",
  "目标仓库 · 核对相同 digest": "Target registries · compare the same digest",
  "Sync 接收推送事件，按策略从 Hub 读取镜像并写入目标仓库。它使用独立的 registry-sync 镜像与配置，不使用 Relay CLI 或 Kodo。": "Sync receives push events, reads images from Hub by policy, and writes target registries. It uses its own registry-sync image and configuration; Relay CLI and Kodo are not involved.",
  "一台运行 Linux 容器的 Docker 主机，装好 Docker Compose；可访问公开镜像、Hub 与目标 Registry。本例固定镜像为 ": "A Docker host running Linux containers with Docker Compose and access to the public image, Hub and target registries. This example pins ",
  "，不是多架构镜像。macOS 需 Docker 的 Linux 虚拟机；ARM 主机需自行准备 amd64 仿真，本页未验证仿真运行。": "; it is not multi-arch. macOS needs Docker's Linux VM; ARM hosts must provide amd64 emulation, which is not verified here.",
  "Hub 读权限、ACR/TCR 写权限，以及事先建好的项目 / 命名空间。本例使用 Harbor Hub，匹配 ": "Hub read access, ACR/TCR write access, and pre-created projects/namespaces are required. This example uses Harbor Hub and matches ",
  "，目标仍保留 ": "; targets retain ",
  "。": ".",
  "Hub 能访问的 HTTPS 反向代理和域名，转发至 Sync 主机；各端证书需受信任。配置中的 Hub/ACR/TCR 域名与凭据都是占位符，必须替换；公开 Sync 镜像地址保持原值。": "Use a trusted HTTPS reverse proxy and domain reachable by Hub, forwarding to the Sync host. Replace all Hub/ACR/TCR domains and credentials; keep the public Sync image address unchanged.",
  "无需克隆源码。下方直接拉取公开的 ": "No source checkout is needed. Pull the public ",
  "，并用 SHA256 digest 固定内容；检查结果应为 ": " below and pin it by SHA256 digest; the expected platform is ",
  "后续命令都在此主机的 ": "Run the remaining commands in ",
  " 目录运行。Sync 是独立容器，不使用 Relay 安装器。": ". Sync is an independent container and does not use the Relay installer.",
  "已有完整单仓源码时，才从源码构建": "Build from source only with the complete monorepo",
  "仅当你的源码已包含 ": "Only when your checkout contains ",
  " 和根目录 ": " and the root ",
  " 目标，才可在仓库根运行 ": " target may you run ",
  "，再将 .env 的镜像值改为该本地标签。公开 GitHub main 目前仍是旧结构，克隆它不能执行此构建；首次使用请走上面的公开镜像路径。": ", then set the .env image to that local tag. Public GitHub main still has the old structure and cannot run this build; use the public image path for first use.",
  "把 .env 的 CHANGE_ME 值替换为自己环境中的值；三个 token 各自独立。不要把真实 .env 提交到仓库。": "Replace each CHANGE_ME value in .env with your environment values; keep the three tokens independent. Never commit a real .env.",
  "把 config.yaml 的 ": "In config.yaml, replace ",
  " 替换成各 Registry 的主机名，不含协议或命名空间。按实际 ACR/TCR 命名空间修改策略的 PREFIX；本例两边均为 public。": " with each registry hostname, without protocol or namespace. Adjust PREFIX for your ACR/TCR namespaces; this example uses public on both sides.",
  "Compose 只监听本机回环地址，用命名卷保存 SQLite 队列，单实例运行。不要让两个实例共用活动队列，也不要用删卷来处理启动失败。": "Compose listens only on loopback and stores the SQLite queue in a named volume. Run one instance; do not share an active queue or delete the volume to fix startup failures.",
  "等待约 15–30 秒并重试检查，直到容器 healthy、两项健康检查成功。它们只证明服务就绪；还没有验证 Hub 投递或 ACR/TCR 复制。": "Wait 15–30 seconds and retry until the container is healthy and both checks pass. This proves readiness only; it does not verify Hub delivery or ACR/TCR replication.",
  "反向代理主机 + Harbor 管理界面": "Reverse proxy host + Harbor UI",
  "在你的 HTTPS 代理上将事件路径转发到 Docker 主机的 ": "Forward the event path through your HTTPS proxy to the Docker host at ",
  "（代理同机时）。代理异机时需单独配置受保护的可达上游。保留 TLS，不记录 Authorization，不把 loopback URL 填给远端 Hub。": " when the proxy is local. For a remote proxy, configure a protected reachable upstream. Keep TLS, do not log Authorization, and never give a remote Hub a loopback URL.",
  "在 Harbor 的 ": "In Harbor ",
  " 添加策略：HTTP，Default 或 CloudEvents，勾选 ": " add an HTTP Default or CloudEvents policy, select ",
  "，保持证书校验开启。Endpoint 填下方地址并替换域名；Auth Header 填 ": "; keep certificate verification enabled. Set Endpoint to the address below with your domain; set Auth Header to ",
  " 加 .env 中实际的 ": " plus the actual ",
  "。末段 ": ". The final ",
  " 对应配置的 SOURCES.ID。": " matches SOURCES.ID.",
  "本页默认示例使用 Harbor。如果 Hub 是 Zot，需要改用 Zot provider、匹配 EVENT_SOURCE 和事件路由；已拥有完整单仓源码时可查阅 ": "This example uses Harbor. For Zot, use the Zot provider and matching event source and route; with the complete monorepo, see ",
  "。公开 GitHub main 尚未提供这份文档，不能把 Harbor 示例直接作为 Zot 配置。": ". Public GitHub main does not include this document, so do not use the Harbor example as Zot configuration.",
  "能访问 Registry 的终端 + Docker 主机": "Terminal with registry access + Docker host",
  "把下面三个主机名换成与你 config.yaml 一致的值。使用你已有且获准分发的本地镜像，先替换 ": "Replace the three hostnames with those in config.yaml. Use an authorized local image and first replace ",
  "；登录时交互输入凭据。": "; enter credentials interactively.",
  "在 Docker 主机查看 ": "On the Docker host, inspect ",
  " 与 ": " and ",
  "。然后在可访问三仓库的终端检查同一标签的 manifest digest：": ". Then inspect the same tag manifest digest from a terminal that can access all three registries:",
  "完成标志：两个目标任务成功，且三处顶层 Digest 相同。": "Done when both target tasks succeed and all three top-level digests match.",
  " 只代表入队。本页示例未连接真实 ACR/TCR；网络、账号权限、Webhook 可达性和镜像类型需在你的授权测试环境逐项验证。": " only means accepted into the queue. This example is not connected to real ACR/TCR; verify network, permissions, webhook reachability and image type in an authorized test environment.",
  "查看安装脚本 ↗": "View install script ↗",
  "下载 Intel Mac 旧预览包 ↗": "Download Intel Mac legacy preview ↗",
  "SHA256 校验文件 ↗": "SHA256 checksum ↗",
  "旧预览包安装命令": "Legacy preview install command",
  "Bucket / xfer-demo / TEMP_DIRECTORY / hello.txt": "Bucket / xfer-demo / temporary directory / hello.txt",
  "xfer upload ./release YOUR_UNIQUE_PREFIX": "xfer upload ./release YOUR_UNIQUE_PREFIX",
  "xfer download prefix YOUR_UNIQUE_PREFIX/ ./received": "xfer download prefix YOUR_UNIQUE_PREFIX/ ./received",
  "Relay 传输流程": "Relay transfer flow",
  "Sync 镜像分发流程": "Sync image distribution flow",
  "应看到 ": "You should see ",
  " 或版本号，并且 ": " or a version, and ",
  " 成功。PATH 只对当前终端生效；以后需要时把 export 行加入自己的 shell 配置。": " succeeds. PATH changes apply to this terminal; add the export line to your shell profile if needed.",
  "只想试旧预编译包？目前仅支持 Intel Mac": "Trying the old prebuilt package? Intel Mac only",
  "2026-12-07 官网 GET 核对：仅 ": "Website GET check on 2026-12-07: only ",
  " 的 ": " ",
  " 与 latest 包可下载，均有 SHA256；Apple Silicon、Linux amd64/arm64 尚未提供。旧包不含当前配置向导，不能照后续新向导步骤操作；首次使用建议源码安装。": " and latest are downloadable with SHA256; Apple Silicon and Linux amd64/arm64 are not published. The old package lacks the current init wizard; use source install for first use.",
  "自定义上传前缀是完整对象前缀，不会自动再拼接 init 中的前缀。": "The custom upload prefix is complete and is not joined to the init prefix.",
  "本机已完成第 1 步后，将示例中的 ": "After this machine completes step 1, replace ",
  " 换成中转机输出的真实值。下载保留对象路径，所以命令会定位到校验文件所在目录。": " with the actual value printed by the relay host. Downloads preserve the object path and locate the checksum file.",
  "换成真实目录时，用 ": "For a real directory, use ",
  "，本机再用 ": ", then on this machine use ",
  "；文件内容仍需自行核对。镜像包的 ": "; verify file contents yourself. Image archives keep the ",
  " 格式保持独立。": " formats separate.",
  "两端安装当前 Xfer Relay；选择七牛后，": "Install current Xfer Relay on both machines. After you choose Qiniu, ",
  " 会自动准备官方固定版本 qshell，无需自行下载、sudo 或修改系统 PATH。": " automatically prepares the pinned official qshell release. No separate download, sudo or system PATH change is needed.",
  "复制": "Copy ",
  "。自定义上传前缀是完整对象前缀，不会自动再拼接 init 中的前缀。": ". The custom upload prefix is the complete object prefix; the init prefix is not added to it.",
  "本机 · 终端": "Receiving machine · terminal",
  "Docker 主机 · 任意工作目录": "Docker host · any working directory",
  "拉取与检查 Sync 镜像": "Pull and inspect the Sync image",
  "Docker 主机 · xfer-sync": "Docker host · xfer-sync",
  "启动与健康检查": "Start and check health",
  "推送测试镜像": "Push the test image",
  "检查 Sync 日志": "Check Sync logs",
  "检查源与两个目标 digest": "Compare source and both target digests",
  "Relay 快速开始 ": "Relay quick start ",
  "安装、配置与常见报错 ↗": "Installation, configuration and common errors ↗",
  "Kodo 验收 ": "Kodo verification ",
  "两台设备的真实环境检查 ↗": "Real environment checks on two machines ↗",
  "Sync 部署 ": "Sync deployment ",
  "本页公开镜像部署与运行边界 ↑": "Public image deployment and runtime limits on this page ↑",
  "Sync 配置 ": "Sync configuration ",
  "本页 Harbor 与双目标示例 ↑": "Harbor and two-target example on this page ↑",
  "Xfer 首页": "Xfer home"
}
const localeAttrs = {
  zh: { title: 'Xfer — 跨网络传文件，向多仓库分发镜像', description: 'Xfer：用 Relay 经七牛 Kodo 把文件带回本机，或用 Sync 将 Hub 镜像分发到 ACR / TCR。选择任务，按中文指南完成第一次传输。', lang: 'zh-CN', toggle: 'EN', label: 'Switch to English' },
  en: { title: 'Xfer — Transfer across networks, distribute images', description: 'Xfer: use Relay with Qiniu Kodo to bring files home, or Sync to distribute Hub images to ACR / TCR. Choose a task and follow the first-use guide.', lang: 'en', toggle: '中', label: '切换到简体中文' },
}
const textWalker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT)
const originalNodes = []
for (let node = textWalker.nextNode(); node; node = textWalker.nextNode()) if (!node.parentElement.closest('code,pre,script,style')) originalNodes.push([node, node.textContent])
const originalLabels = [...document.querySelectorAll('[aria-label]:not(.locale-toggle):not(.theme-toggle)')].map((node) => [node, node.getAttribute('aria-label')])
const originalAlts = [...document.querySelectorAll('img[alt]')].map((node) => [node, node.alt])
const translateText = (value) => {
  const trimmed = value.trim()
  return localeText[value] ?? (localeText[trimmed] ? value.replace(trimmed, localeText[trimmed]) : value)
}
function setLocale(locale) {
  const english = locale === 'en'
  for (const [node, original] of originalNodes) node.textContent = english ? translateText(original) : original
  const attrs = localeAttrs[locale]
  document.documentElement.lang = attrs.lang
  document.title = attrs.title
  document.querySelector('meta[name="description"]').content = attrs.description
  const toggle = document.querySelector('.locale-toggle')
  toggle.textContent = attrs.toggle
  toggle.setAttribute('aria-label', attrs.label)
  toggle.lang = english ? 'zh-CN' : 'en'
  document.querySelectorAll('.copy button').forEach((button) => {
    const label = button.querySelector('.sr-only')?.textContent || ''
    button.firstChild.textContent = english ? 'Copy ' : '复制'
    button.setAttribute('aria-label', english ? `Copy ${label}` : `复制${label}`)
  })
  for (const [node, original] of originalLabels) {
    const translated = english ? translateText(original) : original
    node.setAttribute('aria-label', translated)
  }
  for (const [node, original] of originalAlts) node.alt = english ? translateText(original) : original
  updateThemeLabel()
  document.querySelectorAll('.copy-status').forEach((status) => { status.textContent = '' })
  try { localStorage.setItem('xfer-locale', locale) } catch { /* Language switching remains available when storage is blocked. */ }
}
document.querySelector('.locale-toggle').addEventListener('click', () => setLocale(document.documentElement.lang === 'en' ? 'zh' : 'en'))
let savedLocale
try { savedLocale = localStorage.getItem('xfer-locale') } catch { /* Default to Chinese when storage is blocked. */ }
setLocale(savedLocale === 'en' ? 'en' : 'zh')
