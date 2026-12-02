# xfer-compatible-workflows — 契约

- `xfer upload/download/harbor` MUST 保留原有参数、默认值和对象布局；独立命令 MUST NOT 被安装或作为别名提供。
- `xfer init` MUST 只列出可用后端，交互选择七牛和已有受信任的 `.env` 目录。失败或取消不得替换原选择，不访问云端。
- 默认仅在成功上传后清理本次自动拉取的 Docker 镜像；已有镜像、上传失败的镜像及用户传入的文件 MUST 保留。`DELETE_LOCAL_AFTER_UPLOAD=0` 保留临时产物。
