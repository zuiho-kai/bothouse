# BotHouse as a JiuwenSwarm app

A thin JiuwenSwarm (九问) App Market wrapper around the stock bothouse release. Nothing JiuwenSwarm-specific
lives in bothouse itself (see 「Layers」 below): the app starts the bothouse already installed on the machine and shows its web admin (first run: the setup
wizard) in the App Market panel.

- `index.html`: entry page and market metadata (name, description, version, icon). It waits for bothouse and
  then opens its web admin; with no bothouse installed it shows the install command.
- `scripts/app_server.py`: run by the market's start template. It serves the entry page, answers
  `/_workswarm/status` and `/_workswarm/shutdown` with the instance status token, starts
  `bothouse --config data/bothouse/config.toml --headless`, and forwards every other request (HTTP and
  WebSocket) to bothouse's web admin. Stopping the app stops bothouse and its channel page.
- Config and data live in this app's `data/bothouse/` (kept by the market across updates), so it never
  touches an existing `~/.bothouse`. bothouse is looked up on `PATH`, in `~/.local/bin` (install.sh), and in
  `/Applications/Bothouse.app`.

## Before you install（前置条件）

The app checks these on every start. When one is missing it does not start bothouse and the panel lists what is
missing with the command that installs it; install it, then stop and start the app in the market.

| Needs | Why | Install |
|---|---|---|
| bothouse (latest release) | the app runs the bothouse installed on this machine | `curl -fsSL https://raw.githubusercontent.com/zuiho-kai/bothouse/main/install.sh \| sh` |
| Node.js 22.5 or later | the channel page runs on Node (`node:sqlite`) | `brew install node`, or the installer from https://nodejs.org |
| uv | installs the SDKs the team's roles need, the Claude Agent SDK (Claude roles) and openai-codex (Codex roles), into `data/bothouse/pydeps/` | `curl -LsSf https://astral.sh/uv/install.sh \| sh` |
| Claude Code / Codex CLI, signed in | the roles the team drives | as each CLI documents |

The app finds `node` and `uv` on `PATH` and in the usual places (`~/.local/bin`, `/opt/homebrew/bin`,
`/usr/local/bin`). A failed SDK install is shown with uv's output. The SDK wheel is about 180 MB and is fetched from PyPI on the first start (the page says so
while it runs); behind a proxy, start JiuwenSwarm with `HTTPS_PROXY` set so uv uses it.

## The team runs on jiuwen swarm and harness

Inside JiuwenSwarm the BotHouse team looks the same (channels, roles, task board, hand-backs), but two engines
underneath are JiuwenSwarm's:

- **Task split, dispatch and teammate messages → jiuwen swarm.** Every Claude Code / Codex role gets the
  `scripts/jiuwen_team.py` agent: an ACP agent that turns each channel message into one round of a persistent
  swarm team (`lifecycle="persistent"`, one team per role and channel, kept in `data/bothouse/jiuwen-team/`). The other
  BotHouse roles are the team's fixed members (`predefined_members`). The lead dispatches with the swarm's
  `create_task` / `claim_task`, teammates talk with `send_message`; their messages show in the channel as
  「龙娘 → 彩虹猫」 lines and each swarm task is a card on the BotHouse task board (`data/bothouse/team/board.jsonl`).
- **Driving Claude and Codex → jiuwen harness.** The lead (`LeaderSpec(cli_agent="claude")`) and each member
  (`ExternalCliMemberSpec`, `claude` for Claude Code roles, `codex` for Codex roles) run on the harness runtimes.

`app_server.py` switches these roles' agent in this app's own config (on start, and right after the setup
wizard adds the first bots); the stock bothouse and its config elsewhere are untouched. The harness's Claude
runtime needs the Claude Agent SDK and its Codex runtime needs openai-codex (it runs the machine's `codex`); the app installs
them into `data/bothouse/pydeps/` when JiuwenSwarm lacks them.
After a restart the team is recovered from its sqlite (`cold_recover`), not created again.

## Chat and work apart, one memory for the team

- **One job, one topic.** On a job's first dispatch the team agent takes a BotHouse workspace of the chat channel
  (`/team/workspace/list|new|claim` on the bridge's `api.sock`; on the channel page a sub-channel 「工作区N」 under
  it) and posts the job's brief there: the person's words, the team rules that match them, who does what. Every
  dispatch, teammate message and hand-back of the job goes to that topic. The chat channel keeps the person's
  message, the lead's one live card (「开了话题「工作区N」」, each task dispatched and done) and the lead's closing
  words, which are the hand-back or a question that needs a person's decision. The cards carry the workspace
  (`ws`, `chat`), so the bridge's task table and the 任务 panel show them under 「工作区N」. When the job is done
  the workspace goes back to the pool (`/team/workspace/park`).
- **Talking in a topic.** A message to the lead in a topic reaches the team of the chat channel that opened it
  (`data/bothouse/jiuwen-team/topics/<hash>.json`): into the round running now (jiuwen `interact_agent_team`), or
  as a new round worked in the topic.
- **Team memory forum.** The whole team shares the app's team wiki (`data/bothouse/wiki`; every jiuwen role's
  `memory_index` points at it), which the admin page's 记忆论坛 lists and searches. A person's words in a topic
  are filed there as a floor of that job's post (`wiki/team/<job>.md`); the next job's message is matched against
  them and the matching rules go into its brief and the lead's instructions. Roles search it with
  `python3 <wiki>/bin/search.py --root <wiki> <keyword>`.

## What people read

- **No paths of this machine.** Teammates point each other at a file by its full path (the harness gives each
  CLI the team workspace as an absolute directory). Before any of the team's words go to the channel
  (`for_people` in `jiuwen_team.py`: teammate posts, the lead's reply, card lines) such a path is cut to the
  file's name, and a file from the team workspace is attached to the post, once per version of the file.
- **Card words.** The lead's progress card is named by the agent's `display_name` (「九问团队 · 处理中」; the stock
  bridge names a CLI's card after the CLI, e.g. 「CC」, and still does). Each step is a kind in a word
  (找队友, 派活, 传话, 做完) with who and what as its detail, so the channel page groups them under their kind instead of
  filing sentences with spaces under 「运行」; custom step words carry no 「×N」 count (only built-in tools and
  commands do).

## Layers: what lives where

Each downstream of bothouse keeps its own folder; the bridge (`bridge/`) and the channel page (`dsh/`) carry
only generic hooks and never name a downstream.

| Layer | Where | What it holds |
|---|---|---|
| JiuwenSwarm app | `jiuwenswarm/hub-app/` | market entry page, `app_server.py` (starts bothouse, rewrites this app's config), `jiuwen_team.py` (the swarm team agent), assets |
| JiuwenSwarm plugin package | `jiuwenswarm/plugin-pkg/` | the plugin the market installs |
| JiuwenSwarm source patches | `jiuwenswarm/patches/` | patches `plugin-pkg/install.py` applies to an installed workswarm, with their `manifest.json` |
| Bridge | `bridge/` | generic extension points only (below) |
| Channel page | `dsh/` | generic display rules only (below) |

Generic hooks the app plugs into, all through its own config:

- **Stand-in agent.** An ACP agent whose `options.env` has `BOTHOUSE_STANDS_IN_FOR = "<original agent type>"`
  (e.g. `"claudecode"`) stands in for that CLI: the setup wizard and the channel page do not move the role back
  to the CLI, the progress card takes the agent's `display_name` instead of the CLI's name, and its chats keep a
  task board. The app writes this env (`use_jiuwen_team` in `app_server.py`; configs written with the older
  name `JW_ORIGINAL_AGENT` are renamed on start).
- **Card name.** Any `display_name`, Latin or not, is shown as given.
- **Board start to the second.** A board item may carry `at_ts` (epoch seconds); the board API passes it on
  and the channel page counts 用时 from it. Boards without it are unchanged.
- **Data directory.** The memory forum reads role wikis under the bridge's data directory, so an instance with
  its own data directory (this app's `data/bothouse/`) sees only its own roles.
- **Step words.** Steps whose name is not a built-in tool or a command are shown as written, without 「×N」.

Check before merging into develop: `git diff develop -- bridge dsh | grep -i 'jiuwen\|九问\|swarm'` is empty.

## Try it locally

Register the folder in JiuwenSwarm 0.2.10+ (`jiuwenswarm-start` running, web on port 5173):

~~~sh
python <jiuwenswarm>/resources/agent/workspace/skills/workswarm-builtin/references/capabilities/workswarm-app-builder/scripts/publish.py \
  --entry "$PWD/jiuwenswarm/hub-app/index.html" --session-id "" --gateway-url ws://127.0.0.1:5173/ws --confirmed
~~~

Then 应用 → 我的应用 → BotHouse → ▶, and click the card. Publishing to the Hub goes through the card's
「⋯ → 发布到 Hub」.
