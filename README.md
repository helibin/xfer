# Xfer

`xfer` 通过七牛 Kodo 中转文件、目录和 Docker 镜像，也可将镜像推送到 Harbor。

## 第一步：安装

Relay `0.2.0` 提供 macOS Intel / Apple Silicon、Linux amd64 / arm64 四个平台的归档。打开[官网入门页](https://xfer.vlb.cn/#install)选择平台下载，或在两台设备各自运行自动选包安装：

```bash
curl -fsSL https://xfer.vlb.cn/install.sh | sh
xfer version
```

安装器固定本次可下载版本、自动选平台并校验 SHA256，默认安装到 `~/.local/bin`，无需 Go 或 sudo。已有 PATH 时直接运行；缺少时仅为默认 Bash/Zsh 保存配置，打开新的交互 Shell 后生效，当前终端使用安装器打印的完整路径。未知 Shell、自定义目录、ZDOTDIR 和符号链接配置文件由用户自行配置，安装器不擅自修改。子 Shell 不能改变父终端 PATH。

开发者源码安装、公开旧包和发布验证边界见[开发指南](docs/development.md)。

## 第二步：配置七牛或自有中转机

选择七牛时，先准备有读写权限的 Bucket 与 AK/SK；向导会自动准备所需工具。选择 SSH 时，准备下述专用服务器目录。普通文件传输不需要 Docker 或 zstd。

```bash
xfer init
```

1. 用 **↑ / ↓** 选中「七牛 Kodo」或「自有服务器 SSH/SFTP」，按 **回车**。不用输入编号。
2. 按提示粘贴 **AK** 和 **SK**，分别按回车。输入不显示是正常的。
3. 填 **Bucket**（七牛控制台显示的空间名称，不是下载网址）。**对象前缀**相当于空间里的一个目录；第一次可以直接回车使用 `xfer`。
4. 暂时不用 Harbor，在「Harbor 地址」处直接回车。看到「已保存七牛配置」即完成；需要取消时按 **Ctrl+C**。中途取消、下载超时或校验失败都不会替换旧配置。

选择 SSH/SFTP 时填写服务器 `host:port`、用户、已存在的远端绝对目录、可选私钥路径和 `known_hosts`。Xfer 只使用 SSH agent/密钥认证和 SFTP 子系统，先验证主机身份与目录，再追加 profile；不执行远程命令、不覆盖已有 profile、不保存密码。对象写入配置目录下的受限子目录并以摘要校验后原子发布。

先由服务器管理员准备专用目录（例如 `/srv/xfer-relay`）、SFTP 子系统和授权公钥，并通过可信渠道核对 SSH 主机指纹，写入两端各自的 `known_hosts`。不能把未核对的 `ssh-keyscan` 输出直接视为可信。向导填写实际 `host:port`，不读取 `~/.ssh/config` 的别名或跳板配置；加密私钥先由用户通过 `ssh-add` 加入现有 agent。

中转机和下载机各运行一次 `xfer init`，选择 SSH/SFTP、填同一服务器和目录。新增 profile 成为默认中转，原有七牛配置与其他 profile 保留。两端在各自不同的本地目录操作：

```sh
# 中转机：在本机创建并上传文件，记下打印的 SHA256
printf 'hello xfer\n' > hello.txt
xfer upload hello.txt --json

# 下载机：完成自己的 xfer init 后执行
xfer download hello.txt --json
shasum -a 256 hello.txt
cat hello.txt
```

成功标志是两端 `digest` 与本地 SHA256 一致、内容为 `hello xfer`。接收默认写入当前目录；上传和下载都拒绝已有同名文件。服务器配置目录中的 `hello.txt` 是原始文件，可直接 `cat`，不是自定义对象封装；它与 `objects/` 中受限 payload 为同一文件的硬链接，权限 0600。保留元数据供摘要校验和旧客户端读取，不要独立修改或删除；修改原始文件将导致下载校验失败。

旧 `xfer put <path> --key <key>` 与 `xfer get <key> -o <path>` 参数及旧对象继续可读；带路径的旧 key 保留旧存储布局。新文件名不能是隐藏名称或保留名称 objects。服务器须支持 SFTP hardlink 扩展且目录位于同一文件系统；数据先写入私有暂存目录、校验后发布对象，再以不覆盖硬链接原子发布服务器文件。硬链接不支持、目标冲突或断连时不修改既有文件；可能保留完整旧布局对象，管理员确认后可读取恢复，或用旧 put 命令在恢复硬链接能力后重试。不要自动回滚删除服务器数据。

恢复发布会重新检查保留 payload 的路径、普通文件类型、实际大小和 SHA256；异常时返回失败，保留对象且不发布服务器文件。管理员从可信副本修复后可重试 `put --key`；`upload` 仍拒绝已存在的同名对象。Relay 0.2.0 包含恢复发布完整性检查。

SFTP 不提供远端覆盖、删除或 task resume；握手/传输最多容忍 30 秒无进展，SIGINT 退出 130。发布前的暂存目录不作为对象可见；断连残留的 0700 `.part-*` 仅由管理员在确认无活动上传后清理。

配置按当前用户保存，换目录也能用，不需要项目 `.env`。AK/SK 存在权限为 `0600` 的本地明文 `workflow.json` 中，请勿分享。默认位置是 macOS 的 `~/Library/Application Support/xfer/` 或 Linux 的 `~/.config/xfer/`（支持 `XDG_CONFIG_HOME`），也可用绝对路径 `XFER_HOME` 隔离。旧版使用 `.env` 的用户升级后需重新初始化一次；旧文件不会被自动导入或删除。`put/get` 使用独立的 `config.yaml`。

配置后可选运行 `xfer test`：SSH 会验证主机身份、密钥和目录；七牛会执行带签名的前缀列表（最多一项）。它只读，不上传、删除或下载对象，不证明传输读写权限。没有配置时提示 `xfer init`，网络或鉴权失败退出 1，配置错误退出 2，Ctrl+C 退出 130；检查在 15 秒内结束。可用 `--json` 保持 schemaVersion 1 输出，或用 `--profile` / `--storage` 选择 YAML 中的中转。默认先用 YAML 当前 profile；没有远端 YAML 配置时沿用七牛向导的 workflow.json。

## 第三步：传一个小文件

以下命令会在你配置的 Bucket 中创建一个带时间戳的测试前缀，不会删除远端对象。可以先在同一台机器上跑一遍：

```bash
demo_dir=$(mktemp -d) && cd "$demo_dir" &&
  prefix="xfer-demo/$(basename "$demo_dir")" &&
  printf '测试前缀：%s\n' "$prefix" &&
  printf 'hello xfer\n' > hello.txt &&
  xfer upload ./hello.txt "$prefix" &&
  xfer download prefix "$prefix/" ./received &&
  find ./received -name hello.txt -type f -exec cat {} \;
```

最后看到 `hello xfer` 就表示传输成功。换到另一台机器时，先用 `xfer init` 配好同一个 Bucket，再用实际的对象前缀执行下载。测试文件不再需要时，可在七牛控制台只清理本次测试的对象。

## 升级、回退与卸载

| 想做什么 | 从源码安装 | 官网安装器 |
| --- | --- | --- |
| 升级 | 更新仓库后再运行 `make install` | 重跑原安装命令，安装脚本固定且已提供的版本 |
| 回退 | 从所需版本的源码运行 `make install` | 用 `XFER_VERSION` 指定仍可下载的版本 |
| 卸载 | 在仓库根目录运行 `make uninstall` | 使用 `--uninstall` 参数 |

**回退示例**：指定官网上仍有安装包的版本，不需要先卸载。

```bash
curl -fsSL https://xfer.vlb.cn/install.sh | XFER_VERSION=0.1.0-preview.1 sh
```

**卸载**：可在仓库根目录运行 `make uninstall`，或使用官网脚本：

```bash
curl -fsSL https://xfer.vlb.cn/install.sh | sh -s -- --uninstall
```

自定义过 `XFER_INSTALL_DIR` 时，升级和卸载都要传入原来的目录。卸载只移除二进制，保留配置、密钥和数据。新版安装器在校验或构建失败时保留旧版，不会覆盖同名的其他程序、链接或目录。

## 常见报错

| 看到什么 | 怎么做 |
| --- | --- |
| `xfer: command not found` | 按安装器提示打开新交互 Shell，或用打印的完整路径；未知 Shell 请手动配置 PATH。 |
| `release not found` 或 `404` | 该版本或平台的安装包未发布。先检查 `uname -sm`，不要重复执行同一命令；可以改走源码安装。 |
| `xfer init` 还要求选择 `.env` 目录 | 运行的是旧版。先安装仓库里的新版本，再运行 `xfer init`。 |
| qshell 官方下载超时或校验失败 | 检查网络后重跑 `xfer init`；归档会保留在用户数据目录，校验通过前不会替换可用文件。普通 `xfer put/get` 不依赖 qshell。 |
| SSH 主机身份或目录验证失败 | 核对 `known_hosts` 指纹、密钥授权和远端专用目录；Xfer 不会绕过主机校验或回退到远程 shell。 |

## 上传

```bash
xfer upload /root/a.zip
xfer upload /root/release
xfer upload nginx:alpine
xfer upload @/root/images.txt
```

文件和目录可额外指定七牛前缀；不指定时默认使用 `$QINIU_PREFIX/files/`；接收端运行 `xfer download ./received`，将这个配置范围内的普通文件保存到本地 `./received`（例如 `./received/hello.txt`），拒绝覆盖已有文件，不需要 Docker。旧日期目录对象仍可用 `download prefix` 读取；镜像与列表语法保持不变。上传镜像时，先使用本地镜像，缺失才拉取；只有上传全部成功后，才清理本次自动拉取的镜像及临时包。已有镜像、失败的产物和用户传入的源文件不会删除。设置 `DELETE_LOCAL_AFTER_UPLOAD=0` 可以保留本次产物。

## 下载

```bash
xfer download nginx:alpine
xfer download @/root/images.txt ./data/download
xfer download prefix ovlb/mirror/images/docker/nginx/
```

已有七牛对象路径及 `.tar.zst`、`.ref`、`.sha256` 格式不变，无需迁移。

## 推送到 Harbor

镜像相关命令需要 Docker 和 zstd。推送前，在 `xfer init` 中填好 Harbor 地址和项目，并用 `docker login <你的 Harbor 地址>` 登录。

```bash
xfer harbor nginx:alpine
xfer harbor @/root/images.txt
xfer harbor ./data/download/xxx.tar.zst
```

镜像名按本地 Docker、七牛镜像包、公网拉取的顺序查找。目标形如 `$HARBOR_REGISTRY/$HARBOR_PROJECT/docker/nginx:alpine`。兼容子命令支持 `xfer upload --help`、`xfer download --help` 和 `xfer harbor --help`；根命令帮助使用 `xfer help`。

## 开发与验收

```bash
make build
./dist/xfer version
make check
```

`make check` 检查 Go 格式、Bash 语法、`go vet` 和测试，不访问真实七牛或 Harbor。应用代码与测试放在 `apps/relay/`，根目录统一管理构建和 Go 依赖；Relay 使用根 Go module，Sync 保留独立模块。目录约定、更多命令和真实环境验收步骤见[开发指南](docs/development.md)。

可运行 `python3 apps/relay/scripts/test-first-use.py` 复验本地 SSH/SFTP、安装与初始化链路；真实云权限和传输需使用独立授权环境另外验证。

## Xfer Relay：中转机与本机

Relay 用一台能访问源文件的中转机把制品放进七牛 Kodo，再由目标本机取回。两端使用同一个隔离 bucket 和前缀；AK/SK 只写入各自的 `xfer init` 配置，不放进命令、仓库或 Compose 文件。

新用户可使用上方官网安装器。开发者也可从源码安装：

```bash
git clone https://github.com/helibin/xfer.git
cd xfer
make install
xfer version
```

中转机：

```bash
xfer init                 # 选择七牛 Kodo，填入中转机凭证和 relay 前缀
xfer upload ./release relay/2026-12-07/release
```

目标本机：

```bash
xfer init                 # 选择同一 bucket，使用只读凭证和同一前缀
xfer download prefix relay/2026-12-07/release ./release
```

先在隔离前缀用小文件验证 `sha256` 和目录内容，再清理这次测试创建的对象。`doctor` 只检查本地配置，不代表真实 Kodo 权限或网络已验证。

## Xfer Sync：Hub 收镜像后分发

Sync 已迁入本仓 [apps/sync](apps/sync/README.md)，Go 模块直接放在该目录。Relay CLI 位于 apps/relay，官网位于 apps/web；总品牌为 Xfer，三个产物保留独立构建和版本身份。

```sh
make check build                         # Relay CLI 与安装生命周期
make web-build                           # 官网 -> apps/web/dist
make sync-setup sync-check sync-test-race sync-build
make sync-image LOCAL_IMAGE=xfer-sync:1.3.2
REGISTRY_SYNC_TEST_IMAGE=xfer-sync:1.3.2 make sync-test-container sync-test-notification
```

Sync 沿用 registry-sync 模块名、二进制，使用独立的 1.3.2 VERSION/CHANGELOG、serve/healthcheck、通知模板与持久队列契约。Docker 构建上下文是 apps/sync，运行配置和脱敏示例见 [Sync 部署指南](apps/sync/docs/deployment.md)。根 make check 只检查 Relay；Sync 使用独立 make sync-check。现有官网包由 make web-release VERSION=... 打包 xfer；Sync 镜像人工发布入口是 make sync-release-image，CI 只跑验证，不自动发布和部署。

[来源与授权说明](apps/sync/SOURCE.md)保留原始提交与作者归属。Sync 1.3.2 的固定 linux/amd64 归档、SHA256 与完整启动步骤见[官网 Sync 指南](https://xfer.vlb.cn/#sync)。云 Registry、真实 Kodo、群机器人与各部署环境应分别验证。
