# 通知模板

服务层先根据原有任务渠道、当前策略授权、generation 和恢复记录生成无凭据的 `model.Notification`，渲染器只负责文案和平台载荷。飞书和钉钉共享此模型，outbox、领取、重试和幂等键保持原有机制。

## 配置

旧 `CHANNELS` 无需修改：默认 `standard`、`native`、`zh-CN`、`UTC`。`native` 对飞书发送 Interactive Card，对钉钉发送 Markdown。签名与既有配置一致；飞书未启用签名时可以省略 `SIGNING_SECRET_ENV`，钉钉仍须配置。

```yaml
CHANNELS:
  - ID: releases
    TYPE: feishu
    WEBHOOK_ENV: FEISHU_WEBHOOK_URL
    STYLE: standard              # compact / standard / detailed
    FORMAT: native               # native / text
    LANGUAGE: zh-CN              # zh-CN / en-US
    TIMEZONE: Asia/Shanghai
    # 可选，映射中的 ID 必须已在 SOURCES / TARGETS 中配置。
    SOURCE_URLS:
      hub: https://hub.example.com
    TARGET_URLS:
      acr: https://cr.console.aliyun.com
      tcr: https://console.cloud.tencent.com/tcr
  - ID: operations
    TYPE: dingtalk
    WEBHOOK_ENV: DINGTALK_WEBHOOK_URL
    SIGNING_SECRET_ENV: DINGTALK_SIGNING_SECRET
    STYLE: compact
    LANGUAGE: en-US
    TIMEZONE: UTC
```

链接是管理员配置的静态仓库页面地址，不从镜像事件、机器人 URL 或认证配置推导。禁止在链接中填写凭据、query、fragment 或 Webhook 路径；修改链接无需新增环境变量。仅飞书卡片提供链接入口，来源使用原生文本链接“查看镜像源仓库”，目标保留按钮；只对应当前通知可见的源和目标，重复 URL 去重。未配置安全的 `SOURCE_URLS` 时隐藏来源链接，不猜测 Registry 的网页路径。纯文本和钉钉不附带这些链接。

配置文件不热加载，修改后重建/重启服务；这些展示选项不改变同步策略版本。更换渠道收件主体时使用新渠道 ID，避免旧积压送达新收件人；同主体的密钥轮换可沿用 ID。

## 展示与状态

飞书卡片与钉钉 Markdown 的标题包含状态图标及成功数/总数，正文按仓库名与标签、源仓库/总耗时、逐目标同步结果、Digest 与批次分区。飞书使用分栏，逐目标耗时右对齐；钉钉按同一顺序换行显示。`compact` 减少分隔与空行；`standard` 分区显示；`detailed` 额外显示已知的尝试数。有效 SHA256 的摘要显示 `sha256:` 加前 6 位、单字符省略号 `…`、后 6 位十六进制，同时保留完整值；其它摘要原样保留。飞书 Digest 左标右齐短摘要，下方两等宽、垂直居中列分别为“完整摘要（见下方）”提示和右对齐的原生文本链接“查看镜像源仓库”，紧接整行灰色小字完整摘要，不添加代码反引号。未配置安全来源链接时只显示摘要提示和全文。钉钉和纯文本使用短摘要、完整摘要两级信息。纯文本保留完整镜像引用、来源、目标、成功比例及 RFC3339 完成时间。

当前沿用飞书 JSON 1.0 卡片结构。官方分栏组件的容器嵌套范围不包含折叠面板，面板内容也无法跨越父列显示整行；按钮交互支持链接、回调与表单，未提供本地复制或跳转到卡片内部摘要的行为。Webhook 通知没有应用回调服务，因此左列采用明确的静态提示，不伪造可点击按钮、不为摘要发外部请求。完整摘要使用原生 note/plain_text 组件，复制和折行由客户端决定。参考[分栏](https://open.feishu.cn/document/feishu-cards/card-components/containers/column-set)、[折叠面板](https://open.feishu.cn/document/feishu-cards/card-components/containers/collapsible-panel)和[按钮](https://open.feishu.cn/document/feishu-cards/card-components/interactive-components/button)。

来源文本链接使用官方 Markdown 命名 URL（`href`）机制，URL 不拼入 Markdown 语法，避免路径中的括号等字符影响链接解析。链接颜色、下划线和交互样式由飞书客户端渲染；当前 schema 不提供独立的链接下划线样式属性，不使用未经支持的 HTML/CSS 强制覆盖。参考[富文本组件](https://open.feishu.cn/document/feishu-cards/card-components/content-components/rich-text)。

已知源 Registry Host 与镜像引用前缀一致时，原生格式省略源镜像中的重复 Host，源 Host 单独显示。每个目标保留完整镜像引用 `registry-host/namespace/repo:tag`，便于区分不同目标；无法确认历史 Host 时保留已有镜像引用。已知逻辑 ID `acr`、`tcr` 在飞书、钉钉和纯文本统一显示为 `ACR`、`TCR`，自定义名称保留原样，不整体转为大写。配置没有独立的展示名称或标签环境字段。仅 `v?MAJOR.MINOR.PATCH` 标为“正式版本”，`sync-test-` 前缀标为“测试标签”，其他标签中性显示为“镜像标签”，不会将 `latest`、`stable` 或预发布标签擅自归为正式版本。

原生格式的完成时间按配置的 IANA 时区显示为 `YYYY-MM-DD HH:mm:ss (Timezone)`；缺失时间不补造，缺失/负耗时隐藏。飞书的字体、颜色深浅、列宽和换行受客户端控制：标题中的比例随标题显示，不能保证像设计图一样固定在最右侧；按钮使用平台原生样式，无法保证设计图的全宽圆角轮廓。手机窄屏可能换行，需实际客户端截图验收；本地 JSON 快照不证明真实投递或客户端排版。

支持成功、部分失败、失败、归属冲突、恢复五类模板。部分目标冲突时标题标为冲突，成功比例仍反映实际结果。失败只显示白名单内的错误码与中英文说明，未知原始错误变为 `unknown_error`，不会将 SDK 错误、凭据、签名或 Webhook 地址写入文案。重试数采用任务预算中的 `max(attempts - 1, 0)`，不包含通知投递重试；尝试数未知/为零时隐藏。

以下是合成示例，时间和状态不是外部验收数据：

```text
镜像同步部分失败
镜像：hub.example.com/work/api:v1.2.3
来源：zot (hub.example.com)
成功/总数：1/2
总耗时：42s

目标
• acr (registry.example.com) · registry.example.com/team/api:v1.2.3 · 失败 · 耗时：32s · 同步请求超时 (timeout) · 重试：2
• tcr (target.example.com) · target.example.com/team/api:v1.2.3 · 成功 · 耗时：7s

批次：#14
摘要：sha256:012345…abcdef
完成时间：2026-12-02T11:04:05+08:00
```

Harbor、Zot 或其他已支持的来源均从配置读取来源 ID 与 Registry 域名，不将来源写死为 Zot。若旧批次的策略版本与当前版本不一致，无法证明历史域名时，仅展示逻辑 ID 与已记录的仓库/Tag，隐藏域名和按钮，避免把旧结果错误归到新端点。恢复必须有当前渠道可见的历史失败关联；若恢复批次 Digest 已变化，文案明确“新版本已恢复同步”和关联批次，不声称旧版本被修复。

## 静默与时间口径

- 重复事件和相同观测仍由原有事件/批次机制去重，不额外创建通知。
- 当前渠道的全部有效结果为 `skipped` 且没有恢复关联时，outbox 结算为 `canceled`，不发送。混合批次中的 skipped 计成功并明确标注；全 skipped 但确认此前失败已恢复时仍发送恢复通知。
- 批次总耗时 = 持久化的批次完成时间 − 创建时间，包含排队、重试退避和各目标等待；渠道仅能查看部分目标时隐藏全批次耗时。
- 目标耗时 = 目标完成时间 − 第一次领取时间，包含重试等待和重启间隔，不含首次领取前的排队；不是纯网络传输耗时，不要求各目标耗时之和等于总耗时。
- schema 3 自动增加两个可空时间字段，不回填旧记录。历史完成任务、升级前已开始的任务、未领取即冲突的任务，缺少起止时间时隐藏耗时。时间倒退形成的负耗时也隐藏；零耗时可来自毫秒精度，保留 `0s`。
- 完成时间从持久化记录读取，并按渠道 IANA 时区转换，默认 UTC。二进制内置时区库，scratch 镜像可用。不用发送时刻代替完成时间。

静默只决定是否投递，任务审计、失败记录、同步与通知重试预算不变。通知仍是至少一次投递：供应商已接收但本地未结算的故障窗口可能产生重复；稳定批次号用于识别，不承诺外部平台恰好一次。

## 升级与验证

无需独立迁移服务。新版本启动在原目录锁内自动、事务升级到 schema 3，失败回滚；队列和历史记录保留。升级前做一致性备份。已有 `1.0.0` 不支持 schema 3，不能直接回滚镜像打开新库；停服保留新库快照后，使用升级前备份和匹配旧镜像恢复，须接受备份之后的数据差异。不得覆盖已发布 `1.0.0` 镜像。

`internal/notify` 的 120 条合成载荷快照覆盖五类状态、三种样式、两种语言、飞书卡片/钉钉 Markdown/两平台纯文本；另测链接作用域和去重、Markdown 注入、未知错误脱敏和缺失字段。服务回归覆盖恢复授权、静默、任务时间采集、迁移原子性、通知发送/落库故障和重启。HTTP 测试使用本地 TLS 服务，不向真实群发消息。

快照不是飞书/钉钉客户端截图。真实群渲染、机器人关键词策略及外部平台投递须在获授权的目标群单独验证。平台拒绝过大载荷时保留队列失败；发送前统一限制为 20 KiB，不静默删掉失败目标或关键结果。
