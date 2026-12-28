# bothouse 自带桌宠（fork 自 dsh-pet）

本目录是 [PC2005-cloud/dsh-pet](https://github.com/PC2005-cloud/dsh-pet)（MIT，版权 © 2026 PC2005-cloud）的 fork，
基线是上游 `main` 的 **c25386848f70f6e40902e4376f6e7b1e196bc326**（0.4.7，2026-11-09）。`LICENSE` 是上游原文，
上游版权声明保留不动；bothouse 的改动同样按 MIT 发布。上游仓库根目录的 API.md、CONFIG.md、FEATURES.md、openapi.yaml
放在 `docs/`。

## 跟上游的不同

窗口、透明、置顶、点穿和托盘沿用上游。网页和桌面窗口共用摸头、戳脸和快甩的判定，反馈使用已有的形象动画。
右键菜单里跟 AI 有关的几项和工作状态接入 bothouse。`bothouse pet run` 起桌宠时开一个本机接口（`bridge/cmd/cc-connect/pet_api.go`），
经环境变量 `BOTHOUSE_PET_API` / `BOTHOUSE_PET_TOKEN` / `BOTHOUSE_ADMIN_URL` 交给桌宠；没有这些变量时各处照上游运行。

| 菜单项 | 上游 | 现在 |
| --- | --- | --- |
| 打开桌宠设置 / 打开 bothouse 管理页 | 打开桌宠自己的设置页 | 管理页可用时打开 bothouse 管理页，否则独立模式打开桌宠设置（`runtime/electron-helper/main/ipc.js`） |
| 查看余额 | 查桌宠配的模型服务商余额 | bothouse 的用量：今天、本月的回复次数、tokens、估算花费（`/api/v1/usage/roles`） |
| 待办事项 | 本地 todos.json | 团队任务板上没收口的活，只读（新增 `/api/v1/team/board`）；在桌宠里新建、勾掉会提示去任务板改 |
| 碎碎念 | 桌宠自己的模型现编一句 | 绑定角色这次启动后说过的话里随机一句 |
| 对话 | 桌宠自己的模型回 | 使用绑定角色的独立桌面会话，通过普通聊天入口发送，文本回复和审批提示通过本机事件流显示在桌宠 |
| 配图 | 选一张图，模型配一句 | 选一张图，配上角色说过的一句 |
| 重载配置 | 重启桌面窗口，按最新配置重建 | 不变：纯桌宠本地维护，跟 bothouse 无关 |
| 睡觉、动作、显示位置、回到初始位置 | — | 不变 |

形象（`src/host/skins.ts`，清单 `assets/roles/skins.json`）：

- 内置形象随包，在 `assets/roles/<id>/`：自家五个角色（橘、龙娘、鲸鱼娘、彩虹猫、grok 娘，按官方设定板生图），以及按模型命名的
  Claude、GPT、DeepSeek、Gemini、Grok（照鲸鱼娘那套高清 Q 版画风新设计；Grok 和 grok 娘是两个形象）。每套是 2×4 姿势表
  （站、眨眼、说话、思考、敲电脑、开心、打盹、吓一跳）抠图后做成的 640×360 VP9-alpha 8 个状态动画
  （idle/talk/think/work/happy/sleep/drag/surprise.webm）和 `memes/` 表情图。
  上游 114 段动画名按关键词归到这 8 个状态（`stateForAnimation`），同名文件优先。
- 穿哪套：右键「换形象」里选过就用选的（存 `<用户根>/bothouse-skin.json`）；没选 = 跟绑定的角色走（`bothouse pet run` 的 `/skin`，
  按清单 aliases 认工作台成员名）；都没有用 default（橘）。表情包池和「配图」菜单跟着形象的 `memes/` 走。
- 推荐形象：别人家的开源形象不进包。清单 recommended 只列名字和下载清单（如 `assets/roles/recommended/dsh-pet-whale.json`：
  上游鲸鱼女仆的 114 段动画和 27 张表情图，固定提交 + sha256），右键「推荐形象」点了才下载到 `<用户根>/skins/<id>/`，装好后在「换形象」里可选。
- 宿主接口：`GET /skins`、`POST /skins/select {id}`、`POST /skins/install {id}`（`src/host/routes/skins.ts`）。素材一律回 `no-cache`，换形象即时生效。
- 包内 logo、`main-character.png`、通知图标也换成了自家形象。

待办只读：宿主 `GET /todos` 带 `readOnly: true`，面板藏掉添加框、勾选、删除和提醒提示。

一个角色一只（#549）：`POST /work-status?pet=<id>` 写那只宠物自己的状态槽（`src/host/work-status.ts` 的 `setPet`，
`sections.workStatus.pets`），写过的宠物只跟自己这份走、tick 也各算各的（网页端 `src/client/pet/multi.ts`、桌面窗口
`runtime/electron-helper/events.js`）；不带 `?pet=` 时照上游。右键「对话」「碎碎念」和形象查询（`/skin`）调 bothouse 时带
`?pet=<素材根>`，bothouse 按宠物找它的角色，每只穿自己角色的形象（`skinAnimationFile(file, root)`）。右键「大小」三档写回
这只自己的配置（`POST /pet-size`，`src/host/routes/config/display.ts`）；包内默认大小改成 260。

状态：去掉了对 DSH 会话事件的订阅（删 `src/host/plugin/session-watch.ts`，`src/host/index.ts` 不再注册），
工作状态只由 bothouse 的角色事件驱动：`bothouse pet run` 读 `/api/v1/roles/events` 和插件页的角色绑定，经桌宠的
`/work-status`、`/broadcast` 推进来（`bridge/cmd/cc-connect/pet.go`）。

改动点都带「bothouse fork」注释：`grep -rn 'bothouse fork' src runtime`。新增文件：`src/host/bothouse.ts`、`src/host/skins.ts`、`src/host/routes/skins.ts`、`assets/roles/`、本文件。`package.json` 改了包名（bothouse-pet）、bin 名、
仓库地址，peerDependencies 全标可选（独立模式用 shims 替身，不装 DSH）。

## 素材

上游的 `assets/webm`（114 段动画）和 `assets/memes`（表情图）是上游作者的形象，不进 bothouse 仓库也不进包，只作为推荐形象供用户自装。
`assets/preview`（README 用的 GIF）不要。

## 出包和安装

发版时 release.yml 的 `desktop-pet` 作业：`pnpm install` → `tsdown` → `build-desktop-core`（生成 `runtime/electron-helper/shared-core.js`，不进 git，漏了桌宠窗口是空的） → `npm pack`，把
`bothouse-pet.tgz` 挂到发布页。`bothouse pet start` 用 npm 装本版本的这个包（开发版装最新发布的）；
本地调试设 `BOTHOUSE_PET_DIR=<本目录>`（先 `npx pnpm@10 install && npx tsdown && node scripts/build-desktop-core.mjs`）。

## 桌面语音对话

在对话框按住话筒说话，松开后核对文字，回车发送。独立版在 macOS 上复用会议转写环境 `~/ai-voice/voice-train/.venv-asr/bin/python`，需要已缓存的 `mlx-community/whisper-large-v3-turbo` 和 `zhconv`。录音通过标准输入传给本机进程，不自动下载模型。已注册的识别插件仍然优先。

开启「朗读回复」后，桌面聊天回复与喇叭按钮采用同一个语音服务，默认通过网络将播报文字发送给 Microsoft Edge TTS，音色取桌宠设置。自动播报超长回复时只读前 500 个 UTF-16 码元，气泡保留全文。重新按住话筒会停止当前朗读和点播，录音中到达的声音不会补播。

## 本地试播与公开输出

独立桌宠的设置页中，展开「本地试播」，填入绑定的桌宠 ID，点「打开 OBS 画面」后开播。OBS 浏览器源使用 `http://127.0.0.1:3080/live?pet=main`，端口以 `bothouse pet status` 为准。只采集这个浏览器源的画面和音频，避免采集整台电脑的声音。普通浏览器禁止自动播放时，在画面内点击「点击播放声音」。本地开播不会连接推流平台。

桥端向同一回环地址 `POST /live/cue`，使用已有 `X-DSH-Pet-Token` 请求头和 `application/json`。授权控制端负责开停播和选择角色。嘉宾答复只取审核通过的公开文本，桥端固定 `type` 为 `say`，固定目标 `pet`，禁止透传观众给的控制对象、私聊或工作记录。公开画面地址不带凭据。

| 请求体示例 | 作用 |
| --- | --- |
| `{"type":"start","pet":"main"}` | 开启一个本地舞台，换角色时关闭旧画面 |
| `{"type":"start","pets":["main","other"]}` | 多角色同台，OBS 地址使用 `/live?pets=main,other` |
| `{"type":"say","pet":"main","text":"Welcome!"}` | Queue the next line for speech, subtitles and animation after the current line completes |
| `{"type":"interrupt"}` | 取消合成，立即停音、清字幕，回到待机 |
| `{"type":"transition","text":"观众提问"}` | 打断并转场，可选公开标题 |
| `{"type":"stop"}` | 取消合成、停音、清空画面，关闭本地舞台 |

`pet` defaults to `main`. Each cue for another actor must specify its ID. `text` is limited to 240 UTF-16 code units. A successful `say` returns HTTP 200 with the reply ID, `status: "queued"` and the number of playback screens. See the [reply playback queue API](../../docs/platforms/livestream.md#reply-playback-queue-api) for limits and completion events.

macOS uses the system `say` command. On Windows and Linux, install eSpeak NG or classic eSpeak. The pet tries `espeak` first and falls back to `espeak-ng` on PATH only if the command is missing. Restart the pet after installation. Speech stays local.

The public playback screen subscribes to `/live/events?pet=main&playback=1`, uses the existing character animations, and acknowledges completion of each `/live/audio` clip. On disconnection it clears the current playback and reconnects in the idle state. Keep `/overlay`, which displays ordinary desktop broadcasts and work information, for private use.

Direct user replies in the Bothouse-managed desktop pet enter the shared reply FIFO through the existing private chat broadcast route. Each enqueue event carries the target pet. The helper receives each reply on its authenticated playback stream, displays its full text and configured preview, and acknowledges completion after speech or the text-only display interval. Starting voice input interrupts waiting and active private replies for that pet. See the [shared queue API](../../docs/platforms/livestream.md#reply-playback-queue-api).

## OBS overlay

Add a **Browser Source** in OBS with the URL `http://127.0.0.1:3080/overlay?pet=main`. Use the port from `bothouse pet status` if it differs. Set the source dimensions to match the scene or the region you want the pet to occupy. The background is transparent. Omit `pet` to use the default pet. The DSH plugin serves the same page at `/dsh-pet-7340/overlay` under its host URL.

The overlay follows the selected pet's work state and broadcast messages. Subtitles are on by default and fade when the message expires.

| Query option           | Default | Effect                                                         |
| ---------------------- | ------- | -------------------------------------------------------------- |
| `subtitle=0`           | `1`     | Hide the bottom subtitle strip.                                |
| `subtitleSize=36`      | `28`    | Set the preferred subtitle font size in pixels, from 12 to 72. |
| `subtitleColor=ffe08a` | `fff`   | Set the subtitle text color using 3 or 6 hexadecimal digits.   |
| `subtitleLines=2`      | `3`     | Set the maximum subtitle line count, from 1 to 5.              |

## 跟上游拿更新

1. `git clone https://github.com/PC2005-cloud/dsh-pet /tmp/dsh-pet`，看基线之后的提交：
   `git -C /tmp/dsh-pet log --oneline c25386848f70f6e40902e4376f6e7b1e196bc326..main -- dsh-pet`。
2. 出补丁打到本目录：`git -C /tmp/dsh-pet diff c25386848f70..main -- dsh-pet | git apply -p2 --directory=plugins/desktop-pet --3way`
   （在 bothouse 仓库根目录跑）。冲突只会出在带「bothouse fork」注释的地方，保留我们的改动。
3. 上游改了 `assets/webm` 或 `assets/memes`：重算 `assets/roles/recommended/dsh-pet-whale.json`（新提交号 + 各文件 sha256），这两个目录本身不要打进来。
4. 把本文件和 `dsh-pet-whale.json` 里的基线提交号改成新的。

## Managed livestream stage

`npm run bundle` also builds `lib/stage.js`. Only Bothouse launches this entry. It uses the public player, speech renderer and its own playback queue. It does not initialize the desktop plugin, helper, settings store, role bindings, AI provider or standalone runtime file. The bridge supplies the room and instance IDs and selected built-in actors. The loopback server exposes only the player routes in that instance's URL space.

For a local [room setup](../../docs/platforms/livestream.md#deliver-public-replies-to-a-pet-stage), set `BOTHOUSE_LIVESTREAM_PET_DIR` to the built package root. With a speech engine installed, run `BOTHOUSE_STAGE_INTEGRATION=1 go test -tags no_web -count=1 ./cmd/cc-connect -run TestStage` from `bridge`. This starts an isolated web-only desktop fixture and two room stages without contacting a broadcast.
