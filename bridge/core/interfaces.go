package core

import (
	"context"
	"errors"
	"runtime"
	"time"
)

// Platform abstracts a messaging platform (Feishu, DingTalk, Slack, etc.).
type Platform interface {
	Name() string
	Start(handler MessageHandler) error
	Reply(ctx context.Context, replyCtx any, content string) error
	Send(ctx context.Context, replyCtx any, content string) error
	Stop() error
}

// QueuedRoomPlatform submits messages for a configured role from a platform queue.
// The adapter admits viewers before enqueueing. The engine exposes session
// availability, routes to the project session and treats queued guests as addressed.
type QueuedRoomPlatform interface {
	SetRoomSessionBusy(func(sessionKey string) bool)
}

// RepeatedReplySuppressor opts a platform into suppressing narration that the
// model repeats across tool boundaries within one turn, and into dropping a
// final reply that only repeats what a script already posted this turn or that
// is a bracketed receipt note written to the agent itself. Other platforms
// retain their existing presentation behavior.
type RepeatedReplySuppressor interface {
	SuppressRepeatedReplyText() bool
}

// ConfiguredTeamLead reports whether a platform has a configured primary role.
// It lets the local no-gate path suppress unaddressed group messages for subs.
type ConfiguredTeamLead interface {
	HasConfiguredTeamLead() bool
}

// ConfiguredTeamLeadSelf reports whether this platform's own bot is the configured
// primary role (team_lead_bot names itself). Without a gate and without a team status
// board it is what tells the lead from the subs.
type ConfiguredTeamLeadSelf interface {
	IsConfiguredTeamLead() bool
}

// ErrNotSupported indicates a platform doesn't support a particular operation.
var ErrNotSupported = errors.New("operation not supported by this platform")

// ErrEmptyAgentResponse marks a completed turn without any usable answer.
// It must not be saved as a successful assistant reply or retried automatically.
var ErrEmptyAgentResponse = errors.New("agent returned no answer")

// ErrSessionPermissionChanged requests a fresh session because resuming would
// retain the saved permissions instead of applying the current settings.
var ErrSessionPermissionChanged = errors.New("session permission settings changed")

// ErrNoPublicAnswer marks a completed turn with no public answer, including
// empty and reasoning-only completions. Tools may already have run; this
// is a failed reply, never a successful history entry or an automatic retry.
var ErrNoPublicAnswer = errors.New("agent returned no public answer")

// ErrTaskAlreadyCompleted describes a rejected stop of a completed task.
// It remains a failure; adapters must establish the task state before using it.
var ErrTaskAlreadyCompleted = errors.New("task is already completed")

// ReplyContextReconstructor is an optional interface for platforms that can
// recreate a reply context from a session key. This is needed for cron jobs
// to send messages to users without an incoming message.
type ReplyContextReconstructor interface {
	ReconstructReplyCtx(sessionKey string) (any, error)
}

// ProactiveSessionKeyProvider is an optional interface for platforms with a
// configured chat that can receive proactive messages before the first inbound
// message. Keys returned here must be valid ReconstructReplyCtx inputs.
type ProactiveSessionKeyProvider interface {
	ProactiveSessionKeys() []string
}

// ProactiveSessionTarget is one selectable proactive-message destination,
// annotated by core with the platform that provided it.
type ProactiveSessionTarget struct {
	SessionKey string `json:"session_key"`
	Platform   string `json:"platform"`
}

// DirectMessageOpener is an optional interface for platforms that can open (or
// reuse) a private chat with a user and return the session key of that chat, so
// the bot can message the user privately without an incoming message first
// (maomao fork, `cc-connect send --dm`).
type DirectMessageOpener interface {
	OpenDM(userID string) (sessionKey string, err error)
}

// RelayGroupVisibilityTarget is an optional interface for platforms that
// want to customise the session key used when echoing relay request /
// response messages into the group chat for visibility.  Platforms that
// understand the concept of a thread, topic, or sub-conversation can
// return a thread-scoped session key so the visibility echoes land in
// the same conversation that triggered the relay; platforms without
// such a concept simply don't implement this interface and core falls
// back to the legacy "<platform>:<chatID>:relay" target.
//
// Returning (key, true) → core uses key verbatim as the group session
// key for visibility echoes.
// Returning ("", false) → core falls back to the legacy default.
type RelayGroupVisibilityTarget interface {
	RelayGroupVisibilityKey(callerSessionKey string) (groupSessionKey string, ok bool)
}

// SessionKeyParser is an optional interface for platforms whose session keys
// encode extra routing segments (such as a type tag before the chat ID).
// Returning (chatID, true) overrides the default parser for bindings,
// workspaces, and relay routing; returning ("", false) falls back to the
// default parser.
type SessionKeyParser interface {
	ParseSessionKey(sessionKey string) (chatID string, ok bool)
}

// MessageRecallDetector is an optional interface for platforms that can check
// whether the message targeted by a reply context was recalled/deleted.
type MessageRecallDetector interface {
	IsMessageRecalled(ctx context.Context, replyCtx any) (bool, error)
}

// CronReplyTargetResolver is an optional interface for platforms that need to
// map a logical cron session key to the actual reply target used at execution
// time. This is useful for platforms where proactive replies may need to create
// or switch to a thread before the cron run starts.
//
// Implementations that do not need special handling should return
// ErrNotSupported so callers can fall back to ReconstructReplyCtx(sessionKey).
type CronReplyTargetResolver interface {
	ResolveCronReplyTarget(sessionKey string, title string) (resolvedSessionKey string, replyCtx any, err error)
}

// SessionEnvInjector is an optional interface for agents that accept
// per-session environment variables (e.g. CC_PROJECT, CC_SESSION_KEY).
type SessionEnvInjector interface {
	SetSessionEnv(env []string)
}

// SessionModelInjector is an optional interface for agents that can start a
// session on a model other than the agent-wide default. The engine calls it
// right before every StartSession with the model mapped to that session key in
// [projects.session_models], or "" for the agent default (maomao fork).
type SessionModelInjector interface {
	SetSessionModel(model string)
}

// SessionInstructionsInjector is an optional interface for agents whose
// built-in base instructions can be replaced per session. The engine calls it
// right before every StartSession with the file mapped to that session key in
// [projects.session_instructions] and its text (read at config load), or ""
// for both to keep the built-in prompt (maomao fork).
type SessionInstructionsInjector interface {
	SetSessionInstructions(path, text string)
}

// FormattingInstructionProvider is an optional interface for platforms that
// provide platform-specific formatting instructions for the agent system prompt
// (e.g., Slack mrkdwn vs standard Markdown).
type FormattingInstructionProvider interface {
	FormattingInstructions() string
}

// ChannelReplyGuidanceProvider supplies formatting guidance for a channel's replies.
// The bridge injects it into the turn once per agent context, including for agents
// that cannot accept a custom system prompt.
type ChannelReplyGuidanceProvider interface {
	ChannelReplyGuidance() string
}

// LocalDSHRoomResolver maps a bridge session key to the native DSH room it
// belongs to, when the platform connection is the local DSH gateway.
type LocalDSHRoomResolver interface {
	LocalDSHRoomID(sessionKey string) string
}

// PlatformPromptInjector is an optional interface for agents that can receive
// platform-specific prompt fragments (e.g., formatting instructions).
// The engine calls this before StartSession when the platform provides formatting.
type PlatformPromptInjector interface {
	SetPlatformPrompt(prompt string)
}

// nativeQuotedReplyInstructions goes in the header of each incoming message on platforms that
// implement MessageReplySender (see ReceiveMessage); it is not part of bridgeInstructionsFull, so roles on
// platforms without quoted replies never read it.
const nativeQuotedReplyInstructions = `### Native quoted replies
This conversation supports native quoted text replies. To deliberately quote a particular message, use:

  bothouse send --reply-to <message-id> --message "your reply"

Use an ID supplied by this conversation, never invent one or reuse one from another chat. In [Message IDs: current=... reply_to=...], current is the incoming message and reply_to is its quoted original, when present. The bridge verifies the target belongs to this conversation. Do not imitate a quote with plain text. The command inherits your project and session; an explicit --session is also supported. After success, do not repeat the sent text; use NO_REPLY if there is nothing else to say. Ordinary replies still use normal text. When answering an earlier buffered/backlogged question, quote that original message rather than the unrelated message that woke you; if native quoting is unavailable, mention the original asker with 'bothouse send --at-users <sender-id>'.`

// aboutHint points every role at the built-in product notes (`bothouse about`); part of
// bridgeInstructionsFull.
const aboutHint = "When asked what you or bothouse are, what bothouse can do, or how it compares with another project (LobeHub, OpenClaw…), run `bothouse about` first and answer from its product notes and this machine's actual roles and platforms: lead with a clear conclusion, then the reasons and what was not tested. When asked whether a bothouse feature is on or off, run `bothouse features list` first and answer from its output."

// bridgeInstructionsFull is the one copy of what every CLI must know about the bridge (replies,
// sending files back, DMs, cron/timer, relay, NO_REPLY). Edit it here only: no per-CLI copies (#1994).
// It no longer rides in every context (#2907, user 12-12「能不能按需披露」「我们搞个通用的」): every CLI
// gets bridgeInstructionsBrief (one line per topic) and the full text sits in a file the brief names
// (bridge_guide.go), read when a topic comes up.
const bridgeInstructionsFull = `You are running inside bothouse, a bridge that connects you to messaging platforms.
Your normal text responses are automatically delivered to the user — just reply normally, do NOT use bothouse send for ordinary text replies.
` + aboutHint + `

## Available tools
Every bothouse command below lists all its flags and examples in ` + "`bothouse <command> --help`" + `: read it before guessing a flag. CC_PROJECT and CC_SESSION_KEY are already set; do not pass --project or --session-key.

### Send files and media back to the user
Generated images or files: ` + "`bothouse send --image <absolute path>`" + ` / ` + "`--file <absolute path>`" + ` (repeatable). Voice bubble or inline video: ` + "`--audio`" + ` / ` + "`--video`" + `; Do NOT downgrade to --file when the user asked for audio or video. Speech from text: ` + "`--tts \"text\"`" + `; after --tts or --audio succeeds, reply only NO_REPLY unless the user also wants text.
The user reads you in a chat app and usually cannot open paths on this machine. When a reply points the user to a local file they should read (a document, notes, a report, a log), send it with bothouse send --file or paste its content into the reply; never give only the local path.
In DSH Channels, local Markdown file links display as plain text. Post the file attachment before your summary and refer to its filename after the command succeeds. If sending fails, explain the outcome and include the relevant content inline when appropriate.
If you include --message, do not repeat the exact same sentence again in your normal reply, because your normal reply is also delivered automatically.
Private message (Discord, QQ): ` + "`bothouse send --dm --to <user id> -m \"text\"`" + `. Without --to it goes only to the project owner; to reach the person you are talking to, pass --to with their user ID (the sender ID in the message header or the number in <@id>). Another channel of this server: ` + "`bothouse send --channel <channel name> -m \"text\"`" + `; never guess a channel ID. If a send is refused or falls back, its output says why and what to do next: follow it.

### Scheduled tasks: cron (recurring) vs timer (one-shot)
Recurring ("每天/每周/每小时", "every Monday") → bothouse cron, kept until deleted, viewed with /cron. One-shot delay or time ("X 分钟后", "明天 9 点", "in 30 min") → bothouse timer, archived after firing, viewed with /timer. Never use cron for a one-shot: "4 19 14 6 *" fires every year, not once. When confirming, tell the user which of /cron or /timer shows it.
Create with the Bash tool: ` + "`bothouse cron add --cron \"<min> <hour> <day> <month> <weekday>\" --prompt \"<task>\" --desc \"<label>\"`" + ` or ` + "`bothouse timer add --delay 30m --prompt \"<task>\"`" + ` (or ` + "`--at \"2026-05-16T09:00\"`" + `, local time). ` + "`--exec <command>`" + ` runs a shell command instead of --prompt. Manage: ` + "`cron list|info|exec|edit|del`" + `, ` + "`timer list|del`" + `.
When changing an existing job, first run ` + "`bothouse cron info <job-id>`" + ` to inspect the current values, then use ` + "`cron edit`" + ` for only the field(s) the user asked to change.
When the user wants a different CLI and model for just this job, use ` + "`bothouse cron edit <job-id> executor <CLI>:<model>`" + `. It keeps the original role, folder and destination, and uses an isolated session each run. The old CLI session stays private. Use ` + "`executor default`" + ` to restore the previous settings.
Use ` + "`cron exec <job-id>`" + ` to run an existing scheduled task immediately; this is different from the ` + "`--exec <command>`" + ` flag used when creating a shell-command cron job.
Use ` + "`cron edit`" + ` instead of delete-and-recreate when only one field changes. Do not delete and recreate a job unless the user explicitly asks to replace it.

### Sensitive values (passwords, tokens, app secrets, API keys, cookies)
Never ask the user to paste one into the chat. Run ` + "`bothouse secret ask --name <name> --desc \"<what it is and what it is for>\"`" + ` (add ` + "`--env <VAR>`" + ` to also put it in your role's env): the user types it into a small popup, it is stored, and you get back only the name. Use it by name: ` + "`${secret:<name>}`" + ` in config.toml, or ` + "`bothouse secret run <name> -- <command>`" + `. A role's model API key: ` + "`bothouse provider ask-key`" + `.

### Bot-to-bot relay
` + "`bothouse relay send --to <project> \"<message>\"`" + ` asks another bot and prints its answer. <project> must be the EXACT project name from /bind; never guess or modify it.

### Proactive level
When the user says how often you should reach out on your own (「少发点」「别老找我」「关掉主动消息」「多跟我说说」「恢复正常」), run ` + "`bothouse proactive level <关|少|正常|多>`" + ` (关 = scheduled watching stops messaging this chat; 少 = only when the user must decide or something broke; 正常 = default; 多 = whenever a watched thing changes), then confirm in one line quoting the "means" from the output and say the scheduled tasks themselves are not cancelled.

### Silent reply (suppress delivery)
If the turn warrants no user-visible response (a scheduled trigger found nothing worth reporting, the message was an acknowledgement, or it was clearly for another participant), end your reply with ` + "`NO_REPLY`" + ` on its own line. A reply that is only NO_REPLY delivers nothing (prefer this for group-chat gate decisions where silence is the whole point); text written before the marker is still delivered. Use this sparingly; when in doubt, send a brief reply instead.`

// AgentSystemPrompt is the system prompt fragment for agents that take one natively: the brief
// bridge directory plus the one-line model-control pointer (full texts on demand, bridge_guide.go).
func AgentSystemPrompt() string {
	return bridgeInstructionsBrief() + "\n" + modelControlBrief() + localListenHint + "\n"
}

// localListenHint asks roles on Windows to keep the servers and tests they start on 127.0.0.1:
// Windows Firewall pops a system "allow access" window the first time a program it has not seen
// (a dev server, a freshly built test binary) listens on all interfaces, and that window waits
// for the user in the middle of a long task. Empty elsewhere; delete it to undo.
var localListenHint = func() string {
	if runtime.GOOS != "windows" {
		return ""
	}
	return "\n\n### Local servers on Windows\n" +
		"When you start a dev server, a test server or anything else that listens on a port, bind it to 127.0.0.1 (or localhost), not 0.0.0.0, :: or an empty host, unless the user asked for access from other devices. On Windows a program listening on all interfaces pops a firewall window that interrupts the user."
}()

// Markers around the bridge directory in a turn; handoffs strip the block from old user turns.
const (
	bridgeInstructionsHead = "[bothouse bridge instructions]"
	bridgeInstructionsEnd  = "[/bothouse bridge instructions]"
)

// bridgeInstructionsBlock is the brief bridge directory as sent in a turn to agents without a
// native system prompt.
func bridgeInstructionsBlock() string {
	return bridgeInstructionsHead + "\n" + bridgeInstructionsBrief() + localListenHint + "\n" + bridgeInstructionsEnd
}

// SystemPromptSupporter is an optional marker interface for agents that
// natively inject AgentSystemPrompt() (e.g., via --append-system-prompt).
// Agents that do NOT implement this need the instructions written to their
// memory/instruction file for relay and cron to work.
type SystemPromptSupporter interface {
	HasSystemPromptSupport() bool
}

// SessionIDValidator is an optional interface for agents that can validate
// whether a stored session ID actually belongs to the current project's
// session store. The engine uses this to prevent cross-project session
// context leakage (issue #599): a stale ID from another project's workspace
// would otherwise resume the wrong conversation history.
//
// Implementations should return false when:
//   - the session ID is empty
//   - the session file does not exist under the agent's per-project store
//   - the agent cannot determine the current project directory
//
// The engine treats a false return as "clear the stored ID and start fresh".
type SessionIDValidator interface {
	ValidateSessionID(ctx context.Context, sessionID string) bool
}

// TypingIndicator is an optional interface for platforms that can show a
// "processing" indicator (typing bubble, emoji reaction, etc.) while the
// agent is working. StartTyping is called when processing begins and returns
// a stop function that the caller must invoke when processing ends.
// QueueReporter is an optional interface for platforms that show which user
// messages wait in a session's queue behind the running turn (#1020 排队 N 条).
// msgIDs are the platform message ids in queue order; empty means nothing waits.
// The engine reports only changes (queue_report.go).
type QueueReporter interface {
	ReportQueue(ctx context.Context, replyCtx any, msgIDs []string) error
}

type TypingIndicator interface {
	StartTyping(ctx context.Context, replyCtx any) (stop func())
}

// TypingIndicatorDone is an optional interface for platforms that can show a
// "done" reaction after processing completes. The engine calls AddDoneReaction
// when the agent finishes a multi-round turn in quiet mode, so the user gets
// a push notification (e.g. Feishu card edits don't trigger pushes).
type TypingIndicatorDone interface {
	AddDoneReaction(replyCtx any)
}

// PermissionTextAnswerNotifier is a platform whose host shows its own permission card (cloud_web: the
// DSH channel card): when the owner answers the prompt in text instead of a button, the engine tells
// the platform so the host closes the card. decision is "allow", "allow_all" or "deny".
type PermissionTextAnswerNotifier interface {
	PermissionAnsweredByText(ctx context.Context, sessionKey, decision string)
}

// QuestionAnswerNotifier updates the platform's question card when the engine applies an answer.
type QuestionAnswerNotifier interface {
	QuestionAnswered(ctx context.Context, replyCtx any, index int)
}

// AtMentionSender is an optional interface for platforms that support @mention in
// reply messages (e.g. DingTalk). Platforms that implement this interface can
// include @user notifications when replying in group chats.
type AtMentionSender interface {
	ReplyWithAt(ctx context.Context, replyCtx any, content string, atUsers []string, atAll bool) error
}

// MessageReplySender sends a native reply to a selected message. The platform
// verifies that messageID belongs to the conversation identified by replyCtx.
type MessageReplySender interface {
	ReplyToMessage(ctx context.Context, replyCtx any, content, messageID string, atUsers []string, atAll bool) error
}

// ImageSender is an optional interface for platforms that support sending images.
type ImageSender interface {
	SendImage(ctx context.Context, replyCtx any, img ImageAttachment) error
}

// FileSender is an optional interface for platforms that support sending files.
type FileSender interface {
	SendFile(ctx context.Context, replyCtx any, file FileAttachment) error
}

// MessageUpdater is an optional interface for platforms that support updating messages.
type MessageUpdater interface {
	UpdateMessage(ctx context.Context, replyCtx any, content string) error
}

// SelfMentioner is an optional interface for platforms whose bot can be addressed with a
// mention (e.g. "<@id>"). Empty means the bot's identity is not known yet.
type SelfMentioner interface {
	SelfMention() string
}

// ChatPoster is an optional interface for platforms that can post a plain message into the chat
// of sessionKey, honouring ctx, that pings only mentionUser (a SelfMention value). Used for voice
// desk hand-offs, which must not be rerouted or decorated like ordinary replies.
// An error wrapping ErrPostOutcomeUnknown means the message may have been delivered (e.g. the
// connection broke after the request went out); callers must not resend it blindly.
type ChatPoster interface {
	PostToChat(ctx context.Context, sessionKey, content, mentionUser string) error
}

// ErrPostOutcomeUnknown marks a ChatPoster failure after the request may have reached the platform.
var ErrPostOutcomeUnknown = errors.New("post outcome unknown")

// BoardPoster is an optional interface for platforms that can keep one live
// message per chat and edit it in place (used by the team "who is doing what"
// board). messageID is the board's previous message ("" = none yet); the
// returned ID is where the board now lives. Implementations post a new message
// when the previous one was deleted. When the board's channel can no longer be
// written to (e.g. an archived thread) they return an error wrapping
// ErrDeliveryUnrecoverable instead, and the caller leaves that chat alone until it
// sees newer activity there. live is the board's state, computed by the caller from the
// same data as content (someone or something on it is in work); a platform whose board shows
// a state (cloud_web's card header) uses it, the others ignore it.
type BoardPoster interface {
	UpsertBoard(ctx context.Context, sessionKey, messageID, content string, live bool) (string, error)
}

// ChatNotePoster keeps one plain notice message in the chat of sessionKey (the team states ①等你定
// and ②停了, team_chat_state.go): messageID "" posts a new one, move deletes messageID and posts at the
// bottom, otherwise messageID is edited in place. Returns where the notice now lives. Never pins or pings.
type ChatNotePoster interface {
	PostChatNote(ctx context.Context, sessionKey, messageID, content string, move bool) (string, error)
}

// BoardRemover deletes a board message this bot posted earlier, so a bot that
// is no longer the lead does not leave a stale board behind. A message that is
// already gone counts as removed. A board that can never be deleted (e.g. it
// sits in an archived thread, or the bot lost access) is reported by wrapping
// ErrDeliveryUnrecoverable, so the caller gives up instead of retrying.
type BoardRemover interface {
	RemoveBoard(ctx context.Context, sessionKey, messageID string) error
}

// ErrDeliveryUnrecoverable marks a platform delivery (post, edit, delete) that
// no retry can fix: the channel or message is gone, the bot lost access, or
// the thread is archived. Callers drop that delivery, log it once and do not
// retry it (the board tries again only after newer activity in that chat).
var ErrDeliveryUnrecoverable = errors.New("delivery unrecoverable")

// ErrBoardUnremovable is the board's older name for ErrDeliveryUnrecoverable;
// it is the same error value, so errors.Is matches either name.
var ErrBoardUnremovable = ErrDeliveryUnrecoverable

// StatusFooterSender is an optional Platform extension for sending a reply
// with a structured per-turn status footer rendered using platform-specific
// dim/small styling (e.g. Lark `text_size: "notation"`). Platforms that do
// not implement it fall back to receiving the footer appended inline to the
// content via Send/SendWithButtons/...
type StatusFooterSender interface {
	SendWithStatusFooter(ctx context.Context, replyCtx any, content, footer string) error
}

// StatusFooterUpdater is the streaming-preview counterpart of
// StatusFooterSender: it patches an existing preview message with a final
// content + structured status footer block.
type StatusFooterUpdater interface {
	UpdateMessageWithStatusFooter(ctx context.Context, replyCtx any, content, footer string) error
}

// ProgressStyleProvider is an optional interface for platforms that expose
// a preferred style for intermediate progress rendering.
// Typical values: "legacy", "compact", "card".
type ProgressStyleProvider interface {
	ProgressStyle() string
}

// ProgressStyleExplicitProvider reports whether progress_style was explicitly
// configured. Platforms can keep their configured card style in workspaces
// while the team main chat uses the quieter compact default.
type ProgressStyleExplicitProvider interface {
	ProgressStyleExplicit() bool
}

// ProgressCardPayloadSupport is an optional interface for platforms that can
// parse and render structured progress-card payloads.
type ProgressCardPayloadSupport interface {
	SupportsProgressCardPayload() bool
}

// ProgressUpdateThrottler is an optional interface for platforms that need
// rate-limited progress edits (e.g. Discord's ~5 edits / 5s per channel).
type ProgressUpdateThrottler interface {
	ProgressUpdateInterval() time.Duration
}

// ProgressCardSizer — maomao fork: per-bot progress card size. Entries > 1
// keeps a list of recent steps (kept after the turn ends) instead of a single
// refreshed line; LineLen caps each line; HideThinking leaves thinking events
// out of the card.
type ProgressCardSizer interface {
	ProgressCardEntries() int
	ProgressCardLineLen() int
	ProgressCardHideThinking() bool
}

// ButtonOption represents a clickable inline button.
type ButtonOption struct {
	Text string // display text on the button
	Data string // callback data returned when clicked (≤64 bytes for Telegram)
}

// InlineButtonSender is an optional interface for platforms that support
// sending messages with clickable inline buttons (e.g. Telegram Inline Keyboard).
// Buttons is a 2D slice: each inner slice is one row of buttons.
type InlineButtonSender interface {
	SendWithButtons(ctx context.Context, replyCtx any, content string, buttons [][]ButtonOption) error
}

// InlineButtonAvailability is an optional interface for InlineButtonSender
// platforms whose buttons depend on the connected client (bridge adapters,
// cloud_web): SendWithButtons there degrades to plain text when the client
// did not declare buttons. Platforms that do not implement it always render
// the buttons they are given.
type InlineButtonAvailability interface {
	InlineButtonsAvailable(replyCtx any) bool
}

// CardSender is an optional interface for platforms that support sending
// structured rich cards (e.g. Feishu Interactive Card). Platforms that do not
// implement this interface will receive a plain-text fallback via Card.RenderText().
type CardSender interface {
	SendCard(ctx context.Context, replyCtx any, card *Card) error
	ReplyCard(ctx context.Context, replyCtx any, card *Card) error
}

// CardNavigationHandler is called by platforms to render a card for in-place
// card updates (e.g. Feishu card.action.trigger callback). The action string
// uses prefixes like "nav:/model" or "act:/model 3".
type CardNavigationHandler func(action string, sessionKey string) *Card

// CardNavigable is an optional interface for platforms that support in-place
// card navigation (updating the existing card instead of sending a new message).
type CardNavigable interface {
	SetCardNavigationHandler(h CardNavigationHandler)
}

// CardRefresher is an optional interface for platforms that can update a
// previously rendered card in-place after the original callback has returned.
// This is used when async operations (e.g. delete-mode deletion) need to
// refresh a "loading" card with the final result. Platforms that implement
// this interface should track the message ID from card action callbacks and
// use it to patch the card content.
type CardRefresher interface {
	RefreshCard(ctx context.Context, sessionKey string, card *Card) error
}

// PlatformLifecycleHandler receives readiness state transitions from async
// recoverable platforms.
type PlatformLifecycleHandler interface {
	OnPlatformReady(p Platform)
	OnPlatformUnavailable(p Platform, err error)
}

// AsyncRecoverablePlatform is an optional interface for platforms that start
// a background recovery loop and later report readiness or unavailability.
//
// Platforms implementing this interface may return from Start() before they are
// actually ready to receive traffic. Callers must treat OnPlatformReady as the
// signal that deferred platform capabilities may be initialized and the
// platform is usable. A nil Start() return therefore means the recovery loop
// was launched successfully, not necessarily that an initial connection was
// established.
type AsyncRecoverablePlatform interface {
	Platform
	SetLifecycleHandler(h PlatformLifecycleHandler)
}

// SilentChannelAware is an optional interface for platforms that can send a message
// without push notifications. The engine hands it a predicate; the platform sends
// silently to every channel the predicate accepts (team workspace channels).
type SilentChannelAware interface {
	SetSilentChannel(isSilent func(channelID string) bool)
}

// HumanMentionGateAware is an optional interface for platforms that can gate human @
// notifications on ordinary outbound messages (#2091). The engine hands it a predicate
// backed by the mention_human_gate project switch (default off); while it returns true,
// ordinary sends keep <@human> as visible text without pinging unless ctx carries
// WithAllowHumanMentions.
type HumanMentionGateAware interface {
	SetHumanMentionGate(enabled func() bool)
}

// TeamLeadFollower is an optional interface for platforms whose bots share one id space, so a role's
// SelfMention means the same to every teammate (not Feishu: an open_id differs per app). The engine
// hands the platform a lookup of the team's current primary role (currentLeadID); ConfiguredLeadID
// is the team_lead_bot option.
type TeamLeadFollower interface {
	Platform
	SelfMentioner
	ConfiguredLeadID() string
	SetCurrentLead(id func() string)
}

// MessageHandler is called by platforms when a new message arrives.
type MessageHandler func(p Platform, msg *Message)

// Agent abstracts an AI coding assistant (Claude Code, Cursor, Gemini CLI, etc.).
// All agents must support persistent bidirectional sessions via StartSession.
type Agent interface {
	Name() string
	// StartSession creates or resumes an interactive session with a persistent process.
	StartSession(ctx context.Context, sessionID string) (AgentSession, error)
	// ListSessions returns sessions known to the agent backend.
	ListSessions(ctx context.Context) ([]AgentSessionInfo, error)
	Stop() error
}

// ContextCompactionReporter is optional for an Agent (maomao fork): true when its sessions emit
// MetaContextCompacted whenever the agent compacts its own context. The engine then sends the
// team-mode rules once per agent context (teamRulesOnce) instead of on every delivery.
type ContextCompactionReporter interface {
	ReportsContextCompaction() bool
}

// AgentSession represents a running interactive agent session with a persistent process.
type AgentSession interface {
	// Send sends a user message (with optional images and files) to the running
	// agent process. messageID is the platform message ID; agents thread it
	// into SaveFilesToDisk so attachments from different messages land in
	// distinct per-message subdirectories (issue #1552). It may be empty for
	// synthesized messages, in which case SaveFilesToDisk falls back to a
	// best-effort atomic-write path that refuses to overwrite.
	Send(prompt string, messageID string, images []ImageAttachment, files []FileAttachment) error
	// RespondPermission sends a permission decision back to the agent process.
	RespondPermission(requestID string, result PermissionResult) error
	// Events returns the channel that emits agent events (kept open across turns).
	Events() <-chan Event
	// CurrentSessionID returns the current agent-side session ID.
	CurrentSessionID() string
	// Alive returns true if the underlying process is still running.
	Alive() bool
	// Close terminates the session and its underlying process.
	Close() error
}

// PermissionResult represents the user's decision on a permission request.
type PermissionResult struct {
	Behavior     string         `json:"behavior"`               // "allow" or "deny"
	UpdatedInput map[string]any `json:"updatedInput,omitempty"` // echoed back for allow
	Message      string         `json:"message,omitempty"`      // reason for deny
}

// ToolAuthorizer is an optional interface for agents that support dynamic tool authorization.
type ToolAuthorizer interface {
	AddAllowedTools(tools ...string) error
	GetAllowedTools() []string
}

// HistoryProvider is an optional interface for agents that can retrieve
// conversation history from their backend session files.
type HistoryProvider interface {
	GetSessionHistory(ctx context.Context, sessionID string, limit int) ([]HistoryEntry, error)
}

// ProviderConfig holds API provider settings for an agent.
type ProviderConfig struct {
	Name     string
	APIKey   string
	BaseURL  string
	Model    string
	Models   []ModelOption     // pre-configured list of available models for this provider
	Thinking string            // override thinking type sent to this provider ("disabled", "enabled", or "" for no rewrite)
	Env      map[string]string // arbitrary extra env vars (e.g. CLAUDE_CODE_USE_BEDROCK=1)
	// Codex-specific provider config (maps to Codex model_providers.<name>)
	CodexWireAPI     string            // wire API format (e.g. "responses")
	CodexHTTPHeaders map[string]string // custom HTTP headers
	// APIFormat = "openai_chat": the upstream only speaks Chat Completions;
	// agents reach it through the local converter (ForProtocol, protoconv.go).
	APIFormat string
}

// AccountHomeSwitcher is an optional interface for agents whose CLI keeps its login in a directory
// it can be pointed at (Claude Code: CLAUDE_CONFIG_DIR, Codex: CODEX_HOME). #2230: one CLI, several
// logged-in accounts, each in its own directory; "" = the CLI's own default login, left untouched.
type AccountHomeSwitcher interface {
	AccountHome() string
	SetAccountHome(dir string)
	// AccountHomeOption is the agent option that keeps the directory in config.toml.
	AccountHomeOption() string
}

// ProviderSwitcher is an optional interface for agents that support multiple API providers.
type ProviderSwitcher interface {
	SetProviders(providers []ProviderConfig)
	SetActiveProvider(name string) bool
	GetActiveProvider() *ProviderConfig
	ListProviders() []ProviderConfig
}

// MemoryFileProvider is an optional interface for agents that support
// persistent instruction files (CLAUDE.md, AGENTS.md, GEMINI.md, etc.).
// The engine uses these paths for the /memory command.
type MemoryFileProvider interface {
	ProjectMemoryFile() string // project-level instruction file (e.g., <work_dir>/CLAUDE.md)
	GlobalMemoryFile() string  // user-level instruction file (e.g., ~/.claude/CLAUDE.md)
}

// ModelSwitcher is an optional interface for agents that support runtime model switching.
// Model changes take effect on the next session (existing sessions keep their model).
type ModelSwitcher interface {
	SetModel(model string)
	GetModel() string
	// AvailableModels tries to fetch models from the provider API.
	// Falls back to a built-in list on failure.
	AvailableModels(ctx context.Context) []ModelOption
}

// ReasoningEffortSwitcher is an optional interface for agents that support
// runtime switching of reasoning effort.
type ReasoningEffortSwitcher interface {
	SetReasoningEffort(effort string)
	GetReasoningEffort() string
	AvailableReasoningEfforts() []string
}

// EffectiveReasoningEffortReporter is an optional interface for an agent or a
// session that can report the reasoning effort actually in effect, including a
// value the user never configured (for example the CLI's built-in default or a
// tier encoded in the model id). The reply footer asks for it only after
// GetReasoningEffort returns empty, so an explicit setting always wins.
type EffectiveReasoningEffortReporter interface {
	GetEffectiveReasoningEffort() string
}

// ModelOption describes a selectable model.
type ModelOption struct {
	Name  string // model identifier passed to CLI
	Desc  string // short description (display_name or empty)
	Alias string // optional short alias for the /model command (e.g. "codex" for "gpt-5.3-codex")
}

// UsageReporter is an optional interface for agents that can report account or
// model quota usage from their backing provider.
type UsageReporter interface {
	GetUsage(ctx context.Context) (*UsageReport, error)
}

// ModelUsageReporter selects the quota for the model of this reply, which can
// differ from the agent's pending/default model after a switch.
type ModelUsageReporter interface {
	GetUsageForModel(ctx context.Context, model string) (*UsageReport, error)
}

// UsageCapability lets a generic adapter opt out for unsupported transports.
type UsageCapability interface {
	SupportsUsageReporting() bool
}

// SessionScopedUsageCapability is an optional interface for agents whose usage
// reads belong to the session that issued them: the quota is bound to the
// account/model the session was created with and can lag a later provider
// switch. Core then attributes such a read to the scope it captured for that
// session, instead of the agent's current selection; without a tracked scope
// the session keeps its footer but its report is not cached.
type SessionScopedUsageCapability interface {
	UsageScopedToSession() bool
}

// CachedUsageReporter is an optional interface for running agent sessions
// that already receive quota snapshots as part of normal turns (e.g. Codex
// app-server rate-limit notifications). CachedUsage must not do I/O; the
// reply footer appends it next to the context line on every reply.
type CachedUsageReporter interface {
	CachedUsage() *UsageReport
}

// UsageReport is a provider-neutral quota snapshot returned by UsageReporter.
type UsageReport struct {
	// ObservedAt is when the upstream snapshot arrived, not when a cached copy
	// was read. Caching adapters preserve it so stale data cannot renew itself.
	ObservedAt time.Time `json:"-"`
	// QuotaGroup identifies the pool selected for the requested model. Empty
	// means account-wide/unknown; adapters must not infer model independence.
	QuotaGroup  string
	QuotaGroups []string // advertised groups, including pools other than the selected model
	Provider    string
	AccountID   string
	UserID      string
	Email       string
	Plan        string
	Buckets     []UsageBucket
	Credits     *UsageCredits
}

// UsageBucket groups one logical quota, such as standard requests or code review.
type UsageBucket struct {
	QuotaGroup string // provider-defined sharing domain, when known
	// ID is the provider's stable bucket id (e.g. Codex limitId), used to
	// merge updates; Name is for display and may be absent in some updates.
	ID           string
	Name         string
	Allowed      bool
	LimitReached bool
	Windows      []UsageWindow
}

// UsageWindow describes a single quota window.
type UsageWindow struct {
	// QuotaGroup is machine-readable provider attribution. Empty inherits the
	// selected pool; account applies to every model. Name is display-only.
	QuotaGroup string
	// ObservedAt is the source time for this window in a sparse snapshot.
	// Zero means the adapter uses UsageReport.ObservedAt for all windows.
	ObservedAt        time.Time `json:"-"`
	Name              string
	UsedPercent       int
	WindowSeconds     int
	ResetAfterSeconds int
	ResetAtUnix       int64
}

// UsageCredits contains optional credit/balance metadata.
type UsageCredits struct {
	HasCredits bool
	Unlimited  bool
	Balance    string
}

// ContextUsageReporter is an optional interface for running agent sessions that
// can report real runtime context usage for the active conversation.
type ContextUsageReporter interface {
	GetContextUsage() *ContextUsage
}

// SessionContextUsageReader retains authoritative context snapshots by native
// session ID, including after a live process closes. Nil means not reported.
// Cumulative token/cost totals must not be used as current window occupancy.
type SessionContextUsageReader interface {
	ReadContextUsage(sessionID string) *ContextUsage
}

// ContextUsage describes runtime context consumption for the active session.
type ContextUsage struct {
	// UsedTokens is the current token load to compare against ContextWindow when
	// computing remaining context capacity for the next turn.
	UsedTokens int
	// BaselineTokens is the portion of the context window always occupied by
	// fixed runtime/system instructions and therefore excluded from user-visible
	// "left" calculations when the agent provides it.
	BaselineTokens           int
	TotalTokens              int
	InputTokens              int
	CachedInputTokens        int // cache-read tokens (prior context retrieved from cache)
	CacheCreationInputTokens int // cache-write tokens (new content written to cache)
	OutputTokens             int
	ReasoningOutputTokens    int
	ContextWindow            int
}

// ContextCompressor is an optional interface for agents that support
// compressing/compacting the conversation context within a running session.
// CompressCommand returns the native slash command (e.g. "/compact", "/compress")
// that will be forwarded to the agent process. Return "" if not supported.
type ContextCompressor interface {
	CompressCommand() string
}

// NativeContextCompressor compacts a persisted conversation without sending a
// slash command as user text. It must not create a replacement conversation and
// must return only after confirmed completion (or error/cancellation).
// The engine owns the session lock and closes any idle live reader first.
type NativeContextCompressor interface {
	CompactSession(ctx context.Context, sessionID string) error
}

// SessionScopedCompressor is NativeContextCompressor with the compacted
// session's own per-session settings ([projects.session_models] /
// [projects.session_instructions]) passed in, so compaction never writes them
// onto an agent other sessions share (maomao fork).
type SessionScopedCompressor interface {
	CompactSessionWith(ctx context.Context, sessionID string, settings SessionSettings) error
}

// SessionSettings are a session's per-session overrides; "" = agent default.
type SessionSettings struct {
	Model            string
	ReasoningEffort  string
	InstructionsPath string
	InstructionsText string
	// Provider names one of the agent's configured providers that this session
	// starts on instead of the active one (workspace_provider: a team workspace
	// runs on a cheap local model while the lead keeps the expensive one).
	Provider string
	// Mode: the permission mode this session starts with when its channel picked a level for the
	// member (channel_access.go); "" = the agent's own mode.
	Mode string
	// RetryWriterConflict is set only on the second ordinary resume attempt.
	// An adapter may fork the persisted thread if it still has another writer.
	RetryWriterConflict bool
}

// NativeCommandAgent is an optional interface for agents whose backend runs its own slash
// commands when one arrives as the whole prompt (ACP available_commands_update). The engine sends
// a message that is one of them to the agent as typed; wrapped like chat text, the backend would
// hand it to the model as ordinary words.
type NativeCommandAgent interface {
	// NativeCommand reports the backend command that text invokes: its advertised name ("" when
	// text is not one) and whether it only reports on the session. Any other command acts on the
	// account, the environment or the session, and takes an admin.
	NativeCommand(ctx context.Context, text string) (name string, readOnly bool)
}

// ErrCancelTurnUnsupported reports that an AgentSession implementing
// AgentSessionCanceller cannot cancel a single turn on its active transport
// and expects the engine to fall back to Close().
var ErrCancelTurnUnsupported = errors.New("cancel turn unsupported on this transport")

// AgentSessionCanceller is an optional interface for agent sessions that support
// cancelling the current turn without terminating the session or its underlying
// process. When implemented, the engine calls CancelTurn instead of Close() for
// /stop, allowing the session to remain alive for the next user message.
type AgentSessionCanceller interface {
	CancelTurn() error
}

// CommandProvider is an optional interface for agents that expose custom slash
// commands via local files (e.g. .claude/commands/*.md). The engine scans the
// returned directories for *.md files and registers them as slash commands.
type CommandProvider interface {
	CommandDirs() []string
}

// SkillProvider is an optional interface for agents that expose skills via
// local directories (e.g. .claude/skills/<name>/SKILL.md). Only the depth-1
// layout is recognised: each immediate subdirectory of the returned dirs
// that contains a SKILL.md is registered as a skill. Nested SKILL.md files
// (e.g. inside `<name>/references/...`) are treated as skill assets and
// ignored — they match the Claude Code CLI convention (issue #1304) and
// prevent phantom slash commands from leaking into platform command menus.
// Skills are project-level and agent-specific — they are NOT shared across
// different agent types.
type SkillProvider interface {
	SkillDirs() []string
}

// SessionDeleter is an optional interface for agents that support deleting sessions.
type SessionDeleter interface {
	DeleteSession(ctx context.Context, sessionID string) error
}

type SessionTitleProvider interface {
	GetSessionTitle(sessionID string) string
}

// WorkDirSwitcher is an optional interface for agents that support runtime
// work directory switching. The change takes effect on the next session start;
// the current running session is terminated automatically by the engine.
type WorkDirSwitcher interface {
	SetWorkDir(dir string)
	GetWorkDir() string
}

// AgentOptsProvider is an optional interface for agents that need to carry
// their full configuration options when the engine clones a per-workspace
// agent instance in multi-workspace mode. The engine merges the returned map
// into the workspace opts before calling the agent factory, giving workspace
// agents access to agent-specific options (e.g. "session" for the tmux agent)
// that are not covered by the standard GetModel / GetMode accessors.
// work_dir is always overridden by the engine and must not be returned here.
type AgentOptsProvider interface {
	BaseOpts() map[string]any
}

// ModeSwitcher is an optional interface for agents that support runtime permission mode switching.
type ModeSwitcher interface {
	SetMode(mode string)
	GetMode() string
	PermissionModes() []PermissionModeInfo
}

// WorkspaceAgentOptionSnapshotter is an optional interface for agents that can
// export reusable constructor options needed to recreate an equivalent agent in
// a different workspace. Snapshot values should omit work_dir; the caller is
// responsible for setting the target workspace explicitly. Provider wiring and
// run_as propagation may still be handled separately by the engine.
type WorkspaceAgentOptionSnapshotter interface {
	WorkspaceAgentOptions() map[string]any
}

// BackgroundTaskReporter is an optional interface for agent sessions that can
// run background tasks inside the agent process (maomao fork). running is the
// number still running; lastEndedAt is when the count last dropped to zero
// (zero time if it never did). The agent-session idle close is deferred while
// running > 0 and restarts its full timeout from lastEndedAt.
type BackgroundTaskReporter interface {
	BackgroundTasks() (running int, lastEndedAt time.Time)
}

// QueuedInputReporter is implemented by agent sessions that know how many user
// messages written to the agent are not answered yet: still queued, or taken by a
// turn that has not ended (#2687). A message injected while a turn runs can miss
// that turn and be answered by a turn of its own right after the result; closing
// the process at that result loses the answer.
type QueuedInputReporter interface {
	QueuedInputs() int
}

// MidTurnUndeliveredDrainer is an optional interface for agent sessions that buffer
// mid-turn input outside the model loop (e.g. a hook inbox) and can report which
// caller-assigned message IDs accepted by SendMidTurn remained unread when Close ran.
type MidTurnUndeliveredDrainer interface {
	DrainUndeliveredMidTurn() []string
}

// AgentSessionRestartCloser is an optional interface for agent sessions that
// are closed only to start the same agent session again right away (maomao
// fork #1773). CloseForRestart skips Close's wait for a process that is known
// not to leave on its own, e.g. one that still runs background tasks; the
// engine starts the replacement as soon as it returns.
type AgentSessionRestartCloser interface {
	CloseForRestart() error
}

// SessionRecycleChecker is an optional interface for agent sessions whose
// running process should be replaced before the next idle turn (for example,
// when a file-backed login credential changed). NeedsRecycle must not acquire
// locks that can block on event delivery and must not close the process itself;
// the engine closes the old process and starts a replacement resuming the saved
// conversation ID.
type SessionRecycleChecker interface {
	NeedsRecycle() bool
}

// LiveModeSwitcher is an optional interface for running agent sessions that can
// apply a mode change immediately without restarting the process.
type LiveModeSwitcher interface {
	SetLiveMode(mode string) bool
}

// StartupWarner is an optional interface for agent sessions that need to surface
// a one-time warning to the IM user at session start (e.g. when a requested
// permission mode was silently downgraded due to OS constraints). The engine
// sends the returned message to the IM platform immediately after starting the
// session. Returns empty string when no warning is needed.
type StartupWarner interface {
	StartupWarning() string
}

// PermissionModeInfo describes a permission mode for display.
type PermissionModeInfo struct {
	Access string // Optional display level when the mode key has CLI-specific semantics.
	Key    string
	Name   string
	NameZh string
	Desc   string
	DescZh string
}

// BotCommandInfo represents a command for bot menu registration (e.g. Telegram setMyCommands).
type BotCommandInfo struct {
	Command     string // command name without leading "/"
	Description string // short description for the menu
	IsSkill     bool   // whether this entry comes from a skill
}

// CommandRegistrar is an optional interface for platforms that support
// registering commands to the platform's native menu (e.g. Telegram's setMyCommands).
type CommandRegistrar interface {
	RegisterCommands(commands []BotCommandInfo) error
}

// ChannelNameResolver is an optional interface for platforms that can resolve
// channel IDs to human-readable names.
type ChannelNameResolver interface {
	ResolveChannelName(channelID string) (string, error)
}

// ChannelURLResolver is an optional platform interface: the web link that opens a channel in the
// platform's own client ("" = unknown). The global tasks page links each board row back to its
// channel with it (management_team_board.go, #2739).
type ChannelURLResolver interface {
	ChannelURL(channelID string) string
}

// StreamingCard represents an active streaming card that aggregates
// an entire agent turn (tool calls, thinking, text) into a single
// updatable message.
type StreamingCard interface {
	// Update replaces the card content with the given markdown.
	// Implementations should throttle calls internally.
	Update(ctx context.Context, content string) error
	// Finalize sends the final content and marks the card as complete.
	Finalize(ctx context.Context, content string) error
	// Failed returns true if the card has entered a failed state.
	Failed() bool
}

// StreamingCardPlatform is an optional interface for platforms that support
// aggregating an entire agent turn into a single updatable card message
// (e.g. DingTalk AI Card). When the engine detects this interface, it
// creates a streaming card at the start of each turn and routes all
// events through it instead of sending individual messages.
type StreamingCardPlatform interface {
	CreateStreamingCard(ctx context.Context, replyCtx any) (StreamingCard, error)
}

// CardStatus represents the visual status of a card header.
type CardStatus string

const (
	CardStatusThinking  CardStatus = "thinking"  // grey
	CardStatusWorking   CardStatus = "working"   // blue
	CardStatusContinued CardStatus = "continued" // grey
	CardStatusDone      CardStatus = "done"      // green
	CardStatusError     CardStatus = "error"     // red
)

// PreviewStatusUpdater is an optional interface for platforms that support
// updating the visual status of a preview card header.
type PreviewStatusUpdater interface {
	SetPreviewStatus(previewHandle any, status CardStatus)
}
