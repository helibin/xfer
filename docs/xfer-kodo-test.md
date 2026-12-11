# Xfer 七牛 Kodo 测试

仅使用授权的私有测试 bucket（或隔离前缀），不要指向旧数据前缀。两台机器使用相同的 bucket、前缀和私有 HTTPS 下载域名，各自在本机注入最小权限凭证。`doctor` 只检查本地，不验证 bucket 权限。

在各自的绝对 `XFER_HOME` 下配置 `config.yaml`：

```yaml
version: 1
currentProfile: relay
profiles:
  relay:
    storage: kodo-test
    maxWorkingBytes: 67108864
storages:
  kodo-test:
    type: qiniu
    bucket: your-test-bucket
    prefix: xfer/test-your-run-id
    downloadOrigin: https://download.example.invalid
    accessKeyRef: env:XFER_KODO_ACCESS_KEY
    secretKeyRef: env:XFER_KODO_SECRET_KEY
```

```sh
# 构建后，两端分别运行
go build -o /tmp/xfer ./apps/relay
/tmp/xfer doctor --non-interactive

# 机器 A：选择小于 64 MiB 的文件及目录归档；创建全新的测试 key
/tmp/xfer put ./sample.txt --key acceptance/file --json
/tmp/xfer put ./sample-dir --key acceptance/directory --json

# 机器 B：选择不存在的输出路径
/tmp/xfer get acceptance/file -o ./received.txt --json
/tmp/xfer get acceptance/directory -o ./received-dir --json
```

验收：两端的 `digest` 一致，文件逐字节一致，目录内容（含空目录）一致。同 key 同内容重试成功，同 key 不同内容返回 `CONFLICT` 且读取仍得到原内容。使用独立的无权限测试身份确认鉴权失败；通过 Provider 的 `List` 接口用 `limit=1` 读取两条引用，并用返回的游标取得下一页。

本阶段只支持不超过 64 MiB 的制品，不支持远端覆盖、删除、分片和恢复。失败的上传可能留下未引用的 payload。验收后按本次运行的已知对象记录清理；不要按 `payloads/` 前缀批量清理。回滚时切回 `local` 存储，无需迁移旧数据。
