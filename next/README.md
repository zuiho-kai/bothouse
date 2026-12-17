# BotHouse · 个人助手预览

[交互总方案](../BotHouse-2.0-总方案.html) 下载后用浏览器打开。Windows 双击 `Start-Tour.cmd` 启动独立双模型示例，模型准备要求见 [本机说明](LOCAL-AI.md)。示例预置论坛更正和两项分工。

和小夏聊周末去哪拍照，让小雨记住你晚上喝什么。需要办事时，把工作交给家里的电脑。你可以继续聊，回来查看执行结果和每次改动。

![实机画面。小夏和小雨在客厅各自用一个本机模型回答同一话题](docs/round.webp)

这是原仓库里的独立预览。使用 Node.js **24.5 或更高版本**，无需安装 npm 包。原版安装器、Go 桥、历史数据和线上服务都不变。

[产品目标、旧版取舍与验收方法](docs/design.md) · [本机双模型演示](LOCAL-AI.md) · [比较普通聊天和直达](benchmark/portable.md)

## 选择启动方式

| 想体验什么 | Windows x64 双击 | 首次下载 |
| --- | --- | ---: |
| **推荐演示** · 自由聊天、角色一起聊、双模型分工 | [Start-Duo.cmd](Start-Duo.cmd) | 约 784 MB |
| 只用 Qwen 聊天、让几位角色轮流回应 | [Start-Local-AI.cmd](Start-Local-AI.cmd) | 约 519 MB |
| 不下载模型，先试提醒、自检、导入和查证 | [Start.cmd](Start.cmd) | 0 |

前两个入口在 CPU 上运行小模型，无需账号，共用一套资料库。[模型来源、校验和退出](LOCAL-AI.md)。小模型会答错，适合演示流程。第三个入口使用单独的数据库。检测到本机 Codex 时，仍需主动选择才会调用。

其他平台可从仓库根目录启动本地工具。自由聊天可接自己的模型。

```sh
node next/start.mjs
```

打开 [工作台](http://127.0.0.1:4876/)，保持启动进程运行。默认只监听本机。Node.js 24 可能显示 SQLite 实验性提示。

## 从工作台出发

![双模型版首次启动的工作台](docs/home.webp)

1. **接着聊。** 点小雨，发送“以后晚上喝咖啡”。打开「桌面助手」，输入“改成绿茶”。回主窗口问“晚上喝什么？”。点回答下方的版本能查看、修改或忘记这条约定。小夏不会继承它。
2. **给一个能核对的答案。** 在「知识库 → 新建笔记」填入主题“海风影展”，正文写“集合地点是东门售票处。”。问“海风影展的集合地点是什么？”，点引用定位原行。改成北门大厅后重查，旧引用会标记已更新。
3. **把任务留在后台。** 发送“半小时后提醒我回电话”，再说“改成一分钟后”。从「后台任务」点开提醒看 v2 和历史版本。也可取消。输入框填“盘点工作目录”再点「交给后台」，确认执行后可看真实清单。默认只盘点 `next/` 顶层，忽略隐藏项和常见敏感文件名。
4. **把两种意见放在一起。** 在双模型版工作台点「多模型分工」，给两位模型指定不同职责，提交前先看预计调用次数。[试映安排示例](LOCAL-AI.md#让两个模型分工) 会调用三次。点汇总下的两条依据查看原答，可导出或核实后存为记忆。
5. **邀请新住户。** 在「共居空间 → 添加角色」的角色卡栏选择 [遥川.png](examples/遥川.png)。点「一起聊」，给 2 至 4 位角色各选一个模型。问“明天去海边，结合你自己的爱好，你最想带哪一件东西？”。可接着聊或编辑后写入共同记录，只有参与者通过 `/小屋` 能回忆。
6. **预览播出。** 打开「直播字幕」并复制浏览器源地址。只写一句可以公开的台词，发布后在透明页查看或随时撤下。不会把最新私聊自动放上去。

| [从回答定位资料原文](docs/corrected.webp) | [核对协作汇总与分工依据](docs/jobs.webp) |
| --- | --- |
| ![资料更新后重新核对集合地点](docs/corrected.webp) | ![两份分工汇总，仍提示核实](docs/jobs.webp) |
| [用一张 PNG 导入人设与头像](docs/card.webp) | [日间的共居空间](docs/guest-day.webp) |
| ![导入音乐人遥川的角色卡](docs/card.webp) | ![新住户出现在沙发区](docs/guest-day.webp) |

服务按本机时区在 8、12、17 点检查一次饮品约定。已生效的约定会改变下一次留茶。离线后重新启动只补当前时段。可通过配置 `"life": false` 关掉这项日常。

## 接上已有的模型

普通启动会在 PATH 里查找原生 Codex CLI。可以从工作台选择模型，也可以通过「连接与设置」临时切换。若要默认使用它，先在本机登录，停止原预览，再运行以下命令。它会使用当前 CLI 账号的额度。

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
| 保存、核对、移除约定 | `/记住 集合地点=北门`、`/查 集合地点`、`/忘记 集合地点`。也可以在「知识库 → 角色记忆」里修改。 |
| 从工作中保留一个结论 | 在完成的委托里点「确认为记忆」，核对内容再保存。出处指向任务号与版本。草稿和群体讨论不会自动成为事实。 |
| 查个人资料 | `/资料 星湖端口` 直接列出片段。日常问题命中 `knowledge.topics` 时，程序在模型回答前查当前文件。私有资料未命中不会转发给外部搜索。 |
| 查公开时效信息 | 每个用户可选配 `"search": { "baseUrl": "https://search.example.org", "auto": false }`。手动用 `/搜索 公开关键词`。开启 `auto` 后，部分时效性问题会把当前问题发往搜索服务，不带历史。 |
| 询问实际进度 | `/进度` 列出最近 6 项，`/结果 编号` 读取实际回执。不会让模型猜测是否执行成功。 |

资料目录只读顶层可见的 Markdown 和文本文件。每次最多扫描 256 个目录项、64 个文件，每个文件不超过 128 KiB。最多返回 3 个片段，每段最多 520 字。当前使用词项匹配和少量明确的时效规则，不能涵盖所有问法。外部搜索需要启用 JSON 的 [SearXNG](https://docs.searxng.org/dev/search_api.html)，可能向第三方引擎发送查询。返回最多 3 个主机的摘要和链接，原文、日期和事实需另行核实。查询没有依据时报告缺口。默认关闭外部搜索。

[Inferact Agent V 原文](https://inferact.ai/news/agent-v-connecting-people-and-agents-for-autonomous-inference) 将团队长期记忆、Inferact Overflow 问答和单次协作任务内的 Agent Forum 分开。这版借用了信息分开的做法。个人约定、资料片段和任务结果分别处理。主动查证规则与确认保存是 BotHouse 的选择，本版没有自建论坛。

## 另一台电脑和多用户

QQ OneBot v11、Telegram 的绑定与回传见 [私聊配置](adapters/IM.md)。只接收绑定的文字私聊，不接群消息。每个绑定包含用户和住户 ID，可在「连接与设置」中查看。不要将正在运行的同一个机器人同时交给两个服务。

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

房间根据浏览器本地时间在 6 点、18 点切换两幅固定渲染图，也可手动选择日景和夜景。小夏和小雨在固定位置，最多两位新住户以头像在沙发区同屏，其他人可从名单切换。活动记录来自实际操作。角色不会自行走动或无限互聊。「一起聊」每人每轮调用一次，只带角色设定和填写的内容。续聊可以编辑上一轮，超长的发言会标记节选。确认后的共同记录与私人约定分开保存。

桌宠是浏览器小窗，朗读依赖设备语音支持，输入或按 Esc 打断。字幕公开 20 秒，按舞台地址区分用户。可使用 `/live?preview=1` 查看演示，给自己的地址加 `&voice=1` 可尝试本地朗读。地址持有者能看到公开字幕。小屋不会读取弹幕、自动发布私聊或自行推流。

## 数据、验证和退出

默认目录为 `~/.bothouse-next`。换端口或新建独立试用环境可运行 `node next/start.mjs --port 4880 --data "$HOME/bothouse-trial"`。同一个数据目录只交给一个服务进程。个人配置切成多人时，保留原用户 ID 才能继续访问其原有记录。不要把原用户 ID 分配给新用户。

按 Ctrl+C 停止服务和执行端。需要回到原版时，停止预览并继续原版启动流程。本版没有迁移旧队列、账号、模型会话或记忆，不能接手原版在途任务。

```sh
node --test --test-concurrency=4 next/test/*.test.mjs
```

测试使用本机临时目录、SQLite、模拟网关和 CLI 子进程，无需真实机器人或付费模型。Windows 和 Ubuntu 的检查配置在 `.github/workflows/next.yml`。

已安装 Playwright 和 Chrome 的开发机还可运行 `node --test next/test/browser.cjs`，检查五种屏宽、跨窗口纠正、资料引用、角色卡、共同记录、长讨论和任务改期。浏览器测试不属于运行时依赖。用本机模型比较直达和直接调用接口，见[复测方法](benchmark/portable.md)。
