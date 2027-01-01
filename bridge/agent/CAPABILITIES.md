# CLI 能力表

桥让每个 CLI 适配器「能接多少接多少」：core 用类型断言看适配器有没有某个可选接口，有就用，没有就走退路。以前缺的那部分哪里都没写，新 CLI、新能力一上线才撞到。本表让每个 CLI 对每项可选能力表态。

检查：bridge/cli_parity_test.go（在 bridge/ 下跑 `go test -tags no_web -run TestCLICapabilityParity .`）。
CLI = agent/ 下调用 core.RegisterAgent 的目录。dsh 和 devin 内嵌 acp 的适配器，acp 有的它们也有。
能力 = core 用类型断言检查、至少一个 CLI 实现了的接口（内联匿名接口记作 `anon:<方法名>`），外加 core/cli_traits.go 那张表里按 CLI 名字定的三项（重启后接着原会话、认遗留进程、代码地图 hook；这三节多一列 grok，它是 acp 跑 Grok 时的 hook 口味）。
每一节「## <能力>」下每个 CLI 写一次：「- <CLI>[, <CLI>…]: 有」或「- <CLI>[, <CLI>…]: 没有：<原因>」；有 CLI 写了没有的，这一节要有一行「退路：<没有这项时桥改走哪条路>」。
没有基线：新加一项能力或新接一个 CLI，没在这里填就红。「有」只按方法名判断（和平台能力表同一个已知限制），方法在但实际返回空的写在备注里。
原因写「没核」的，是只确认了适配器没接，没查这个 CLI 自己能不能做。给各 CLI 补能力不在本表范围。

## 重启后接着原会话

桥重启打断了一轮后，用 CLI 保存的会话 id 把旧上下文接回来继续做。名单现在是 core/cli_traits.go 的 cliTraitTable[...].ResumesSession（agentResumesSessions 读它）；当前为 true 的只有 claudecode、codex。另外，运行中的会话自己说能按 id 恢复（core.ResumableSession.CanResume：ACP 服务端在 initialize 里宣告 loadSession 或 session/resume，比如 DSH）时，这一轮记下 TurnJournalEntry.AgentCanResume，续做同样接原会话（turnResumesSession，#2897）。

退路：名单外的 CLI 不恢复会话，续做时 resumable=false，buildTurnResumePrompt(en, true) 把原始用户消息完整重发给一个新会话；名单内的 CLI 若恢复后立刻出错，则用同一份完整提示作 fallback；ACP 的 session/resume 在启动时就失败、桥改开新会话时，第一轮也改发这份完整提示（interactiveState.resumeStartFailed）（core/turn_resume.go:523-528，注释「Others get the original message in full」在 core/turn_resume.go:307-308）。

出处：core/turn_resume.go:307-311、core/turn_resume.go:523、core/cli_traits.go:13-16 与 :26-44

- claudecode, codex: 有
- acp, antigravity, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：没列进名单（这个 CLI 的会话 id 在桥重启后能不能接回旧上下文没核）
- grok: 没有：grok 是 acp 的 hook 口味，会话按 acp 算

## 认遗留进程

重启续做前，确认旧 agent 进程组已退出，避免两个进程写同一个会话；orphanMarkers 给出命令行里必须同时带的子串，用来确认某个进程组确实是本桥的（防 pgid 被复用）。当前 claudecode 是 <dataDir>/agent-prompts，codex 是 exec 加 --skip-git-repo-check（core/cli_traits.go:46-58）。

退路：返回 nil 的 CLI（名单外全部）：reapTurnOrphan 里 markers 为空，hasAllMarkers 对空列表恒为 true，所以只要日志里记了 pgid、进程组还活着且启动时间不晚于该轮开始加 2 秒，就按进程组整个杀掉，不再看命令行特征（core/turn_orphans_unix.go:150-181、core/turn_orphans.go:20-35）。但实际上这些 CLI 多半根本没有 pgid：journal 只在会话实现 AgentProcessInfo 时记 pid/pgid（core/turn_journal.go:658），只有 claudecode 和 codex exec 实现；没记 pgid 时 reapTurnOrphan 直接返回 nil，什么都不杀，直接续做。启动时的「游离进程扫描」reapStrayAgentProcesses 和续会话前的 stopAgentProcessesResuming 都只认 claudecode 的标记，其他 CLI 不参与（core/turn_orphans_unix.go:118、206）。

出处：core/turn_orphans.go:16-23、core/turn_orphans_unix.go:114-118、150-181、core/turn_journal.go:658

备注：acp、antigravity、codex app_server: 文件头注释说它们起子进程不 Setpgid，留在桥的进程组里，桥由 launchd 管（com.zuiho.cc-connect），桥死时 launchd 杀整组（AbandonProcessGroup 关着），所以不会成孤儿；前提是靠 launchd，换别的方式跑桥这些子进程可能活下来（core/turn_orphans.go:7-13）；注意：该注释与代码有出入，agent/acp/proc_unix.go:13-21 的 prepareCmdForKill 设了 Setpgid，agent/acp/session.go:184 调用；agent/codex/appserver_session.go:377 也调用 prepareCmdForKill（codex 的该函数也设 Setpgid，agent/codex/proc_unix.go:19）。antigravity 里没找到 Setpgid。但这几类会话没实现 AgentProcessInfo（codex 注释写明 app_server 不记，agent/codex/session.go:1111-1113），所以 journal 里也不记 pgid，续做时不会被清理。该出入请核。；codex: codexSession.ProcessID 注释写明 app_server 后端不记 pid，只有 exec 记（agent/codex/session.go:1111-1113）

- claudecode, codex: 有
- acp, antigravity, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：没列进名单（桥没有登记这个 CLI 进程的命令行特征）
- grok: 没有：grok 是 acp 的 hook 口味，进程按 acp 算

## 代码地图 hook

codemap-inject（子 agent 派发时前置代码地图）和 codemap-fill（子 agent 结束时把「地图要补的条目」补回地图）这两个 hook，只对适配了该 CLI 派发和完成事件的 CLI 生成。名单是 core/cli_traits.go 的 CodeMaps 列，codeMapCLI 读它；当前 true：claudecode、codex、dsh、gemini、grok。

退路：名单外的 CLI（acp、antigravity、copilot、cursor、devin、iflow、kimi、opencode、pi、qoder、reasonix、tmux）：默认装 hook 时从 hook 列表里删掉这两个，所以它们的子 agent 派发不会带代码地图，也不会回填；显式指定 Only 要这两个 hook 时报错 hook "xxx" is not adapted for <cli>（core/agent_hooks.go:627-631、core/agent_hooks.go:646-648）。

出处：core/agent_hooks.go:70-76、core/agent_hooks.go:627-648、core/cli_traits.go:26-44

- claudecode, codex, dsh, gemini, grok: 有
- acp, antigravity, copilot, cursor, devin, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：没列进名单（这两个 hook 没适配这个 CLI 的派发和完成事件；经 ACP 跑的 Grok 单列为 grok）

## APIBalanceProvider

让适配器告诉 core「这个 CLI 现在用的是哪组 API 地址和密钥」，core 据此去查中转站账户余额（走 API 余额而不是订阅额度）。

退路：没实现时 core 改看 ProviderSwitcher 的当前 provider，有 APIKey 或 BaseURL 就用它；两者都没有则返回 nil，不查余额，沿用订阅额度那条路径。

出处：core/account_balance.go:15, core/account_balance.go:25

- claudecode, codex: 有
- acp, antigravity, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## APIRetryReporter

让会话报告 CLI 正在重试失败的 API 请求（第几次），进度卡上显示「接口无响应，重试中（第 N 次）」。

退路：断言失败得到 nil，retry 当 0；进度卡只会在等模型超过阈值后显示「在等模型 N 秒」，看不出是在重试。

出处：core/engine_turn_loop.go:172, core/interactive_turn.go:230, core/subtasks.go:38, core/subtasks.go:142

- claudecode: 有
- acp, antigravity, codex, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## AccountHomeSwitcher

CLI 的登录目录可以指向别处（Claude Code 的 CLAUDE_CONFIG_DIR、Codex 的 CODEX_HOME），一个项目就能切换不同登录账号。

退路：切账号命令直接返回 ErrNoAccountHome（「this agent cannot switch accounts」）；查当前账号目录返回 ""（用 CLI 自带默认登录）；建工作区 agent 时跳过设置账号目录。

出处：core/account_home.go:18, core/account_home.go:26, core/account_home.go:36, core/engine_turn.go:634, core/interfaces.go:594

- claudecode, codex, gemini: 有
- acp, antigravity, copilot, cursor, devin, dsh, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## AgentDoctorInfo

告诉 /doctor 这个 CLI 的可执行文件名和显示名，用来在 PATH 里查二进制。

退路：二进制名用 agent.Name()，显示名等于二进制名，然后照常 exec.LookPath 检查。

出处：core/doctor.go:73, core/doctor.go:50

- acp, claudecode, copilot, cursor, devin, dsh, kimi, pi, qoder: 有
- antigravity, codex, gemini, iflow, opencode, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## AgentProcessInfo

让会话报出本地进程的 PID 和进程组 ID，写进回合日志（turn journal），之后桥重启或回合被切断时能找到并清理遗留进程。

退路：断言失败就不记 PID/PGID（日志里 AgentPID、AgentPGID 保持空），journalAgentProcess 直接返回；孤儿进程清理拿不到这个 CLI 的进程信息（清理逻辑本身没细读，只核到记录这一步）。

出处：core/turn_journal.go:563, core/turn_journal.go:658, core/turn_orphans.go:52

- claudecode, codex: 有
- acp, antigravity, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## AgentSessionCanceller

/stop 时只取消当前这一轮，会话和进程继续活着，下条消息接着用。

退路：没实现（或 CancelTurn 返回错误）时走 normalCleanup：标记会话停止、从状态表删掉、后台 Close 掉整个 agent 进程；下条消息起新进程，靠已存的会话 ID 续上。排队消息按普通路径处理。

出处：core/engine_cmd_stop.go:121, core/engine_cmd_stop.go:139, core/engine_cmd_stop.go:169, core/interfaces.go:811

备注：antigravity: stream 传输下 agy 常驻一个进程，stream-json 输入没有取消事件，单轮停不掉，所以 CancelTurn 固定返回错误，让 core 退回 Close（agent/antigravity/stream_session.go:126-133）

- acp, antigravity, claudecode, codex, devin, dsh: 有
- copilot, cursor, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## AgentSessionForceKiller

桥停止时，会话 Close 超过 20 秒预算还没返回，就对整个进程组直接 SIGKILL，避免留下孤儿进程。

退路：没实现时只打一条 warn 日志「session close over budget, no force kill」，不再强杀，只能等 Close 自己返回（桥可能先退出，进程残留）。

出处：core/stop_sessions.go:75, core/stop_sessions.go:20

- claudecode, codex: 有
- acp, antigravity, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## AgentSessionRestartCloser

同一个 agent 会话要立刻重开（换任务时回收旧会话）时，跳过 Close 对「后台任务不会因 stdin 关闭而退出的进程」的等待。

退路：走普通 closeAgentSessionWithTimeout，等进程自己退出，超时才强关；换任务的首轮可能被拖慢。

出处：core/engine_turn.go:843, core/interfaces.go:902

- claudecode: 有
- acp, antigravity, codex, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## BackgroundTaskReporter

报告 agent 进程里还有几个后台命令在跑、最近一次降到 0 的时间；core 据此延后空闲关会话，避免杀掉后台活。

退路：断言失败视为没有后台任务：空闲计时到点就关会话（agentSessionIdleDeferral 返回 0），「还有后台活」的提示里也不列后台命令。后台命令若还在跑，会随进程被关掉。

出处：core/engine_agent_session.go:195, core/engine_agent_session.go:227, core/engine_agent_session.go:267, core/interfaces.go:884

- claudecode: 有
- acp, antigravity, codex, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## CachedUsageReporter

会话在正常回合里已经拿到额度快照（如 Codex app-server 的 rate-limit 通知），无需联网就能读，回复页脚每条都带上「5h 剩 94% · 周 92%」。

退路：没实现时页脚不用缓存额度，改走 supportsUsageReporting 判断：支持 UsageReporter 的就联网查（有超时），不支持的页脚显示「额度不支持」；额度耗尽判断时也退到向失败会话直接 GetUsage（10 秒超时）。

出处：core/engine_reply_footer.go:283, core/engine_reply_footer.go:289, core/engine_reply_footer.go:555, core/quota_cooling.go:150, core/quota_cooling.go:159, core/interfaces.go:673

- antigravity, codex: 有
- acp, claudecode, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## CommandProvider

让 agent 给出放自定义斜杠命令 .md 文件的目录（如 .claude/commands），core 扫描后注册成斜杠命令。

退路：不调用 e.commands.SetAgentDirs，该 CLI 没有从目录来的自定义斜杠命令，只有桥自带命令。

出处：core/engine.go:865, core/interfaces.go:818

- antigravity, claudecode, gemini: 有
- acp, codex, copilot, cursor, devin, dsh, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## ContextCompactionReporter

声明这个 agent 压缩上下文时会发 MetaContextCompacted 事件，team 模式规则于是「每个 agent 上下文只发一次」，压缩后再重发。

退路：core 靠 checkRulesContext 自己猜：读会话 handoff 的 ContextTokens（SessionHandoffReader）或 ContextSizeReader 的 token 数，比上次缩小超一半就认为被压缩、重置规则；两者都没有就整个会话周期内只发一次规则，压缩后规则可能丢。

出处：core/team_mode.go:370, core/team_mode.go:359, core/team_mode.go:351, core/interfaces.go:530

备注：codex: 只有 app-server 后端会上报 contextCompaction，exec 后端压缩时不告知桥，所以 ReportsContextCompaction 仅在 backend==app_server 时为 true（agent/codex/codex.go:206-211）

- claudecode, codex: 有
- acp, antigravity, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## ContextCompressor

给出该 CLI 的原生压缩斜杠命令（如 /compact），/compress 和自动压缩把它当消息发给 agent 进程。

退路：没实现，或 CompressCommand 返回 ""，/compress 回复「当前 Agent 不支持上下文压缩。可以使用 /new 开始新会话」；自动压缩则静默跳过。注意清单 has(11) 里 antigravity、codex、copilot、cursor、gemini、kimi 实际返回 ""，等同没有；真正有命令的是 claudecode（/compact）、iflow（/compress）、opencode、qoder、reasonix（/compact）。Codex 另有 NativeContextCompressor，core 优先走它。

出处：core/engine_cmd_stop.go:226-229, core/engine_cmd_stop.go:286, core/interactive_turn_result.go:737, core/interfaces.go:764

备注：gemini: Gemini CLI 没有交互式 compress/compact 命令，返回 "" 让 core 报「不支持」而不是把 /compress 当提示词发给模型（agent/gemini/gemini.go:331-335）；copilot: Copilot 没有内置 compact/compress 命令（agent/copilot/copilot.go:426）；codex: exec/resume 模式下 /compact、/clear 不能可靠执行，可能被当普通文本（agent/codex/codex.go:811-813）；Codex 改走 NativeContextCompressor（agent/codex/compact.go:17）；antigravity: 返回 ""；agy 压缩靠它自己的自动压缩阈值（AGY_CLI_AUTO_COMPACT_OVERRIDE，默认 200000），桥只设这个环境变量（agent/antigravity/compaction.go:9-18, agent/antigravity/antigravity.go:342）

- antigravity, claudecode, codex, copilot, cursor, gemini, iflow, kimi, opencode, qoder, reasonix: 有
- acp, devin, dsh, pi, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## ContextSizeReader

返回 agent 上次报告的某会话提示词 token 数，供 core 判断上下文是否被压缩过（目前 acp/Grok 用）。

退路：断言失败就拿不到 token 数，checkRulesContext 不记录；没有别的来源（SessionHandoffReader 也没有）时，团队规则在会话期间只发一次，不会因压缩而重发。

出处：core/team_mode.go:382, core/team_mode.go:355, core/team_mode.go:362

- acp, devin, dsh: 有
- antigravity, claudecode, codex, copilot, cursor, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## ContextUsageReporter

运行中的会话报告真实上下文用量（已用、窗口大小、缓存 token 等），回复页脚据此显示「模型 · 努力度 · ctx 百分比」。

退路：返回 nil，页脚第二行拿不到上下文用量，不显示 ctx 百分比（只可能剩模型/额度行）；CCD 风格状态栏页脚不出（回落默认页脚）；自动压缩的用量估算也少一个来源。

出处：core/engine_reply_footer.go:643, core/engine_reply_footer.go:88, core/engine_reply_footer.go:777, core/interactive_turn_result.go:229, core/interfaces.go:731

- acp, claudecode, codex, copilot, devin, dsh, pi: 有
- antigravity, cursor, gemini, iflow, kimi, opencode, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## ContextWindowReporter

活会话报告 CLI 真正使用的上下文窗口大小，core 记下来，用于算「到多大就开新上下文」的阈值。

退路：不记窗口，contextFreshLimit 退到：优先取 handoff 记录的 CLI 上次自动压缩点的 85%，否则按 200k 窗口的 70%，再与 max_context_tokens 取小。

出处：core/handoff.go:198, core/handoff.go:244-259, core/handoff.go:191

- acp, antigravity, claudecode, codex, devin, dsh: 有
- copilot, cursor, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## DSHKeyAgent

`bothouse provider ask-key` 给 DSH 角色存模型 key 时，问适配器这把 key 该写进哪个环境变量、对应哪个地址和模型（DSH 没有具名 provider）。

退路：按普通角色处理：key 存进角色的具名 provider（[[projects.agent.providers]]）；对非 DSH 角色调 DSH 存 key 的接口回「role … does not run DSH」。

出处：core/management_key_request.go:145、core/management_key_request.go:360

- dsh: 有
- acp, antigravity, claudecode, codex, copilot, cursor, devin, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：只有 DSH 用环境变量存模型 key，别的 CLI 用具名 provider，不需要这项

## EffectiveReasoningEffortReporter

回复脚注读当前实际生效的推理强度（用户没设时 CLI 自带的默认档）；只在 GetReasoningEffort 读出空时才问它。

退路：脚注改从模型名末段认档位（如 -medium、-high）；认不出就不写这一段，不编。

出处：core/engine_reply_footer.go:270

- claudecode: 有
- acp, antigravity, codex, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## HistoryProvider

从 CLI 自己的会话文件里读最近 N 条对话，给 /history 命令和历史卡片显示。

退路：只在桥自己记的历史（session.GetHistory）为空、且有 agent 会话 ID 时才去问适配器；没实现就不问，历史仍为空则回复「当前会话暂无历史消息」（MsgHistoryEmpty）。桥自己记了历史的会话不受影响。

出处：core/engine_cmd_info.go:824，core/engine_cards.go:420

备注：copilot: 虽然实现了接口，但注释写「Copilot does not expose a history RPC; return empty gracefully」，直接返回 nil（agent/copilot/copilot.go:420）

- claudecode, codex, copilot, pi: 有
- acp, antigravity, cursor, devin, dsh, gemini, iflow, kimi, opencode, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## LiveModeSwitcher

运行中的会话不重启进程、立刻切换权限模式（如 yolo/default）。

退路：断言失败则 applyLiveModeChange 返回 false，调用方改走「改配置后清掉交互状态、清空 agent 会话 ID、下一条消息新开会话/重启进程」的路径（engine_card_actions.go:225-232 可见 /mode 的这条路径）；定时任务的临时模式覆盖（applyLiveModeOverride）则返回 nil，即不做覆盖、也不恢复。

出处：core/engine_cmd_model.go:425，core/engine_sched.go:870

- acp, claudecode, devin, dsh: 有
- antigravity, codex, copilot, cursor, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## MemoryFileProvider

告诉桥这个 CLI 的项目级和用户级指令文件在哪（CLAUDE.md、AGENTS.md、GEMINI.md 等），供 /memory、绑定向导、人设页读写。

退路：/memory 回复「当前 Agent 不支持记忆文件」；管理页 persona 接口返回 400「this agent has no instruction file」；/bind 成功后不附带「在哪个文件里加说明」的提示；setup 向导返回 setupNoMemory（不写入指令块）。

出处：core/engine_cmd_sched.go:24，core/setup_wizard.go:2935，core/engine_bind.go:111、core/engine_bind.go:151

- antigravity, claudecode, codex, gemini, iflow, kimi, opencode, pi, qoder, reasonix: 有
- acp, copilot, cursor, devin, dsh, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## MidTurnSender

一轮还在跑时，把用户新消息插进这一轮（接口注释：ACP 的普通 Send 会跑完整一轮，所以要单独的 SendMidTurn，它要么并入当前轮，要么报错让消息排队）。

退路：断言失败就用 as.Send；但是否允许「忙时插入」先由 midTurnInjectCaps 决定：agent 名是 claudecode 或实现了 SupportsMidTurnInput() 才可注入，否则消息不注入、留在队列里等当前轮结束后作为下一轮处理。relay 提醒：不是 MidTurnSender 且不允许注入的 agent，提醒被丢弃（日志「agent does not fold mid-turn input; reminder dropped」）。

出处：core/gate.go:984（接口定义 gate.go:1042，caps gate.go:327），core/relay_watch.go:57

备注：antigravity(agy): agy 自己的 stdin 不能加入运行中的轮次，第二条 user 事件会被当成独立的下一轮；所以桥走 hook inbox（PreInvocation/Stop hook）把消息塞进当前轮（agent/antigravityhook/inbox.go:17）

- acp, antigravity, devin, dsh: 有
- claudecode, codex, copilot, cursor, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## MidTurnUndeliveredDrainer

会话在模型循环外（如 hook inbox）缓冲运行中插入的 mid-turn 消息时，在进程关闭后排空并返回尚未被读走的消息 ID，让 core 按原回复上下文通知发送方重发，避免已确认插入的消息随会话关闭静默丢失。

退路：断言失败时不生成 mid-turn 追踪 token，会话关闭时也不执行未送达排空与补发通知；直接经由 stdin/RPC 消费输入的后端不经过外部缓冲目录，无需此接口。

出处：core/gate.go:1024, core/gate.go:1176（接口定义 core/interfaces.go:971）

备注：antigravity(agy): 依赖磁盘 hook inbox 目录缓冲 mid-turn 输入，会话关闭时调用 Inbox.CloseAndDrain 排空未读消息 ID（实现 DrainUndeliveredMidTurn 见 agent/antigravity/midturn.go:158，CloseAndDrain 调用见 agent/antigravity/session.go:547，inbox 见 agent/antigravityhook/inbox.go）

- antigravity: 有
- acp, claudecode, codex, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：不经外部 hook inbox 目录缓冲 mid-turn 输入，适配器未接此接口

## ModeSwitcher

读/改权限模式（default、yolo 等）并列出该 CLI 支持的模式，供 /mode、状态页、管理页使用。

退路：/mode 回复「当前 Agent 不支持权限模式切换」；/mode 卡片显示同一句；/status 里不显示模式；卡片按钮 /mode 直接 return；管理页改 mode 时静默跳过。

出处：core/engine_cmd_model.go:322，core/engine_cards.go:150，core/engine_cmd_info.go:206、core/engine_cmd_info.go:680，core/engine_card_actions.go:219，core/management.go:1216

备注：codex: exec 后端没有审批 IPC，所有模式都按 approval_policy=never 跑，suggest 只表示意图；app_server 后端才有真实审批（agent/codex/codex.go:1001）

- acp, antigravity, claudecode, codex, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix: 有
- tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## ModelSwitcher

运行时读/切模型，并列出可选模型（先问 provider API，失败用内置列表）。

退路：/model 回复「当前 Agent 不支持模型切换」；模型卡片显示同一句；切模型的内部调用 switchModelOnAgent 直接返回 target 不做任何事；resolveModelSwitch 带 model 时返回「this agent cannot switch models」；modelOf 显示「默认模型」；自动模型分档（model_tier）对该 agent 直接跳过，验收轮也不换模型；工作区的 leadModelName 回退为「lead model」。

出处：core/engine_cmd_model.go:19、core/engine_cmd_model.go:182，core/engine_cards.go:47，core/model_command.go:93、core/model_command.go:241，core/model_tier.go:114、core/model_tier.go:230、core/model_tier.go:249，core/workspace_route.go:326

- acp, antigravity, claudecode, codex, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder: 有
- reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## ModelUsageReporter

按「这条回复用的那个模型」查额度用量（不同模型可能共用不同额度桶），用于回复页脚、额度冷却探测、额度归属判断。

退路：回复页脚和冷却探测退到 UsageReporter.GetUsage（账号级、不分模型）；quota_scope 里再退一步：只有 UsageReporter 且 model 等于 agent 当前模型时才用 GetUsage，否则 report 为空、沿用原 scope 不细分。

出处：core/engine_reply_footer.go:406，core/quota_cooling.go:574，core/quota_scope.go:56

备注：antigravity(agy): agy 没有 usage 子命令，stream-json 输出也不含额度；适配器直接调 Cloud Code 的 retrieveUserQuotaSummary 接口来实现（agent/antigravity/usage_cloud.go:28）

- acp, antigravity, cursor, devin, dsh: 有
- claudecode, codex, copilot, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## NativeCommandAgent

后端自带斜杠命令（ACP available_commands_update 广播的）时，让桥把「整条消息就是该命令」的输入原样转给后端，而不是当普通聊天文字；同时标出命令是否只读，非只读的要管理员。

退路：未知的 /xxx 先回复「未知命令」提示（MsgUnknownCommand，在 QQ 群里静默），然后照常交给 agent 当普通文本，不标记为原生命令。

出处：core/engine_commands.go:349（接口 core/interfaces.go:800）

- acp, devin, dsh: 有
- antigravity, claudecode, codex, copilot, cursor, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## NativeContextCompressor

不靠发 /compact 文本，直接在 CLI 传输层压缩已存的会话，压完才返回。用于 /compress 和自动压缩。

退路：断言失败就退到 ContextCompressor：发 CompressCommand() 返回的斜杠命令给 agent；两者都没有（或命令为空）则 /compress 回复「当前 Agent 不支持上下文压缩。可以使用 /new 开始新会话」；自动压缩走同一退路（没有原生压缩就不排队「回合后原生压缩」，改发斜杠命令）。

出处：core/engine_cmd_stop.go:221、core/engine_cmd_stop.go:226，core/interactive_turn_result.go:730，core/native_compact.go:195

- codex: 有
- acp, antigravity, claudecode, cursor, devin, dsh, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）
- copilot: 没有：Copilot 没有内置 compact/compress 命令（agent/copilot/copilot.go:426）
- gemini: 没有：Gemini CLI 没有交互式 compress/compact 命令（CompressCommand 返回 ""）（agent/gemini/gemini.go:331）

## PlatformPromptInjector

把平台格式说明（例如该聊天平台怎么排版）塞进 agent 的系统提示，开会话前调用；没有格式说明的平台会传空串以清掉上个平台的残留。

退路：断言失败就跳过，不注入平台格式说明；其余提示（指令文件、system prompt 等）走别的机制，不受影响。

出处：core/engine_turn.go:879

- claudecode: 有
- acp, antigravity, codex, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## ProviderSwitcher

一个 CLI 配多个 API provider（地址/key/env），运行时列出、切换，并在建工作区 agent 时把 provider 复制过去。

退路：/provider 回复「当前 Agent 不支持 Provider 切换」；switchModelOnAgent 退到只 SetModel（并存配置）、不处理 provider 对应的模型；建工作区 agent 时不复制 provider；配额 scope 用 agent 名加默认账号标识，不区分 provider 端点；管理页相关接口各自处理（management.go 多处，没逐个核）。

出处：core/engine_cmd_provider.go:50，core/engine_cmd_model.go:187，core/engine_turn.go:639，core/quota_scope.go:158，core/engine.go:2275

- antigravity, claudecode, codex, copilot, cursor, gemini, iflow, kimi, opencode: 有
- acp, devin, dsh, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## QueuedInputReporter

报告「已写给 agent 但还没答复」的用户消息条数，防止回合结束时把进程关掉，丢掉被插入却错过这一轮、紧接着另起一轮才答的回复（#2687）。

退路：断言失败视为 0 条在途，不据此阻止关进程；之后只看 unsolicited 读取器是否还有活（agentStillAnswering 后半段）。

出处：core/engine_agent_session.go:214（接口 core/interfaces.go:893）

- claudecode: 有
- acp, antigravity, codex, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## QuotaScopeProvider

由适配器给出「额度账号」和「额度分组」（哪些模型共用同一额度），让桥按真实账号/分组来冷却和判断限额。

退路：账号用桥默认值（home 目录标识），分组用 "account"（整账号保守算）；再被 ProviderSwitcher 的活动 provider 端点/key 覆盖。

出处：core/quota_scope.go:149（接口 core/quota_scope.go:107）

- acp, antigravity, claudecode, codex, devin, dsh: 有
- copilot, cursor, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## cachedQuotaScopeProvider

团队心跳只读取已确认的额度归属，凭据变动后按未知处理，不启动账号查询进程。

退路：其余适配器使用原有 QuotaScopeProvider 或默认归属。

- claudecode: 有
- acp, antigravity, codex, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：不使用 Claude 登录状态缓存

## quotaAccountRefresher

切换登录目录或遇到额度错误后，重新确认当前账号。旧会话的错误仍记在原额度池。

退路：没有此缓存的适配器在下次取额度归属时按原路径解析。

- claudecode: 有
- acp, antigravity, codex, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：没有待更新的 Claude 账号快照

## loginRefresher

向导登录成功后只更新使用对应登录目录的角色，多个角色共用同一份快照。

退路：没有匹配的角色时不预取，实际使用时再解析账号。

- claudecode: 有
- acp, antigravity, codex, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：不使用 Claude 向导登录缓存

## ReasoningEffortSwitcher

运行时读/切推理强度（thinking effort），并列出该 CLI 可选档位。

退路：/reasoning 回复「当前 Agent 不支持推理强度切换」；推理强度卡片显示同一句；resolveModelSwitch 带 effort 时若不是该接口（或档位不在列表、且不是 acp 的空列表情形），effort 不生效走 default 分支（该分支后续处理没核）；会话当前强度读出为 ""。

出处：core/engine_cmd_model.go:236，core/engine_cards.go:116，core/model_command.go:265，core/session_model_scope.go:161

- acp, claudecode, codex, devin, dsh, pi: 有
- antigravity, copilot, cursor, gemini, iflow, kimi, opencode, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## ResumableSession

运行中的会话自己说「这个对话以后能不能按 ID 恢复」（ACP 服务端在 initialize 里宣告 loadSession / session/resume 才知道）。

退路：断言失败就沿用 agent 的 SupportsStrictResume() 结果，即默认认为可恢复（前提是 agent 声明了 StrictResumeAgent 且 SupportsStrictResume 为真，否则整体为不可恢复）；结果用来决定回合结束后是否结束进程。

出处：core/engine_agent_session.go:113（接口 core/input.go:24）

- acp, devin, dsh: 有
- antigravity, claudecode, codex, copilot, cursor, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## SessionContextUsageReader

按原生会话 ID 读出上下文窗口的实际占用快照（进程关了也能读），用于会话交接（handoff）和 context 大小检查。

退路：先看 SessionHandoffReader（能读整份转录）；两者都没有则 contextHandoff 返回 nil：contextSize（冷会话按大小换新会话）直接跳过；seal 预写直接返回；handoff 文本构造里退到桥自己的历史 session.GetHistory(0)（「no transcript and no usage reader: the bridge's own history is still there」）。

出处：core/handoff.go:176，core/handoff.go:162、core/handoff.go:438，core/seal_ahead.go:91

- acp, devin, dsh: 有
- antigravity, claudecode, codex, copilot, cursor, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## SessionDeleter

让用户用 /delete 删掉某个 CLI 的历史会话（命令和卡片多选删除都用）。

退路：断言失败就回复「不支持删除」提示（MsgDeleteNotSupported），不做任何删除。

出处：core/engine_cmd_config.go:523；core/engine_card_actions.go:875

- antigravity, claudecode, codex, copilot, cursor, gemini, iflow, kimi, opencode, pi: 有
- acp, devin, dsh, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## SessionEnvInjector

启动会话前把按会话的环境变量（CC_SESSION_KEY、CC_HANDOFF、CC_AGENT 等）塞给 CLI 子进程。

退路：startWithSessionEnv 里断言失败就直接启动，不设 env、也不加启动锁；其余调用处（engine_turn、engine_tts_relay）直接跳过注入。进程里拿不到这些 CC_* 变量。

出处：core/agent_start_env.go:16；core/engine_turn.go:865；core/engine_tts_relay.go:186

- acp, antigravity, claudecode, codex, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder: 有
- reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## SessionHandoffReader

读旧会话的记录（最后回复时间、上下文 token 数、压缩摘要、之后的对话原文），开新会话时把旧上下文尾巴带过去。

退路：多处各走各的。/new 不带旧对话尾巴（engine_commands.go:665 整段跳过）；冷缓存换新会话（coldCacheHandoff）直接返回 nil，不触发；恢复失败、上游误拒、桥重启续做出错、prompt 过长这几类回退到新会话时不设 SetHandoffFrom，新会话不带旧对话，其中 prompt 过长的提示改成「之前的上下文靠频道记录补回」；规则上下文压缩检测（checkRulesContext）改读 ContextSizeReader，再没有就不检测。

出处：core/handoff.go:85, 341；core/engine_commands.go:665；core/engine_turn.go:1014；core/refusal_retry.go:69；core/turn_resume.go:792；core/team_mode.go:378

- antigravity, claudecode, codex, dsh, pi: 有
- acp, copilot, cursor, devin, gemini, iflow, kimi, opencode, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## SessionIDValidator

恢复会话前检查存着的会话 ID 是否真属于当前项目，防止串到别的项目的对话。

退路：断言失败就不校验，直接用存着的 ID 恢复。

出处：core/engine_turn.go:932

- claudecode: 有
- acp, antigravity, codex, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## SessionInstructionsInjector

启动会话前，按会话配置（[projects.session_instructions]）替换 CLI 内置的基础指令。

退路：断言失败直接 return，不注入，用 CLI 自带的提示词。

出处：core/session_models.go:133

- codex: 有
- acp, antigravity, claudecode, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## SessionModelInjector

启动会话前，按会话配置（[projects.session_models]）或定时任务指定的模型启动，不用整个 agent 的默认模型。

退路：断言失败就不设，会话用 agent 的默认模型。

出处：core/session_models.go:71；core/engine_turn.go:870

- codex: 有
- acp, antigravity, claudecode, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## SessionRecycleChecker

让 CLI 会话自己说「该换进程了」（例如登录账号变了），引擎在下一轮空闲前关掉旧进程、用同一对话 ID 重起。

退路：断言失败就一律视为不需要换，进程一直用到结束；排队消息循环里也跳过检查。

出处：core/engine_turn.go:705；core/engine_turn_loop.go:404

- antigravity: 有
- acp, claudecode, codex, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## SessionScopedCompressor

做原生压缩时，把该会话自己的模型和指令设置作为参数传进去，避免写到多会话共用的 agent 上。

退路：断言失败就调普通的 CompactSession(ctx, id)，不带按会话的设置（再往前还要先有 NativeContextCompressor，没有则不走原生压缩，这里没展开核）。

出处：core/native_compact.go:94

- codex: 有
- acp, antigravity, claudecode, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## SessionScopedUsageCapability

声明该 CLI 的额度读数属于创建会话时的账号/模型，切换账号后回复页脚的额度仍按会话创建时的范围算。

退路：断言失败或返回 false 时 scope 为空，页脚照样显示额度，但这份报告不写入角色额度缓存（按当前选择归属不做）。

出处：core/engine_reply_footer.go:305

- antigravity: 有
- acp, claudecode, codex, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## SessionTitleProvider

会话列表里，当会话摘要为空时向 CLI 要会话标题当显示名。

退路：断言失败就显示「无标题」（MsgUntitled）。

出处：core/engine_cards.go:387

- opencode: 有
- acp, antigravity, claudecode, codex, copilot, cursor, devin, dsh, gemini, iflow, kimi, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## SkillProvider

告诉引擎该 CLI 的技能目录（每个含 SKILL.md 的子目录注册成一个斜杠技能）。

退路：断言失败就不设技能目录，该 CLI 没有桥注册的技能命令。

出处：core/engine.go:868

- antigravity, claudecode, codex, cursor, gemini, kimi, pi, qoder: 有
- acp, copilot, devin, dsh, iflow, opencode, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## StartupWarner

会话启动后给 IM 用户发一条一次性警告（例如权限模式被降级）。

退路：断言失败就不发警告，用户看不到降级之类的提示。

出处：core/engine_turn.go:1083

- claudecode, qoder: 有
- acp, antigravity, codex, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## StrictResumeAgent

严格恢复：只能恢复指定的旧会话，不许悄悄开新会话；本机输入接口（语音设备等）靠它，并用来判断关会话是否不丢上下文。

退路：本机输入接口直接拒绝（422「backend does not support strict local input」）；启动阶段报「strict resume unsupported」；agentSessionResumable 返回 false，即不当作可无损关闭。

出处：core/input.go:134；core/engine_turn.go:978；core/engine_agent_session.go:110

- acp, claudecode, codex, devin, dsh: 有
- antigravity, copilot, cursor, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## StrictResumeSession

严格恢复的会话端：发送前后校验会话绑定没变，防止回复串到别的会话。

退路：断言失败就结束该输入请求并报「strict resume unsupported」，或把启动结果当失败（startErr）；普通消息发送不受影响。

出处：core/engine_turn.go:314, 789, 1072

- acp, claudecode, codex, devin, dsh: 有
- antigravity, copilot, cursor, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## SubTaskBackgrounder

用户在前台子 agent 还在跑时又发消息，把该子 agent 切到后台，让主回合马上读到新消息。

退路：断言失败就当作「backend cannot move a sub-agent to the background」，记警告日志，并给用户发一条说明回合在等什么的提示，消息排在前台子 agent 后面。（提示文案的具体内容我只读到发送入口，没细读。）

出处：core/gate.go:1021

- claudecode: 有
- acp, antigravity, codex, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## SubTaskReporter

让 CLI 会话报告子 agent 的进度表，引擎把它发成单独一条消息并持续编辑；同时用来判断后台是否还有活在跑。

退路：断言失败就没有子 agent 表、频道任务板不列子任务，唤醒文案里也不描述后台工作；gate 的释放前台子任务逻辑直接 return。

出处：core/engine_turn_loop.go:171；core/engine_agent_session.go:182；core/channel_board.go:776；core/gate.go:1012

- claudecode: 有
- acp, antigravity, codex, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## SubTaskResultsNeedWake

Codex 的子任务做完后，结果只写进父会话线程、不会自己开新一轮；实现这个接口的会话告诉桥「子任务结果需要有人叫醒我去读」。

退路：断言失败（或返回 false）就直接 return，不武装唤醒，桥不会在子任务结束后补发「去读结果」的那一轮；注释写明 Claude Code 自己会开那一轮，所以不需要。

出处：core/subtask_wake.go:12、core/subtask_wake.go:29

备注：codex: 完成的子任务结果以 <subagent_notification> 消息写进父线程，不启动任何一轮（agent/codex/subtasks.go:18-19；只有 app_server 会话实现）

- codex: 有
- acp, antigravity, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）
- claudecode: 没有：Claude Code 的子任务结果到了自己会开新一轮，不需要桥叫醒

## SystemPromptSupporter

标记「这个 CLI 能原生注入桥的系统提示（如 --append-system-prompt）」。

退路：断言失败时，桥把提示块 bridgeInstructionsBlock 拼进每个上下文的规则里发给它（core/team_mode.go:173）；/bind 成功回复里多一句提示去配置记忆文件（有 MemoryFileProvider 才提示，core/engine_bind.go:110）；setupMemoryFile 把指令追加写进该 CLI 的项目记忆文件，没有记忆文件接口则返回 setupNoMemory、什么也不写（core/engine_bind.go:147-158）。

出处：core/interfaces.go:228-234、core/team_mode.go:173、core/engine_bind.go:110、core/engine_bind.go:147

- claudecode: 有
- acp, antigravity, codex, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## ToolAuthorizer

让用户在聊天里用 /allow 查看和追加该 CLI 的「已放行工具」名单。

退路：/allow（不带参数）或 /allow 工具名 断言失败时只回复固定一句「此代理不支持工具授权」，什么都不改。

出处：core/engine_cmd_provider.go:18-39、core/interfaces.go:563、提示文案 core/i18n.go:1559 MsgToolAuthNotSupported

- claudecode: 有
- acp, antigravity, codex, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## TurnPreambleAgent

给「没有原生系统提示」的 CLI 补一段常驻指令（acp：模型切换说明；antigravity：模型切换加任务生命周期说明），由桥每个 agent 上下文发一次。

退路：断言失败，agentPreamble 返回空串，桥不发 agent_preamble 这一块（injectBlock 收到空文本），该 CLI 的提示里就没有这段指令。

出处：core/inject.go:102-114、调用处 core/agent_identity.go:52

备注：acp: CLI 不带原生系统提示，模型控制说明靠 preamble 给（core/inject.go:102-104 注释；agent/acp/models.go:387）；antigravity: 同上，另加任务生命周期说明；若 cmd 已固定 --model 则不带模型说明（core/inject.go:102-105；agent/antigravity/antigravity.go:596-598）

- acp, antigravity, devin, dsh: 有
- claudecode, codex, copilot, cursor, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## UsageCapability

让通用适配器声明「我这种连接方式拿不到额度」，主动退出额度查询（实现者对不同登录方式可返回 false）。

退路：断言失败（没实现）就当作支持，只看有没有 UsageReporter；实现了并返回 false 时：回复页脚显示「额度不支持」文案（core/engine_reply_footer.go:289-290）、/usage 回复「当前 Agent 不支持 /usage」（core/engine_cmd_info.go:291-293）；配额状态上，不探测，直接当作 available，免得永远 unknown 导致 lead 不给它派活（core/quota_scope.go:526-530）。

出处：core/interfaces.go:654-657、core/engine_reply_footer.go:289、core/engine_reply_footer.go:450-460、core/quota_scope.go:528、core/engine_cmd_info.go:291

备注：acp: 通用 ACP 协议没有额度 RPC，只有 authMethod 为 cursor_login 时才返回 true（agent/acp/usage.go:11-16）；codex: 只有 CODEX_HOME 里是 ChatGPT 登录才有额度；中转或 API key 的 home 没有（agent/codex/usage.go:71-75、agent/codex/usage.go:221-225）；devin: 实现并返回 true，额度走原生客户端接口；ACP usage_update 和 CLI /usage 说的是会话消耗，不是剩余额度（agent/devin/usage.go:56-58）

- acp, codex, devin, dsh: 有
- antigravity, claudecode, copilot, cursor, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## UsageFileReader

用量导入时，给「日志不是逐行追加的文本」的来源（devin 是 sqlite 库）自己读出新增记录。注意它是实现在用量来源（UsageLogSource）上，不是 agent 适配器本体。

退路：来源没实现就走 readUsageLines，按偏移量逐行读文件、用来源的 ParseLine 解析（core/usage_import.go:166-170；turn_spend_cap.go:141-145 同样处理）。

出处：core/usage_import.go:37-42、core/usage_import.go:166、core/turn_spend_cap.go:141

备注：devin: 会话存储是 sqlite 数据库，不是行日志，ParseLine 空实现，导入器改调 ReadUsage（agent/devin/usage_log.go:101-105）

- devin: 有
- acp, antigravity, claudecode, codex, copilot, cursor, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## UsageReporter

让桥向该 CLI 的账号查额度/用量（/usage 命令、回复页脚、额度冷却判断都用它）。

退路：断言失败时：/usage 回复「当前 Agent 不支持 /usage」（core/engine_cmd_info.go:290-295）；回复页脚显示「额度不支持」文案（core/engine_reply_footer.go:289-290）；额度失败时不去反查失败会话的额度（core/quota_cooling.go:160）；配额状态走 quota_scope.go 的无探测分支。

出处：core/interfaces.go:643-646、core/engine_cmd_info.go:290、core/engine_reply_footer.go:331、core/quota_cooling.go:160

备注：antigravity: agy 没有 usage 子命令，stream-json 输出也不带额度，所以适配器直接调 Cloud Code 后端的 retrieveUserQuotaSummary（agent/antigravity/usage_cloud.go:28-31）；devin: ACP usage_update 和 CLI /usage 只是会话消耗，不是剩余额度，所以走原生客户端接口（agent/devin/usage.go:56-58）

- acp, antigravity, claudecode, codex, cursor, devin, dsh: 有
- copilot, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## UsageSessionFileLocator

用量导入和单轮花费计量按会话 ID 定位日志。这里按适配器目录登记；Claude Code、Codex 和 DSH 的日志源由 core 实现，同样支持定向查找。

退路：日志源未实现 FilesForSessions 时，调用 Files 列出候选文件，再按会话 ID 过滤。

出处：core/usage_import.go、core/turn_spend_cap.go、core/usage_import_sources.go、core/usage_import_dsh.go

- antigravity, devin: 有
- claudecode, codex, dsh: 没有：方法在 core 的日志源上，适配器不重复实现
- acp, copilot, cursor, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器未提供按会话定位的日志源

## UserInstructionsLoader

告诉桥「这个 CLI 自己会加载一个用户级指令文件（Claude Code 的 CLAUDE.md）」，桥据此不再重复发同样的规则行。

退路：断言失败或路径为空，dropLinesAgentLoads 原样返回整份 house 规则，一行都不删（该 CLI 每次新上下文拿到完整规则）。

出处：core/user_instructions.go:16-19、core/user_instructions.go:30-37、调用处 core/team_mode.go:166

- claudecode: 有
- acp, antigravity, codex, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## WorkDirSwitcher

运行中切换 CLI 的工作目录（/dir 命令、管理页改 work_dir、目录卡片），下次开会话生效。

出处：core/interfaces.go:844-849、core/engine_cmd_shell.go:442、core/engine_cmd_shell.go:563、core/engine_cards.go:288、core/management.go:1211

- acp, antigravity, claudecode, codex, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 有

## WorkspaceAgentOptionSnapshotter

多工作区模式下，给新工作区克隆一个等价 agent 时，让原 agent 导出自己的构造选项（如 tmux 的 session 名）。

退路：断言失败就不带这些选项，新工作区 agent 只用桥标准选项（work_dir、provider、run_as 等）创建，该 CLI 特有的构造选项丢失，取默认。

出处：core/interfaces.go:870-877、core/engine_turn.go:564-569

- acp, claudecode, codex, copilot, devin, dsh, pi, tmux: 有
- antigravity, cursor, gemini, iflow, kimi, opencode, qoder, reasonix: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## anon:ForkedFrom

写入冲突后，标记当前 app-server 会话是否由原线程分支而来，桥据此保留历史并清除旧授权。

退路：没有这项时桥把会话 ID 变化当作普通新会话，不复制授权状态；恢复失败仍走完整提示的普通新会话退路。

出处：core/engine_turn.go:1249-1259、agent/codex/appserver_session.go:441

- codex: 有
- acp, antigravity, claudecode, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## anon:DefaultModel

管理页角色状态里，没有会话模型时，问 agent 的「角色默认模型」来显示（方法签名带 ctx：DefaultModel(context.Context) string）。

退路：断言失败，model 保持空串，管理页该角色的模型栏为空。

出处：core/management_roles_devices.go:174-179

- codex: 有
- acp, antigravity, claudecode, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## anon:GetRunAsEnv

多工作区克隆 agent 时，把项目配置的 run_as 环境变量（以另一个系统用户跑 CLI 时用）带给新工作区 agent。

退路：断言失败就不设 opts["run_as_env"]，新工作区 agent 不带这组环境变量。

出处：core/engine_turn.go:619-626

- claudecode, codex: 有
- acp, antigravity, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## anon:GetRunAsUser

问 agent 是否开了 run_as_user 隔离（以另一个系统用户跑 CLI）。

退路：断言失败，runAsUser() 返回 ""，等于「没有隔离」：新工作区不带 run_as_user；工作区目录照常用 os.Stat 校验、不存在会解绑（core/engine_bind.go:650 跳过的是隔离时的检查）；/member 个人目录文案按未隔离写；member.sock 只认桥账号。

出处：core/engine_bind.go:678-683，使用处 core/engine_turn.go:616、core/engine_bind.go:650、core/member_workspace.go:419、core/member_socket.go:95

- claudecode, codex: 有
- acp, antigravity, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## anon:StandsInFor

标记「这个 ACP agent 是某个 App 用自己的 ACP 通道顶替某个 CLI 在跑」，返回被顶替的 CLI 类型（环境变量 BOTHOUSE_STANDS_IN_FOR）。

退路：断言失败，standsInFor 返回 ""，等于不是顶替：进度卡片用 a.Name() 当名字（core/progress_compact.go:357-364）；团队看板对非团队聊天返回 teamBoardNone，不挂看板（core/team_board.go:495-499）。

出处：core/progress_compact.go:367-372、core/progress_compact.go:358、core/team_board.go:495

- acp, devin, dsh: 有
- antigravity, claudecode, codex, copilot, cursor, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## anon:SupportsMidTurnInput

问「这条消息在 CLI 正跑一轮时，能不能直接并进这一轮」（codex app-server 走 turn/steer、ACP 走 steer 扩展、agy 走 inbox hook）。

退路：断言失败时 injectDyn 为空；除非 agent 名是 claudecode（硬编码允许，core/gate.go:328），就不允许并入。忙时来的消息当作排队的下一轮，不插进当前轮（gate 的 NoInsert、canInject 为 false，core/gate.go:618、677、711；定时任务 InjectIfBusy 也退回排队，core/engine_sched.go:725-729）。

出处：core/gate.go:326-332、core/gate.go:1046-1058

备注：codex: 只有 app_server 后端能 turn/steer；codex exec 会另起第二个进程，所以不支持（agent/codex/codex.go:1028-1029；core/gate.go:324-325 注释）；acp: 要对端握手时声明支持 steer 扩展才为 true（agent/acp/agent.go:454-456）；antigravity: 靠 inbox hook；inbox 没建成的会话拒绝，消息回到队列（agent/antigravity/midturn.go:23-25）

- acp, antigravity, codex, devin, dsh: 有
- claudecode, copilot, cursor, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## ModelProber

/model 和 `model set` 收到「不是别名、也不在清单里」的名字时，让适配器用这个名字向上游发一个极小请求；上游答模型不存在（model_not_found 等）就当场拒绝、不切换。清单里的名字和别名不探测。

退路：没实现时不探测，名字原样切过去；上游没有这个模型时，那一轮报「上游没有模型」且不重试（core/capacity_retry.go 的 isModelNotFoundError）。

出处：core/model_alias.go upstreamLacksModel，agent/codex/model_probe.go

- codex: 有
- acp, antigravity, claudecode, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## anon:CloseIdle

空闲回收时，Codex 的 app-server 会话先关闭输入、等进程退出，再收尾事件流。见 core/engine_agent_session.go 和 agent/codex/appserver_session.go。

退路：其余会话走普通关闭流程，桥等关闭完成后再处理排队消息。

- codex: 有
- acp, antigravity, claudecode, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器使用通用关闭流程，没有单独的空闲关闭入口

## UpstreamPinger

中转站以余额/额度拒绝时（预扣费不足、用户剩余额度），让适配器向上游单独发一个极小请求探活；答了就提前结束等待、重发被扣下的消息，连续失败超过 30 分钟在聊天频道报一次。

退路：没实现时不做主动探活，按普通冷却时间等（capacityWait），冷却结束后再重发；期间新消息排队。

出处：core/relay_low.go:29-36、core/relay_low.go:124-126、core/capacity_retry.go:487-493、agent/codex/model_probe.go:44

- codex: 有
- acp, antigravity, claudecode, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：适配器没接这项（这个 CLI 自己能不能做没核）

## nextWorkers

Next 在原角色已有写权限且本人确认后，为开发和独立复核分配新会话。

- claudecode, codex: 有
- acp, antigravity, copilot, cursor, devin, dsh, gemini, iflow, kimi, opencode, pi, qoder, reasonix, tmux: 没有：尚未接入独立目录和复核工具回执。

退路：继续原聊天和已有的显式命令，不替换用户指定的执行器。
