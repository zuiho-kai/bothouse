package cloudweb

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

func init() {
	core.RegisterPlatform("cloud_web", New)
}

type Platform struct {
	name    string
	project string
	token   string

	transportKind  string
	allowFrom      string
	shareInChannel bool
	groupReplyAll  bool // guarded by liveMu: ReloadOptions applies a gate change while running

	// maomao fork: progress card, same options and meaning as the Discord platform
	// (platform/discord/discord.go progress_style / progress_card_entries / ...).
	progressStyle         string
	progressStyleExplicit bool
	cardEntries           int
	cardLineLen           int
	cardHideThinking      bool

	mu               sync.RWMutex
	handler          core.MessageHandler
	navHandler       core.CardNavigationHandler
	lifecycleHandler core.PlatformLifecycleHandler
	cancel           context.CancelFunc
	stopping         bool

	tp    transport
	dedup core.MessageDedup

	// maomao fork: channel backfill reads the hub over HTTP (history.go).
	historyBase string // hub http(s) origin
	localDSH    bool
	selfID      string // this bot's id on the hub
	rosterMu    sync.Mutex
	roster      map[string]hubMember // hub members seen (hub_message.go)

	replyCtxMu sync.RWMutex
	replyCtxs  map[string]string // sessionKey -> reply_ctx

	board boardState // team board creates awaiting an ack (board.go)

	liveMu       sync.RWMutex   // guards teamLead, which ReloadOptions swaps while running
	botName      string         // maomao fork: the hub's name for this bot, for leading-name calls (name_call.go)
	currentLead  func() string  // the team's primary role right now (SetCurrentLead)
	teamLead     string         // maomao fork: team_lead_bot, the lead's <@id>; a reply to its @ is routed back to it (lead_return.go)
	startOpts    map[string]any // options as read in New; ReloadOptions reports other changed keys for a restart
	leadReturned sync.Map       // maomao fork: trigger message ID → time the reply was routed back to the lead
	wsAcks       sync.Map       // team mode E: ref_id → chan wireTeamWorkspaceAck (workspaces.go)

	outbox           *replyOutbox  // durable final-reply outbox for reconnect redelivery (reply_outbox.go)
	outboxAckTimeout time.Duration // zero means taskCardAckTimeout (tests shrink it)
	flushMu          sync.Mutex    // serializes outbox flushes to preserve FIFO order
	outboxRecorders  sync.Map      // ref_id → func(string) from RecordSentMessages
}

// Compile-time interface checks.
var (
	_ core.Platform                    = (*Platform)(nil)
	_ core.ReplyContextReconstructor   = (*Platform)(nil)
	_ core.ProactiveSessionKeyProvider = (*Platform)(nil)
	_ core.ImageSender                 = (*Platform)(nil)
	_ core.FileSender                  = (*Platform)(nil)
	_ core.AudioSender                 = (*Platform)(nil)
	_ core.InlineButtonSender          = (*Platform)(nil)
	_ core.CardSender                  = (*Platform)(nil)
	_ core.CardNavigable               = (*Platform)(nil)
	_ core.CardRefresher               = (*Platform)(nil)
	_ core.TypingIndicator             = (*Platform)(nil)
	_ core.MessageUpdater              = (*Platform)(nil)
	_ core.PreviewStarter              = (*Platform)(nil)
	_ core.PreviewCleaner              = (*Platform)(nil)
	_ core.AsyncRecoverablePlatform    = (*Platform)(nil)
	_ core.ProgressStyleProvider       = (*Platform)(nil)
	_ core.ProgressCardPayloadSupport  = (*Platform)(nil)
	_ core.ProgressCardSizer           = (*Platform)(nil)
	_ core.FinalReplyMarker            = (*Platform)(nil)
	_ core.SubTaskTablePayloadSupport  = (*Platform)(nil)
	_ core.ProgressUpdateThrottler     = (*Platform)(nil)
)

// Progress card defaults (maomao fork). Source: the user's Discord settings in
// ~/.cc-connect/config.toml, 2026-10-14「卡片留最近 6 步、每行 200 字，结束后不清空」.
// The gateway shows the same card as Discord without extra config; a gateway that
// does not declare preview + update_message falls back to per-step messages
// (SendPreviewStart returns ErrNotSupported, core/progress_compact.go push).
const (
	defaultProgressStyle = "card"
	defaultCardEntries   = 6
	defaultCardLineLen   = 200
)

func New(opts map[string]any) (core.Platform, error) {
	name, _ := opts["name"].(string)
	if name == "" {
		name = "cloud_web"
	}
	project, _ := opts["cc_project"].(string)
	token, _ := opts["token"].(string)
	room, localDSH := opts[core.LocalDSHRoomOption]
	if !localDSH && strings.TrimSpace(token) == "" {
		return nil, fmt.Errorf("cloud_web: token is required")
	}

	transportKind, _ := opts["transport"].(string)
	if transportKind == "" {
		transportKind = "websocket"
	}
	if localDSH && transportKind != "websocket" {
		return nil, fmt.Errorf("cloud_web: local DSH requires websocket transport")
	}
	switch transportKind {
	case "websocket", "long_poll", "gateway":
	default:
		return nil, fmt.Errorf("cloud_web: transport must be websocket, long_poll, or gateway")
	}

	baseURL, _ := opts["base_url"].(string)
	wsURL, _ := opts["ws_url"].(string)
	listen, _ := opts["listen"].(string)
	webhookPath, _ := opts["webhook_path"].(string)
	registerURL, _ := opts["register_url"].(string)
	publicURL, _ := opts["public_url"].(string)
	eventsPath, _ := opts["events_path"].(string)
	sendPath, _ := opts["send_path"].(string)
	longPollMS := pickInt(opts["long_poll_timeout_ms"])

	allowFrom, _ := opts["allow_from"].(string)
	core.CheckAllowFrom(name, allowFrom)
	shareInChannel, _ := opts["share_session_in_channel"].(bool)
	groupReplyAll, _ := opts["group_reply_all"].(bool)

	progressStyle := defaultProgressStyle
	progressStyleExplicit := false
	if v, ok := opts["progress_style"].(string); ok && strings.TrimSpace(v) != "" {
		switch v = strings.ToLower(strings.TrimSpace(v)); v {
		case "legacy", "compact", "card":
			progressStyle = v
			progressStyleExplicit = true
		default:
			return nil, fmt.Errorf("cloud_web: invalid progress_style %q (want legacy, compact, or card)", v)
		}
	}
	cardEntries := pickInt(opts["progress_card_entries"])
	if cardEntries <= 0 {
		cardEntries = defaultCardEntries
	}
	cardLineLen := pickInt(opts["progress_line_len"])
	if cardLineLen <= 0 {
		cardLineLen = defaultCardLineLen
	}
	cardHideThinking, _ := opts["progress_hide_thinking"].(bool)
	teamLead, _ := opts["team_lead_bot"].(string)

	agentType, _ := opts["cc_agent_type"].(string)
	model, _ := opts["cc_model"].(string)
	agentType = strings.TrimSpace(agentType)
	model = strings.TrimSpace(model)

	selfID, botName := hubBotID(wsURL, project), hubBotName(wsURL)
	var tp transport
	switch transportKind {
	case "websocket":
		resolved := resolveWSURL(baseURL, wsURL)
		if !localDSH && strings.TrimSpace(resolved) == "" {
			return nil, fmt.Errorf("cloud_web: ws_url or base_url is required for websocket transport")
		}
		ws := newWSTransport(resolved, token, name, project)
		ws.agentType, ws.model = agentType, model
		if localDSH {
			ws.localDSHRoom = pickInt(room)
			if ws.localDSHRoom <= 0 || project == "" {
				return nil, fmt.Errorf("cloud_web: local DSH requires a project and a positive room ID")
			}
			ws.localDSHName, _ = opts["dsh_member_name"].(string)
			selfID, botName = project, ws.localDSHName
		}
		tp = ws
	case "long_poll":
		if strings.TrimSpace(baseURL) == "" {
			return nil, fmt.Errorf("cloud_web: base_url is required for long_poll transport")
		}
		poll := newPollTransport(baseURL, token, name, project, eventsPath, sendPath, longPollMS)
		poll.agentType, poll.model = agentType, model
		tp = poll
	case "gateway":
		if strings.TrimSpace(baseURL) == "" && strings.TrimSpace(registerURL) != "" {
			baseURL = deriveBaseURL(registerURL)
		}
		if strings.TrimSpace(baseURL) == "" && strings.TrimSpace(registerURL) == "" {
			return nil, fmt.Errorf("cloud_web: base_url or register_url is required for gateway transport")
		}
		if strings.TrimSpace(registerURL) != "" && strings.TrimSpace(publicURL) == "" {
			return nil, fmt.Errorf("cloud_web: public_url is required when register_url is set for gateway transport")
		}
		gw := newGatewayTransport(baseURL, token, name, project, listen, webhookPath, registerURL, publicURL, sendPath)
		gw.agentType, gw.model = agentType, model
		tp = gw
	}

	var outbox *replyOutbox
	if dataDir, _ := opts["cc_data_dir"].(string); transportKind == "websocket" && strings.TrimSpace(dataDir) != "" {
		outbox = newReplyOutbox(replyOutboxPath(dataDir, name, project))
	}

	return &Platform{
		name:                  name,
		project:               project,
		token:                 token,
		transportKind:         transportKind,
		allowFrom:             allowFrom,
		shareInChannel:        shareInChannel,
		groupReplyAll:         groupReplyAll,
		progressStyle:         progressStyle,
		progressStyleExplicit: progressStyleExplicit,
		cardEntries:           cardEntries,
		cardLineLen:           cardLineLen,
		cardHideThinking:      cardHideThinking,
		tp:                    tp,
		replyCtxs:             make(map[string]string),
		historyBase:           historyBaseURL(baseURL, wsURL),
		localDSH:              localDSH,
		selfID:                selfID,
		botName:               botName,
		teamLead:              strings.TrimSpace(teamLead),
		startOpts:             maps.Clone(opts),
		outbox:                outbox,
	}, nil
}

func pickInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	case string:
		if n == "" {
			return 0
		}
		var i int
		if _, err := fmt.Sscanf(n, "%d", &i); err == nil {
			return i
		}
	}
	return 0
}

func (p *Platform) Name() string { return p.name }

// PlatformType returns the config platform type ("cloud_web") even when p.name is customized.
func (p *Platform) PlatformType() string { return "cloud_web" }

// StartOptions returns a clone of the options this instance started with.
func (p *Platform) StartOptions() map[string]any { return maps.Clone(p.startOpts) }

// ProactiveSessionKeys exposes the configured local room as a target that can
// receive proactive messages before anyone posts in it.
func (p *Platform) ProactiveSessionKeys() []string {
	if !p.localDSH || !p.hasCap(capReconstructReply) {
		return nil
	}
	return []string{fmt.Sprintf("%s:room-%d", p.name, p.tp.(*wsTransport).localDSHRoom)}
}

// HasConfiguredTeamLead reports whether this platform belongs to a configured team.
func (p *Platform) HasConfiguredTeamLead() bool { return p.ConfiguredLeadID() != "" }

// ProgressStyle implements core.ProgressStyleProvider (maomao fork).
func (p *Platform) ProgressStyle() string {
	if p.progressStyle == "" {
		return "legacy"
	}
	return p.progressStyle
}

// ProgressStyleExplicit reports whether progress_style was configured explicitly.
func (p *Platform) ProgressStyleExplicit() bool { return p != nil && p.progressStyleExplicit }

// SupportsProgressCardPayload: card style sends the structured payload
// (core.ProgressCardPayloadPrefix + JSON); the gateway renders it, like Discord's embed.
func (p *Platform) SupportsProgressCardPayload() bool { return p.ProgressStyle() == "card" }

// SupportsSubTaskTablePayload implements core.SubTaskTablePayloadSupport (maomao fork):
// the sub-agent table rides on the same edit-in-place preview as the card-style
// progress, like Discord (platform/discord/subtasks.go); the gateway renders it.
// Only when the gateway declares subtask_table: an older one would show the raw payload.
func (p *Platform) SupportsSubTaskTablePayload() bool {
	return p.ProgressStyle() == "card" && p.hasCap(capSubTaskTable)
}

// ProgressUpdateInterval implements core.ProgressUpdateThrottler (maomao fork): the gap
// between edits of the progress card and the sub-agent table, and the refresh of the
// card's "等子 agent" line (core/engine.go subWaitTick needs it > 0). Source: Discord
// uses 2s (platform/discord/discord.go progressPlatform.ProgressUpdateInterval).
func (p *Platform) ProgressUpdateInterval() time.Duration { return 2 * time.Second }

func (p *Platform) ProgressCardEntries() int       { return p.cardEntries }
func (p *Platform) ProgressCardLineLen() int       { return p.cardLineLen }
func (p *Platform) ProgressCardHideThinking() bool { return p.cardHideThinking }

func (p *Platform) SetLifecycleHandler(h core.PlatformLifecycleHandler) {
	p.lifecycleHandler = h
}

func (p *Platform) SetCardNavigationHandler(h core.CardNavigationHandler) {
	p.navHandler = h
}

func (p *Platform) Start(handler core.MessageHandler) error {
	p.mu.Lock()
	if p.stopping {
		p.mu.Unlock()
		return fmt.Errorf("cloud_web: platform stopped")
	}
	p.handler = handler
	ctx, cancel := context.WithCancel(context.Background())
	teamPlatforms.Store(p, struct{}{})
	p.cancel = cancel
	p.mu.Unlock()

	if ws, ok := p.tp.(*wsTransport); ok {
		ws.onConnected = p.notifyReady
		ws.onDisconnected = p.notifyUnavailable
	}

	if err := p.tp.Start(ctx, p.handleWire); err != nil {
		cancel()
		return err
	}

	// WebSocket connects asynchronously; readiness is signaled after register_ack.
	if _, isWS := p.tp.(*wsTransport); !isWS {
		p.notifyReady()
	}
	slog.Info("cloud_web: platform started", "name", p.name, "transport", p.transportKind)
	return nil
}

func (p *Platform) notifyReady() {
	if p.outbox != nil {
		// Run off the WS connectOnce goroutine so the read loop can receive preview_ack.
		go p.flushReplyOutbox()
	}
	if p.lifecycleHandler != nil {
		p.lifecycleHandler.OnPlatformReady(p)
	}
}

func (p *Platform) notifyUnavailable(err error) {
	if err == nil {
		return
	}
	p.mu.RLock()
	stopping := p.stopping
	p.mu.RUnlock()
	if stopping {
		return
	}
	if p.lifecycleHandler != nil {
		p.lifecycleHandler.OnPlatformUnavailable(p, err)
	}
}

func (p *Platform) Stop() error {
	p.mu.Lock()
	p.stopping = true
	cancel := p.cancel
	p.mu.Unlock()
	teamPlatforms.Delete(p)
	if cancel != nil {
		cancel()
	}
	return p.tp.Stop()
}

func (p *Platform) caps() map[string]bool {
	return p.tp.Capabilities()
}

func (p *Platform) hasCap(name string) bool {
	return p.caps()[name]
}

func (p *Platform) storeReplyCtx(sessionKey, replyCtx string) {
	if sessionKey == "" || replyCtx == "" {
		return
	}
	p.replyCtxMu.Lock()
	p.replyCtxs[sessionKey] = replyCtx
	p.replyCtxMu.Unlock()
}

func (p *Platform) lookupReplyCtx(sessionKey string) (string, bool) {
	p.replyCtxMu.RLock()
	defer p.replyCtxMu.RUnlock()
	v, ok := p.replyCtxs[sessionKey]
	return v, ok
}

func (p *Platform) handleWire(raw []byte) {
	var base wireMsg
	if err := json.Unmarshal(raw, &base); err != nil {
		slog.Debug("cloud_web: invalid inbound json", "error", err)
		return
	}
	switch base.Type {
	case "message":
		p.handleMessage(raw)
	case "card_action":
		p.handleCardAction(raw)
	case "message_recall":
		p.handleRecall(raw)
	case "ping":
		_ = p.tp.Send(context.Background(), map[string]any{"type": "pong", "ts": time.Now().UnixMilli()})
	case "roster":
		p.handleRoster(raw)
	case typeTeamWorkspaceAck:
		p.handleTeamWorkspaceAck(raw)
	default:
		slog.Debug("cloud_web: unknown inbound type", "type", base.Type)
	}
}

func (p *Platform) handleMessage(raw []byte) {
	var m wireInboundMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		slog.Debug("cloud_web: parse message", "error", err)
		return
	}
	if m.UserID == "" {
		return
	}
	// maomao fork: teammate bots are vouched for by the gateway (same as Discord's allow_bots path),
	// so allow_from only restricts people.
	// #2186: a friend the gateway let in (Guest) is vouched for the same way.
	if !m.FromBot && !m.Guest && !core.AllowList(p.allowFromCSV(), m.UserID) {
		slog.Debug("cloud_web: unauthorized user", "user", m.UserID)
		return
	}
	// "/stop all" from a user reaches every bot in the chat, mentioned or not.
	stopAll := !m.FromBot && !m.Guest && core.IsStopAllCommand(m.Content) // #2186 二审: a guest stops nothing
	// #1662: a gateway that sends the room's members leaves the @ rule to this platform.
	addressedElsewhere := false
	if len(m.Members) > 0 {
		var ok bool
		if addressedElsewhere, ok = p.readHubMessage(&m); !ok {
			return
		}
	}
	// maomao fork: a line opening with this bot's name counts as an @ (name_call.go).
	explicit := m.Mentioned != nil && *m.Mentioned
	calledByName := !explicit && len(m.Members) == 0 && p.calledByName(m)
	mentioned := explicit || calledByName
	if isGroupChat(m.ChatType) && !p.replyAll() && !stopAll {
		// Require explicit mention in group chats unless group_reply_all is enabled.
		if !mentioned {
			return
		}
	}

	hasContent := strings.TrimSpace(m.Content) != ""
	hasAttachments := len(m.Images) > 0 || len(m.Files) > 0 || m.Audio != nil
	if !hasContent && !hasAttachments {
		return
	}

	msgID := m.MsgID
	if msgID == "" {
		msgID = fmt.Sprintf("cw-%d", time.Now().UnixNano())
	}
	if p.dedup.IsDuplicate(msgID) {
		return
	}

	sessionKey := buildSessionKey(p.name, m.ChatID, m.UserID, p.shareInChannel, m.SessionKey)
	replyCtx := m.ReplyCtx
	if replyCtx == "" {
		replyCtx = sessionKey
	}
	p.storeReplyCtx(sessionKey, replyCtx)

	rc := replyContext{SessionKey: sessionKey, ReplyCtx: replyCtx, MsgID: msgID, next: p.nextCommandOrigin(&m)}
	// maomao fork: the lead's turn to hand back (lead_return.go). A teammate bot's name-call counts
	// as its @ here, as on Discord; only lead-bot dispatches return to the lead.
	rc.lead = p.dispatchedBy(m, explicit || (m.FromBot && calledByName))
	msg := &core.Message{
		SessionKey: sessionKey,
		Platform:   p.name,
		MessageID:  msgID,
		ChannelID:  m.ChatID,
		ChatName:   m.ChatName, // maomao fork: team status shows the channel name (core/team.go)
		// #2751: a chat frame states the room's folder; no work_dir = the room has none
		// (core/channel_folder.go). The messages this platform makes itself state nothing.
		Folder: &core.MessageFolder{WorkDir: m.WorkDir, AddDirs: m.AddDirs},
		// Every chat frame states the member's channel level; absent clears it.
		Access:   &m.Access,
		UserID:   m.UserID,
		UserName: firstNonEmpty(m.UserName, m.UserID),
		Content:  m.Content,
		Images:   decodeImages(m.Images),
		Files:    decodeFiles(m.Files),
		Audio:    decodeAudio(m.Audio),
		ReplyCtx: rc,
		// maomao fork: the gate decides who answers from these (core/gate.go).
		Mentioned:          mentioned,
		FromBot:            m.FromBot,
		Guest:              m.Guest && !m.FromBot,
		AddressedOther:     addressedElsewhere,
		AddressedElsewhere: addressedElsewhere,
		// A private chat calls the bot (core/gate_local.go built-in busy rules). Only the documented
		// chat_type "direct" (docs/cloud-web.md); a missing chat_type is not taken as a DM.
		Direct: strings.EqualFold(strings.TrimSpace(m.ChatType), "direct") && !m.FromBot,
	}
	if m.ReplyToID != "" {
		// The gateway already puts the quote in Content, so Full stays empty (renderReference).
		msg.Reference = &core.MessageReference{ID: m.ReplyToID, Author: m.ReplyToAuthor, Text: m.ReplyToText}
	}

	p.mu.RLock()
	h := p.handler
	p.mu.RUnlock()
	if h != nil {
		h(p, msg)
	}
}

func (p *Platform) handleCardAction(raw []byte) {
	var ca wireCardAction
	if err := json.Unmarshal(raw, &ca); err != nil {
		return
	}
	if ca.SessionKey == "" {
		return
	}
	replyCtx := ca.ReplyCtx
	if replyCtx == "" {
		if v, ok := p.lookupReplyCtx(ca.SessionKey); ok {
			replyCtx = v
		}
	}
	rc := replyContext{SessionKey: ca.SessionKey, ReplyCtx: replyCtx}

	if strings.HasPrefix(ca.Action, "perm:") {
		var responseText string
		switch ca.Action {
		case "perm:allow":
			responseText = "allow"
		case "perm:deny":
			responseText = "deny"
		case "perm:allow_all":
			responseText = "allow all"
		default:
			return
		}
		p.dispatchAsPermissionResponse(ca.SessionKey, rc, responseText)
		return
	}
	if strings.HasPrefix(ca.Action, "askq:") {
		p.dispatchAsPermissionResponse(ca.SessionKey, rc, ca.Action)
		return
	}
	if strings.HasPrefix(ca.Action, "cmd:") {
		p.dispatchAsMessage(ca.SessionKey, rc, strings.TrimPrefix(ca.Action, "cmd:"))
		return
	}

	p.mu.RLock()
	nav := p.navHandler
	p.mu.RUnlock()
	if nav == nil {
		return
	}
	card := nav(ca.Action, ca.SessionKey)
	if card == nil {
		return
	}
	if p.hasCap(capCard) {
		_ = p.sendWire(context.Background(), map[string]any{
			"type":        "card",
			"session_key": ca.SessionKey,
			"reply_ctx":   replyCtx,
			"card":        serializeCard(card),
		})
	} else {
		_ = p.Reply(context.Background(), rc, card.RenderText())
	}
}

func (p *Platform) handleRecall(raw []byte) {
	var r wireMessageRecall
	if err := json.Unmarshal(raw, &r); err != nil || r.MsgID == "" {
		return
	}
	replyCtx, ok := p.lookupReplyCtx(r.SessionKey)
	if !ok {
		replyCtx = ""
	}
	rc := replyContext{SessionKey: r.SessionKey, ReplyCtx: replyCtx}
	msg := &core.Message{
		SessionKey: r.SessionKey,
		Platform:   p.name,
		MessageID:  r.MsgID,
		Recalled:   true,
		ReplyCtx:   rc,
	}
	p.mu.RLock()
	h := p.handler
	p.mu.RUnlock()
	if h != nil {
		h(p, msg)
	}
}

func (p *Platform) dispatchAsMessage(sessionKey string, rc replyContext, content string) {
	p.mu.RLock()
	h := p.handler
	p.mu.RUnlock()
	if h == nil {
		return
	}
	msg := &core.Message{
		SessionKey: sessionKey,
		Platform:   p.name,
		UserID:     "system",
		UserName:   "System",
		Content:    content,
		ReplyCtx:   rc,
	}
	go h(p, msg)
}

// dispatchAsPermissionResponse is the permission-callback sibling of
// dispatchAsMessage. It sets IsPermissionResponse so the engine can drop
// stale clicks (e.g. tapping an old "Allow" card after the session reset)
// instead of letting the literal "allow"/"deny" string reach the agent
// prompt stream. Mirrors the feishu/qqbot/telegram/bridge convention.
func (p *Platform) dispatchAsPermissionResponse(sessionKey string, rc replyContext, content string) {
	p.mu.RLock()
	h := p.handler
	p.mu.RUnlock()
	if h == nil {
		return
	}
	msg := &core.Message{
		SessionKey:           sessionKey,
		Platform:             p.name,
		UserID:               "system",
		UserName:             "System",
		Content:              content,
		ReplyCtx:             rc,
		IsPermissionResponse: true,
	}
	go h(p, msg)
}

func (p *Platform) Reply(ctx context.Context, replyCtx any, content string) error {
	rc, err := parseReplyCtx(replyCtx)
	if err != nil {
		return err
	}
	if ctx != nil {
		if event, stage := core.NextDelivery(ctx); event != "" {
			return p.sendNextReply(ctx, rc, event, stage, content)
		}
	}
	rc = p.answerToItsChannel(rc)
	frame := map[string]any{
		"type":        "reply",
		"session_key": rc.SessionKey,
		"reply_ctx":   rc.ReplyCtx,
		"content":     p.returnToLead(rc, content),
		"format":      "text",
	}
	if rc.Agent { // maomao fork: agent output (MarkAgentReply, history.go)
		frame["agent"] = true
	}
	return p.sendRecorded(ctx, rc, frame)
}

// answerToItsChannel (#3212): an answer goes back to the channel that asked. The session key names it
// (`cloud_web:room-<id>`, share_session_in_channel, or `cloud_web:room-<id>:<user>`); a reply context left
// over from another channel (two channels on one member: a shared per-workspace agent keeps the env of the
// turn that set it last) would post the answer into that other room. When the two disagree, the session key
// wins: it is the channel the message came in on.
func (p *Platform) answerToItsChannel(rc replyContext) replyContext {
	parts := strings.SplitN(rc.SessionKey, ":", 3)
	if len(parts) < 2 || parts[0] != p.name {
		return rc // not a channel key of this platform: nothing to compare
	}
	asked, answered := parts[1], rc.ReplyCtx
	if i := strings.Index(answered, "?"); i >= 0 { // a reply_ctx may carry a query (cloud_web:room-1?…)
		answered = answered[:i]
	}
	if asked == "" || answered == "" || asked == answered {
		return rc
	}
	slog.Warn("cloud_web: reply routed to the channel that asked, not the one in the reply context",
		"session_key", rc.SessionKey, "reply_ctx", rc.ReplyCtx)
	rc.ReplyCtx = asked
	return rc
}

// replyRefSeq numbers the ref_id of recorded replies and file receipts. replyRefEpoch keeps the
// ids of one process apart from the last one's: the gateway keeps a reply's ref_id as its
// clientKey for good (dsh/collab/cloudweb.mjs), so a counter that restarts at 1 would match a
// row from before the restart and the new reply would be dropped.
var (
	replyRefSeq   atomic.Uint64
	replyRefEpoch = time.Now().UnixNano()
)

// RecordSentMessages implements core.SentMessageRecorder: record gets the gateway id of every
// reply posted with the returned context. The gateway acks a reply frame that has a ref_id with
// preview_ack (dsh/collab/cloudweb.mjs); a gateway that does not ack records nothing.
func (p *Platform) RecordSentMessages(replyCtx any, record func(string)) any {
	switch rc := replyCtx.(type) {
	case replyContext:
		rc.recordSent = record
		return rc
	case *replyContext:
		if rc != nil {
			c := *rc
			c.recordSent = record
			return c
		}
	}
	return replyCtx
}

// sendRecorded sends frame; final replies go through the durable outbox when enabled,
// and recorded non-final replies ask the gateway for the posted id without holding up send.
func (p *Platform) sendRecorded(ctx context.Context, rc replyContext, frame map[string]any) error {
	waiter, ok := p.tp.(previewWaiter)
	if rc.final && p.outbox != nil && ok && p.supportsReplyAck() {
		return p.sendFinalReliable(ctx, rc, frame)
	}
	if rc.recordSent == nil || !ok {
		return p.sendWire(ctx, frame)
	}
	refID := fmt.Sprintf("reply-%d-%d", replyRefEpoch, replyRefSeq.Add(1))
	frame["ref_id"] = refID
	wait := waiter.expectPreviewAck(refID)
	if err := p.sendWire(ctx, frame); err != nil {
		_, _ = wait(0)
		return err
	}
	record := rc.recordSent
	go func() {
		if id, err := wait(taskCardAckTimeout); err == nil && id != "" {
			record(id)
		}
	}()
	return nil
}

// ReplyInPlace implements core.PreviewReplier (#121): the gateway overwrites the streamed
// preview with the complete text and then handles it like a reply frame.
func (p *Platform) ReplyInPlace(ctx context.Context, previewHandle any, replyCtx any, content string) error {
	h, err := parseReplyCtx(previewHandle)
	if err != nil {
		return err
	}
	rc, err := parseReplyCtx(replyCtx)
	if err != nil {
		return err
	}
	if !p.hasCap(capReplyInPlace) {
		return core.ErrNotSupported
	}
	frame := map[string]any{
		"type":           "reply",
		"session_key":    rc.SessionKey,
		"reply_ctx":      rc.ReplyCtx,
		"preview_handle": h.ReplyCtx,
		"content":        p.returnToLead(rc, content),
		"format":         "text",
	}
	if rc.Agent {
		frame["agent"] = true
	}
	return p.sendRecorded(ctx, rc, frame)
}

func (p *Platform) Send(ctx context.Context, replyCtx any, content string) error {
	return p.Reply(ctx, replyCtx, content)
}

// InlineButtonsAvailable reports whether the connected client declared buttons.
func (p *Platform) InlineButtonsAvailable(any) bool { return p.hasCap(capButtons) }

func (p *Platform) SendWithButtons(ctx context.Context, replyCtx any, content string, buttons [][]core.ButtonOption) error {
	rc, err := parseReplyCtx(replyCtx)
	if err != nil {
		return err
	}
	if !p.hasCap(capButtons) {
		return p.Reply(ctx, rc, content)
	}
	return p.sendWire(ctx, map[string]any{
		"type":        "buttons",
		"session_key": rc.SessionKey,
		"reply_ctx":   rc.ReplyCtx,
		"content":     content,
		"buttons":     buttons,
	})
}

func (p *Platform) SendCard(ctx context.Context, replyCtx any, card *core.Card) error {
	rc, err := parseReplyCtx(replyCtx)
	if err != nil {
		return err
	}
	if !p.hasCap(capCard) {
		return p.Reply(ctx, rc, card.RenderText())
	}
	return p.sendWire(ctx, map[string]any{
		"type":        "card",
		"session_key": rc.SessionKey,
		"reply_ctx":   rc.ReplyCtx,
		"card":        serializeCard(card),
	})
}

func (p *Platform) ReplyCard(ctx context.Context, replyCtx any, card *core.Card) error {
	return p.SendCard(ctx, replyCtx, card)
}

func (p *Platform) RefreshCard(ctx context.Context, sessionKey string, card *core.Card) error {
	replyCtx, ok := p.lookupReplyCtx(sessionKey)
	if !ok {
		return fmt.Errorf("cloud_web: no reply context for session %q", sessionKey)
	}
	if !p.hasCap(capCard) {
		return p.Reply(ctx, replyContext{SessionKey: sessionKey, ReplyCtx: replyCtx}, card.RenderText())
	}
	return p.sendWire(ctx, map[string]any{
		"type":        "card",
		"session_key": sessionKey,
		"reply_ctx":   replyCtx,
		"card":        serializeCard(card),
	})
}

func (p *Platform) UpdateMessage(ctx context.Context, replyCtx any, content string) error {
	rc, err := parseReplyCtx(replyCtx)
	if err != nil {
		return err
	}
	if !p.hasCap(capUpdateMessage) {
		return core.ErrNotSupported
	}
	return p.sendWire(ctx, map[string]any{
		"type":           "update_message",
		"session_key":    rc.SessionKey,
		"preview_handle": rc.ReplyCtx,
		"content":        content,
	})
}

func (p *Platform) SendPreviewStart(ctx context.Context, replyCtx any, content string) (any, error) {
	rc, err := parseReplyCtx(replyCtx)
	if err != nil {
		return nil, err
	}
	if !p.hasCap(capPreview) || !p.hasCap(capUpdateMessage) {
		return nil, core.ErrNotSupported
	}
	// maomao fork: a streaming text preview needs reply_in_place (#121). Core commits each
	// segment and the final answer through ReplyInPlace with the full text, so the gateway
	// turns the same message into a real reply (relayed to teammates, never the max_chars
	// cut). Without it a frozen preview would lose an <@teammate> hand-off, so older gateways
	// keep the progress card / sub-agent table only and text degrades to one reply per segment.
	isCard := strings.HasPrefix(content, core.ProgressCardPayloadPrefix) || strings.HasPrefix(content, core.SubTaskTablePayloadPrefix)
	if !isCard && !p.hasCap(capReplyInPlace) {
		return nil, core.ErrNotSupported
	}
	refID := fmt.Sprintf("prev-%d", time.Now().UnixNano())
	waiter, ok := p.tp.(previewWaiter)
	if !ok {
		return nil, fmt.Errorf("cloud_web: transport does not support preview_ack")
	}
	// Register before sending: a fast gateway can ack before Send returns (maomao fork).
	wait := waiter.expectPreviewAck(refID)
	if err := p.sendWire(ctx, map[string]any{
		"type":        "preview_start",
		"ref_id":      refID,
		"session_key": rc.SessionKey,
		"reply_ctx":   rc.ReplyCtx,
		"content":     content,
	}); err != nil {
		_, _ = wait(0) // drop the waiter
		return nil, err
	}
	handle, err := wait(10 * time.Second)
	if err != nil {
		return nil, err
	}
	if handle == "" { // the gateway did not create it (e.g. archived room)
		return nil, fmt.Errorf("cloud_web: gateway rejected preview")
	}
	return replyContext{SessionKey: rc.SessionKey, ReplyCtx: handle}, nil
}

func (p *Platform) DeletePreviewMessage(ctx context.Context, previewHandle any) error {
	rc, err := parseReplyCtx(previewHandle)
	if err != nil {
		return err
	}
	if !p.hasCap(capDeleteMessage) {
		return core.ErrNotSupported
	}
	return p.sendWire(ctx, map[string]any{
		"type":           "delete_message",
		"session_key":    rc.SessionKey,
		"preview_handle": rc.ReplyCtx,
	})
}

// ReportQueue implements core.QueueReporter (#1020): the gateway shows which
// of the owner's messages ("hub-<id>") wait behind this session's running turn.
func (p *Platform) ReportQueue(ctx context.Context, replyCtx any, msgIDs []string) error {
	rc, err := parseReplyCtx(replyCtx)
	if err != nil {
		return err
	}
	if !p.hasCap(capQueue) {
		return nil
	}
	if msgIDs == nil {
		msgIDs = []string{}
	}
	return p.sendWire(ctx, map[string]any{
		"type":        "queue",
		"session_key": rc.SessionKey,
		"reply_ctx":   rc.ReplyCtx,
		"msg_ids":     msgIDs,
	})
}

func (p *Platform) StartTyping(ctx context.Context, replyCtx any) (stop func()) {
	rc, err := parseReplyCtx(replyCtx)
	if err != nil || !p.hasCap(capTyping) {
		return func() {}
	}
	_ = p.sendWire(ctx, map[string]any{
		"type":        "typing_start",
		"session_key": rc.SessionKey,
		"reply_ctx":   rc.ReplyCtx,
	})
	return func() {
		_ = p.sendWire(context.Background(), map[string]any{
			"type":        "typing_stop",
			"session_key": rc.SessionKey,
			"reply_ctx":   rc.ReplyCtx,
		})
	}
}

func (p *Platform) SendImage(ctx context.Context, replyCtx any, img core.ImageAttachment) error {
	rc, err := parseReplyCtx(replyCtx)
	if err != nil {
		return err
	}
	if !p.hasCap(capImage) {
		return core.ErrNotSupported
	}
	return p.sendWire(ctx, map[string]any{
		"type":        "image",
		"session_key": rc.SessionKey,
		"reply_ctx":   rc.ReplyCtx,
		"data":        base64.StdEncoding.EncodeToString(img.Data),
		"mime_type":   img.MimeType,
		"file_name":   img.FileName,
	})
}

func (p *Platform) FileReceiptsAvailable() bool { return p.hasCap(capFileReceipt) }

func (p *Platform) SendFile(ctx context.Context, replyCtx any, file core.FileAttachment) error {
	rc, err := parseReplyCtx(replyCtx)
	if err != nil {
		return err
	}
	caps := p.caps()
	if !caps[capFile] {
		return core.ErrNotSupported
	}
	frame := map[string]any{
		"type":        "file",
		"session_key": rc.SessionKey,
		"reply_ctx":   rc.ReplyCtx,
		"data":        base64.StdEncoding.EncodeToString(file.Data),
		"mime_type":   file.MimeType,
		"file_name":   file.FileName,
	}
	if !caps[capFileReceipt] {
		return p.sendWire(ctx, frame)
	}
	waiter, ok := p.tp.(previewWaiter)
	if !ok {
		return fmt.Errorf("cloud_web: transport does not support file receipts")
	}
	refID := fmt.Sprintf("file-%d-%d", replyRefEpoch, replyRefSeq.Add(1))
	frame["ref_id"] = refID
	wait := waiter.expectPreviewAck(refID)
	if err := p.sendWire(ctx, frame); err != nil {
		_, _ = wait(0) // release the registered waiter
		return err
	}
	id, err := wait(10 * time.Second)
	if err != nil {
		return fmt.Errorf("cloud_web: file delivery unconfirmed: %w", err)
	}
	if id == "" {
		return fmt.Errorf("cloud_web: gateway rejected file")
	}
	return nil
}

func (p *Platform) SendAudio(ctx context.Context, replyCtx any, audio []byte, format string) error {
	rc, err := parseReplyCtx(replyCtx)
	if err != nil {
		return err
	}
	if !p.hasCap(capAudio) {
		return core.ErrNotSupported
	}
	return p.sendWire(ctx, map[string]any{
		"type":        "audio",
		"session_key": rc.SessionKey,
		"reply_ctx":   rc.ReplyCtx,
		"data":        base64.StdEncoding.EncodeToString(audio),
		"format":      format,
	})
}

func (p *Platform) ReconstructReplyCtx(sessionKey string) (any, error) {
	if !p.hasCap(capReconstructReply) {
		return nil, fmt.Errorf("cloud_web: reconstruct_reply not supported by gateway")
	}
	replyCtx, ok := p.lookupReplyCtx(sessionKey)
	if !ok {
		// A hub room is addressed by its id (rh/cloudweb.py and dsh/collab/cloudweb.mjs accept
		// reply_ctx "room-<id>"), like Discord rebuilds from the channel id: a room this bridge
		// only posted to (a team workspace, team watch nudge) has no inbound message stored.
		room, isRoom := p.roomFromSessionKey(sessionKey)
		if !isRoom {
			return nil, fmt.Errorf("cloud_web: no stored reply context for session %q", sessionKey)
		}
		replyCtx = room
	}
	return replyContext{SessionKey: sessionKey, ReplyCtx: replyCtx}, nil
}

func (p *Platform) sendWire(ctx context.Context, msg map[string]any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	p.displayMentions(msg)
	return p.tp.Send(ctx, msg)
}

func parseReplyCtx(v any) (replyContext, error) {
	switch rc := v.(type) {
	case replyContext:
		return rc, nil
	case *replyContext:
		if rc == nil {
			return replyContext{}, fmt.Errorf("cloud_web: nil reply context")
		}
		return *rc, nil
	default:
		return replyContext{}, fmt.Errorf("cloud_web: invalid reply context type %T", v)
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
