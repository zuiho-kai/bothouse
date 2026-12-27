package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// DefaultMaxAttachmentSize is the default per-attachment size limit (50 MiB)
// applied by the /send API and `cc-connect send` when max_attachment_size_mb
// is unset. Exported so cmd/cc-connect can resolve the same default.
const DefaultMaxAttachmentSize int64 = 50 << 20

// APIServer exposes a local Unix socket API for external tools (e.g. cron jobs)
// to send messages to active sessions.
type APIServer struct {
	socketPath string
	dataDir    string
	listener   net.Listener
	server     *http.Server
	mux        *http.ServeMux
	engines    map[string]*Engine // project name → engine
	cron       *CronScheduler
	timer      *TimerScheduler
	relay      *RelayManager
	// maxAttachmentBytes caps the raw size of a single attachment accepted by
	// /send; the request body limit in handleSend is derived from it (base64
	// expansion + envelope). Defaults to DefaultMaxAttachmentSize.
	maxAttachmentBytes int64
	mu                 sync.RWMutex
	inputs             inputStore
	desktopChatEvents  *roleEventBroker
	// featureList: `bothouse features list` (management_features.go)
	featureList func() (FeatureList, error)
	// watch: the handoff watch on the team workspace engine (team_watch.go startHandoffWatch).
	watch handoffWatchRun
	// followStop ends runLeadFollow (team_workspace_api.go) at Stop.
	followStop chan struct{}
	followOnce sync.Once
	// identity.sock (identity_api.go): caller tokens for roles under another system account
	identityLn  net.Listener
	identitySrv *http.Server
	// member.sock (member_socket.go): /member for roles under another system account, gated by peer uid
	// plus a caller token; api.sock stays 0600 and keeps full control of the bridge.
	memberLn  net.Listener
	memberSrv *http.Server
}

// SendRequest is the JSON body for POST /send.
//
// Audios and Videos are kept separate from Files so the engine can
// dispatch them to AudioSender / VideoSender (native voice / video
// bubble) instead of FileSender (generic file download). The fields
// reuse FileAttachment as the wire format because audio/video clips
// are byte blobs with a name + mime — the dedicated typing happens at
// the dispatch layer in engine.go. See cc-connect internal task
// t-20260615-cqjbk1.
type SendRequest struct {
	TaskText         *TaskTextRequest  `json:"task_text,omitempty"`
	Project          string            `json:"project"`
	SessionKey       string            `json:"session_key"`
	Message          string            `json:"message"`
	WorkDir          string            `json:"work_dir,omitempty"`
	CWD              string            `json:"cwd,omitempty"`
	TTSText          string            `json:"tts_text,omitempty"`
	Images           []ImageAttachment `json:"images,omitempty"`
	Files            []FileAttachment  `json:"files,omitempty"`
	Audios           []FileAttachment  `json:"audios,omitempty"`
	Videos           []FileAttachment  `json:"videos,omitempty"`
	AtUsers          []string          `json:"at_users,omitempty"`
	AtAll            bool              `json:"at_all,omitempty"`
	ReplyToMessageID string            `json:"reply_to_message_id,omitempty"`
	// DM (maomao fork): send to the private chat with the user in admin_from instead of
	// SessionKey; the server opens or reuses that chat first.
	DM bool `json:"dm,omitempty"`
	// DMTo (with DM): the user to message instead of the owner (#1352); must be in the server.
	DMTo string `json:"dm_to,omitempty"`
	// FromSession (with DM): the caller's own session (CC_SESSION_KEY), used to see who started the
	// running turn and which server it is in. Not a send target.
	FromSession string `json:"from_session,omitempty"`
	// SessionFromEnv: the CLI filled SessionKey from its own session (no -s). A workspace's
	// images/files then go to the chat channel that owns the workspace (sendTargetForAttachments).
	SessionFromEnv bool `json:"session_from_env,omitempty"`
	// Handoff (with SessionFromEnv): the workspace task the calling process was started for
	// (CC_HANDOFF). Its attachments move to the chat channel only while that task is in work.
	Handoff string `json:"handoff,omitempty"`
	// ETAMins: the workspace's estimate of the task's run time in minutes (send --eta); it sets
	// the task's check time, and a send with only this field is allowed.
	ETAMins int `json:"eta_mins,omitempty"`
	// Experience: append the related team lessons and the hand-back rule (team_experience.go).
	Experience bool `json:"experience,omitempty"`
	// Channel: send to the channel with this name in the server of FromSession instead of
	// SessionKey (send_channel.go). Not found or ambiguous is an error; nothing is sent.
	Channel string `json:"channel,omitempty"`
	// MentionAssigner: the board item this message delivers the result of (th ok with
	// attachments). The text opens with the mention of whoever set that task (#988).
	MentionAssigner int `json:"mention_assigner,omitempty"`
	// BoardID: optional task board item ID used to prefix sanitized ASCII filenames for video
	// attachments (falls back to MentionAssigner when unset). #2200.
	BoardID int `json:"board_id,omitempty"`
	// VideoLabels: optional per-video version labels sent right before each video attachment (#2200).
	VideoLabels []string `json:"video_labels,omitempty"`
	// ForTask: the board item this message is for (`send --for N`). With no -s/--channel the bridge
	// posts it to that task's owner chat; with one, a target that is not the owner chat, the task's
	// forum thread or a workspace is refused (sendTaskTargetProblem). A workspace process's sends
	// are held to the task of its CC_HANDOFF the same way, and --board-id / --mention-assigner name
	// the task too.
	ForTask int `json:"for_task,omitempty"`
	// CrossChannel: the sender says this message for a task goes to another chat on purpose.
	CrossChannel bool `json:"cross_channel,omitempty"`
	// AskUser: explicit human decision/answer prompt from the lead in the chat channel (#2091).
	// Allows human mentions in this message (auto-mentioning the owner if none is written).
	AskUser bool `json:"ask_user,omitempty"`
}

// NewAPIServer creates an API server on a Unix socket.
func NewAPIServer(dataDir string) (*APIServer, error) {
	sockDir := filepath.Join(dataDir, "run")
	if err := os.MkdirAll(sockDir, 0o755); err != nil {
		return nil, fmt.Errorf("create run dir: %w", err)
	}
	sockPath := filepath.Join(sockDir, "api.sock")

	listener, err := listenOwnedUnixSocket(sockPath)
	if err != nil {
		return nil, fmt.Errorf("listen unix socket: %w", err)
	}
	if err := os.Chmod(sockPath, 0o600); err != nil {
		_ = listener.Close()
		return nil, fmt.Errorf("chmod socket: %w", err)
	}

	s := &APIServer{
		socketPath:         sockPath,
		dataDir:            dataDir,
		listener:           listener,
		mux:                http.NewServeMux(),
		engines:            make(map[string]*Engine),
		maxAttachmentBytes: DefaultMaxAttachmentSize,
		desktopChatEvents:  newRoleEventBroker(),
	}
	activeAPISocket.Store(sockPath)
	s.mux.HandleFunc("/send", s.handleSend)
	s.mux.HandleFunc("/task-text", s.handleTaskText)
	s.mux.HandleFunc("/events", s.handleEvents) // unified event stream (events.go)
	s.mux.HandleFunc("/progress", s.handlePublicProgress)
	s.mux.HandleFunc("/progress/run", s.handleProgressRun) // CLI fetches the turn token the prompt no longer carries
	s.mux.HandleFunc("/task", s.handleTask)
	s.mux.HandleFunc("/task/accept", s.handleTaskAccept)
	s.mux.HandleFunc("/task/assign", s.handleTaskAssign)
	s.mux.HandleFunc("/task/artifact", s.handleTaskArtifact)
	s.mux.HandleFunc("/task/rework", s.handleTaskRework)
	s.mux.HandleFunc("/task/events", s.handleTaskEvents)
	s.mux.HandleFunc("/task/events/source", s.handleTaskEvents)
	s.mux.HandleFunc("/task/events/ack", s.handleTaskEvents)
	s.mux.HandleFunc("/handoff/status", s.handleHandoffStatus)
	s.mux.HandleFunc("/handoff/show", s.handleHandoffShow)
	s.mux.HandleFunc("/handoff/switch", s.handleHandoffSwitch)
	s.mux.HandleFunc("/sessions", s.handleSessions)
	s.mux.HandleFunc("/channel/history", s.handleChannelHistory) // local scripts read a channel without a platform token (api_history.go)
	s.mux.HandleFunc("/input", s.handleInput)
	s.mux.HandleFunc("/desktop-chat", s.handleDesktopChat)
	s.mux.HandleFunc("/desktop-chat/events", s.handleDesktopChatEvents)
	s.mux.HandleFunc("/member", s.handleMember)            // `bothouse member`: personal dirs and own GitHub auth (member_workspace.go)
	s.mux.HandleFunc("/wake", s.handleWake)                // run one turn from a hook/script (api_wake.go)
	s.mux.HandleFunc("/stop-blocked", s.handleStopBlocked) // a Stop hook blocked a reply draft (api_stop_draft.go)
	s.mux.HandleFunc("/input/", s.handleInputLookup)
	s.mux.HandleFunc("/model/info", s.handleModelInfo) // maomao fork: agents switch their own model
	s.mux.HandleFunc("/model/set", s.handleModelSet)
	s.mux.HandleFunc("/proactive/level", s.handleProactiveLevel)      // #2313: `bothouse proactive level` (proactive_level.go)
	s.mux.HandleFunc("/session/new", s.handleSessionNew)              // `cc-connect session new --after-turn` (session_reset.go)
	s.mux.HandleFunc("/channel/create", s.handleChannelCreate)        // `bothouse channel create` (team_channel.go)
	s.mux.HandleFunc("/team/workspace/new", s.handleTeamWorkspaceNew) // team mode D (team_workspace_api.go)
	s.mux.HandleFunc("/team/workspace/list", s.handleTeamWorkspaceList)
	s.mux.HandleFunc("/team/workspace/claim", s.handleTeamWorkspaceClaim)
	s.mux.HandleFunc("/team/workspace/park", s.handleTeamWorkspacePark)
	s.mux.HandleFunc("/team/workspace/delete", s.handleTeamWorkspaceDelete)
	s.mux.HandleFunc("/team/workspace/exit", s.handleTeamWorkspaceExit)
	s.mux.HandleFunc("/team/workspace/check", s.handleTeamWorkspaceCheck)
	s.mux.HandleFunc("/team/task/transition", s.handleTeamTaskTransition)
	s.mux.HandleFunc("/team/watch", s.handleTeamIdleWatch)
	s.mux.HandleFunc("/team/report/verdict", s.handleTeamReportVerdict) // th ok / th no on a held [report] (team_report_accept.go)
	s.mux.HandleFunc("/version", handleSocketVersion)                   // update self-check probe without management
	s.mux.HandleFunc("/update", handleSocketUpdate)                     // `bothouse update` while bothouse is running
	// `bothouse features list` (management_features.go)
	s.mux.HandleFunc("/features", s.handleFeatures)
	s.mux.HandleFunc("/cron/add", s.handleCronAdd)
	s.mux.HandleFunc("/cron/list", s.handleCronList)
	s.mux.HandleFunc("/cron/info", s.handleCronInfo)
	s.mux.HandleFunc("/cron/edit", s.handleCronEdit)
	s.mux.HandleFunc("/cron/del", s.handleCronDel)
	s.mux.HandleFunc("/timer/add", s.handleTimerAdd)
	s.mux.HandleFunc("/timer/list", s.handleTimerList)
	s.mux.HandleFunc("/timer/info", s.handleTimerInfo)
	s.mux.HandleFunc("/timer/del", s.handleTimerDel)
	s.mux.HandleFunc("/cron/exec", s.handleCronExec)
	s.mux.HandleFunc("/cron/run", s.handleCronExec)
	s.mux.HandleFunc("/relay/send", s.handleRelaySend)
	s.mux.HandleFunc("/relay/discuss", s.handleDiscussion)
	s.mux.HandleFunc("/relay/bind", s.handleRelayBind)
	s.mux.HandleFunc("/relay/binding", s.handleRelayBinding)
	s.mux.HandleFunc("/tap", s.handleTap) // bridge tool calls from `bothouse mcp-tap` (api_tap.go)

	return s, nil
}

func (s *APIServer) RegisterEngine(name string, e *Engine) {
	s.mu.Lock()
	s.engines[name] = e
	if s.relay != nil {
		s.relay.RegisterEngine(name, e)
	}
	s.mu.Unlock()
	s.rewatchIfServing() // a hot-loaded project may now own the team workspaces
}

func (s *APIServer) SetRelayManager(rm *RelayManager) {
	s.relay = rm
}

func (s *APIServer) SetCronScheduler(cs *CronScheduler) {
	s.cron = cs
}

func (s *APIServer) SetTimerScheduler(ts *TimerScheduler) {
	s.timer = ts
}

// SetMaxAttachmentSize overrides the per-attachment size limit (bytes) used by
// /send. Non-positive values are ignored so the default is retained. Safe to
// call at any time, including from the config reload path: it is guarded by
// s.mu because handleSend reads the limit concurrently.
func (s *APIServer) SetMaxAttachmentSize(bytes int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if bytes > 0 {
		s.maxAttachmentBytes = bytes
	}
}

// sendBodyEnvelope is the slack added on top of the base64-expanded attachment
// limit when sizing the /send request body: it covers the JSON envelope (field
// names, message text, metadata) and a few sub-limit attachments.
const sendBodyEnvelope int64 = 8 << 20 // 8 MiB

// sendBodyLimit returns the maximum accepted /send request body size in bytes.
// It is derived from the per-attachment limit to accommodate base64 expansion
// (~4/3) plus envelope slack, falling back to DefaultMaxAttachmentSize when no
// limit has been set (e.g. APIServer zero value in tests). Callers in hot paths
// (handleSend) run concurrently with SetMaxAttachmentSize, so the read is
// guarded by s.mu.
func (s *APIServer) sendBodyLimit() int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	limit := s.maxAttachmentBytes
	if limit <= 0 {
		limit = DefaultMaxAttachmentSize
	}
	return limit*4/3 + sendBodyEnvelope
}

func (s *APIServer) Start() {
	// The platforms are added by now (main starts every engine first) and nothing is served yet.
	s.startHandoffWatch()
	s.followStop = make(chan struct{})
	go s.runLeadFollow(s.followStop)
	s.startIdentitySocket()
	s.startMemberSocket()
	s.server = &http.Server{Handler: s.mux, ConnContext: withPeerConn}
	go func() {
		if err := s.server.Serve(s.listener); err != nil && err != http.ErrServerClosed {
			slog.Error("api server error", "error", err)
		}
	}()
	slog.Info("api server started", "socket", s.socketPath)
}

func (s *APIServer) Stop() {
	if s.followStop != nil {
		s.followOnce.Do(func() { close(s.followStop) })
	}
	s.watch.mu.Lock()
	s.watch.serving = false
	s.watch.stopLocked()
	s.watch.mu.Unlock()
	if s.server != nil {
		if err := s.server.Close(); err != nil && err != http.ErrServerClosed {
			slog.Debug("api server close failed", "error", err)
		}
	} else if s.listener != nil {
		_ = s.listener.Close()
	}
	s.stopIdentitySocket()
	s.stopMemberSocket()
	stopTapBrowsersForDataDir(s.dataDir)
}

func apiJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Error("api server: write JSON failed", "error", err)
	}
}

// applySendETA records send --eta: the calling workspace's estimate for the task it was started
// for (CC_HANDOFF), as that task's check time. false: an error was written.
func (s *APIServer) applySendETA(w http.ResponseWriter, req SendRequest) bool {
	s.mu.RLock()
	engine := s.engines[req.Project]
	if engine == nil && req.Project == "" && len(s.engines) == 1 {
		for _, e := range s.engines {
			engine = e
		}
	}
	s.mu.RUnlock()
	if engine == nil {
		http.Error(w, "--eta: project not found", http.StatusBadRequest)
		return false
	}
	if _, err := engine.SetHandoffCheckEvery(req.FromSession, req.Handoff, req.ETAMins); err != nil {
		http.Error(w, "--eta: "+err.Error()+" (run it inside the workspace that holds the task)", http.StatusConflict)
		return false
	}
	return true
}

func (s *APIServer) handleSend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}

	// Attachments travel base64-encoded inside the JSON body (~4/3 expansion)
	// plus the request envelope, so size the reader to fit one max-size
	// attachment with overhead to spare. The previous hard-coded 52 MB cap was
	// smaller than a single 50 MB attachment after base64 encoding and would
	// reject valid sends; deriving it from maxAttachmentBytes keeps the body
	// limit in step with the configured attachment limit.
	var req SendRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, s.sendBodyLimit())).Decode(&req); err != nil {
		http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	if req.ETAMins > 0 {
		if !s.applySendETA(w, req) {
			return
		}
		if req.Message == "" && strings.TrimSpace(req.TTSText) == "" && len(req.Images) == 0 && len(req.Files) == 0 && len(req.Audios) == 0 && len(req.Videos) == 0 {
			apiJSON(w, http.StatusOK, map[string]string{"status": "ok"})
			return
		}
	}
	if req.Message == "" && strings.TrimSpace(req.TTSText) == "" && len(req.Images) == 0 && len(req.Files) == 0 && len(req.Audios) == 0 && len(req.Videos) == 0 {
		http.Error(w, "message, tts_text, or attachment is required", http.StatusBadRequest)
		return
	}

	s.mu.RLock()
	var engine *Engine
	var ok bool
	if req.Project != "" {
		engine, ok = s.engines[req.Project]
	} else if len(s.engines) == 1 {
		// No project specified and only one engine: use it by default.
		// Do NOT silently fall back when a non-empty project name is unknown —
		// that misroutes the message to the wrong engine. Mirrors the resolve
		// pattern in webhook.go and handleCronAdd.
		for _, e := range s.engines {
			engine = e
			ok = true
		}
	}
	s.mu.RUnlock()

	if !ok {
		if req.Project == "" {
			http.Error(w, "project is required (multiple projects configured)", http.StatusBadRequest)
			return
		}
		http.Error(w, fmt.Sprintf("project %q not found", req.Project), http.StatusNotFound)
		return
	}

	if req.TaskText != nil && (req.Message == "" || req.WorkDir != "" || req.CWD != "" || req.DM || req.AtAll || len(req.AtUsers)+len(req.Images)+len(req.Files)+len(req.Audios)+len(req.Videos) != 0 || req.TTSText != "" || req.ReplyToMessageID != "") {
		http.Error(w, "task text requires plain text and an explicit target", http.StatusBadRequest)
		return
	}
	workDir := req.WorkDir
	if workDir == "" {
		workDir = req.CWD
	}
	if req.ReplyToMessageID != "" && (req.SessionKey == "" || strings.TrimSpace(req.Message) == "" || workDir != "" || req.DM) {
		http.Error(w, "native reply requires text and an explicit conversation without cwd or dm", http.StatusBadRequest)
		return
	}
	// explicitTarget: the caller named another conversation (--channel or -s), so the reply says
	// which channel the message really went to.
	explicitTarget := !req.DM && !req.SessionFromEnv && req.SessionKey != "" && req.TaskText == nil
	if strings.TrimSpace(req.Channel) != "" {
		if req.DM || req.SessionKey != "" || workDir != "" || req.TaskText != nil || req.ReplyToMessageID != "" {
			http.Error(w, "--channel cannot be combined with --session, --dm, --cwd, --task or --reply-to", http.StatusBadRequest)
			return
		}
		key, _, err := engine.ChannelSessionByName(req.FromSession, req.Channel)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		req.SessionKey, explicitTarget = key, true
	}
	dmUserID, dmNote := "", ""
	if req.DM {
		if workDir != "" {
			http.Error(w, "--dm cannot be combined with --cwd", http.StatusBadRequest)
			return
		}
		key, user, err := engine.OpenDMSessionFor(req.FromSession, req.DMTo)
		dmUserID = user
		if err != nil && engine.isDMRefused(err) {
			key, err, dmNote = "", nil, "refused-at-open"
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		req.SessionKey = key
	}
	if req.Experience {
		msg, err := engine.WithExperience(req.Message)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		req.Message = msg
	}
	// #1857: the caller's own session, before the target is moved below; a running scheduled
	// turn there sends through the proactive outbox.
	proactiveFrom := req.FromSession
	if proactiveFrom == "" && req.SessionFromEnv {
		proactiveFrom = req.SessionKey
	}
	// Where a task's message goes is the bridge's call, from the task's owner chat (11-25 #2010).
	if req.ForTask > 0 && req.SessionKey == "" && !req.DM && req.TaskText == nil {
		owner, err := engine.taskOwnerChat(engine.boardItemByID(req.ForTask))
		if err != nil {
			http.Error(w, "not sent: "+err.Error(), http.StatusConflict)
			return
		}
		req.SessionKey, explicitTarget = owner, true
	}
	replyBoard := 0 // the task this message is for, when it goes to a chat (not a workspace): its ids are recorded
	if !req.DM && req.TaskText == nil {
		id := engine.sendTaskOf(req.ForTask, req.BoardID, req.MentionAssigner, req.FromSession, req.SessionKey, req.Handoff)
		if why := engine.sendTaskTargetProblem(id, req.SessionKey, req.CrossChannel); why != "" {
			http.Error(w, why, http.StatusConflict)
			return
		}
		if id > 0 && !engine.isWorkspaceKey(teamChatKey(req.SessionKey)) {
			replyBoard = id
		}
	}
	if why := workspaceProductProblem(engine, req.FromSession, req.SessionKey, len(req.Images)+len(req.Files)+len(req.Audios)+len(req.Videos) > 0 || strings.TrimSpace(req.TTSText) != ""); why != "" {
		http.Error(w, why, http.StatusConflict)
		return
	}
	rawMessage := req.Message
	var allowHumans []string
	var recordMentionUsers []string
	if req.MentionAssigner > 0 && req.Message != "" {
		msg, mentionUser := engine.prepareAssignerMentionFor(req.SessionKey, req.MentionAssigner, req.Message)
		req.Message = msg
		if mentionUser != "" {
			allowHumans = append(allowHumans, mentionUser)
			recordMentionUsers = append(recordMentionUsers, mentionUser)
		}
	}
	if req.AskUser {
		msg, askUsers := engine.prepareAskUserMention(req.SessionKey, req.Message, req.AtUsers, req.MentionAssigner)
		req.Message = msg
		if len(askUsers) > 0 {
			allowHumans = append(allowHumans, askUsers...)
			recordMentionUsers = append(recordMentionUsers, askUsers...)
		}
	}
	// #1866: one door for every way a scheduled turn can post — text, images/files, audio, video
	// and TTS. Before this, a voice message sent with `--audio` slipped past the outbox.
	if ob := engine.outbox(); ob != nil && proactiveFrom != "" && req.TaskText == nil {
		if why := ob.checkSend(proactiveFrom, req.SessionKey, req.Message); why != "" {
			slog.Info("proactive: send refused", "from", proactiveFrom, "to", req.SessionKey, "why", why)
			http.Error(w, why, http.StatusTooManyRequests)
			return
		}
	}
	// proactiveSent records a delivery from a running scheduled turn (the outbox counts it and,
	// while min gap is on, holds the chat's next proactive message for two hours).
	proactiveSent := func() {
		if ob := engine.outbox(); ob != nil && proactiveFrom != "" {
			ob.deliveredFrom(proactiveFrom, req.SessionKey)
		}
	}
	boardID := req.BoardID
	if boardID <= 0 {
		boardID = req.MentionAssigner
	}
	if req.Message != "" || len(req.Images) > 0 || len(req.Files) > 0 {
		if req.TaskText != nil {
			req.TaskText.Text, req.TaskText.SessionKey = req.Message, req.SessionKey
			d, err := engine.SendTaskText(r.Context(), *req.TaskText)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			apiJSON(w, http.StatusAccepted, d)
			return
		}
		var err error
		if dmNote == "refused-at-open" {
			err, dmNote = errDMRefusedAtOpen, ""
		} else {
			err = engine.SendToSessionWithOptions(req.SessionKey, req.Message, req.Images, req.Files, SendOptions{
				WorkDir:            workDir,
				AtUsers:            req.AtUsers,
				AtAll:              req.AtAll,
				ReplyToMessageID:   req.ReplyToMessageID,
				AllowHumanMentions: allowHumans,
				BoardID:            boardID,
				VideoLabels:        req.VideoLabels,
				ReplyBoard:         replyBoard,
			})
		}
		if err != nil && req.DM && (err == errDMRefusedAtOpen || engine.isDMRefused(err)) {
			// #1352: the person does not accept DMs from server members. Same person, no settings change:
			// a private thread in the conversation's channel that only they (and moderators) can see.
			key, _, terr := engine.dmFallbackThread(req.FromSession, dmUserID)
			if terr != nil {
				http.Error(w, fmt.Sprintf("--dm: %s does not accept direct messages from server members (the platform refused the DM), "+
					"and a private thread could not be opened either (%v). Nothing was sent. Do not ask them to change their privacy settings; "+
					"tell them in the chat that the private message could not be delivered, without the private content, "+
					"and let them do the private step themselves (for example run the login in their own terminal).", dmUserID, terr), http.StatusBadRequest)
				return
			}
			req.SessionKey = key
			err = engine.SendToSessionWithOptions(key, "<@"+dmUserID+"> "+req.Message, req.Images, req.Files, SendOptions{
				AllowHumanMentions: []string{dmUserID},
				BoardID:            boardID,
				VideoLabels:        req.VideoLabels,
			})
			dmNote = "The DM was refused (this person does not accept DMs from server members), so it was sent in a private thread only they and server moderators can see."
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		for _, u := range recordMentionUsers {
			engine.recordHumanMention(req.SessionKey, u, req.MentionAssigner)
		}
		proactiveSent()
		if req.CrossChannel && !req.DM {
			engine.crossChannelWake(req.FromSession, req.SessionKey, req.Message)
		}
		if req.MentionAssigner > 0 && !req.DM && req.TaskText == nil {
			wakeAssignerOnPass(engine, engine.name, teamChatKey(req.SessionKey), req.MentionAssigner, engine.boardItemByID(req.MentionAssigner), "", rawMessage, false, false)
		}
	}

	if len(req.Audios) > 0 {
		if err := engine.SendAudiosToSession(req.SessionKey, req.Audios); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		proactiveSent()
	}

	if len(req.Videos) > 0 {
		if err := engine.SendVideosToSessionWithOptions(req.SessionKey, req.Videos, SendOptions{BoardID: boardID, VideoLabels: req.VideoLabels, ReplyBoard: replyBoard}); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		proactiveSent()
	}

	if strings.TrimSpace(req.TTSText) != "" {
		if err := engine.SendTTSToSession(req.SessionKey, req.TTSText); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		proactiveSent()
	}

	if dmNote != "" {
		apiJSON(w, http.StatusOK, map[string]string{"status": "ok", "note": dmNote})
		return
	}
	if explicitTarget {
		if id, name, ok := engine.sentChannel(req.SessionKey); ok {
			apiJSON(w, http.StatusOK, map[string]string{"status": "ok", "channel_id": id, "channel_name": name})
			return
		}
	}
	apiJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// errDMRefusedAtOpen: the platform refused even opening the DM channel (Discord 50007 on create).
var errDMRefusedAtOpen = errors.New("the DM was refused")

func (s *APIServer) handleSessions(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	type sessionInfo struct {
		Project    string `json:"project"`
		SessionKey string `json:"session_key"`
		Platform   string `json:"platform"`
	}

	var result []sessionInfo
	for name, e := range s.engines {
		e.interactiveMu.Lock()
		for key, state := range e.interactiveStates {
			if state.platform != nil {
				result = append(result, sessionInfo{
					Project:    name,
					SessionKey: key,
					Platform:   state.platform.Name(),
				})
			}
		}
		e.interactiveMu.Unlock()
	}

	apiJSON(w, http.StatusOK, result)
}

// ── Cron API ───────────────────────────────────────────────────

// CronAddRequest is the JSON body for POST /cron/add.
type CronAddRequest struct {
	Project     string            `json:"project"`
	SessionKey  string            `json:"session_key"`
	CronExpr    string            `json:"cron_expr"`
	Event       string            `json:"event,omitempty"` // event trigger instead of a schedule (cron_event.go)
	Match       map[string]string `json:"match,omitempty"`
	Prompt      string            `json:"prompt"`
	Exec        string            `json:"exec"`
	WorkDir     string            `json:"work_dir"`
	Description string            `json:"description"`
	Silent      *bool             `json:"silent,omitempty"`
	Mute        bool              `json:"mute,omitempty"`       // post nothing (start notice and output)
	OwnerOnly   bool              `json:"owner_only,omitempty"` // no teammate stands in during a cooldown (CronJob.OwnerOnly)
	Poll        bool              `json:"poll,omitempty"`       // exec is a check script; prompt (optional) is what the agent gets on a change
	SessionMode string            `json:"session_mode,omitempty"`
	Mode        string            `json:"mode,omitempty"`
	Model       string            `json:"model,omitempty"` // new_per_run only (CronJob.Model)
	TimeoutMins *int              `json:"timeout_mins,omitempty"`
}

func (s *APIServer) handleCronAdd(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if s.cron == nil {
		http.Error(w, "cron scheduler not available", http.StatusServiceUnavailable)
		return
	}

	var req CronAddRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	if req.CronExpr == "" && strings.TrimSpace(req.Event) == "" {
		http.Error(w, "cron_expr or event is required", http.StatusBadRequest)
		return
	}
	if req.Prompt == "" && req.Exec == "" {
		http.Error(w, "either prompt or exec is required", http.StatusBadRequest)
		return
	}
	if req.Poll && req.Exec == "" {
		http.Error(w, "poll needs exec (the check script)", http.StatusBadRequest)
		return
	}
	if req.Prompt != "" && req.Exec != "" && !req.Poll {
		http.Error(w, "prompt and exec are mutually exclusive", http.StatusBadRequest)
		return
	}

	// Resolve project: use provided, or pick single engine
	// The wizard can add this fixed built-in over the running bridge's socket.
	// Never auto-attach it to the only engine, or require one in a team.
	forumNight := req.SessionKey == forumNightSession && req.Exec == forumNightExec &&
		req.Description == forumCronDesc && req.Mute && !req.Poll && req.Event == ""
	project := req.Project
	if project == "" && !forumNight {
		s.mu.RLock()
		if len(s.engines) == 1 {
			for name := range s.engines {
				project = name
			}
		}
		s.mu.RUnlock()
	}
	if project == "" && !forumNight {
		http.Error(w, "project is required (multiple projects configured)", http.StatusBadRequest)
		return
	}

	// Resolve session_key: use provided, or auto-detect from active sessions
	sessionKey := req.SessionKey
	if sessionKey == "" {
		s.mu.RLock()
		engine := s.engines[project]
		s.mu.RUnlock()
		if engine != nil {
			keys := engine.ActiveSessionKeys()
			if len(keys) == 1 {
				sessionKey = keys[0]
				slog.Debug("auto-detected session_key for cron job", "session_key", sessionKey)
			}
		}
	}
	if sessionKey == "" {
		http.Error(w, "session_key is required: set CC_SESSION_KEY env, pass --session-key, or ensure exactly one active session exists", http.StatusBadRequest)
		return
	}

	if err := jobModelNeedsNewSession(req.Model, req.SessionMode, req.Exec); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	job := &CronJob{
		ID:          GenerateCronID(),
		Project:     project,
		SessionKey:  sessionKey,
		CronExpr:    req.CronExpr,
		Event:       strings.TrimSpace(req.Event),
		Match:       req.Match,
		Prompt:      req.Prompt,
		Exec:        req.Exec,
		WorkDir:     req.WorkDir,
		Description: req.Description,
		Enabled:     true,
		Silent:      req.Silent,
		Mute:        req.Mute,
		Poll:        req.Poll,
		OwnerOnly:   req.OwnerOnly,
		SessionMode: NormalizeCronSessionMode(req.SessionMode),
		Mode:        req.Mode,
		Model:       strings.TrimSpace(req.Model),
		TimeoutMins: req.TimeoutMins,
	}
	job.CreatedAt = time.Now()

	if err := CheckAntiSpinCron(job); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.cron.AddJob(job); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	apiJSON(w, http.StatusOK, job)
}

func (s *APIServer) handleCronList(w http.ResponseWriter, r *http.Request) {
	if s.cron == nil {
		http.Error(w, "cron scheduler not available", http.StatusServiceUnavailable)
		return
	}

	project := r.URL.Query().Get("project")
	var jobs []*CronJob
	if project != "" {
		jobs = s.cron.Store().ListByProject(project)
	} else {
		jobs = s.cron.Store().List()
	}

	apiJSON(w, http.StatusOK, jobs)
}

func (s *APIServer) handleCronDel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if s.cron == nil {
		http.Error(w, "cron scheduler not available", http.StatusServiceUnavailable)
		return
	}

	var req struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	if req.ID == "" {
		http.Error(w, "id is required", http.StatusBadRequest)
		return
	}

	if s.cron.RemoveJob(req.ID) {
		apiJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	} else {
		http.Error(w, fmt.Sprintf("job %q not found", req.ID), http.StatusNotFound)
	}
}

func (s *APIServer) handleCronExec(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if s.cron == nil {
		http.Error(w, "cron scheduler not available", http.StatusServiceUnavailable)
		return
	}

	var req struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	if req.ID == "" {
		http.Error(w, "id is required", http.StatusBadRequest)
		return
	}

	if err := s.cron.RunJobNow(req.ID); err != nil {
		if errors.Is(err, ErrCronJobNotFound) {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		if errors.Is(err, ErrCronQuotaExhausted) { // #2877: refused, not broken; the CLI exits with its own code
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	apiJSON(w, http.StatusAccepted, map[string]string{
		"id":     req.ID,
		"status": "triggered",
	})
}

func (s *APIServer) handleCronInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	if s.cron == nil {
		http.Error(w, "cron scheduler not available", http.StatusServiceUnavailable)
		return
	}

	id := r.URL.Query().Get("id")
	if id == "" {
		http.Error(w, "id is required", http.StatusBadRequest)
		return
	}

	job := s.cron.store.Get(id)
	if job == nil {
		http.Error(w, fmt.Sprintf("job %q not found", id), http.StatusNotFound)
		return
	}

	apiJSON(w, http.StatusOK, job)
}

func (s *APIServer) handleCronEdit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if s.cron == nil {
		http.Error(w, "cron scheduler not available", http.StatusServiceUnavailable)
		return
	}

	var req struct {
		ID    string `json:"id"`
		Field string `json:"field"`
		Value any    `json:"value"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	if req.ID == "" {
		http.Error(w, "id is required", http.StatusBadRequest)
		return
	}
	if req.Field == "" {
		http.Error(w, "field is required", http.StatusBadRequest)
		return
	}
	if req.Value == nil {
		http.Error(w, "value is required", http.StatusBadRequest)
		return
	}

	// The same anti-spin check as /cron/add: an edit must not turn a job into one add refuses.
	if job := s.cron.Store().Get(req.ID); job != nil {
		if edited, err := EditedCronJob(job, req.Field, req.Value); err == nil {
			if err := CheckAntiSpinCron(edited); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
	}
	if err := s.cron.UpdateJob(req.ID, req.Field, req.Value); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Return updated job
	job := s.cron.Store().Get(req.ID)
	apiJSON(w, http.StatusOK, job)
}

// ── Timer API ─────────────────────────────────────────────────

// jobModelNeedsNewSession: a job's own model only applies to a fresh session each run (the
// shared chat session stays on the chat's model), and a shell job has no model at all.
func jobModelNeedsNewSession(model, sessionMode, execCmd string) error {
	if strings.TrimSpace(model) == "" {
		return nil
	}
	if execCmd != "" && sessionMode == "" {
		return fmt.Errorf("model is for prompt jobs; a shell job does not call a model")
	}
	if NormalizeCronSessionMode(sessionMode) != "new_per_run" {
		return fmt.Errorf("model needs session_mode new-per-run: a shared session stays on the chat's model")
	}
	return nil
}

// TimerAddRequest is the JSON body for POST /timer/add.
type TimerAddRequest struct {
	Project      string `json:"project"`
	SessionKey   string `json:"session_key"`
	Delay        string `json:"delay"` // relative ("2h") or absolute ISO time
	Prompt       string `json:"prompt"`
	Exec         string `json:"exec"`
	WorkDir      string `json:"work_dir"`
	Description  string `json:"description"`
	Silent       *bool  `json:"silent,omitempty"`
	Mute         bool   `json:"mute,omitempty"`
	SessionMode  string `json:"session_mode,omitempty"`
	Mode         string `json:"mode,omitempty"`
	Model        string `json:"model,omitempty"` // new_per_run only (TimerJob.Model)
	TimeoutMins  *int   `json:"timeout_mins,omitempty"`
	InjectIfBusy bool   `json:"inject_if_busy,omitempty"`
	Handoff      bool   `json:"handoff,omitempty"`
	Forward      bool   `json:"forward,omitempty"`
	Guard        bool   `json:"guard,omitempty"`
	// TaskHandoff: the workspace task the caller was started for (CC_HANDOFF), sent with a timer
	// for the caller's own session; the job follows that task (TimerJob.TaskHandoff).
	TaskHandoff string `json:"task_handoff,omitempty"`
	// A numbered supplement belongs to this exact handoff; it cannot follow a task to a new one.
	SupplementBoard int `json:"supplement_board,omitempty"`
	// ReplyBoard: the turn's posts report on this task-board item (reply_task.go), so a user's
	// reply to them reaches the work (th ask: the lead relays a workspace's question).
	ReplyBoard int `json:"reply_board,omitempty"`
}

func (s *APIServer) handleTimerAdd(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if s.timer == nil {
		http.Error(w, "timer scheduler not available", http.StatusServiceUnavailable)
		return
	}

	var req TimerAddRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	if req.Delay == "" {
		http.Error(w, "delay is required (e.g. 2h, 30m, or ISO time)", http.StatusBadRequest)
		return
	}
	if req.Prompt == "" && req.Exec == "" {
		http.Error(w, "either prompt or exec is required", http.StatusBadRequest)
		return
	}
	if req.Prompt != "" && req.Exec != "" {
		http.Error(w, "prompt and exec are mutually exclusive", http.StatusBadRequest)
		return
	}

	fireAt, err := ParseDelayOrTime(req.Delay)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := jobModelNeedsNewSession(req.Model, req.SessionMode, req.Exec); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	project := req.Project
	if project == "" {
		s.mu.RLock()
		if len(s.engines) == 1 {
			for name := range s.engines {
				project = name
			}
		}
		s.mu.RUnlock()
	}
	if project == "" {
		http.Error(w, "project is required (multiple projects configured)", http.StatusBadRequest)
		return
	}

	sessionKey := req.SessionKey
	if sessionKey == "" {
		s.mu.RLock()
		engine := s.engines[project]
		s.mu.RUnlock()
		if engine != nil {
			keys := engine.ActiveSessionKeys()
			if len(keys) == 1 {
				sessionKey = keys[0]
			}
		}
	}
	if sessionKey == "" {
		http.Error(w, "session_key is required", http.StatusBadRequest)
		return
	}

	job := &TimerJob{
		ID:           GenerateTimerID(),
		Project:      project,
		SessionKey:   sessionKey,
		ScheduledAt:  fireAt,
		Prompt:       req.Prompt,
		Exec:         req.Exec,
		WorkDir:      req.WorkDir,
		Description:  req.Description,
		Silent:       req.Silent,
		Mute:         req.Mute,
		SessionMode:  req.SessionMode,
		Mode:         req.Mode,
		Model:        strings.TrimSpace(req.Model),
		TimeoutMins:  req.TimeoutMins,
		InjectIfBusy: req.InjectIfBusy,
		Handoff:      req.Handoff,
		Forward:      req.Forward,
		Guard:        req.Guard,
		TaskHandoff:  req.TaskHandoff,
		ReplyBoard:   req.ReplyBoard,
		CreatedAt:    time.Now(),
	}
	if req.SupplementBoard != 0 {
		job.SupplementBoard = req.SupplementBoard
		s.mu.RLock()
		engine := s.engines[project]
		s.mu.RUnlock()
		if !job.Forward || job.Handoff || job.InjectIfBusy || job.IsShellJob() || engine == nil || !currentSupplement(engine, job) {
			http.Error(w, "supplement target is invalid or no longer active", http.StatusConflict)
			return
		}
		job.OwnerOnly, job.SessionMode = true, "reuse"
	}
	if job.Handoff && job.TaskHandoff == "" {
		// A workspace wake belongs to the task just handed there, not to the workspace (#2098:
		// #2082's wake, held 16:49→18:40 by a cooldown, ran in 工作区6 after #2082 had closed and
		// #2094 had the workspace). deliverToTask runs it only while that task is still there.
		s.mu.RLock()
		if e := s.engines[project]; e != nil {
			job.TaskHandoff = e.workspaceHandoffID(sessionKey)
		}
		s.mu.RUnlock()
	}

	if err := s.timer.routePrompt(job); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Anti-spin only for jobs created through the API (CLI/model); internal wake-ups
	// (relay drain, watch, auto-return) add timers directly and must not be blocked.
	if err := CheckAntiSpinTimer(job, s.timer.Store().ListBySessionKey(job.SessionKey)); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if s.cron != nil {
		if err := CheckOutingTimer(job, s.cron.Store().List()); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	if err := s.timer.AddJob(job); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	apiJSON(w, http.StatusOK, job)
}

func (s *APIServer) handleTimerList(w http.ResponseWriter, r *http.Request) {
	if s.timer == nil {
		http.Error(w, "timer scheduler not available", http.StatusServiceUnavailable)
		return
	}

	project := r.URL.Query().Get("project")
	var jobs []*TimerJob
	if project != "" {
		jobs = s.timer.Store().ListByProject(project)
	} else {
		jobs = s.timer.Store().List()
	}

	// Filter to pending only
	var pending []*TimerJob
	for _, j := range jobs {
		if !j.Fired {
			pending = append(pending, j)
		}
	}

	apiJSON(w, http.StatusOK, pending)
}

func (s *APIServer) handleTimerInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	if s.timer == nil {
		http.Error(w, "timer scheduler not available", http.StatusServiceUnavailable)
		return
	}

	id := r.URL.Query().Get("id")
	if id == "" {
		http.Error(w, "id is required", http.StatusBadRequest)
		return
	}

	job := s.timer.Store().Get(id)
	if job == nil {
		http.Error(w, "timer not found", http.StatusNotFound)
		return
	}

	apiJSON(w, http.StatusOK, job)
}

func (s *APIServer) handleTimerDel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if s.timer == nil {
		http.Error(w, "timer scheduler not available", http.StatusServiceUnavailable)
		return
	}

	var req struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	if req.ID == "" {
		http.Error(w, "id is required", http.StatusBadRequest)
		return
	}

	if !s.timer.RemoveJob(req.ID) {
		http.Error(w, "timer not found", http.StatusNotFound)
		return
	}

	apiJSON(w, http.StatusOK, map[string]string{"status": "ok", "id": req.ID})
}

// ── Relay API ──────────────────────────────────────────────────

func (s *APIServer) handleRelaySend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if s.relay == nil {
		http.Error(w, "relay not available", http.StatusServiceUnavailable)
		return
	}

	var req RelayRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxInputBodyBytes)).Decode(&req); err != nil {
		http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	if req.Mode != "" {
		inputHTTPError(w, 400, fmt.Errorf("unknown relay mode"))
		return
	}
	if req.To == "" || req.Message == "" || req.SessionKey == "" {
		http.Error(w, "to, session_key, and message are required", http.StatusBadRequest)
		return
	}

	resp, err := s.relay.Send(r.Context(), req)
	if err != nil {
		if errors.Is(err, ErrRelayNoReplyYet) {
			// The target was reached and may still be working. Answering 500
			// makes the dispatcher read a healthy long task as a failure and
			// resend it, so the wait expiry gets its own accepted status.
			apiJSON(w, http.StatusAccepted, map[string]any{
				"status":  RelayStatusWaiting,
				"message": err.Error(),
			})
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	apiJSON(w, http.StatusOK, resp)
}

func (s *APIServer) handleRelayBind(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if s.relay == nil {
		http.Error(w, "relay not available", http.StatusServiceUnavailable)
		return
	}

	var req struct {
		Platform string            `json:"platform"`
		ChatID   string            `json:"chat_id"`
		Bots     map[string]string `json:"bots"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	if req.ChatID == "" || len(req.Bots) < 2 {
		http.Error(w, "chat_id and at least 2 bots are required", http.StatusBadRequest)
		return
	}

	s.relay.Bind(req.Platform, req.ChatID, req.Bots)
	apiJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *APIServer) handleRelayBinding(w http.ResponseWriter, r *http.Request) {
	if s.relay == nil {
		http.Error(w, "relay not available", http.StatusServiceUnavailable)
		return
	}
	chatID := r.URL.Query().Get("chat_id")
	if chatID == "" {
		http.Error(w, "chat_id is required", http.StatusBadRequest)
		return
	}
	// platform (optional) adds the configured/wizard team of that platform; without it,
	// the manual binding's own platform is used. project (optional) limits the team to
	// that project's team, so two teams on one platform stay isolated.
	platform := r.URL.Query().Get("platform")
	if platform == "" {
		if b := s.relay.GetBinding(chatID); b != nil {
			platform = b.Platform
		}
	}
	project := r.URL.Query().Get("project")
	var binding *RelayBinding
	if project != "" {
		binding = s.relay.EffectiveBindingFor(platform, chatID, project)
	} else {
		binding = s.relay.EffectiveBinding(platform, chatID)
	}
	if binding == nil {
		http.Error(w, "no binding found", http.StatusNotFound)
		return
	}
	apiJSON(w, http.StatusOK, binding)
}

// --- maomao fork: /model/info and /model/set (cc-connect model …, see core/model_command.go) ---

func (s *APIServer) engineFor(project string) (*Engine, error) {
	if project != "" {
		if e, ok := s.engines[project]; ok {
			return e, nil
		}
		return nil, fmt.Errorf("project %q not found", project)
	}
	if len(s.engines) == 1 {
		for _, e := range s.engines {
			return e, nil
		}
	}
	return nil, fmt.Errorf("project is required (multiple projects configured)")
}

func (s *APIServer) handleModelInfo(w http.ResponseWriter, r *http.Request) {
	e, err := s.engineFor(r.URL.Query().Get("project"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second) // ACP agents may start a probe session
	defer cancel()
	apiJSON(w, http.StatusOK, e.ModelStatus(ctx, r.URL.Query().Get("session_key")))
}

func (s *APIServer) handleModelSet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Project    string `json:"project"`
		SessionKey string `json:"session_key"`
		Model      string `json:"model"`
		Effort     string `json:"effort"`
		Auto       bool   `json:"auto"`
		Handoff    bool   `json:"handoff"`     // #2075: for one handed-off task, undone when the workspace is given back
		BehindTurn bool   `json:"behind_turn"` // #2410: with handoff: queue even while a turn runs; the caller's wake turn starts after it
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	if req.SessionKey == "" {
		http.Error(w, "session_key is required", http.StatusBadRequest)
		return
	}
	e, err := s.engineFor(req.Project)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	if req.Handoff && !req.Auto && req.BehindTurn {
		apiJSON(w, http.StatusOK, QueueHandoffModelSwitchBehindTurn(e, ctx, req.SessionKey, req.Model, req.Effort))
		return
	}
	if req.Handoff && !req.Auto {
		apiJSON(w, http.StatusOK, e.QueueHandoffModelSwitch(ctx, req.SessionKey, req.Model, req.Effort))
		return
	}
	apiJSON(w, http.StatusOK, e.QueueModelSwitch(ctx, req.SessionKey, req.Model, req.Effort, req.Auto))
}

// handleSessionNew resets the caller's own session after its current turn
// (`cc-connect session new --after-turn`).
func (s *APIServer) handleSessionNew(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Project    string `json:"project"`
		SessionKey string `json:"session_key"`
		AfterTurn  bool   `json:"after_turn"`
		// ScheduledRun: the caller is a cron/timer run in a session of its own (CC_SCHEDULED_RUN=1).
		ScheduledRun bool `json:"scheduled_run"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	if !req.AfterTurn {
		http.Error(w, "only after_turn resets are supported", http.StatusBadRequest)
		return
	}
	if req.Project == "" || req.SessionKey == "" {
		http.Error(w, "project and session_key are required (CC_PROJECT / CC_SESSION_KEY)", http.StatusBadRequest)
		return
	}
	e, err := s.engineFor(req.Project)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if req.ScheduledRun {
		// A side run carries its chat's CC_SESSION_KEY, so resetting that key would wipe the chat's
		// conversation, not the caller's: 15 of 18 resets of the main chat on 12-07/08 came from
		// such runs, and the acceptance and goal wake-ups after them started from a handoff summary.
		// The side session itself ends with the run, so there is nothing to reset.
		apiJSON(w, http.StatusOK, SessionResetResult{OK: true, Message: scheduledRunResetMessage})
		return
	}
	res, err := e.QueueSessionReset(req.SessionKey)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	apiJSON(w, http.StatusOK, res)
}

func (s *APIServer) SocketPath() string {
	return s.socketPath
}
