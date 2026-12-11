---
type: changed
breaking: false
---
部署示例统一使用 METRICS_TOKEN、ADMIN_TOKEN、WEBHOOK_TOKEN，保留三个不同的凭据值及旧配置兼容。正式镜像发布后将同一产物同时标记为具体版本和 latest；dev 发布不更新 latest。补充环境变量改名步骤和 latest 标签同步行为说明。
