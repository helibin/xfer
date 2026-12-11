# Changelog

## Unreleased

## 1.3.2 - 2026-12-11

### Changed

- Omitted administration and metrics tokens now disable their routes instead of requiring unused credentials; configured tokens retain validation and source/provider token inheritance is unchanged.
- Add complete minimal deployment examples, optional notification and credential settings, and independent source/target digest checks.

## 1.3.1 - 2026-12-07

### Fixed

- 恢复已验收的通知卡片：成功标题 2/2、逐目标状态与耗时、前后六位短摘要、整行完整 SHA256、飞书原生来源文本链接及批准的摘要/链接布局。修复 1.3.0 发布源未包含独立卡片提交造成的简版模板回退。
- 补充发布版、批准版及修复版的正式 serve → 两目标 OCI 同步 → 持久 outbox → 本地 HTTPS 捕获回归，避免单独 renderer fixture 通过而实际发布模板缺失。

## 1.3.0 - 2026-12-07

### Added

- 同一个逻辑 source 可启用 Zot 和 Harbor Webhook Provider，共用 Registry 地址、OCI 凭据和 source 策略；跨 Provider 并发事件复用持久同步任务。
- Provider 可覆盖 source 默认 Webhook Token 引用，省略时继承；显式覆盖缺失或为空时拒绝启动，兼容旧单 TYPE 配置。

### Changed

- 自动升级 SQLite 到 schema 4，事件身份增加 provider，保留历史 inbox、复制任务、重试和通知；旧二进制回滚须恢复升级前一致性备份。
- 每次复制（含重试）先复查源标签当前 digest，再按固定 digest 读取，并保留发布前复查，防止切换 Provider 后旧任务发布旧内容。
- 本次仅发布固定版本镜像，不更新 `latest` 或部署生产服务。

## 1.2.0 - 2026-12-02

版本号按用户指定直接升至 1.2.0，跳过 1.1.0。

### Added

- 支持 Harbor 2.14 Default 与 CloudEvents 推送 Webhook，可与 Zot 来源并存，并复用现有同步策略和去重机制。

### Changed

- 部署示例统一使用 `METRICS_TOKEN`、`ADMIN_TOKEN`、`WEBHOOK_TOKEN`，继续兼容旧名称配置。正式发布将同一镜像标记为固定版本和 `latest`，开发镜像不更新 `latest`。
- 通知默认使用飞书卡片、钉钉 Markdown，也可选择纯文本。支持三种样式、中英文、IANA 时区、完整镜像引用、逐目标状态和实际历时、失败原因、重试数以及可选仓库链接。全跳过且没有恢复关联的批次默认静默，恢复仍按渠道授权判断。旧 `CHANNELS` 配置保持兼容。
- 启动自动将 SQLite 升级到 schema 3，新增可空计时字段，历史缺失数据不回填。`1.0.0` 无法打开升级后的数据库，回退须停服并恢复升级前的一致性备份和旧镜像。

## 1.0.0 - 2026-12-02

### Added

- Zot 事件驱动 OCI 镜像同步、多目标映射、SQLite 持久任务、单批有界重试和独立通知。
- 第三方开放 API：分页筛选同步批次、查询逐目标结果、幂等重试失败目标；独立客户端 Token 和查看/重试权限，授权范围为全实例。
- `RECONCILE.ENABLED: false` 仅同步新推送标签，停止历史扫描和失败补偿建批，保留本批短暂重试。

### Changed

- 启动时自动初始化和升级数据库；与 Zot 共用 Compose，使用 bind 目录无需独立迁移服务或修改目录权限。
- 通知采用中文摘要，显示成功比例、镜像、标签、逐目标结果、受控失败原因和批次号。

### Fixed

- 配置和存储初始化失败日志指明字段及受控原因，不回显凭据；补齐 Webhook 和任务生命周期日志。
- 飞书未启用签名时允许省略签名密钥配置。

未执行用户服务器部署或真实云仓库、群机器人、第三方平台联调。
