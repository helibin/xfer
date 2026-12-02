# xfer-qiniu-kodo — 契约

- `--storage <name>` MUST 选择已配置的 `type: qiniu` 命名存储；`bucket`、非空隔离 `prefix`、仅含主机的 HTTPS `downloadOrigin`、`accessKeyRef` 和 `secretKeyRef` 必填。
- 凭证 MUST 仅从 `env:` 引用读取，配置和错误输出不得泄露值或签名地址。`doctor` 不产生远端请求。
- `put/get` MUST 保持已有 JSON 契约和 SHA-256 校验；禁止远端 `put --overwrite`、删除及恢复，返回 `UNSUPPORTED_CAPABILITY`。`get --overwrite` 只影响本地目标。
- `Stat` MUST 限制清单大小并校验逻辑 key、payload ID 和摘要；`List` MUST 只读取指定前缀内引用并传递 Kodo 分页游标。
