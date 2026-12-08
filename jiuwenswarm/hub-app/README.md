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

## Try it locally

Register the folder in JiuwenSwarm 0.2.10+ (`jiuwenswarm-start` running, web on port 5173):

~~~sh
python <jiuwenswarm>/resources/agent/workspace/skills/workswarm-builtin/references/capabilities/workswarm-app-builder/scripts/publish.py \
  --entry "$PWD/jiuwenswarm/hub-app/index.html" --session-id "" --gateway-url ws://127.0.0.1:5173/ws --confirmed
~~~

Then 应用 → 我的应用 → BotHouse → ▶, and click the card. Publishing to the Hub goes through the card's
「⋯ → 发布到 Hub」.
