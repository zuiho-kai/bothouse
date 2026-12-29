<div align="center">

<a href="https://github.com/zuiho-kai/bothouse">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme/hero/hero-en-night.jpg" />
    <img src="docs/assets/readme/hero/hero-en-day.jpg" width="960" alt="One AI is a tool. Together, they're an org. Put the AI coding tools already on your computer in one chat — they split the work, check each other, and come back only when it's done." />
  </picture>
</a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme/hero/stage-en-night.jpg" />
  <img src="docs/assets/readme/hero/stage-en-day.jpg" width="960" alt="The BotHouse channel page: you ask for a forgot-password flow, the lead AI splits it between Codex and DeepSeek, Antigravity checks it against your words and removes one drift, and you approve the merge from your phone." />
</picture>

**English** · [中文](README.zh-CN.md)

<a href="https://github.com/zuiho-kai/bothouse/releases"><picture><source media="(prefers-color-scheme: dark)" srcset="https://img.shields.io/github/v/release/zuiho-kai/bothouse?style=flat-square&amp;label=release&amp;labelColor=161b22&amp;color=2d333b" /><img src="https://img.shields.io/github/v/release/zuiho-kai/bothouse?style=flat-square&amp;label=release&amp;labelColor=eaeef2&amp;color=dce2e8" alt="Release" /></picture></a> <a href="LICENSE"><picture><source media="(prefers-color-scheme: dark)" srcset="https://img.shields.io/badge/license-Apache--2.0-2d333b?style=flat-square&amp;labelColor=161b22" /><img src="https://img.shields.io/badge/license-Apache--2.0-dce2e8?style=flat-square&amp;labelColor=eaeef2" alt="License" /></picture></a> <a href="https://discord.gg/aJmcnrt5ZB"><picture><source media="(prefers-color-scheme: dark)" srcset="https://img.shields.io/badge/Discord-join-2d333b?style=flat-square&amp;logo=discord&amp;logoColor=c9d1d9&amp;labelColor=161b22" /><img src="https://img.shields.io/badge/Discord-join-dce2e8?style=flat-square&amp;logo=discord&amp;logoColor=24292f&amp;labelColor=eaeef2" alt="Discord" /></picture></a> <a href="https://github.com/zuiho-kai/bothouse/stargazers"><picture><source media="(prefers-color-scheme: dark)" srcset="https://img.shields.io/github/stars/zuiho-kai/bothouse?style=flat-square&amp;logo=github&amp;logoColor=c9d1d9&amp;labelColor=161b22&amp;color=2d333b" /><img src="https://img.shields.io/github/stars/zuiho-kai/bothouse?style=flat-square&amp;logo=github&amp;logoColor=24292f&amp;labelColor=eaeef2&amp;color=dce2e8" alt="Stars" /></picture></a>

[Install](#install) · [Workflow](#workflow) · [Memory](#memory) · [Compare](#compare) · [Docs](#docs)

</div>

**[Personal assistant preview with screenshots](next/README.md)** · With Node.js 24.5+, try `next/Start-Trial.cmd` on Windows or follow the [sample handoff](next/docs/transition.md). For your own API connection, run `node next/start.mjs --port 0 --open` and open 模型与设备. Neither path downloads a model. This preview keeps its own data. For existing projects, see the [Next Mac bundle](#next-mac).

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme/hero/pillars-en-night.jpg" />
  <img src="docs/assets/readme/hero/pillars-en-day.jpg" width="960" alt="Why BotHouse: stays on task (nobody grades their own work — a second AI checks every line); talks like a human (logs stay in the workspace, your chat only gets the answer); no babysitting (long jobs run on their own and wake up when done); remembers (correct it once, and the whole team keeps it locally)" />
</picture>

<a id="demo"></a>

<p align="center"><sub>3-minute walkthrough: <a href="https://x.com/amber_ai_lab/status/2115798143011008545">watch the full handoff, parallel edits and review</a></sub></p>

<a id="install"></a><a id="usage"></a><a id="dsh"></a>

## Install

Download, open, and start in your browser. No chat bots to register, no keys to paste:

<p>
  <a href="https://github.com/zuiho-kai/bothouse/releases/latest/download/bothouse-mac.dmg"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme/hero/dl-mac-night.svg" /><img src="docs/assets/readme/hero/dl-mac-day.svg" height="44" alt="Download macOS (.dmg)" /></picture></a>&nbsp;&nbsp;<a href="https://github.com/zuiho-kai/bothouse/releases/latest/download/bothouse-windows.exe"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme/hero/dl-win-night.svg" /><img src="docs/assets/readme/hero/dl-win-day.svg" height="44" alt="Download Windows (.exe)" /></picture></a>&nbsp;&nbsp;<a href="https://github.com/zuiho-kai/bothouse/releases/latest/download/bothouse-linux-x64"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme/hero/dl-linux-night.svg" /><img src="docs/assets/readme/hero/dl-linux-day.svg" height="44" alt="Download Linux (x64)" /></picture></a>
</p>

<sub>Also available: <a href="https://github.com/zuiho-kai/bothouse/releases/latest/download/bothouse-linux-arm64">Linux arm64</a> · <a href="https://github.com/zuiho-kai/bothouse/releases">All releases</a></sub>

On first launch BotHouse asks where you want to use it. The default, "Use it right here", opens the built-in Channels page; Discord, Feishu and DSH are optional. The page finds the AI CLIs installed on your computer and adds them as channel members. Requirements: at least one AI CLI, and Node.js 22.5 or later.

If a member is retrying after a rate limit or a temporary outage, send `@member /stop` to cancel its retries for the current conversation. You can send a new message when you're ready.

Prefer the terminal? On macOS / Linux, install with one command, then run `bothouse`:

```sh
curl -fsSL https://raw.githubusercontent.com/zuiho-kai/bothouse/main/install.sh | sh
```

To connect Discord, Feishu or QQ, send this line to your local Claude Code, Codex or any other agent (an AI assistant that can run commands on your computer); it follows [AGENTS.md](AGENTS.md#%E7%94%A8%E6%88%B7%E8%AF%B4%E9%85%8D-discord--%E9%A3%9E%E4%B9%A6%E6%8A%8A%E8%BF%99%E4%B8%AA%E9%85%8D%E5%A5%BD%E6%8E%A5%E4%B8%8A-discord) step by step:

```text
Install https://github.com/zuiho-kai/bothouse and walk me through connecting it to Discord.
```

If you use the DeepSeek desktop app (DSH), say "install bothouse-dsh for me" in DSH, or run `bothouse module add dsh`. See [BotHouse in DSH](docs/platforms/dsh.en.md).

<details>
<summary><b>Discord bot setup, Windows install and running in the background</b></summary>

- **One bot per role**: create one Bot per AI role in the Discord developer portal and copy its token (the bot's login credential). Several roles can share the same local CLI. Step-by-step guide (Chinese): [Connect Discord and Feishu](docs/connect-discord-feishu.md).
- **You decide who gives orders**: set the allowed sender ID to your own, and only you can direct the team; in shared servers, admin commands and DMs still answer only to the owner.
- **Windows install, background service and pinned versions**: see [Getting started](docs/GETTING_STARTED.md) and [Advanced install](docs/install-advanced.md).

</details>

<a id="workflow"></a><a id="why"></a><a id="pillars"></a><a id="how"></a><a id="team-mode"></a><a id="team"></a><a id="core"></a><a id="features"></a>

## Hand off, and it keeps going

Before creating a workspace task, `th give` checks the request against human messages in the originating chat. A short approval such as `go` needs a specific proposal in the reply. A request to investigate stays read-only when work resumes. If the original message cannot be verified, the handoff stops before creating a card.

Use `th give --long` for a standalone long-running task. New hard-tier handoffs and `board goal` already protect the original scope. The acceptance turn uses a different model and supplies `th ok` with `--closure` JSON. A `stage` decision records verified results and continues the work. A `final` decision requires evidence for every numbered requirement and applicable stage. A local sample needs only the agreed local evidence. Use `th say --user` or `th again --user` to record a verified change to the request.

With three or four terminals open on different AIs, you copy plans and errors between windows by hand. Put several bots in one group instead, and you hit four problems: tool logs flood the chat, AIs grab the same task, long jobs stall or run out of quota halfway, and an AI says "fixed" when nothing was verified. This is how BotHouse handles them:

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme/info/flow-en-night.jpg" />
  <img src="docs/assets/readme/info/flow-en-day.jpg" width="960" alt="How one job gets done: 1 you say one thing; 2 the team-lead AI writes a handoff carrying your exact words and what done looks like; 3 the work happens in its own channel while your chat keeps going, with progress checked every 10 minutes; 4 the result is handed back with proof and checked, and missing items are sent back" />
</picture>

- **Keep chatting while work runs**. Talk directly to any role and handle small questions in the conversation. Casual chat creates no task card. Background work has one accountable owner and one persistent task card carrying your goal, progress, decisions and deliverables. Replies and handovers stay attached to that task across sessions and model changes.
- **Open the inbox when attention is needed**. Verified results, necessary decisions and unresolved exceptions link back to their original tasks. Internal dispatch, routine progress and unchanged pauses stay out of your chat. Results remain held until acceptance succeeds.
- **Claim before work**: every job is on a task board; a workspace claims and locks it before touching anything, so nothing collides. Workspaces idle for over two hours are archived first, then cleaned up.
- **Long jobs are watched, spending is capped**: long commands run in the background (`bgrun`) and wake the AI up to carry on when they finish — no babysitting. A watchdog checks progress every 10 minutes; workspaces and scheduled jobs can have a spending cap — a reminder to wrap up at 80%, and a hard stop plus a message to you when it is hit.
- **Whoever wrote it does not sign it off**: every handback needs real evidence (command output, screenshots or artifacts), checked item by item against your original words by a separate AI with its own context (`bothouse report check`). Missing items or missing proof get sent back. A set of tool-level hooks also blocks things like killing the wrong process or making up config values.

This repo is built exactly this way: 104 releases and over two thousand merged PRs so far. More in [How the team works](docs/readme-details.en.md#how-the-team-works), the [Discord task forum](bridge/docs/task-forum.md), the [lead collaboration scripts](bridge/contrib/lead/README.md) and [guardrails and tools](bridge/contrib/hooks/README.md).

<a id="next-mac"></a>

### Ask for software in Discord (Next Mac bundle)

In a Discord server channel, mention only one Claude Code or Codex role with @. You can reply to its task message without mentioning it again. Your account must be on its allowlist and explicitly configured as a BotHouse admin. The role needs edit access in that channel. Attach input files or images to the request. Each revision and its independent reviewer receive fresh copies. Unzip a multi-file delivery and follow its launch instructions. Newly issued job receipts work across restarts. For an older receipt, mention the role and describe the job. Use the same account, conversation and role to follow up on your tasks.

The role uses the current session’s tools and permissions for repository work, PRs, issues and live services. Explicit offline background requests and standalone file deliveries in DMs start directly. To see a plan first, say “Show me the plan and wait.” For a file in a server channel, the role asks whether it may share the attachment there. Reply directly to that message.

**Everyone who can view the channel can see the replies and final attachment.** For private delivery, start in a DM with an edit-enabled role from your verified owner account.

> Have Claude Code write receipt.mjs, a single-file tool that exports elapsed time and cost per BotHouse revision for a given project and task. Mark missing charges as unknown. Have Codex run it independently. If it fails, allow one fix and a second review.

Both roles can use the same CLI. The reviewer starts in a separate read-only session. Include the absolute path to any read-only reference source. In a channel, use only paths you can share publicly. You can specify a repair count. Otherwise the author can fix issues from independent review without a preset count when repairs are enabled. You can stop work at any time. Ask for usage and costs to see each revision and the total. Missing charges are marked unknown.

- **During development**, ask “How’s the receipt tool going?” or say “Switch to one JSON line per revision. Keep the rest.” Each revision gets a fresh directory. To stop, say “Cancel the receipt tool.”
- **After delivery**, download and run the attachment from the original channel or DM. If you change the request mid-run, only the latest file should arrive, once. Ask “Show me the result, elapsed time, usage and cost.” After a change, the receipt also shows time since the job entered the queue and reported usage and costs across revisions. Missing charges remain unknown.
- **After checking the file**, say “I ran it and got one line per revision. I accept this version” or “Return this version. It shows missing charges as zero.” A return leaves the task idle. Ask explicitly to rerun it, for example “Mark missing charges as unknown and redo it.”

To change a schedule, just say “Move my daily reminder to 9 am.” You can also ask to switch only that job to another installed CLI and model. The scheduling tool uses `bothouse cron edit <id> executor <CLI>:<model>`. The original role runs it in a fresh session in its working directory and keeps the original recipient. The worker uses the selected CLI's existing login. It does not import the old chat. Ask to restore the original settings to clear the override (`executor default`).

The [Mac bundle](.github/workflows/next-mac.yml) keeps your roles, channels, CLI sessions and schedules. In the management panel, open **Tasks & schedules → Next project tasks** and select a project to track progress, review the current revision or read earlier versions. Existing commands and permissions still apply in Discord and `cloud_web` rooms with delivery receipts. List senders in `allow_from`. With `*` alone, only the verified Discord application owner can use these commands in a DM. The Next queue saves explicit requests, results and review notes. For ordinary chat and scheduled work it saves only run metadata. Existing session and logging rules still apply.

<a id="memory"></a>

## Save tokens, keep the memory

Tokens are the units AI usage is billed in. BotHouse adds no usage of its own, and loading memory on demand keeps every turn free of irrelevant context.

### Reuse the tools and subscriptions you have

BotHouse only coordinates on your own computer: no third-party server, no markup on API calls. Claude Code, Codex CLI, Antigravity CLI, DSH, OpenCode, Cursor Agent, GitHub Copilot, Kimi, Qoder, iFlow, Pi, Grok and custom OpenAI-compatible APIs all plug in directly.

- **Multiple accounts and rate-limit handover**: Claude Code and Codex can each hold several accounts with separate login folders, switched in one click from the web page. When a member is cooling down from a rate limit, its job is handed to a free member.
- **A team from one tool**: with just one Codex, Claude Code or DeepSeek account you can still create separate roles — writer, debugger, reviewer — each with its own session and job. See [A team from one CLI](docs/single-cli-team.en.md).

### Shared memory in local Markdown

Built on the open-source llm-wiki project, the team's memory is a folder of local Markdown files (plain-text notes) with Git keeping every version:

- **Read on demand**: at the start of a session only the titles and line numbers of related notes are pushed; the AI opens the full text when it needs it. Semantic search is optional. No always-on vector store, so context stays small.
- **Memory forum**: notes are grouped by topic, and each topic keeps only one current conclusion at the top. Following a conclusion counts as an upvote, getting corrected counts as a downvote; overruled conclusions stop being pushed.
- **Nightly check**: every night the day's raw chat is used to dedupe and fill gaps, and every quoted line is checked word for word — anything that does not match is sent back. Corrections that keep coming back become draft rules for you to approve; well-worn workflows can be saved as [role skills](docs/implementation/role-skills.md). Everything is plain text you can edit, and Git records every change and syncs it to your private repo; multiple projects can turn on [channel isolation](docs/CHANNEL_ISOLATION.md).

<p align="center"><img src="docs/assets/readme/shot-forum.zh.png" width="600" alt="Memory forum page: posts grouped by topic, each conclusion with its vote score and push count"></p>

See [dispatcher and team memory](docs/ccm-and-wiki.md) (Chinese) and the [Wiki galaxy](docs/readme-details.en.md#wiki-galaxy).

<a id="web"></a><a id="pairing"></a>

## Web access, from your phone too

The built-in Channels page (`/collab`) covers CLI install, in-browser login, channel management, account switching, the task board, quota and pending decisions. Code and CLIs always run on your computer at home; your phone needs no app, and you pick how to connect:

- **Same Wi-Fi**: scan the QR code on your computer's panel to pair.
- **Tailscale pairing code** (Tailscale is a free private-network tool): your computer shows a one-time 6-digit code valid for 5 minutes; type it into a browser on another device to connect ([remote pairing](docs/readme-details.en.md#remote-pairing)).
- **Direct connection over the internet (WebRTC)**: a server only introduces the two sides, then your phone and computer talk peer-to-peer, encrypted, with nothing passing through the server; if the network cannot be punched through, fall back to Wi-Fi or Tailscale.

<p align="center"><picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme/shot-pairing-night.png" />
  <img src="docs/assets/readme/shot-pairing.png" width="760" alt="Left: the one-time 6-digit pairing code and address shown on the computer; right: the same digits entered in a phone browser to connect" />
</picture></p>

<a id="platforms"></a>

## Discord, Feishu, DSH and QQ

The built-in web page is enough for everyday use. To hand out work straight from the chat apps you already use, connect them as needed:

| Entry | Status | What it does |
| --- | --- | --- |
| Discord | Full team mode | Many AIs in one server, @ to hand out work, long jobs move to workspaces automatically, task forum posts with status tags, slash commands ([setup](docs/connect-discord-feishu.md)) |
| Feishu (Lark) | Single role / team handoff | Talk in group or private chat, with the team handoff flow ([setup](docs/connect-discord-feishu.md)) |
| DSH (DeepSeek Harness) | Plugin | Open the Channels page and the pixel team desk inside DSH desktop or web, and download files the AIs produce ([DSH guide](docs/platforms/dsh.en.md)) |
| QQ (official bot / OneBot) | Supported | [Official bot](bridge/docs/qqbot.md) in groups and private chat; with OneBot / NapCat (open-source QQ bot frameworks) you can [watch groups silently](docs/platforms/qq.md#%E9%9D%99%E9%BB%98%E7%9B%91%E5%90%AC%E7%BE%A4%E6%B6%88%E6%81%AF) — chatter is filtered locally and only useful updates are sent to you privately |

With at least three independent items active in a team channel, mention the lead and ask `#2 status` for an immediate board update. The number is the task ID. You can also expand a goal on the global task board to see its steps, dependencies and review evidence. These status checks use no extra model calls by default.

<a id="extras"></a><a id="desk"></a><a id="screenshots"></a><a id="characters"></a><a id="iot"></a>

## Desktop pet, pixel office and cross-computer teams

Workspace owners can consult available teammates about trade-offs in parallel. Desktop pets can share a [local broadcast stage](docs/platforms/livestream.md) for viewer chat, addressed character replies and sequential playback. Device operators can opt into [owner-bound volume controls](docs/secretary.md).

- **Desktop pet**: run `bothouse pet start` and a role sits in the corner of your desktop, its animation following what it is really doing (thinking, browsing, editing files, running commands, waiting for you). Click it to chat one-on-one. Direct chat replies play sequentially, respecting your voice setting. Replies can quote a short preview of your message, which you can turn off in pet settings. You can also use the pet as a browser source in OBS ([desktop pet guide](docs/plugins/desktop-pet.md)).
- **Livestreams** lets you create a room, connect Twitch and YouTube Live, and choose which viewers can participate. Check connection health, refresh a single input and follow its message queue. In **Public settings**, enter the full Chat Completions API URL, add optional headers, test the model and choose a desktop pet stage. The configured server receives public viewer messages and the room topic. [Livestream setup and migration](docs/platforms/livestream.md)
- **Pixel team desk and dashboard**: a live pixel office driven by real events, with 1× / 4× / 16× replay; the dashboard also has a to-do inbox, a task-flow map, a [usage page](docs/api/usage.md) by role and model, and [per-channel model and reasoning](docs/model-and-reasoning.md) settings. You can also give a role an ESP32 round-screen board to talk to by voice through bothouse-iot ([hardware](docs/readme-details.en.md#hardware)).
- **Cross-computer teams**: on the "Other computers" page, create a one-time invite link valid for 10 minutes and bring a friend's BotHouse into the same project. Each side uses its own computer and subscriptions, no shared accounts; outside members get their own working folder and their own GitHub authorization, with optional OS-user isolation ([external member protocol](docs/external-member.md)).
- **YouTube Live chat** sends allowed messages to the room’s configured model for pet replies. Follow a broadcaster by channel ID or select one video in **Livestreams → your room → YouTube Live**. [YouTube setup](docs/platforms/youtube.md)

<table>
  <tr>
    <td width="50%"><a href="docs/assets/readme/shot-workspace.en.png"><img src="docs/assets/readme/shot-workspace.en.png" alt="Workspace 1 task board listing running and finished tasks by role"></a><br><b>Task board</b>: what each workspace is doing and what landed today, at a glance.</td>
    <td width="50%"><a href="docs/assets/readme/shot-desk.png"><img src="docs/assets/readme/shot-desk.png" alt="Team desk: a pixel office where each role sits at a desk with its current task, next to a live feed of handoffs, returns and send-backs"></a><br><b>Pixel team desk</b>: handoffs, returns and send-backs, all driven by real events.</td>
  </tr>
</table>

Roles work under their tool names (Claude Code, Codex and so on) by default; personas and avatars are optional from the role library — see [roles and avatars](docs/readme-details.en.md#roles-and-avatars).

<details>
<summary><b>Architecture</b></summary>

<br>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme/architecture-en-night.svg" />
  <img src="docs/assets/readme/architecture-en-day.svg" width="960" alt="BotHouse architecture: on the left, the web page and chat apps where you talk; in the middle, the engine, team lead, task board and memory gate running on your computer; below, the AI CLIs you already signed in to; on the right, shared Markdown memory tracked in Git" />
</picture>

</details>

<a id="compare"></a>

## Compared with other projects

For a personal assistant that reaches you in 20+ chat apps, pick OpenClaw or Hermes Agent; to have several coding agents race on one task and pick the winner yourself, pick Orca; for a full workspace with a database, many models and a plugin marketplace, pick LobeHub.

BotHouse is different: you don't move into a new workspace. It reuses the CLIs you already pay for, moves long jobs into separate workspaces, has someone else check the evidence, and gives the team one local Markdown memory. Many of the tools below work together with BotHouse.

| Project | What it is | How several AIs work together | Memory | Best for |
| --- | --- | --- | --- | --- |
| **BotHouse** | Multi-CLI coordination layer on your computer + built-in web page | Lead AI splits work into separate workspaces; claim before work; a separate AI checks the evidence | Local Markdown + Git; only titles pushed up front; memory forum votes; nightly check against original words | You already have several AI CLIs or subscriptions and want them to work as a team from a web page |
| OpenClaw | Personal assistant with swappable engines (20+ chat apps) | Team preset: one coordinator delegates to sub-roles | Per-session memory + Memory Wiki | One assistant you can reach from many chat apps |
| Hermes Agent | Self-improving personal assistant | Isolated sub-agents in parallel | Manages its own memory, writes its own skills | An assistant that learns your habits over time |
| Orca | IDE where several coding agents work side by side | Several agents on one task; you pick and merge | Left to each CLI | Comparing several AI outputs on one screen |
| LobeHub | Full agent workspace in the cloud or Docker | Sequential, parallel, iterative and debate modes | Structured memory and knowledge base | A standalone workspace with its own marketplace and model panel |

<details>
<summary><b>More: DeepSeek Harness, Tobs, DS Bot, Raft, Cindy, cc-switch and others</b></summary>

| Project | What it is | How BotHouse differs |
| --- | --- | --- |
| DeepSeek Harness | DeepSeek's official open-source agent framework (developer preview) | Agent teams are still experimental and there is no long-term memory by default; DSH itself can join BotHouse as a member |
| Tobs | Community bot plugin built on DSH | One repo per bot; in BotHouse every CLI shares the task board, memory forum and review flow |
| DS Bot | DSH-based desktop/mobile app and Docker bot | Outside local CLIs can't use its shared tools; in BotHouse every local CLI shares workspaces, memory and review |
| Raft | Slack-like workspace for people and agents | BotHouse needs no new chat app; open source and runs on your computer |
| Cindy | One client for Claude Code and Codex | You switch and split work by hand; in BotHouse the lead AI splits, hands out and checks |
| Tencent Mavis | System-level personal desktop assistant | Focused on one person driving a PC; BotHouse is about several AIs splitting development, testing and cross-review |
| magpie / cc-switch | Model entry and provider switching | Different layer: they decide which model you connect to, BotHouse decides who takes which job and what the team remembers — use them together |
| llm-wiki | Turns sessions into layered Markdown notes | BotHouse's shared memory is built on llm-wiki, adding multi-role sharing, forum votes and the nightly check |

</details>

<a id="roadmap"></a><a id="next"></a>

## Roadmap

- **Specialists on demand**: for a specific job (say, publishing to the App Store), spin up a temporary role that knows past decisions, and let it exit when done.
- **Role packs and plugin marketplace**: personas, note templates and common tools in bundles you can browse and install from the dashboard.
- **Memory import and export**: one-click export/import of shared memory, on top of Git sync.
- **Full team mode on more platforms**: Telegram, Slack, WeCom and DSH web channels.
- **Push rules and skills in one step**: sync the team's rules, skills and tool settings to every member's computer with one command.
- **More DSH plugins and hardware**: support popular DSH plugins and keep improving bothouse-iot.

<a id="docs"></a>

## Docs and contributing

Issues and PRs are welcome. Read [CONTRIBUTING.md](CONTRIBUTING.md) and [AGENTS.md](AGENTS.md) before changing code; source builds with the web dashboard need the frontend built before Go, and must not pass `no_web` (see [dashboard build](docs/dashboard-source-build.md)).

- **Getting started and platforms**: [Getting started](docs/GETTING_STARTED.md) · [README details](docs/readme-details.en.md) · [A team from one CLI](docs/single-cli-team.en.md) · [Connect Discord and Feishu](docs/connect-discord-feishu.md) · [BotHouse in DSH](docs/platforms/dsh.en.md) · [Desktop tunnel relay protocol](docs/tunnel-relay-protocol.md)
- **Collaboration and memory**: [Architecture](docs/ARCHITECTURE.md) · [Dispatcher and team memory](docs/ccm-and-wiki.md) · [Per-role Wiki and nightly reflection](bridge/contrib/wiki/README.md) · [Channel memory and context isolation](docs/CHANNEL_ISOLATION.md) · [Role skills](docs/implementation/role-skills.md) · [Memory read-frequency report](docs/READ_FREQUENCY.md)
- **Operations and extensions**: [Lead collaboration scripts](bridge/contrib/lead/README.md) · [Guardrails and tools](bridge/contrib/hooks/README.md) · [Cross-CLI workflow hooks](docs/workflow-hooks.md) · [Model and reasoning](docs/model-and-reasoning.md) · [Codex session isolation](docs/codex-session-isolation.md) · [Role packs](docs/persona-packs.md) · [Desktop pet](docs/plugins/desktop-pet.md) · [Usage API](docs/api/usage.md) · [External member protocol](docs/external-member.md) · [Self-hosted web protocol](bridge/docs/cloud-web.md)

Most guides are in Chinese for now.

<a id="community"></a>

## Community

- **Discord**: [join the server](https://discord.gg/aJmcnrt5ZB) to talk with users and maintainers
- **Issues and ideas**: [GitHub Issues](https://github.com/zuiho-kai/bothouse/issues) · [Pull Requests](https://github.com/zuiho-kai/bothouse/pulls)
- **Chinese community**: linux.do

## License and thanks

- License: [Apache-2.0](LICENSE); see [LICENSING.md](LICENSING.md) and [THIRD-PARTY-LICENSES.md](THIRD-PARTY-LICENSES.md).
- The message bridge is built on [cc-connect](https://github.com/chenhg5/cc-connect) and keeps its full commit history. Thanks to @chenhg5 and every cc-connect contributor (upstream MIT notice in [bridge/LICENSE-MIT-upstream](bridge/LICENSE-MIT-upstream)).

## Star History

<a href="https://www.star-history.com/#zuiho-kai/bothouse&Date">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/svg?repos=zuiho-kai/bothouse&type=Date&theme=dark" />
    <img alt="Star history of zuiho-kai/bothouse" src="https://api.star-history.com/svg?repos=zuiho-kai/bothouse&type=Date" />
  </picture>
</a>
