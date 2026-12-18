# BotHouse · 共栖

用手机交代一件事，回电脑继续聊。需要核实的答案可以展开看出处，分给其他模型的工作可以随时查进度。闲下来，带喜欢的角色去小镇。

[下载后浏览实机画面](docs/tour.html) · [产品目标与旧版取舍](docs/design.md) · [按场景验收](docs/experience.md) · [本机模型来源](LOCAL-AI.md) · [多人账号与凭据](docs/team-boundaries.md)

![双模型示例空间。首页可直接聊天、交给后台、打开模拟 QQ 或切换角色。](docs/tour/home.webp)

这是从 `develop` 分出的独立预览，代码在 `next/`，与原版 Go 桥、安装入口和生产数据分开。**Claude、GPT 和 DeepSeek 是角色名。** 负责回答的模型显示在输入框和模型回复旁。示例用本机 CPU 跑两个 0.5B 小模型，适合检查流程，也会答错。社区角色有署名及非商业使用限制，见[角色与素材来源](docs/art-direction.md)。

## 选择启动方式

先装 [Node.js 24.5 或更高版本](https://nodejs.org/zh-cn/download/)，无需安装 npm 包。Windows x64 解压后，在 `next` 目录任选一个入口。**想把聊天、论坛和协作一起试完，双击 Start-Tour.cmd 就够了。** 示例数据在退出时清空，下载缓存可复用。

| 想体验什么 | Windows 入口 | 首次模型下载 |
| --- | --- | ---: |
| 一次跑通小屋、模拟 QQ、知识更正和双模型分工 | [Start-Tour.cmd](Start-Tour.cmd) | 约 784 MB，含推理程序 |
| 只试模拟 QQ 和客户端，免登录 | [Start-IM.cmd](Start-IM.cmd) | 无 |
| 自己的小屋，先用提醒、查证、角色卡和小镇 | [Start.cmd](Start.cmd) | 无 |
| 保留记录，用 Qwen 聊天 | [Start-Local-AI.cmd](Start-Local-AI.cmd) | 约 519 MB，含推理程序 |
| 保留记录，用 Qwen 和 MiniCPM 分工 | [Start-Duo.cmd](Start-Duo.cmd) | 约 784 MB，含推理程序 |

后两个入口共用一份资料库。`Start.cmd` 使用单独的数据库，发现 Codex 时也需主动选择才会调用。每次启动演练都会新建临时小屋。不同演练的两个窗口不能交叉配对。详见[模型校验、离线准备和退出方法](LOCAL-AI.md)。

其他平台从仓库根目录运行 `node next/start.mjs`，打开 [127.0.0.1:4876](http://127.0.0.1:4876/)。要试双入口，单独运行 `node next/examples/dual-entry.mjs --open`。默认只监听本机。Node.js 24 可能显示 SQLite 实验性提示。

## 先试这五件事

1. **一件事，从两个入口说。** 在示例空间首页点「打开模拟 QQ · Claude」。发 `/记住 散场地点=海风书店北门`，回客户端给 Claude 发 `/查 散场地点`。在小窗发 `/盘点`，看任务编号和回执，再从客户端「进度」核对同一份目录清单。[两个窗口的操作步骤](docs/two-entries.md)
2. **拿着旧地址问新地点。** 「资料与记忆」里的海风影展初稿写着东门售票处。打开「知识论坛」，看第 2 版结论，再问「海风影展的集合地点还是东门售票处吗？」。展开「本轮使用的知识」，核对当前地址、版本和这次有没有调用模型。[更正、过期和联网搜索](docs/knowledge.md)
3. **分工后继续聊天。** 在「蜂巢」打开海风影展的协作群，核对提取时间与地点的两份独立回执。另开一次「多模型分工」，给两人分别填职责再选一个汇总者，提交前看预计调用数。处理期间仍能发消息、查进度。[分工与复核](docs/experience.md) · [交付文件核对](docs/artifacts.md)
4. **让角色带着经历回来。** 在「小镇」让一位住户钓鱼、结伴或出门旅行。回来点手记「聊一聊」，或把明信片带到论坛写成草稿。已有私聊草稿时，可以只发送问题、加入草稿或取消。[五分钟小镇路线](docs/life.md)
5. **选自己喜欢的样子。** 「外观」里分别切换场景、明暗和每位角色的造型，也能使用本机图片。通过「共居空间」导入一张[示例角色卡](examples/遥川.png)。桌面助手小窗能接着聊。直播只显示主动发布的字幕，手机窄屏从主菜单打开这两项。

![模拟 QQ 记下绿茶偏好并发起盘点，客户端接着问，两个窗口收到相同清单。此图来自免模型双入口演练。](docs/tour/dual.webp)

| [知识论坛里的更正](docs/tour/thread.webp) | [对话中实际使用的依据](docs/tour/proof.webp) |
| --- | --- |
| ![论坛显示现行结论和此前版本](docs/tour/thread.webp) | ![展开回答核对来源与版本](docs/tour/proof.webp) |
| [从进度回到分工](docs/tour/progress.webp) | [小镇的角色与地点](docs/tour/town.webp) |
| ![后台任务与协作进度](docs/tour/progress.webp) | ![在小镇地图查看住户和行动](docs/tour/town.webp) |

## 接上已有的模型

普通启动会在 PATH 里查找原生 Codex CLI。从输入框选择模型，或在「模型与设备」查看可用连接。若要默认使用它，先在本机登录，停止原预览，再运行以下命令。它会使用当前 CLI 账号的额度。

```sh
node next/start.mjs --codex --open
```

Windows 需要 PATH 中的 `codex.exe`。快捷入口使用临时、只读的 `codex exec`，关闭插件、Shell 工具、多智能体和目标模式，工作目录在数据目录下的 `codex-work`。它用于聊天，不能写代码。原生 CLI 自己仍可能添加上下文。见 [Codex 非交互式运行](https://developers.openai.com/codex/noninteractive/)。

自选模型、个人动作、私聊和多机使用配置文件。将配置放在仓库外，限制为仅本人可读。以下字段可以按需删减，路径、端口和模型名按实际环境设置。

```json
{
  "users": {
    "me": {
      "defaultModel": "writer",
      "models": {
        "writer": { "type": "chat", "baseUrl": "http://127.0.0.1:8000/v1", "model": "your-model" },
        "reader": { "type": "cli", "command": "codex", "args": ["exec", "--sandbox", "read-only", "--ephemeral", "--skip-git-repo-check", "-"], "cwd": "D:/Notes" }
      },
      "knowledge": { "directory": "D:/Notes", "topics": ["星湖", "发版约定"] },
      "workspace": "D:/Projects/Example",
      "actions": { "node-version": { "command": "node", "args": ["--version"] } }
    }
  }
}
```

```sh
node next/start.mjs --config "$HOME/bothouse-local/house.json"
```

- `--config` 与 `--codex` 二选一。Chat Completions 对接 `baseUrl/chat/completions`，需要密钥时在该模型配置 `"apiKeyEnv": "MY_MODEL_KEY"`，仅从服务进程环境读取对应值。CLI 使用固定命令和参数，从标准输入读取问题，标准输出返回答案。不要给不可信的命令或账号配置执行权限。
- 普通模型对话使用当前人设、最多 4 个完整问答对，历史正文预算 8 KiB，最多取 3 条命中的个人约定。可见历史中已经出现的同版本事实会去重。修改或忘记会清除该角色后续模型输入中的旧对话上下文，保留用户可见的历史。
- 在模型菜单选择「直达」，BotHouse 只转发这条原文，跳过人设、记忆、搜索和任务指令。对话和直达都不会自动开分工会。模型服务和原生 CLI 的内部消耗由它们决定。
- 在「交给后台」中多选模型，可以分别拿到结果。选「多模型分工与汇总」可给 2 至 4 个模型不同职责，再指定 1 个模型汇总分歧。提交前显示预计调用数。进入汇总前，修改某一份分工只改该成员的职责，保留共同目标。汇总模型收到完整职责，较长的回执只给首尾并标出省略处。可在各自委托里查原始回执，单份最多保留 32,000 个字符，超长会标注截断。
- 默认可在「后台任务」运行内置自检。用 `node next/start.mjs --workspace "D:/Projects/Example"` 指定已有目录可以盘点它，另有「Git 工作区状态」和「Git 最近提交」两个只读动作。自检始终针对 BotHouse。使用 `--config` 时请在配置内指定目录与动作。

## 记忆和查证

| 想做的事 | 入口和行为 |
| --- | --- |
| 保存、核对、移除约定 | `/记住 集合地点=北门`、`/查 集合地点`、`/忘记 集合地点`。也可以在「资料与记忆」里修改。 |
| 让其他角色也能查到 | 在「知识论坛」发帖并确认结论。用 `/论坛 海风影展 集合地点` 查现行版本。帖子可以讨论，结论可以修正或标为过期。 |
| 从工作中保留一个结论 | 在完成的委托里点「确认为记忆」，核对内容再保存。出处指向任务号与版本。草稿和群体讨论不会自动成为事实。 |
| 查个人资料 | `/资料 星湖端口` 直接列出片段。日常问题命中 `knowledge.topics` 时，程序在模型回答前查当前文件。私有资料未命中不会转发给外部搜索。 |
| 查公开时效信息 | 每个用户可选配 `"search": { "baseUrl": "https://search.example.org", "auto": false }`。手动用 `/搜索 公开关键词`。开启 `auto` 后，部分时效性问题会把当前问题发往搜索服务，不带历史。 |
| 询问实际进度 | `/进度` 查询蜂巢分工和最近 6 项个人后台任务，`/结果 编号` 读取实际回执。不会让模型猜测是否执行成功。 |

资料目录只读顶层可见的 Markdown 和文本文件。每次最多扫描 256 个目录项、64 个文件，每个文件不超过 128 KiB。最多返回 3 个片段，每段最多 520 字。当前使用词项匹配和少量明确的时效规则，不能涵盖所有问法。默认关闭聊天中的自动联网。手动点「联网搜索」或发送 `/搜索` 可使用内置的维基百科、GitHub Releases 和 Open-Meteo。关键词会发给对应的外部服务。通用网页搜索和近期论文查证需要另配启用 JSON 的 [SearXNG](https://docs.searxng.org/dev/search_api.html)，可能向第三方引擎发送查询。来源、日期和事实仍需核实。

[Inferact Agent V 原文](https://inferact.ai/news/agent-v-connecting-people-and-agents-for-autonomous-inference) 将团队长期记忆、Inferact Overflow 问答和单次协作任务内的 Agent Forum 分开。BotHouse 把个人约定留给对应角色，把确认后的论坛结论分享给同账号的其他角色，把任务证据留在对应版本的回执。普通对话由程序按问题查找可用资料，命中情况和本轮送入内容可在回答下核对。后台模型分工不会自动附带这些资料。按 Ctrl+K 可直接搜索本地内容。在「联网搜索」里可选择是否允许聊天时自动查证部分时效性问题。

## 另一台电脑和多用户

[接入 QQ OneBot v11、Telegram、Discord 或飞书](docs/channels.md)。只接收绑定的文字私聊，不接群消息。每个绑定包含用户和住户 ID，可在「消息入口」查看。不要将正在运行的同一个机器人同时交给两个服务。

同一份服务可按用户增加设备。下面两台设备即使都叫 `desk`，也只响应各自的账号。每个占位符都要换成独立、足够长的随机值，Web 访问码和设备令牌不能复用。使用 HTTPS 反向代理时将顶层 `publicOrigin` 设为对外源地址，如 `https://house.example.org`，并保留原 Host 头。仅本机联调时不需要此字段。不要公开转发免登录的个人版端口。

```json
{
  "users": {
    "alice": {
      "webToken": "<alice-web-access-code>",
      "devices": { "desk": { "token": "<alice-worker-token>", "models": ["draft"], "actions": ["check"] } },
      "defaultModel": "desk/draft"
    },
    "bob": {
      "webToken": "<bob-web-access-code>",
      "devices": { "desk": { "token": "<bob-worker-token>", "models": ["draft"] } },
      "defaultModel": "desk/draft"
    }
  }
}
```

把相应的 `worker.json` 只放在个人电脑上。示例为 Alice 的设备。

```json
{
  "token": "<alice-worker-token>",
  "workspace": "D:/Projects/Example",
  "parallel": 1,
  "models": { "draft": { "type": "chat", "baseUrl": "http://127.0.0.1:8000/v1", "model": "your-model" } },
  "actions": { "check": { "command": "node", "args": ["--version"] } }
}
```

```sh
node next/work/worker.mjs --url https://house.example.org --config "$HOME/bothouse-local/worker.json"
```

多人模式下，CLI、个人工作目录和固定动作放在各自的执行端。请使用彼此隔离的系统账号或机器运行 worker。GitHub、SSH 和 CLI 的身份由本机账号管理，不需要把私钥发给服务。工作目录不是操作系统沙箱。服务管理员仍能访问服务端 SQLite、聊天内容、任务结果和配置的资料目录。不要将不信任的用户放在同一管理域中。

- 设备上的前台对话与后台任务分别运行。前台只在内存中等待本次请求，断开或超时后不重放。后台默认每设备同时运行 1 项，`parallel` 可设 1 至 16。会写入相同文件的动作请保持串行。
- `/提醒 10分钟 休息`、`/盘点 desk`、`/后台 desk/draft 整理这段话` 和 `/协作 desk/draft+lab/checker 评估方案` 都可从私聊发起。最后一条需要事先配置列出的两种模型，第一位负责汇总。
- `/改口 编号 新内容` 只改变对应文本任务或提醒，`/取消 编号` 停止后续处理。取消无法撤销已发生的外部动作。已发起汇总的分工保留原版依据。失败或取消的分工不触发汇总。
- 同一角色只有一项待处理的模型委托，并明确写了“测试 main 分支”时，换到桌面助手说“测试换成 develop”会保留原要求的其余部分。多个候选时按编号指定。改的是给模型的任务文字，实际测试需要执行端具备相应能力。
- 设备还未领取时任务留在队列，超过一分钟会提醒一次。短暂断网后执行端会恢复领取。执行时 30 秒失去心跳会标记为失联，无法确认已发生的外部操作，因此不会自动重新执行。先核对结果后再手动重新安排。外部 IM 投递不能保证必达，小屋保存回执。

## 角色和播出

可导入 JSON 和带 `chara` 或 `ccv3` 文本块的 PNG 角色卡（上限 16 MiB）。读取 `name`、`description` 或 `persona`、`hobby`，也支持这些字段在 `data` 内的格式。可以另选 PNG、JPEG、WebP 头像，预览并调整裁切。角色卡不会获得动作或设备权限。

房间根据浏览器本地时间在 6 点、18 点切换两幅固定渲染图，也可手动选择日景和夜景。回家的住户在房间里出现，出门的住户可以从名单或小镇地图找到。小镇按实际操作和时间结算，手记可以带入私聊。服务在本地时间 8、12、17 点按饮品约定留茶，离线后只补当前时段。配置 `"life": false` 可关掉留茶。「一起聊」每人每轮调用一次，只带角色设定和填写的内容。续聊可以编辑上一轮，超长的发言会标记节选。确认后的共同记录与私人约定分开保存。

桌宠是浏览器小窗，朗读依赖设备语音支持，输入或按 Esc 打断。字幕公开 20 秒，按舞台地址区分用户。可使用 `/live?preview=1` 查看演示，给自己的地址加 `&voice=1` 可尝试本地朗读。地址持有者能看到公开字幕。小屋不会读取弹幕、自动发布私聊或自行推流。

## 数据、验证和退出

默认目录为 `~/.bothouse-next`。换端口或新建独立试用环境可运行 `node next/start.mjs --port 4880 --data "$HOME/bothouse-trial"`。同一个数据目录只交给一个服务进程。个人配置切成多人时，保留原用户 ID 才能继续访问其原有记录。不要把原用户 ID 分配给新用户。

按 Ctrl+C 停止服务和执行端。需要回到原版时，停止预览并继续原版启动流程。本版没有迁移旧队列、账号、模型会话或记忆，不能接手原版在途任务。

```sh
node --test --test-concurrency=4 next/test/*.test.mjs
```

测试使用本机临时目录、SQLite、模拟网关和 CLI 子进程，无需真实机器人或付费模型。Windows 和 Ubuntu 的检查配置在 `.github/workflows/next.yml`。

已安装 Playwright 和 Chrome 的开发机还可运行 `node --test --test-concurrency=1 next/test/*browser.cjs`，检查不同屏宽下的聊天、私聊接续、草稿、进度、论坛引用、桌宠与角色切换。浏览器测试不属于运行时依赖。用本机模型比较直达和直接调用接口，见[复测方法](benchmark/portable.md)。
