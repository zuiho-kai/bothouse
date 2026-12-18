# QQ、Telegram 与 Discord 私聊

每个已绑定的账号都可以私信指定角色。角色的即时答复和后续任务结果发回原私聊。群消息、机器人自己的消息、未绑定账号、仅含附件的消息都不会触发角色。

## 配置

使用 Node.js 24.5 或更新版本。将下面的 `im` 合并到本机的 `house.json`，把示例 ID 换成自己的数字 ID。示例使用个人版默认用户 `me`，`role` 对应小屋里的 Claude（`claude`）、GPT（`gpt`）或 DeepSeek（`deepseek`）。已配置多个用户时，`owner` 填对应的用户标识。

只保留要启用的平台。QQ 的 `inboundToken` 至少 16 个字符，与用户和设备的访问码分别设置。令牌在本地填写，配置文件放在仓库外并限制为仅本人可读。

```json
{
  "im": {
    "onebot": {
      "url": "http://127.0.0.1:3000",
      "token": "<网关 HTTP API 访问令牌>",
      "inboundToken": "<本地上报密钥>",
      "bindings": {
        "12345678": { "owner": "me", "role": "claude" }
      }
    },
    "telegram": {
      "token": "<BotFather 提供的机器人令牌>",
      "bindings": {
        "987654321": { "owner": "me", "role": "gpt" }
      }
    },
    "discord": {
      "token": "<Discord Bot Token>",
      "bindings": {
        "1234567890123456789": { "owner": "me", "role": "deepseek" }
      }
    }
  }
}
```

从仓库根目录启动，路径按实际位置调整。修改绑定后重启服务。

```sh
node next/start.mjs --config "$HOME/bothouse-local/house.json"
```

## QQ

1. 在本机 OneBot v11 网关（如 NapCat）启用 **HTTP 服务** 和 **HTTP 事件上报**。`url` 填本机 HTTP 服务根地址，支持 `127.0.0.1`、`localhost` 和 `[::1]`。网关没有配置访问令牌时可省略 `token`。
2. 事件上报使用服务启动时显示的本机地址，路径为 `POST /im/onebot`，请求体为 OneBot v11 JSON 事件。设置请求头 `Authorization: Bearer <本地上报密钥>`，密钥对应 `inboundToken`。若网关只能附加签名头，可用只监听本机的反向代理校验网关签名后添加此请求头。
3. 用已绑定的个人 QQ 号给机器人发一条文字私信。回信调用网关的 `send_private_msg`，开启 `auto_escape` 以纯文本显示 CQ 码。回发失败时先检查网关 HTTP 端口与 `token`，上报被拒时检查 `inboundToken`。

## Telegram

通过 [BotFather](https://t.me/BotFather) 创建机器人。绑定键填写发消息的 Telegram 用户数字 ID，用户名和群 ID 均无效。用绑定账号打开机器人私聊并发送文字。

服务通过 Telegram Bot API 的 `getUpdates` 长轮询收取文字，用 `sendMessage` 回复。无需开放公网回调端口。一个机器人只运行一个轮询客户端，已配置 webhook 时须先自行停用该 webhook。HTTP 401 通常需要核对机器人令牌，409 需检查 webhook 或其他轮询实例。

正常关停会停止轮询并等待已接收的消息处理完毕。待处理消息只在内存中排队，若进程异常退出，Telegram 已确认的消息可能需要重新发送。

## Discord

1. 在 [Discord 开发者门户](https://discord.com/developers/applications) 创建或选择机器人应用，将 Bot 页的令牌原文填入 `im.discord.token`，省略 `Bot ` 前缀。确保自己的账号能给该机器人发私信，例如把机器人邀请到自己的服务器。
2. 在 Discord 的「用户设置 → 高级」打开开发者模式，右键自己的头像复制**用户 ID**。将它作为 `bindings` 的键，保留双引号。[Discord ID](https://docs.discord.com/developers/reference#snowflakes) 最长 20 位，转成 JavaScript 数值可能丢失精度。
3. 启动后看到 `Discord 私聊已连接`，用绑定账号给机器人单独发送 `/盘点`，确认收到任务编号和结果。授权失败时检查令牌和应用设置，修正后重启。

服务只订阅 [Gateway 的 DIRECT_MESSAGES](https://docs.discord.com/developers/events/gateway#gateway-intents)。机器人私信正文属于 Discord 允许的例外，无需开通 Message Content 或 Server Members 特权，也无需公网回调。只处理一对一文字消息及文字回复。服务会核对[原私聊频道](https://docs.discord.com/developers/resources/channel)和唯一收件人，跳过服务器、多人私信和临时消息，不主动创建私聊。[回信](https://docs.discord.com/developers/resources/message#create-message)禁用提及通知和链接预览。

## 投递边界与验证

- Telegram 和 Discord 的同一私聊按顺序处理消息。等待模型或设备回复时，可单独发送 `/进度`，先看当前分工和后台任务。如果前面还有排队的委托，会等它进入处理。已经开始发送的长回复会先发完。
- 每条消息按平台、机器人或私聊频道、发送人和消息 ID 去重。更换绑定后重投旧消息不会把原文和委托带入新账号。旧记录缺少机器人标识时，同一平台、发送人和消息 ID 仍按重复消息处理。
- 延迟结果复用 `{ platform, chatId, owner }`。发送前会再查绑定，账号移除或改绑其他用户后拒绝投递。Discord 的 `chatId` 保存用户 ID，另存 `role` 和原私聊 `channelId`，角色改绑后也拒绝投递。回发地址不含令牌。
- Telegram 轮询位置和 Discord 网关会话只存在内存。Discord 短暂断线后尝试恢复，进程重启时重新连接并核对私聊。离线期间的消息可能需要重发。
- Telegram 每段至多 4096 个 UTF-16 代码单元，QQ 和 Discord 每段至多 2000 个。Telegram 和 Discord 跳过纯空白分段。任一段发送失败即停止，不自动重发已投递的部分。后台任务回执仍可在小屋中查看。
- 可运行 `node --test next/test/im.test.mjs next/test/im-flow.test.mjs next/test/telegram-flow.test.mjs next/test/discord.test.mjs next/test/discord-flow.test.mjs` 离线验证私聊收发、桌宠追问、提醒恢复、后台结果回传与用户隔离。测试使用本机临时服务和模拟网关，不需要真实账号、令牌或网关。
