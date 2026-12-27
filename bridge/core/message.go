package core

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// MessageFolder is a channel's folder as a chat message states it: the folder (absolute) and its
// extra folders. WorkDir "" = the channel has no folder; the role works in its own directory.
type MessageFolder struct {
	WorkDir string
	AddDirs []string
}

// UnauthorizedAccessMessage is safe to show to an inbound sender when the
// platform boundary rejects their identity. Keep it user-facing: do not mention
// allow_from, user IDs, or chat IDs.
const UnauthorizedAccessMessage = "角色未授权，请联系管理员添加权限。"

// MergeEnv returns base env with entries from extra overriding same-key entries.
// This prevents duplicate keys (e.g. two PATH entries) which cause the override
// to be silently ignored on Linux (getenv returns the first match).
func MergeEnv(base, extra []string) []string {
	keys := make(map[string]bool, len(extra))
	for _, e := range extra {
		if k, _, ok := strings.Cut(e, "="); ok {
			keys[k] = true
		}
	}
	merged := make([]string, 0, len(base)+len(extra))
	for _, e := range base {
		if k, _, ok := strings.Cut(e, "="); ok && keys[k] {
			continue
		}
		merged = append(merged, e)
	}
	return append(merged, extra...)
}

// InjectedAgentEnv returns the env vars cc-connect injects into a spawned
// agent process so in-process extensions can learn cc-connect's runtime state.
// The CC_ prefix marks these vars as cc-connect's public extension contract,
// alongside CC_PROJECT / CC_SESSION_KEY / CC_DATA_DIR that the engine injects
// as session env.
//
// Currently only the permission mode is exposed:
//
//	CC_PERMISSION_MODE — the session's permission mode ("default" | "yolo").
//	    Extensions such as the pi permission-gate read it to auto-approve tool
//	    calls in yolo mode. An empty mode returns nil, so non-yolo sessions see
//	    no injected var.
//
// Kept as a single core helper so every agent opts into the same convention
// instead of hardcoding the variable name; extending the contract (e.g.
// CC_MODEL, CC_THINKING) only means extending this function.
func InjectedAgentEnv(mode string) []string {
	if mode == "" {
		return nil
	}
	return []string{"CC_PERMISSION_MODE=" + mode}
}

// CheckAllowFrom logs a security warning at startup when allow_from is not
// configured (defaults to permit-all). Platforms should call this during init.
func CheckAllowFrom(platform, allowFrom string) {
	if strings.TrimSpace(allowFrom) == "" {
		slog.Warn("allow_from is not set — all users are permitted. "+
			"Set allow_from in config to restrict access.",
			"platform", platform)
	}
}

// RedactToken replaces a secret token in text with [REDACTED] to prevent
// token leakage in logs or error messages.
func RedactToken(text, token string) string {
	if token == "" || text == "" {
		return text
	}
	return strings.ReplaceAll(text, token, "[REDACTED]")
}

// AllowList checks whether a user ID is permitted based on a comma-separated
// allow_from string. Returns true if allowFrom is empty or "*" (allow all),
// or if the userID is in the list. Comparison is case-insensitive.
func AllowList(allowFrom, userID string) bool {
	allowFrom = strings.TrimSpace(allowFrom)
	if allowFrom == "" || allowFrom == "*" {
		return true
	}
	for _, id := range strings.Split(allowFrom, ",") {
		if strings.EqualFold(strings.TrimSpace(id), userID) {
			return true
		}
	}
	return false
}

// FirstAllowFrom is the first user ID in allow_from, skipping "*" — the owner, since the setup
// wizard writes the owner's ID into an empty allow_from (PlatformOwner, #988). "" when none.
func FirstAllowFrom(allowFrom string) string {
	for _, id := range strings.Split(allowFrom, ",") {
		if id = strings.TrimSpace(id); id != "" && id != "*" {
			return id
		}
	}
	return ""
}

// ImageAttachment represents an image sent by the user.
type ImageAttachment struct {
	MimeType string // e.g. "image/png", "image/jpeg"
	Data     []byte // raw image bytes
	FileName string // original filename (optional)
}

// FileAttachment represents a file (PDF, doc, spreadsheet, etc.) sent by the user.
type FileAttachment struct {
	MimeType string // e.g. "application/pdf", "text/plain"
	Data     []byte // raw file bytes
	FileName string // original filename

	sum string // content hash of the original, set while a task posts it (team_posted_media.go)
}

// SaveFilesToDisk saves file attachments to disk and returns the list of
// absolute file paths. Agents can reference these paths in their prompts so
// the CLI can read them with built-in tools.
//
// Layout:
//
//	messageID == "": <workDir>/.cc-connect/attachments/<sanitized_name>
//	messageID != "": <workDir>/.cc-connect/attachments/<messageID>/<sanitized_name>
//
// Scoping files to a per-message subdirectory (issue #1552) prevents the
// silent-overwrite data loss that occurred when two different messages
// happened to carry attachments with the same filename: under the old flat
// layout, the second os.WriteFile truncated the first file while the
// returned paths slice still referenced the (now overwritten) target by
// name — leaving callers with N path entries pointing at 1 surviving file.
// With messageID-scoped subdirs, two uploads with the same filename land
// in different directories and both survive. Duplicate names within one message
// receive a numeric suffix rather than replacing an earlier attachment.
//
// workDir may be absolute or relative; the returned paths are always
// absolute. When workDir is relative, filepath.Abs resolves it against
// the cc-connect process's current working directory, so callers running
// from different cwd contexts (especially those where the agent's
// "workDir" is itself relative to the user's home, like "~/project") still
// get paths the agent can actually open. An empty workDir falls back to
// the process cwd, which is a reasonable last-resort default for
// misconfigured deploys.
//
// The attachment FileName is treated as untrusted user input (it comes
// from the IM/HTTP upload metadata) and is sanitized to a basename before
// being joined into the attachments directory. Without this,
// FileName="../../escape.txt" was written outside the intended attachments
// directory.
//
// messageID is also treated as untrusted: it is sanitized to a basename
// (same rules as FileName) before being joined into the attachments dir.
// Real platform message IDs are alphanumeric / dash / underscore, but a
// hostile or buggy platform could send anything.
//
// Fallback (messageID == ""):
//
//	Used by older callers that have not been updated to thread messageID
//	through. Each file is written to a unique tempfile in the attachments
//	dir, then atomically linked (os.Link) to the final sanitized name. If
//	the final name already exists, the link fails loudly (no silent
//	overwrite) and the file is skipped. This protects against within-call
//	collisions but does not protect against concurrent calls racing on the
//	same name — that case is fixed only when messageID is provided.
func SaveFilesToDisk(workDir, messageID string, files []FileAttachment) []string {
	if len(files) == 0 {
		return nil
	}
	// Absolutize workDir so the returned paths are usable no matter where the
	// process is invoked from. See issue #1459: when workDir is relative
	// (e.g. ".cc-connect" or "project/sub"), the agent's prompt referenced
	// ".cc-connect/attachments/<file>" while the file actually landed at
	// workDir/.cc-connect/attachments/<file> — a path mismatch that lost
	// every attachment.
	absWorkDir, err := filepath.Abs(workDir)
	if err != nil {
		// Fall back to the original input. filepath.Join on a relative
		// workDir is still better than failing the whole save, and
		// AppendFileRefs below defensively absolutizes anyway.
		absWorkDir = workDir
		slog.Warn("SaveFilesToDisk: filepath.Abs failed, using raw workDir", "workDir", workDir, "error", err)
	}
	attachDir := filepath.Join(absWorkDir, ".cc-connect", "attachments")
	scoped := false
	if messageID != "" {
		safeMid := sanitizeAttachmentFileName(messageID)
		if safeMid == "" {
			slog.Warn("SaveFilesToDisk: messageID sanitized to empty, falling back to flat layout", "messageID", messageID)
		} else {
			attachDir = filepath.Join(attachDir, safeMid)
			scoped = true
		}
	}
	if err := os.MkdirAll(attachDir, 0o755); err != nil {
		slog.Warn("SaveFilesToDisk: mkdir failed", "dir", attachDir, "error", err)
	}

	var paths []string
	for i, f := range files {
		fname := sanitizeAttachmentFileName(f.FileName)
		if fname == "" {
			fname = fmt.Sprintf("file_%d_%d", time.Now().UnixNano(), i)
		}
		fpath := filepath.Join(attachDir, fname)
		if scoped {
			var ok bool
			fpath, ok = writeUniqueNoOverwrite(attachDir, fname, f.Data)
			if !ok {
				continue
			}
		} else {
			// Fallback: write to a unique tempfile, then atomic-link to
			// the final name. If the final name already exists, refuse to
			// overwrite — fail loudly rather than silently truncating the
			// previous upload.
			if !writeAtomicNoOverwrite(attachDir, fname, f.Data) {
				continue
			}
		}
		paths = append(paths, fpath)
		slog.Debug("SaveFilesToDisk: file saved", "path", fpath, "name", f.FileName, "mime", f.MimeType, "size", len(f.Data))
	}
	ArchiveAttachments(paths) // maomao fork: straight to the NAS media library
	return paths
}

// writeUniqueNoOverwrite creates a new file without replacing an existing name.
// A numeric suffix is added when the sanitized name is already present.
func writeUniqueNoOverwrite(dir, name string, data []byte) (string, bool) {
	for i := 0; ; i++ {
		candidate := name
		if i > 0 {
			ext := filepath.Ext(name)
			stem := strings.TrimSuffix(name, ext)
			candidate = fmt.Sprintf("%s_%d%s", stem, i, ext)
		}
		path := filepath.Join(dir, candidate)
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			if os.IsExist(err) {
				continue
			}
			slog.Error("SaveFilesToDisk: create failed", "path", path, "error", err)
			return "", false
		}
		if _, err := file.Write(data); err != nil {
			_ = file.Close()
			_ = os.Remove(path)
			slog.Error("SaveFilesToDisk: write failed", "path", path, "error", err)
			return "", false
		}
		if err := file.Close(); err != nil {
			_ = os.Remove(path)
			slog.Error("SaveFilesToDisk: close failed", "path", path, "error", err)
			return "", false
		}
		return path, true
	}
}

// writeAtomicNoOverwrite writes data to a unique tempfile in dir, then
// hard-links it to dir/name. If dir/name already exists, the link step
// fails and the function returns false without writing — no silent
// overwrite. Returns true on success.
func writeAtomicNoOverwrite(dir, name string, data []byte) bool {
	tmp, err := os.CreateTemp(dir, ".tmp_*")
	if err != nil {
		slog.Error("SaveFilesToDisk: CreateTemp failed", "dir", dir, "error", err)
		return false
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		if cerr := tmp.Close(); cerr != nil {
			slog.Warn("SaveFilesToDisk: tempfile close failed during write-failure cleanup", "tmp", tmpName, "error", cerr)
		}
		if rerr := os.Remove(tmpName); rerr != nil {
			slog.Warn("SaveFilesToDisk: tempfile remove failed during write-failure cleanup", "tmp", tmpName, "error", rerr)
		}
		slog.Error("SaveFilesToDisk: tempfile write failed", "tmp", tmpName, "error", err)
		return false
	}
	if err := tmp.Close(); err != nil {
		if rerr := os.Remove(tmpName); rerr != nil {
			slog.Warn("SaveFilesToDisk: tempfile remove failed during close-failure cleanup", "tmp", tmpName, "error", rerr)
		}
		slog.Error("SaveFilesToDisk: tempfile close failed", "tmp", tmpName, "error", err)
		return false
	}
	target := filepath.Join(dir, name)
	if err := os.Link(tmpName, target); err != nil {
		if rerr := os.Remove(tmpName); rerr != nil {
			slog.Warn("SaveFilesToDisk: tempfile remove failed during link-failure cleanup", "tmp", tmpName, "error", rerr)
		}
		slog.Error("SaveFilesToDisk: refusing to overwrite existing file",
			"path", target, "error", err)
		return false
	}
	if err := os.Remove(tmpName); err != nil {
		slog.Warn("SaveFilesToDisk: tempfile remove failed after successful link", "tmp", tmpName, "error", err)
	}
	return true
}

// sanitizeAttachmentFileName reduces a user-supplied attachment filename to a
// safe basename suitable for joining into an attachment directory. It strips
// any directory components (both `/` and `\`, the latter so Linux strips
// Windows-style paths too) and rejects parent / current-directory references.
// Returns "" when the input cannot produce a safe basename, so callers can
// fall back to a generated name.
func sanitizeAttachmentFileName(name string) string {
	// Normalize backslashes to forward slashes so filepath.Base on any OS
	// strips Windows-style separators in attacker-supplied paths too.
	name = filepath.ToSlash(name)
	name = strings.ReplaceAll(name, "\\", "/")
	name = filepath.Base(name)
	if name == "" || name == "." || name == ".." {
		return ""
	}
	return name
}

// AppendFileRefs appends file path references to a prompt string.
//
// File paths are defensively absolutized so the prompt handed to the agent
// always points at a real on-disk location, even when a caller passed a
// relative path by mistake. This guards against the issue #1459 class of
// bugs where the prompt referenced ".cc-connect/attachments/<file>" while
// the file actually landed at the absolute version of workDir. Absolute
// inputs are passed through unchanged. An unresolvable relative path falls
// back to the raw input rather than dropping the reference.
func AppendFileRefs(prompt string, filePaths []string) string {
	if len(filePaths) == 0 {
		return prompt
	}
	if prompt == "" {
		prompt = "Please analyze the attached file(s)."
	}
	abs := make([]string, len(filePaths))
	for i, p := range filePaths {
		if filepath.IsAbs(p) {
			abs[i] = p
			continue
		}
		if a, err := filepath.Abs(p); err == nil {
			abs[i] = a
		} else {
			abs[i] = p
		}
	}
	return prompt + "\n\n(Files saved locally, please read them: " + strings.Join(abs, ", ") + ")"
}

// AudioAttachment represents a voice/audio message sent by the user.
type AudioAttachment struct {
	MimeType string // e.g. "audio/amr", "audio/ogg", "audio/mp4"
	Data     []byte // raw audio bytes
	Format   string // short format hint: "amr", "ogg", "m4a", "mp3", "wav", etc.
	Duration int    // duration in seconds (if known)
}

// LocationAttachment represents a geographical location sent by the user.
type LocationAttachment struct {
	Latitude             float64 // latitude coordinate
	Longitude            float64 // longitude coordinate
	HorizontalAccuracy   float64 // accuracy radius in meters (optional)
	LivePeriod           int     // time period for live location updates in seconds (optional)
	Heading              int     // direction of movement in degrees (optional)
	ProximityAlertRadius int     // maximum distance for proximity alerts in meters (optional)
}

// Message represents a unified incoming message from any platform.
// WithMissedAttachments appends, for the agent, which attachments of a message did not arrive
// (name, and why when known). A platform that cannot fetch an attachment hands the message on
// with this note: the attachment, or the whole message, used to vanish with only a log line.
func WithMissedAttachments(content string, missed ...string) string {
	if len(missed) == 0 {
		return content
	}
	note := "（这条消息的附件没取到：" + strings.Join(missed, "、") + "。告诉对方没收到、请对方重发，不要当成没有附件）"
	if strings.TrimSpace(content) == "" {
		return note
	}
	return content + "\n" + note
}

// MentionOnlyPrompt starts a turn when a person calls a bot without a message body.
const MentionOnlyPrompt = "（用户 @ 了你，在等你回复：看上面的频道消息判断要你做什么；看不出来就问）"

type Message struct {
	historyImages   int  // number of channel images prepended before this message's own images
	nativeOrigin    bool // registered platform callback, never replay, webhook or local API
	panelTarget     *bridgeSessionTarget
	authorization   *AuthorizationTurn
	SessionKey      string // unique key for user context, e.g. "feishu:{chatID}:{userID}"
	Platform        string
	MessageID       string // platform message ID for tracing
	Recalled        bool   // true for platform message recall/delete events targeting MessageID
	ChannelID       string
	UserID          string
	UserName        string
	ChatName        string // human-readable chat/group name (optional)
	Content         string
	Reference       *MessageReference
	TaskForum       *TaskForumReply        // authenticated task-post reply; conversation and delivery have different channels
	Images          []ImageAttachment      // attached images (if any)
	Files           []FileAttachment       // attached files (if any)
	Audio           *AudioAttachment       // voice message (if any)
	Location        *LocationAttachment    // geographical location (if any)
	ExtraContent    string                 // platform-enriched content (e.g. location text, reply quote) prepended for the agent
	OnAccepted      func()                 // called once when the engine accepts this message for an agent turn
	postTurnRestore func()                 // runs once after the turn finishes before queued turns drain (acceptance model restore)
	inputTurn       *inputTurn             // local API only; never inherited by queued/platform messages
	externalInput   *externalInputDelivery // durable existing-task inbox, never set by a platform payload
	// eventEmitted: this message is already on the event stream from when it was queued (#3160),
	// so a later turn start (a capacity re-delivery) must not write it a second time.
	eventEmitted bool
	ChannelKey   string // platform-provided channel identifier for workspace binding (optional)
	// Folder (#2751): what this message says the channel's folder is right now. Only a chat
	// message from a gateway that binds channels to folders sets it (dsh/collab cloud_web
	// frames work_dir / add_dirs), and an empty WorkDir there means the channel has no folder.
	// nil = the message says nothing about the folder (cron, heartbeat, button clicks, recalls,
	// relays, other platforms, ...): the session keeps the folder it has (channel_folder.go).
	Folder *MessageFolder
	// Access: the permission level ("full" | "edit" | "ask" | "readonly") the channel picked for the
	// member that gets this message; "" = none picked, the member keeps its own. Only a chat message
	// from a gateway that sets levels per channel carries it (cloud_web frame "access"), and every
	// such message states it, so an absent level clears. nil = the message says nothing (cron,
	// heartbeat, button clicks, ...): the session keeps the level it has (channel_access.go).
	Access *string
	// LegacyChannelKey is the platform-provided channel identifier used by an
	// older workspace-binding scope. When both keys are set, multi-workspace
	// routing atomically migrates the legacy binding to ChannelKey.
	LegacyChannelKey string
	ReplyCtx         any  // platform-specific context needed for replying
	FromVoice        bool // true if message originated from voice transcription
	// voiceMarked: Content already carries the per-part speech mark (a merged batch marks each
	// voice part where it sits), so prompt assembly must not mark the whole text again (#215).
	voiceMarked bool
	Mentioned   bool // maomao fork: user explicitly @-mentioned the bot (input to the gate)
	FromBot     bool // maomao fork: sent by a teammate bot; without Mentioned it is context only
	// Guest (#2186): a friend a channel host let in (cloud_web gateway vouches). Talks to roles like
	// anyone, but runs no commands and cannot answer a permission prompt (engine.go handleMessage).
	Guest bool
	// AddressedElsewhere: a person's message that @-s other members and not this bot, so an
	// "allow"/"deny" in it answers their permission prompts, not this bot's (#1662, cloud_web).
	AddressedElsewhere bool
	AddressedOther     bool // the text @-s or names (at a line start) another team bot, not this one
	Direct             bool // a private chat with the bot (DM); counts as calling it for the built-in busy rules
	// PrivateRoom: a server channel only this person and bots can see (a one-to-one workspace).
	// Like a DM, the gate's fallbacks answer it without an @; nothing else changes.
	PrivateRoom bool
	// GroupChat marks a message from a shared multi-party chat (e.g. a QQ group). Core uses it
	// with the structured UserName to label each speaker's own words, both in the prompt and in
	// the gate's silent buffer, so attribution does not depend on AmbientChat being non-empty:
	// the first message after start/reconnect and a quote-only message must keep their author too.
	GroupChat bool
	// AutomatedNotice marks a machine-generated monitor/status notice (service health or
	// speed-test reports, for example). It is context people may ask about later, but it must never wake the bot.
	AutomatedNotice bool
	StopAll         bool   // set only by a platform that saw a stop word calling no bot (discord isBareStop); the engine stops the whole channel
	SeenUpToID      string // maomao fork: newest message folded into this one (gate burst), for channel backfill
	BackfillOnCall  bool   // read channel history for this call even without an external gate
	// maomao fork: channel backfill ran for this turn and covered the posts after BackfillFrom
	// ("" = the whole first window); freshContextImages adds the images from before it.
	BackfillFrom string
	AmbientChat  string // Background merged once, excluded from the silent buffer.
	BackfillRan  bool
	background   []string
	// burstDone: the gate collected this message's burst and its window has passed; the next
	// applyGate judges it instead of holding it again (set by the burst timer, cleared when read).
	burstDone        bool
	isolationChecked bool
	userText         string     // maomao fork: Content before media notes were appended — the gate's input
	userTextSet      bool       // maomao fork: userText is set (see userTextOf)
	gateParts        []gatePart // maomao fork: the messages an idle gate burst folded into this one, as each was (gate.go)
	abortFront       bool       // maomao fork: a gate abort; queued first, then the running turn is cancelled (gate.go)
	// nativeCommand: one of the agent's own slash commands (NativeCommandAgent), in a message that
	// calls this role, from someone allowed to run it (handleCommand). It runs as a turn of its own
	// and reaches the agent as typed: not held, merged or routed, no blocks, no instructions (#2041).
	nativeCommand bool
	// maomao fork: the gate asks for the per-turn context blocks (teammate
	// status, wiki pages); they are added right before the send, once the agent
	// process for this turn is known. A pending handoff goes either way.
	TurnCtx       bool
	TurnCtxQuery  string // the user's own words, for wiki matching
	TurnCtxSender string // #1160: "<platform>-<sender id>" of whose words these are (personKey), for their 懂你 page
	ModeOverride  string // if set, temporarily override agent permission mode for this message
	// IsPermissionResponse is set by inline-button / card-action paths in
	// platforms when a synthesized message is forwarded as a permission
	// decision (e.g. Telegram handleCallbackQuery for perm:allow/deny,
	// Feishu onCardAction, QQBot interaction button, bridge card_action).
	// The engine uses this flag to drop STALE callbacks silently when no
	// matching pending request exists, instead of letting the literal
	// "allow"/"deny" string reach the agent prompt stream. Plain text
	// "allow"/"deny" typed by a real user must NOT set this flag — they
	// continue to flow through the regular message handler.
	IsPermissionResponse bool
	// PermissionApprovalID binds an authenticated delegated decision to one request.
	PermissionApprovalID string
	// UserMessageTimeMs is the platform message creation time in Unix milliseconds
	// when known (e.g. Feishu im.message.message_received create_time). Used to
	// drop late redeliveries that reuse a new message_id but an older create_time
	// than a message already processed. Zero means unset (no ordering hint).
	UserMessageTimeMs int64

	// maomao fork: set on a cron/timer turn to its unmuted platform, so a capacity re-delivery
	// stays a scheduled turn (team note; backfill unless scheduledBackfilled). See
	// Engine.startScheduledTurn.
	scheduledFrom       Platform
	nextEvent           string
	nextTicket          *NextRequest
	nextRunning         *NextRequest // an approved timer whose mid-turn send was declined
	nextErr             error
	nextStarted         func() // scheduled start notice after Next admits this occurrence
	scheduledBackfilled bool
	// maomao fork: the channel task board's text for this turn when it is not
	// what the sender wrote (cron/timer: "⏰ <描述>"); see boardDescOf.
	boardLabel string
	// #1705: a workspace handoff's last-seen mark for a session that has none (ExecuteTimerJob).
	handoffSeenMark string
	// maomao fork: this is the one re-run of a turn the provider refused as too long, on a
	// fresh session (retryFreshOnPromptTooLong); its user entry is already in the history.
	freshRetried bool
	// #618 K1: what started this turn (TurnTrigger*; "" = derived) and, for a
	// resumed turn, the journal TurnID it continues.
	turnTrigger string
	resumedFrom string
	// #618 K1: the journal TurnID this turn replaces (a prompt-too-long re-run
	// supersedes the failed turn's entry); removed in the same write as Begin.
	journalSupersedes string
	// #618 K4: the timer job this turn runs (TurnJournalEntry.TimerJobID); for
	// a resumed turn, the no-progress count it carries on and the prompt to
	// re-run on a fresh session if the resumed session errors at once (S1).
	timerJobID       string
	supplement       *supplementBinding
	wakeID           string // #2024: the wake whose result goes back to the waking conversation (wake_return.go)
	cronPin          *cronPin
	cronJobID        string // the cron job a cron turn runs (its time limit when it starts queued)
	resumeNoProgress int
	resumeFallback   string

	// capacityHeld: a capacity cooldown took this turn (held for re-delivery, or a cron/timer side
	// run skipped), so it wrote no answer now; a cron job reads it instead of reporting an empty
	// response (2026-11-24 bf8654ba: Sydney admission timed out, the run was held, the job said
	// "produced an empty response").
	capacityHeld bool

	// restartHeld: a restart drain held this turn (holdMessageForRestart journals it and the next
	// process runs it), so it wrote no answer now; a cron job reads it instead of reporting an
	// empty response (2026-12-07: two cron runs held at 17:00/17:36 were reported as failed and
	// woke the failure self-check, though both ran after the restart).
	restartHeld bool

	// turnEnd: this turn's session history as it stood when the turn ended, taken
	// before a queued `session new --after-turn` clears it. A cron job judges
	// "replied or empty" from this, not from the live session (2026-12-04 3ef8b484:
	// the review went out, the reset emptied the history, the job said "produced an
	// empty response").
	turnEnd *turnEndSnapshot
}

// EventType distinguishes different kinds of agent output.
type EventType string

const (
	EventSpeechText        EventType = "speech_text"        // explicit user-visible text delta; local voice only
	EventText              EventType = "text"               // intermediate or final text
	EventToolUse           EventType = "tool_use"           // tool invocation info
	EventToolResult        EventType = "tool_result"        // tool execution result
	EventResult            EventType = "result"             // final aggregated result
	EventError             EventType = "error"              // error occurred
	EventPermissionRequest EventType = "permission_request" // agent requests permission via stdio protocol
	EventThinking          EventType = "thinking"           // thinking/processing status
	EventActivity          EventType = "activity"           // status-only thinking, or tool activity when ToolName is set
	// EventRetractText revokes the currently open assistant text segment. The
	// adapter emits it only when the agent lifecycle itself rejects that draft;
	// the engine does not infer meaning from titles or vendor metadata.
	EventRetractText EventType = "retract_text"
)

// UserQuestion represents a structured question from AskUserQuestion.
type UserQuestion struct {
	Question    string               `json:"question"`
	Header      string               `json:"header"`
	Options     []UserQuestionOption `json:"options"`
	MultiSelect bool                 `json:"multiSelect"`
}

// UserQuestionOption is one choice in a UserQuestion.
type UserQuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description"`
}

// ErrorKind is an adapter's own classification of an EventError; "" = the adapter cannot tell.
type ErrorKind string

const (
	ErrorKindRateLimit ErrorKind = "rate_limit" // throttled; the same request passes after a wait
	ErrorKindTransient ErrorKind = "transient"  // cut stream, overloaded or failing upstream; a re-send may pass
	ErrorKindPermanent ErrorKind = "permanent"  // auth, bad request, spent balance: a re-send gets the same answer
)

// Event represents a single piece of agent output streamed back to the engine.
type Event struct {
	Type    EventType
	Content string            // EventError may carry an answer, separate from Error; it is not a successful result.
	Images  []ImageAttachment // decoded public images, delivered with a successful terminal EventResult
	// StreamedContentBytes is the byte length of Content's leading prefix already
	// emitted as EventText in this turn. EventResult adapters set it for cumulative
	// summaries; the remaining suffix is new text. Zero keeps Content as a
	// standalone final answer/rewrite/error, or uses EventText when Content is empty.
	StreamedContentBytes int
	ToolName             string         // tool display name or status-only activity name
	ToolInput            string         // human-readable summary of tool input
	ToolInputRaw         map[string]any // raw tool input (for EventPermissionRequest, used in allow response)
	ToolResult           string         // populated for EventToolResult
	ToolStatus           string         // optional status for EventToolResult (e.g. completed/failed)
	ToolExitCode         *int           // optional exit code for EventToolResult
	ToolSuccess          *bool          // optional success flag for EventToolResult
	SessionID            string         // agent-managed session ID for conversation continuity
	RequestID            string         // unique request ID for EventPermissionRequest
	Questions            []UserQuestion // populated when ToolName == "AskUserQuestion"
	Done                 bool
	Error                error
	// ErrorKind / ErrorStatus: what an EventError is, when the adapter knows it from the
	// upstream's own structured error (an HTTP status, an error code). The retry logic reads
	// these first and only falls back to matching the error text when both are empty
	// (core/capacity_retry.go classifyError).
	ErrorKind                ErrorKind
	ErrorStatus              int  // upstream HTTP status; 0 = unknown
	UsageKnown               bool // true when this result contains authoritative per-turn usage
	InputTokens              int  // token usage from agent result events
	OutputTokens             int
	ReasoningOutputTokens    int            // included in OutputTokens
	CacheCreationInputTokens int            // cache-write tokens (new content written to cache)
	CacheReadInputTokens     int            // cache-read tokens (prior context retrieved from cache)
	Metadata                 map[string]any // optional metadata from agent (e.g. compaction_continue)
	Synthetic                bool           // true if this is a synthetic/generated message (not from real user)
}

// MetaResultIsError marks a turn-ending EventResult (Metadata key, bool) that the
// agent reported as an error (Claude: result is_error, e.g. an API 400 on a
// resumed session with a dangling tool_use). #618 K4 S1 re-runs a resumed turn
// on a fresh session when its first result is one.
const MetaResultIsError = "result_is_error"

// MetaContextCompacted marks an Event (Metadata key, bool) reporting that the
// agent compacted its context (maomao fork).
const MetaContextCompacted = "context_compacted"

// MetaToolIdentifier preserves a tool's structured name when ToolName is a generic display label.
const MetaToolIdentifier = "tool_identifier"

// MetaAlwaysAskPermission forces an EventPermissionRequest to prompt even when
// session-wide auto-approval is active (e.g. escalating from background to foreground).
const MetaAlwaysAskPermission = "always_ask_permission"

// MetaModelRetry marks an Event (Metadata key, string: the agent's retry message) sent when the
// agent has sat in its own model retry for a while with nothing else to show (#1536: codex backing
// off 5+ minutes on "model at capacity" while the chat only showed "typing"). The engine shows a
// one-line notice on the progress card instead of treating it as thinking.
const MetaModelRetry = "model_retry"

// MetaStopBlockedReply marks a turn-ending EventResult (Metadata key, bool)
// whose Content is the reply the adapter rebuilt after a Stop hook blocked the
// turn (maomao fork, #1051). The engine sends Content as is instead of joining
// every text event of the turn, which would send the blocked draft and its
// rewrite both.
const MetaStopBlockedReply = "stop_blocked_reply"

// MetaLastReply carries the turn's last assistant message (Metadata key, string) on a
// turn-ending EventResult, for adapters whose Content stays empty so the chat still gets
// the whole turn (#1270). Workspace [ask]/[report] detection reads it first: the engine
// otherwise joins every text event of the turn, so a progress line before the marker
// pushed it off the first line and the handback was dropped.
const MetaLastReply = "last_reply"

// MetaQuotaExhausted marks a turn-ending Event (EventResult or EventError) whose
// turn ended because the agent's account/model quota is used up (maomao fork).
// The value is the reset time as the CLI printed it (string, may be empty).
// Agent adapters own the CLI-specific detection; the engine words the notice
// so that it names the bot and model.
const MetaQuotaExhausted = "quota_exhausted"

// MetaTurnCostUSD carries what one turn cost in USD (Metadata key, float64) on a
// turn-ending EventResult, when the agent reports it (Claude: total_cost_usd).
// The workspace route log adds it up per task (maomao fork, #1448).
const MetaTurnCostUSD = "turn_cost_usd"

// WithQuotaExhausted returns meta with the quota-exhausted mark set.
func WithQuotaExhausted(meta map[string]any, reset string) map[string]any {
	if meta == nil {
		meta = map[string]any{}
	}
	meta[MetaQuotaExhausted] = reset
	return meta
}

// QuotaExhaustedReset reports whether ev carries the quota-exhausted mark and
// the reset time the CLI gave (empty when it gave none).
func QuotaExhaustedReset(ev Event) (reset string, ok bool) {
	v, ok := ev.Metadata[MetaQuotaExhausted]
	if !ok {
		return "", false
	}
	reset, _ = v.(string)
	return reset, true
}

// HistoryEntry is one turn in a conversation.
type HistoryEntry struct {
	Role      string    `json:"role"` // "user" or "assistant"
	Content   string    `json:"content"`
	Timestamp time.Time `json:"timestamp"`
}

// AgentSessionInfo describes one session as reported by the agent backend.
type AgentSessionInfo struct {
	ID           string
	Summary      string
	MessageCount int
	ModifiedAt   time.Time
	GitBranch    string
}

// steersWork (#2186 二审 P1-2): a person the bridge answers to — not a teammate bot and not a
// guest a host let in. Only such a sender can stop or redirect turns, answer a workspace [ask],
// hand words into a running workspace, run commands or finish a pending config step. A guest
// only talks; every control path checks this one predicate instead of FromBot alone.
func (m *Message) steersWork() bool {
	return m != nil && !m.FromBot && !m.Guest
}
