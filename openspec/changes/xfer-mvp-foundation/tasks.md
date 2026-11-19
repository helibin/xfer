# xfer-mvp-foundation — 任务分解

- [x] 1. 盘点现有脚本和归档格式：记录 `bin/qiniu-*` 的实际环境变量、对象 key、归档格式和外部依赖；输出只读审计，不修改旧脚本或对象。
- [x] 2. 建立 Go module 和 `cmd/xfer` 入口：实现 `help`、`version`、稳定退出码、`--json` 基础输出；验收 `go test ./...` 和 CLI smoke test。
- [x] 3. 实现跨平台路径与配置基础：支持 `XFER_HOME`、默认 config/data/cache/tasks/tmp/locks/logs 路径、profile 解析、严格未知字段校验和 `--non-interactive`；缺失配置不得阻断 `version`。
- [x] 4. 实现凭证引用和脱敏边界：第一阶段只读取显式环境变量引用；配置展示、错误、日志和任务持久化必须不泄露秘密；添加正反向测试。
- [x] 5. 固定 domain/provider 契约：实现资源引用、制品清单、能力声明、稳定错误码及本地 Provider；高级能力缺失必须返回 `UNSUPPORTED_CAPABILITY`。
- [x] 6. 实现文件和目录制品：文件 SHA-256、目录归档/解包、Unicode 和空目录支持；拒绝越界路径、设备文件、越界链接和超过限制的归档。
- [x] 7. 实现本地 `put/get`：先写临时文件、校验后提交、默认拒绝不同内容覆盖、支持取消和可诊断任务 ID；覆盖 `NOT_FOUND`、`CONFLICT`、`CHECKSUM_MISMATCH` 和磁盘不足。
- [x] 8. 实现任务状态持久化：采用 schema 版本、临时文件 + 原子替换和进程锁；只支持本地可验证恢复，不声称远端分片续传；补充中断/损坏状态测试。
- [x] 9. 完成质量门禁：运行 `gofmt`、`go vet ./...`、`go test ./...`、版本/help/doctor/put/get smoke test，并确认 `git diff` 未修改旧 Shell 命令。
- [x] 10. 编写后续变更入口：列出七牛/S3 Provider、OCI 镜像、断点恢复、发行和 legacy 迁移的前置证据与独立 OpenSpec 变更，不在本变更内实现。