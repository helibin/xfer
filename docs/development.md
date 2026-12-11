# Xfer 开发与发布

Relay 位于 `apps/relay`，使用根 Go module；Sync 位于 `apps/sync`，保留独立 Go module、VERSION 与 CHANGELOG；官网位于 `apps/web`。Relay 正式版本由根 VERSION 记录，四个平台共用同一源码 revision。

```sh
make check build
make sync-setup sync-check sync-test-race sync-build
npm --prefix apps/web ci --ignore-scripts
make web-build
make sync-image LOCAL_IMAGE=xfer-sync:1.3.2
REGISTRY_SYNC_TEST_IMAGE=xfer-sync:1.3.2 make sync-test-container sync-test-notification
```

根 `make check` 包含格式、Shell 语法、Go vet、Relay 测试与隔离安装生命周期，不包含 Sync，也不证明真实云端连通。Sync 容器回归仅创建并清理自己的隔离容器、网络和卷；它验证本地 Registry 同步与 HTTPS 通知捕获，不发送真实群消息。

## 正式制品

从干净且已提交的 revision 打包，不覆盖已发布固定版本。Relay 版本由 VERSION 设置，归档内 `release.json` 与二进制 `version --json` 记录完整 commit、version、buildTime、OS 与架构。

```sh
PLATFORMS="darwin/amd64 darwin/arm64 linux/amd64 linux/arm64" make web-release
python3 .github/scripts/verify-relay.py "dist/releases/$(cat VERSION)" "$(cat VERSION)" "$(git rev-parse HEAD)"
XFER_RELEASE_BASE_URL=https://xfer.vlb.cn/releases XFER_VERSION="$(cat VERSION)" make web-build
```

固定归档与同名 SHA256 位于 `dist/releases/<version>/`；`latest/` 为安装兼容别名。安装脚本固定正式版本，单行入口是 `curl -fsSL https://xfer.vlb.cn/install.sh | sh`。安装失败保留原程序；缺 PATH 时只处理默认 Bash/Zsh 的普通启动文件，当前终端使用安装器打印的完整路径。未知 Shell、ZDOTDIR、自定义安装目录与符号链接配置由用户配置。

Sync 使用 Docker build context `apps/sync`。镜像 OCI labels 的 version 来自 `apps/sync/VERSION`，revision 来自当前完整 Git SHA。从该镜像执行 `docker save | gzip` 生成固定版本归档及 SHA256，官网提供可校验、可隔离运行的下载。Registry 发布是独立步骤：须先核对目标命名空间权限及标签不存在，发布后独立读取 digest，并检查匿名读取；不得为了发布改变访问策略。`make sync-release-image` 保留源项目的人工入口与稳定标签/alias 语义，默认目标仍是原 `public/registry-sync`，不会在 CI 中执行；发布 `public/xfer-sync` 时须明确选择目标路径，不能误用该入口或覆盖已有标签。

## 官网部署与回滚

官网使用既有 Cloudflare Workers Static Assets，配置为 `apps/web/wrangler.jsonc`，目标 Worker 为 `xfer-web`，自定义域名为 `xfer.vlb.cn`。`make web-deploy` 使用已有授权账户的 Wrangler OAuth 执行构建与部署。部署前须保存活动 deployment ID、version ID，以及官网旧安装器和全部可下载旧固定版本的字节与 SHA256。

Workers 静态部署只服务本次目录中的文件。每次从空构建目录开始，恢复已发布的旧固定版本归档，再加入当前正式版本、四平台包及校验、Sync 归档；不要部署测试日志、截图、配置或源码。先 dry-run，再部署并从公网复核中英文、桌面/390px、复制、HTTPS 安装、版本与 SHA256。失败时用已记录旧 version ID 执行 `wrangler rollback <version-id> --name xfer-web --yes`，确认旧入口恢复后继续修复。

## 本地开发与功能边界

`make web-dev` 或 `make web-preview` 提供本地页面；需要本地安装器时显式设置 `XFER_RELEASE_BASE_URL=http://127.0.0.1:<port>/releases`。正式文档与安装器使用 HTTPS 公网地址。

SSH 使用密钥或已有 agent、已验证 known_hosts 和专用远端目录，不执行远端 Shell。上传文件以 SFTP hardlink 原子发布；服务器不支持扩展时保留对象并返回失败。恢复 `put --key` 在发布前重新核对路径、普通文件类型、大小与 SHA256，不自动删除或回退服务器数据。

`xfer test` 为 15 秒只读探测：配置错误退出 2，网络、权限或超时退出 1，SIGINT 退出 130；JSON schemaVersion 1 保持不变。七牛限量列表不等于传输读写权限，SSH 目录检查不等于文件传输成功。Kodo 文件接收写入本地目录并拒绝覆盖，旧镜像/对象格式仍兼容。

发布验收应区分交叉编译、原生执行、仿真、隔离 Registry 与真实 Provider；Go 测试和本地 Compose 成功不能替代真实云验收。
