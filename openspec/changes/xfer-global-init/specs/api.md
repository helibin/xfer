# xfer-global-init — API 规范

## 需求约束

- 向导 MUST 用方向键选厂商，AK/SK 不回显；取消不得覆盖配置。
- 工作流 MUST 从用户配置读取，不加载项目 `.env`。

## 接口定义

### `xfer init`

- 输入：七牛 AK/SK、Bucket、对象前缀及可选 Harbor 地址和项目。
- 输出：保存路径，不显示凭证。无终端或输入无效返回 `INVALID_CONFIG`，取消退出 `130`。

## 兼容性

- 旧用户重新运行向导；不修改旧 `.env`。
