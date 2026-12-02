# xfer-compatible-workflows

以 `xfer upload/download/harbor` 作为唯一入口，停止提供原独立命令及其安装链接。保留参数、配置及远端对象格式。`xfer init` 交互选择已支持的后端及已有 `.env`。不迁移对象，不改变 Harbor 映射，不新增尚未验收的云适配器。
