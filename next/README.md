# BotHouse 小屋 · 个人助手预览

在一台常开电脑运行小屋。网页、桌宠和已绑定的私聊可以接着聊，后台任务在服务里继续。每位用户都有自己的角色、约定、设备和舞台。

这是原仓库里的独立预览。使用 Node.js **24.5 或更高版本**，无需安装 npm 包。原版安装器、Go 桥、历史数据和线上服务都不变。

## 先花一分钟试试

Windows 可以双击 [Start.cmd](Start.cmd)。其他平台从仓库根目录运行以下命令。

```sh
node next/start.mjs
```

打开 [小屋](http://127.0.0.1:4876/)，让这个进程保持运行。终端出现 SQLite 实验性提示是 Node.js 24 的正常现象。默认只监听本机，使用内置的有限指令和示例资料，不调用付费模型。

1. 选小雨，点「记住偏好」。打开[桌宠小窗](http://127.0.0.1:4876/pet?role=yu)，问“我晚上喝什么？”。在小屋「记忆」改为红茶，再问一次。切到小夏，她没有小雨的私人约定。点「泡一杯」后可以点桌上的茶杯看是谁在什么时候准备的。
2. 点「10 秒提醒」，立即点「盘点目录」。结果和提醒会回来。默认盘点 `next/examples` 的顶层名称，不读文件内容。
3. 问“小屋茶单有什么？”。这次会读取示例资料，回答附文件名、行号和修改时间。问 `/资料 不存在的项目` 看查不到时的反馈。
4. 点住户旁的加号邀请新角色，选择「一起翻相册」，再分别向在场和不在场的角色发送 `/小屋`。
5. 打开「直播台」预览，只发布一句可公开的台词。个人版可将 [透明字幕页](http://127.0.0.1:4876/live) 加入 OBS 浏览器源。多人共用时复制各自直播台的地址。

服务按本机时区在 8、12、17 点检查一次饮品约定。已生效的约定会改变下一次留茶。离线后重新启动只补当前时段。可通过配置 `"life": false` 关掉这项日常。

## 接上已有的模型

个人版已装好并登录原生 Codex CLI 时，先停止默认预览，再运行以下命令。它会使用当前 CLI 账号的额度。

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
- 在「交给后台」中多选模型，可以分别拿到结果。选「多模型分工与汇总」可给 2 至 4 个模型不同职责，再指定 1 个模型汇总分歧。提交前显示预计调用数。每份结果只截取有限片段给汇总模型，原始结果在各自委托里，单份最多 32,000 个字符并标注截断。

## 记忆和查证

| 想做的事 | 入口和行为 |
| --- | --- |
| 保存、核对、移除约定 | `/记住 集合地点=北门`、`/查 集合地点`、`/忘记 集合地点`。也可以在「记忆」里修改。 |
| 从工作中保留一个结论 | 在完成的委托里点「确认为记忆」，核对内容再保存。出处指向任务号与版本。草稿和群体讨论不会自动成为事实。 |
| 查个人资料 | `/资料 星湖端口` 直接列出片段。日常问题命中 `knowledge.topics` 时，程序在模型回答前查当前文件。私有资料未命中不会转发给外部搜索。 |
| 查公开时效信息 | 每个用户可选配 `"search": { "baseUrl": "https://search.example.org", "auto": false }`。手动用 `/搜索 公开关键词`。开启 `auto` 后，部分时效性问题会把当前问题发往搜索服务，不带历史。 |
| 询问实际进度 | `/进度` 列出最近 6 项，`/结果 编号` 读取实际回执。不会让模型猜测是否执行成功。 |

资料目录只读顶层可见的 Markdown 和文本文件。每次最多扫描 256 个目录项、64 个文件，每个文件不超过 128 KiB。最多返回 3 个片段，每段最多 520 字。当前使用词项匹配和少量明确的时效规则，不能涵盖所有问法。外部搜索需要启用 JSON 的 [SearXNG](https://docs.searxng.org/dev/search_api.html)，可能向第三方引擎发送查询。返回最多 3 个主机的摘要和链接，原文、日期和事实需另行核实。查询没有依据时报告缺口。默认关闭外部搜索。

[Inferact Agent V 原文](https://inferact.ai/news/agent-v-connecting-people-and-agents-for-autonomous-inference) 将团队长期记忆、Inferact Overflow 问答和一次实验内的 Agent Forum 分开。这版借用了信息分开的做法。个人约定、资料片段和任务结果分别处理。主动查证规则与确认保存是 BotHouse 的选择，本版没有自建论坛。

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
- 设备还未领取时任务留在队列，超过一分钟会提醒一次。短暂断网后执行端会恢复领取。执行时 30 秒失去心跳会标记为失联，无法确认已发生的外部操作，因此不会自动重新执行。先核对结果后再手动重新安排。外部 IM 投递不能保证必达，小屋保存回执。

## 角色和播出

可导入 JSON 角色卡的 `name`、`description` 或 `persona`、`hobby`，也支持这些字段在 `data` 内的格式。可另外选择 PNG、JPEG、WebP 头像。角色卡不会获得动作或设备权限。当前客厅有固定插画，新住户显示为头像和活动记录。

桌宠是浏览器小窗，朗读依赖设备语音支持，输入或按 Esc 打断。字幕公开 20 秒，按舞台地址区分用户。可使用 `/live?preview=1` 查看演示，给自己的地址加 `&voice=1` 可尝试本地朗读。地址持有者能看到公开字幕。小屋不会读取弹幕、自动发布私聊或自行推流。

## 数据、验证和退出

默认目录为 `~/.bothouse-next`。换端口或新建独立试用环境可运行 `node next/start.mjs --port 4880 --data "$HOME/bothouse-trial"`。同一个数据目录只交给一个服务进程。个人配置切成多人时，保留原用户 ID 才能继续访问其原有记录。不要把原用户 ID 分配给新用户。

按 Ctrl+C 停止服务和执行端。需要回到原版时，停止预览并继续原版启动流程。本版没有迁移旧队列、账号、模型会话或记忆，不能接手原版在途任务。

```sh
node --test --test-concurrency=4 next/test/*.test.mjs
```

测试使用本机临时目录、SQLite、模拟网关和 CLI 子进程，无需真实机器人或付费模型。Windows 和 Ubuntu 的检查配置在 `.github/workflows/next.yml`。

已安装 Playwright 和 Chrome 的开发机还可运行 `node --test next/test/browser.cjs`，检查 15 项委托下的输入框、五种屏宽、查资料、茶杯和新住户相册。浏览器测试不属于运行时依赖。
