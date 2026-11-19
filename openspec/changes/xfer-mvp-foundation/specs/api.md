# xfer-mvp-foundation — CLI 与内部契约

## 需求约束

- REQ-1: `xfer` MUST 在无配置、无凭证和无网络时仍能运行 `version` 和本地 `doctor`。
- REQ-2: `put` 和 `get` MUST 明确区分源路径、对象 key 和本地目标，不得猜测不存在的路径为镜像。
- REQ-3: 下载 MUST 先写临时文件并在 SHA-256 校验成功后提交；校验失败 MUST 保留可诊断错误但不得发布目标文件。
- REQ-4: 默认情况下，目标存在且内容摘要不同，操作 MUST 以 `CONFLICT` 失败；只有显式 `--overwrite` 才允许替换。
- REQ-5: 所有机器输出 MUST 是稳定 JSON/JSONL，包含 `schemaVersion`、`status`、`bytes`、`digest`、`errorCode`；人类进度和日志走 stderr。
- REQ-6: 日志、错误、任务文件和 JSON MUST 脱敏，不得包含 secret、token、密码或签名 URL 查询参数。
- REQ-7: 目录解包 MUST 拒绝绝对路径、`..` 越界、设备文件、越界符号链接和超出限制的条目。
- REQ-8: Provider MUST 通过 capability 声明高级能力；调用方 MUST 在能力不存在时返回明确的不支持错误，不得伪造恢复或 CAS。
- REQ-9: 第一阶段 MUST 保留现有 `qiniu-upload`、`qiniu-download`、`qiniu-harbor` 和旧数据不变。

## CLI 定义

### `xfer version`

- 请求：无必需参数。
- 响应：版本、commit、构建时间；`--json` 时输出稳定 JSON。
- 错误码：无配置依赖，成功为 `0`。

### `xfer doctor [--non-interactive] [--json]`

- 请求：检查 Go CLI 自身、配置目录、临时目录、可写性和磁盘上限；不得默认发起远端写入探针。
- 响应：每项检查的 `name`、`status`、脱敏 `detail`；检查失败退出 `1`，参数/配置错误退出 `2`。

### `xfer put <path> --key <key> [--storage local] [--json]`

- 请求：本地文件或目录；key MUST 是相对逻辑 key，禁止绝对路径和 `..`。
- 响应：任务 ID、制品类型、字节数、SHA-256 和状态。
- 第一阶段：`local` storage 写入 `XFER_HOME` 管理的本地对象根；不得覆盖不同 digest 的对象。

### `xfer get <key> -o <path> [--storage local] [--overwrite] [--json]`

- 请求：已存在的 key 和明确目标路径；`-o`、`--load`、`--to` 等 OCI 选项不属于本阶段。
- 响应：任务 ID、输出路径、字节数、SHA-256 和状态。
- 错误码：`NOT_FOUND`、`CONFLICT`、`CHECKSUM_MISMATCH`、`DISK_LIMIT`、`INVALID_PATH`。

## 内部 Provider 契约

Provider MUST 提供 `Capabilities`、`Stat`、`Get`、`Put`、`List`、`Delete` 的最小能力。`Put` 和 `Delete` 的覆盖、条件写和一致性由 capability 明确声明。分片、Range、CAS、服务端复制和恢复会话不是第一阶段必需能力。

制品清单至少包含 `schemaVersion`、`kind`、`size`、`digest`、`source` 和 `storageKey`；凭证、签名 URL 和本地绝对路径不得进入清单。

## 退出码与错误码

| 退出码 | 含义 |
|---:|---|
| 0 | 全部成功 |
| 1 | 执行失败 |
| 2 | 参数或配置错误 |
| 130 | 用户中断 |

稳定错误码至少包括 `AUTH_FAILED`、`NOT_FOUND`、`CHECKSUM_MISMATCH`、`DISK_LIMIT`、`CONFLICT`、`INVALID_PATH`、`UNSUPPORTED_CAPABILITY` 和 `INTERNAL`。

## 兼容性

本阶段不承诺兼容现有七牛对象路径或旧 `.env`。旧命令继续由现有脚本提供。未来 Provider/OCI 变更必须新增 OpenSpec 变更，不得隐式扩展本契约。
