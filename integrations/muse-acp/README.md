# Muse 的 ACP 外壳

Muse 没有命令行，bothouse 没法直接起它。`muse_acp.py` 是一层 ACP 外壳：bothouse 照 `type = "acp"` 起它，它把每条群消息转给一个 Muse 网关，再把回答交回来。只用 Python 3 标准库，桥代码不用改。

```text
群消息 → bothouse（agent type=acp）→ muse_acp.py（stdio JSON-RPC）→ Muse 网关（HTTP）→ Muse
```

**网关不在本仓库，要自备。** 能按下文的接口约定回答就行。

## 接入

1. 准备一个能用的 Muse 网关，记下地址、密钥和要用的号位。
2. 建好机器人并打开 Message Content Intent（步骤见 [Discord 接入](../../docs/connect-discord-feishu.md)）。
3. 建一个空目录当 `work_dir`，不要指到真实项目。
4. 把下面这段加进 bothouse 的 `config.toml`，换掉所有 `<…>` 和 `/path/to`，重启 bothouse。配置里有密钥，文件权限设 600。

```toml
[[projects]]
  name = "muse"
  admin_from = "<YOUR_USER_ID>"

  [projects.agent]
    type = "acp"
    [projects.agent.options]
      cmd = "python3"
      args = ["/path/to/bothouse/integrations/muse-acp/muse_acp.py"]
      display_name = "Muse"
      work_dir = "/path/to/empty-dir"
      [projects.agent.options.env]
        MUSE_BASE_URL = "<GATEWAY_URL>"
        MUSE_API_KEY = "<GATEWAY_KEY>"
        MUSE_SLOT = "<SLOT_NUMBER>"

  [[projects.platforms]]
    type = "discord"
    [projects.platforms.options]
      token = "<BOT_TOKEN>"
      allow_from = "<YOUR_USER_ID>"
      share_session_in_channel = true

  [projects.display]
    thinking_messages = false
    tool_messages = false
```

| 环境变量 | 必填 | 作用 |
|---|---|---|
| `MUSE_BASE_URL` | 是 | 网关地址。直连，不走系统代理 |
| `MUSE_API_KEY` | 是 | 网关密钥，作 Bearer 发出 |
| `MUSE_SLOT` | 是 | 用哪个号位，整数 |
| `MUSE_NAME` | 否 | 入群说明里的名字，默认 `Muse` |
| `MUSE_PREFACE` | 否 | 整段替换入群说明；每条新对话只带一次 |

`share_session_in_channel = true` 让一个频道共用一条 Muse 对话。重启 bothouse 会接着聊，`/new` 开新对话。

## 发出去的是什么

@ 它的消息、桥附的上下文和图片都会经网关发给 Muse。样例没开 `gate_url` 和 `group_reply_all`，只在被 @ 时回；打开它们会多发内容出去，先想清楚。

## 网关接口约定

所有请求带 `Authorization: Bearer <MUSE_API_KEY>`，JSON 收发。只列外壳用到的字段。

| 接口 | 用途 | 字段 |
|---|---|---|
| `GET /health` | 看号位忙不忙 | `slots[]`：`slot`、`busy`、`active_task_object`（如 `chat`，名字含 `video` / `image` 的当作生视频 / 生图）。`slots` 必须含 `MUSE_SLOT` |
| `GET /v1/threads` | 看这条对话聊过没有 | `threads`：以 `session_key` 为键的对象 |
| `POST /v1/chat/completions` | 发消息 | 见下 |

请求：

```json
{"model": "muse-chat", "slot": 1, "session_key": "muse-acp-…", "new_thread": true,
 "messages": [{"role": "user", "content": "…"}]}
```

- `slot`：必须由这个号位答。响应里的 `slot` 不一致，外壳按出错处理，不把回答发出去。
- `session_key`：同一个值接着同一条 Muse 对话；网关要自己存这层对应，重启不丢。
- `new_thread`：`session_key` 不在 `/v1/threads` 里时为 `true`，网关新开对话。
- 有图片时 `content` 是 OpenAI 写法的数组，图片为 `image_url` 的 data URL。
- 号位忙时网关排队，答完才返回；外壳最多等一小时。

响应：`{"slot": 1, "choices": [{"message": {"content": "…"}}]}`。出错用非 2xx，外壳把状态码和 `{"detail": {"error": {"message": "…"}}}` 里的 message 交给桥。桥按它处理报错的通用规则办：像 502 会当上游临时故障自动重发，连着失败才在群里提示，不一定原样显示 message。

## 限制

- 固定一个号位，不自动换号：对话存在各自账号里，换号接不上。改 `MUSE_SLOT` 后在已聊过的频道发 `/new`。
- 回答一次给完，不流式；`/stop` 只停止等待，网关里已经发出的那条仍会跑完。
- Muse 在这里只聊天和看图，不能跑命令、改文件。

## 测试

```sh
cd integrations/muse-acp && python3 -B -m unittest -v test_muse_acp
```

测试在本机随机端口起假网关，不碰真账号。
