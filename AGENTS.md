# 共栖 · Agent 协作入口

> 用户只是要把 bothouse 装好、接上 Discord / 飞书（不是改代码）：直接看文末「用户说「配 Discord / 飞书」」一节。
> 用户要装进 DSH、在 DSH 频道里 @ 成员：直接看「用户说「装进 DSH」」一节，两条命令就完。

先读 README.md 与 CONTRIBUTING.md；目标/验收读 docs/GOALS.md，模块边界读 docs/ARCHITECTURE.md。开始前核对分支、HEAD、差异和对应 Issue/PR。

涉及 `next/` 个人助手预览时，先读 [按用户结果推进开发](next/docs/agent-workflow.md)。拆任务前明确用户能拿到什么，验收时换一种说法核对实际结果。连续修补同类特例时先重查设计。

接续 Next 先读[跨机接续记录](next/docs/continuity.md)，按当前版本重放最近的验收入口。每阶段只补目标、取舍、可复验证据和限制。原始动机见 [12 月 18 日开发复盘](next/docs/2026-12-18-development-review.md)。

- 中文沟通，从目标、输入、输出、反馈判断方案；目标不清先讨论，目标清晰就选择最短可验证步骤。
- 新工作使用 CONTRIBUTING.md 的 Issue→分支→PR→验证流程。桥接实现还须读 bridge/AGENTS.md；新项目流程以根目录规范为准，上游历史说明保留在 bridge/。
- 默认自己完成任务。仅当前真人明确授权时按 skills/project-subagents/SKILL.md 派工；同一文件同一时间一名写者。使用独立 worktree 隔离并行写入，保护未提交工作。
- 当前生产仍在旧目录。开发构建不是部署；操作运行配置、进程或真实频道前核对用户授权与唯一操作人，凭据和完整对话不得入库。
- **发布只从 main 出**：部署的二进制必须由 main 上某个提交构建（版本号写该提交）。修复先走 PR 合进 main 再部署；不要在旧线上基线上单独回移补丁另开 release 分支，否则主线和线上会再次分叉（2026-10-21 曾分叉 29 个提交，靠整支合并才对齐）。紧急热修也先合 main，部署后在 PR/Issue 里写明所用 main 提交。
- 验收要求、测试沙箱和每晚追加的教训见 [docs/code-standards.md](docs/code-standards.md)，提交 PR 前按它自查。
- **代码风格，不写过度防御**：
  - 来路不明的值只在接收它的入口（handler、配置加载、外部输入解析）校验一次，往里传类型确定的值；构造函数、内部类型、上游已经保证的，内部不再重复判断同一件事（如重复的 nil 检查、重复的参数校验）。
  - 只用一次的逻辑不提前抽成函数，直接写在调用处；除非会复用、包住的是真正复杂的边界，或单独起名能让调用处更好读。
  - 为推测性的、几乎不会发生的竞态或安全边界加复杂度（额外的锁、重试、兜底分支）之前，先写清会出什么事、概率多大、要多付多少复杂度，取得同意再写；不为理论上的健壮性悄悄扩大范围。
  - 少用 `recover`；`if err != nil` 时带上下文返回（`fmt.Errorf("...: %w", err)`），不吞 error，不层层重复兜底同一个错误。
- 修复行为须有能复现原问题的回归验证；如实报告失败/跳过。初始导入的已知 Go 基线失败见 docs/GO_TEST_BASELINE.md，不据此放宽后续变更的验收。
- 用法变化更新 README，边界变化更新架构。任务进度以 Issue/PR 为准，不复制多份待办。
- 禁止批量、递归、通配符删除及删除目录，禁止 sudo 删除。普通文件只能逐个明确路径，先说明完整路径并确认其为普通文件；需要清空目录时交由用户手动操作。

## 最快路径（原 README 安装节里写给 agent 的部分）

README 只留一句「让 AI 帮你装」，命令和输出判读挪到这里；细节以下面各节为准。

**让 AI 帮你配。** 把仓库链接丢给 Claude Code、Codex、DSH 等任一 CLI，说「帮我装好 bothouse 接上 Discord」；它会问你要机器人 token、服务器 ID，频道 ID 可选。给 AI：不用开浏览器，下面三步就是全部（细节和每种报错见 [AGENTS.md](#用户说配-discord--飞书把这个配好接上-discord)）：

```sh
curl -fsSL https://raw.githubusercontent.com/zuiho-kai/bothouse/main/install.sh | sh
~/.local/bin/bothouse module add discord --token "$(cat <token 文件>)" --guild <服务器 ID> --channel <频道 ID>
~/.local/bin/bothouse daemon install   # 这条要在你的沙箱外跑，见下
```

**这三条都要联网、最后一条还要起常驻服务：在你的沙箱外跑**（Codex 申请提权 `require_escalated`，Claude Code 用 `dangerouslyDisableSandbox`）；做不到就把命令给用户，请他在自己新开的终端里跑。不要在沙箱里 `nohup` 或 `Start-Process` 起 bothouse：沙箱断网、不让装软件，它会打印原因并退出（退出码 4）。

`module add` 输出 JSON：`ok: true` 就是存好了；`needs_user_action: true` 时把每条 `blocking` 警告的 `message`、`fix` 原样告诉用户。日志出现 `discord: connected` 就完成，请用户在频道里 @ 机器人试一句。机器人不理自己发的消息，别用它自己的 token 发消息自测。

**装进 DSH（桌面版或网页版），在 DSH 频道里 @ 成员。** 说「帮我把 bothouse 装进 DSH」就行，不用 token、不用开浏览器、不用起 bothouse 服务。给 AI：两条命令就是全部（见 [AGENTS.md](#用户说装进-dsh在-dsh-频道里--成员)）：

```sh
curl -fsSL https://raw.githubusercontent.com/zuiho-kai/bothouse/main/install.sh | sh
~/.local/bin/bothouse module add dsh --lang zh
```

输出 `ok: true` 就装完了，把 `next_steps` 原样告诉用户。没装 Node 也行，借用桌面版自带的；桌面版开着会自动加载，频道里自带一个成员「鲸鱼娘」。不要重启桌面版（你可能就跑在它里面），也不用自己发消息测试。

<details>
<summary>English (moved from README.md)</summary>

**Let an AI agent set it up.** Give Claude Code, Codex, DSH or any agent CLI this repo link and say "install bothouse and connect it to Discord"; it needs a bot token, the server ID and (optional) a channel ID from you. Agents: no browser needed, these three steps are the whole job (details and every error code in [AGENTS.md](#用户说配-discord--飞书把这个配好接上-discord)):

```sh
curl -fsSL https://raw.githubusercontent.com/zuiho-kai/bothouse/main/install.sh | sh
~/.local/bin/bothouse module add discord --token "$(cat <token file>)" --guild <server ID> --channel <channel ID>
~/.local/bin/bothouse daemon install   # run this outside your sandbox, see below
```

**All three need the network and the last one starts a service: run them outside your sandbox** (Codex: request escalated permissions, `require_escalated`; Claude Code: `dangerouslyDisableSandbox`); if you cannot, give the user the command to run in a new terminal of their own. Do not `nohup` or `Start-Process` bothouse inside the sandbox: no network, no installs there, so it prints why and exits (code 4).

`module add` prints JSON: `ok: true` means saved; with `needs_user_action: true`, pass every `blocking` warning's `message` and `fix` to the user. Done when the log shows `discord: connected`; then ask the user to @ the bot in the channel. A bot ignores its own messages, so do not try to test it with its own token.

**Put it into DSH (desktop app or web) and @ members in a DSH channel.** Say "install bothouse into DSH": no token, no browser, no bothouse service. Agents: these two commands are the whole job (see [AGENTS.md](#用户说装进-dsh在-dsh-频道里--成员)):

```sh
curl -fsSL https://raw.githubusercontent.com/zuiho-kai/bothouse/main/install.sh | sh
~/.local/bin/bothouse module add dsh --lang en
```

`ok: true` means done; pass `next_steps` to the user as is. No Node needed: the desktop app's bundled one is used, the open app loads the plugin by itself, and the channel starts with one member, 鲸鱼娘. Do not restart the desktop app (you may be running inside it) and do not test the channel yourself.

</details>

## 用户说「配 Discord / 飞书」「把这个配好接上 Discord」

这是给用户本机装好、配好 bothouse，不是改代码，不用走 Issue→PR。只有一条路：装 → `setup apply` → 确认上线。
**不用 clone 仓库、不用读别的文档**：本节就是全部步骤；用户已给 token 和服务器 ID 时最快路径是 `install.sh` → `bothouse module add discord --token … --guild … --channel …` → `bothouse daemon install`，看到 `discord: connected` 就收工。

1. **装**：`command -v bothouse && bothouse setup --help` 能出 `setup apply` 就跳过。否则
   `curl -fsSL https://raw.githubusercontent.com/zuiho-kai/bothouse/main/install.sh | sh`，装到 `~/.local/bin`。不要自己编，不要 npm/brew 装（那是没有 setup 的上游版）。
   Windows（PowerShell）用
   `irm https://raw.githubusercontent.com/zuiho-kai/bothouse/main/install.ps1 | iex`，装到 `%USERPROFILE%\.local\bin` 并加进用户 PATH；下面的命令在 PowerShell 里照样用。
2. **一次问齐**（只问这几项，其余都有默认值）：
   - 每个机器人的 **token**（一个 token = 一个角色）。还没有就让用户去 <https://discord.com/developers/applications> → New Application → Bot → Reset Token，并在同一页打开 **Message Content Intent**（再开 **Server Members Intent**，新人进群主角色才会被叫醒去接待）。
   - **服务器 ID**，可选再给**默认频道 ID**。拿法：Discord 设置 → 高级 → 打开「开发者模式」，右键服务器图标「复制服务器 ID」、右键频道「复制频道 ID」。
   - 每个角色用本机哪个 CLI：先跑 `bothouse setup clis` 把已装、已登录的列给用户选；用户不在乎就不填（默认第一个已登录的）。
     `login` 都不是 `logged_in`（或列表是空的，stderr 会说怎么办）时，先让用户在这台机器上登录（`claude auth login` / `codex login` / `gemini` / `opencode auth login`）或给角色配第三方 API（`provider`，见 `bothouse setup matrix`）；
     不登录也能存配置，但结果里会有阻塞的 `agent_not_logged_in`，机器人答不出话。
   - **机器人用什么语言回**：问用户，写 `"language": "<代码>"`（`zh`、`zh-TW`、`en`、`ja`、`ko`… 原样写进人设）。不问时按本机 locale（`LANG`），服务器常是 en_US，所以最好问；
     结果里每个角色的 `reply_language` / `reply_language_from` 写着选了什么、从哪来，另有一条 `reply_language_default` 提醒。要改：在 role 里加 `"reply_language": "<代码>"` 再跑一次（已配好的机器人只改人设里回复语言那一行），或直接改 `persona_file` 里 `<!-- conest:reply-language -->` 下面那一行。
   - **群聊参与方式**：新装默认（和网页向导一致）在安装请求里加 `"gate": {"enabled": true, "mode": "addressed"}`：群聊需 @（Discord 也可回复该角色，自建平台也可开头叫名字），不用装模型。用户要让没点名的话也有人接时才用 `"mode": "smart"`，并配 jev：推荐我们在用的 `{"base_url": "http://127.0.0.1:9941/v1", "model": "mlx-community/Qwen3.5-4B-MLX-4bit"}`（Apple 芯片 Mac，先 `uv tool install mlx-lm`，再 `mlx_lm.server --model mlx-community/Qwen3.5-4B-MLX-4bit --host 127.0.0.1 --port 9941`）。添加角色省略 gate 会保留已保存选择。「关闭分流」会沿用各机器人设置，不能当成安静模式。具体成本见 docs/connect-discord-feishu.md 第 5 节。
   - 不用问：jev（只有 smart 用；不填也能跑，没点名的话由主角色回）、人设（可选，`bothouse setup personas` 有示例）、主角色（默认第一个）、`allow_from`（给了服务器默认 = `*`，服务器里的人都能指挥，私信和管理命令仍只认机器人所有者；用户只想自己用时填他的 Discord 用户 ID）。
   - 飞书：`"platform": "feishu"`，先让用户跑 `bothouse feishu setup` 扫码拿 app_id/app_secret，一次只接一个机器人。
3. **执行**：字段说明看 `bothouse setup apply -h`。把请求写进权限 600 的临时文件（token 不打印、不进日志、不进仓库），
   先 `bothouse setup apply --json <文件> --dry-run`（不写任何文件），再去掉 `--dry-run` 跑。最小请求：
   `{"discord": {"guild_id": "<服务器 ID>", "channel_id": "<频道 ID>"}, "roles": [{"token": "<token>"}]}`。
4. **确认上线**：看输出 JSON，不只看退出码。`ok: true` 才算好。`needs_user_action: true` 时把 `warnings` 里 `blocking: true` 每条的 `message`、`fix`、`url`
   原样告诉用户（Intent 没开 / 机器人没进服务器 / 没查到所有者要用户给自己的 Discord 用户 ID / CLI 没登录 / token 无效要重置，要用户点链接或回话），用户做完不用重跑，重启即可（token 无效时什么都没写，换新 token 重跑）。
   同一个 token 只能有一个 bothouse 在线：用户说这个机器人已经在别的电脑或别的进程上跑着时，两边会抢消息、各回一遍，先停掉旧的。用户没说就不用自己去翻本机别的进程和配置。
   然后**在后台**启动：`bothouse daemon install`（装成系统服务并立即启动；新安装开机自启默认关闭；重装或升级保留当前设置，要开机自启跑 `bothouse daemon autostart on`（也可在管理面板「设置 → 开机自动启动」中改；Linux 普通用户还要 `sudo loginctl enable-linger <用户名>`）；看日志 `bothouse daemon logs -f`）。**不要在你的 shell 里前台跑 `bothouse`**：它不会退出，会占住终端直到被超时杀掉，机器人跟着下线。
   `daemon install` 和启动 bothouse 都要在你的沙箱外跑（Codex 申请提权 `require_escalated`，Claude Code 用 `dangerouslyDisableSandbox`）。报 `launchctl bootstrap` / `Bootstrap failed`、`systemctl` 失败、operation not permitted，或 bothouse 打印「不在 AI 的沙箱里启动」退出：就是你在沙箱里，不是配置错，换沙箱外重跑同一条；做不到就请用户在自己新开的终端里跑 `bothouse daemon install`。不要在沙箱里 nohup 起它：沙箱断网，起来也连不上平台、装不了命令行（#2373）。
   只想临时试一下用 `nohup bothouse > ~/.bothouse/run.log 2>&1 &`（Windows：`$env:CC_LOG_FILE="$HOME\.bothouse\run.log"; Start-Process bothouse -WindowStyle Hidden; Remove-Item Env:CC_LOG_FILE`，日志在 `$HOME\.bothouse\run.log`）。日志出现 `discord: connected` 后请用户在频道里 @ 机器人试一句，到这里就完成了。
   **别自测回话**：机器人不理自己发的消息，用它的 token 往频道发消息、建 webhook 都测不出来，只会白等；日志里 `engine started with partial readiness … pending=1` 是 CLI 收到第一条消息才启动，正常。
   不要动用户已在运行的 bothouse 进程，除非用户同意。

详细说明：[docs/connect-discord-feishu.md](docs/connect-discord-feishu.md) 第 3 节；人用浏览器向导时直接运行 `bothouse`。

## Set up YouTube Live

Use **Connected apps → YouTube Live** to attach a broadcast to an existing role. The user can enter the YouTube Data API key in the setup form. For terminal setup, run `bothouse secret ask --name youtube-live --desc "YouTube Data API key for livestream chat"` and reference the name with `--api-key-secret youtube-live`. Ask for the role, the broadcast link, and which viewers to admit.

Run `bothouse module add youtube --project <role> --broadcast <link> --allow-from <viewers> --api-key-secret youtube-live --dry-run`. On `ok: true`, repeat without `--dry-run` and restart Bothouse. `youtube.code: waiting_for_stream` means the scheduled broadcast passed validation. [YouTube Live setup guide](docs/platforms/youtube.md)

## 用户说「装进 DSH」「在 DSH 频道里 @ 成员」

DSH 桌面版或网页版用户，**两条命令就是全部**：不用 clone、不用读别的文档、不用 Discord token、不用起 bothouse 服务（频道跑在 DSH 进程里）。

```sh
curl -fsSL https://raw.githubusercontent.com/zuiho-kai/bothouse/main/install.sh | sh
~/.local/bin/bothouse module add dsh --lang zh   # 用户说英文就 --lang en
```

- 输出 JSON 里 `ok: true` 就装完了，把 `next_steps` 原样告诉用户，收工。`ok: false` 时把 `error` 原样告诉用户。
- 没有 Node、pnpm、`dsh` 命令都行：装了桌面版（`/Applications` 或 `~/Applications`）就用它自带的。桌面版开着会自动加载插件，侧栏出现「频道」。
- 只装插件时 #general 里自带一个成员「鲸鱼娘」，用 DSH 当前的模型回话；DSH 还没配模型 Key 时第一句话会出卡片让用户去填。要多个成员、换 CLI 成员，让用户跑 `bothouse` 走网页向导。
- **不要**重启或退出桌面版（你可能就跑在它里面），**不要**自己发消息、读 `~/.conest-collab` 数据库或连调试端口截图来验证，也不用看 web profile、端口和别的进程。

## 用户说「配 QQ」「接上 QQ」

同样是装 → `setup apply` → 确认上线，平台换成 QQ（NapCat / OneBot 11）。不用 Discord token。

1. 让用户先在本机启动 NapCat、登录机器人用的 QQ 号，在 NapCat「网络配置」里开一个 WebSocket 服务器（默认 `ws://127.0.0.1:3001`），记下 token（可空）。
2. 一次问齐：WebSocket 地址、token、**用户自己的 QQ 号**（`allow_from`，必填；`*` = 谁都能指挥，不推荐）、用哪个本机 CLI（`bothouse setup clis`）。
3. 请求 `{"platform": "qq", "qq": {"ws_url": "<地址>", "token": "<token>", "allow_from": "<QQ号>"}, "roles": [{}]}`，照上一节第 3、4 步先 `--dry-run`（会真连一次 NapCat 测试）再正式跑、看 `ok`。`qq.code` 是 `unreachable` / `unauthorized` 时把 `qq.message` 和 `qq.fix` 告诉用户。
4. 启动后日志出现 `qq: logged in` 就是连上了，让用户在 QQ 里私聊或在群里 @ 机器人试一句。

详细说明：[docs/platforms/qq.md](docs/platforms/qq.md)。已经配了别的平台再加 QQ：同一请求加 `"append_only": true`，已有角色不动。

## 用户说「接自建平台」「要一个像 Grok 那样打开就聊的」

也是装 → `setup apply` → 确认上线，只是平台换成自建平台（cloud_web，role-household 的 hub）。不用 Discord token。

1. `bothouse setup hub`：`running: true` 且 `token_known: true` 就跳到第 3 步。没在跑且 `can_start: true` 时跑 `bothouse setup hub start`
   （在本机 127.0.0.1 起一个，第一次约半分钟）；`missing: "uv"` 时先让用户装 uv（<https://docs.astral.sh/uv/getting-started/installation/>）。
   用户要连别人的平台：问地址和机器人 token。
2. 问每个角色叫什么名字（平台里显示的名字），用哪个本机 CLI（`bothouse setup clis`，不在乎就不填）。已有的 Discord 机器人也要进平台：用 `reuse_project`，Discord 设置不动。
3. 请求 `{"platform": "cloud_web", "roles": [{"name": "<名字>"}]}`（连别人的平台再加 `"cloud_web": {"url": "<地址>", "token": "<token>"}`），
   照上一节第 3、4 步先 `--dry-run` 再正式跑、看 `ok`。`cloud_web.code` 是 `unauthorized` / `not_found` / `unreachable` 时把 `message` 和 `fix` 告诉用户。
4. 启动后日志出现 `cloud_web: websocket connected` 就是连上了；把 `bothouse setup hub` 输出里的 `open_url`（本机平台，含登录口令）给用户打开，让用户在频道里发「@名字 你好」。

详细说明：[docs/connect-discord-feishu.md](docs/connect-discord-feishu.md) 第 7 节。

## 不用向导加一个平台：`bothouse module add`（每个平台一条命令）

给 AI 用：不提问、不读 stdin。每个平台自己的参数，内部就是 `setup apply`（追加模式，已有角色不动），成功时打印同一个结果 JSON。
先加 `--dry-run`（不写任何文件，QQ 照样会真连一次 NapCat 测试），`ok: true` 再去掉它正式跑，然后重启 bothouse。
缺参数时打印 `missing` 列表（含 `--flag` 和该填什么）、`ok: false`、退出码 1，什么都不写。

```sh
# QQ：NapCat / OneBot 11；allow_from 必填（你自己的 QQ 号，* = 谁都能指挥）
bothouse module add qq --ws-url ws://127.0.0.1:3001 --token '<NapCat token，没有就不写>' --allow-from <你的QQ号>

# Discord：token 和服务器 ID 必填，频道和 allow_from 可省（allow_from 给了服务器默认 = *，只想自己用就填自己的 Discord 用户 ID）
bothouse module add discord --token '<bot token>' --guild <服务器ID> --channel <频道ID> --allow-from <Discord用户ID>

# 飞书 / Lark：先 bothouse feishu setup 扫码拿到
bothouse module add feishu --app-id <app_id> --app-secret <app_secret>

# 自建平台：url/token 省掉时用本机向导启动的那个 hub；名字是它在平台里显示的名字
bothouse module add cloud_web --url <地址> --token '<机器人 token>' --name <名字>

# Twitch：为已有角色接入直播聊天；浏览器授权或使用由 secret ask 保存的用户 token 名称
bothouse module add twitch --project <角色项目名> --client-id <应用ID> --channel <频道名> --access-token-name <密钥名称> --dry-run

# DSH：安装或恢复 web profile 插件，JSON 输出；可先加 --dry-run 只检查
bothouse module add dsh
```

`--lang zh|en|ja|…` 指定机器人回复语言。已经配好的平台改参数用网页向导或 `setup apply`（`module add` 只追加，不改已有角色）；
不带参数仍然是把 `module disable` 停用的平台重新打开。
