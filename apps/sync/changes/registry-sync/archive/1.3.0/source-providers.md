逻辑 source 可配置多个 Webhook provider，共用 Registry 凭据、策略和持久任务去重。provider 可覆盖 source 默认 Webhook token 引用，兼容旧单 TYPE 配置。新增事件 provider 持久字段（schema 4），保留历史队列及通知；每次复制重试先检查源 tag，按固定 digest 读取内容。
