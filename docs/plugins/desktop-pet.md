# 桌面桌宠：`bothouse pet`

桌宠不只在插件页里播，也能单独待在桌面上。桌宠是 bothouse 自带的一份（`plugins/desktop-pet`），fork 自 [dsh-pet](https://github.com/PC2005-cloud/dsh-pet)（MIT）：透明、置顶、点穿空白处、可拖动的小窗和托盘照上游，右键菜单接 bothouse。fork 的改动、上游基线提交和同步方法见 `plugins/desktop-pet/BOTHOUSE.md`。

```sh
bothouse pet start    # 起桌宠（第一次用 npm 装本版本发布页上的 bothouse-pet.tgz 到数据目录 pet/app，再自动下载 Electron）
bothouse pet status   # 是否在跑、端口、日志位置
bothouse pet stop     # 关掉
```

右键桌宠，选择「菜单语言…」可直接打开语言选择器。保存后，托盘、右键菜单和基本提示会切换语言，刷新独立设置页后也会使用所选语言。「跟随系统」在 Electron 中使用桌面系统语言，在网页中使用浏览器首选语言。中文环境用中文，其他语言环境用英文。也可在 `main-config.jsonc` 顶层设置 `"locale": "en"`、`"locale": "zh"` 或 `"locale": "system"`。

- 只有在插件页（或 `PUT /api/v1/plugins/role-bindings`）把角色绑到 `dsh-pet` 并打开开关的角色才驱动桌宠，绑定变了 2 秒内生效；没绑定就一直待机。
- The pet uses its thinking animation for web research, its working animation for file edits and commands, and its waiting animation for questions or approvals that require a response. The status label follows the pet's language setting. Each bound role drives its own pet. Final replies appear in speech bubbles via `POST /broadcast`.
- 写接口用 dsh-pet 写给本机启动器的令牌（`$DSH_HOME/dsh-pet/standalone-runtime.json`）；停止走 dsh-pet 自己的 `POST /shutdown`。
- 右键菜单在 bothouse 管理页可用时显示「打开 bothouse 管理页」，否则独立模式显示「打开桌宠设置」。「查看余额」看 bothouse 今天、本月的用量。「待办事项」列任务板上没收口的活（只读）。「碎碎念」随机说一句绑定角色这次启动后说过的话。「对话」在绑定角色的独立桌面会话中收发消息，首次发送会创建会话，后续按项目平时的会话设置续接。项目设置了 `reset_on_idle_mins` 时，达到空闲时限后的第一条消息会自动开新会话。「配图」配上角色说过的一句。睡觉、动作、显示位置、重载配置和回到初始位置沿用上游行为。
- 需要本机有 Node.js 22.12+（npm）且管理页已开（`bothouse web` 会打开它）。本地调试用 `BOTHOUSE_PET_DIR` 指向编好的 `plugins/desktop-pet`，或用 `BOTHOUSE_PET_PACKAGE` 指定别的包。桌宠外观、大小、动画沿用 dsh-pet 自己的配置（`$DSH_HOME/dsh-pet/main-config.jsonc`，默认 `~/.dsh`）。

在对话框输入 `/new` 可开启新的桌面会话，包括后端支持的上下文交接。消息走普通聊天入口，支持排队、聊天命令和文字审批。桌宠在收到回复或审批提示时弹出气泡。桌宠对话的桥接错误会跟随菜单语言显示。设置页读取当前桌面会话的历史，删除显示记录不会改变模型上下文。旧版桌宠记录保留在原来的记忆文件里。

## Twitch livestream chat

Add a Twitch platform to the project for the role that should answer viewers. Bind that role to a pet as described above. Use a Twitch application client ID and a user access token with the `user:read:chat` scope. The `user_id` belongs to the token owner, and `broadcaster_id` identifies the channel to listen to. [Twitch authentication guide](https://dev.twitch.tv/docs/chat/authenticating/)

Set `TWITCH_ACCESS_TOKEN` in the bridge process environment, then add the platform to the role's `config.toml` project.

~~~toml
[[projects.platforms]]
type = "twitch"

[projects.platforms.options]
client_id = "your-twitch-client-id"
broadcaster_id = "123456"
user_id = "654321"
blocked_terms = ["example blocked phrase"]
~~~

After the bridge starts the adapter, a viewer can send a line in that Twitch channel. Chat uses the `twitch:<broadcaster_id>` session within the selected role. Viewer messages arrive as guest chat, and the pet displays replies as speech bubbles. If Twitch rejects an expired token, update the token and restart the bridge.

Each room can hold 32 pending entries. Ordinary chat has a five-second viewer cooldown. Matching pending messages from the same viewer merge for two seconds, and Bits cheers and gift subscriptions take priority.
