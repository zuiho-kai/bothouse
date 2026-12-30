# bothouse 软件架构

## Next Mac 整包

[Next Mac 工作流](../.github/workflows/next-mac.yml)用 `nextmac` 构建应用，将 Next 的 JavaScript 打包为 `Resources/next/core.js`。网关进程用 macOS 的 JavaScriptCore 运行它，通过系统 SQLite 继续读写数据目录中的 `next/native.sqlite`。所有项目共用这套运行环境，按项目隔离记录。Next 不再启动 Node 子进程。Mac 安装流程使用带进程号和期限的 `run/next-clock-hold` 暂停旧进程的时钟。通过原时钟键和到期时间交接周期任务，保留原执行去重标识。

```mermaid
flowchart TD
  IM[原聊天] <--> G[Go 网关核对权限和会话]
  G --> Q[Next 队列和执行许可]
  T[Go 解析计划并设置唤醒] -->|登记期限| C[Next 时钟]
  C -->|到期项和下次唤醒时间| T
  T -->|到期任务| Q
  Q -->|获准执行的版本| E[Go 调用执行器或脚本]
  E -->|状态和已报用量| Q
  E -->|核对当前回执| G
  UI[管理页 Next 项目任务] <--> API[Go 管理接口]
  API <--> Q
  Q <--> DB[(SQLite)]
```

- **时钟**。周期计划、一次性定时器和心跳共用一个系统定时器。Go 保存计划和回调，计算日历日期。Next 在内存中按期限选出到期项。手动执行和事件触发不等待日历时点。
- **执行**。普通聊天新轮次、定时模型调用和脚本须取得 Next 许可。会话忙时，需要另起一轮的定时任务先登记排队，取得会话后再申请开始。排队不算完成。原生层保留传输、会话、工作区和执行器适配器。

[项目委托](../README.zh-CN.md#next-mac)按项目、平台、会话和发送人区分。群内须单独点名，访客和机器人不能发起委托。有效的 `disabled_commands` 可禁用单条命令或以 `next` 禁用整组。后台执行拒绝额外的交互式授权请求，沿用 CLI 已有的直接执行权限。改口后旧版不能覆盖新版结果，取消不会撤销已发生的操作。

管理页 `/tasks` 在 `next_ready` 为真时显示「Next 项目任务」。[管理接口](../bridge/core/management_next.go)要求 Bearer 认证。可按项目筛选进行中和待验收任务，查看委托历史版本。只有已完成、尚未验收的当前版可通过或退回。Next 队列只为明确委托保存要求、结果和判定。普通聊天与定时任务只保存运行信息和已报用量，原会话记录规则不变。

### Discord 开发委托

前台会话空闲时，桥为本人发给可编辑 Claude Code 或 Codex 角色的文字请求签发本轮票据。Discord 可随同这条请求附送文件或图片。群内发送人还须是已配置的管理员且只 @ 该角色。原会话的 API 模型在同一轮理解意图。普通聊天直接回答，管理已有定时安排走原调度工具。引用、否定和假设不授权执行，意思不明时先问清。

- 现有项目、PR、issue 和联网操作留在原会话。独立文件交付或明确要求在后台处理的离线文字任务才使用 `propose_work`。文字任务须随调用引用本人要求后台处理的原话。模型根据完成及核验所需的访问条件选择环境。初次派工、确认和改口由结构化工具标明环境。需要实时访问或更改现有项目的请求留在原会话，单独处理已提供的材料可以离线派工。标题与原文不参与关键词匹配。桥复核本轮来源和权限，队列核对分工，将派工和消息去重放在同一事务中。群内交付文件时先询问附件能否公开，等本人确认后入队。放弃或重启会使待确认提议失效。
- `follow_work` 跟进已有委托。桥按本人、项目、平台、会话和原代理确定本轮候选，普通消息不附带旧委托标题。直接回复有效回执时，桥只提供对应版本的序号。其他单项追问先用 `lookup` 查询本轮序号和标题，再选择目标。查询不消耗票据，查总进度无需选单。桥与队列复验来源、权限和当前版本。查询和本人验收沿用相应命令的权限，不要求启动开发进程。查询单笔进度的回执可直接回复，不能用作终稿送达凭据。改口把本人新增要求附到原要求和验收条件后，冲突处以新要求为准。分工、文件名和参考路径保持不变。原显式改口命令仍替换完整要求。

```mermaid
flowchart TD
  A[原会话本人消息] --> B{原模型判断意图}
  B -->|普通对话、仓库操作、联网或定时管理| C[沿用原会话和工具]
  B -->|独立离线任务| D{在群内交付附件}
  D -->|否| F[Next 队列领取当前版]
  D -->|是| P[询问是否公开附件]
  B -->|follow_work| E{复验目标和权限}
  P -->|本人跟进| B
  E -->|确认或明确重做| F[Next 队列领取当前版]
  E -->|执行中改口| G[停止旧版并更新要求]
  G --> F
  E -->|查进度或结果、放弃、取消| H[原会话回执]
  F --> I[作者在新版目录开发]
  I -->|要求复核| J[独立复核会话]
  I -->|文字任务返回 BLOCKED| M[记为失败并回复具体原因]
  I -->|完成且无需复核| K
  J -->|可修正且符合本人确认的返修安排| I
  J -->|实跑记录与文件摘要匹配| K[在原会话交付最新版结果]
  K -->|本人明确签收或退回| B
  E -->|验收| L[记录结论，退回后等待重做要求]
```

交付前，桥复验权限和当前版本。Discord 适配器核对原消息和原频道，只在终稿回执附上已核对的文件。主动回复只发结果或失败原因，查询进度或结果可看各版用量和费用，不重发附件。明细从原始耗时中拆出前台处理和后台执行，接单后总耗时按入队至结束的时间差计算。缓存读取量计入输入，并在明细中单列。

桥将提议所附的原件保存在私有数据目录。每版按原摘要校验并复制给作者和复核者。多文件交付按作者清单从项目目录收集普通文件，生成 ZIP 和同源复核目录。独立复核运行该目录下的项目并核对 ZIP 摘要。Discord 保存按项目和原消息来源索引的任务编号、版本，不保存回复正文。重启后可继续跟进已入队任务，待确认提议仍仅在内存中。

回复回执时，Discord 适配器核对本人、频道、机器人和对应回执的消息标识。桥只允许跟进匹配的版本，操作依据只取本人新增文字。

执行端只拿本次要求和职责。作者与复核者各用独立的新会话，可用同一个 CLI。复核者只读，不能改稿。复核结果需要成功的工具事件、观察值与文件摘要。回执来自工具输出，检查是否覆盖了真实要求仍需独立验收。所有步骤共用一个任务编号，`work_usage` 保存按版汇总和各步已报告的数据。费用来自执行端，不能推算服务商账单。改口会新建作者目录。多文件开发中通过原会话改口时，桥将同一单上一版仍在开发的项目文件复制到新目录的 `draft/project/` 供作者参考。复核与交付只读取新版 `project/` 中清单列出的文件。

## 可选的个人助手预览

`next/start.mjs` 启动[独立预览](../next/README.md)，使用本机 HTTP 和单独的 SQLite 文件。预览不会自动接管已配置的项目。

[项目试迁](../next/docs/transition.md)由 `next/migrate/project.mjs` 在内存预检，指定输出时仅写全新目录。笔记只读取顶层。单独选择 wiki 副本时，文库用全角斜杠保留层级，网页只在当前账号的资料列表中查找相对链接。账号、频道和调度仍由旧版管理。[单私聊交接](../next/adapters/IM.md#旧桥保留网关时交接一条-discord-私聊)复用旧网关。Next 只取旧端跳过的消息，核对私聊双方，等即时回信投递后才向旧项目的已答记录追加该输入编号。停止时排空在途回信，交还未确认编号。

预览版的 `app.mjs` 只在服务入口装配身份、会话、住户、任务和适配器。网页和私聊使用同一套账号与角色，公开字幕只接受主动发布的台词。`conversation.mjs` 决定本轮需要的事实、资料或回执，`work/` 负责有版本的后台委托。个人设备上的前台对话跟随请求结束，后台委托通过持久化回执恢复。两条路径共用设备绑定。

对话里的新委托有两个入口。显式命令和表单直接检查权限。开启智能接单时，`adapters/models.mjs` 解析前台请求中的单个原生工具调用。`delegation.mjs` 只保留原会话最新的待确认提议。本人确认时复核模型连接，单人交给现有队列，多人进入蜂巢。提议本身不能执行代码、设置目录或授权编辑。重启会丢弃未确认提议，已提交的工作仍保留。中文自动新建委托仅供显式启用旧兼容方式的账号使用。

提醒和改口的自然语言预览共用原会话的提议。确认时重新核对时间、目标编号、当前版本及执行状态。显式命令按编号操作。个人模型任务的交付状态和人工判定分开保存，`work_verdicts` 以账号、编号和版本关联回执，保存说明不会重新派工或更新知识库。

在网页添加的模型连接有独立标识。重启后恢复原连接时沿用标识。主动删除再连接会获得新标识，即使显示名没变。排队任务、后续汇总和蜂巢成员按原标识执行。连接已移除时不再把原文交给替代连接。静态配置文件由操作人管理，改动配置前应先核对在途任务。

蜂巢通过 `hive/workflow.mjs` 校验负责人、分项、验收标准和派发上限。`hive/coordinator.mjs` 以数据库里实际派发的任务计次。成员回执与人的验收结论分开，任务改版后重新核对。包含验收的群记录留在原服务。可在界面编辑并下载不自动带出对话正文的简报。流程图和复验入口见[接续记录](../next/docs/continuity.md)。

`next/adapters/models.mjs` 在解释工具提议和判断文本是否截断前提取用量，只保留输入、输出与缓存计数。本机原生 Codex 取 `turn.completed` 的整轮用量，回复只取最终消息。Codex 和 Chat Completions 的读缓存已计入输入。Anthropic Messages 的输入另加读、写缓存。前台计数随本轮回复保存，后台按账号、任务和版本写入 `work_usage`，验收群从本地队列汇总。计数不进入下轮提示，也不改变派发上限。

同一个角色可以参与两种不同的对话。私聊通过 `conversation.mjs` 读取当前用户、当前角色的个人约定和必要对话。只有用户点「一起聊」时才加载 `gather.mjs`，每位受邀者通过现有任务队列各回复一次。话题、显式保留的上一轮节选和该角色自己的设定是这一轮的全部输入。结果留在共居空间，写入共同记录需由用户确认。多模型分工则由 `work/collaboration.mjs` 在所有分项返回后发起一次汇总，按任务编号与版本保留依据。

每位用户独立绑定网页、私聊、设备和模型。多人配置下的 CLI、命令及工作目录仅放在个人执行端。桌面小窗请求专用的角色视图，排队、进度变化不会触发它下载任务正文。模型答复和实际运行回执分别展示。

新增接入时运行 `node --test next/test/*.test.mjs`。`boundaries.test.mjs` 会检查普通本地聊天实际加载的模块，`ordinary.test.mjs` 会检查角色数量、日程和后台任务有没有增加一次普通对话的模型输入或调用。`gather.test.mjs`、`snapshot.test.mjs` 分别检查共居话题和客户端读取范围。可在有 Chrome 和 Playwright 的开发机运行 `node --test next/test/browser.cjs` 复测用户操作。

## 模块总览

按 develop 2026-11-27 核过（行数不含测试）。每个模块的「符号 文件:行」见代码地图。

```
                 聊天平台（Discord / 飞书 / QQ / Slack / Telegram / 企微 / 微信 / 自建网页 / DSH 聊天页）
                                   │  收发消息
                     bridge/platform/*  ── 只依赖 core（接口）
                                   │
  bridge/cmd ──起桥、装配──▶  bridge/core（Engine、会话、团队模式、管理 API、向导）──▶ bridge/core/team
     │  命令行 send/cron/…          │  每轮注入、gate 对接           ▲
     │                             │                               │ HTTP（/decide、/context）
  bridge/config                bridge/agent/*  ── 只依赖 core     bridge/contrib/gate（Python：谁接话、上下文、记忆论坛、任务板）
                                   │  起本机 CLI / ACP                     │
                    Claude Code、Codex、Gemini、DSH……           ~/wiki（bridge/contrib/wiki 整理）
                                   │
            bridge/contrib/hooks（CLI hook）、bridge/contrib/lead（派活脚本，桥写到数据目录 runtime/lead）
```

| 模块 | 行数 | 职责 | 入口 | 出口（对外接口） |
| --- | --- | --- | --- | --- |
| `bridge/cmd/cc-connect` | 1.9 万 | 主程序、全部子命令 | `main.go` `runMain` | 命令行；经 api.sock 调运行中的桥 |
| `bridge/config` | 0.7 万 | config.toml 结构与默认值 | `config.Load` | 给 cmd 装配 |
| `bridge/core` | 14 万 | Engine 消息主链路、会话、团队模式（工作区、任务板、交回、看门）、额度、管理 API、安装向导 | `Engine.handleMessage` | `Agent`/`Platform` 等接口（`interfaces.go`）、api.sock、管理 HTTP |
| `bridge/core/team` | 0.2 万 | 等外部的事件叫醒 | `wait_external.go` | 被 core 调用 |
| `bridge/agent/*` | 3.6 万 | 每个 CLI 一个目录：启动、事件、权限、会话恢复 | 各包 `New` 注册到 core | 实现 core 的 `Agent` 接口；dsh、devin 复用 acp |
| `bridge/platform/*` | 3.9 万 | 每个平台一个目录：身份、收发、卡片 | 各包 `New` 注册到 core | 实现 core 的 `Platform` 及可选能力接口 |
| `bridge/web` | 2.4 万 | 管理网页（TypeScript），编译进二进制 | `src/App.tsx` | 管理 HTTP |
| `bridge/contrib/gate` | 0.9 万 | 可选 Python 服务：谁接话、每轮上下文、记忆论坛打分、任务板 `board.py` | `gate.py`、`ctxsvc.py` | HTTP；本机线上副本在 `~/.bothouse/gate-exp` |
| `bridge/contrib/lead` | 0.25 万 | 派活与交回脚本：th、board、later、merge-gate、safe-restart | 各脚本 | 由 `embed_lead.go` 内嵌，桥写到数据目录 `collaboration/runtime/lead` |
| `bridge/contrib/hooks` | 0.5 万 | 各 CLI 的 hook：`run.py` 统一入口、守卫、代码地图注入与回填 | `run.py` | 由 `core/agent_hooks.go` 装进各 CLI |
| `bridge/contrib/wiki` | 1.4 万 | 记忆 wiki 整理程序 llmwiki（ingest、dream、反思、画像） | `llmwiki/ingest.py` | 写 wiki 目录 |
| `bridge/contrib` 其它 | 0.4 万 | discord-voice 会议助手、routine 定时、tools、qq-gate、task-events、cwip-example | — | — |
| `dsh/` | 1.8 万 | DSH 插件：collab 协作网关与成员（`collab/`）、聊天页（`packages/client-ui-discord`） | `collab/plugin.mjs` | 打包副本在 `bridge/core/dsh_bundle`，改 `dsh/` 后同步 |
| `plugins/` | 5.7 万 | desktop-pet 桌宠（Electron 应用，5.6 万）、bothouse-role-* 角色事件样例、template | 样例插件 `index.mjs`；桌宠见其 README | 读桥的角色事件 SSE |
| `role-household/rh` | 0.5 万 | 自建网页频道 hub，经 cloud_web WebSocket 接角色 | `rh/hub.py` | 发版时 `make hubsrc` 嵌进二进制 |
| `integrations/`、`jiuwenswarm/` | 0.2 万 | DSH/QQ 集成补丁、[Muse 的 ACP 外壳](../integrations/muse-acp/README.md)、九问 swarm 插件包 | — | — |

依赖方向：cmd → core、config、agent、platform；agent 和 platform 只依赖 core（及 core/model），彼此不互相导入；core 不导入 agent 和 platform。Python、Node 部分和 Go 之间只走 HTTP、api.sock、文件和子进程。

Each `[[livestream_rooms]]` entry owns its inputs, model endpoint, optional topic and stage target. The bridge starts each enabled input independently of project engines. Legacy project entries use the same startup path until explicitly moved. Each source uses `bridge/platform/livestream` for admission, queueing, reconnects and isolated public model turns. A room shares settings across sources while each keeps a separate queue. The authenticated `/livestreams/rooms` endpoint returns a credential-free view and handles creation, migration and public settings. The setup wizard checks credentials against a store scoped to one room. Room tests and live turns POST to the configured HTTP(S) Chat Completions URL without following redirects. Legacy port-only rooms and the older catalog action use loopback. The room editor stores header values in the secret store and exposes only a presence flag. Saved headers apply to the exact room and URL. The selected server receives the public topic and admitted chat during live turns. See [livestream chat](platforms/livestream.md).

The visible dashboard polls the authenticated `GET /api/v1/livestreams/status` endpoint every two seconds. The management server matches saved inputs to running listeners by room or legacy project, input kind and ID. Each listener snapshots its status and pending queue separately. A refresh restarts one input attempt while dispatch continues. The panel receives fixed error categories and admitted messages only.

A configured multi-character room selects a public pet using viewer mentions. The pet host has one playback FIFO shared by all participating pets across public-stage and private desktop replies. Each enqueue event's pet and destination select a playback consumer, event stream, playback receipt and audio handling. Private replies require an authenticated desktop stream. The queue advances after the active playback completes or its receivers disconnect. The bridge signals generation per selected pet with an opaque turn ID. The host tracks the turn through synthesis and uses the live player's speech updates for optional desktop mirroring. Only the pose travels to the private player. Mirrored poses never occupy the queue or acknowledge playback. See the [reply playback API](platforms/livestream.md#reply-playback-queue-api).

单文件最大（不含测试）：`platform/feishu/feishu.go` 6704 行、`contrib/wiki/llmwiki/ingest.py` 6274、`core/i18n.go` 5164、`config/config.go` 4400、`core/setup_wizard.go` 3068、`contrib/gate/board.py` 2830、`core/team_workspace.go` 2586、`cmd/cc-connect/main.go` 2504。

## 会话与进程寿命

桥进程除配置锁外，在初始化共享状态前还须持有 data_dir/.instance.lock 的文件锁；配置不同但指向同一实际目录的实例不能并行。首次设置向导和 web 向导也持有此锁，同进程转入正常运行时沿用。向导保存项目保持 data_dir 不变。管理 socket 拒绝替换可连接的端点，关闭时只删除自己创建的 inode；新版本也会避让先启动的旧版本。旧版本不认识目录锁，仍须避免在新版本之后启动旧入口。

原生会话号和历史属于对话，agent 进程属于轮次。支持 `StrictResumeAgent` 的适配器，在轮次结束、队列为空且没有后台任务或存活子任务时关闭进程；发送失败也结束进程，下一条消息按保存的会话号恢复。ACP 还须通过 `ResumableSession` 暴露服务器实际声明的恢复能力。未提供这些能力的适配器保留原有关闭策略。

领取进程与关闭进程共用交互状态锁和关闭令牌；前台持有进程期间，后台完成事件不能安排或执行关闭。最后一次队列检查和会话解锁同时释放进程归属，随后才安排关闭；一旦进入关闭，下一轮等待实际 `Close` 完成再恢复。关闭只释放进程，不重置对话；期间排队的消息交给新状态继续处理。后台任务完成事件也走同一个轮次收尾入口。

## 角色与插件

DSH Channels discovery first reads the channel data directory's private `collab.owner.json`. A live owner PID and a validated loopback HTTP origin select the Channels transport, which authenticates with `X-Collab-Local` for state, member management and event streams. New connections re-read the record to follow host restarts. Missing or invalid records use the existing shell launch-record and log discovery. The local credential is scoped to Channels routes and stays inside the management server; DSH shell proxy authentication still uses its launch token.

管理 API 的角色 SSE 聚合桥接实际会话忙闲/智能体事件与 DSH 原生状态/事件流，角色键按来源隔离；连接先发快照，重连恢复当前状态。角色插件绑定独立存入数据目录 plugins/role-bindings.json，不改变 DSH 的全局插件加载和开关，不内置形象素材。字段、多会话规则及实测边界见 [角色事件接口](plugins/role-events.md)。

桌宠对话按绑定的 bridge 角色在项目会话存储里使用独立键。桌宠宿主通过带令牌的本机接口转接到 bridge socket，桌面适配器把消息交给普通聊天入口，沿用命令、审批、排队、空闲重置和上下文续接。适配器将普通文本输出通过本机事件流送回桌宠，角色事件流保留工作状态。历史由 bridge 会话提供，桌宠设置中的删除只隐藏显示记录。

Each desktop chat turn carries the original message in its reply context. The private desktop reply stream and the pet's `/broadcast` route carry it separately from the answer. The host bounds the preview and submits the user reply with its target pet to the shared playback queue when a standalone desktop player is connected. The desktop renderer uses the per-pet preview setting and reports completion after speech or the text-only bubble interval. With no desktop player, the existing pet-state reply delivery is used.

管理 API [`GET /api/v1/activity`](../bridge/docs/management-api.md#get-apiv1activity) 为任务追踪插件提供当前运行状态的快照。桥接项目汇总主会话、工作区会话和正在执行的转交任务；DSH 按频道列出正在工作的成员。接口返回活动元数据，DSH 读取失败时仍返回桥接项目的状态。
管理面板的任务追踪页轮询该接口，按不透明频道标识汇总会话，并用桥接转交的来源与执行频道绘制方向。

## 原生引用回复

平台可选实现 `MessageReplySender`，由平台验证目标消息属于当前会话。`send --reply-to` 经既有 `/send` API 和 `Engine.SendToSessionWithOptions` 调用该能力；不支持时返回错误，普通发送不变。公共入站边界只向具有该能力的平台提供消息 ID 和使用说明，因此 DSH / ACP 等不加载系统提示的后端同样能发现命令。QQ 的 `get_msg` 补取位于适配层，保留原作者、正文和 `Message.Reference`；原文不可读时保留引用 ID 并明确标记缺失。核心不判断平台或模型名称。

## 频道模型与推理强度

运行时选择按执行会话键写入 ProjectStateStore 的 `session_model_overrides`，模型与推理强度分别合并，未设置字段沿用配置。模型优先级为频道运行时选择、`session_models` 配置、现有目录工作区/项目默认值。原目录工作区覆盖继续兼容；切换频道不再调用共享 Agent 的模型/强度 setter，也不改 provider 或项目配置。

Engine 在普通启动、严格恢复、恢复失败后的启动及 relay 启动中，通过 context 传入不可变 SessionSettings。各支持切换的适配器在复制 provider 默认值后应用这份设置；Codex 原生压缩也显式接收模型与强度。CLI 切换排到下一轮应用，持久化失败则保留旧选择及排队请求；成功后只回收目标进程，保留原生对话编号和历史。空闲进程再次启动时比较快照，强度单独变化也会重建。

## 模型额度归属

角色列表只标识 API 接入，不等待上游余额查询。经管理鉴权的 `GET /api/v1/roles/{name}/balance` 读取当前接入保存的凭据，返回金额和币种；密钥留在服务端。桌面端异步加载余额，DSH 通过成员额度接口读取，两端共用底栏与数据类型。New API 仅接受明确的账户余额及换算单位，DeepSeek 读取账户余额接口；令牌限额、累计消费及缺失数据不作为余额。API 接入查不到时显示余额未知，订阅接入继续显示测得的窗口与重置时间。

团队可派判定复用 quota-cooling 中的 probe_status，并用 probe_scope 绑定产生证据的后端、账号和额度池；原 scope 仍只标识待处理的额度接管。成功终态回复或有效用量测量提供可用证据，期限经过本身不代表恢复。team heartbeat 发布 quota_status 和 cooling_until；队友提示、看板、语音台、自动接手、任务派单与审稿分配共用判定，缺失或未知证据先不派活，忙闲信息独立保留。旧版本状态文件缺少额度状态时按未知处理。任务派单先检查已有回执，再用锁外读取的额度证据决定是否创建新回执，避免查询旧结果触发执行或任务锁与额度锁互等。

额度冷却按后端、账号凭据来源与实际共享额度组记录，路径为数据目录下的 `quota-domains/<归属摘要>.json`；摘要包含凭据身份但不会保存原始凭据。同一个数据目录内的角色共享期限，进程内串行合并并原子落盘。角色原有的 `quota-cooling/<角色>.json` 继续保存交接回执。不带密钥、地址、环境变量凭据和请求头凭据的 provider（订阅登录）按当前登录账号归属，换号不继承旧冷却。冷却期限只是预测：真人点名或回复该角色的消息会照常发给后端试一次，后端正常回答即解除冷却，仍报额度用完就按新报错重新记；机器人、定时任务和交接唤醒照旧等待。一个数据目录仍须由一个桥接进程写入。

适配器通过 `QuotaScopeProvider` 提供已知额度组；Antigravity 沿用既有 native/cloud quota 解码器的 Gemini 与第三方组，只有提供方报告独立 Argon bucket 时才分离。Codex 使用既有 OAuth account_id 与账号级额度。没有共享组证据的后端按凭据来源保守共用，模型名不同不构成独立额度证据。第三方 API provider 按端点和凭据身份隔离，同一凭据的模型不擅自拆池。

`UsageWindow.QuotaGroup` 保留提供方窗口的机器可读归属；空值继承本次目标额度组，`account` 是约束所有模型的账号父额度。Claude 订阅模型 ID 与提供方模型周窗口归一到同一族键，核心不解析显示名称。结果观察、恢复探测和旧记录准入只消费目标模型及账号通用窗口；目标模型无法归属时保守保留全部约束。账号通用冷却对各模型生效，目标模型的成功终态可清除其模型域及账号父域，其他模型独立冷却保留。

Claude 的团队心跳复用上次确认的账号，不启动 `claude auth status` 或钥匙串查询。在向导登录成功、切换桥内账号、实际额度异常和到期恢复探测时刷新；向导只刷新本次登录的凭据目录。实际使用前仍验证凭据。已知凭据文件变化时丢弃缓存，只读取文件元数据，不解析凭据。外部改动只有钥匙串可见且桥收不到通知时，空闲显示是上次观测，下一次实际使用先重查；查不到账号按未知处理，不把旧会话的额度结果转记给新账号。

旧角色级记录无可靠来源，保留为未知归属限制。只有目标模型的成功额度测量才豁免该目标，探测失败或空报告不豁免，也不宣称有额度。豁免与原期限同时保存，切回未经验证的旧目标仍受限。team heartbeat 分开保存容量冷却、旧额度限制与已归属额度，避免重启重新扩散到整个角色。会话和异步页脚探测固定发起时归属，避免迟到结果污染新目标。

DSH 首次向导另走 /setup/dsh/status 与 /setup/dsh/install，复用 dsh/install.sh 安装 web profile；不写 bridge 的机器人/CLI/人设配置。安装后交接 dsh web 启动命令，后续配置归 DSH 页面。安装器及插件资源当前从源码目录定位。

没有项目的设置模式监护已经打开过的 DSH web 宿主：根据既有 ready/starting 状态在桥启动时恢复，随后间隔五秒检查退出；恢复复用面板的 gate 端口准备和串行启动、归属校验及孤儿接管逻辑。首次未打开的安装及应用自管的桌面宿主不由此启动。设置模式结束前取消并等待监护，独立宿主仍可在桥退出后运行。

bothouse 把聊天平台与本机智能体连接起来，在会话层增加团队协作、进展反馈与可选的共享记忆。平台入口、模型后端和记忆目录分别配置。

## 消息如何流动

```mermaid
flowchart LR
  P[Discord / 飞书 / 自建网页频道] --> A[platform 适配器]
  A --> E[Engine 与频道会话]
  E --> C[agent 适配器]
  C --> L[本机 CLI 或 ACP 智能体]
  L --> C
  C --> E
  E --> A
  A --> P
  E <--> G[可选 gate]
  G <--> W[共享 wiki]
```

接入 DSH 智能体的 ACP 协议与接入 DSH 网页聊天入口是两个方向；后者通过 DSH 原生插件安装，向导负责首次安装与交接启动命令。

ACP 已接收的 prompt 通过同一事件流依次报告文本、工具与终态。RPC 失败、严格恢复校验失败和识别出的后端错误只产生一个 `EventError`，不再同时作为 `Send` 错误返回；发送前的会话校验与会话关闭取消仍由返回值报告。这样 Engine 不会在处理工具事件前先从另一个出口结束本轮。

ACP 的原生图片块在适配器入口校验 MIME、base64 和单附件大小，并随成功的 `EventResult.Images` 交付；取消或失败的 prompt 不发布暂存图片。Engine 沿用附件开关、输出授权和平台 `ImageSender`，图片发送失败按失败结束且不重放模型请求；只有平台确认已送达的媒体才允许空正文安静收尾，工具调用本身不算公开答复。

终态的正文来源由适配器显式标明：`EventResult.StreamedContentBytes` 是 `Content` 开头已经作为本轮 `EventText` 发出的字节数，剩余部分才是新增正文；零值保留独立定稿、错误或改写的语义，空正文沿用文本事件。iFlow 在同一锁下快照累计正文及实际流出的字节数，工具结果兜底和超时说明不计入已流出前缀。Engine 将新增尾部纳入文本账本，按已交付段游标收尾，不按正文相似度猜测来源。

预览的 `MaxChars` 只限制动态草稿。冻结为永久消息时提交完整正文，成功后才脱离预览并推进已交付段游标；提交失败则返回错误并结束该轮交付，不把截断草稿记成完整正文。事件流关闭时，未交付尾段仍由它的活动预览定稿，避免预览保留后又另发同一尾段。

容量错误的整轮重试只用于尚未出现工具事件的轮次。工具可能已经改变外部状态，无论工具消息是否展示，都不自动重发该用户提示，也不将其放回队列或冷却重投；失败正常报告，后续明确请求继续处理。模型内部的请求级退避仍归后端管理。

DSH 忙时插话（steer）要给 dsh-acp 打 dsh/runtime-patches/dsh-acp-steer.patch（dsh/install.sh 打，桥启动时 bridge/agent/dsh/steer_heal.go 自动补），对端握手声明 `dsh/steer` 后适配器才走插话，否则排队。

子 Agent 状态仍由适配器采集，经可选 core.SubTaskReporter 交给现有表格渲染。Codex 原生协作事件直接映射；DSH 由 ACP 自有通知通道转发生命周期元数据，父会话 ID 与运行 ID 共同隔离事件。core 不解析各后端协议，普通工具完成不代表子任务完成。见[集成说明](../integrations/dsh-acp-subtasks/README.md)。

## 工作区与数据归属

DSH 自定义成员头像由 collab 的 owner 专用上传接口接收：浏览器缩放为 256×256 PNG，服务端检查 PNG 文件头、IHDR 尺寸和 256KB 上限，原子写入 `<dataDir>/avatars/<memberId>.png`，成员记录只存 `upload:<memberId>.png`。图片通过 owner 鉴权的静态路由读取；成员事件携带缓存版本，替换后列表和历史消息同步刷新。恢复默认或删除成员会清理本地图片。

core 通过接口使用后端能力；agent 与 platform 适配器不互相导入。模型会话归各后端所有，共享 wiki 保存有来源的记录，凭据与运行数据留在仓库之外。

工作区平台可选实现 `TeamWorkspaceShelver`：所有工作区（空着的、在用的）放在平台自己的一个分类里，认领时不搬回。Discord 是「工作区」分类：新建直接建在里面，老的由 core 在列池子、认领、释放时挪进去，旧版「空闲工作区」分类首次列频道时清空并删除；`TeamChannel.Shelved` 保留共享池的复用与编号语义；搬动失败只记日志，其他平台沿用原流程。

工作区编号全局唯一（整个池子里不重号），但复用只在本频道内：空闲的工作区仍属于它的聊天频道（DSH 按 `rooms.parent_id`，Discord/飞书按最近一次交接的频道），只有这个频道能再认领；别的频道派活时新建或排队，不改挂（#762）。

## 团队与记忆

长程目标与独立难档交接在任务板保留初始要求和经核实的用户补充。`team_goal_closure.go` 在交回时绑定目标版本、交接和执行模型，异模型验收逐项填明证据。投递成功后将结果写入团队目录的 `closures`，阶段结果通过现有目标跟进机制续办，终验凭据由 `board.py` 在关单锁内核对。已送达但尚未完成状态变更的记录在重启时继续收尾，避免重发。

工作区的 `relay discuss` 按当前交接核实归属，从原事项读取用户原话，调用已有成员可用性与转话机制。意见保存在数据目录的 `team-discussions`，按事项编号和原话摘要复用。公开试播只订阅独立的舞台事件。设备控制单独读取当前聊天身份，经本机套接字送到绑定的设备服务。见[操作与边界](secretary.md)。

本机 gate 的桥成员表由已加载配置里的本机 gate 项目生成：启动、配置重载和角色热加载时同步到 gate-team.json。成员名、项目别名、工作目录和可从平台配置解析的身份跟随项目；已有手工别名、协作字段及 DSH 原生成员保留，已移除的桥项目退出名单。gate 的候选列表、历史作者识别和判定入口共读这份表；名单有变化时重载本进程管理的 gate。

Discord 任务论坛以服务器与来源聊天频道的现有类别寻址，同类频道共用论坛，未归类时只提示归类并保留任务板。共享的 task_forum.json 将任务编号绑定到帖子、父论坛、创建角色和原聊天频道；频道移动只影响新任务的发帖位置，旧帖依保存的身份继续更新、回话和归档。历史服务器级论坛映射保留供旧帖恢复。入站消息保留原频道会话与帖子回执的不同目标。类别帖的收口按实际论坛归属计算；旧全服论坛中的待拍板帖按保存的原来源频道当前类别计数，并附原帖链接，来源不存在或未归类时不计入类别汇总。状态仍只来自任务板。

QQ 独立手写记忆可经 [qq-memory-quote](../integrations/qq-memory-quote/README.md) 接入受控提交：现有 macOS 沙箱内的 DSH 及全部子进程对记忆只读，文件编辑器通过本地接口提交候选；沙箱外的服务读取 people_said 可信来源，按项目/会话/人物核对后原子发布。来源查询绑定会话 capability，不能用模型自报的作者或 user 角色代替真人身份。它约束新记忆写入，不替换现有记忆布局或读取/回复的场景隐私策略；未接入的启动器仍沿用旧行为。

成员身份与模型后端分开：多个成员可以指向同一模型或同一种 CLI。DSH 频道的绑定键是「成员 ID × 频道 ID」；原生成员创建独立的内部 DSH Session，本机 CLI 按成员创建实例并按频道维护 ACP session。不会以模型名或 CLI 类型作为成员唯一键。

独立会话并不隔离工作文件、操作系统权限或长期记忆。频道历史是显式提供给成员的共同输入，wiki 检索和共享文件也是信息传递路径；频道文件夹（#2751）：频道可绑一个主文件夹和若干附加文件夹，存于 `room_settings.workspace_path` / `extra_paths`（启动配置写 `rooms.workspace_path`，不覆盖界面选择），工作区继承父频道。插件发给成员的消息帧带 `work_dir` / `add_dirs`，没选文件夹时不带；桥（`core/channel_folder.go`）按文件夹为每个成员开独立的 agent 与会话库，工作目录就是频道文件夹，换文件夹开新会话、换回接回原会话。成员的人设和 hooks 仍取自它自己的角色目录：Claude Code 用 `--add-dir` 加 `CLAUDE_CODE_ADDITIONAL_DIRECTORIES_CLAUDE_MD=1` 与 `--settings`，Codex 把 `AGENTS.md` 放进提示前言、角色 hooks 放进自己的 `CODEX_HOME/hooks.json`，DSH 用角色自己的 `DSH_AGENTS_HOME`。频道文件夹不能是任何成员的角色目录。没选文件夹的频道，成员在自己的角色目录工作。频道头部显示的权限是成员实际运行的模式，第一期只显示、不改。主角色同样按 `room_settings.lead_id` 保存，频道默认接话、有效接话者展示及额度接管通过 `Hub.defaultReplyIn(roomId)` 读取；未设置时只有单成员频道自动接话，多成员须显式选择频道主角色或 @ 成员。私聊仍交给该私聊成员；派活票据、团队创建和派活交回仍通过 `Hub.primaryIn(roomId)` 保留旧全局回退兼容逻辑；未选择频道默认接话者不撤销已有派活权限，单成员自动接话也不会新增派活权限。派活模式 `solo` / `team` / `mixed` 分别选择自己的子任务、频道成员或两者，和成员是否使用同一模型无关。用户操作见[同模型多成员指南](single-cli-team.md)。

- 平台把作者、点名和是否来自机器人带进 Engine。未触发回复的队友消息可作为上下文，作者身份保留。
- 主角色与队员的路由通过 gate 与 fallback 配置决定。`team_lead_bot` 把被主角色派发任务的最终回复交回主角色；这不自动迁移另一个角色已经运行的任务。
- 工作区身份由当前归属、历史交接或平台上的工作区名称确认；释放不清除身份。`new` 的规划和 `claim` 共用此判断，`claim` 拒绝以工作区为来源（包括已有父频道的工作区），要求从原聊天频道发起；拒绝不新增归属、交接或看门记录。
- 工作区规则按频道身份注入，主角色和副手被队友点名时都使用工作区规则，遇阻先自行排障，仍需裁决时先做完独立步骤，再用 `th ask` 交给原频道派活者。提问成功就结束本轮，让出工作区。派活者单独一轮核对问题是否仍待答，原授权内用 `th again` 接续，确需用户决定时才转问。Discord 沿用工作区静默发送边界，对新消息、编辑、附件及交互回复设置原生提及权限，只允许已登记的机器人身份，并保留调用者更窄的限制；正文不改写，真人、身份组及全体提及不触发通知，聊天频道沿用原提及行为。
- 工作区只有首行明确标记 `[report]` / `[ask]` 的回复进入交付校验；定时回查和普通进度文字不因存在未完交接而自动变成报告。任务板新转完成、等用户或请求清会话时，缺报告恢复仍会保留会话并要求补交。
- 报告批次与整件任务的终态分开：`workspace exit --kind batch` 把批次属性存入待验报告，交回与放行均保留任务、工作区和会话；最终交回才释放工作区，最终放行才关卡。报告引擎负责自身会话，当前主角色负责任务板写入；明确退回的报告记录允许同文重交，任务板的实时交接绑定是脚本选任务的依据。
- 报告全部先保存为待验状态，通过验收后才允许对聊天交付。验收超时、无法安排验收或交付失败保留原报告并在收件箱显示异常，超时不会自动发布未核实成果。已交付且有验收结论的成果持久保存在收件箱，关联原事项编号、负责人和原帖。
- 日常聊天不自动建事项。后台工作沿用任务板、事项原帖和消息到事项的持久映射，补话和换人继续使用原事项。周期进展只更新事项和内部记录，内部暂停先唤醒负责人，相同原因和负责人按语义去重，无法唤醒的异常进入收件箱。
- 手动换主时，bridge 从持久任务卡、工作区登记和待回答 `[ask]` 生成 `lead-handoff.json`；旧主无需在线，新主在下一轮收到记录。它不迁移 CLI 内部 session 或工具进程，也不自动回切。见[主角色手动交接](LEAD_HANDOFF.md)。
- 额度事件或五小时额度剩余不足 5% 且有明确恢复时间时，公共层按本文“模型额度归属”保存所属额度域的期限。bridge 的定时任务、看门和 relay 按目标额度域决定是否启动；team 的 `cooling_until` 保留当前目标状态供外部宿主展示和接手，恢复时不会重新变成角色级限制。绑定在同一频道且空闲的成员接手未完成任务，保留原交接。全局主角色通过 gate `/lead`（无 gate 时为 `lead.json`）临时切换，恢复时仅撤销这次自动选择，保留后来的手动选择。DSH 宿主读取公布的期限管理频道主角色与原生任务；宿主回执单独保存为 `.takeover.json`，不覆盖桥的冷却文件。公开卡转交后，新负责人使用自己的轮次令牌续报原卡，结果仍需用户验收。
- 自建平台多角色向导给每位成员写稳定的 `mention_id`，给队员写交回对象，并在人设的标记行说明自建平台上的队伍。手写且没有向导标记的人设保留。
- 共享记忆需要另行安装和配置 wiki / gate。检索出的主题页按需提供给角色；原会话的恢复仍由后端负责，两者不能互相替代。
- 工具审批、公开进展和任务卡按项目启用；一次任务有结果与真人已验收是不同状态。
- 任务日志不依赖平台有卡片：没有 `TaskCardPublisher` 的平台也能记录开始、更新、结果、查询和重启恢复，成功只表示日志已写入，不表示消息或卡片已送达。任务可以有多次修订，产物引用和指定返工写在同一份日志里；产物引用不是上传或发布证明。无卡片平台不提供成员派工；平台后来获得卡片能力时只为工作区会话补投影，工作区外的记录保留但不会反复重写，也不会伪造投递序号。

协议与使用方法见 [自建平台协议](../bridge/docs/cloud-web.md)、[wiki 配置](ccm-and-wiki.md)、[频道记忆与上下文隔离](CHANNEL_ISOLATION.md)、[公开进展](PUBLIC_PROGRESS.md)、[工具代批](DELEGATED_PERMISSIONS.md)。

## 主动接单

主动接单在可信平台回调进入 Engine 前经过 `proactive_ingress.go`：没有安装策略时保留既有路由；明确点名、私聊和命令仍走原权限路径。off/observe 不受理推断任务，记录决策后仍将消息交回原聊天路由和门闸，不附加主动授权。自动模式将匹配规则的源事件绑定到不可变决策和 Task，再进入已有执行队列。gate 不负责授予权限。

`proactive_authorization.go` 的项目级私有日志保存策略版本、平台账户绑定、决策、角色/后端分配及撤回通知。Task 日志暂存受理意图，随后转移到既有 turn journal；两次落盘之间中断仍可恢复同一 Task。队列、恢复、进度令牌与后台输出保留原 decision 引用，不能借续验后的决策继续旧操作。任务卡和本地日志沿现有平台能力与工作区规则展示。外部上下文事件永远是 ContextOnly，只复核原任务权限。管理接口、限制与例子见[主动授权](PROACTIVE_AUTHORIZATION.md)。

## 任务文本投递

绑定任务的文本投递复用 PublicProgress 的同一任务日志与轮询周期：正文和分片计划在私有记录中持久化，Task 查询只投影状态、目标、正文哈希与逐片回执。发送前先写 sending，进程中断恢复为 unknown，不重跑 agent；明确未受理才重试。平台通过 TaskTextSender 提供一次调用一个分片的能力。卡片事实、工作区 handback、原生 DSH 和语音不进入这个文本队列。详见 [任务文本投递](TASK_TEXT_DELIVERY.md)。

## QQ 群静默收集

QQ's optional group collector intercepts configured groups in the platform adapter before allow-list checks, attachment parsing and engine dispatch. A private SQLite store under the platform data directory keeps owner events, keyword-selected text and durable batch ownership. One Chat Completions request per nonempty batch records its returned usage in that store, independently of conversational agent usage; useful results use OneBot private delivery with a stored receipt. Neither collected events nor these sends create engine sessions. Calls or sends interrupted without a receipt remain recorded and are not replayed automatically. Configuration and inspection are documented in [QQ setup](platforms/qq.md#静默监听群消息).

## 构建与发布

`make hubsrc` 把自建平台源码复制到 Go 嵌入目录，前端构建后随 cc-connect 二进制分发。安装脚本只下载当前仓库 Release 里的预编译包。发布从审核合入 main 的提交构建，流程见 [CONTRIBUTING.md](../CONTRIBUTING.md)。

## Collaboration helper packaging

`bridge/embed_lead.go` owns the embedded lead scripts and selected gate dependencies.
`core.InstallLeadTools` extracts their sibling layout under the configured data directory
and adds role instructions. The setup wizard calls it for a newly created primary role;
`setup lead install` remains the explicit CLI entry for existing roles.
The DSH adapter maps runtime session identity to `CC_SESSION` before subprocess
credential filtering. Gate services and platform credentials are configured separately.

## Usage ledger

The bridge entry point creates one `core.UsageLedger` per configured data directory and shares it with all engines and the management API. Agent adapters emit authoritative per-turn token categories on terminal events; core does not infer billing from context-window snapshots. Daily files contain individual records plus date/hour/role/model buckets. Read-only management endpoints provide dashboard aggregations with optional configured pricing. Unknown usage remains explicit. See [usage API](api/usage.md).

## DSH 公开答复

[公开答复插件](../integrations/dsh-public-output/README.md) 区分模型历史与展示：模型历史保留统一 JSON，配套 ACP 只输出解码正文。

### 外部任务输入

core/external_task_events.go 是私有受理日志；cron_poll.go、webhook.go 只负责入口，external_task_delivery.go 通过已有任务归属和工作区 claim 路由，复用 public-progress 循环。源游标只确认连续持久前缀；消费回执绑定执行代次，公开摘要流不充当受理权威。授权复查接口供独立准入层接线，具体契约与恢复限制见 [实现记录](implementation/750-external-task-events.md)。

### Member usage attribution

Completed interactive attempts write platform/account identity and bounded CLI-session intervals to `usage/turns/`. Native CLI logs remain the source of token counts. `UsageLedger.QueryMember` reads the intervals on each query, so already imported records acquire ownership after completion without reimporting tokens. Historical, automated and ambiguous overlapping usage remains unattributed. `/api/v1/usage/members` and the existing groups with a `member` filter share management authentication. Attribution is local to one instance; platform accounts are not merged.
