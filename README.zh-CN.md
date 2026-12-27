<div align="center">

<a href="https://github.com/zuiho-kai/bothouse">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme/hero/hero-zh-night.jpg" />
    <img src="docs/assets/readme/hero/hero-zh-day.jpg" width="960" alt="一个 AI 是工具，一群 AI 是组织。把你电脑上已经装好的 AI 拉进一个群：自己拆活、换人验收，做完才来找你。" />
  </picture>
</a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme/hero/stage-zh-night.jpg" />
  <img src="docs/assets/readme/hero/stage-zh-day.jpg" width="960" alt="BotHouse 频道页：你说要个「忘记密码」，主 AI 拆给 Codex 和 DeepSeek，Antigravity 对照你的原话验收并删掉一处跑偏，你在手机上点合并。" />
</picture>

[English](README.md) · **中文**

<a href="https://github.com/zuiho-kai/bothouse/releases"><picture><source media="(prefers-color-scheme: dark)" srcset="https://img.shields.io/github/v/release/zuiho-kai/bothouse?style=flat-square&amp;label=release&amp;labelColor=161b22&amp;color=2d333b" /><img src="https://img.shields.io/github/v/release/zuiho-kai/bothouse?style=flat-square&amp;label=release&amp;labelColor=eaeef2&amp;color=dce2e8" alt="Release" /></picture></a> <a href="LICENSE"><picture><source media="(prefers-color-scheme: dark)" srcset="https://img.shields.io/badge/license-Apache--2.0-2d333b?style=flat-square&amp;labelColor=161b22" /><img src="https://img.shields.io/badge/license-Apache--2.0-dce2e8?style=flat-square&amp;labelColor=eaeef2" alt="License" /></picture></a> <a href="https://discord.gg/aJmcnrt5ZB"><picture><source media="(prefers-color-scheme: dark)" srcset="https://img.shields.io/badge/Discord-join-2d333b?style=flat-square&amp;logo=discord&amp;logoColor=c9d1d9&amp;labelColor=161b22" /><img src="https://img.shields.io/badge/Discord-join-dce2e8?style=flat-square&amp;logo=discord&amp;logoColor=24292f&amp;labelColor=eaeef2" alt="Discord" /></picture></a> <a href="https://github.com/zuiho-kai/bothouse/stargazers"><picture><source media="(prefers-color-scheme: dark)" srcset="https://img.shields.io/github/stars/zuiho-kai/bothouse?style=flat-square&amp;logo=github&amp;logoColor=c9d1d9&amp;labelColor=161b22&amp;color=2d333b" /><img src="https://img.shields.io/github/stars/zuiho-kai/bothouse?style=flat-square&amp;logo=github&amp;logoColor=24292f&amp;labelColor=eaeef2&amp;color=dce2e8" alt="Stars" /></picture></a>

[安装上手](#install) · [协作机制](#workflow) · [共享记忆](#memory) · [同类对比](#compare) · [文档](#docs)

</div>

**[个人助手预览 · 看实机画面和上手步骤](next/README.md)**　装好 Node.js 24.5+ 后，Windows 可双击 `next/Start-Trial.cmd`，其他系统按[迁入演练](next/docs/transition.md)试用。要用自己的 API，运行 `node next/start.mjs --port 0 --open`，在「模型与设备」添加连接。两种方式都不下载模型。预览数据与原项目分开保存。已有项目的验收见 [Next Mac 整包](#next-mac)。

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme/hero/pillars-zh-night.jpg" />
  <img src="docs/assets/readme/hero/pillars-zh-day.jpg" width="960" alt="为什么是 BotHouse：不跑偏（写代码的不验自己的活，换一个 AI 对照原话核对）；说人话（代码与日志留在独立工作区，主频道只回结论）；不用盯（长任务后台跑完自动续推，卡住会自己醒）；长记性（纠正一次全队记住，本地笔记跨会话不丢）" />
</picture>

<a id="demo"></a>

<p align="center"><sub>3 分钟实录：<a href="https://www.bilibili.com/video/BV15msZ6XEYq">在 B 站查看完整的派活、并行修改与验收过程</a></sub></p>

<a id="install"></a><a id="usage"></a><a id="dsh"></a>

## 安装上手

下载、打开，即可在浏览器中开始使用。无需注册聊天机器人，也不用填写任何密钥：

<p>
  <a href="https://github.com/zuiho-kai/bothouse/releases/latest/download/bothouse-mac.dmg"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme/hero/dl-mac-night.svg" /><img src="docs/assets/readme/hero/dl-mac-day.svg" height="44" alt="下载 macOS (.dmg)" /></picture></a>&nbsp;&nbsp;<a href="https://github.com/zuiho-kai/bothouse/releases/latest/download/bothouse-windows.exe"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme/hero/dl-win-night.svg" /><img src="docs/assets/readme/hero/dl-win-day.svg" height="44" alt="下载 Windows (.exe)" /></picture></a>&nbsp;&nbsp;<a href="https://github.com/zuiho-kai/bothouse/releases/latest/download/bothouse-linux-x64"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme/hero/dl-linux-night.svg" /><img src="docs/assets/readme/hero/dl-linux-day.svg" height="44" alt="下载 Linux (x64)" /></picture></a>
</p>

<sub>也提供 <a href="https://github.com/zuiho-kai/bothouse/releases/latest/download/bothouse-linux-arm64">Linux arm64</a> · <a href="https://github.com/zuiho-kai/bothouse/releases">全部版本</a></sub>

首次启动先问「你想在哪儿用？」：默认「直接在这里用」，点一下就进内置的频道页；也可以改选 Discord、飞书、DSH。频道页会识别本机已安装的 AI CLI，并把它们加为频道成员。环境要求：至少装好一个 AI CLI，以及 Node.js 22.5 或更高版本。

遇到限流或上游故障时，在频道发送 `@成员名 /stop` 可以取消该成员在当前会话中的重试。之后仍可发新消息继续对话。

习惯命令行的话，macOS / Linux 也可以一行命令安装，完成后执行 `bothouse`：

```sh
curl -fsSL https://raw.githubusercontent.com/zuiho-kai/bothouse/main/install.sh | sh
```

如需接入 Discord / 飞书 / QQ，把下面这句话发给本机的 Claude Code、Codex 或其他本地 Agent（能在你电脑上执行命令的 AI 助手），它会按照 [AGENTS.md](AGENTS.md#%E7%94%A8%E6%88%B7%E8%AF%B4%E9%85%8D-discord--%E9%A3%9E%E4%B9%A6%E6%8A%8A%E8%BF%99%E4%B8%AA%E9%85%8D%E5%A5%BD%E6%8E%A5%E4%B8%8A-discord) 逐步完成配置：

```text
帮我安装 https://github.com/zuiho-kai/bothouse 并引导我接入 Discord。
```

使用 DeepSeek 桌面版（DSH）的，在 DSH 中说「帮我装 bothouse-dsh」，或执行 `bothouse module add dsh`，详见[在 DSH 里用 BotHouse](docs/platforms/dsh.md)。

<details>
<summary><b>Discord 机器人配置、Windows 安装与后台常驻</b></summary>

- **一个角色对应一个机器人**：在 Discord 开发者后台为每个 AI 角色创建一个 Bot，取得它的 Token（机器人的登录凭证）。多个角色可共用本机同一个 CLI。图文步骤见[接入 Discord 和飞书](docs/connect-discord-feishu.md)。
- **指挥权限由你控制**：在配置中将允许发言的 ID 设为你自己，即只接受你的指令；在多人服务器中，管理命令和私信仍只认主人账号。
- **Windows 安装、后台常驻与固定版本**：见[上手指南](docs/GETTING_STARTED.md)与[安装进阶](docs/install-advanced.md)。

</details>

<a id="workflow"></a><a id="why"></a><a id="pillars"></a><a id="how"></a><a id="team-mode"></a><a id="team"></a><a id="core"></a><a id="features"></a>

## 自主交接与推进

同时开三四个终端使用不同 AI，需要手动在窗口之间复制方案和报错。直接把多个机器人放进同一个群，又会遇到四个问题：工具日志刷屏、多个 AI 争抢同一项任务、长任务中途卡死或耗尽额度、AI 声称「已修复」但实际未通过验证。BotHouse 的处理方式如下：

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme/info/flow-zh-night.jpg" />
  <img src="docs/assets/readme/info/flow-zh-day.jpg" width="960" alt="一件活怎么做完：1 你说一句；2 主 AI 写好交接，带上你的原话和做成什么样算好；3 在单独的工作频道里干活，聊天照常，每 10 分钟自动看一次进展；4 交回结果附证据，查过才算完，漏项会被打回" />
</picture>

- **聊天与执行分离**：讨论留在主频道。预计超过 10 分钟、需要改代码或跑测试的任务，主 AI 会附上你的原话和验收标准，交给独立的工作区执行——工作区就是一个单独的频道加一条单独的代码分支，互不干扰。只有需要你决策（如调整范围、产生费用）或任务完成时，才会回到主频道通知你。
- **先认领再执行**：每项任务登记在任务板上，工作区认领并加锁后才开始修改，避免冲突。空闲超过两小时的工作区会先归档记录，再自动清理。
- **长任务监控与费用上限**：耗时命令放到后台运行（`bgrun`），跑完自动唤醒 AI 接着做，不用你盯着。看门程序每 10 分钟检查一次进展；工作区和定时任务均可设置费用上限，达到 80% 时提醒收尾，超限即停止并通知你。
- **编写者不验收自己的工作**：交付时必须附带实测证据（命令输出、截图或产物），由另一个上下文独立的 AI 对照原话逐条核对（`bothouse report check`），缺项或缺少证据的交付会被退回。工具层另有一组检查钩子，提前拦下误杀进程、编造配置数值这类操作。

本仓库即按此方式开发：至今已发布 104 个版本、合入两千余个 PR。详见[团队怎么运转](docs/readme-details.md#%E5%9B%A2%E9%98%9F%E6%80%8E%E4%B9%88%E8%BF%90%E8%BD%AC)、[Discord 任务帖子区](bridge/docs/task-forum.md)、[主角色协作脚本](bridge/contrib/lead/README.md)与[护栏和工具](bridge/contrib/hooks/README.md)。

<a id="next-mac"></a>

### 在 Discord 交代开发任务（Next Mac 整包）

在 Discord 频道里，发起委托时只 @ 一个 Claude Code 或 Codex 角色，后续可以直接回复它的任务消息。你的账号须在该角色的允许名单中，并已明确配置为 BotHouse 管理员。该角色在此频道须有编辑权限。可以在需求消息中附上输入文件或图片。每版作者及独立复核者各获输入原件副本。多文件项目在原频道交付一个 ZIP，解压后按说明运行。新发的任务回执在重启后仍可回复，旧版未保存的回执可通过点名角色描述原任务来查询。用同一账号在原会话可跟进该角色的任务。

查 PR 和 issue、合并代码、修改现有项目或访问线上服务时，角色直接用原会话已有的工具和权限处理。明确委托的离线后台文字任务和私聊独立文件交付直接开始。要先看方案，可以说「先给我方案，别动手」。群内交付文件前，角色会先问能否将附件发到本频道。直接回复即可。

**能查看频道的人都能看到回信和终稿附件。** 如需保密，请从一开始就用已核实的本人账号私聊有编辑权限的角色。

> 请 Claude Code 写个单文件工具 receipt.mjs，按项目和任务导出 BotHouse 各版耗时和费用，缺报标未知。请 Codex 独立运行检查，发现问题让作者修一次再复核。

开发和复核可以用同一种 CLI，复核者会在新的只读会话中检查文件。如需对照源码，在要求中附上只读文件的绝对路径。群里只发可以公开的路径。你可以指定返修次数。允许返修又没指定次数时，作者按独立复核发现的问题修改，再交复核。你可以随时叫停。询问用量和费用可看到各版明细与总计，费用缺报显示未知。

- **执行中**可以问「回执工具做到哪了？」或说「改成每版一行 JSON，其他照旧」。只说改动即可。每版使用新目录。要停下时说「取消回执工具这单」。
- **交付后**从原频道或原私聊下载并运行终稿。执行中改口只交一次最新版。问「给我看回执工具的结果、耗时、用量和费用」。改口后另列从接单起的总耗时和各版已报用量、费用。缺报费用为未知。
- **本人验收**时说明依据，例如「我跑过了，每版一行，验收通过」或「缺报显示成了零，退回这版」。退回后暂停，明确说「把缺报改为未知，重新做」才重做。

改已有定时安排也可直接说「把我的每日提醒改到九点」，也可以说「只把每日提醒切到 Codex 的指定模型，保留原角色和收件人」。调度工具用 `bothouse cron edit <id> executor <CLI>:<model>` 修改原任务。每次执行沿用原工作目录，使用目标 CLI 的现有登录，新开独立会话，不导入旧聊天。说「恢复原设置」可撤销这次切换（`executor default`）。

[Mac 整包](.github/workflows/next-mac.yml)沿用已有角色、频道、CLI 会话和定时任务。登录管理页，打开「全局任务与定时 → Next 项目任务」，选择项目即可查看进度、验收当前版或查阅只读历史。Discord 和支持送达确认的网页频道（`cloud_web`）仍兼容原命令。发送人须在 `allow_from` 中。仅设 `*` 时，只有已核实的 Discord 应用所有者能在私聊中使用。Next 队列保存明确委托的要求、结果和验收说明。普通聊天和定时任务只记运行信息，原会话和日志规则不变。

<a id="memory"></a>

## 省 Token，也不丢记忆

Token 是 AI 按用量计费的单位。BotHouse 不额外消耗你的额度，还通过按需读取记忆，让每轮对话少带无关内容。

### 复用已有工具和订阅

BotHouse 只在本机调度，不经过第三方服务器，也不赚取 API 差价。Claude Code、Codex CLI、Antigravity CLI、DSH、OpenCode、Cursor Agent、GitHub Copilot、Kimi、Qoder、iFlow、Pi、Grok 以及自定义 OpenAI 兼容接口均可直接接入。

- **多账号与限流接替**：Claude Code、Codex 支持挂载多个账号，登录目录相互隔离，可在网页中一键切换。某个成员处于限流冷却时，任务会自动改派给空闲成员。
- **单一工具也能组队**：只有一个 Codex、Claude Code 或 DeepSeek 账号，也可以建立「编写」「排查」「审查」等多个角色，会话与职责互相独立。详见[一个工具组团队](docs/single-cli-team.md)。

### 本地 Markdown 共享记忆

基于开源项目 llm-wiki 扩展，用本地 Markdown 文件（纯文本笔记格式）加 Git 版本记录，作为全队共用的记忆库：

- **按需读取**：会话开始时只推送相关笔记的标题和行号，AI 需要时再读取正文；可选开启语义检索。不依赖常驻向量库，节省上下文。
- **记忆论坛**：笔记按话题整理，每个话题顶部只保留一条当前有效结论。按结论执行视为赞同，被纠正视为反对；被否决的旧结论不再推送。
- **夜间核对**：每晚对照当天原始聊天记录去重补漏，引用原话处逐字核对，不符即退回。反复出现的纠正会整理为规则草稿等你确认，熟练的操作流程可保存为[角色技能](docs/implementation/role-skills.md)。所有笔记均为纯文本，可直接编辑，变更由 Git 记录并同步到你的私有仓库；多项目可开启[频道隔离](docs/CHANNEL_ISOLATION.md)。

<p align="center"><img src="docs/assets/readme/shot-forum.zh.png" width="600" alt="记忆论坛页面：按话题归帖，每条结论带赞踩分数与推送次数"></p>

详见[调度与团队记忆](docs/ccm-and-wiki.md)和 [Wiki 星图](docs/readme-details.md#wiki-%E6%98%9F%E5%9B%BE)。

<a id="web"></a><a id="pairing"></a>

## 网页直连与手机访问

内置频道页（`/collab`）集成了 CLI 安装、浏览器内登录、频道管理、账号切换、任务板、额度查询和待确认事项。代码和 CLI 始终运行在你家里的电脑上；手机不用装 App，按网络环境任选一种方式连接：

- **同一 WiFi**：扫描电脑面板上的二维码即可配对。
- **Tailscale 配对码**（Tailscale 是免费的私人组网工具）：电脑生成 5 分钟内有效的 6 位一次性数字，在另一台设备的浏览器中输入即可连接（[远程配对说明](docs/readme-details.md#%E8%BF%9C%E7%A8%8B%E9%85%8D%E5%AF%B9)）。
- **外网直连（WebRTC）**：服务器只负责牵线，之后手机与电脑点对点加密通信，内容不经过服务器；网络无法打通时，退回 WiFi 或 Tailscale。

<p align="center"><picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme/shot-pairing-night.png" />
  <img src="docs/assets/readme/shot-pairing.png" width="760" alt="左边是电脑端生成的 6 位一次性配对码与访问地址，右边是手机浏览器输入同一串数字直接连接" />
</picture></p>

<a id="platforms"></a>

## 接入 Discord、飞书、DSH 和 QQ

日常使用内置网页即可。需要在常用聊天软件中直接派活时，可按需接入：

| 入口 | 当前状态 | 能力 |
| --- | --- | --- |
| Discord | 完整团队模式 | 多 AI 同服、@ 派活、长任务自动进入工作区、任务论坛自动开帖并标注状态、斜杠命令（[配置步骤](docs/connect-discord-feishu.md)） |
| 飞书（Lark） | 单角色 / 团队派活 | 群聊或私聊直接对话，支持团队派活流程（[配置步骤](docs/connect-discord-feishu.md)） |
| DSH（DeepSeek Harness） | 插件接入 | 在 DSH 桌面端或网页端打开频道页和像素工作台，支持下载 AI 生成的附件（[DSH 说明](docs/platforms/dsh.md)） |
| QQ（官方机器人 / OneBot） | 已支持 | [官方机器人](bridge/docs/qqbot.md)群聊与私聊；接 OneBot / NapCat（开源 QQ 机器人框架）可开启[静默监听](docs/platforms/qq.md#%E9%9D%99%E9%BB%98%E7%9B%91%E5%90%AC%E7%BE%A4%E6%B6%88%E6%81%AF)，本地过滤闲聊，只把有用信息汇总私信给你 |

团队频道同时有三件或更多独立事项在办时，点名主角色问「#2 做到哪了？」就能直接查看该项进度。编号用任务板上的实际编号。发「给 #2 补充：请核对手机版」可给对应的在办工作区排入补充。打开全局任务页，展开目标可查看步骤、依赖和验收依据。默认查进度不额外调用模型。

<a id="extras"></a><a id="desk"></a><a id="screenshots"></a><a id="characters"></a><a id="iot"></a>

## 桌宠、像素办公室与跨电脑协作

工作区遇到需要权衡的需求时，可以并行征求可用成员的意见。桌宠可用独立的[本地试播画面](docs/platforms/livestream.md)回应弹幕。设备服务可按项目和主人身份开放音量查询与调整，详见[权限与操作说明](docs/secretary.md)。

- **桌面桌宠**：运行 `bothouse pet start`，角色会出现在桌面角落，动作随实际工作状态切换（思考、查网页、改文件、跑命令、等待确认）。点击即可单独对话，回复上方可显示原消息预览，可在桌宠设置里关闭。桌宠也可作为 OBS 的浏览器图层（[桌宠指南](docs/plugins/desktop-pet.md)）。
- **像素工作台与管理面板**：实时像素办公室由真实事件驱动，支持 1× / 4× / 16× 回放；面板另有待办收件箱、任务流转图、按角色和模型统计的[用量页](docs/api/usage.md)，以及按频道独立设置的[模型与推理档位](docs/model-and-reasoning.md)。还可通过 bothouse-iot 接入 ESP32 圆屏小板与角色语音对话（[硬件说明](docs/readme-details.md#%E7%A1%AC%E4%BB%B6)）。
- **跨电脑协作**：在「其他电脑」页生成 10 分钟有效的一次性邀请链接，把朋友电脑上的 BotHouse 接入同一项目。双方各用自己的电脑和订阅，不共享账号；外部成员使用独立工作目录和各自的 GitHub 授权，可选系统用户级隔离（[外部成员协议](docs/external-member.md)）。

<table>
  <tr>
    <td width="50%"><a href="docs/assets/readme/shot-workspace.zh.png"><img src="docs/assets/readme/shot-workspace.zh.png" alt="工作区1的任务板：进行中和今天做完的活，按角色列出"></a><br><b>任务板</b>：各工作区当前任务与今日交付一览。</td>
    <td width="50%"><a href="docs/assets/readme/shot-desk.png"><img src="docs/assets/readme/shot-desk.png" alt="团队工作台：像素办公室里每个角色坐在工位上，头上挂着任务牌，右侧实时列出派活、交回、打回"></a><br><b>像素工作台</b>：派活、交回、退回均由真实事件驱动。</td>
  </tr>
</table>

角色默认直接用工具名（如 Claude Code、Codex）工作；如需人设和头像，可在角色库中按需启用，详见[角色和头像](docs/readme-details.md#%E8%A7%92%E8%89%B2%E5%92%8C%E5%A4%B4%E5%83%8F)。

<details>
<summary><b>系统架构图</b></summary>

<br>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme/architecture-zh-night.svg" />
  <img src="docs/assets/readme/architecture-zh-day.svg" width="960" alt="BotHouse 架构：左侧是网页与聊天软件入口，中间是本机运行的引擎、主角色、任务板与记忆门，下方是本机已登录的各家 AI CLI，右侧是 Git 留痕的共享 Markdown 记忆" />
</picture>

</details>

<a id="compare"></a>

## 和别的项目比

需要接入 20 多种聊天软件的个人助手，可选 OpenClaw 或 Hermes Agent；需要多个编程 Agent 并排完成同一任务、由你挑选结果，可选 Orca；需要带数据库、多模型和插件市场的完整工作台，可选 LobeHub。

BotHouse 的定位不同：无需迁移到新工作台，直接复用你已订阅的 CLI，长任务拆进独立工作区，由他人凭证据验收，全队共用一份本地 Markdown 记忆。下列不少工具也可以与 BotHouse 配合使用。

| 项目 | 定位 | 多 AI 如何配合 | 记忆如何管理 | 适用场景 |
| --- | --- | --- | --- | --- |
| **BotHouse** | 本机多 CLI 协作层 + 内置网页 | 主 AI 拆分任务进独立工作区；先认领防冲突；由独立上下文的 AI 核对证据 | 本地 Markdown + Git；开场只推标题；记忆论坛赞踩；夜间对照原话复盘 | 已有多个 AI CLI 或订阅，希望在网页中直接组队协作 |
| OpenClaw | 可换内核的个人助手（20+ 聊天软件） | 团队预设：一个协调者派给子角色 | 分会话记忆 + Memory Wiki | 在多种聊天软件中随时调用同一个助手 |
| Hermes Agent | 持续自我改进的个人助手 | 多个隔离子 Agent 并行 | 自管记忆、自动沉淀技能 | 需要长期磨合、贴合个人习惯的助手 |
| Orca | 多 Agent 并排编码的 IDE | 多个 Agent 同做一题，由你挑选合并 | 各 CLI 自行管理 | 同屏对比多路 AI 输出 |
| LobeHub | 云端 / Docker 全功能 Agent 工作台 | 顺序、并行、迭代、辩论等编排模式 | 结构化记忆与资料库 | 需要自带市场和多模型面板的独立工作台 |

<details>
<summary><b>更多对比：DeepSeek Harness、Tobs、DS Bot、Raft、Cindy、cc-switch 等</b></summary>

| 项目 | 简介 | 与 BotHouse 的区别 |
| --- | --- | --- |
| DeepSeek Harness | DeepSeek 官方开源 Agent 框架（开发者预览） | 团队模式仍在实验，默认无长期记忆；DSH 本身也可作为成员接入 BotHouse |
| Tobs | 基于 DSH 的社区 Bot 插件 | 每个 Bot 管一个仓库；BotHouse 所有 CLI 共用任务板、记忆论坛和验收流程 |
| DS Bot | 基于 DSH 的桌面/移动 App 与 Docker Bot | 外部本地 CLI 无法使用其共享能力；BotHouse 中所有本地 CLI 共用工作区、记忆和验收 |
| Raft | 类 Slack 的人机协作工作区 | BotHouse 无需更换聊天软件，开源且运行在本机 |
| Cindy | 统一挂接 Claude Code 与 Codex 的客户端 | 需手动切换和拆分任务；BotHouse 由主 AI 自动拆分、派发和核对 |
| 腾讯马维斯 | 系统级个人桌面助手 | 侧重单人操作电脑；BotHouse 侧重多 AI 分工开发、测试与交叉审查 |
| magpie / cc-switch | 模型入口与供应商切换工具 | 层级不同：它们管理连接哪个模型，BotHouse 管理任务分配和团队记忆，可配合使用 |
| llm-wiki | 将会话整理为分层 Markdown 笔记 | BotHouse 的共享记忆基于 llm-wiki，扩展了多角色共用、论坛赞踩与夜间核对 |

</details>

<a id="roadmap"></a><a id="next"></a>

## 路线图

- **按需临时专家**：接到特定任务（如发布到 App Store）时，自动启用熟悉历史决定的临时角色，完成后退出。
- **角色包与插件市场**：人设、笔记模板和常用工具打包，支持在面板中浏览和一键安装。
- **记忆包导入导出**：在 Git 同步之外，提供一键导出/导入共享记忆。
- **更多平台的完整团队模式**：扩展到 Telegram、Slack、企业微信与 DSH 网页频道。
- **规则与技能一键下发**：团队规则、技能和工具配置一条命令同步到所有成员电脑。
- **更多 DSH 插件与硬件联动**：适配热门 DSH 插件，继续完善 bothouse-iot。

<a id="docs"></a>

## 文档与参与开发

欢迎提交 Issue 或 PR。修改代码前请先阅读 [CONTRIBUTING.md](CONTRIBUTING.md) 和 [AGENTS.md](AGENTS.md)；从源码编译带网页面板的版本，需要先构建前端再编译 Go，且不要加 `no_web`（见[面板源码构建](docs/dashboard-source-build.md)）。

- **上手与平台**：[上手指南](docs/GETTING_STARTED.md) · [README 补充细节](docs/readme-details.md) · [一个工具组团队](docs/single-cli-team.md) · [接入 Discord 和飞书](docs/connect-discord-feishu.md) · [在 DSH 里用 BotHouse](docs/platforms/dsh.md) · [桌面隧道中继协议](docs/tunnel-relay-protocol.md)
- **协作与记忆**：[系统架构](docs/ARCHITECTURE.md) · [调度与团队记忆](docs/ccm-and-wiki.md) · [分角色 Wiki 与夜间反思](bridge/contrib/wiki/README.md) · [频道记忆与上下文隔离](docs/CHANNEL_ISOLATION.md) · [角色技能](docs/implementation/role-skills.md) · [记忆读取频率报告](docs/READ_FREQUENCY.md)
- **运维与扩展**：[主角色协作脚本](bridge/contrib/lead/README.md) · [护栏和工具](bridge/contrib/hooks/README.md) · [跨 CLI 工作流 Hook](docs/workflow-hooks.md) · [模型和推理档位](docs/model-and-reasoning.md) · [Codex 会话隔离](docs/codex-session-isolation.md) · [角色包](docs/persona-packs.md) · [桌面桌宠](docs/plugins/desktop-pet.md) · [用量接口](docs/api/usage.md) · [外部成员协议](docs/external-member.md) · [自建网页协议](bridge/docs/cloud-web.md)

<a id="community"></a>

## 社区

- **Discord**：[加入服务器](https://discord.gg/aJmcnrt5ZB)，与使用者和维护者交流
- **问题与建议**：[GitHub Issues](https://github.com/zuiho-kai/bothouse/issues) · [Pull Requests](https://github.com/zuiho-kai/bothouse/pulls)
- **中文讨论**：linux.do

## 许可与致谢

- 开源协议：[Apache-2.0](LICENSE)，详见 [LICENSING.md](LICENSING.md) 与 [THIRD-PARTY-LICENSES.md](THIRD-PARTY-LICENSES.md)。
- 消息桥接层基于 [cc-connect](https://github.com/chenhg5/cc-connect)，保留完整提交历史，感谢 @chenhg5 与所有 cc-connect 贡献者（上游 MIT 声明见 [bridge/LICENSE-MIT-upstream](bridge/LICENSE-MIT-upstream)）。

## Star History

<a href="https://www.star-history.com/#zuiho-kai/bothouse&Date">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/svg?repos=zuiho-kai/bothouse&type=Date&theme=dark" />
    <img alt="zuiho-kai/bothouse 的 Star 增长曲线" src="https://api.star-history.com/svg?repos=zuiho-kai/bothouse&type=Date" />
  </picture>
</a>
