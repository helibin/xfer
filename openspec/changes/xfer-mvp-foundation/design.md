# xfer-mvp-foundation — 设计文档

## 架构概述

第一阶段采用单 Go module、模块化单体和依赖注入：

```text
cmd/xfer
  -> internal/cli
  -> internal/app
  -> internal/domain + internal/transfer
  -> internal/artifact + internal/storage/local
  -> internal/config + internal/state + internal/infra
```

CLI 只负责参数、输出和退出码。Application 将参数转换为明确的传输计划。Domain 定义资源引用、制品、任务、错误和 Provider 能力。Local storage 用于可重复的端到端验证；七牛/S3 不在本变更中接入。

文件直接按字节计算 SHA-256。目录使用受限 tar 归档作为内部传输格式，解包必须拒绝绝对路径、`..`、越界链接、设备文件和超过配置上限的条目。所有下载先写同目录临时文件，校验并关闭后再原子提交。

配置默认遵循平台目录；`XFER_HOME` 覆盖全部路径。配置只保存引用而不保存秘密。第一阶段凭证只允许从明确的环境变量引用读取，文件凭证和 OS keyring 留作后续变更，避免先实现一套不完整的秘密存储。

任务文件包含 schema 版本、任务 ID、源/目标摘要、阶段、字节数、digest 和错误码，不包含凭证。写入使用临时文件、同步和原子替换；恢复只允许继续本地任务，不能假装具备远端会话续传能力。

## 决策记录

- 先做本地 Provider 和测试替身，因为当前仓库没有 Go 工程，真实七牛/S3 行为尚未验证。
- 先固定 CLI、错误和状态契约，因为后续 Provider、OCI 和发行都依赖它们。
- 保留旧脚本及旧路径，因为设计稿明确要求不自动迁移，且实际归档格式尚未取样。
- 使用 capability 表达可选能力，因为并非所有对象存储都支持 CAS、Range 或分片恢复。
- 第一阶段不提供远端引用提交，因为没有可验证的条件写语义时，本地锁不能冒充分布式一致性。

## 备选方案

- 直接把现有 Shell 包装成 `xfer`：拒绝，因为仍依赖 qshell、Docker、zstd，无法形成跨平台和可测试的 Go 契约。
- 一开始实现完整 OCI + 七牛 + S3：拒绝，因为会把未验证的协议、凭证、归档和恢复问题绑定在一个不可审查的大变更中。
- 先做常驻服务或数据库：拒绝，因为与 CLI-first、无中心服务和自托管目标冲突。

## 发布与验证

- 本阶段只提供源码构建和本地 CLI，不修改 `install.sh`，不发布 v0.1.0。
- 自动检查：`gofmt`、`go vet ./...`、`go test ./...`、CLI smoke test。
- 集成测试使用临时目录和本地 HTTP/文件替身，不需要真实凭证。
- 回滚方式是删除新 Go 文件和 `openspec` 变更；旧 Shell 命令和旧数据不受影响。
- 进入七牛/S3 变更前必须补齐 SDK 版本、真实测试 bucket、能力矩阵、权限失败、分页和恢复 POC。
