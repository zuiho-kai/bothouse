# 线 1：配 ccm 和 wiki

做完这篇：本机跑着 ccm（bothouse maomao 分支），一个主 bot 加几个 sub；gate 判断谁回话（向导默认开，bothouse 自动拉起）；
每轮回话前 bot 会收到「可能相关的 wiki 页」；会话结束后 wiki 自动多出记录。
装和配机器人只有一条路：[从零用起](GETTING_STARTED.md)的「装 → 向导 → 确认上线」。这篇讲 gate（向导默认开，不用手动起）和可选的 wiki。

## 0. 要准备的

- 本文的安装和后台运行命令面向 macOS 或 Linux；Windows 的 wiki 检索支持范围见第 4 节。gate 用向导里填的 jev 打分，不带本地模型。
- 装 ccm 不用 Go，也不用 Node：用预编译包（第 1 步）。gate 要 Python 3.12+（bothouse 自动拉起，不用 uv）；wiki 要 Python 3.9+ 和 git。
- 已登录的 `claude` CLI（也可以是 codex 等 bothouse 支持的 agent）。
- 每个 bot 一个聊天平台的 bot 账号（线 2 第 1 步）。

## 1. 装 ccm

照[从零用起](GETTING_STARTED.md)第 1 步，一行命令装预编译包（带网页向导）。
不要用 npm / brew 装：那是上游 bothouse，没有安装向导、gate 和一主多 sub。想自己从源码编见文末附录 B。
开发与贡献流程见 [CONTRIBUTING.md](../CONTRIBUTING.md)。

## 2. 配机器人：用向导

运行 `bothouse`，浏览器里的向导会写好一主多 sub 的全部配置（每个机器人一个 `[[projects]]`，以及 `allow_from`、`allow_bots`、
`team_lead_bot`、`gate_url`、`gate-team.json`），见[线 2](connect-discord-feishu.md)。也可以让 AI 跑 `bothouse setup apply`。
已经用向导配过的直接跳到第 3 步。手写 TOML 的老办法放在文末附录 A。

## 3. 起 gate：向导默认开，bothouse 自动拉起

无需运行小模型且希望少插话：在安装向导选「仅被点名时回复」，或安装请求加 "gate": {"enabled": true, "mode": "addressed"}。它使用平台已有的 @ / 回复规则，不做语义推断。私聊、明确交回和停手命令沿用平台现有规则。详见[参与方式与成本](connect-discord-feishu.md#5-jev-和主角色)。下面介绍默认的智能分流。

**不用手动起。** 首次安装时，向导的「群聊参与方式」默认选择智能分流。AI 的请求不带 `gate` 字段时，保留该平台已保存的选择；首次安装默认开启。
选择智能分流并保存后，分流马上生效：主 bot 统一回话，被 @ 的角色照常回，其他角色只听。
bothouse 会自己拉起 gate（服务在跑就马上起，没在跑就下次启动时起），装好 **Python 3.12+** 和 **jev** 后自动启用智能判断，不用重跑向导。

- jev 在向导里填（[线 2](connect-discord-feishu.md) 第 5 节：硅基流动的免费 Qwen 小模型，或本地起我们在用的 Qwen3.5-4B）。gate 不会自己下载模型。
- 还缺 Python 或 jev 时，保存页会写出缺哪样（`gate_status`：`python_missing`、`python_too_old`、`jev_missing`），分流照样生效，只是先由主 bot 统一回话。
  bothouse 每分钟复查一次，装好就自动起 gate。
- bothouse 起的 gate 跟着 bothouse 走：bothouse 退出它也退出，崩了会自动重启。脚本释放在 `~/.bothouse/gate/`，
  运行日志在 `~/.bothouse/logs/gate.log`，判断日志在 `~/.bothouse/gate.jsonl`（用来调规则）。
- 团队文件向导已经写好（`~/.bothouse/gate-team.json`，lead = 向导里选的主角色）；jev 在 `~/.bothouse/jev.json`（测出给概率的才用）。
  网页向导保存后，正在跑的 bothouse 马上重启自己起的 gate，让它读到新的团队和 jev；CLI `setup apply` 要等 bothouse 下次重启才生效。
- 不想要分流：在向导里取消勾选（AI：请求里加 `"gate": {"enabled": false}`）。只清向导写的 gate 设置，自己手写的 `gate_url` 保留。关掉后会记住：之后加角色、不带 `gate` 字段的请求都保持关闭，要开回来再勾上。

### 高级：自己起 gate

一般用不到。9930 端口上已经有别的 gate 在跑时，bothouse 不会再起，也不会去管它。想自己管 gate（换端口、放到别的机器、用本机大模型）才看这里。
下面的命令在 conest 仓库根目录运行，要 [uv](https://docs.astral.sh/uv/)：

```sh
GATE_WIKI=~/wiki uv run bridge/contrib/gate/gate.py
# → gate on 127.0.0.1:9930  team=协调员+码农、笔杆  wiki=/Users/you/wiki
```

- 没用向导时自己写团队文件：`cp bridge/contrib/gate/team.example.json ~/.bothouse/gate-team.json` 再改成你的角色
  （名字是群里叫她的叫法，`subs` 的 key 就是 `gate_url` 里 `?bot=` 后面那个）。格式：

  ```json
  {"lead": {"name": "协调员", "aliases": ["Claude"]},
   "subs": {"coder": {"name": "码农", "aliases": ["Codex"]}}}
  ```

- 没有 jev 时 gate 照样启动，打印一段提示说怎么填：每轮 wiki、任务板（/context）和 /lead 照常，只是不判谁回（/decide 回 503），这时只有被 @ 的角色回话，没点名的话没人回（主角色也不回）；只有 gate 没起来（比如没装 Python）时，没点名的话才由主角色回。推荐本机起我们在用的 Qwen3.5-4B：`uv tool install mlx-lm`，再 `mlx_lm.server --model mlx-community/Qwen3.5-4B-MLX-4bit --host 127.0.0.1 --port 9941`，然后在向导或面板「闸门」页点「一键填」。
  启动时打印的 `scorer=jev` 就是在用 jev。
- 长期跑用 launchd 或 `nohup`，日志写到文件；不要挂在某个会话上。
- 想在自己的显卡上跑大一点的本机模型：显式设 `GATE_MODEL=<本地模型目录>`，Apple 芯片用 `bridge/contrib/gate/scorer.py`（`uv run --with mlx-lm`），
  N 卡用 `scorer_torch.py`（PyTorch 版，放成 `scorer.py`）；`gate_switch.py`
  演示了把 gate 放在另一台机器上、连不上时退回规则（要先设 `SWITCH_HOST`、`SWITCH_TS_IP`；同步脚本 `sync_gate.sh` 另要 `SWITCH_WIN_HOME`）。这两样按你的机器改，不在这篇的范围内。
  用切换器时，`/context` 由切换器在**本机**用 `ctxsvc` 查本机的 wiki（`GATE_WIKI`，默认 `~/wiki`），不转给远端：检索不用模型，wiki 也是本机的 llm-wiki 写的，所以 wiki 装在跑 ccm 和切换器的这台机器上，GPU 机器上不需要；闸门离线时照样推 wiki 页。`sync_gate.sh` 会把 `gate.py` 用到的本地模块一起传过去（清单 `GATE_MODULES`，`test_gate_switch.py` 检查是否齐全）。

## 4. 装 wiki 并接到 gate

wiki 用公开的 [llm-wiki](https://github.com/zuiho-kai/llm-wiki)，照它 README 的「安装」做（中文见 README.zh-CN.md）：

```sh
git clone https://github.com/zuiho-kai/llm-wiki ~/wiki && cd ~/wiki
git remote rename origin upstream          # wiki 里是你的个人数据，绝不 push 到公开仓库
cp config.example.json config.json         # 中文：设 "language": "zh"，再 cp schema/CLAUDE.zh-CN.md CLAUDE.md
```

然后按它的第 4–6 步：在 `~/.claude/settings.json` 里设 `autoMemoryDirectory` 和 SessionEnd hook、把记忆指令追加进
`~/.claude/CLAUDE.md`、`launchd/install.sh` 装定时整理。**第一次运行会把所有历史会话整理一遍，可能跑几个小时、花不少额度**，
先 `python3 bin/ingest.py --status` 看有多少。

不想手配 settings：向导最后一步勾「全局安装 → 记忆」，或 `bothouse setup hooks on --global memory`。它把「每条消息附相关 wiki 页」和
SessionEnd 整理两条 hook 装进 `~/.claude/settings.json`，默认关。bothouse 的角色会话里这两条自动跳过，不会和 gate 推的重复；
你已经手装过同样的 hook 就不再加。详见 [contrib/hooks/README.md](../bridge/contrib/hooks/README.md)「全局安装」。

接到 gate：gate 的 `POST /context` 每轮按这条消息在 wiki 里逐行检索（BM25，不用模型），把最相关的 3 页和命中的行交给 ccm，
ccm 拼在消息前面：

```
（可能相关的 wiki 页，需要时去读）
- ~/wiki/infra/vps.md — VPS 一览 | 6: 代理端口 7890 [#9fbdf5b7eb]
```

每条命中行只给开头约 24 字当标题，加行尾编号；agent 要细节按页路径和行号去读。

- wiki 目录用 `GATE_WIKI` 指（默认 `~/wiki`）；设成 `off` 或空就不推。目录不存在也不推，不报错。
- wiki 页应保存为 UTF-8（可带 BOM）；`wiki_search.py` 和 `/context` 的词法检索支持 Windows 中文系统（cp936），无需设置 `PYTHONUTF8=1`。返回的路径统一使用 `/`，家目录下仍缩写为 `~/...`。此支持范围仅涵盖词法检索；本篇 shell 安装命令、launchd 和本机模型后端仍按各自的平台要求使用。
- 同一页同一个会话只推一次（ccm 记着）。wiki 改了最迟 5 分钟后检索得到。
- 每轮最多推 5 条：主 wiki 和角色自己的 wiki 轮流各取一条，只有一个库有命中时由它独占。
- 相关度下限：和这一轮的话一个词都不共享的行不推，它占着的名额也不让后面的行补上（宁可少推）。想判得更准，可设 `GATE_RERANK=<重排服务地址>`：gate 向它 POST `{"q": 这轮的话, "docs": [行…]}`，它回 `{"p": [每行相关的概率…]}`，概率低于 0.005 的行不推；服务没起、2 秒没答就按上面的词法判。不设就只按词法判。
- 向量检索（可选，默认关）：在 bothouse 配置里写 `[gate]` 下 `vector = true`，记忆推送除了关键词，再按意思找一路，两路名单用 RRF 合并后照旧推前 5 条；不写或 `false` 就只用关键词，和没有这个功能时一模一样。要先起向量服务：用装了 `torch`、`transformers`、`numpy` 的 Python 跑 gate 目录里的 `embed_svc.py`（默认 `127.0.0.1:9931`、模型 `Qwen/Qwen3-Embedding-0.6B`，地址不同就写 `vector_url`）。向量表跟着 wiki 自动更新（新行算、删掉的行去掉，存盘，重启不重算）。服务没起、表没建完、3 秒没答时这一轮只用关键词。
  - 长期跑的内存：模型空闲 5 分钟自动卸载，下次查询再加载（约 1.6 秒，`EMBED_IDLE` 改秒数，0 = 不卸）；gate 启动时、之后每轮记忆推送都会叫它先把模型加载好（`/warm`，热着时只是清零空闲计时），所以只要频道里有人说话模型就一直在，开新会话那轮不用等冷加载；全家安静 5 分钟才卸。进程内存超过 `EMBED_MAX_MB`（默认 8192，向量和精排两个模型都加载约 4.3GB）先卸模型，还超就退出，交给守护拉起（launchd `KeepAlive`、systemd `Restart=always`）。它是独立进程，回收时 gate 照常用关键词推。
  - 本机实测（Mac，0.6B）：2.67 万行建表约 3 分钟，表约 110MB，每句查询约 20 毫秒，加载着模型时进程约 1.7GB。
- 精排（可选，默认关）：`[gate]` 下 `rerank = true`，记忆推送先拿 30 条候选（开了向量就是两路合并的名单），交给同一个 `embed_svc.py` 的 `/rerank`（模型 `BAAI/bge-reranker-v2-m3`，第一次用自动下载，`EMBED_RERANK_MODEL` 可换）重新排好，再照旧判相关、推前 5 条。服务没起、1.5 秒没答就照关键词顺序推，不报错。LoCoMo 1540 题实测（关键词+向量+精排）答对率比只用关键词高约 14 个百分点。
- 附原对话（默认开，不要模型）：推送的行里带出处引文（`sid8「原话」` 或 `MM-DD HH:MM #频道「原话」`，ingest 写入时就带）时，前 3 条推送行后面接上引文前后各 2 条原消息（每条最多 200 字，只留人说的话：桥附的规矩、wiki 推荐、队友状态、频道补漏、交接，Claude Code 的后台任务通知，定时消息都去掉），从会话记录（sessionlog 的存储，`AGENT_SESSIONS_DIR`）里找；找不到就只推那一句。`[gate]` 下 `sources = false` 关掉。
- 存来龙去脉（可选，默认关，要模型）：wiki 的 `config.json` 写 `"episodes": true` 后，每段会话整理进 wiki，再切成几件事，每件写一段「情节」（谁、为什么、怎么来的、结果），存进 wiki 顶层的 `episodes/<年-月>.md`（数据目录，lint 不按页检查），记忆推送和事实行一起搜。每行带出处引文，推送命中时照样附原对话。做法和提示词照 EverMemOS（Apache-2.0）。每段会话多调 2–3 次模型，走记忆论坛同一条免费路由（`FORUM_THREADS_BASE` 可改）；路由不通或回答不合格就跳过这段，整理照常。LoCoMo 多跳题小批实测严格答对率高约 5 个百分点。
- 用户画像：设 `GATE_PROFILE=<页路径>`（相对主 wiki，或绝对路径）后，那一页「## 现状」一节每个会话推一次（内容变了再推）；不设就不推。
- 经验：主 wiki 里有教训表 `rule-candidates-recurrence.md` 时，它「- 经验：」开头的行和本轮消息共用至少 2 个词才推，最多 3 条，并进上面的页推荐。
- 记忆论坛：推出去的行都带 `[#编号]`；agent 用 gate 目录里的 `memvote.py +编号`（赞）、`-编号`（踩）、`x编号`（撤回）投票，一个角色一条一票，可改可撤。
  票记在 gate 目录的 `votes.jsonl`、`scores.json`，推送记录在 `push.jsonl`。排序照 Reddit 评论的 best：低分（赞减踩低于 -4）的条折叠沉底，不删除。
- 只有 `MEMORY.md` → 域目录（有 `README.md`）→ 主题页这样的页会被检索；根目录的 `MEMORY.md`、`log.md`、各 `README.md` 不算。

## 5. 起 ccm

```sh
bothouse                  # 读 ~/.bothouse/config.toml；或 --config <路径>
bothouse daemon install   # 想关掉终端也一直在线：装成后台服务
```

## 6. 怎么验证

1. ccm 上线：日志里有 `discord: connected`；频道里 @ 机器人说一句，它回话。
2. gate 活着（装好 Python 3.12+ 和 jev 后 bothouse 自动拉起；起不来看 `~/.bothouse/logs/gate.log`）：
   ```sh
   curl -s 127.0.0.1:9930/decide -d '{"content":"你好","busy":false}'          # → {"action": ..., "reason": ...}
   curl -s 127.0.0.1:9930/context -d '{"key":"t","text":"<wiki 里有的一个词>"}'   # → {"wiki": [...]}
   ```
3. 不加载模型的单元测试（仓库根目录）：
   ```sh
   python3 -I bridge/contrib/gate/test_ctxsvc.py && python3 -I bridge/contrib/gate/test_gate_context.py
   ```
4. 群里发一句跟 wiki 有关的话，主 bot 的回答里能看出读过那页；ccm 日志里没有 `gate: context fetch failed`。
5. 叫 sub 的名字（「码农，看下这个」），只有她回；不叫她，她不开口。
6. 结束一个 Claude Code 会话，过一会儿 `cd ~/wiki && git log -1` 能看到整理进来的提交。

## 附录 A：手写 TOML（不用向导时）

向导写的就是下面这些。只有不想用向导时才手写：先跑一次 `bothouse` 让它生成 `~/.bothouse/config.toml`（Ctrl+C 退出向导），
再往里加 `[[projects]]`（每个 bot 一个 project；完整示例 `bothouse config example`，`# ---- maomao fork` 那段有每一项的说明）：

```toml
[[projects]]
name = "lead"                                  # 主 bot
gate_url = "http://127.0.0.1:9930/decide"
team_status_dir = "~/.bothouse/team"
team_name = "协调员"
team_status_inject = true                      # 每轮开头附上队友在忙什么
life_page = "~/wiki/my-days.md"                # 可选：角色「现在的样子」页，每轮（含定时）附在消息前，角色有变化直接改这页
[projects.agent]
type = "claudecode"
[projects.agent.options]
work_dir = "/path/to/your/workspace"
[[projects.platforms]]
type = "discord"
[projects.platforms.options]
token = "<主 bot 的 token>"
allow_from = "<你的 Discord 用户 ID>"
group_reply_all = true                         # 群里不 @ 也听（由 gate 判断回不回）
share_session_in_channel = true
allow_bots = "<sub 的 bot 用户 ID>"             # 队友 @ 我才开一轮，没 @ 只当上下文
team_lead_bot = "<主 bot 的用户 ID>"

[[projects]]
name = "coder"                                 # 一个 sub
gate_url = "http://127.0.0.1:9930/decide?bot=coder"   # ?bot= 要和团队文件 subs 里的 key 一样
gate_fallback = "context"                      # gate 挂了只听不说，不会所有 sub 一起开口
team_status_dir = "~/.bothouse/team"
team_name = "码农"
[projects.agent]
type = "codex"
[projects.agent.options]
work_dir = "/path/to/your/workspace"
[[projects.platforms]]
type = "discord"
[projects.platforms.options]
token = "<sub 的 token>"
allow_from = "<你的 Discord 用户 ID>"
group_reply_all = true
share_session_in_channel = true
allow_bots = "<主 bot 的用户 ID>"
team_lead_bot = "<主 bot 的用户 ID>"
```

token 不要提交进任何仓库。`~/.bothouse/config.toml` 只放在本机。ID 怎么拿见[线 2 附录 A2](connect-discord-feishu.md#a2-拿-id)。

## 附录 B：从源码编（开发用）

要 Go 1.25（版本见 `bridge/go.mod`）；带网页向导还要 Node。在仓库根目录：

```sh
cd bridge
make build          # 带网页向导的完整版，约 3–5 分钟；npm 和 go 打印的一堆警告、downloading 行可以忽略
make build-noweb    # 不要网页时（不用 Node）；setup apply 命令照样能用
```

编出来的是 `bridge/bothouse`。
