# 飞书文字私聊

把飞书机器人绑定到一位小屋用户和一位住户。给机器人发“以后晚上喝绿茶”，再用同一账号打开小雨的桌面助手，问“今晚喝什么？”。发 `/盘点` 后，会先在原私聊收到任务编号，任务结束后再收到结果。其他住户和其他账号各自保留自己的记录。

## 准备应用和绑定

1. 在[飞书开发者后台](https://open.feishu.cn/app)创建企业自建应用，添加机器人能力。授予 `im:message.p2p_msg:readonly` 和 `im:message:send_as_bot` 应用身份权限，将需要私聊的用户加入应用可用范围。
2. 在“凭证与基础信息”获取 App ID 和 App Secret。确认应用允许使用 `client_secret_post`。在“事件与回调 → 加密策略”获取 Verification Token，建议同时设置 Encrypt Key。
3. 按[获取 Open ID](https://open.feishu.cn/document/uAjLw4CM/ugTN1YjL4UTN24CO1UjN/trouble-shooting/how-to-obtain-openid)找到发送人在**这个应用内**的 `ou_…` 标识。把它映射到已有的账号 `owner` 和住户 ID `role`。同一飞书用户在其他应用下的 Open ID 不通用。

把下面的字段合并到仓库外仅自己能读的配置文件中。替换所有示例值，每个账号的 `webToken` 都应使用独立的随机值，至少 16 个字符，和飞书凭据分开保存。已有小屋请沿用自己的用户 ID 和数据目录。

```json
{
  "publicOrigin": "https://house.example.com",
  "users": {
    "me": { "webToken": "replace-with-a-random-web-token" }
  },
  "im": {
    "feishu": {
      "appId": "cli_replace",
      "appSecret": "replace-with-app-secret",
      "verificationToken": "replace-with-verification-token",
      "encryptKey": "replace-with-encrypt-key",
      "bindings": {
        "ou_replace": { "owner": "me", "role": "yu" }
      }
    }
  }
}
```

## 接收事件

从仓库根目录启动服务。示例路径可按实际情况替换。

```sh
node next/start.mjs --config ../house-private.json
```

- 让 HTTPS 反向代理只对外开放 `POST /im/feishu`，转发到本机 `http://127.0.0.1:4876/im/feishu`。保留配置域名的 Host、原始 JSON 字节、Content-Type 和三个请求头 `X-Lark-Request-Timestamp`、`X-Lark-Request-Nonce`、`X-Lark-Signature`。禁止记录请求正文或凭据。保持服务器时钟同步。
- 在“事件与回调 → 事件配置”选择“将事件发送至开发者服务器”，填写 `https://house.example.com/im/feishu`。保存通过地址验证后，添加[接收消息](https://open.feishu.cn/document/server-docs/im-v1/message/events/receive)事件 `im.message.receive_v1`，使用 v2.0 结构，发布版本并完成租户启用。
- 地址验证返回原挑战值。普通事件核对应用 ID 和 Verification Token。设置 Encrypt Key 后，普通事件还必须有匹配原始字节的签名、五分钟内的请求时间戳和可解密的正文。仅地址验证允许无签名的加密挑战。未在飞书设置加密时，配置中省略 `encryptKey`，此时仅凭请求内的凭据校验来源，保护更弱。

## 范围和故障处理

- 仅支持一个中国大陆飞书自建应用的文字单聊。忽略未绑定用户、机器人、群聊、图片、富文本和文件。暂不支持长连接、国际版 Lark、商店应用、卡片交互或自动绑定。每条输入最多 4000 个字符，超长时提示分开发送。
- 有效事件先确认接收，再按发送人依次处理。等待模型或设备回复时，可单独发送 `/进度`，先看当前分工和后台任务。如果前面还有排队的委托，会等它进入处理。
- 最近 10000 个消息标识在进程内去重。已写入小屋的消息按应用、发送人和 `message_id` 去重，更换账号绑定后重投也不会再次执行。队列保存在内存里，已确认但尚未写入的消息可能在停机时丢失。停机会取消当前请求和排队的消息。
- 使用应用身份获取短期凭证，按同一 Open ID 依次发送文字，长回复会拆分。停用或改变绑定后重启服务，旧任务只会在应用、Open ID、账号与住户仍匹配时回发。投递失败不自动重发，任务结果仍可在小屋查看。收不到消息可先检查开发者后台的事件日志、应用权限、可用范围和代理转发。

[地址验证](https://open.feishu.cn/document/ukTMukTMukTM/uYDNxYjL2QTM24iN0EjN/event-subscription-configure-/choose-a-subscription-mode/send-notifications-to-developers-server) · [验签与解密](https://open.feishu.cn/document/ukTMukTMukTM/uYDNxYjL2QTM24iN0EjN/event-subscription-configure-/encrypt-key-encryption-configuration-case) · [事件重试](https://open.feishu.cn/document/server-docs/event-subscription-guide/overview) · [应用凭证](https://open.feishu.cn/document/uAjLw4CM/ukTMukTMukTM/authentication-management/access-token/tenant_access_token) · [发送消息](https://open.feishu.cn/document/server-docs/im-v1/message/create)
