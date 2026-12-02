# xfer-compatible-workflows — 设计

Go 入口将三个命令的参数原样交给随二进制嵌入的私有 Bash 脚本，保留 Bash、qshell、Docker、zstd 运行依赖。安装器只安装 `xfer`。交互配置独立存于现有配置目录，仅写入厂商及 `.env` 所在目录，不读取或复制凭证；现有 YAML 不变。回滚使用上一版安装产物，不需要迁移数据。

上传记录本次拉取的镜像引用和 ID。仅上传成功且无失败记录时，才对仍匹配的引用执行非强制清理；清理失败保留镜像并提示。

实现备注：三个兼容脚本继续以 `upload.sh`、`download.sh`、`harbor.sh` 嵌入；公共 Bash 初始化和镜像映射放在嵌入的 `common.sh`，由 Go 入口在执行前拼接，不改变脚本参数、旧对象布局或清理语义。兼容工作流的 `workflow.json`/`.env` 与 Go Provider 的 `XFER_HOME/config.yaml` 分开管理。
