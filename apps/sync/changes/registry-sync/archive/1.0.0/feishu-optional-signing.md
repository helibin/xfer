---
type: fixed
breaking: false
---
飞书机器人未启用签名校验时允许省略 SIGNING_SECRET_ENV，并发送不含 timestamp/sign 的消息。已配置密钥引用但环境变量缺失时仍拒绝启动，避免静默降级；钉钉保持必填。同步更新配置契约和部署说明。
