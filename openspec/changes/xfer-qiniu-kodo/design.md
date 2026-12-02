# xfer-qiniu-kodo — 设计

沿用 `domain.Store`。官方 Go SDK 负责上传和分页，带短期签名的 HTTPS 下载拒绝重定向。先插入独立随机 ID 的 `payloads` 对象并核对读取字节的 SHA-256 和长度，再用 `insertOnly` 发布 `refs/<逻辑 key>` JSON。引用冲突时重新读取并比对；无可用引用时不暴露部分文件。失败可能产生孤立 payload，不自动删除，也不能按 `payloads` 前缀批量过期，因为成功引用仍指向其中对象。

首轮用小文件表单上传（64 MiB 上限），不承诺大对象或断点语义。Kodo 任务按 bucket 和 prefix 隔离，`task resume` 不开放。回滚只需切回本地 profile；远端测试对象由有权限的操作员按明确 key 清理。

边界说明：Go Kodo Provider 只读取 `XFER_HOME/config.yaml` 的 profiles/storages 与环境变量凭证引用；兼容 `upload/download/harbor` 工作流继续读取 `workflow.json` 登记的 `.env`，两套配置不自动转换。
