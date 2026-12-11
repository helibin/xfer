# 部署入口

当前使用 [公开部署指南](public-deployment.md) 与 `../deploy/` 中的脱敏 Compose/config 示例。源仓的私有地址、主机配置、旧发布记录及 CI 发布编排未迁入；所有端点和秘密必须在部署环境注入。

本地候选镜像从 `apps/sync` 上下文构建，在根目录运行 `make sync-image`。默认使用 scratch、UID 65532、只读根文件系统和隔离持久卷；与现有 Zot 共用 bind 目录时 `compose.zot.yaml` 显式使用 root 与 DAC_OVERRIDE，需按实际部署的目录权限审查。不得让两个实例共用活动 SQLite 数据目录。

迁移验收运行 `REGISTRY_SYNC_TEST_IMAGE=xfer-sync:1.3.2 make sync-test-container sync-test-notification`。测试只创建本地隔离资源与随机 loopback 端口，退出时清理自己的容器和卷；证据保存到本地 `apps/sync/artifacts/`。真实云 Registry、生产资源与群通知需要单独授权及验收。
