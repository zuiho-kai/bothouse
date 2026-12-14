# 独立实例配置与多设备部署指南（Instance Setup）

> `companion/`（电脑语音伙伴）已从 develop 删除，完整代码存档在 tag `archive/companion`。下文的 companion 步骤只对存档版有效。

本文档说明如何在新机器、第二台设备或同机多实例环境下配置与运行 `companion`（包括电脑语音入口 `companion/voice` 与自主活动/日志调度 `companion/autonomy`），多台设备作为成员加入同一个 `cloud_web` 频道（团队协作，见 2.4），以及旧生产实例（`~/.bothouse-maomao/`）的升级兼容方式与回滚边界。

---

## 1. 隔离原则与安全失败边界

为支持「一位 AI 一台设备」（例如 **G哥 + Cursor 双设备/双实例展示**），`companion` 已解除旧部署路径与固定角色默认值：

1. **移除旧生产硬编码**：
   - 不再默认读写 `~/.bothouse-maomao/` 或 `/path/to/agents-demo/journal`。
   - 不再内置固定频道 `discord:123456789012345678`，也不再将 `voice` 锁死在 `gge`（G哥）或将 `autonomy` 主持人锁死在 `cjiang`。
2. **关键绑定全部显式配置**：
   - `voice` 必须显式指定：`project`、`role_name`、`session_key`、`bridge_socket`、`model_path`、`data_dir`、`shared_memory_dir`。
   - `autonomy` 初始化与运行必须显式指定：`main_channel`、`leader`、`bridge_config`、`socket`、`timer_store`、`journal_dir`。
3. **缺失即报错（Fail-Closed）**：
   - 当配置文件不存在或缺失任一关键字段时，命令立即返回可操作的中文/英文报错并退出，**不会回退到旧频道或旧角色，也不会发送任何 Discord 消息或注册定时任务**。

---

## 2. 新机器 / 双设备实例开发与部署步骤

### 2.1 推荐实例目录结构

每个独立实例建议使用互不重叠的实例根目录（例如单机默认 `~/.conest/`，或双实例 `~/.conest-gge/` 与 `~/.conest-cursor/`）：

```text
~/.conest-<instance>/
├── config.toml                 # 本实例 bothouse 桥接配置
├── data/
│   ├── run/api.sock            # 本实例桥接 Unix Socket
│   └── timers/jobs.json        # 本实例桥接定时器存储
├── voice/
│   ├── config.json             # 本实例语音服务配置
│   └── events.jsonl            # 本实例语音轮次事件记录
├── shared-memory/              # 本实例（或明确授权同频道）共享语音记忆
└── autonomy/
    ├── config.json             # 本实例自主活动配置
    ├── state.json              # 本实例调度状态
    ├── messages.sqlite3        # 本实例采集消息库
    └── journal/                # 本实例生成的每日手记静态页
```

### 2.2 配置电脑语音入口（`companion/voice`）

#### 方式 A：从脱敏示例模板创建配置（推荐）

仓库在 `companion/examples/` 下提供了两份脱敏示例：

- G哥实例模板：`companion/examples/voice-config.example.json`（默认端口 `8787`）
- Cursor 实例模板：`companion/examples/voice-config-cursor.example.json`（默认端口 `8788`）

复制并填入当前设备的真实路径与频道 ID：

```bash
mkdir -p ~/.conest-cursor/voice
cp companion/examples/voice-config-cursor.example.json ~/.conest-cursor/voice/config.json
chmod 600 ~/.conest-cursor/voice/config.json
```

核对 `config.json` 中的关键字段：

- `project` / `role_name`：例如 `"cursor"` / `"Cursor"` 或 `"gge"` / `"G哥"`
- `session_key`：例如 `"discord:<目标频道ID>"`
- `bridge_socket`：指向本实例桥接的 `data/run/api.sock`
- `model_path`：本地 Whisper 识别模型快照目录
- `data_dir` / `shared_memory_dir`：指向本实例独立目录
- `port`：同机运行多个语音实例时必须使用不同端口（如 `8787` 与 `8788`）

#### 方式 B：在临时 `HOME` 或独立目录下使用 `init` 初始化

可通过环境变量或参数在独立目录中生成初始配置（不会读写 `~/.bothouse-maomao/`）：

```bash
VOICE_PROJECT=cursor \
VOICE_ROLE_NAME=Cursor \
VOICE_SESSION_KEY=discord:1000000000000000002 \
VOICE_MODEL_PATH=/path/to/whisper-large-v3-turbo \
VOICE_PORT=8788 \
companion/scripts/voice init --config ~/.conest-cursor/voice/config.json
```

未显式指定 `VOICE_DATA_DIR`、`VOICE_SHARED_MEMORY_DIR`、`VOICE_BRIDGE_SOCKET` 时，`init` 会自动将它们派生在 `--config` 所在的实例根目录（`~/.conest-cursor/`）内。

#### 启动与状态检查

```bash
companion/scripts/voice serve --config ~/.conest-cursor/voice/config.json
companion/scripts/voice status --config ~/.conest-cursor/voice/config.json
```

对于多伙伴轮流语音或讨论模式，使用显式 `--config` 与 `--roles`：

```bash
cd companion
uv run python -m voice.multi \
  --config ~/.conest-gge/voice/config.json \
  --roles examples/voice-roles.json
```

### 2.3 配置自主活动与每日日志（`companion/autonomy`）

可参考 `companion/examples/autonomy-config.example.json`，或通过 `init` 子命令显式指定频道、主持人和桥接配置：

```bash
companion/scripts/autonomy \
  --config ~/.conest-gge/autonomy/config.json \
  init \
  --channel 1000000000000000001 \
  --leader gge \
  --bridge-config ~/.conest-gge/config.toml
```

- `init` 创建的配置默认处于暂停状态（`"enabled": false`），不会立即触发任何活动。
- 如需自定义 socket、timer_store 或日志目录，可追加 `--socket`、`--timer-store`、`--journal-dir`；未指定时默认派生在 `--bridge-config` 所在目录和 `--config` 同级 `journal/` 下。
- 每个独立 `autonomy` 实例必须绑定各自独立的桥接实例（`socket` / `bridge_config`）；若同一桥接中已存在指向其它 `--config` 路径或其它频道的 `autonomy` 定时任务，`install`、`leader`、`status` 会在任何 `/cron/edit` 之前直接报错拒绝，防止后装实例接管前一个实例的定时任务。
- 核对无误后再安装 cron 与恢复调度：

```bash
companion/scripts/autonomy --config ~/.conest-gge/autonomy/config.json preview
companion/scripts/autonomy --config ~/.conest-gge/autonomy/config.json install
companion/scripts/autonomy --config ~/.conest-gge/autonomy/config.json resume
```

### 2.4 多设备加入同一频道（团队协作）

`companion` 解决「一位 AI 一台设备」；如果希望**多台设备上的角色/agent 在同一个频道里组队协作**，可以让它们作为不同成员接入同一个 `cloud_web` 频道（hub）。本节的步骤已在两个独立实例（同一 hub、同一局域网）上验证；hub 本身属于角色小家（见 [与角色小家的协作说明](ROLE_HOUSEHOLD_COLLAB.md)），协议细节见 [cloud_web 文档](../bridge/docs/cloud-web.md)。

**拓扑**

- 设备 A：运行 hub（频道服务）；
- 设备 B：运行另一个 bothouse 实例，以成员身份连接设备 A 的 hub；
- 两台设备上的实例各自有独立的实例根目录（见 2.1）。

**设备 A：让 hub 可被局域网访问**

1. hub 默认只监听本机回环地址；多设备使用前需让它显式监听局域网地址（按所用 hub 的启动参数或配置）。
2. 在本机防火墙放行对应端口，并只对可信局域网开放。
3. 明文 `ws://` 会暴露 token 与消息内容：建议只在可信局域网使用；跨网络请使用 TLS 反向代理或 Tailscale 等已有访问方案。

**设备 B：配置成员身份**

在设备 B 的 `config.toml` 中为 `cloud_web` 平台填写成员参数（agent 部分按 2.2/2.3 配置）：

| 字段 | 说明 |
| --- | --- |
| `token` | hub 的 bot token（与设备 A 上的实例一致） |
| `bot`（`ws_url` 查询参数） | 成员 ID，团队内唯一，例如 `role-1` / `role-2` |
| `name` | 频道里显示的成员名 |
| `mention_id` | 被 @ 时匹配用的唯一 ID |

示例（把 `<hub-host>`、`<hub-port>` 换成设备 A 的实际地址和端口；`<member>`、`<member-name>`、`<mention-id>` 换成该成员的唯一值）：

```toml
[[projects]]
  name = "role-2"
  # ... 该成员的 agent 配置同 2.2/2.3 ...

  [[projects.platforms]]
    type = "cloud_web"

    [projects.platforms.options]
      allow_from = "*"
      group_reply_all = true
      share_session_in_channel = true
      token = "<hub bot token>"
      transport = "websocket"
      ws_url = "ws://<hub-host>:<hub-port>/cloud-web/ws?bot=<member>&name=<member-name>&mention_id=<mention-id>"
```

设备 A 上的成员保持自己的 `ws_url`（使用不同的 `bot` / `mention_id`），两边 `token` 相同。

**同一台机器模拟两台设备（推荐先这样验证）**

- 两个实例使用不同的 `data_dir`、`[management] port` 和各自的 agent 数据目录；
- 两个实例连接同一个本地 hub，确认协作正常后再换到真实两台设备；
- `bot` 与 `mention_id` 必须不同，否则 hub 会视为同一成员。

**agent 工具执行注意**

- DSH agent 可选三档权限预设：`workspace-write`（默认，仅可写 `work_dir` 且非白名单工具需确认）、`read-only`（只读且工具需确认）、`danger-full-access`（放开工作区写入与命令免确认，需显式配置）；
- `workspace-write` 模式下若日志出现
  `EPERM: operation not permitted, mkdtemp ...`，通常是 subprocess/spill 的临时目录落在工作区之外；把该实例的 `TMP`/`TEMP` 指向实例工作区内的目录并重启实例即可；
- 多设备场景下按最小权限原则配置，不要默认给远程成员开放 `danger-full-access`。

**验证清单**

1. 两个成员都出现在同一个频道（各自日志出现 `platform ready`）；
2. 在频道里直接 @ 两个成员，分别都能收到回复；
3. lead 在回复中 @ 另一个成员，对方能收到（`mentioned=true`）并回复（跨设备派活）；
4. 观察一段时间：无重复回复、无互相触发死循环；
5. 配置了 gate 时，路由符合预期（lead 被 @ → reply；sub 被 @ → reply；@别人 → silent）。

**已知限制**

- 需要手工填写地址/端口，暂无自动发现或一键配对；
- 明文 `ws://` 只适合可信局域网；
- 接管/回落语义与团队已有的接管机制保持一致，不另起一套。

---

## 3. 旧生产实例（`~/.bothouse-maomao/`）升级兼容方式

已有生产实例升级到包含本改动的版本时，**无需迁移现有数据目录**，只需确保显式传入配置文件路径且配置文件字段完整：

1. **显式指定配置文件路径**：
   - 语音服务：启动参数传 `--config ~/.bothouse-maomao/voice/config.json`，或在启动环境中设置 `VOICE_CONFIG=~/.bothouse-maomao/voice/config.json`。
   - 自主活动：启动参数传 `--config ~/.bothouse-maomao/autonomy/config.json`（已安装的 cron 命令本身已包含 `--config <绝对路径>`），或设置 `AUTONOMY_CONFIG=~/.bothouse-maomao/autonomy/config.json`。
2. **核对旧配置文件字段完整性**：
   - 旧版通过 `init` 生成的 `voice/config.json` 与 `autonomy/config.json` 已经持久化了全部字段（`project`、`role_name`、`session_key`、`bridge_socket`、`model_path`、`data_dir`、`shared_memory_dir` 以及 `leader`、`bridge_config`、`socket`、`timer_store`、`journal_dir`），可直接通过新版的严格校验。
   - 若旧配置曾手写删减了部分字段（依赖旧版代码中的硬编码默认值），升级后运行 `status` 会立即提示具体缺失字段名称，补齐对应字段即可恢复运行。

---

旧 cron 的命令必须能解析出唯一、明确的绝对配置路径（支持 --config PATH 和 --config=PATH）。命令缺失、损坏、路径相对或多次指定配置时，不能仅凭主持人/频道相同推断归属，系统会拒绝接管。需要先人工核实原任务及工作目录；不要用第二个实例的 install 自动修复来源不明的任务。

## 4. 回滚边界与安全保障

1. **数据与配置格式零破坏**：
   - 本次改动不修改 `events.jsonl`、`shared-memory/*.jsonl`、`state.json`、`messages.sqlite3` 的存储结构，也不改动完备 `config.json` 的字段名。
2. **回滚步骤**：
   - 若需将代码回滚至本改动之前的版本，已显式写全字段的 `~/.bothouse-maomao/voice/config.json` 与 `~/.bothouse-maomao/autonomy/config.json` 可继续被旧版直接读取。
   - 注意：旧版 `voice` 仅允许 `project == "gge"`；若新创建的独立实例配置了其它角色（如 `"project": "cursor"`），在旧版代码下无法启动该非 `gge` 实例，但不会影响原 `gge` 实例。
3. **故障隔离保证**：
   - 任何配置缺失或校验错误均在本地配置加载阶段终止，不会向桥接 Socket 发送请求、不会向 Discord 发言，也不会修改其它实例的状态文件。
