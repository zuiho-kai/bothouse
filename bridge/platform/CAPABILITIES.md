# 平台能力表

我们支持的平台只有四个：DSH、Discord、飞书、自建网页（cloud-web）。本表只写这四个。

DSH 没有自己的平台目录：DSH 的房间经它的 collab 网关（dsh/collab/cloudweb.mjs）接到 cloud-web 平台，所以 DSH 的能力和 cloud-web 一样。

检查：bridge/platform_parity_test.go（在 bridge/ 下跑 `go test -tags no_web -run TestPlatformCapabilityParity .`）。
能力 = core 用类型断言检查、四个平台里至少一个实现了的接口（内联匿名接口记作 `anon:<方法名>`），外加 Message.Reference。
每一节「## <能力>」下写「- <平台>: 已接」或「- <平台>: 不支持：<原因>」。
本表没写的缺口要在 platform/capability_baseline.txt 里（旧账，只许删行）；SentMessageRecorder 和 Message.Reference 不许进基线，四个平台都要在这里表态。

## Message.Reference

入站「这条消息回复的是哪一条」：平台把被回复消息的 id（有的还带作者、原文）填进 core.Message.Reference，core 据此找到那条消息属于哪件活（core/reply_task.go）。

- discord: 已接
- feishu: 已接
- cloud-web: 已接
- dsh: 已接

## SentMessageRecorder

出站登记：平台把每条发出消息的 id 交给 core，以后用户回复这条时 core 认得它属于哪件活。

- discord: 已接
- feishu: 已接
- cloud-web: 已接
- dsh: 已接

## DetailThreadSender

工作区交回时，正文发到聊天频道、细节放进正文下的子话题（core/team_exit.go postWorkspaceExit）。10-30 起细节不再发给用户（postReportDetail=false），这条路目前不走；没接的平台退回到「正文后再发一条细节」。

- discord: 已接
- feishu: 不支持：细节已停发，飞书的话题回复要先拿到第一条消息的 id 再 reply_in_thread，没有真实飞书环境验证前不接；细节恢复时再接
- cloud-web: 不支持：Channels 没有子话题，只能顺着发第二条，就是 core 的默认退路
- dsh: 不支持：同 cloud-web

## TaskThreadTarget

工作区每一步的进度卡复制进任务卡的子话题（core/task_thread_progress.go）。core 按 Task.ThreadID 找子话题。

- discord: 已接
- feishu: 不支持：飞书任务卡的事件是对卡片消息的话题回复，不填 Task.ThreadID，进度卡也不能在话题里原地编辑；要接得先给飞书任务卡填话题 id 并在真实飞书上验证
- cloud-web: 不支持：Channels 没有任务子话题（PublishTaskFact 也是空实现），进度只在卡片本身
- dsh: 不支持：同 cloud-web

## DetailedCardStarter

工作区的进度卡默认展开细节，从第一步起都看得到；用户在该频道自己选过视图的照用户选的（core/workspace_display.go，用户 11-30）。

- discord: 已接
- feishu: 已接
- cloud-web: 不支持：桥只发卡片内容，简略还是细节由 DSH 的 collab 网关和 Channels 前端决定，桥这边没有按频道指定视图的入口
- dsh: 不支持：同 cloud-web

## QueueReporter

把会话里排在当前这一轮后面的用户消息报给平台，页面显示「排队 N 条」并可撤回（core/queue_report.go，#1020）。cloud-web 只在 gateway 列出 queue 能力时发 queue 帧。

- cloud-web: 已接
- dsh: 已接
- discord: 不支持：Discord 没有给机器人在输入框或消息上挂「排队中」标记的地方，只能另发消息，会刷屏；排队消息照旧可删原消息撤回
- feishu: 不支持：同 discord，飞书也没有输入状态旁的提示位，只能另发消息

## ChannelReplyGuidanceProvider

Supplies model formatting guidance once per agent context. The Cloud Web adapter currently returns guidance for DSH Channels connections. Other gateways receive their existing prompts.

- cloud-web: 已接
- dsh: 已接
- discord: 不支持：The DSH currency and math guidance is specific to the Channels renderer.
- feishu: 不支持：The DSH currency and math guidance is specific to the Channels renderer.

## LocalDSHRoomResolver

Maps a bridge session to its native DSH room so the management Activity page can group bridge rows with DSH rooms. Only the local DSH connection shares DSH room IDs.

- cloud-web: 已接
- dsh: 已接
- discord: 不支持：Discord channels are not DSH rooms.
- feishu: 不支持：Feishu chats are not DSH rooms.

## PlatformNoticer

平台有要用户去修的事时，面板角色页在该平台下显示一行提醒（core/member_events.go，#1058）；Discord 用它提醒没开 Server Members Intent。平台事件（进群、表情回应、频道、语音、置顶）的平台支持见 docs/usage.zh-CN.md「平台事件触发器」。

- discord: 已接
- feishu: 不支持：飞书没有成员进群事件这条线，暂无要提醒的平台权限；成员事件按交接「飞书暂不做」
- cloud-web: 不支持：本机网页频道没有平台侧权限开关，没有要提醒的事
- dsh: 不支持：同 cloud-web

## PlatformEventSource

平台把服务器上发生的事（进出群、表情回应、频道建删、子区、语音进出、置顶）交给 core 发成事件：写 events.jsonl，触发同名 [[hooks]]，可按服务器/频道/用户过滤（core/member_events.go，#1061）。事件表见 docs/usage.zh-CN.md「平台事件触发器」。

- discord: 已接
- feishu: 已接
- cloud-web: 不支持：本机网页频道没有成员、表情、语音这些平台侧事件可上报
- dsh: 不支持：同 cloud-web，DSH 房间经 collab 网关只转消息

## TeamChannelCreator

`bothouse channel create <名字>`：在聊天频道同一分类里建用户要的新频道，并排到该分类的「工作区n」上面（core/team_channel.go，用户 11-09「用户要求创建的新频道统一放到工作区上面」）。

- discord: 已接
- feishu: 不支持：飞书没有服务器分类和频道排序，新建的是群聊，工作区也不是飞书频道
- cloud-web: 不支持：本机网页频道的房间由 collab 网关管，没有给角色建房间和排序的接口
- dsh: 不支持：同 cloud-web

## GuildChannelLister

`bothouse send --channel <名字>`：按名字找频道再发，找不到或重名就报错并列候选、不发（core/send_channel.go，用户 11-11「我说转给jiuwen，怎么转到这来了」）。查找范围：Discord 是当前对话所在的服务器；飞书没有服务器，是 bot 所在的全部群（[获取用户或机器人所在的群列表](https://open.feishu.cn/document/server-docs/group/chat/list)）。

- discord: 已接
- feishu: 已接
- cloud-web: 不支持：本机网页频道的房间由 collab 网关管，没有给角色列房间的接口
- dsh: 不支持：同 cloud-web

## TeamWorkspaceShelver

工作区平台可选实现它：把所有工作区放进平台自己的一个分类，空着的、在用的都放这里，不再按空闲/在用搬来搬去（docs/ARCHITECTURE.md:75）。Discord 新建工作区直接建在「工作区」分类里（没有就建），还在聊天频道旁边的老工作区由 core 在列池子、认领时挪进去，旧版「空闲工作区」分类里的在首次列频道时挪过去、空了就删；TeamChannel.Shelved 保留共享池的复用与编号语义；搬动失败只记日志，其他平台沿用原流程。

- discord: 已接
- feishu: 不支持：飞书的群组接口没有分类这个概念（platform/feishu/workspaces.go:76「Feishu has no categories: ParentID is empty」），工作区本身就是一个群，没有可挪的频道容器
- cloud-web: 不支持：网页频道的工作区是 gateway 的房间，整个共享池只有一个平铺的「分类」（platform/cloud-web/workspaces.go:98-99，ParentID 为空），没有可挪的频道容器

## TeamWorkspaceDeleter

删除空闲工作区：只删除平台上的频道，不删除桥的工作区记录；支持的平台由 `core/team_workspace_delete.go` 调用。

- cloud-web: 已接
- discord: 已接
- feishu: 不支持：按 #1904 的设计，在飞书上删除频道；桥不提供删除实现
- dsh: 不支持：DSH 工作区由 cloud-web 提供，此能力目前未接

## TeamChannelArchiver

删除空闲工作区前，先把工作区频道整段消息读出来，和桥的记录、会话、交接文件一起写进一个压缩归档（core/team_workspace_cleanup.go archiveTeamWorkspace，#1788）。没接的平台也能删工作区，只是归档里没有频道消息这一段。

- discord: 已接
- feishu: 不支持：飞书的工作区是一个群，读整段群消息要先开通读群消息的权限，再按时间段翻页拉全量；桥现在只按消息 id 取单条，本机没有真实飞书环境验证，这次不发
- cloud-web: 已接
- dsh: 已接

## TeamChannelGoneChecker

任务板收起「所在频道已删」的条目时用（core/team_task_board.go dropGoneTeamTaskBoard）：列频道只拿得到服务器的文字频道，子区、论坛帖、私聊当聊天频道派的活不在列表里；实现了它的平台，core 对不在列表里的频道单独问一次，确认删了才收起，拿不准就保留。没实现的平台沿用原规则（不在列表里就收起）。

- discord: 已接
- feishu: 不支持：飞书的列表就是 bot 所在的全部群（platform/feishu/workspaces.go:75-76），私聊、话题群本来就不能派工作区，列表里没有的群就是 bot 已不在，沿用原规则
- cloud-web: 不支持：列表是 gateway 的全部房间和工作区（platform/cloud-web/workspaces.go:97-99），房间不在列表里就是已删，沿用原规则

## DMMemberChecker

`bothouse send --dm --to <id>` 用它核对收件人在不在当前对话所在的服务器（#1352），核不了的平台 --to 只能写主人。Discord 用 GuildMember 逐个查；飞书列当前群的成员（platform/feishu/dm.go IsDMMember），当前对话不是飞书会话就报错。

- discord: 已接
- feishu: 已接
- cloud-web: 不支持：网页聊天没有私聊（同样没接 DirectMessageOpener），--dm 在这里直接报错

## DMRefusalDetector

`send --dm` 被平台拒收（对方不接收服务器成员私信）时，用它认出这种错误，改走私密子区（#1352）。Discord 认 50007；飞书认 230013（对方不在应用可用范围）和 230053（对方不让机器人发消息）。

- discord: 已接
- feishu: 已接
- cloud-web: 不支持：网页聊天没有私聊，--dm 直接报错

## PrivateThreadOpener

私信被拒收时的兜底：在当前频道开一个只有本人（和管理员）能看的私密子区发过去（#1352）。

- discord: 已接
- feishu: 不支持：飞书群没有只有一个人能看的私密话题
- cloud-web: 不支持：网页聊天没有私聊，用不到这个兜底

## TaskForumPoster

任务帖子区（#768、#796）：每个现有 Discord 类别一个论坛频道「任务」，任务板每条活一个帖子，首楼现状卡原地编辑、状态标签跟任务板变、关键节点发帖、完成归档（core/team_task_forum.go）。来源类别决定新帖位置，旧帖按真实父论坛恢复；没实现的平台不开帖，其余流程照旧。

- discord: 已接
- feishu: 不支持：飞书群没有论坛频道和帖子标签，任务进度已由飞书任务卡展示；第一批只做 Discord（交接 #768「先只做 Discord」）
- cloud-web: 不支持：网页频道没有论坛频道和帖子标签；第一批只做 Discord（交接 #768「先只做 Discord」）

## TaskForumUserNotifier

任务进入「等你拍板」时，在原帖子单次提醒任务板中已核为真人的派活人（core/team_task_forum.go）。

- discord: 已接
- feishu: 不支持：本批 #783 只做 Discord 任务论坛提醒，飞书没有该任务论坛入口
- cloud-web: 不支持：本批 #783 只做 Discord 任务论坛提醒，网页频道没有该任务论坛入口

## ProactiveSessionKeyProvider

定时任务可在首次对话前选择已配置的投递目标。cloud-web 仅在本地 DSH 网关声明能恢复回复上下文时列出配置的房间。

- cloud-web: 已接
- dsh: 已接
- discord: 不支持：没有预设投递频道，需从已有会话确定频道或话题
- feishu: 不支持：没有预设投递会话，需从已有会话确定聊天目标

## ChannelSessionKeyer

任务帖回复回到来源聊天频道时，沿用平台已有的共享/按用户隔离会话策略（core/team_task_forum_inbound.go）。

- discord: 已接
- feishu: 不支持：本批交接 #779 只做 Discord 论坛入站，飞书没有任务论坛帖，消息仍走原入口
- cloud-web: 不支持：本批交接 #779 只做 Discord 论坛入站，网页频道没有任务论坛帖，消息仍走原入口
- dsh: 不支持：同 cloud-web

## PermissionTextAnswerNotifier

主人用文字（「允许」「拒绝」）回了权限请求后，告诉平台关掉它自己画的权限卡（#1662，core/engine.go handlePendingPermission）。只有自己画卡的宿主需要。

- cloud-web: 已接
- discord: 不支持：权限请求是桥发的按钮消息，文字回复后桥照常回一句结果，没有宿主侧的卡要关
- feishu: 不支持：权限请求是桥发的卡片消息，文字回复后桥照常回一句结果，没有宿主侧的卡要关

## TurnReactor

收到消息先在这条消息上贴「已收到」反应，这一轮结束换成完成或出错（11-16 用户「第二个做成可选」，core/turn_reaction.go）。平台自己决定开没开，关着就什么都不做。

- discord: 已接
- feishu: 不支持：飞书已有 reaction_emoji（收到时贴、结束撤）和 done_emoji，再接一套会重复
- cloud-web: 不支持：网页聊天没有消息反应
- dsh: 不支持：同 cloud-web

## ConfiguredTeamLead

配了 `team_lead_bot`（这个角色属于一个队）：没配 gate 时，群里没点名的消息 sub 不接（core/addressee.go teamRole）。

- discord: 已接
- feishu: 已接
- cloud-web: 已接
- dsh: 已接

## ConfiguredTeamLeadSelf

`team_lead_bot` 写的就是自己：没有 gate、没有队伍状态板时，core 靠它分出主和 sub（core/addressee.go teamRole）。cloud-web 的缺口还在 platform/capability_baseline.txt 里。

- discord: 已接
- feishu: 已接

## FinalReplyMarker

一轮的最终答复和中途发的消息分开标：主派的活，sub 的最终答复开头自动 @ 主（core/backfill.go markFinalReply）。

- discord: 已接
- feishu: 已接
- cloud-web: 已接
- dsh: 已接

## InjectedReplyMerger

主的 @ 插进正在跑的一轮时，这一轮记成「主派的活」，最终答复照样交回主（core/backfill.go mergeInjectedReplies）。

- discord: 已接
- feishu: 已接
- cloud-web: 已接
- dsh: 已接

## MessageOrderer

回看频道历史时由平台判断两条消息的先后（core/backfill.go messageAfter）。飞书消息 id 是散列形式，不保证按时间排，按 create_time 比。

- feishu: 已接
- discord: 不支持：不需要，消息 id 是雪花数，按数值比就是按时间比（core 默认比法）
- cloud-web: 不支持：不需要，hub 的 id 是递增整数，core 默认比法就对
- dsh: 不支持：不需要，走 cloud-web 帧，id 递增，core 默认比法就对

## MissedMessageReader

桥停机时发来的消息，重启后读频道历史补回一轮（core/missed_catchup.go，#1856）。

- discord: 已接
- feishu: 不支持：这次只做 Discord；飞书有历史接口（history.go ChannelHistory），但进站走 dispatchMessage 另一套过滤，补拉要单独接，下一件再做
- cloud-web: 不支持：这次只做 Discord；cloud-web 有历史接口（history.go ChannelHistory），补拉要单独接，下一件再做
- dsh: 不支持：走 cloud-web 帧，同 cloud-web

## PlatformOwner

任务由机器人或定时任务布置时，交回结果和拍板提问开头 @ 这台机器的主人：admin_from 第一个，没有就取平台 allow_from 第一个用户 ID（core/team_task_assigner.go，#988）。整条 @ 布置人的链路由主角色项目的 `mention_assigner` 开关控制，默认关（#2089）。

- discord: 已接
- feishu: 已接
- cloud-web: 不支持：网页频道的 @ 按成员名字认，allow_from 里是 hub 用户 id，写成 @id 不会提醒到人；DSH 房间里布置人多是真人，直接 @ 布置人
- dsh: 不支持：同 cloud-web

## HumanMentionGateAware

项目级开关 `mention_human_gate` 控制「收口真 @ 真人」（默认关，支持热加载；团队里主角色打开后全队生效，core/mention_gate.go，#2091）。开关关着时桥不拦，正文里的 `<@真人>` 按角色规矩照常提醒；开关开着时普通回复里的 `<@真人>` 只留文字不响提醒（保留队友机器人互 @），只在「放行交回」（`th ok` / 超时交回，由 `mention_assigner` 控制是否带 @ 布置人）和「要拍板」（`th ask` / `bothouse send --ask-user`）两个出口响铃并做短窗去重。注意：`mention_human_gate` 开着时，角色规矩里写的 `@` 也只在这两个出口响，与 `mention_assigner` 各自独立、不冲突。

- discord: 已接
- feishu: 不支持：飞书没有类似 Discord `allowed_mentions` 的「正文留 `<@id>` 但不响提醒」发送字段，这次只接 Discord（#2091）
- cloud-web: 不支持：网页频道没有类似 Discord `allowed_mentions` 的静音 @ 发送字段，这次只接 Discord（#2091）
- dsh: 不支持：走 cloud-web 帧，同 cloud-web

## ChatNotePoster

聊天频道里的任务状态消息（①等你定一条原地更新、②停了，core/team_chat_state.go）：发一条不置顶、不 @ 人的普通消息，之后原地改或删了挪到最底下。

- discord: 已接
- feishu: 不支持：用户 11-24 定这次只做 Discord（「我现在说的只限于discord」）
- cloud-web: 不支持：同上，只做 Discord
- dsh: 不支持：经 cloud-web 接入，同上

## RichCardContinuationTarget

任务中途插入消息时，当前 rich 卡片结束流式更新，后续输出在新卡片里引用这条补充消息（core/interactive_turn.go）。

- feishu: 已接
- discord: 不支持：进度使用 Discord embed 或普通消息，走各自的分段更新流程
- cloud-web: 不支持：预览通过网关消息更新或原地结束，使用 `ReplyInPlace` 协议
- dsh: 不支持：通过 cloud-web 网关更新预览

## TeamLeadFollower

换主角色后，队友答完 @ 回 lead.json 指的现任主角色（core/current_lead.go）。没接的平台沿用配置里的 team_lead_bot。

- cloud-web: 已接
- discord: 已接
- feishu: 不支持：open_id 每个应用看到的不同，换算不出别的机器人的 id

## ChannelURLResolver

全局任务页每一行跳回所属频道的网页链接（core/management_team_board.go teamBoardChatURL，#2739）。没接的平台链接为空，那一行只显示频道名。

- discord: 已接
- feishu: 不支持：飞书群没有网页链接，只有拉起客户端的 applink（国内版和 Lark 域名不同），没有真实飞书环境验证前不接
- cloud-web: 不支持：频道只在 DSH 窗口的 Channels 页里打开，桥不知道那个窗口的网址
- dsh: 不支持：同 cloud-web

## InlineButtonAvailability

带内联按钮的消息，按钮到了对方那里出不出得来（core/engine_outbound.go sendPermissionPrompt，#2822）：出得来，权限提示就不带「回复 允许 / 拒绝」那句；出不来就留着那句，用户照字回复。

- discord: 已接
- feishu: 不支持：飞书没接内联按钮（InlineButtonSender，旧账在 capability_baseline.txt），权限提示走卡片上的按钮（CardSender），不经过这条判断
- cloud-web: 已接
- dsh: 已接

## QuestionAnswerNotifier

用户答了结构化提问（AskUserQuestion）的某一题后，告诉平台把它自己画的那张问题卡标成已答（#3252，core/engine_permission.go）。只有自己画卡的宿主需要。

- cloud-web: 已接
- discord: 不支持：问题是桥发的按钮消息，答完桥照常发下一题或结果，没有宿主侧的卡要改
- feishu: 不支持：问题是桥发的卡片消息，答完桥照常发下一题或结果，没有宿主侧的卡要改

## anon:FileReceiptsAvailable

发送成品文件前检查当前网关是否协商了文件回执（core/team_report_documents.go）。

- cloud-web: 已接
- discord: 不支持：走平台文件发送接口，不经过网关回执协商
- feishu: 不支持：走飞书文件接口，不经过网关回执协商

## anon:TaskTextDeduplicated

整单总结重试时能否只凭固定投递键去重（core/team_whole_report.go）。

- cloud-web: 已接
- discord: 不支持：请求带 nonce，但未承诺跨重启长期去重；重试前须核对频道历史
- feishu: 不支持：发送时传 UUID，未声明长期去重；无法核实上次投递时不重发

## deployNotePoster

版本切换后，向原频道集中发送已上线任务的通知（core/team_deploy_notice.go）。

- discord: 已接
- cloud-web: 不支持：没有按原频道投递上线通知的 PostDeployNote 实现
- feishu: 不支持：未将上线通知接入飞书频道发送接口

## milestonePoster

更新目标进度卡并处理确认按钮（core/team_milestone_card.go）。

- discord: 已接
- cloud-web: 不支持：进度卡目前只绑定 Discord 频道和确认交互，不走网页网关
- feishu: 不支持：已有看板置顶，但未接目标卡更新和确认回调

## anon:RichCardsAvailable

发结构化提问前，按网关协商的能力决定发卡片还是发文字（#3252，core/engine_outbound.go）：自建网页的网关有的只报了按钮、不画卡片，要按连上时报的能力分开。

- cloud-web: 已接
- discord: 不支持：发不发卡片由平台是否实现 CardSender 固定决定，不随连接变化，不需要再问
- feishu: 不支持：同 discord，飞书固定走卡片

## anon:TaskPostLimit

任务论坛现状卡和带论坛链接的交回摘要按平台单条消息上限控制长度（core/team_task_forum.go、core/team_report_accept.go）。只有产生任务论坛帖的平台用得到它；未接 TaskForumPoster 的平台不会进入这条路径。

- discord: 已接
- feishu: 不支持：飞书未接任务论坛（TaskForumPoster），不会产生任务帖现状卡或带论坛链接的交回摘要
- cloud-web: 不支持：网页频道未接任务论坛（TaskForumPoster），不会产生任务帖现状卡或带论坛链接的交回摘要

## NextReplySource

Next 在接单和回信前核对同一条真人消息、角色、频道、会话和当前来源权限。Discord 群内可单独点名，也可直接回复本人收到的任务回执。自建网页要求回复地址与房间一致。Discord 设为公开接收时，只有通过应用资料核实的所有者可从私聊发起任务。

- discord: 已接
- feishu: 不支持：飞书尚未把原始消息的点名对象和发件人绑定到延迟回信地址，不能在任务结束时复核来源。
- cloud-web: 已接
- dsh: 已接

## anon:NextWorkOwner

核对本人私聊是否可以确认开发委托并在原处收取文件。

- discord: 已接
- feishu: 不支持：没有应用所有者与原私聊的绑定
- cloud-web: 不支持：尚无相同的应用所有者核验
- dsh: 不支持：沿用 cloud-web

## anon:NextFollowupSource

点回复时核对本实例确实送达的单项回执、频道和本人。只有本次新写的文字可以提出跟进，引用的原文和附件不参与授权。

- discord: 已接
- feishu: 不支持：尚无 NextReplySource 来源核验，无法把被引用消息与实际送达的任务版本相绑定。
- cloud-web: 不支持：网页回执尚未将可引用消息 ID 与本人、原会话及当前任务版本绑定。
- dsh: 不支持：沿用 cloud-web，暂时没有可核对的引用回执。

## anon:NextReceiptReply

将本人对已送达任务回执的直接回复单独处理，保留这条回复的来源和版本。进入队列前仍须核验原消息和当前权限。

- discord: 已接
- feishu: 不支持：飞书尚未将被回复消息与本人收到的任务版本绑定。
- cloud-web: 不支持：网页回复上下文没有可核验的任务回执标记。
- dsh: 不支持：沿用 cloud-web 的回复上下文，没有可核验的任务回执标记。
