# Test fixtures

`zot-v2.1.23-binary.json` contains the CloudEvents headers and JSON data from the official Zot v2.1.23 container's test PUT in `docs/evidence/zot-v2.1.23-20261129/webhook.jsonl`. Transport headers and authorization are omitted. This is a parser fixture. The capture used an empty OCI index and does not represent a real image push or external platform acceptance.

## Harbor 2.14

`harbor-v2.14.0-{default,cloudevents}-{tag,digest}.json` are four real requests captured from official Harbor v2.14.0 after a Docker tag push and an OCI manifest push by digest. Each sample preserves only the Content-Type header and parsed JSON body. The historical capture record remains in the pinned source repository and was not imported.

`harbor-v2.14-multi-resource-synthetic.json` is a synthetic CloudEvents fixture combining resources from the two captures. Standard Harbor 2.14 push events produce one resource each.

## Notification protocol sources

- [Feishu custom bot guide](https://open.feishu.cn/document/client-docs/bot-v3/add-custom-bot.md) defines a seconds timestamp and an empty HMAC message, with `timestamp + newline + secret` as the key. Success uses `code: 0`. Its documented limits are 5 requests per second, 100 per minute, and a 20 KB request body.
- [DingTalk custom bot security](https://open.dingtalk.com/document/robots/customize-robot-security-settings.md) defines a milliseconds timestamp and signs `timestamp + newline + secret` using the secret as the key. The base64 signature goes into the URL query. [DingTalk group messaging](https://open.dingtalk.com/document/orgapp/custom-bot-to-send-group-chat-messages.md) sets a limit of 20 messages per minute per bot.

- [DingTalk messaging API](https://open.dingtalk.com/document/orgapp/custom-robots-send-group-messages.md) documents `errcode` as numeric and shows a string `"0"` in its response example. Both forms are supported.
