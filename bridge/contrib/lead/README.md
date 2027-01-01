# 一句话切主角色（作者本机原样搬运）

- `../gate/lead.py`：识别「码农，你当主」「换回协调员」「让笔杆兜底」这类话（规则，不调模型；问句不算），
  当前主角色存产品数据目录的 `lead.json`（可用 `BOTHOUSE_DATA_DIR` 指定；`GATE_LEAD_FILE` 可显式覆盖），gate 每次判定实时读。
  团队名单和别名取 gate 的团队文件（`gate-team.json` / `GATE_TEAM`），成员可加 `"id"`（平台用户 ID，认 `<@id>`）。
- `../gate/gate.py`：`route()` 先认切换，再按当前主角色分流（主走主的规则，其余走 sub 规则）；
  `POST /lead {"action": "get"|"set", "who": ...}` 给角色自己查/自己当主；`/context` 切换后给每个角色附一次主/次身份段。
- `lead`：命令行客户端，`lead`（查）、`lead me`（按 `CC_PROJECT` 认自己）、`lead 码农`。

需要装 gate（同作者本机）：没装 gate 时不生效。

## 派单依据

`th give` 按真人消息核对任务。明确同意后附带催促，仍以被回复的具体提议为准；多项清单可以分开派，互斥选项要先选定。只追问进度时，原任务文件仍有效，后续分项沿用同一次批准。换人、改口、叫停或发出新指令后，不能借用旧同意。

## 局部等待

工作区照旧用 `th ask`。收到提问的负责人对照原交接，先把还没分派的剩余工作用消息里带时间的 `th steps --id 编号 --at 提问时间 --file -` 登记，再答复或转问。不必为了拆步骤等用户再开口。

```json
{"blocked":"确定列表接口分页大小","steps":[{"key":"prep","what":"整理列表接口样本","after":[]},{"key":"verify","what":"核对列表接口分页结果","after":["blocked","prep"]}]}
```

`blocked` 沿用提问编号。`after` 只能引用它或先写的步骤，只有明确独立才写 `[]`。依赖未查清不派，不把已交回当已验收。原号用 `th again` 收答复；任务板或工作区变化后，桥只认领空位。整件按原目标验收，整件暂停用输出的总目标编号。

自动续办由其他角色代为触发时，拆出的步骤沿用原任务的派出人和已登记的固定执行人，不按触发者重新选人。每次认领成功后重新核对剩余步骤的依赖与目标版本，避免原号接回导致同批其他步骤使用旧版本。

同频道的任务互相等待时，桥只立即安排一次原任务接续；同一等待又出现则保留任务和原因，不循环派发。真正需要派出人决定时用 `th ask`，不要报成外部等待。

交回等待必须给出可核实的任务编号、合并请求或有效的「再看」时间。缺触发条件、等原派出方确认或重复互等时，任务进入内部暂停，由原派出人接续；不会默认等一小时，也不要求用户登录。

开启主动进度播报后，长程目标每十分钟向所属聊天汇总。里程碑或阻塞变动提前送达；没有可核对里程碑时只报任务状态，不估算完成比例。暂停或结束后不再发周期消息。

## 主角色工作手册（仅当前主角色可用）

- `PLAYBOOK.zh-CN.md`（原文）/ `PLAYBOOK.md`（英文译本）：主角色怎么带团队并行干活。
  gate 的 `/context` 给每个回话的角色附这份手册（`../gate/lead.py` 的 `playbook()`），不看谁当主；换主后每个角色的下一轮各收到一次。
  `GATE_PLAYBOOK=<文件>` 换成英文版或自己的版本，`off` = 不附。默认先读 `<数据目录>/collaboration/runtime/lead/PLAYBOOK.zh-CN.md`（桥写的唯一一份 lead 工具），没有再读 gate 旁的 `../lead/`。
- `DEPT_MANAGER.zh-CN.md`：工作区做法（工作区里的主角色当部门经理：自定做法、开工核前提、两轮不降换方法、给自己配秘书）。
  gate 的 `/context` 只在工作区会话里、任务板上有绑到这个工作区且没暂停的活时附给在这个工作区干活的角色（`lead.py` 的 `dept_manager()`，不看谁当主），每接一件新活收到一次；聊天频道不附。
  跟主角色手册同目录；`GATE_DEPT_MANAGER=<文件>` 换成自己的，`off` = 不附。
- 手册里用到的脚本（都从 gate 已有的配置读，见 `_team.py`，不写死名字和 ID）：
  - `th`：把活交给工作区、收回来的唯一入口（give、back、ask、ok、no、again、say、goal），不带参数跑一次看用法。
    工作区：配了 `WS_CHANNEL` 或团队文件顶层 `"workspace"` 就固定用它；没配就走桥的共享池（`<桥> workspace list/claim/new`，各平台同一套）。
    交活时在任务板上记一条并绑这个工作区。`th ok <编号> "<逐条>" <成品路径…>` 放行时把成品一起发到交活的聊天频道，照原件做的活先过原件对照。
    测试：`python3 test_th.py`（临时目录、假桥，不走网络）。

## 测试隔离和预演（PLAYBOOK「隔离用的命令」节）

- `iso-check before | after <目录> [--owner <名>]`：测前拍线上环境快照并新建 `/tmp/iso.*` 隔离目录；
  测完对比快照、删掉目录。按会话登记（会话键 `--owner` > `CC_SESSION_KEY` > `CC_SESSION` > `CLAUDE_CODE_SESSION_ID`），
  after 必须给目录，只删本会话登记过的。before 另写 `$ISO_DIR/env.sh`：起测试桥或脚本前先 source，清掉从本桥继承、指向线上的
  `CC_*`/`BOTHOUSE_*`/`GATE_*`/`BOARD_*`/`DSH_*`/`CONEST_*` 变量，`HOME` 换成 `$ISO_DIR/home`。快照看数据目录（`BOTHOUSE_DATA_DIR`、`~/.bothouse`、`~/.cc-connect`）和其中的
  `run/api.sock`、`CONEST_COLLAB_DATA`/`~/.conest-collab`、管理端口（`ISO_CHECK_PORTS`，缺省 9820）、桥程序文件
  （`CC_BIN`、PATH 上的 bothouse/cc-connect）。记录目录 `ISO_CHECK_STATE`（缺省 `/tmp/iso-check.d`）。
- `iso-check before` 还按工作区号分端口段（42000+N×100 起 100 个，写进 `$ISO_DIR/ports.env`，含 jiuwen 前端/WEB/网关/AgentServer），起测试实例前 source 它；`ISO_PORT_SLOT` 可指定段号（测试用）。
- `merge-gate record|check|guard`：PR 进发布分支前要有真实登录态、用户入口的截图或日志登记（跟着提交走）；`~/.claude/hooks/bash-guard.py` 规则 9 调它拦合并、转非草稿、批准评论、建非草稿发布分支 PR。
- `rehearse-copy <真实配置> [<目录>] [--keep-secrets]`：把真实配置 `cp -a` 进隔离目录（缺省调 `iso-check before` 新建 `/tmp/iso.*`，登记失败就中止），
  默认脱敏（键名含 token/secret/password/api_key/key_id/encrypt_key/aes_key/wps_sid/webhook_url 的值，含带引号键和 TOML 多行串；URL 的 token= 和 `user:pass@`；所有文本文件都扫，含 `.bak-*`），打印 `HOME=`、`CONFIG=`。
- `rehearse-copy --restore <config.toml> [<备份>] [--dry-run]`：把设置向导/`setup apply` 写配置前留的 `config.toml.bak-<时间>`
  （缺省最新一份里与当前内容不同的那份，连跑会逐份往前退）装回；装回前把当前文件留成 `config.toml.pre-restore-<时间>`（不算备份，不会被下次 --restore 选中，可显式给它撤销回滚）。重启桥后生效。
- 测试：`python3 -I test_iso_rehearse.py`（可设 `ISO_DIR` 放临时文件；假 HOME、假 PATH，不读写真实配置）。

## 任务板、过会儿回来、安全重启

- `board`（实现在 `../gate/board.py`）：谁手上有哪件事、做在哪、做到哪。`board add <事情> <分支/PR/路径> <状态> <谁> [--next 几点看]`、
  `board update <编号> <状态> …`、`board done <编号> <返工次数> [原因]`（返工次数必填，大于 0 时原因必填）、`board archive <编号> <理由> [--superseded-by <替代编号或依据>]`（留痕归档已过时或被替代的条目，不算已完成、不削弱正常验收门禁）、`board pause <编号> [原因]` / `board resume <编号>`。

  待办（排在 bug 后面的小问题、非阻塞的验收发现）用 `board backlog <编号...> [--why 原因]` 挪进去，`board backlog` 单列：
  它们留在 `board.jsonl`（不删、不算做完），但默认列表和置顶团队板都不显示，只在板末留一行「待办 N 件」；`board resume` 拿出来。

  暂停的排队任务留在原队列位置，派发跳过它并继续后面的任务；`board resume` 会自动继续原队列，不重新占用旧工作区。队列中的暂停项不自动收起。每小时收口列出暂停原因和时长，超过一个周期向暂停人（不在则主角色）提醒一次，恢复后旧提醒失效。

  派活人用 `board pr <编号> <完整 GitHub PR 链接> no-deploy` 绑定本次交接明确“不部署”的 PR；需要部署时填 `deploy`。绑定只针对当前执行代次，不从报告正文猜测部署范围。现有每小时看门核对绑定的 PR，合并且无需部署时转“待收口”并复用验收提醒；合并不等于验收。验收人核对后用 `board done` 收口。绑定 `deploy` 的 PR 合并后转「等发布」（团队板单列，不算卡住、不算没人验收）；桥以新版本起来后（启动时和每小时收口），主角色用本进程的版本提交自动跑 `board deployed <提交>`：已含在这次部署里的转「待上线验收」，再按自动选审核人派非作者做上线验收。手跑 `board deployed <提交> [编号...]` 效果相同。`board merged` 可立即核对，不部署、不合并 PR。无人验收的默认超时沿用看门周期，已有显式配置仍优先。
  `board add` 拒收纯回看条目（事情以「#编号」开头指向板上另一条，或状态以「等着」开头又没有 PR 号/路径），回看用 `later <编号>`；`board next` 只给 later 用（要 `BOARD_LATER=1`）。
  th give 建的条目绑着工作区：`board pause`，或 `board update` 把「谁」改成别人时，跑 `<桥> workspace park`
  放掉它在那里的那件交接；那里没别的活在做，桥把工作区放回池子并清会话。手动 add 的条目不动桥。板子存 `BOARD_DIR`（默认 `<GATE_SETUP_DIR>/team`），
  `../gate/ctxsvc.py` 把整张板附进每个 bot 每轮的上下文（板子变了才重推，没用过任务板不附）。
  板子不自己发置顶卡、不读平台 token：桥的原生团队板读同一个 `board.jsonl`，在条目所在频道的团队板里出一节「任务板」
  （四平台通用；`BOARD_DIR` 要和 `team_status_dir` 是同一个目录，产品默认都是 `<数据目录>/team`）。
  暂停条目自动收起：开关和闲置门槛是整块板子的设定（共用这块板的所有角色和桥跑的定时检查都按它），只存 `<BOARD_DIR>/board-prune.json`，
  只由 `board prune --off`（关）、`board prune --on`（开）、`board prune --idle <小时>`（改闲置门槛）写，三条都打印当前设定；不读环境变量。
  文件没有 = 开、门槛 24 小时；文件坏了 = 不自动收起，并在 stderr 警告一行，跑 `--on` 或 `--idle` 从默认重写。
  `board prune [--dry-run]` 手动收一次（`--dry-run` 只列出不写），其他 board 命令也会顺带收；收起的条目进完成记录，`board resume <编号>` 可找回。
- 集中发布前：`board hold [编号...] [--why 原因]` 把要停下的活标「为发布暂停」（不给编号 = 所有在工作区里、没交回、没暂停的条目），再通知它们保存停点。
  标着的条目团队板列在「等发布」下、不算卡住；这期间被打断或报错的轮不计入看门的连续失败，也不被看门叫醒。发布切完、桥重启后，新进程把重启前标的条目
  逐件叫回原工作区从停点续，并去掉标记。发布取消或改期、桥没重启时，用 `board unhold [编号...]` 手动去掉。
- `later <任务板编号> <延时如 10m> "<到点要做什么>"`：挂 `cc-connect timer`，并在任务板上这条已有条目记「下次看 几点」（只改「下次看」，
  不新建回看条目），用户在团队板上看得见。所有角色（主和次）都能用：没有条目先 `board add` 正经条目；会话按 `CC_SESSION_KEY`、
  `CC_SESSION` 顺序取，都没有就报错、不写板；定时挂不上会把「下次看」改回原值。DSH 运行时会删掉名字含 KEY 的环境变量（dsh-subprocess 过滤
  `/KEY|PASSWORD|SECRET|TOKEN/i`），所以 DSH 的启动入口要加一行 `export CC_SESSION="${CC_SESSION_KEY:-}"`。
- `safe-restart "原因" "重启后接着做的事|无" [任务板编号]`：等本轮回复发出再用 launchd 重启 cc-connect，约 2 分钟后叫醒本会话接着做（给了编号就用 `later` 记在那条上）。
  桥由看护进程（keeper，launchd 下的默认）跑着时不重启：给看护进程发 SIGHUP 换新，旧进程只把手上在跑的轮跑完再退，新进程马上接新消息，各频道一轮都不打断、不停收新活（#2481）；记录在 `safe-restart.log` 的「换新完成」行和 `logs/keeper.log`。
  默认用 `bothouse daemon restart` 重启、读桥导出的 `CC_LOG_FILE`；自建 launchd 服务时设 `CC_LAUNCHD_LABEL`；可选 `CC_LOG`、`CC_RESTART_LOG`、`CC_SIGN_BIN`+`CC_SIGN_ID`（签名检查）、`CC_PRE_RESTART`（重启前检查，失败只警告）。

## Install from the published binary

`bgrun <name> <timeout-seconds> <command...>` acknowledges a detached supervisor and the actual command startup before returning a run ID. A command that fails during the 0.1-second startup observation returns nonzero with its log; later failures and timeouts write `exit` and schedule the existing session wake. A zero timeout retains the previous unlimited behavior. Closing the launching terminal or process group does not stop the supervisor. Run artifacts live in the bridge-injected `CC_RUNS_DIR`, computed by the same method used by its idle watcher; standalone calls use the existing collaboration data-directory resolver. `bgrun status [id]` reads that same directory. Timeout terminates the task process group and records exit 142 before waking the session.

The workspace watch counts a tracked run as progress only while its supervisor is alive, its exit receipt is absent, and its log was updated within the configured watch interval (ten minutes by default). Creating the log gives a new command one interval to begin output. A silent command, including one with zero timeout, stops suppressing the periodic and idle watches after that interval; the watch does not terminate it. Continuing output renews progress without the native background-task renewal cap. The command timeout remains independent and still supplies the existing exit and completion wake.

Run `bothouse setup lead install --work-dir /path/to/role --agent codex`
(optionally `--config /path/to/config.toml`). This extracts the embedded `lead/`
and sibling `gate/` files into `<data_dir>/collaboration` and adds absolute paths
to the role persona. Re-running refreshes tools without duplicating that block;
installed files you edited are skipped and listed unless you pass `--force`.
Python 3 and a POSIX-compatible shell are required. Configure `GATE_TEAM` or
`GATE_SETUP_DIR/gate-team.json`, `BOARD_DIR`, and platform credentials separately;
the example team is only a template. The scripts are installed, not a gate service.

`later` and `th` accept `CC_BIN` for the bridge executable and otherwise search
`bothouse`, then `cc-connect`. DSH exports `CC_SESSION`
from its runtime session key before its subprocess environment filter.
`board done <id> <rework-count> "<reason>"` archives rework data (count required, reason required when it is above 0);
`board archive <id> "<reason>" [--superseded-by <ref>]` retires obsolete or superseded items with audit fields without marking them completed;
`board add` refuses pure look-back items (use `later <id>`), and `board next` is reserved for `later` (`BOARD_LATER=1`);
`board rework [days]` summarizes the last 14 days by default.
`safe-restart` restarts through `bothouse daemon restart` by default (or `launchctl kickstart` when `CC_LAUNCHD_LABEL` is set);
installation does not invoke it or restart a running bridge.
