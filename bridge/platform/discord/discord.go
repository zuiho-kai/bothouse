package discord

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chenhg5/cc-connect/core"

	"github.com/bwmarrin/discordgo"
	"github.com/gorilla/websocket"
)

func init() {
	core.RegisterPlatform("discord", New)
}

const maxDiscordLen = 1900

type replyContext struct {
	next             *nextOrigin
	nextKey          string // set only for this Next delivery, not other slash commands
	recordAgentReply func(string)
	recordSent       func(string) // maomao fork: every message id this context posts (core.SentMessageRecorder)
	channelID        string
	messageID        string
	msgChannelID     string // channel holding messageID itself; set for inbound messages (ack_reaction.go)
	threadID         string
	agent            bool   // maomao fork: this send carries the agent's own text (core.AgentReplyMarker)
	lead             string // maomao fork: the primary role @-ed this sub to start the turn; the reply goes back to it
	final            bool   // maomao fork: this send carries the turn's final answer (core.FinalReplyMarker)
	notice           bool   // maomao fork: this send is a cc-connect notice (core.SystemNoticeMarker); see aux_channels.go
	compact          bool   // maomao fork: progress as one compact line, no card (core.CompactProgressMarker); see compact_progress.go
}

// interactionReplyCtx handles Discord slash command (Application Command)
// responses. The first reply edits the deferred interaction response;
// subsequent replies use followup messages.
type interactionReplyCtx struct {
	recordAgentReply func(string)
	interaction      *discordgo.Interaction
	channelID        string
	mu               sync.Mutex
	firstDone        bool
	// maomao fork: an agent-output copy (MarkAgentReply) points at the original,
	// which keeps the "first reply edits the deferred response" state for both.
	parent  *interactionReplyCtx
	agent   bool
	compact bool // progress as one compact line, no card (core.CompactProgressMarker)
}

// takeFirst reports whether this is the first reply for the interaction.
func (rc *interactionReplyCtx) takeFirst() bool {
	root := rc
	if rc.parent != nil {
		root = rc.parent
	}
	root.mu.Lock()
	defer root.mu.Unlock()
	first := !root.firstDone
	root.firstDone = true
	return first
}

type progressPlatform struct {
	*Platform
}

type Platform struct {
	nextReceipts               nextReceiptStore
	workspaceShelves           *workspaceShelfStore
	legacyGathered             sync.Map                          // guild ID → its 「空闲工作区」 channels were moved once this run (workspaces.go)
	turnSent                   turnSentLog                       // maomao fork: see turn_sent.go
	acks                       *ackReactions                     // ack_reaction: nil = off (ack_reaction.go)
	silentChannel              atomic.Pointer[func(string) bool] // maomao fork: see silent.go
	humanMentionGate           atomic.Pointer[func() bool]       // maomao fork: see silent.go (#2091)
	leadReturned               sync.Map                          // maomao fork: trigger message ID → time the reply was routed back to the lead
	cardViews                  cardViews                         // maomao fork: 细节/简略 view per card message (card_view.go)
	token                      string
	allowFrom                  string
	startOpts                  map[string]any
	permissionApprovers        []string
	liveMu                     sync.RWMutex      // guards allowBots, teamLead, groupReplyAllGuilds/Channels and shareSessionInChannel, which ReloadOptions swaps while running
	allowBots                  string            // maomao fork: bot user IDs whose @-mentions of this bot are accepted
	allowBotsFile              *allowBotsFile    // maomao fork: more allowed bot/webhook IDs, one per line; see allow_bots_file.go
	testWebhookPeople          map[string]bool   // test only (test_webhook_people): these webhooks post as people, one per display name; off by default
	currentLead                func() string     // the team's primary role right now (SetCurrentLead)
	teamLead                   string            // maomao fork: bot ID of the primary role; a reply to its @ is routed back to it (lead_return.go)
	botName                    string            // maomao fork: this bot's username, for self-mention marking and name calls (mentions.go)
	auxChannels                map[string]string // maomao fork: main channel ID → log channel ID; see aux_channels.go
	guildID                    string            // optional: instant guild registration, plus DM-only global commands
	allowGuilds                map[string]bool   // allow_guilds: only these servers (and "dm") are served; see allow_guilds.go
	dmDenyFrom                 map[string]bool   // dm_deny_from: DMs from these users are dropped; see dm_deny_from.go
	meetingOn                  bool              // meeting_assistant: join voice on "@bot 开会" and write minutes; see meeting.go
	meetingASRPython           string            // meeting_asr_python: the python with mlx_whisper that transcribes
	meetingScreenToken         string            // meeting_screen_token: user token of the account that watches screen shares; "" = off
	meetingDataDir             string            // the voice listener is installed under it (meeting_listener.go)
	meetingMu                  sync.Mutex
	meetings                   map[string]*meeting // guild ID → the meeting being recorded there
	progressStyle              string
	progressStyleExplicit      bool
	cardEntries                int
	cardLineLen                int
	cardHideThinking           bool
	groupReplyAllGuilds        []string // guild IDs where groupReplyAll is active; "*" = all guilds
	groupReplyAllChannels      []string // conest: when set, groupReplyAll only applies in these channels (and their threads)
	shareSessionInChannel      bool
	threadIsolation            bool
	threadSessionPerUser       bool
	threadOps                  discordThreadOps // tests only; nil = the live session
	respondToAtEveryoneAndHere bool
	proxyURL                   *url.URL
	restTransport              *http.Transport // this bot's own REST connection (rest_transport.go)
	handler                    core.MessageHandler
	identityMu                 sync.RWMutex // guards botID, appID and applicationOwner
	applicationOwner           struct{ app, user string }
	botID                      string
	appID                      string
	channelNameCache           sync.Map // channelID -> name
	botRoleIDs                 sync.Map // guildID -> bot managed role ID
	readyCh                    chan struct{}
	seenMsgs                   sync.Map // message ID dedup: prevents duplicate MessageCreate events
	botBurstMu                 sync.Mutex
	botBursts                  map[string]*botBurst // maomao fork: channel+bot → handoff being collected
	inflightBotMsgs            map[string]*time.Time
	flushingBotMsgs            map[string]int
	pendingBotUpdates          map[string]*discordgo.Message
	dispatchedBotMsgs          map[string]time.Time
	seenInteractions           sync.Map       // interaction ID dedup: prevents duplicate slash/button events
	decidedPermits             decidedPermits // maomao fork: delegated approvals already decided by their requester (permit_dedupe.go)
	self                       core.Platform
	eventHandler               core.PlatformEventHandler // maomao fork: platform events (events.go)
	connectErr                 atomic.Value              // #2113: why the last connect failed ("" once connected), for the panel (PlatformNotice)
	membersIntent              atomic.Int32              // maomao fork: Server Members Intent on this connect (members.go)
	membersDenied              atomic.Bool               // maomao fork: Discord closed with 4014 once; stop asking for it

	mu               sync.RWMutex
	session          *discordgo.Session
	cancel           context.CancelFunc
	stopping         bool
	everConnected    bool
	lifecycleHandler core.PlatformLifecycleHandler
	milestoneConfirm core.MilestoneConfirm
}

const (
	discordInitialReconnectBackoff = 5 * time.Second
	discordMaxReconnectBackoff     = 5 * time.Minute
)

func New(opts map[string]any) (core.Platform, error) {
	token, _ := opts["token"].(string)
	if token == "" {
		return nil, fmt.Errorf("discord: token is required")
	}
	allowFrom, _ := opts["allow_from"].(string)
	allowBots, _ := opts["allow_bots"].(string)
	allowBotsFilePath, _ := opts["allow_bots_file"].(string)
	testWebhookPeople := map[string]bool{}
	if v, _ := opts["test_webhook_people"].(string); v != "" {
		for _, id := range strings.Split(v, ",") {
			if id = strings.TrimSpace(id); id != "" {
				testWebhookPeople[id] = true
			}
		}
	}
	teamLead, _ := opts["team_lead_bot"].(string)
	core.CheckAllowFrom("discord", allowFrom)
	approvers, err := parsePermissionApprovers(opts["permission_approvers"])
	if err != nil {
		return nil, err
	}
	guildID, _ := opts["guild_id"].(string)
	groupReplyAllGuilds, groupReplyAllChannels := parseGroupReplyAll(opts)
	shareSessionInChannel, _ := opts["share_session_in_channel"].(bool)
	if len(approvers) > 0 && !shareSessionInChannel {
		return nil, fmt.Errorf("discord: permission_approvers requires share_session_in_channel=true")
	}
	threadIsolation, _ := opts["thread_isolation"].(bool)
	threadSessionPerUser, _ := opts["thread_session_per_user"].(bool)
	if len(approvers) > 0 && threadIsolation && threadSessionPerUser {
		return nil, fmt.Errorf("discord: permission_approvers requires shared thread sessions; disable thread_session_per_user")
	}
	// @everyone/@here (飞书 @所有人) counts as calling every bot unless explicitly turned off.
	respondToAtEveryoneAndHere := true
	if v, ok := opts["respond_to_at_everyone_and_here"].(bool); ok {
		respondToAtEveryoneAndHere = v
	}
	// Unset progress_style keeps the platform's detailed card capability. Core
	// uses compact progress in a team's main chat unless the style is explicit.
	progressStyle := "card"
	progressStyleExplicit := false
	if v, ok := opts["progress_style"].(string); ok {
		progressStyleExplicit = strings.TrimSpace(v) != ""
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "":
			// keep default
		case "legacy":
			progressStyle = "legacy"
		case "compact", "card":
			progressStyle = strings.ToLower(strings.TrimSpace(v))
		default:
			return nil, fmt.Errorf("discord: invalid progress_style %q (want legacy, compact, or card)", v)
		}
	}

	// maomao fork: progress_card_entries > 1 turns the one-line card into a list of
	// recent steps that stays after the turn; progress_line_len caps each line.
	cardEntries := intOpt(opts["progress_card_entries"])
	if cardEntries <= 0 {
		// #1197: the card keeps every line of the turn; 简略 still shows one
		// step and 细节 pages through them all.
		cardEntries = discordCardKeepAllEntries
	}
	cardLineLen := intOpt(opts["progress_line_len"])
	if cardLineLen <= 0 {
		cardLineLen = maxDiscordProgressLineLen
	}
	cardHideThinking, _ := opts["progress_hide_thinking"].(bool)

	// maomao fork: aux_channels moves progress cards, the sub-agent table and
	// cc-connect notices out of the listed main channels (see aux_channels.go).
	auxChannels, err := parseAuxChannels(opts["aux_channels"])
	if err != nil {
		return nil, err
	}
	// #2964: a TOML number or a non-string list used to read as "unset" (every server, no DM block).
	allowGuilds, ok := parseAllowGuildsChecked(opts)
	if !ok {
		return nil, fmt.Errorf("discord: allow_guilds must be a comma-separated string of server IDs (quote them: \"123,456\"), got %T", opts["allow_guilds"])
	}
	if v, set := opts["dm_deny_from"]; set {
		if _, isStr := v.(string); !isStr {
			return nil, fmt.Errorf("discord: dm_deny_from must be a comma-separated string of user IDs (quote them: \"123,456\"), got %T", v)
		}
	}

	var proxyU *url.URL
	if proxyStr, _ := opts["proxy"].(string); proxyStr != "" {
		u, err := url.Parse(proxyStr)
		if err != nil {
			return nil, fmt.Errorf("discord: invalid proxy URL %q: %w", proxyStr, err)
		}
		if user, _ := opts["proxy_username"].(string); user != "" {
			pass, _ := opts["proxy_password"].(string)
			u.User = url.UserPassword(user, pass)
		}
		proxyU = u
	}

	base := &Platform{
		token:                      token,
		allowFrom:                  allowFrom,
		startOpts:                  maps.Clone(opts),
		permissionApprovers:        approvers,
		allowBots:                  allowBots,
		allowBotsFile:              newAllowBotsFile(allowBotsFilePath),
		testWebhookPeople:          testWebhookPeople,
		teamLead:                   teamLead,
		guildID:                    guildID,
		allowGuilds:                allowGuilds,
		dmDenyFrom:                 parseDMDenyFrom(opts),
		progressStyle:              progressStyle,
		progressStyleExplicit:      progressStyleExplicit,
		cardEntries:                cardEntries,
		cardLineLen:                cardLineLen,
		cardHideThinking:           cardHideThinking,
		auxChannels:                auxChannels,
		groupReplyAllGuilds:        groupReplyAllGuilds,
		groupReplyAllChannels:      groupReplyAllChannels,
		shareSessionInChannel:      shareSessionInChannel,
		readyCh:                    make(chan struct{}),
		threadIsolation:            threadIsolation,
		threadSessionPerUser:       threadIsolation && threadSessionPerUser,
		respondToAtEveryoneAndHere: respondToAtEveryoneAndHere,
		proxyURL:                   proxyU,
	}
	if on, _ := opts["ack_reaction"].(bool); on {
		base.acks = newAckReactions(opts)
	}
	base.meetingOn, _ = opts["meeting_assistant"].(bool)
	if base.meetingASRPython, _ = opts["meeting_asr_python"].(string); base.meetingASRPython == "" {
		base.meetingASRPython = defaultMeetingASRPython
	}
	base.meetingScreenToken, _ = opts["meeting_screen_token"].(string)
	if dir, _ := opts["cc_data_dir"].(string); dir != "" {
		base.meetingDataDir = dir
		base.workspaceShelves = workspaceShelfStoreFor(dir)
		project, _ := opts["cc_project"].(string)
		base.nextReceipts.dir = filepath.Join(dir, "discord_next_receipts")
		base.nextReceipts.project = project
		base.turnSent.load(filepath.Join(dir, "discord_turn_sent_"+project+".json"))
		base.cardViews.prefs = cardViewPrefsFor(dir) // shared by the bots of this data dir
		base.cardViews.store = cardSourceStoreFor(dir)
	}
	if progressStyle == "compact" || progressStyle == "card" {
		wrapped := &progressPlatform{Platform: base}
		base.self = wrapped
		return wrapped, nil
	}
	base.self = base
	return base, nil
}

func (p *Platform) Name() string { return "discord" }

// StartOptions returns a clone of the options this instance started with.
func (p *Platform) StartOptions() map[string]any { return maps.Clone(p.startOpts) }

func (p *Platform) selfPlatform() core.Platform {
	if p != nil && p.self != nil {
		return p.self
	}
	return p
}

func (p *Platform) dispatchMessage(msg *core.Message) {
	if p == nil || p.handler == nil {
		return
	}
	p.handler(p.selfPlatform(), msg)
}

func (p *progressPlatform) ProgressStyle() string {
	switch strings.ToLower(strings.TrimSpace(p.progressStyle)) {
	case "", "legacy":
		return "legacy"
	case "compact":
		return "compact"
	case "card":
		return "card"
	default:
		return "legacy"
	}
}

func (p *Platform) ProgressStyleExplicit() bool {
	return p != nil && p.progressStyleExplicit
}

func (p *progressPlatform) SupportsProgressCardPayload() bool {
	return p.ProgressStyle() == "card"
}

func (p *progressPlatform) ProgressCardEntries() int       { return p.cardEntries }
func (p *progressPlatform) ProgressCardLineLen() int       { return p.cardLineLen }
func (p *progressPlatform) ProgressCardHideThinking() bool { return p.cardHideThinking }

// intOpt reads a TOML integer option (int64 from the decoder; int in tests).
func intOpt(v any) int {
	switch n := v.(type) {
	case int64:
		return int(n)
	case int:
		return n
	case float64:
		return int(n)
	}
	return 0
}

func (p *Platform) isGroupReplyAllGuild(guildID string) bool {
	guilds, _ := p.replyAllLists()
	for _, g := range guilds {
		if g == "*" || g == guildID {
			return true
		}
	}
	return false
}

// replyAllHere: group_reply_all is on for this guild and, when group_reply_all_channels is
// set, the message is in one of those channels or in a thread under one (parentID).
func (p *Platform) replyAllHere(guildID, channelID, parentID string) bool {
	if !p.isGroupReplyAllGuild(guildID) {
		return false
	}
	_, channels := p.replyAllLists()
	if len(channels) == 0 {
		return true
	}
	for _, c := range channels {
		if c == channelID || (parentID != "" && c == parentID) {
			return true
		}
	}
	return false
}

// channelParent returns a thread's parent channel from the session state ("" if unknown).
func channelParent(s *discordgo.Session, channelID string) string {
	if s == nil || s.State == nil {
		return ""
	}
	if ch, err := s.State.Channel(channelID); err == nil && ch != nil {
		return ch.ParentID
	}
	return ""
}

func (p *Platform) makeSessionKey(channelID string, userID string) string {
	return buildSessionKey(channelID, userID, p.shareInChannel())
}

func rememberDedupID(store *sync.Map, id string) bool {
	if id == "" {
		return true
	}
	if _, loaded := store.LoadOrStore(id, struct{}{}); loaded {
		return false
	}
	time.AfterFunc(2*time.Minute, func() { store.Delete(id) })
	return true
}

func buildSessionKey(channelID string, userID string, shareSessionInChannel bool) string {
	return core.TeamSessionKey("discord", channelID, userID, shareSessionInChannel)
}

func (p *Platform) threadSessionKey(threadID, userID string) string {
	// Older shared sessions and scheduled jobs may have no member identity.
	return buildSessionKey(threadID, userID, !p.threadSessionPerUser || userID == "")
}

func (rc replyContext) targetChannelID() string {
	if rc.threadID != "" {
		return rc.threadID
	}
	return rc.channelID
}

func (rc replyContext) useThreadChannel() bool {
	return rc.threadID != "" && rc.threadID == rc.channelID
}

type discordThreadOps interface {
	ResolveChannel(channelID string) (*discordgo.Channel, error)
	StartThread(channelID, messageID, name string, archiveDuration int) (*discordgo.Channel, error)
	StartStandaloneThread(channelID, name string, typ discordgo.ChannelType, archiveDuration int) (*discordgo.Channel, error)
	JoinThread(threadID string) error
}

type sessionThreadOps struct {
	session *discordgo.Session
}

func (o sessionThreadOps) ResolveChannel(channelID string) (*discordgo.Channel, error) {
	if o.session == nil {
		return nil, fmt.Errorf("discord: session not initialized")
	}
	if ch, err := o.session.State.Channel(channelID); err == nil && ch != nil {
		return ch, nil
	}
	return o.session.Channel(channelID)
}

func (o sessionThreadOps) StartThread(channelID, messageID, name string, archiveDuration int) (*discordgo.Channel, error) {
	if o.session == nil {
		return nil, fmt.Errorf("discord: session not initialized")
	}
	return o.session.MessageThreadStart(channelID, messageID, name, archiveDuration)
}

func (o sessionThreadOps) StartStandaloneThread(channelID, name string, typ discordgo.ChannelType, archiveDuration int) (*discordgo.Channel, error) {
	if o.session == nil {
		return nil, fmt.Errorf("discord: session not initialized")
	}
	return o.session.ThreadStart(channelID, name, typ, archiveDuration)
}

func (o sessionThreadOps) JoinThread(threadID string) error {
	if o.session == nil {
		return fmt.Errorf("discord: session not initialized")
	}
	return o.session.ThreadJoin(threadID)
}

func isThreadChannelType(t discordgo.ChannelType) bool {
	switch t {
	case discordgo.ChannelTypeGuildNewsThread,
		discordgo.ChannelTypeGuildPublicThread,
		discordgo.ChannelTypeGuildPrivateThread:
		return true
	default:
		return false
	}
}

func truncateDiscordThreadName(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
}

func threadNameForMessage(m *discordgo.MessageCreate, botID string) string {
	name := stripDiscordMention(m.Content, botID)
	name = strings.Join(strings.Fields(strings.ReplaceAll(name, "\n", " ")), " ")
	if name == "" && m.Author != nil {
		name = "cc " + m.Author.Username
	}
	if name == "" {
		name = "cc session"
	}
	return truncateDiscordThreadName(name, 90)
}

func freshThreadName(title string) string {
	name := strings.Join(strings.Fields(strings.ReplaceAll(title, "\n", " ")), " ")
	if name == "" {
		name = "cc cron"
	}
	return truncateDiscordThreadName(name, 90)
}

func standaloneThreadType(parentType discordgo.ChannelType) (discordgo.ChannelType, bool) {
	switch parentType {
	case discordgo.ChannelTypeGuildText:
		return discordgo.ChannelTypeGuildPublicThread, true
	case discordgo.ChannelTypeGuildNews:
		return discordgo.ChannelTypeGuildNewsThread, true
	default:
		return 0, false
	}
}

func parseDiscordSessionKeyChannelID(sessionKey string) (string, error) {
	parts := strings.SplitN(sessionKey, ":", 3)
	if len(parts) < 2 || parts[0] != "discord" || parts[1] == "" {
		return "", fmt.Errorf("discord: invalid session key %q", sessionKey)
	}
	return parts[1], nil
}

func (p *Platform) threadOpsOrSession() discordThreadOps {
	if p.threadOps != nil {
		return p.threadOps
	}
	return sessionThreadOps{session: p.session}
}

// inThread reports whether channelID is a Discord thread. A failed lookup
// counts as not a thread.
func inThread(channelID string, ops discordThreadOps) bool {
	ch, err := ops.ResolveChannel(channelID)
	return err == nil && ch != nil && isThreadChannelType(ch.Type)
}

// An interaction addresses an existing conversation. Its workspace binding stays
// on the parent channel even when the member's history belongs to a thread.
func (p *Platform) interactionKeys(channelID, userID string) (sessionKey, channelKey string) {
	if !p.threadIsolation {
		return p.makeSessionKey(channelID, userID), ""
	}
	ch, err := p.threadOpsOrSession().ResolveChannel(channelID)
	if err != nil {
		slog.Warn("discord: resolve channel for interaction failed, falling back", "channel", channelID, "error", err)
		return p.unresolvedSessionKey(channelID, userID), channelID
	}
	if isThreadChannelType(ch.Type) {
		parentID := ch.ParentID
		if parentID == "" {
			parentID = channelID
		}
		return p.threadSessionKey(channelID, userID), parentID
	}
	return p.makeSessionKey(channelID, userID), channelID
}

// When Discord cannot identify the channel it may be a per-user thread.
func (p *Platform) unresolvedSessionKey(channelID, userID string) string {
	if p.threadSessionPerUser {
		return p.threadSessionKey(channelID, userID)
	}
	return p.makeSessionKey(channelID, userID)
}

// resolveThreadReplyContext routes a guild message into a Discord thread for
// thread_isolation mode and returns the per-thread session key, the reply
// context, and the parent channel ID.
//
// parentChannelID is the channel the thread lives under (or, for messages
// posted directly into an existing thread, the thread's ParentID). It is
// distinct from the thread itself: it's what callers should stamp onto
// Message.ChannelKey so multi-workspace auto-bind keys by channel name
// rather than thread name. Without this distinction, threads break the
// "channel name → workspace folder" convention because Discord threads
// have their own names that rarely match a workspace directory.
func (p *Platform) resolveThreadReplyContext(m *discordgo.MessageCreate) (string, replyContext, string, error) {
	ops := p.threadOpsOrSession()
	fallback := replyContext{channelID: m.ChannelID, messageID: m.ID}
	ch, err := ops.ResolveChannel(m.ChannelID)
	if err != nil {
		return p.unresolvedSessionKey(m.ChannelID, m.Author.ID), fallback, "", fmt.Errorf("resolve channel %s: %w", m.ChannelID, err)
	}
	parentID := m.ChannelID
	var threadID string
	switch {
	case isThreadChannelType(ch.Type):
		threadID = m.ChannelID
		if ch.ParentID != "" {
			parentID = ch.ParentID
		}
	case m.Thread != nil && m.Thread.ID != "":
		threadID = m.Thread.ID
	case m.Flags&discordgo.MessageFlagsHasThread != 0:
		threadID = m.ID
	default:
		thread, err := ops.StartThread(m.ChannelID, m.ID, threadNameForMessage(m, p.selfID()), 1440)
		if err != nil {
			return p.makeSessionKey(m.ChannelID, m.Author.ID), fallback, "", fmt.Errorf("start thread for message %s: %w", m.ID, err)
		}
		threadID = thread.ID
	}
	if err := ops.JoinThread(threadID); err != nil {
		slog.Debug("discord: join thread failed", "thread", threadID, "error", err)
	}
	rc := replyContext{channelID: threadID, messageID: m.ID, threadID: threadID}
	return p.threadSessionKey(threadID, m.Author.ID), rc, parentID, nil
}

func (p *Platform) resolveCronReplyTarget(sessionKey, title string) (string, replyContext, error) {
	ops := p.threadOpsOrSession()
	channelID, err := parseDiscordSessionKeyChannelID(sessionKey)
	if err != nil {
		return "", replyContext{}, err
	}

	ch, err := ops.ResolveChannel(channelID)
	if err != nil {
		return "", replyContext{}, fmt.Errorf("resolve channel %s: %w", channelID, err)
	}
	parentChannelID := channelID
	parentType := ch.Type
	if isThreadChannelType(ch.Type) {
		if ch.ParentID == "" {
			return "", replyContext{}, core.ErrNotSupported
		}
		parent, err := ops.ResolveChannel(ch.ParentID)
		if err != nil {
			return "", replyContext{}, fmt.Errorf("resolve parent channel %s: %w", ch.ParentID, err)
		}
		parentChannelID = ch.ParentID
		parentType = parent.Type
	}

	threadType, ok := standaloneThreadType(parentType)
	if !ok {
		return "", replyContext{}, core.ErrNotSupported
	}

	thread, err := ops.StartStandaloneThread(parentChannelID, freshThreadName(title), threadType, 1440)
	if err != nil {
		return "", replyContext{}, fmt.Errorf("start thread in channel %s: %w", parentChannelID, err)
	}
	if err := ops.JoinThread(thread.ID); err != nil {
		slog.Debug("discord: join fresh thread failed", "thread", thread.ID, "error", err)
	}

	rc := replyContext{channelID: thread.ID, threadID: thread.ID}
	_, userID, _ := strings.Cut(strings.TrimPrefix(sessionKey, "discord:"), ":")
	return p.threadSessionKey(thread.ID, userID), rc, nil
}

// RegisterCommands registers bot commands with Discord for the slash command menu.
func (p *Platform) RegisterCommands(commands []core.BotCommandInfo) error {
	// Wait for Ready event to ensure appID is populated
	select {
	case <-p.readyCh:
	case <-time.After(15 * time.Second):
		return fmt.Errorf("discord: timed out waiting for Ready event")
	}

	var cmds []*discordgo.ApplicationCommand
	for _, c := range commands {
		if len(c.Command) > 32 {
			slog.Warn("discord: command name > 32 skip " + c.Command)
			continue
		}
		desc := c.Description
		if runes := []rune(desc); len(runes) > 100 {
			desc = string(runes[:97]) + "..."
		}
		cmds = append(cmds, &discordgo.ApplicationCommand{
			Name:        c.Command,
			Description: desc,
			// A trick to be able to input any args
			Options: []*discordgo.ApplicationCommandOption{
				{
					Type:        discordgo.ApplicationCommandOptionString,
					Description: "optional args",
					Name:        "args",
					Required:    false,
				},
			},
		})
	}

	// Discord allows max 100 commands per bulk overwrite (guild or global).
	if len(cmds) > 100 {
		slog.Warn("discord: truncating commands to Discord limit of 100", "total", len(cmds), "dropped", len(cmds)-100)
		cmds = cmds[:100]
	}

	if len(cmds) == 0 {
		slog.Debug("discord: no commands to register")
		return nil
	}

	// Guild commands cannot appear in DMs. Keep instant guild registration,
	// then overwrite the global scope with BotDM-only commands so a guild
	// never sees a second copy. Without guild_id, one global set serves both.
	// With allow_guilds, commands go to each allowed server and the global set
	// is DM-only, so an instance never shows commands in servers it ignores.
	guilds := p.commandGuilds()
	scopes := append(append([]string{}, guilds...), "")
	var errs []error
	for _, guildID := range scopes {
		if guildID == "" {
			contexts := []discordgo.InteractionContextType{discordgo.InteractionContextBotDM}
			if len(guilds) == 0 {
				contexts = []discordgo.InteractionContextType{discordgo.InteractionContextGuild, discordgo.InteractionContextBotDM}
			}
			for _, cmd := range cmds {
				cmd.Contexts = &contexts
			}
		}
		registered, err := p.session.ApplicationCommandBulkOverwrite(p.selfAppID(), guildID, cmds)
		if err != nil {
			slog.Error("discord: failed to register slash commands — "+
				"make sure the bot was invited with BOTH 'bot' AND 'applications.commands' OAuth2 scopes. "+
				"Re-invite URL: "+core.DiscordInviteURL(p.selfAppID(), guildID),
				"error", err, "guild_id", guildID, "bot", p.selfID())
			// One server failing must not keep commands out of the others.
			errs = append(errs, fmt.Errorf("discord: register slash commands (guild_id=%q): %w", guildID, err))
			continue
		}
		slog.Info("discord: registered slash commands", "count", len(registered), "guild_id", guildID, "bot", p.selfID())
	}

	return errors.Join(errs...)
}

// SetLifecycleHandler registers a handler that will be notified when the
// Discord platform becomes ready or unavailable. Implementing this method
// also opts the platform into Engine.Start's AsyncRecoverablePlatform path,
// so a transient gateway error at startup no longer aborts the platform.
func (p *Platform) SetLifecycleHandler(h core.PlatformLifecycleHandler) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lifecycleHandler = h
}

// Start launches the gateway connection in the background. It returns nil as
// soon as the recovery loop is running; the caller should treat
// OnPlatformReady as the signal that the platform is actually usable.
//
// Before this change Start returned the first session.Open() error directly,
// which meant a transient proxy/network blip during cc-connect startup
// permanently took Discord offline until manual restart (release-gate
// 2026-06-14: "discord: open gateway: ... EOF" with no retry).
func (p *Platform) Start(handler core.MessageHandler) error {
	p.mu.Lock()
	if p.stopping {
		p.mu.Unlock()
		return fmt.Errorf("discord: platform stopped")
	}
	p.handler = handler
	ctx, cancel := context.WithCancel(context.Background())
	p.cancel = cancel
	p.mu.Unlock()

	if p.meetingOn {
		go p.prepareVoiceListener()
	}
	go p.connectLoop(ctx)
	return nil
}

// buildSession creates a fresh discordgo session with proxy + handlers wired up.
// It is called once per connect attempt so a session that failed mid-handshake
// is fully discarded before the next retry.
func (p *Platform) buildSession() (*discordgo.Session, error) {
	session, err := discordgo.New("Bot " + p.token)
	if err != nil {
		return nil, fmt.Errorf("discord: create session: %w", err)
	}
	if p.restTransport == nil {
		p.restTransport = newRESTTransport(p.proxyURL)
	}
	var base http.RoundTripper = &stallRetryTransport{base: p.restTransport}
	if p.proxyURL != nil {
		session.Dialer = &websocket.Dialer{Proxy: http.ProxyURL(p.proxyURL)}
		slog.Info("discord: using proxy", "proxy", p.proxyURL.Host)
	}
	session.Client = &http.Client{Transport: &silentTransport{base: base, isSilent: p.isSilentChannel, mentionUsers: p.workspaceMentionUsers}, Timeout: 60 * time.Second}

	session.Identify.Intents = discordgo.IntentsGuilds | discordgo.IntentsGuildMessages | discordgo.IntentsDirectMessages | discordgo.IntentMessageContent
	// maomao fork (#1061): platform events (events.go) — reactions and voice need two more
	// non-privileged intents; member join/leave needs the privileged one (members.go).
	session.Identify.Intents |= discordgo.IntentsGuildMessageReactions | discordgo.IntentsGuildVoiceStates
	p.addEventHandlers(session)
	if p.wantMembersIntent(session) {
		session.Identify.Intents |= discordgo.IntentsGuildMembers
		session.AddHandler(p.handleMemberAdd)
		session.AddHandler(p.handleMemberRemove)
	}

	session.AddHandler(func(s *discordgo.Session, r *discordgo.Ready) {
		p.setIdentity(r.User.ID, r.User.ID)
		p.botName = r.User.Username
		teamPlatforms.Store(r.User.ID, p) // maomao fork: lets linkTeamMentions find teammates
		go p.acks.clearStale(s)
		slog.Info("discord: connected", "bot", r.User.Username+"#"+r.User.Discriminator)
		// Signal readiness before guild role lookups so RegisterCommands
		// is not blocked by slow API calls when there are many guilds.
		select {
		case <-p.readyCh:
		default:
			close(p.readyCh)
		}
		for _, g := range r.Guilds {
			if g == nil || g.ID == "" || g.Unavailable {
				continue
			}
			p.cacheBotRoleIDForGuild(s, g.ID, g.Roles)
		}
	})

	session.AddHandler(func(s *discordgo.Session, g *discordgo.GuildCreate) {
		if g == nil || g.Guild == nil || g.ID == "" || g.Unavailable {
			return
		}
		p.cacheBotRoleIDForGuild(s, g.ID, g.Roles)
	})

	session.AddHandler(p.handleMessageCreate)
	session.AddHandler(p.handleMessageUpdate)

	session.AddHandler(func(s *discordgo.Session, i *discordgo.InteractionCreate) {
		p.handleInteraction(s, i)
	})

	return session, nil
}

// handleMessageCreate is the gateway message entrypoint.
func (p *Platform) handleMessageCreate(s *discordgo.Session, m *discordgo.MessageCreate) {
	p.handleIncoming(s, m, nil)
}

// handleMessageUpdate re-evaluates bot message edits so a preview or draft that
// acquires an explicit bot mention after creation is not dropped permanently.
func (p *Platform) handleMessageUpdate(s *discordgo.Session, u *discordgo.MessageUpdate) {
	if u == nil || u.Message == nil || u.Author == nil || u.ID == "" || u.ChannelID == "" {
		return
	}
	if !u.Author.Bot || u.Author.ID == p.selfID() || p.testWebhookPeople[u.WebhookID] {
		return
	}
	if u.Content == "" && len(u.Attachments) == 0 {
		return
	}
	ts := u.Timestamp
	if ts.IsZero() && u.EditedTimestamp != nil {
		ts = *u.EditedTimestamp
	}
	if !ts.IsZero() && core.IsOldMessage(ts) {
		return
	}
	p.processUpdatedBotMessage(s, u.Message)
}

func (p *Platform) processUpdatedBotMessage(s *discordgo.Session, m *discordgo.Message) {
	if !p.tryBeginBotMsg(m, true) {
		return
	}
	defer p.finishBotMsg(s, m.ID)

	cp := *m
	if cp.Timestamp.IsZero() {
		if cp.EditedTimestamp != nil {
			cp.Timestamp = *cp.EditedTimestamp
		} else {
			cp.Timestamp = time.Now()
		}
	}
	p.processIncomingMessage(s, &discordgo.MessageCreate{Message: &cp}, nil, true)
}

// handleIncoming runs a message through the gateway filters. With cu set (restart catch-up,
// missed_catchup.go) the message is posted before this process started: it is collected
// instead of dispatched, bot posts and side commands (meetings, task forum, /stop all) skip.
func (p *Platform) handleIncoming(s *discordgo.Session, m *discordgo.MessageCreate, cu *missedCollector) {
	// Deduplicate: Discord gateway may deliver the same event twice
	if !rememberDedupID(&p.seenMsgs, m.ID) {
		slog.Debug("discord: ignoring duplicate message", "msg_id", m.ID)
		return
	}
	p.processIncoming(s, m, cu)
}

func (p *Platform) processIncoming(s *discordgo.Session, m *discordgo.MessageCreate, cu *missedCollector) {
	p.processIncomingMessage(s, m, cu, false)
}

func (p *Platform) processIncomingMessage(s *discordgo.Session, m *discordgo.MessageCreate, cu *missedCollector, botClaimed bool) {

	if m.Author.ID == p.selfID() {
		return
	}
	policy := p.accessPolicy()
	if !p.guildAllowedIn(m.GuildID, policy.allowGuilds) {
		return
	}
	p.noteMeetingImages(m) // meeting.go: pictures posted during a meeting go into its minutes
	if dmDeniedIn(m.GuildID, m.Author.ID, policy.dmDenyFrom) {
		slog.Info("discord: DM skipped by dm_deny_from", "user", m.Author.ID, "msg_id", m.ID)
		return
	}
	notePersonNames(m)
	asTestPerson(m, p.testWebhookPeople)
	// maomao fork: other bots get through only if listed in allow_bots or allow_bots_file,
	// and only when they @ this bot (checked below), so bots can hand work to each other without loops.
	fromBot := m.Author.Bot
	if fromBot && !p.botAllowedIn(m.Author.ID, policy.allowBots) && !p.CanApprovePermission(m.Author.ID) {
		return
	}
	if cu != nil && fromBot {
		return
	}
	if cu == nil && core.IsOldMessage(m.Timestamp) {
		slog.Debug("discord: ignoring old message after restart", "timestamp", m.Timestamp)
		return
	}
	if fromBot {
		// maomao fork: before isBotNotice drops ✅ lines and ReferencedMessage is cleared.
		p.notePermitReceipt(m.Message)
		if cu == nil && !botClaimed {
			if !p.tryBeginBotMsg(m.Message, false) {
				return
			}
			defer p.finishBotMsg(s, m.ID)
		}
	}
	if !fromBot && !core.AllowList(policy.allowFrom, m.Author.ID) {
		slog.Debug("discord: message from unauthorized user", "user", m.Author.ID)
		return
	}

	// Check both user mentions and role mentions (Discord auto-creates a managed role
	// for each bot; users may @ the role instead of the user).
	botRoleID := p.botRoleIDForGuild(m.GuildID)
	if botRoleID == "" && m.GuildID != "" {
		p.cacheBotRoleIDForGuild(s, m.GuildID, nil)
		botRoleID = p.botRoleIDForGuild(m.GuildID)
	}

	// In guild channels, only respond when the bot is @mentioned (unless group_reply_all).
	if cu != nil && p.isTaskForumThread(s, m.GuildID, m.ChannelID) {
		return
	}
	if cu == nil && p.handleTaskForumReply(s, m, botRoleID) {
		return
	}

	mentioned := isDiscordBotMention(m, p.selfID(), botRoleID, p.respondToAtEveryoneAndHere)
	if !fromBot {
		var accept bool
		mentioned, accept = p.humanReplyRoute(m, botRoleID, mentioned)
		if !accept {
			return
		}
	}
	// A human's message in a private chat is marked Direct. Core decides whether it bypasses
	// the gate: only the owner's DMs do (see Engine.isDMOwner); other DMs are gated normally.
	direct := !fromBot && m.GuildID == ""
	rawBotContent := ""
	if fromBot {
		// Bot messages must be addressed by an explicit mention in their body. Discord may
		// include the replied-to author in m.Mentions, which would turn ordinary bot replies
		// into a relay loop. A teammate can address this bot by user or managed-role mention.
		mentioned = hasExplicitDiscordBotMention(m.Content, p.selfID(), botRoleID)
		if isBotNotice(m.Content) {
			return
		}
		rawBotContent = m.Content
		m.ReferencedMessage = nil // its quote is already in the channel history
	}
	if mentioned && cu == nil && p.handleMeetingCommand(s, m, botRoleID) {
		return
	}
	rawContent := m.Content
	approvalContent := strings.TrimSpace(stripDiscordMention(m.Content, p.selfID()))
	humanReply := !fromBot && m.GuildID != "" && m.Type == discordgo.MessageTypeReply
	m.Content = teamRoleMentions(m.Content, m.GuildID, p.selfID()) // maomao fork: <@&teammate role> → <@teammate>
	replyAll := false
	if m.GuildID != "" && p.isGroupReplyAllGuild(m.GuildID) {
		parent := ""
		if _, channels := p.replyAllLists(); len(channels) > 0 {
			parent = channelParent(s, m.ChannelID)
		}
		replyAll = p.replyAllHere(m.GuildID, m.ChannelID, parent)
	}
	if mentioned && replyAll {
		if humanReply {
			m.Content = labelSelfMention(m.Content, p.selfID(), botRoleID, p.botName)
		} else {
			m.Content = markSelfMention(m.Content, p.selfID(), botRoleID, p.botName)
		}
	}
	// "/stop all" from a user reaches every bot in the channel, mentioned or not.
	bareStop := !fromBot && isBareStop(m, mentioned, p.selfID())
	stopAll := !fromBot && (core.IsStopAllCommand(approvalContent) || bareStop)
	if cu != nil && stopAll {
		return // a stop sent while down has nothing to stop now
	}
	isLiveBotPreview := fromBot && isLivePreview(m.ID)
	if m.GuildID != "" && !replyAll && !stopAll {
		if !mentioned && !isLiveBotPreview {
			slog.Debug("discord: ignoring guild message without bot mention", "channel", m.ChannelID)
			return
		}
		if mentioned {
			if humanReply {
				// Keep "@name(你)" in a reply: stripped, the quote looked like the whole message and
				// the bot did not see it was called (2026-10-22, 彩虹猫 stayed silent).
				m.Content = labelSelfMention(m.Content, p.selfID(), botRoleID, p.botName)
			} else {
				m.Content = markSelfMention(m.Content, p.selfID(), botRoleID, p.botName)
			}
		}
		if m.MentionEveryone {
			m.Content = stripEveryoneHere(m.Content)
		}
	}

	slog.Debug("discord: message received", "user", m.Author.Username, "channel", m.ChannelID)

	sessionKey := p.makeSessionKey(m.ChannelID, m.Author.ID)
	rctx := replyContext{channelID: m.ChannelID, messageID: m.ID}
	// channelKey pins workspace binding to the parent channel even when
	// thread_isolation rewrites SessionKey to a thread ID. Without it,
	// effectiveChannelID() would extract the thread ID from SessionKey
	// and multi-workspace auto-bind would try to match `<base_dir>/<thread-name>`,
	// which never exists. Empty value falls back to SessionKey extraction
	// (the historical, non-isolated behavior).
	channelKey := ""
	needsThreadResolve := false
	if p.threadIsolation && m.GuildID != "" && stopAll && !mentioned && !inThread(m.ChannelID, p.threadOpsOrSession()) {
		// A stop for the whole parent channel: keep the channel session key. Thread
		// resolution would open a new thread titled after the stop word and stop nothing.
		channelKey = m.ChannelID
	} else if p.threadIsolation && m.GuildID != "" {
		if isLiveBotPreview && !mentioned && !replyAll {
			// Defer thread creation until flushBotBurst confirms the finalized preview mentions this bot.
			needsThreadResolve = true
		} else {
			var err error
			sessionKey, rctx, channelKey, err = p.resolveThreadReplyContext(m)
			if err != nil {
				slog.Warn("discord: thread isolation setup failed, falling back", "message", m.ID, "channel", m.ChannelID, "error", err)
			}
		}
	}

	rctx.msgChannelID = m.ChannelID // the person's message stays here even when replies go to a new thread (ack_reaction.go)

	// A bot may hand work to this bot by opening its message with our name instead of
	// a Discord mention. Classify that before recording the lead return context; the
	// later bot-message branch also marks it Mentioned, but by then this context is set.
	calledByName := fromBot && (replyAll || m.GuildID == "") && nameCalled(m.Content, p.botName, teamBotNames(p.selfID())...)
	rctx.lead = p.dispatchedBy(fromBot, mentioned || calledByName, m.Author.ID, m.Content)

	images, files, audio, missed := classifyAttachments(m.Attachments, downloadURL)
	m.Content = core.WithMissedAttachments(m.Content, missed...)

	bareMention := m.Content == "" && len(images) == 0 && len(files) == 0 && audio == nil && m.ReferencedMessage == nil
	if bareMention {
		if !mentioned || fromBot {
			return
		}
		// maomao fork: a bare @ means "look at what's going on" — keep it so the
		// turn starts and the channel backfill shows the context.
		m.Content = core.MentionOnlyPrompt
	}

	// Capture the human's addressee before adding quoted content (core addresseeOf decides).
	otherCalled := !fromBot && callsOther(m, p.selfID(), botRoleID)
	selfCalledByName := !fromBot && nameCalled(m.Content, p.botName, teamBotNames(p.selfID())...)

	// Keep the receipt's prose and attachments out of the new instruction.
	if cu == nil && !fromBot {
		rctx.next = p.nextCommandOrigin(m, rawContent, botRoleID, files, images)
		if src := rctx.next; src != nil && src.followup != "" {
			label := fmt.Sprintf("#%.8s", src.receipt.id)
			if src.receipt.revision > 0 {
				label += fmt.Sprintf(" v%d", src.receipt.revision)
			}
			m.ReferencedMessage = &discordgo.Message{
				ID: src.receipt.message, ChannelID: m.ChannelID, Author: m.ReferencedMessage.Author, Content: label,
			}
			m.Content = src.followup
		}
	}

	// Prepend the replied-to message's content and images so the agent has context.
	if m.ReferencedMessage != nil {
		m.Content, images = applyReferencedMessage(m.ReferencedMessage, m.Content, images, downloadURL)
	}

	if rctx.next != nil {
		rctx.next.text = strings.TrimSpace(m.Content)
	}
	msg := &core.Message{
		SessionKey: sessionKey, ChannelKey: channelKey, Platform: "discord",
		Reference: p.messageReference(m.ReferencedMessage),
		ChannelID: m.ChannelID,
		MessageID: m.ID,
		UserID:    m.Author.ID, UserName: m.Author.Username,
		Content: m.Content, Images: images, Files: files, Audio: audio, ReplyCtx: rctx,
		Mentioned: mentioned || selfCalledByName, FromBot: fromBot, Direct: direct,
		BackfillOnCall: bareMention && m.GuildID != "",
	}
	msg.PrivateRoom = !fromBot && p.privateRoom(s, m.GuildID, m.ChannelID, m.Author.ID)
	if ref := msg.Reference; ref != nil && ref.ChannelID == m.ChannelID && ref.ChannelID != "" && m.ReferencedMessage.Author != nil && m.ReferencedMessage.Author.ID != "" && m.ReferencedMessage.Author.ID == p.selfID() {
		guild := m.GuildID
		if guild == "" {
			guild = "@me"
		}
		ref.OwnMessageURL = "https://discord.com/channels/" + guild + "/" + ref.ChannelID + "/" + ref.ID
	}
	msg.AddressedOther = !msg.Mentioned && otherCalled
	msg.StopAll = bareStop && !msg.Mentioned && !msg.AddressedOther
	// Consume explicit approvals before bot labels, batching or the gate.
	if fromBot && strings.HasPrefix(approvalContent, "/permit") {
		if m.WebhookID == "" && mentioned && p.CanApprovePermission(m.Author.ID) {
			if key, decision, ok := parsePermissionDecision(approvalContent); ok {
				msg.Content, msg.PermissionApprovalID, msg.IsPermissionResponse = decision, key, true
				p.botBurstMu.Lock()
				if p.isStopping() {
					p.botBurstMu.Unlock()
					return
				}
				p.markBotMsgsDispatchedLocked([]string{msg.MessageID}, time.Now())
				p.botBurstMu.Unlock()
				p.dispatchMessage(msg)
			}
		}
		return
	}
	msg.ChatName, _ = p.ResolveChannelName(m.ChannelID)
	if fromBot {
		text := cleanBotText(m.Content, m.Mentions)
		text = preserveBotSelfMention(text, rawBotContent, mentioned, p.selfID(), botRoleID)
		if text == "" && len(images) == 0 && len(files) == 0 {
			return // e.g. a footer-only chunk of a long reply
		}
		// maomao fork: a teammate opening a line with this bot's name ("橘，…") counts like an @, so
		// chat between bots can go on. No hop/round cap (user 2026-10-18「去掉模型聊天限制，
		// 模型可以持续对话，没有限制」). A name mid-sentence does not (mentions.go nameCalled).
		// Turns that only confirm each other with no tool are held by core (bot_loop_pause.go).
		if replyAll || m.GuildID == "" {
			msg.Mentioned = msg.Mentioned || nameCalled(text, p.botName, teamBotNames(p.selfID())...)
		}
		prefix := "【" + discordDisplayName(m) + "】"
		msg.Content = prefix + text
		p.holdBotMessage(s, m, msg, botBurstMeta{
			prefix:             prefix,
			rawContent:         rawBotContent,
			guildID:            m.GuildID,
			botRoleID:          botRoleID,
			replyAll:           replyAll,
			authorID:           m.Author.ID,
			explicitMention:    mentioned,
			needsThreadResolve: needsThreadResolve,
		}, downloadURL)
		return
	}
	if cu != nil {
		cu.msgs = append(cu.msgs, msg)
		return
	}
	p.dispatchMessage(msg)
}

// connectLoop drives the Discord gateway connection with exponential-backoff
// retry. After session.Open() succeeds once, discordgo's own logic keeps the
// gateway alive (heartbeat + automatic reconnect on transient errors), so the
// loop blocks on ctx.Done() and tears the session down on shutdown.
func (p *Platform) connectLoop(ctx context.Context) {
	backoff := discordInitialReconnectBackoff
	attempt := 0

	for {
		if err := ctx.Err(); err != nil || p.isStopping() {
			return
		}

		attempt++
		session, err := p.buildSession()
		if err == nil {
			err = session.Open()
		}

		if err == nil {
			p.mu.Lock()
			p.session = session
			p.everConnected = true
			p.connectErr.Store("")
			handler := p.lifecycleHandler
			p.mu.Unlock()

			if attempt > 1 {
				slog.Info("discord: connected after retries", "attempts", attempt)
			}
			if handler != nil {
				handler.OnPlatformReady(p.selfPlatform())
			}
			p.reportMembersIntent()

			// Block until shutdown; discordgo manages reconnects internally.
			<-ctx.Done()
			_ = session.Close()
			return
		}

		// Best-effort cleanup of a half-opened session.
		if session != nil {
			_ = session.Close()
		}
		if isDisallowedIntents(err) && !p.membersDenied.Load() {
			// maomao fork (#1058): the members intent was asked for but is not allowed; connect
			// without it right away instead of staying offline.
			p.membersDenied.Store(true)
			slog.Warn("discord: Server Members Intent refused (4014); reconnecting without member events", "fix", p.membersIntentFixURL())
			continue
		}

		p.connectErr.Store(err.Error())
		slog.Warn("discord: connect attempt failed",
			"attempt", attempt,
			"backoff", backoff,
			"error", err,
		)
		p.mu.RLock()
		handler := p.lifecycleHandler
		p.mu.RUnlock()
		if handler != nil {
			handler.OnPlatformUnavailable(p.selfPlatform(), err)
		}

		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}

		if backoff < discordMaxReconnectBackoff {
			backoff *= 2
			if backoff > discordMaxReconnectBackoff {
				backoff = discordMaxReconnectBackoff
			}
		}
	}
}

func (p *Platform) isStopping() bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.stopping
}

// handleInteraction processes incoming Discord command and button interactions.
func (p *Platform) handleInteraction(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if !rememberDedupID(&p.seenInteractions, i.ID) {
		slog.Debug("discord: ignoring duplicate interaction", "interaction_id", i.ID, "type", i.Type)
		return
	}
	policy := p.accessPolicy()
	if !p.guildAllowedIn(i.GuildID, policy.allowGuilds) {
		return
	}

	userID, userName := "", ""
	if i.Member != nil && i.Member.User != nil {
		userID = i.Member.User.ID
		userName = i.Member.User.Username
	} else if i.User != nil {
		userID = i.User.ID
		userName = i.User.Username
	}

	if dmDeniedIn(i.GuildID, userID, policy.dmDenyFrom) {
		slog.Info("discord: DM interaction skipped by dm_deny_from", "user", userID)
		return
	}
	if !core.AllowList(policy.allowFrom, userID) {
		slog.Debug("discord: interaction from unauthorized user", "user", userID)
		_ = s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
			Type: discordgo.InteractionResponseChannelMessageWithSource,
			Data: &discordgo.InteractionResponseData{
				Content: "You are not authorized to use this bot.",
				Flags:   discordgo.MessageFlagsEphemeral,
			},
		})
		return
	}

	switch i.Type {
	case discordgo.InteractionMessageComponent:
		p.handleComponentInteraction(s, i, userID, userName)
		return
	case discordgo.InteractionApplicationCommand:
	default:
		return
	}

	var rctx any
	if err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseDeferredChannelMessageWithSource,
	}); err != nil {
		// Defer must usually happen within ~3s; if it fails (e.g. "Unknown interaction"),
		// aborting here drops the command entirely (#258). Fall back to normal channel
		// messages — sendInteraction already falls back similarly on edit failures.
		slog.Warn("discord: defer interaction failed, continuing with channel replies", "error", err)
		channelID := i.ChannelID
		var rc replyContext
		if ch, chErr := s.Channel(channelID); chErr != nil {
			slog.Debug("discord: channel lookup for slash fallback failed", "channel", channelID, "error", chErr)
			rc = replyContext{channelID: channelID}
		} else {
			rc = replyContextForDeferredInteractionFallback(ch, channelID)
		}
		rctx = rc
	} else {
		rctx = &interactionReplyCtx{
			interaction: i.Interaction,
			channelID:   i.ChannelID,
		}
	}

	data := i.ApplicationCommandData()
	cmdText := reconstructCommand(data)
	channelID := i.ChannelID

	slog.Debug("discord: slash command", "user", userName, "command", cmdText, "channel", channelID)

	sessionKey, channelKey := p.interactionKeys(channelID, userID)

	msg := &core.Message{
		SessionKey: sessionKey, ChannelKey: channelKey, Platform: "discord",
		MessageID: i.ID,
		ChannelID: i.ChannelID,
		UserID:    userID, UserName: userName,
		Content: cmdText, ReplyCtx: rctx, Direct: i.GuildID == "",
	}
	msg.ChatName, _ = p.ResolveChannelName(channelID)
	p.dispatchMessage(msg)
}

// replyContextForDeferredInteractionFallback builds a replyContext for slash commands
// when InteractionRespond(defer) failed. Thread channels must set threadID so
// sendChannelReply uses ChannelMessageSend instead of ChannelMessageSendReply with an empty ref.
func replyContextForDeferredInteractionFallback(ch *discordgo.Channel, channelID string) replyContext {
	if ch == nil {
		return replyContext{channelID: channelID}
	}
	switch ch.Type {
	case discordgo.ChannelTypeGuildPublicThread, discordgo.ChannelTypeGuildPrivateThread:
		return replyContext{channelID: channelID, threadID: channelID}
	default:
		return replyContext{channelID: channelID}
	}
}

// reconstructCommand converts a Discord interaction back to a text command string
// (e.g. "/config thinking_max_len 200") that the engine can parse.
func reconstructCommand(data discordgo.ApplicationCommandInteractionData) string {
	name := data.Name
	var parts []string
	parts = append(parts, "/"+name)
	for _, opt := range data.Options {
		switch opt.Type {
		case discordgo.ApplicationCommandOptionInteger:
			parts = append(parts, fmt.Sprintf("%d", opt.IntValue()))
		default:
			parts = append(parts, opt.StringValue())
		}
	}
	return strings.Join(parts, " ")
}

func (p *Platform) handleComponentInteraction(s *discordgo.Session, i *discordgo.InteractionCreate, userID, userName string) {
	data := i.MessageComponentData()
	if strings.HasPrefix(data.CustomID, "cc-goal:") {
		p.handleMilestoneConfirmation(s, i, userID, data.CustomID)
		return
	}
	if view, ok := parseCardViewCustomID(data.CustomID); ok {
		p.handleCardViewInteraction(s, i, view)
		return
	}
	if delta, ok := parseCardPageCustomID(data.CustomID); ok {
		p.handleCardPageInteraction(s, i, delta)
		return
	}
	command, isPermissionResponse, ok := discordComponentCommand(data.CustomID)
	if !ok {
		slog.Debug("discord: unknown component interaction", "custom_id", data.CustomID)
		return
	}

	origText := ""
	if i.Message != nil {
		origText = i.Message.Content
	}
	emptyComponents := []discordgo.MessageComponent{}
	if err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseUpdateMessage,
		Data: &discordgo.InteractionResponseData{
			Content:    origText + "\n\n> " + command,
			Components: emptyComponents,
		},
	}); err != nil {
		slog.Debug("discord: command component update failed", "error", err)
	}

	channelID := i.ChannelID
	sessionKey, channelKey := p.interactionKeys(channelID, userID)
	rc := replyContext{channelID: channelID}
	if i.Message != nil {
		rc.messageID = i.Message.ID
	}
	chatName, _ := p.ResolveChannelName(channelID)
	p.dispatchMessage(&core.Message{
		SessionKey:           sessionKey,
		ChannelKey:           channelKey,
		Platform:             "discord",
		MessageID:            i.ID,
		UserID:               userID,
		UserName:             userName,
		Content:              command,
		ChatName:             chatName,
		ReplyCtx:             rc,
		IsPermissionResponse: isPermissionResponse,
	})
}

func discordComponentCommand(customID string) (command string, isPermissionResponse bool, ok bool) {
	if command, found := strings.CutPrefix(customID, "cmd:"); found && command != "" {
		return command, false, true
	}
	if action, found := strings.CutPrefix(customID, "perm:"); found {
		switch action {
		case "allow", "deny":
			return action, true, true
		case "allow_all":
			return "allow all", true, true
		}
	}
	return "", false, false
}

func (p *Platform) Reply(ctx context.Context, rctx any, content string) error {
	if p.session == nil {
		return fmt.Errorf("discord session is not ready")
	}
	var event, stage string
	if ctx != nil {
		event, stage = core.NextDelivery(ctx)
	}
	// maomao fork: drop a /permit for a request another approver already decided; no error,
	// since an error here could surface as one more message (permit_dedupe.go).
	if p.decidedPermitIn(content) != "" {
		content = p.dropDecidedPermits(content)
		if event == "" && strings.TrimSpace(content) == "" {
			return nil
		}
	}
	if event != "" {
		rc, ok := rctx.(replyContext)
		if !ok || rc.next == nil || rc.next.platform != p || rc.notice || rc.messageID != event ||
			rc.msgChannelID == "" || rc.msgChannelID != rc.channelID || rc.targetChannelID() != rc.msgChannelID || strings.TrimSpace(content) == "" {
			return errors.New("discord: invalid Next reply")
		}
		if file := core.NextAttachment(ctx); file != nil {
			if stage != "final" {
				return errors.New("discord: attachment requires original final delivery")
			}
			// Keep the verified bytes and the verdict in a single send. Never
			// reconstruct an attachment from a path in model-generated text.
			parts := core.SplitMessageCodeFenceAware(content, maxDiscordLen-40)
			if len(parts) > 1 {
				content = parts[0] + "…（可直接问我完整结果）"
			}
			sent, err := p.session.ChannelMessageSendComplex(rc.channelID, &discordgo.MessageSend{
				Content: content, Reference: &discordgo.MessageReference{MessageID: event},
				AllowedMentions: &discordgo.MessageAllowedMentions{Parse: []discordgo.AllowedMentionType{}},
				Files:           []*discordgo.File{{Name: file.FileName, Reader: bytes.NewReader(file.Data)}},
			}, taskMessageOptions(ctx, rc.channelID, "next:"+event+":final")...)
			if err != nil {
				return err
			}
			if err := checkTaskReceipt(sent, rc.channelID); err != nil {
				return err
			}
			if len(sent.Attachments) != 1 || sent.Attachments[0] == nil || sent.Attachments[0].Size != len(file.Data) {
				return errors.New("discord: final attachment not confirmed")
			}
			p.rememberNextReceipt(ctx, rc, sent.ID)
			p.noteTurnSent(rc, sent)
			return nil
		}
		rc.nextKey = "next:" + event + "\x00" + stage + "\x00"
		return p.sendChannelReply(ctx, rc, content)
	}
	switch rc := rctx.(type) {
	case *interactionReplyCtx:
		return p.sendInteraction(ctx, rc, content)
	case replyContext:
		return p.sendChannelReply(ctx, rc, content)
	default:
		return fmt.Errorf("discord: invalid reply context type %T", rctx)
	}
}

// Send sends a new message (not a reply).
func (p *Platform) Send(ctx context.Context, rctx any, content string) error {
	if p.session == nil {
		return fmt.Errorf("discord session is not ready")
	}
	// maomao fork: refuse a /permit for a request another approver already decided, so the
	// sending agent (bothouse send) learns it and stops (permit_dedupe.go).
	if id := p.decidedPermitIn(content); id != "" {
		return errPermitDecided(id)
	}
	switch rc := rctx.(type) {
	case *interactionReplyCtx:
		return p.sendInteraction(ctx, rc, content)
	case replyContext:
		return p.sendChannel(ctx, rc, content)
	default:
		return fmt.Errorf("discord: invalid reply context type %T", rctx)
	}
}

// sendInteraction delivers a message through the Discord interaction response
// mechanism. The first call edits the deferred "thinking" response; subsequent
// calls create followup messages.
func (p *Platform) sendInteraction(ctx context.Context, ictx *interactionReplyCtx, content string) error {
	content = linkTeamMentions(content, p.selfID())
	chunks := core.SplitMessageCodeFenceAware(wrapTablesInCodeBlocks(content), maxDiscordLen)
	opts := discordReqOptions(ctx)
	for i, chunk := range chunks {
		first := ictx.takeFirst()
		mentions := p.interactionAllowedMentions(ctx, ictx.channelID, i == 0)

		var sent *discordgo.Message
		var err error
		if first {
			c := chunk
			sent, err = p.session.InteractionResponseEdit(ictx.interaction, &discordgo.WebhookEdit{Content: &c, AllowedMentions: mentions}, opts...)
		} else {
			sent, err = p.session.FollowupMessageCreate(ictx.interaction, true, &discordgo.WebhookParams{Content: chunk, AllowedMentions: mentions}, opts...)
		}

		if err != nil {
			slog.Warn("discord: interaction response failed, falling back to channel message", "error", err)
			sent, err = p.session.ChannelMessageSendComplex(ictx.channelID, &discordgo.MessageSend{
				Content:         chunk,
				AllowedMentions: mentions,
			}, opts...)
			if err != nil {
				return fmt.Errorf("discord: send fallback: %w", err)
			}
		}
		p.noteInteractionSent(ictx, sent)
	}
	return nil
}

// OwnerUserID is the first user ID in allow_from (the setup wizard writes the owner's ID into an
// empty one).
// The bridge mentions them for a task a bot or a timer set (core.PlatformOwner, #988).
func (p *Platform) OwnerUserID() string { return core.FirstAllowFrom(p.allowFromCSV()) }

func (p *Platform) sendChannelReply(ctx context.Context, rc replyContext, content string) error {
	rc = p.redirectNotice(rc) // maomao fork: cc-connect notices go to the log channel when there is one
	content = linkTeamMentions(content, p.selfID())
	content = p.returnToLead(rc, content)
	chunks := core.SplitMessageCodeFenceAware(wrapTablesInCodeBlocks(content), maxDiscordLen)
	opts := discordReqOptions(ctx)
	for i, chunk := range chunks {
		if rc.nextKey != "" {
			opts = taskMessageOptions(ctx, rc.msgChannelID, fmt.Sprintf("%s%d\x00%s", rc.nextKey, i, chunk))
		}
		var sent *discordgo.Message
		var err error
		if rc.useThreadChannel() || rc.messageID == "" {
			ch := rc.targetChannelID()
			sent, err = p.session.ChannelMessageSendComplex(ch, &discordgo.MessageSend{
				Content:         chunk,
				AllowedMentions: p.outboundAllowedMentions(ctx, ch, i == 0),
			}, opts...)
		} else {
			ref := &discordgo.MessageReference{MessageID: rc.messageID}
			sent, err = p.session.ChannelMessageSendComplex(rc.channelID, &discordgo.MessageSend{
				Content:         chunk,
				Reference:       ref,
				AllowedMentions: p.outboundAllowedMentions(ctx, rc.channelID, i == 0),
			}, opts...)
		}
		if err != nil {
			return fmt.Errorf("discord: send: %w", err)
		}
		if rc.nextKey != "" {
			if err := checkTaskReceipt(sent, rc.msgChannelID); err != nil {
				return err
			}
			p.rememberNextReceipt(ctx, rc, sent.ID)
		}
		p.noteTurnSent(rc, sent)
	}
	return nil
}

func (p *Platform) sendChannel(ctx context.Context, rc replyContext, content string) error {
	return p.sendChannelWithMentions(ctx, rc, content, true)
}

func (p *Platform) sendChannelWithMentions(ctx context.Context, rc replyContext, content string, allowHuman bool) error {
	rc = p.redirectNotice(rc) // maomao fork: cc-connect notices go to the log channel when there is one
	content = linkTeamMentions(content, p.selfID())
	content = p.returnToLead(rc, content)
	chunks := core.SplitMessageCodeFenceAware(wrapTablesInCodeBlocks(content), maxDiscordLen)
	opts := discordReqOptions(ctx)
	ch := rc.targetChannelID()
	for i, chunk := range chunks {
		sent, err := p.session.ChannelMessageSendComplex(ch, &discordgo.MessageSend{
			Content:         chunk,
			AllowedMentions: p.outboundAllowedMentions(ctx, ch, allowHuman && i == 0),
		}, opts...)
		if err != nil {
			return fmt.Errorf("discord: send: %w", err)
		}
		p.noteTurnSent(rc, sent)
	}
	return nil
}

// SendImage sends an image to the channel or interaction.
// Implements core.ImageSender.
func (p *Platform) SendImage(ctx context.Context, rctx any, img core.ImageAttachment) error {
	name := core.ASCIIFileName(img.FileName, 0, 0)
	if name == "" {
		name = "image.png"
	}

	newFile := func() *discordgo.File {
		return &discordgo.File{
			Name:        name,
			ContentType: img.MimeType,
			Reader:      bytes.NewReader(img.Data),
		}
	}

	switch rc := rctx.(type) {
	case *interactionReplyCtx:
		first := rc.takeFirst()

		var sent *discordgo.Message
		var err error
		if first {
			sent, err = p.session.InteractionResponseEdit(rc.interaction, &discordgo.WebhookEdit{
				Files: []*discordgo.File{newFile()},
			})
		} else {
			sent, err = p.session.FollowupMessageCreate(rc.interaction, true, &discordgo.WebhookParams{
				Files: []*discordgo.File{newFile()},
			})
		}
		if err != nil {
			slog.Warn("discord: interaction image failed, falling back to channel message", "error", err)
			sent, err = p.session.ChannelMessageSendComplex(rc.channelID, &discordgo.MessageSend{
				Files: []*discordgo.File{newFile()},
			})
			if err != nil {
				return fmt.Errorf("discord: send image fallback: %w", err)
			}
		}
		p.noteInteractionSent(rc, sent)
		return nil
	case replyContext:
		rc = p.redirectNotice(rc) // maomao fork: a notice's attachments go with it to the log channel
		sent, err := p.session.ChannelMessageSendComplex(rc.targetChannelID(), &discordgo.MessageSend{
			Files: []*discordgo.File{newFile()},
		})
		if err != nil {
			return fmt.Errorf("discord: send image: %w", err)
		}
		p.noteTurnSent(rc, sent)
		return nil
	default:
		return fmt.Errorf("discord: SendImage: invalid reply context type %T", rctx)
	}
}

func (p *Platform) SendFile(ctx context.Context, rctx any, file core.FileAttachment) error {
	name := core.ASCIIFileName(file.FileName, 0, 0)
	if name == "" {
		name = "attachment"
	}

	newFile := func() *discordgo.File {
		return &discordgo.File{
			Name:        name,
			ContentType: file.MimeType,
			Reader:      bytes.NewReader(file.Data),
		}
	}

	switch rc := rctx.(type) {
	case *interactionReplyCtx:
		first := rc.takeFirst()

		var sent *discordgo.Message
		var err error
		if first {
			sent, err = p.session.InteractionResponseEdit(rc.interaction, &discordgo.WebhookEdit{
				Files: []*discordgo.File{newFile()},
			})
		} else {
			sent, err = p.session.FollowupMessageCreate(rc.interaction, true, &discordgo.WebhookParams{
				Files: []*discordgo.File{newFile()},
			})
		}
		if err != nil {
			slog.Warn("discord: interaction file failed, falling back to channel message", "error", err)
			sent, err = p.session.ChannelMessageSendComplex(rc.channelID, &discordgo.MessageSend{
				Files: []*discordgo.File{newFile()},
			})
			if err != nil {
				return fmt.Errorf("discord: send file fallback: %w", err)
			}
		}
		p.noteInteractionSent(rc, sent)
		return nil
	case replyContext:
		rc = p.redirectNotice(rc) // maomao fork: a notice's attachments go with it to the log channel
		sent, err := p.session.ChannelMessageSendComplex(rc.targetChannelID(), &discordgo.MessageSend{
			Files: []*discordgo.File{newFile()},
		})
		if err != nil {
			return fmt.Errorf("discord: send file: %w", err)
		}
		p.noteTurnSent(rc, sent)
		return nil
	default:
		return fmt.Errorf("discord: SendFile: invalid reply context type %T", rctx)
	}
}

func buildDiscordActionRows(rows [][]core.ButtonOption) []discordgo.MessageComponent {
	components := make([]discordgo.MessageComponent, 0, len(rows))
	for _, row := range rows {
		if len(row) == 0 {
			continue
		}
		buttons := make([]discordgo.MessageComponent, 0, len(row))
		for idx, btn := range row {
			style := discordgo.SecondaryButton
			switch idx {
			case 0:
				style = discordgo.SuccessButton
			case 1:
				style = discordgo.DangerButton
			case 2:
				style = discordgo.PrimaryButton
			}
			buttons = append(buttons, discordgo.Button{
				Label:    btn.Text,
				Style:    style,
				CustomID: btn.Data,
			})
		}
		components = append(components, discordgo.ActionsRow{Components: buttons})
	}
	return components
}

// InlineButtonsAvailable implements core.InlineButtonAvailability: Discord renders message
// components for every client, so the buttons SendWithButtons is given always show.
func (p *Platform) InlineButtonsAvailable(any) bool { return true }

func (p *Platform) SendWithButtons(ctx context.Context, rctx any, content string, buttons [][]core.ButtonOption) error {
	if len(buttons) == 0 {
		return fmt.Errorf("discord: no buttons provided")
	}
	components := buildDiscordActionRows(buttons)
	if len(components) == 0 {
		return fmt.Errorf("discord: no buttons provided")
	}
	content = linkTeamMentions(content, p.selfID())

	switch rc := rctx.(type) {
	case *interactionReplyCtx:
		if err := p.sendInteraction(ctx, rc, content); err != nil {
			return err
		}
		// The content was already delivered above, so the followup carries only the
		// buttons (#2232): repeating the content shows it twice, and for long content
		// the oversized followup fails and the caller's plain-text fallback sends the
		// whole thing yet again. For the same reason a failed followup degrades to
		// "no buttons" instead of an error — the text is already on screen.
		sent, err := p.session.FollowupMessageCreate(rc.interaction, true, &discordgo.WebhookParams{
			Components:      components,
			AllowedMentions: p.interactionAllowedMentions(ctx, rc.channelID, false),
		}, discordReqOptions(ctx)...)
		if err != nil {
			slog.Warn("discord: button followup failed; content already sent, dropping buttons", "error", err)
			return nil
		}
		p.noteInteractionSent(rc, sent)
		return nil
	case replyContext:
		ch := rc.targetChannelID()
		sent, err := p.session.ChannelMessageSendComplex(ch, &discordgo.MessageSend{
			Content:         content,
			Components:      components,
			AllowedMentions: p.outboundAllowedMentions(ctx, ch, true),
		}, discordReqOptions(ctx)...)
		if err != nil {
			return fmt.Errorf("discord: send channel buttons: %w", err)
		}
		p.noteTurnSent(rc, sent)
		return nil
	default:
		return core.ErrNotSupported
	}
}

func (p *progressPlatform) ProgressUpdateInterval() time.Duration {
	return 2 * time.Second
}

var _ core.ImageSender = (*Platform)(nil)
var _ core.FileSender = (*Platform)(nil)
var _ core.InlineButtonSender = (*Platform)(nil)
var _ core.ProgressStyleProvider = (*progressPlatform)(nil)
var _ core.ProgressCardPayloadSupport = (*progressPlatform)(nil)
var _ core.ProgressUpdateThrottler = (*progressPlatform)(nil)

func (p *Platform) ReconstructReplyCtx(sessionKey string) (any, error) {
	// Shared and per-user keys both carry the Discord destination in parts[1].
	parts := strings.SplitN(sessionKey, ":", 3)
	if len(parts) < 2 || parts[0] != "discord" {
		return nil, fmt.Errorf("discord: invalid session key %q", sessionKey)
	}
	rc := replyContext{channelID: parts[1]}
	if len(parts) == 2 {
		rc.threadID = parts[1]
	}
	if len(parts) == 2 || p.threadSessionPerUser {
		if host := p.threadGoneHost(parts[1]); host != "" {
			// The thread a task came from was deleted or locked: its report goes to the thread's
			// text channel instead of failing (an archived thread reopens when the bot posts).
			slog.Warn("discord: thread deleted or locked; replying in its text channel", "thread", parts[1], "channel", host)
			return replyContext{channelID: host}, nil
		}
	}
	return rc, nil
}

// threadGoneHost is the recorded text channel of a thread that worked as a chat channel for
// workspaces, when that thread can no longer take a message (deleted or locked); "" otherwise.
func (p *Platform) threadGoneHost(threadID string) string {
	host := p.workspaceShelfStore().threadHost(threadID)
	if host == "" || p.session == nil {
		return ""
	}
	ch, err := p.session.Channel(threadID)
	if err != nil {
		var rest *discordgo.RESTError
		if errors.As(err, &rest) && rest.Response != nil && rest.Response.StatusCode == http.StatusNotFound {
			return host
		}
		return ""
	}
	if ch.ThreadMetadata != nil && ch.ThreadMetadata.Locked {
		return host
	}
	return ""
}

// OpenDM opens (or reuses: Discord returns the existing one) the private channel between this bot
// and userID, and returns the session key an incoming message in that channel would get, so a
// proactive DM and the user's reply share one session (maomao fork, `bothouse send --dm`).
func (p *Platform) OpenDM(userID string) (string, error) {
	if p.session == nil {
		return "", fmt.Errorf("discord: not connected")
	}
	ch, err := p.session.UserChannelCreate(userID)
	if err != nil {
		return "", fmt.Errorf("discord: open DM with %s: %w", userID, err)
	}
	if ch == nil || ch.ID == "" {
		return "", fmt.Errorf("discord: open DM with %s: empty channel", userID)
	}
	return p.makeSessionKey(ch.ID, userID), nil
}

var _ core.DirectMessageOpener = (*Platform)(nil)

// IsDMMember reports whether userID is in the guild of the channel fromSession talks in (`send --dm
// --to`, #1352). From a private chat (or no session) any guild the bot is in counts. One REST call per
// guild (GET guild member), which needs no privileged intent.
func (p *Platform) IsDMMember(fromSession, userID string) (bool, error) {
	if p.session == nil {
		return false, fmt.Errorf("discord: not connected")
	}
	if userID == "" {
		return false, nil
	}
	var guilds []string
	if parts := strings.SplitN(fromSession, ":", 3); len(parts) >= 2 && parts[0] == "discord" {
		ch, err := p.session.State.Channel(parts[1])
		if err != nil || ch == nil {
			ch, err = p.session.Channel(parts[1])
		}
		if err == nil && ch != nil && ch.GuildID != "" {
			guilds = []string{ch.GuildID}
		}
	}
	if len(guilds) == 0 && p.session.State != nil {
		p.session.State.RLock()
		for _, g := range p.session.State.Guilds {
			guilds = append(guilds, g.ID)
		}
		p.session.State.RUnlock()
	}
	var lastErr error
	for _, g := range guilds {
		m, err := p.session.GuildMember(g, userID)
		if err == nil && m != nil {
			return true, nil
		}
		var rest *discordgo.RESTError
		if errors.As(err, &rest) && rest.Response != nil && rest.Response.StatusCode == http.StatusNotFound {
			continue
		}
		lastErr = err
	}
	if lastErr != nil {
		return false, lastErr
	}
	return false, nil
}

var _ core.DMMemberChecker = (*Platform)(nil)

// IsDMRefused: Discord answers 50007 "Cannot send messages to this user" (HTTP 403, or 400 on opening
// the channel) when the person does not accept DMs from server members or has blocked the bot.
func (p *Platform) IsDMRefused(err error) bool {
	var rest *discordgo.RESTError
	if errors.As(err, &rest) && rest.Message != nil && rest.Message.Code == discordgo.ErrCodeCannotSendMessagesToThisUser {
		return true
	}
	return err != nil && strings.Contains(err.Error(), `"code": 50007`)
}

// OpenPrivateThread opens a private thread in fromSession's guild channel (the parent channel when
// fromSession is itself a thread), adds userID and returns the thread's session key. Only that person and
// people with Manage Threads see it — the fallback for a refused `send --dm` (#1352).
func (p *Platform) OpenPrivateThread(fromSession, userID, name string) (string, error) {
	if p.session == nil {
		return "", fmt.Errorf("discord: not connected")
	}
	parts := strings.SplitN(fromSession, ":", 3)
	if len(parts) < 2 || parts[0] != "discord" {
		return "", fmt.Errorf("the conversation is not a Discord channel")
	}
	ch, err := p.session.State.Channel(parts[1])
	if err != nil || ch == nil {
		ch, err = p.session.Channel(parts[1])
	}
	if err != nil || ch == nil {
		return "", fmt.Errorf("discord: look up channel %s: %v", parts[1], err)
	}
	if ch.GuildID == "" {
		return "", fmt.Errorf("the conversation is a private chat, not a server channel")
	}
	if ch.IsThread() && ch.ParentID != "" {
		ch = &discordgo.Channel{ID: ch.ParentID, GuildID: ch.GuildID}
	}
	th, err := p.session.ThreadStartComplex(ch.ID, &discordgo.ThreadStart{
		Name: name, Type: discordgo.ChannelTypeGuildPrivateThread, AutoArchiveDuration: 1440, Invitable: false,
	})
	if err != nil {
		return "", fmt.Errorf("discord: open private thread (the bot needs Create Private Threads here): %w", err)
	}
	if err := p.session.ThreadMemberAdd(th.ID, userID); err != nil {
		_, _ = p.session.ChannelDelete(th.ID)
		return "", fmt.Errorf("discord: add %s to private thread: %w", userID, err)
	}
	return p.threadSessionKey(th.ID, userID), nil
}

var _ core.DMRefusalDetector = (*Platform)(nil)
var _ core.PrivateThreadOpener = (*Platform)(nil)

func (p *Platform) ResolveCronReplyTarget(sessionKey string, title string) (string, any, error) {
	if !p.threadIsolation {
		return "", nil, core.ErrNotSupported
	}
	resolvedSessionKey, rc, err := p.resolveCronReplyTarget(sessionKey, title)
	if err != nil {
		return "", nil, err
	}
	return resolvedSessionKey, rc, nil
}

// discordPreviewHandle stores the IDs needed to edit or delete a preview message.
type discordPreviewHandle struct {
	channelID string
	messageID string
	origin    string // maomao fork: the turn's own channel (before the log-channel redirect), groups its cards (card_view.go)
}

// SendPreviewStart sends a new message and returns a handle for subsequent edits.
func (p *Platform) SendPreviewStart(ctx context.Context, rctx any, content string) (any, error) {
	var channelID string
	switch rc := rctx.(type) {
	case replyContext:
		channelID = rc.targetChannelID()
	case *interactionReplyCtx:
		channelID = rc.channelID
	default:
		return nil, fmt.Errorf("discord: invalid reply context type %T", rctx)
	}
	// maomao fork: the progress card and the sub-agent table go to the log channel
	// when the target channel has one; the handle keeps that channel, so the
	// edits and the delete follow it (see aux_channels.go).
	origin := channelID
	channelID = p.previewChannelFor(channelID, content)

	// A new progress card starts a new turn in the channel's last chosen view
	// (default 简略); a table joins the newest turn of its origin channel.
	view := p.cardViews.startMode(origin)
	if _, isTable := core.ParseSubTaskTablePayload(content); isTable {
		view = p.cardViews.turnMode(origin)
	}
	msg := buildDiscordPreviewMessageView(content, view)
	if p.humanMentionGateEnabled() {
		msg.AllowedMentions = noMentions()
	}
	sent, err := p.session.ChannelMessageSendComplex(channelID, msg)
	if err != nil {
		return nil, fmt.Errorf("discord: send preview: %w", err)
	}
	switch rc := rctx.(type) {
	case replyContext:
		p.noteTurnSent(rc, sent)
	case *interactionReplyCtx:
		p.noteInteractionSent(rc, sent)
	}
	p.rememberPreview(origin, channelID, sent.ID, content)
	p.markLivePreview(sent.ID)
	return &discordPreviewHandle{channelID: channelID, messageID: sent.ID, origin: origin}, nil
}

// UpdateMessage edits an existing message identified by previewHandle.
func (p *Platform) UpdateMessage(ctx context.Context, previewHandle any, content string) error {
	h, ok := previewHandle.(*discordPreviewHandle)
	if !ok {
		return fmt.Errorf("discord: invalid preview handle type %T", previewHandle)
	}
	p.rememberPreview(h.origin, h.channelID, h.messageID, content)
	edit := buildDiscordPreviewEditViewPage(h.channelID, h.messageID, content, p.cardViews.mode(h.messageID), p.cardViews.page(h.messageID))
	if p.humanMentionGateEnabled() {
		edit.AllowedMentions = noMentions()
	}
	_, err := p.session.ChannelMessageEditComplex(edit)
	if err != nil {
		return fmt.Errorf("discord: edit message: %w", err)
	}
	touchLivePreview(h.messageID)
	return nil
}

// rememberPreview files a progress card or sub-agent table under its turn and
// keeps its renderer for the 细节/简略 buttons (card_view.go).
func (p *Platform) rememberPreview(origin, channelID, messageID, content string) {
	if render, ok := progressCardRender(content); ok {
		p.cardViews.lead(origin, channelID, messageID)
		p.cardViews.remember(messageID, render)
		return
	}
	if render, ok := subTaskTableRender(content); ok {
		p.cardViews.join(origin, channelID, messageID)
		p.cardViews.remember(messageID, render)
	}
}

// DeletePreviewMessage removes the preview message so the final response can
// be sent as a fresh message (avoids notification confusion).
func (p *Platform) DeletePreviewMessage(ctx context.Context, previewHandle any) error {
	h, ok := previewHandle.(*discordPreviewHandle)
	if !ok {
		return fmt.Errorf("discord: invalid preview handle type %T", previewHandle)
	}
	if err := p.session.ChannelMessageDelete(h.channelID, h.messageID); err != nil {
		return err
	}
	p.cardViews.forget(h.messageID)
	clearLivePreview(h.messageID)
	return nil
}

// StartTyping sends a typing indicator and repeats every 8 seconds
// (Discord typing status lasts ~10s) until the returned stop function is called.
func (p *Platform) StartTyping(ctx context.Context, rctx any) (stop func()) {
	rc, ok := rctx.(replyContext)
	if !ok {
		return func() {}
	}
	channelID := rc.channelID
	if rc.targetChannelID() != "" {
		channelID = rc.targetChannelID()
	}
	if channelID == "" {
		return func() {}
	}

	// maomao fork: Stop() nils p.session; a turn draining during shutdown
	// used to panic here (2026-10-12 11:22).
	p.mu.Lock()
	session := p.session
	p.mu.Unlock()
	if session == nil {
		return func() {}
	}
	_ = session.ChannelTyping(channelID)

	done := make(chan struct{})
	go func() {
		ticker := time.NewTicker(8 * time.Second)
		defer ticker.Stop()
		limit := time.NewTimer(maxTypingDuration)
		defer limit.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-limit.C:
				// maomao fork: a hung turn must not show "typing" forever.
				slog.Warn("discord: typing indicator hit max duration, stopping", "channel", channelID, "max", maxTypingDuration)
				return
			case <-ticker.C:
				_ = session.ChannelTyping(channelID)
			}
		}
	}()

	var once sync.Once
	return func() { once.Do(func() { close(done) }) }
}

// maxTypingDuration caps how long one turn keeps the typing indicator alive.
var maxTypingDuration = 30 * time.Minute

// ChannelHistory implements core.ChannelHistoryReader (maomao fork, channel backfill).
func (p *Platform) ChannelHistory(channelID, beforeID string, limit int) ([]core.ChannelHistoryMessage, error) {
	s := p.session
	if s == nil {
		return nil, fmt.Errorf("discord: channel history: not connected")
	}
	msgs, err := s.ChannelMessages(channelID, limit, beforeID, "", "")
	if err != nil {
		return nil, fmt.Errorf("discord: channel history: %w", err)
	}
	out := make([]core.ChannelHistoryMessage, 0, len(msgs))
	for i := len(msgs) - 1; i >= 0; i-- { // API returns newest first
		m := msgs[i]
		if m.Author == nil {
			continue
		}
		text := m.ContentWithMentionsReplaced()
		if m.ReferencedMessage != nil && m.ReferencedMessage.Author != nil {
			q := []rune(m.ReferencedMessage.Content)
			if len(q) > 40 {
				q = append(q[:40], '…')
			}
			text = "[回复 " + m.ReferencedMessage.Author.Username + "：" + string(q) + "] " + text
		}
		if text == "" && len(m.Attachments) == 0 && len(m.Embeds) > 0 {
			continue // progress cards and other embeds-only notices
		}
		if m.Type == discordgo.MessageTypeChannelPinnedMessage {
			continue // maomao fork: "pinned a message" notice (channel task board)
		}
		out = append(out, core.ChannelHistoryMessage{
			ID: m.ID, Author: m.Author.Username, AuthorID: m.Author.ID, IsBot: m.Author.Bot,
			IsSelf: m.Author.ID == p.selfID(), ReplyToSelf: m.ReferencedMessage != nil && m.ReferencedMessage.Author != nil && m.ReferencedMessage.Author.ID == p.selfID(), FromTurn: p.turnSent.has(m.ID), Content: text, Time: m.Timestamp,
			Attachments: historyAttachments(m.Attachments), MentionIDs: mentionIDs(m.Content, m.Mentions),
		})
	}
	return out, nil
}

// mentionIDs: the user ids a post @-ed in its own text (ContentWithMentionsReplaced drops the raw
// <@id>). Discord also lists the author of the message replied to (a reply pings by default);
// that one is left out unless the text names them too (PR #377 review: a reply is not a new @).
func mentionIDs(content string, users []*discordgo.User) []string {
	var out []string
	for _, u := range users {
		if u != nil && u.ID != "" && (strings.Contains(content, "<@"+u.ID+">") || strings.Contains(content, "<@!"+u.ID+">")) {
			out = append(out, u.ID)
		}
	}
	return out
}

// historyAttachments lists a post's attachments for channel backfill (maomao fork); core
// downloads only those of the posts it shows (2026-10-17: history used to say only
// "（附了 N 个图片/文件）", so a bot never saw photos posted before it was @-ed).
func historyAttachments(atts []*discordgo.MessageAttachment) []core.ChannelHistoryAttachment {
	var out []core.ChannelHistoryAttachment
	for _, a := range atts {
		if a == nil {
			continue
		}
		out = append(out, core.ChannelHistoryAttachment{
			URL: a.URL, FileName: a.Filename, ContentType: a.ContentType, Width: a.Width, Height: a.Height, Size: a.Size,
		})
	}
	return out
}

func (p *Platform) ResolveChannelName(channelID string) (string, error) {
	if cached, ok := p.channelNameCache.Load(channelID); ok {
		return cached.(string), nil
	}
	session := p.boardSession()
	if session == nil {
		return channelID, fmt.Errorf("discord: resolve channel name: not connected: %w", core.ErrPlatformNotReady)
	}
	ch, err := session.Channel(channelID)
	if err != nil {
		slog.Debug("discord: resolve channel name failed", "channel", channelID, "error", err)
		return channelID, err
	}
	name := ch.Name
	slog.Debug("discord: resolve channel name", "channel", channelID, "name", ch.Name)
	if name == "" {
		return channelID, nil
	}
	p.channelNameCache.Store(channelID, name)
	return name, nil
}

// ChannelURL: https://discord.com/channels/<guild>/<channel>, "" when the channel is not found
// (core.ChannelURLResolver, the global tasks page's link back to a board row's channel).
func (p *Platform) ChannelURL(channelID string) string {
	if channelID == "" || p.session == nil {
		return ""
	}
	var guild string
	if p.session.State != nil {
		if ch, err := p.session.State.Channel(channelID); err == nil && ch != nil {
			guild = ch.GuildID
		}
	}
	if guild == "" {
		ch, err := p.session.Channel(channelID)
		if err != nil || ch == nil {
			return ""
		}
		guild = ch.GuildID
	}
	if guild == "" {
		guild = "@me"
	}
	return "https://discord.com/channels/" + guild + "/" + channelID
}

func (p *Platform) Stop() error {
	p.mu.Lock()
	p.stopping = true
	cancel := p.cancel
	session := p.session
	p.cancel = nil
	p.session = nil
	p.mu.Unlock()

	p.stopBotBursts()
	p.clearOwnedLivePreviews()
	p.stopMeetings()
	if cancel != nil {
		cancel()
	}
	if session != nil {
		return session.Close()
	}
	return nil
}

// stripDiscordMention removes <@botID> and <@!botID> (nick mention) from text.
func stripDiscordMention(text, botID string) string {
	return stripDiscordMentionWithRole(text, botID, "")
}

func stripDiscordMentionWithRole(text, botID string, botRoleID string) string {
	text = strings.ReplaceAll(text, "<@!"+botID+">", "")
	text = strings.ReplaceAll(text, "<@"+botID+">", "")
	if botRoleID != "" {
		text = strings.ReplaceAll(text, "<@&"+botRoleID+">", "")
	}
	return strings.TrimSpace(text)
}

// stripEveryoneHere removes @everyone and @here from text.
func stripEveryoneHere(text string) string {
	text = strings.ReplaceAll(text, "@everyone", "")
	text = strings.ReplaceAll(text, "@here", "")
	return strings.TrimSpace(text)
}

// isDiscordBotMention checks if the message mentions the bot by user ID or managed role ID.
func isDiscordBotMention(m *discordgo.MessageCreate, botID string, botRoleID string, respondToAtEveryoneAndHere bool) bool {
	if respondToAtEveryoneAndHere && m.MentionEveryone {
		return true
	}
	// Discord lists a mention written in code too; one that appears only in code is an
	// example, not a call (#2099).
	plain := core.StripCode(m.Content)
	inCodeOnly := func(tokens ...string) bool {
		for _, t := range tokens {
			if strings.Contains(plain, t) {
				return false
			}
		}
		for _, t := range tokens {
			if strings.Contains(m.Content, t) {
				return true
			}
		}
		return false
	}
	userCode := inCodeOnly("<@"+botID+">", "<@!"+botID+">")
	for _, u := range m.Mentions {
		if u != nil && u.ID == botID && !userCode {
			return true
		}
	}
	if strings.Contains(plain, "<@"+botID+">") || strings.Contains(plain, "<@!"+botID+">") {
		return true
	}
	roleCode := botRoleID != "" && inCodeOnly("<@&"+botRoleID+">")
	for _, roleID := range m.MentionRoles {
		if roleID == botRoleID && roleID != "" && !roleCode {
			return true
		}
	}
	return botRoleID != "" && strings.Contains(plain, "<@&"+botRoleID+">")
}

func hasExplicitDiscordBotMention(content string, botID string, botRoleID string) bool {
	content = core.StripCode(content) // a mention in code is an example (#2099)
	if strings.Contains(content, "<@"+botID+">") || strings.Contains(content, "<@!"+botID+">") {
		return true
	}
	return botRoleID != "" && strings.Contains(content, "<@&"+botRoleID+">")
}

func (p *Platform) botRoleIDForGuild(guildID string) string {
	if guildID == "" {
		return ""
	}
	v, ok := p.botRoleIDs.Load(guildID)
	if !ok {
		return ""
	}
	roleID, _ := v.(string)
	return roleID
}

func (p *Platform) cacheBotRoleIDForGuild(s *discordgo.Session, guildID string, guildRoles []*discordgo.Role) {
	if s == nil || guildID == "" || p.selfID() == "" {
		return
	}
	roleID, err := p.resolveBotRoleIDForGuild(s, guildID, guildRoles)
	if err != nil {
		slog.Debug("discord: resolve bot managed role failed", "guild", guildID, "error", err)
		return
	}
	if roleID == "" {
		return
	}
	p.botRoleIDs.Store(guildID, roleID)
}

func (p *Platform) resolveBotRoleIDForGuild(s *discordgo.Session, guildID string, guildRoles []*discordgo.Role) (string, error) {
	member, err := s.GuildMember(guildID, p.selfID())
	if err != nil {
		return "", fmt.Errorf("fetch bot member: %w", err)
	}
	if member == nil || len(member.Roles) == 0 {
		return "", nil
	}

	memberRoleSet := make(map[string]struct{}, len(member.Roles))
	for _, roleID := range member.Roles {
		memberRoleSet[roleID] = struct{}{}
	}

	roles := guildRoles
	if len(roles) == 0 {
		roles, err = s.GuildRoles(guildID)
		if err != nil {
			return "", fmt.Errorf("fetch guild roles: %w", err)
		}
	}

	for _, role := range roles {
		if role == nil {
			continue
		}
		if _, ok := memberRoleSet[role.ID]; !ok {
			continue
		}
		if role.Managed {
			return role.ID, nil
		}
	}
	return "", nil
}

// classifyAttachments downloads and sorts Discord message attachments into
// images, files, and a single voice/audio attachment based on ContentType.
// Attachments whose ContentType is empty fall back to width/height for
// image detection; anything unrecognized is treated as a generic file so
// PDFs, documents, archives, etc. are not silently dropped. If multiple
// audio attachments appear only the last successful one is kept.
// missed names the attachments that could not be fetched (core.WithMissedAttachments).
func classifyAttachments(atts []*discordgo.MessageAttachment, download func(string) ([]byte, error)) (images []core.ImageAttachment, files []core.FileAttachment, audio *core.AudioAttachment, missed []string) {
	miss := func(att *discordgo.MessageAttachment, err error) {
		name := att.Filename
		if errors.Is(err, core.ErrDownloadTooLarge) {
			name += "（超过 50 MiB）"
		}
		missed = append(missed, name)
	}
	for _, att := range atts {
		if att == nil {
			continue
		}
		ct := strings.ToLower(att.ContentType)
		switch {
		case strings.HasPrefix(ct, "audio/"):
			data, err := download(att.URL)
			if err != nil {
				slog.Error("discord: download audio failed", "url", att.URL, "error", err)
				miss(att, err)
				continue
			}
			format := "ogg"
			if parts := strings.SplitN(ct, "/", 2); len(parts) == 2 {
				format = parts[1]
			}
			audio = &core.AudioAttachment{MimeType: ct, Data: data, Format: format}
		case strings.HasPrefix(ct, "image/"), ct == "" && att.Width > 0 && att.Height > 0:
			data, err := download(att.URL)
			if err != nil {
				slog.Error("discord: download image failed", "url", att.URL, "file_name", att.Filename, "error", err)
				miss(att, err)
				continue
			}
			images = append(images, core.ImageAttachment{MimeType: att.ContentType, Data: data, FileName: att.Filename})
		default:
			data, err := download(att.URL)
			if err != nil {
				slog.Error("discord: download file failed", "url", att.URL, "file_name", att.Filename, "error", err)
				miss(att, err)
				continue
			}
			files = append(files, core.FileAttachment{MimeType: att.ContentType, Data: data, FileName: att.Filename})
		}
	}
	return images, files, audio, missed
}

const maxDownloadBytes = 50 << 20 // 50 MiB

func downloadURL(u string) ([]byte, error) {
	data, err := core.Download(u, maxDownloadBytes)
	if err != nil {
		// A cut-off file is not the file: a body over the limit is refused, not truncated.
		return nil, fmt.Errorf("download %s: %w", u, err)
	}
	return data, nil
}

// applyReferencedMessage prepends the replied-to message's author and content
// to content and prepends any images from the referenced message's attachments.
// Image attachments (width > 0) are downloaded via download and prepended so the
// agent sees them before the current message's own images.
func applyReferencedMessage(ref *discordgo.Message, content string, images []core.ImageAttachment, download func(string) ([]byte, error)) (string, []core.ImageAttachment) {
	author := ""
	if ref.Author != nil {
		author = ref.Author.Username
	}
	content = "[replying to " + author + ": " + ref.Content + "]\n" + content
	for _, att := range ref.Attachments {
		if att.Width > 0 && att.Height > 0 {
			data, err := download(att.URL)
			if err != nil {
				slog.Error("discord: download referenced attachment failed", "url", att.URL, "error", err)
				continue
			}
			images = append([]core.ImageAttachment{{
				MimeType: att.ContentType, Data: data, FileName: att.Filename,
			}}, images...)
		}
	}
	return content, images
}

// recentHumanImages returns images attached by non-bot users to the last few messages before
// m in the same channel, posted within the last 10 minutes (maomao fork, bot handoff).
func recentHumanImages(s *discordgo.Session, m *discordgo.MessageCreate, download func(string) ([]byte, error)) []core.ImageAttachment {
	msgs, err := s.ChannelMessages(m.ChannelID, 10, m.ID, "", "")
	if err != nil {
		slog.Warn("discord: fetch recent messages for handoff failed", "channel", m.ChannelID, "error", err)
		return nil
	}
	var images []core.ImageAttachment
	for _, old := range msgs { // newest first
		if old.Author == nil || old.Author.Bot || time.Since(old.Timestamp) > 10*time.Minute {
			continue
		}
		imgs, _, _, _ := classifyAttachments(old.Attachments, download)
		images = append(imgs, images...)
		if len(images) >= 4 {
			break
		}
	}
	return images
}

type livePreviewEntry struct {
	owner     *Platform
	startedAt time.Time
	touchedAt time.Time
}

// livePreviews tracks active SendPreviewStart message IDs across same-process bots
// until DeletePreviewMessage removes them, Stop clears them, or the idle grace expires.
var (
	livePreviewMu sync.Mutex
	livePreviews  = map[string]livePreviewEntry{} // messageID string → livePreviewEntry
)

var (
	// source: derived from 10x DefaultStreamPreviewCfg().IntervalMs (1500ms) so active streaming stays protected without wedging frozen segments.
	livePreviewIdleGrace = 15 * time.Second
	// source: upper ceiling above normal generation turns so orphaned previews cannot hold a burst forever.
	livePreviewMaxHold = 3 * time.Minute
	// source: mirrors botBurstWindow (4s) while allowing focused tests to speed up burst timers.
	botBurstWait = botBurstWindow
	// source: exceeds livePreviewMaxHold (3m) and seenMsgs (2m) so edits to already-dispatched bot messages are not re-dispatched.
	dispatchedBotMsgTTL = 10 * time.Minute
)

func isLivePreviewActive(e livePreviewEntry, now time.Time) bool {
	return now.Sub(e.touchedAt) < livePreviewIdleGrace && now.Sub(e.startedAt) < livePreviewMaxHold
}

func sweepExpiredLivePreviewsLocked(now time.Time) {
	for id, e := range livePreviews {
		if !isLivePreviewActive(e, now) {
			delete(livePreviews, id)
		}
	}
}

func (p *Platform) markLivePreview(id string) {
	if id == "" {
		return
	}
	now := time.Now()
	livePreviewMu.Lock()
	defer livePreviewMu.Unlock()
	sweepExpiredLivePreviewsLocked(now)
	livePreviews[id] = livePreviewEntry{owner: p, startedAt: now, touchedAt: now}
}

func touchLivePreview(id string) {
	if id == "" {
		return
	}
	now := time.Now()
	livePreviewMu.Lock()
	defer livePreviewMu.Unlock()
	e, ok := livePreviews[id]
	if !ok {
		return
	}
	if now.Sub(e.startedAt) >= livePreviewMaxHold {
		delete(livePreviews, id)
		return
	}
	e.touchedAt = now
	livePreviews[id] = e
}

func clearLivePreview(id string) {
	if id == "" {
		return
	}
	livePreviewMu.Lock()
	delete(livePreviews, id)
	livePreviewMu.Unlock()
}

func (p *Platform) clearOwnedLivePreviews() {
	now := time.Now()
	livePreviewMu.Lock()
	defer livePreviewMu.Unlock()
	for id, e := range livePreviews {
		if e.owner == p || !isLivePreviewActive(e, now) {
			delete(livePreviews, id)
		}
	}
}

func isLivePreview(id string) bool {
	if id == "" {
		return false
	}
	now := time.Now()
	livePreviewMu.Lock()
	defer livePreviewMu.Unlock()
	e, ok := livePreviews[id]
	if !ok {
		return false
	}
	if isLivePreviewActive(e, now) {
		return true
	}
	delete(livePreviews, id)
	return false
}

func hasActiveLivePreview(ids []string) bool {
	now := time.Now()
	livePreviewMu.Lock()
	defer livePreviewMu.Unlock()
	sweepExpiredLivePreviewsLocked(now)
	for _, id := range ids {
		if e, ok := livePreviews[id]; ok && isLivePreviewActive(e, now) {
			return true
		}
	}
	return false
}

func (p *Platform) normalizeBotContent(rawContent string, mentions []*discordgo.User, guildID, botRoleID string, replyAll bool) (text string, explicitMention, mentioned bool) {
	explicitMention = hasExplicitDiscordBotMention(rawContent, p.selfID(), botRoleID)
	content := teamRoleMentions(rawContent, guildID, p.selfID())
	if explicitMention && (replyAll || guildID != "") {
		content = markSelfMention(content, p.selfID(), botRoleID, p.botName)
	}
	text = cleanBotText(content, mentions)
	text = preserveBotSelfMention(text, rawContent, explicitMention, p.selfID(), botRoleID)
	mentioned = explicitMention
	if replyAll || guildID == "" {
		mentioned = mentioned || nameCalled(text, p.botName, teamBotNames(p.selfID())...)
	}
	return text, explicitMention, mentioned
}

// preserveBotSelfMention keeps an explicit leading mention readable after the
// platform strips it. Without this marker, a sender label makes the following
// text look like it is addressed to the sender.
func preserveBotSelfMention(text, rawContent string, explicitMention bool, botID, botRoleID string) string {
	if !explicitMention {
		return text
	}
	content := strings.TrimSpace(core.StripCode(rawContent))
	mention := ""
	for _, candidate := range []string{"<@" + botID + ">", "<@!" + botID + ">", "<@&" + botRoleID + ">"} {
		if candidate != "<@&>" && strings.HasPrefix(content, candidate) {
			mention = candidate
			break
		}
	}
	// Preserve the marker for the conversational form that otherwise reads as
	// a sender-directed sentence: the mention is followed immediately by a
	// separator such as the Chinese comma in "<@bot> ，刚才...".
	remainder := strings.TrimSpace(strings.TrimPrefix(content, mention))
	leading := mention != "" && remainder != "" && (strings.HasPrefix(remainder, "，") || strings.HasPrefix(remainder, ",") || strings.HasPrefix(remainder, "：") || strings.HasPrefix(remainder, ":"))
	if !leading || strings.Contains(text, "(你)") {
		return text
	}
	if text == "" {
		return "@你"
	}
	return "@你 " + text
}

type botBurstMeta struct {
	prefix             string
	rawContent         string
	guildID            string
	botRoleID          string
	replyAll           bool
	authorID           string
	explicitMention    bool
	needsThreadResolve bool
	editedAt           *time.Time
}

type botBurstItem struct {
	id        string
	msg       *core.Message
	part      string
	meta      botBurstMeta
	latestMsg *discordgo.Message
}

// botBurst collects one bot's @-messages to this bot for a few seconds (maomao fork). A bot's
// answer often arrives as several messages (progress card, then one or more replies); handled
// one by one they start a turn each and the rest get "queued" notices.
type botBurst struct {
	msg   *core.Message
	items []botBurstItem
	first *discordgo.MessageCreate
	timer *time.Timer
}

const (
	botBurstWindow = 4 * time.Second
	// source: bounds flush re-fetches to prevent livelock under continuous mid-flush edits.
	maxBotBurstRefetches = 8
)

func isDiscordNotFound(err error) bool {
	var rest *discordgo.RESTError
	if !errors.As(err, &rest) {
		return false
	}
	if rest.Response != nil && rest.Response.StatusCode == http.StatusNotFound {
		return true
	}
	return rest.Message != nil && rest.Message.Code == discordgo.ErrCodeUnknownMessage
}

func isOlderEditedAt(candidate, current *time.Time) bool {
	if current == nil {
		return false
	}
	if candidate == nil {
		return true
	}
	return candidate.Before(*current)
}

func isOlderBotMessage(candidate, current *discordgo.Message) bool {
	if candidate == nil {
		return true
	}
	if current == nil {
		return false
	}
	return isOlderEditedAt(candidate.EditedTimestamp, current.EditedTimestamp)
}

func cloneCoreMessage(m *core.Message) *core.Message {
	cp := *m
	cp.Images = append([]core.ImageAttachment(nil), m.Images...)
	cp.Files = append([]core.FileAttachment(nil), m.Files...)
	return &cp
}

func findBotBurstItem(items []botBurstItem, id string) int {
	if id == "" {
		return -1
	}
	for i, item := range items {
		if item.id == id {
			return i
		}
	}
	return -1
}

func mergeBurstFields(dst, src *core.Message) {
	dst.Images = append(dst.Images, src.Images...)
	dst.Files = append(dst.Files, src.Files...)
	dst.ReplyCtx = keepLead(dst.ReplyCtx, src.ReplyCtx)
	dst.Mentioned = dst.Mentioned || src.Mentioned
}

func rebuildBotBurstMsg(items []botBurstItem) *core.Message {
	if len(items) == 0 {
		return nil
	}
	out := cloneCoreMessage(items[0].msg)
	for _, item := range items[1:] {
		mergeBurstFields(out, item.msg)
	}
	return out
}

func (p *Platform) hasBotBurstItemLocked(id string) bool {
	if id == "" {
		return false
	}
	for _, b := range p.botBursts {
		if findBotBurstItem(b.items, id) >= 0 {
			return true
		}
	}
	return false
}

func cloneDiscordMessage(m *discordgo.Message) *discordgo.Message {
	if m == nil {
		return nil
	}
	cp := *m
	if m.EditedTimestamp != nil {
		t := *m.EditedTimestamp
		cp.EditedTimestamp = &t
	}
	cp.Mentions = append([]*discordgo.User(nil), m.Mentions...)
	cp.MentionRoles = append([]string(nil), m.MentionRoles...)
	cp.Attachments = append([]*discordgo.MessageAttachment(nil), m.Attachments...)
	return &cp
}

func (p *Platform) updateBotBurstItemLocked(m *discordgo.Message) bool {
	if m == nil || m.ID == "" {
		return false
	}
	for _, b := range p.botBursts {
		idx := findBotBurstItem(b.items, m.ID)
		if idx < 0 {
			continue
		}
		item := &b.items[idx]
		current := item.latestMsg
		if current == nil && item.meta.editedAt != nil {
			current = &discordgo.Message{ID: item.id, EditedTimestamp: item.meta.editedAt}
		}
		if current != nil && isOlderBotMessage(m, current) {
			return true
		}
		cp := cloneDiscordMessage(m)
		item.latestMsg = cp
		item.meta.editedAt = cp.EditedTimestamp
		return true
	}
	return false
}

func (p *Platform) recordPendingBotUpdateLocked(m *discordgo.Message) {
	if m == nil || m.ID == "" {
		return
	}
	if p.pendingBotUpdates == nil {
		p.pendingBotUpdates = map[string]*discordgo.Message{}
	}
	if existing := p.pendingBotUpdates[m.ID]; existing != nil && isOlderBotMessage(m, existing) {
		return
	}
	p.pendingBotUpdates[m.ID] = cloneDiscordMessage(m)
}

func (p *Platform) tryBeginBotMsg(m *discordgo.Message, isUpdate bool) bool {
	if m == nil || m.ID == "" {
		return true
	}
	now := time.Now()
	p.botBurstMu.Lock()
	defer p.botBurstMu.Unlock()
	if p.isStopping() {
		return false
	}
	if p.isBotMsgDispatchedLocked(m.ID, now) {
		return false
	}
	if p.flushingBotMsgs[m.ID] > 0 {
		if isUpdate {
			p.recordPendingBotUpdateLocked(m)
		}
		return false
	}
	if isUpdate {
		if p.updateBotBurstItemLocked(m) {
			return false
		}
	} else if p.hasBotBurstItemLocked(m.ID) {
		return false
	}
	if currentEditedAt, ok := p.inflightBotMsgs[m.ID]; ok {
		if isUpdate && !isOlderEditedAt(m.EditedTimestamp, currentEditedAt) {
			p.recordPendingBotUpdateLocked(m)
		}
		return false
	}
	if p.inflightBotMsgs == nil {
		p.inflightBotMsgs = map[string]*time.Time{}
	}
	var editedAt *time.Time
	if m.EditedTimestamp != nil {
		t := *m.EditedTimestamp
		editedAt = &t
	}
	p.inflightBotMsgs[m.ID] = editedAt
	return true
}

func (p *Platform) finishBotMsg(s *discordgo.Session, id string) {
	if id == "" {
		return
	}
	now := time.Now()
	p.botBurstMu.Lock()
	delete(p.inflightBotMsgs, id)
	var retry *discordgo.Message
	if u := p.pendingBotUpdates[id]; u != nil {
		if p.isStopping() || p.isBotMsgDispatchedLocked(id, now) {
			delete(p.pendingBotUpdates, id)
		} else if p.hasBotBurstItemLocked(id) {
			delete(p.pendingBotUpdates, id)
			p.updateBotBurstItemLocked(u)
		} else if p.flushingBotMsgs[id] == 0 {
			delete(p.pendingBotUpdates, id)
			retry = u
		}
	}
	p.botBurstMu.Unlock()
	if retry != nil {
		p.processUpdatedBotMessage(s, retry)
	}
}

func (p *Platform) stopBotBursts() {
	p.botBurstMu.Lock()
	defer p.botBurstMu.Unlock()
	for k, b := range p.botBursts {
		if b.timer != nil {
			b.timer.Stop()
		}
		delete(p.botBursts, k)
	}
	p.pendingBotUpdates = nil
}

func (p *Platform) isBotMsgDispatchedLocked(id string, now time.Time) bool {
	if id == "" || p.dispatchedBotMsgs == nil {
		return false
	}
	ts, ok := p.dispatchedBotMsgs[id]
	if !ok {
		return false
	}
	if now.Sub(ts) >= dispatchedBotMsgTTL {
		delete(p.dispatchedBotMsgs, id)
		return false
	}
	return true
}

func (p *Platform) markBotMsgsDispatchedLocked(ids []string, now time.Time) {
	if len(ids) == 0 {
		return
	}
	if p.dispatchedBotMsgs == nil {
		p.dispatchedBotMsgs = map[string]time.Time{}
	}
	for id, ts := range p.dispatchedBotMsgs {
		if now.Sub(ts) >= dispatchedBotMsgTTL {
			delete(p.dispatchedBotMsgs, id)
		}
	}
	for _, id := range ids {
		if id != "" {
			p.dispatchedBotMsgs[id] = now
		}
	}
}

func (p *Platform) holdBotMessage(s *discordgo.Session, m *discordgo.MessageCreate, msg *core.Message, meta botBurstMeta, download func(string) ([]byte, error)) {
	if !meta.explicitMention && msg.Mentioned {
		meta.explicitMention = true
	}
	if meta.editedAt == nil && m != nil && m.EditedTimestamp != nil {
		t := *m.EditedTimestamp
		meta.editedAt = &t
	}
	key := m.ChannelID + ":" + m.Author.ID
	item := botBurstItem{id: m.ID, msg: cloneCoreMessage(msg), part: msg.Content, meta: meta}
	p.botBurstMu.Lock()
	defer p.botBurstMu.Unlock()
	if p.isStopping() {
		return
	}
	if p.botBursts == nil {
		p.botBursts = map[string]*botBurst{}
	}
	if b := p.botBursts[key]; b != nil {
		if idx := findBotBurstItem(b.items, m.ID); idx >= 0 {
			if isOlderEditedAt(meta.editedAt, b.items[idx].meta.editedAt) {
				return
			}
			b.items[idx] = item
			b.msg = rebuildBotBurstMsg(b.items)
		} else {
			b.items = append(b.items, item)
			mergeBurstFields(b.msg, msg)
		}
		b.timer.Reset(botBurstWait)
		return
	}
	b := &botBurst{msg: cloneCoreMessage(msg), items: []botBurstItem{item}, first: m}
	b.timer = time.AfterFunc(botBurstWait, func() {
		p.flushBotBurst(s, m, key, b, download)
	})
	p.botBursts[key] = b
}

func (p *Platform) flushBotBurst(s *discordgo.Session, m *discordgo.MessageCreate, key string, b *botBurst, download func(string) ([]byte, error)) {
	p.botBurstMu.Lock()
	if p.isStopping() || p.botBursts[key] != b {
		p.botBurstMu.Unlock()
		return
	}
	ids := make([]string, len(b.items))
	for i, item := range b.items {
		ids[i] = item.id
	}
	if hasActiveLivePreview(ids) {
		b.timer.Reset(botBurstWait)
		p.botBurstMu.Unlock()
		return
	}
	delete(p.botBursts, key)
	items := append([]botBurstItem(nil), b.items...)
	if p.flushingBotMsgs == nil {
		p.flushingBotMsgs = map[string]int{}
	}
	for _, id := range ids {
		if id != "" {
			p.flushingBotMsgs[id]++
		}
	}
	p.botBurstMu.Unlock()

	deletedIDs := map[string]bool{}
	latestKnown := map[string]*discordgo.Message{}
	fallbackMsgs := map[string]*discordgo.Message{}
	for _, item := range items {
		if item.id == "" {
			continue
		}
		if item.latestMsg != nil {
			latestKnown[item.id] = item.latestMsg
			fallbackMsgs[item.id] = item.latestMsg
		} else if item.meta.editedAt != nil {
			latestKnown[item.id] = &discordgo.Message{ID: item.id, EditedTimestamp: item.meta.editedAt}
		}
	}

	defer func() {
		var retryUpdates []*discordgo.Message
		now := time.Now()
		p.botBurstMu.Lock()
		for _, id := range ids {
			if id == "" {
				continue
			}
			if n := p.flushingBotMsgs[id]; n <= 1 {
				delete(p.flushingBotMsgs, id)
			} else {
				p.flushingBotMsgs[id] = n - 1
			}
			if u := p.pendingBotUpdates[id]; u != nil {
				delete(p.pendingBotUpdates, id)
				if !deletedIDs[id] && !p.isStopping() && !p.isBotMsgDispatchedLocked(id, now) && !isOlderBotMessage(u, latestKnown[id]) {
					retryUpdates = append(retryUpdates, u)
				}
			}
		}
		p.botBurstMu.Unlock()
		for _, u := range retryUpdates {
			p.processUpdatedBotMessage(s, u)
		}
	}()

	for refetches := 0; ; refetches++ {
		var keptParts []string
		var keptMsgs []*core.Message
		var keptIDs []string
		senderPrefix := ""
		for _, item := range items {
			if deletedIDs[item.id] {
				continue
			}
			var liveMsg *discordgo.Message
			if s != nil {
				fetched, err := s.ChannelMessage(m.ChannelID, item.id)
				if err != nil {
					if isDiscordNotFound(err) {
						deletedIDs[item.id] = true
						delete(fallbackMsgs, item.id)
						continue
					}
					slog.Warn("discord: fetch bot burst message failed, falling back", "message", item.id, "channel", m.ChannelID, "error", err)
					liveMsg = fallbackMsgs[item.id]
				} else if fetched != nil {
					if isOlderBotMessage(fetched, latestKnown[item.id]) {
						liveMsg = fallbackMsgs[item.id]
					} else {
						liveMsg = fetched
						latestKnown[item.id] = fetched
						fallbackMsgs[item.id] = fetched
					}
				}
			} else {
				liveMsg = fallbackMsgs[item.id]
			}
			part := item.part
			itemMsg := item.msg
			meta := item.meta
			if liveMsg != nil && liveMsg.ID != "" && liveMsg.Content != meta.rawContent {
				if isBotNotice(liveMsg.Content) {
					continue
				}
				text, explicitMention, mentioned := p.normalizeBotContent(liveMsg.Content, liveMsg.Mentions, meta.guildID, meta.botRoleID, meta.replyAll)
				if meta.guildID != "" && !meta.replyAll && !explicitMention {
					continue
				}
				if liveMsg.MentionEveryone && meta.guildID != "" && !meta.replyAll {
					text = stripEveryoneHere(text)
				}
				if text == "" && len(itemMsg.Images) == 0 && len(itemMsg.Files) == 0 {
					continue
				}
				part = meta.prefix + text
				updated := cloneCoreMessage(itemMsg)
				updated.Mentioned = mentioned
				if meta.needsThreadResolve && p.threadIsolation && meta.guildID != "" {
					sessionKey, rc, channelKey, err := p.resolveThreadReplyContext(&discordgo.MessageCreate{Message: liveMsg})
					if err != nil {
						slog.Warn("discord: thread isolation setup failed, falling back", "message", liveMsg.ID, "channel", liveMsg.ChannelID, "error", err)
					} else {
						updated.SessionKey = sessionKey
						updated.ChannelKey = channelKey
						rc.msgChannelID = liveMsg.ChannelID
						updated.ReplyCtx = rc
					}
				}
				if rc, ok := updated.ReplyCtx.(replyContext); ok {
					rc.lead = p.dispatchedBy(true, mentioned, meta.authorID, text)
					updated.ReplyCtx = rc
				}
				itemMsg = updated
			} else if meta.guildID != "" && !meta.replyAll && !meta.explicitMention {
				continue
			}
			if senderPrefix == "" && meta.prefix != "" {
				senderPrefix = meta.prefix
			}
			keptParts = append(keptParts, part)
			keptMsgs = append(keptMsgs, itemMsg)
			keptIDs = append(keptIDs, item.id)
		}
		if p.isStopping() {
			return
		}
		var out *core.Message
		if len(keptParts) > 0 {
			for i := 1; i < len(keptParts); i++ {
				if senderPrefix != "" && strings.HasPrefix(keptParts[i], senderPrefix) && keptParts[i] != senderPrefix {
					keptParts[i] = strings.TrimPrefix(keptParts[i], senderPrefix)
				}
			}
			out = cloneCoreMessage(keptMsgs[0])
			for _, km := range keptMsgs[1:] {
				mergeBurstFields(out, km)
			}
			out.Content = strings.Join(keptParts, "\n\n")
			if out.Mentioned && s != nil {
				// The sender's text doesn't carry the user's images; pick up the recent ones.
				out.Images = append(recentHumanImages(s, b.first, download), out.Images...)
			}
		}

		p.botBurstMu.Lock()
		if p.isStopping() {
			p.botBurstMu.Unlock()
			return
		}
		hasPending := false
		for _, id := range ids {
			if id == "" || deletedIDs[id] {
				if id != "" {
					delete(p.pendingBotUpdates, id)
				}
				continue
			}
			if u := p.pendingBotUpdates[id]; u != nil {
				delete(p.pendingBotUpdates, id)
				if isOlderBotMessage(u, latestKnown[id]) {
					continue
				}
				latestKnown[id] = u
				fallbackMsgs[id] = u
				hasPending = true
			}
		}
		if hasPending {
			if refetches < maxBotBurstRefetches {
				p.botBurstMu.Unlock()
				continue
			}
			slog.Warn("discord: bot burst refetch limit reached with pending update, dropping", "channel", m.ChannelID)
			p.botBurstMu.Unlock()
			return
		}
		if out == nil {
			p.botBurstMu.Unlock()
			return
		}
		p.markBotMsgsDispatchedLocked(keptIDs, time.Now())
		p.botBurstMu.Unlock()

		p.dispatchMessage(out)
		return
	}
}

// teamPlatforms: botID → *Platform for every bot in this process (maomao fork), so a bot can
// turn a plain "@name" of a teammate into a real mention (linkTeamMentions).
var teamPlatforms sync.Map

// asTestPerson turns a message from a webhook listed in test_webhook_people into a person's
// message: each display name becomes its own sender ("wh<webhook>-<name>"). Test servers have
// one webhook and no second human account; this lets two "people" talk there. Never on by default.
// The id is "wh<webhook>-<first 8 hex of sha1(name)>".
func asTestPerson(m *discordgo.MessageCreate, hooks map[string]bool) {
	if m == nil || m.Author == nil || m.WebhookID == "" || !hooks[m.WebhookID] {
		return
	}
	u := *m.Author
	u.Bot = false
	sum := sha1.Sum([]byte(strings.TrimSpace(u.Username))) // names may be Chinese; person keys keep only [A-Za-z0-9._-]
	u.ID = "wh" + m.WebhookID + "-" + hex.EncodeToString(sum[:4])
	m.Author = &u
}

// isBotNotice reports cc-connect's own status lines (queue notices, session/errors, insert
// acks) that carry nothing a teammate should read.
func isBotNotice(content string) bool {
	c := strings.TrimSpace(content)
	// ❌ and ⚠️ are not filtered (maomao fork): a teammate's error must reach the lead.
	for _, prefix := range []string{"📬", "✅", "↪", "⏳", "🔄", "⏹", "⏸", "①", "②", "③"} {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

// botFooter matches the model/usage footer cc-connect appends ("*model · ... ~/dir*").
var botFooter = regexp.MustCompile(`(?s)(?:^|\n+)\*[^*\n]*·[^*]*\*\s*$`)

// cleanBotText strips the usage footer and turns <@id> into @name so a teammate's message reads
// like chat.
func cleanBotText(content string, mentions []*discordgo.User) string {
	content = botFooter.ReplaceAllString(content, "")
	for _, u := range mentions {
		if u == nil {
			continue
		}
		name := u.GlobalName
		if name == "" {
			name = u.Username
		}
		content = strings.ReplaceAll(content, "<@"+u.ID+">", "@"+name)
		content = strings.ReplaceAll(content, "<@!"+u.ID+">", "@"+name)
	}
	return strings.TrimSpace(content)
}

func discordDisplayName(m *discordgo.MessageCreate) string {
	if m.Member != nil && m.Member.Nick != "" {
		return m.Member.Nick
	}
	if m.Author.GlobalName != "" {
		return m.Author.GlobalName
	}
	return m.Author.Username
}

// messageReference describes the quoted message (its id lets core find the task it belongs
// to) and only proposes shortening (Short) this bot's known agent output.
// Session.renderReference checks the current context again at actual delivery.
func (p *Platform) messageReference(ref *discordgo.Message) *core.MessageReference {
	if ref == nil || ref.ID == "" {
		return nil
	}
	author := ""
	if ref.Author != nil {
		author = ref.Author.Username
	}
	prefix := "[replying to " + author + ": "
	out := &core.MessageReference{
		ID:        ref.ID,
		ChannelID: ref.ChannelID,
		Full:      prefix + ref.Content + "]\n",
		Author:    author,
		Text:      ref.Content,
		SentAt:    ref.Timestamp,
	}
	if ref.Author == nil || p.selfID() == "" || ref.Author.ID != p.selfID() || !p.turnSent.has(ref.ID) || ref.Timestamp.IsZero() {
		return out
	}
	text := []rune(ref.Content)
	if len(text) > 80 {
		text = text[:80]
	}
	out.Short = prefix + string(text) + "（你自己的上一条，已在上文）]\n"
	return out
}
