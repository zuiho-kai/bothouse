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

- Telegram 和 Discord 的同一私聊按顺序处理消息。等待模型或设备回复时，可单独发送 `/进度`，先看当前分工和后台任务。如果前面还有排队的委托，会等它进入处理。同一私聊按发送队列依次回信。Discord 每段任务回执发出前都会再查版本。改口后停止旧稿尚未发出的分段，包括被限流后待重试的分段。已经送到平台的部分无法撤回。
- 每条消息按平台、机器人或私聊频道、发送人和消息 ID 去重。更换绑定后重投旧消息不会把原文和委托带入新账号。旧记录缺少机器人标识时，同一平台、发送人和消息 ID 仍按重复消息处理。
- 延迟结果复用 `{ platform, chatId, owner }`。发送前会再查绑定，账号移除或改绑其他用户后拒绝投递。Discord 的 `chatId` 保存用户 ID，另存 `role` 和原私聊 `channelId`，角色改绑后也拒绝投递。回发地址不含令牌。
- Telegram 轮询位置和 Discord 网关会话只存在内存。Discord 短暂断线后尝试恢复，进程重启时重新连接并核对私聊。离线期间的消息可能需要重发。
- Telegram 每段至多 4096 个 UTF-16 代码单元，QQ 和 Discord 每段至多 2000 个。Telegram 和 Discord 跳过纯空白分段。任一段发送失败即停止，不自动重发已投递的部分。后台任务回执仍可在小屋中查看。
- 可运行 `node --test next/test/im.test.mjs next/test/im-flow.test.mjs next/test/telegram-flow.test.mjs next/test/discord.test.mjs next/test/discord-flow.test.mjs` 离线验证私聊收发、桌宠追问、提醒恢复、后台结果回传与用户隔离。测试使用本机临时服务和模拟网关，不需要真实账号、令牌或网关。

## 旧桥保留网关时交接一条 Discord 私聊

这是供本机交接程序调用的 JavaScript 接口。旧桥必须支持按用户跳过私聊，并在重启补收时检查项目的 `.json.answered` 记录。先在隔离副本验证。保留旧版群聊、定时任务和已有委托。不要为同一机器人再开一个网关。

```mermaid
flowchart LR
  A[唯一的旧版网关] --> B{指定用户的私聊}
  B -->|其他消息| C[旧桥处理]
  B -->|旧端确认跳过| D[仅传入消息编号]
  D --> E[Next 向 Discord 核对单人频道和发件人]
  E --> F[接单或改口并回信]
  F -->|即时回信投递成功| G[追加原消息编号到旧版已答记录]
  F -->|未确认| H[保留编号供核对]
  G --> I[完成在途任务并核对终稿]
  I --> J[关停 Next 并恢复旧入口]
```

`config.im.discord` 必须只有一个账号绑定。`messageIds(signal)` 是交接程序提供的异步迭代器，仅交出旧端明确跳过的原消息编号，收到终止信号时结束。先核对项目、频道和原有记录文件。旧版在交接窗口内保持运行。启动失败时应恢复旧收件。

```js
import { legacyHandoff } from './next/migrate/discord-handoff.mjs'
import { start } from './next/start.mjs'

const handoff = await legacyHandoff({ data: oldData, project, channelId, messageIds })
config.im.discord.handoff = handoff
let next
try {
  next = await start({ config, data: separateNextData, port: 0 })
  await waitForVerifiedResults()
} finally {
  try { await next?.close() } finally {
    const unresolved = await handoff.close()
    if (unresolved.length) console.warn('需要逐条核对的消息数', unresolved.length)
  }
}
```

`waitForVerifiedResults` 由交接程序实现。它应核对原处终稿、在途和排队任务。即时回信确认仅表示已处理这条输入。后台任务另查结果和实际用量。每条改口指令也有自己的编号。只记录最后一条会使旧桥在重启时补收前面的指令。此接口不推进整个频道的读取位置。

正常关闭会等待已开始处理的消息和回信排空。若停收时还在查消息或等待上一轮结束，该编号留在 `unresolved`，不新建委托，也不写已答记录。若交接程序异常退出，或有未确认编号，应先核对旧端跳过的编号、Next 收件和平台回信，再决定如何处理。不要自动重发或把整段频道标为已读。关闭期间暂停在这条私聊交单，恢复旧入口后用一条新消息验证收件。可用 `node --test next/test/discord-handoff.test.mjs next/test/discord-flow.test.mjs` 在隔离环境复验。
