# BotHouse as a JiuwenSwarm app

A thin JiuwenSwarm (九问) App Market wrapper around the stock bothouse release. Nothing in bothouse changes:
the app starts the bothouse already installed on the machine and shows its web admin (first run: the setup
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
runtime needs the Claude Agent SDK; the app installs it into `data/bothouse/pydeps/` when JiuwenSwarm lacks it.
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
  (找队友, 派活, 传话, 做完) with who and what as its detail, so the channel page groups them (「派活 ×2」) instead
  of filing sentences with spaces under 「运行」.

## Try it locally

Register the folder in JiuwenSwarm 0.2.10+ (`jiuwenswarm-start` running, web on port 5173):

~~~sh
python <jiuwenswarm>/resources/agent/workspace/skills/workswarm-builtin/references/capabilities/workswarm-app-builder/scripts/publish.py \
  --entry "$PWD/jiuwenswarm/hub-app/index.html" --session-id "" --gateway-url ws://127.0.0.1:5173/ws --confirmed
~~~

Then 应用 → 我的应用 → BotHouse → ▶, and click the card. Publishing to the Hub goes through the card's
「⋯ → 发布到 Hub」.
