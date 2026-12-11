---
type: added
breaking: false
---
新增 `RECONCILE.ENABLED: false` 仅推送模式：只根据带标签的 Webhook 同步对应版本，关闭启动扫描、周期对账及失败补偿建批，digest 引用事件忽略以免带入仓库历史标签。省略开关保持旧版行为；既有队列和单批内部重试继续运行，不改变数据库或策略版本。
