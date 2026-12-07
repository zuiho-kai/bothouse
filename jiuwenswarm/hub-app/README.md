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

## Try it locally

Register the folder in JiuwenSwarm 0.2.10+ (`jiuwenswarm-start` running, web on port 5173):

~~~sh
python <jiuwenswarm>/resources/agent/workspace/skills/workswarm-builtin/references/capabilities/workswarm-app-builder/scripts/publish.py \
  --entry "$PWD/jiuwenswarm/hub-app/index.html" --session-id "" --gateway-url ws://127.0.0.1:5173/ws --confirmed
~~~

Then 应用 → 我的应用 → BotHouse → ▶, and click the card. Publishing to the Hub goes through the card's
「⋯ → 发布到 Hub」.
