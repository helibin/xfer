# Xfer Task 1: legacy 只读审计

审计范围：工作区当前 `bin/qiniu-upload`、`bin/qiniu-download`、`bin/qiniu-harbor` 和 `.env.example`。未运行旧命令，未访问 bucket 或读取真实 `.env`。`bin/qiniu-download` 是用户未跟踪文件，以下为当前工作区快照，不能当作已提交版本。

| 项目 | 实际行为 |
| --- | --- |
| 配置 | 三个脚本查找 `QINIU_KIT_HOME/.env`、脚本上级 `.env`、当前目录 `.env`、`~/qiniu-kit/.env` 并 `source`。工作目录由 `WORKDIR` 决定，默认 `KIT_HOME/data`。 |
| 七牛变量 | `QINIU_AK`、`QINIU_SK`、`QINIU_ACCOUNT`、`QINIU_BUCKET`、`QINIU_PREFIX`；上传还用 `THREAD_COUNT`、`OVERWRITE`、`DELETE_LOCAL_AFTER_UPLOAD`、`ZSTD_LEVEL`。 |
| Harbor 变量 | `HARBOR_REGISTRY`、`HARBOR_PROJECT`、可选 `HARBOR_USERNAME`、`HARBOR_PASSWORD`。 |
| 文件和目录 | `qiniu-upload` 使用 `qshell qupload2` 逐文件上传，默认前缀 `${QINIU_PREFIX}/files/YYYYMMDD/`，保留目录相对路径；不是单个目录归档。 |
| 镜像 key | 镜像引用映射到 `docker/...` 等路径，`@` 和 `:` 替换为 `/`，对象为 `${QINIU_PREFIX}/images/${image_path}.tar.zst`，另有 `.ref`、`.sha256`。 |
| 镜像格式 | `docker save` 生成 Docker tar，`zstd` 压缩为 tar.zst；`.ref` 保存原始引用，`.sha256` 为压缩文件摘要。不是 OCI Layout。 |
| 下载与分发 | `qshell qdownload2` 按前缀下载；有 `.sha256` 时校验，镜像包另用 `zstd -t`。Harbor 路径用 `docker load/tag/push`，七牛缺失时可退回 `docker pull`。 |
| 外部依赖 | Bash、qshell、Docker、zstd、tar、sha256sum 或 shasum，以及脚本使用的常见 POSIX 工具。 |

旧对象实际样本、bucket 列表、旧 `.env` 及跨平台行为未验证。新 Xfer 不读取、迁移或删除这些对象和配置。
