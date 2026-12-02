# Xfer 开发指南

## 仓库结构

```text
apps/xfer/
  main.go              CLI 入口
  internal/            CLI、传输、Provider、任务状态、嵌入的 Shell 工作流及测试
docs/                  使用、开发与验收文档
openspec/              变更提案与任务记录
Makefile               仓库级开发入口
install.sh             从源码安装 xfer
go.mod / go.sum        Go 模块及依赖锁定
dist/                  本地构建产物，不纳入 Git
```

应用各自放在 `apps/<name>/`；应用私有代码放在各自的 `internal/`，测试跟随实现。目前只有一个应用，使用根 Go 模块，不拆分模块或建立空的共享包。这里的 monorepo 指仓库级目录布局，不代表多 Go module；当前只有 `apps/xfer`。新应用需要时再添加 Make 目标。历史技术设计和 OpenSpec 按形成时的目录记录，当前构建路径以本页和 Makefile 为准。

## 开发命令

| 命令 | 用途 |
| --- | --- |
| `make help` | 查看常用目标 |
| `make build` | 构建 `dist/xfer` |
| `make check` | Go 格式、Bash 语法、`go vet`、Go 测试 |
| `make test` | 不使用测试结果缓存，重跑测试 |
| `make fmt` | 格式化 Go 源文件 |
| `make install` | 从源码安装到 `~/.local/bin`；可通过环境变量 `XFER_INSTALL_DIR` 指定路径 |
| `make uninstall` | 仅删除对应安装目录中的 Xfer 二进制，保留配置和数据 |
| `make installer-check` | 在隔离目录测试安装、升级、回退、卸载和异常保护 |
| `make clean` | 只删除 `dist/xfer`，保留配置和数据 |

官网部署使用 Workers Static Assets：`make web-deploy` 会构建官网并运行 `wrangler deploy`。正式发布前设置 `XFER_RELEASE_BASE_URL=https://xfer.vlb.cn/releases`；部署需要本机 Wrangler OAuth 登录并具备 Workers 写权限。

安装包需先在仓库根执行 `make web-release VERSION=0.1.0-preview.1`。默认只打包当前平台；产物及 SHA-256 放在 `dist/releases/<version>/` 与 `dist/releases/latest/`。`make web-build` 会把这些文件复制进 `apps/web/dist/releases/`。在 `make web-preview` 下可用本地安装命令验收。正式发布或后续更新官网前，须备齐并保留此前已发布的制品目录：Workers 静态部署以本次构建产物为准，不会保留缺失的包。

不使用 Make 时：从仓库根运行 `go build -o ./dist/xfer ./apps/xfer`（先创建 `dist/`）、`go test ./...` 或 `bash install.sh`。

官网安装脚本由 `make web-build` 生成到 `apps/web/dist/install.sh`。本地默认使用 `http://localhost:4173/releases`；正式构建显式设置：

```bash
XFER_RELEASE_BASE_URL=https://xfer.vlb.cn/releases make web-build
```

发布目录需要提供以下制品：`<version>/xfer-<os>-<arch>.tar.gz` 和同名 `.sha256`。归档内必须包含可执行文件 `xfer`。

## 怎么验收

1. 本地执行 `make check` 和 `make build`，确认都退出 `0`。用构建产物运行 `version`、`help`、`upload --help`、`download --help` 和 `harbor --help`。兼容工作流测试使用临时 `workflow.json` 与替身命令；Go Provider 使用独立的 `XFER_HOME/config.yaml`，不需要真实凭证。
2. 在隔离的 `XFER_HOME` 下运行 `xfer init`，用方向键选择七牛，录入授权测试凭证、Bucket 和隔离前缀。机器 A 用 `xfer upload <文件>` 和 `xfer upload <目录>` 上传样本，机器 B 用 `xfer download prefix <测试对象前缀> <输出目录>` 下载；对照实际 key、文件 SHA-256 和目录内容。
3. 在授权测试环境用 `xfer upload <测试镜像>`、`xfer download <测试镜像>` 和 `xfer harbor <测试镜像>` 走完整镜像链路。验收通过要求可读取旧格式镜像包及校验文件，归档可导入，且目标 Harbor 项目可看到预期镜像标签。不要使用生产凭证或共享前缀。

[七牛 SDK 适配器验收指南](xfer-kodo-test.md)适用于独立的 `put/get` 路径，不替代上面的三个工作流验收。当前 Windows 原生验收暂缓，真实七牛和 Harbor 验收尚未完成。
