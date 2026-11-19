# xfer-mvp-foundation

## 状态

设计评审后拆出的第一阶段变更，尚未宣称完成或替代现有 `qiniu-*` 脚本。

## 业务背景

`qiniu-kit` 当前由 Shell、qshell、Docker 和 zstd 组合完成七牛中转，无法提供跨平台的单一 CLI，也没有稳定的任务、制品和 Provider 契约。`docs/xfer-technical-design-v1.0.md` 给出了较大的 Xfer 目标，但其中的 OCI、S3、恢复和迁移能力尚未经过 POC。

本变更先建立可运行、可测试、不会破坏旧脚本的 Go 基础，使后续七牛和 OCI 工作有明确边界。

## 变更内容

- 新建 Go 单模块及 `xfer` CLI 入口。
- 提供 `version`、`doctor`、`put`、`get` 的最小契约；`put/get` 第一阶段只承诺本地文件、目录和本地测试存储。
- 建立跨平台配置根目录、profile、非交互模式和敏感字段脱敏规则。
- 建立文件/目录制品、SHA-256、任务状态、稳定错误码和 Provider 能力契约。
- 实现本地 Provider 和内存/临时目录测试替身，验证上传、下载、校验、冲突和安全路径行为。
- 保留现有 `qiniu-upload`、`qiniu-download`、`qiniu-harbor`，不自动迁移、不改写旧对象和 `.env`。

## 不包含范围

- 不实现 OCI 镜像解析、Docker 导入、Registry/Harbor 推送或多架构镜像。
- 不实现七牛或 S3 的真实适配器；先通过契约和测试替身固定边界，真实 Provider 作为后续变更。
- 不实现远端引用发布、跨机器 CAS、远程对象 GC、分片续传或完整断点恢复。
- 不修改现有 Shell 命令的行为、数据布局、安装链接或旧归档。
- 不添加 Web、常驻 Agent、数据库、遥测或动态插件系统。

## 影响范围

- API：新增本地 CLI 契约和内部 Go domain/provider 接口；无 HTTP API。
- 数据：新增 `XFER_HOME` 下的配置、任务和临时文件格式；不触碰旧 `qiniu-kit/data`。
- 运维：新增 Go 工具链要求和本地构建入口；暂不改变现有安装脚本和发行流程。

## 验收标准

1. 在 Linux/macOS/Windows 的受支持 Go 工具链上，`xfer version`、`xfer help`、`xfer doctor --non-interactive` 可运行。
2. 本地文件和目录经过 `put/get` 后内容 SHA-256 一致；空文件、Unicode 路径、空目录和嵌套目录有测试。
3. 下载先写临时文件，校验成功后再提交目标；默认不覆盖内容不同的目标。
4. 恶意或越界目录项被拒绝；凭证、签名 URL 和环境变量值不会出现在 JSON、日志或错误中。
5. `go test ./...` 通过；旧 Shell 文件未被修改。

## 风险评估

- 旧数据格式只基于 README 了解，不能据此承诺迁移；通过明确不迁移和后续实物样本审计规避。
- 目录归档和跨平台权限语义容易产生差异；第一阶段只承诺普通文件、目录结构和明确的权限保真边界。
- Provider 接口若过早承诺 CAS/分片会误导后续实现；本阶段将高级能力建模为 capability，不支持时必须显式返回不支持。
- 当前工作区存在用户未提交修改；实现者不得回退或覆盖无关改动。
