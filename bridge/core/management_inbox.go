package core

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The panel's inbox combines user decisions, permission prompts, verified results and unresolved
// exceptions from existing task and report state. Results and exceptions link to the original task.
// Answers use deliverAskAnswer for task questions and handlePendingPermission for prompts.
//
//	GET  /api/v1/team/inbox          → {"items": [inboxItem…], "pending_count": N, "exception_count": N, "badge_count": N}
//	POST /api/v1/team/inbox/answer   {"id": "ask:<board id>", "answer": "…"}
//	POST /api/v1/team/inbox/answer   {"id": "perm:<approval id>", "decision": "allow"|"deny"} or {"answer": "…"} for a question card
//	POST /api/v1/team/inbox/seen     mark the action-needed items on screen read (persisted for the rail badge)

type inboxItem struct {
	ID               string        `json:"id"`   // "ask:<board id>" or "perm:<approval id>"
	Kind             string        `json:"kind"` // "ask", "permission", "question", "result", "exception"
	DecisionCategory string        `json:"decision_category,omitempty"`
	Project          string        `json:"project"`
	Title            string        `json:"title"`
	Text             string        `json:"text"`
	Channel          string        `json:"channel"` // "<platform>:<id>"
	ChannelName      string        `json:"channel_name"`
	Who              string        `json:"who,omitempty"`
	At               string        `json:"at,omitempty"`
	Question         *UserQuestion `json:"question,omitempty"`
	QuestionIndex    int           `json:"question_index"`
	BoardID          int           `json:"board_id,omitempty"`
	TaskURL          string        `json:"task_url,omitempty"`
	CoolingUntil     string        `json:"cooling_until,omitempty"`
	Vendor           string        `json:"vendor,omitempty"`
	AccountHome      string        `json:"account_home,omitempty"`
	BackupHomes      []string      `json:"backup_homes,omitempty"`

	Metrics *teamTaskMetrics `json:"metrics,omitempty"`
}

func (m *ManagementServer) inboxEngines() []*Engine {
	m.mu.RLock()
	defer m.mu.RUnlock()
	names := make([]string, 0, len(m.engines))
	for name := range m.engines {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]*Engine, 0, len(names))
	for _, name := range names {
		if e := m.engines[name]; e != nil {
			out = append(out, e)
		}
	}
	return out
}

// inboxChannelName: the channel's name for people ("#name"), or its id when the platform cannot tell.
func inboxChannelName(e *Engine, chat string) string {
	plat, id, ok := strings.Cut(chatOf(chat), ":")
	if !ok || id == "" {
		return chat
	}
	platform := e.platformForName(plat)
	if _, async := platform.(AsyncRecoverablePlatform); async {
		e.platformLifecycleMu.Lock()
		ready := e.platformReady[platform]
		e.platformLifecycleMu.Unlock()
		if !ready {
			return id
		}
	}
	if r, isResolver := platform.(ChannelNameResolver); isResolver {
		if name, err := r.ResolveChannelName(id); err == nil && name != "" && name != id {
			return "#" + strings.TrimPrefix(name, "#")
		}
	}
	return id
}

// inboxAsks: the board items that wait on the user's answer.
func inboxAsks(engines []*Engine) []inboxItem {
	lead := inboxLead(engines)
	if lead == nil {
		return nil
	}
	var out []inboxItem
	for _, it := range readTeamTaskBoard(lead.team.dir) {
		if it.Backlog != "" || it.statusClosed() || !it.waitsUser() || inboxAnswered(lead, it.ID, it.Paused) {
			continue
		}
		title := it.askTitle()
		if title == "" {
			title = strings.TrimSpace(it.Short)
		}
		if title == "" {
			title = strings.TrimSpace(it.What)
		}
		text := it.askText
		if text == "" {
			text = strings.TrimSpace(it.PauseWhy)
		}
		chat := it.Chat
		if chat == "" {
			chat = it.SK
		}
		out = append(out, inboxItem{
			ID: "ask:" + strconv.Itoa(it.ID), Kind: "ask", Project: lead.name,
			Title: "#" + strconv.Itoa(it.ID) + " " + title, Text: text,
			Channel: chatOf(chat), ChannelName: inboxChannelName(lead, chat),
			Who: it.Who, At: it.PausedAt, BoardID: it.ID, TaskURL: inboxTaskURL(&it),
		})
	}
	return out
}

// inboxLead: the engine whose team dir holds the task board.
func inboxLead(engines []*Engine) *Engine {
	for _, e := range engines {
		if e.team != nil && e.team.dir != "" {
			return e
		}
	}
	return nil
}

// markInboxAnswered records that board row id, paused at stamp, got its answer from the panel.
func markInboxAnswered(e *Engine, id int, stamp string) {
	e.teamExit.mu.Lock()
	defer e.teamExit.mu.Unlock()
	if e.teamExit.answered == nil {
		e.teamExit.answered = map[int]string{}
	}
	e.teamExit.answered[id] = stamp
}

// inboxAnswered: row id was answered from the panel while paused at stamp. A row paused again
// later (a new question) has a new stamp and shows up again.
func inboxAnswered(e *Engine, id int, stamp string) bool {
	e.teamExit.mu.Lock()
	defer e.teamExit.mu.Unlock()
	got, ok := e.teamExit.answered[id]
	return ok && got == stamp
}

// inboxAskRow: board row id when it still waits on the user's answer.
func inboxAskRow(lead *Engine, id int) (teamTaskBoardItem, bool) {
	if lead == nil {
		return teamTaskBoardItem{}, false
	}
	for _, it := range readTeamTaskBoard(lead.team.dir) {
		if it.ID == id {
			return it, it.waitsUser() && !inboxAnswered(lead, it.ID, it.Paused)
		}
	}
	return teamTaskBoardItem{}, false
}

// inboxPending: the permission prompts and question cards e's running turns wait on.
func inboxPending(e *Engine) []inboxItem {
	e.interactiveMu.Lock()
	keys := make([]string, 0, len(e.interactiveStates))
	states := make(map[string]*interactiveState, len(e.interactiveStates))
	for k, s := range e.interactiveStates {
		keys = append(keys, k)
		states[k] = s
	}
	e.interactiveMu.Unlock()
	sort.Strings(keys)
	var out []inboxItem
	for _, k := range keys {
		s := states[k]
		s.mu.Lock()
		p := s.pending
		var qi int
		if p != nil {
			qi = p.CurrentQuestion
		}
		s.mu.Unlock()
		if p == nil || p.ApprovalID == "" {
			continue
		}
		it := inboxItem{ID: "perm:" + p.ApprovalID, Project: e.name, Channel: chatOf(k), ChannelName: inboxChannelName(e, k)}
		if len(p.Questions) > 0 {
			it.Kind = "question"
			if qi < 0 || qi >= len(p.Questions) {
				qi = 0
			}
			q := p.Questions[qi]
			it.Question, it.QuestionIndex = &q, qi
			it.Title = q.Question
			var b strings.Builder
			b.WriteString(q.Question)
			for i, o := range q.Options {
				b.WriteString("\n" + strconv.Itoa(i+1) + ". " + o.Label)
				if o.Description != "" {
					b.WriteString(" — " + o.Description)
				}
			}
			it.Text = b.String()
		} else {
			it.Kind = "permission"
			it.Title = p.ToolName
			it.Text = p.InputPreview
		}
		out = append(out, it)
	}
	return out
}

// findPendingByApproval: the interactive key and state whose pending prompt has this approval id.
func findPendingByApproval(e *Engine, approvalID string) (string, *interactiveState, *pendingPermission) {
	e.interactiveMu.Lock()
	keys := make([]string, 0, len(e.interactiveStates))
	for k := range e.interactiveStates {
		keys = append(keys, k)
	}
	e.interactiveMu.Unlock()
	for _, k := range keys {
		s, p := e.lookupPending(k)
		if s != nil && p != nil && p.ApprovalID == approvalID {
			return k, s, p
		}
	}
	return "", nil, nil
}

// answerPendingFromPanel answers a pending prompt the way a button click in its channel does.
func answerPendingFromPanel(e *Engine, key string, s *interactiveState, pending *pendingPermission, content string, questionIndex int) error {
	s.mu.Lock()
	p, rc := s.platform, s.replyCtx
	s.mu.Unlock()
	if p == nil {
		return errors.New("the prompt's chat is not reachable")
	}
	msg := &Message{Platform: p.Name(), SessionKey: key, ReplyCtx: rc, Content: content, IsPermissionResponse: true}
	if !pending.answer(e, p, msg, s, content, &questionIndex) {
		return errInboxGone
	}
	return nil
}

// askForBoard: the forwarded ask of board item id this engine holds, nil when none.
func askForBoard(e *Engine, id int) *teamAsk {
	e.teamExit.mu.Lock()
	defer e.teamExit.mu.Unlock()
	e.loadAsksLocked()
	var best *teamAsk
	for _, a := range e.teamExit.asks {
		if a.Board == id && (best == nil || a.At.After(best.At)) {
			best = a
		}
	}
	if best == nil {
		return nil
	}
	c := *best
	return &c
}

var errInboxGone = errors.New("already answered or no longer waiting")

// answerAskFromPanel hands the user's panel answer to board item id: through its forwarded ask
// when one is open (taken, as a reply in the channel takes it), else straight to a free workspace.
func answerAskFromPanel(engines []*Engine, id int, answer string) error {
	lead := inboxLead(engines)
	row, waiting := inboxAskRow(lead, id)
	for _, e := range engines {
		a := askForBoard(e, id)
		if a == nil {
			continue
		}
		taken := e.takeAsk(a.ID, a.Platform, a.Parent)
		if taken == nil {
			return errInboxGone
		}
		p := e.platformForName(taken.Platform)
		if deliverAskAnswer(e, p, taken, "", answer, Message{Platform: taken.Platform, UserName: "用户"}) {
			if waiting {
				markInboxAnswered(lead, id, row.Paused)
			}
			return nil
		}
		e.putAsk(taken) // nothing took it: keep it open for the channel and the next try
		return errors.New("could not hand the answer to a workspace")
	}
	if !waiting {
		return errInboxGone
	}
	chat := row.Chat
	if chat == "" {
		chat = row.SK
	}
	if lead.resumeAskedTask(chatOf(chat), id, answer) {
		markInboxAnswered(lead, id, row.Paused)
		return nil
	}
	return errors.New("could not hand the answer to a workspace")
}

func (m *ManagementServer) inboxItems() []inboxItem {
	engines := m.inboxEngines()
	now := time.Now()
	archived := readInboxArchived(inboxArchivePath(engines))
	raw := []inboxItem{}
	raw = append(raw, inboxAsks(engines)...)
	for _, e := range engines {
		raw = append(raw, inboxPending(e)...)
	}
	raw = append(raw, inboxRateLimitItems(engines, now)...)
	raw = append(raw, inboxReports(engines)...)
	metrics := readTeamTaskMetrics(engines)
	items := make([]inboxItem, 0, len(raw))
	for _, item := range raw {
		if _, isArchived := archived[item.ID]; isArchived {
			continue
		}
		item.DecisionCategory = classifyInboxDecisionCategory(item)
		if item.BoardID > 0 {
			item.Metrics = metrics[item.BoardID]
		}
		items = append(items, item)
	}
	return items
}

// inboxActionable: kinds that need the user to answer, approve, or look at an unrecovered failure.
// Accepted results are history only: they never make the rail badge.
func inboxActionable(item inboxItem) bool {
	return item.Kind != "result"
}

// inboxSignature identifies the same inbox row across polls without counting an edited row as read.
func inboxSignature(item inboxItem) string {
	return strings.Join([]string{item.Kind, item.ID, item.At, strconv.Itoa(item.QuestionIndex), item.Title}, "|")
}

type inboxSeenState struct {
	Seen map[string]string `json:"seen"`
}

// inboxSeenPath: the panel's read marks live beside the task board so refresh and app restart keep them.
func inboxSeenPath(engines []*Engine) string {
	lead := inboxLead(engines)
	if lead == nil || lead.team == nil || lead.team.dir == "" {
		return ""
	}
	return filepath.Join(lead.team.dir, "inbox-seen.json")
}

func readInboxSeen(path string) map[string]string {
	if path == "" {
		return map[string]string{}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return map[string]string{}
	}
	var st inboxSeenState
	if err := json.Unmarshal(b, &st); err != nil {
		slog.Error("inbox: cannot read seen state", "path", path, "error", err)
		return map[string]string{}
	}
	if st.Seen == nil {
		return map[string]string{}
	}
	return st.Seen
}

func writeInboxSeen(path string, seen map[string]string) {
	if path == "" {
		return
	}
	b, err := json.Marshal(inboxSeenState{Seen: seen})
	if err != nil {
		slog.Error("inbox: cannot encode seen state", "path", path, "error", err)
		return
	}
	if err := AtomicWriteFile(path, b, 0o600); err != nil {
		slog.Error("inbox: cannot persist seen state", "path", path, "error", err)
	}
}

func inboxCounts(items []inboxItem, seen map[string]string) (pending, exceptions, badge int) {
	for _, item := range items {
		if !inboxActionable(item) {
			continue
		}
		switch item.Kind {
		case "ask", "permission", "question":
			pending++
		case "exception":
			exceptions++
		}
		if _, ok := seen[inboxSignature(item)]; !ok {
			badge++
		}
	}
	return pending, exceptions, badge
}

func (m *ManagementServer) handleInbox(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		mgmtError(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	m.inboxMu.Lock()
	defer m.inboxMu.Unlock()
	engines := m.inboxEngines()
	items := m.inboxItems()
	progress := inboxProgressItems(engines, time.Now())
	pending, exceptions, badge := inboxCounts(items, readInboxSeen(inboxSeenPath(engines)))
	mgmtJSON(w, http.StatusOK, map[string]any{
		"items":           items,
		"progress":        progress,
		"pending_count":   pending,
		"exception_count": exceptions,
		"badge_count":     badge,
	})
}

func (m *ManagementServer) handleInboxSeen(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		mgmtError(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	m.inboxMu.Lock()
	defer m.inboxMu.Unlock()
	engines := m.inboxEngines()
	path := inboxSeenPath(engines)
	previous := readInboxSeen(path)
	next := map[string]string{}
	now := time.Now().Format(time.RFC3339Nano)
	for _, item := range m.inboxItems() {
		if !inboxActionable(item) {
			continue
		}
		sig := inboxSignature(item)
		if stamp, ok := previous[sig]; ok {
			next[sig] = stamp
		} else {
			next[sig] = now
		}
	}
	writeInboxSeen(path, next)
	mgmtJSON(w, http.StatusOK, map[string]any{"badge_count": 0})
}

func (m *ManagementServer) handleInboxAnswer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		mgmtError(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	var body struct {
		QuestionIndex int    `json:"question_index"`
		ID            string `json:"id"`
		Answer        string `json:"answer"`
		Decision      string `json:"decision"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		mgmtError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	answer := strings.TrimSpace(body.Answer)
	engines := m.inboxEngines()
	var err error
	switch kind, ref, _ := strings.Cut(body.ID, ":"); kind {
	case "ask":
		id, convErr := strconv.Atoi(ref)
		if convErr != nil || id <= 0 {
			mgmtError(w, http.StatusBadRequest, "bad id")
			return
		}
		if answer == "" {
			mgmtError(w, http.StatusBadRequest, "answer is empty")
			return
		}
		err = answerAskFromPanel(engines, id, answer)
	case "perm":
		content := answer
		switch body.Decision {
		case "allow", "deny":
			content = body.Decision
		case "":
		default:
			mgmtError(w, http.StatusBadRequest, "decision must be allow or deny")
			return
		}
		if content == "" {
			mgmtError(w, http.StatusBadRequest, "answer is empty")
			return
		}
		err = errInboxGone
		for _, e := range engines {
			if key, s, pending := findPendingByApproval(e, ref); s != nil {
				err = answerPendingFromPanel(e, key, s, pending, content, body.QuestionIndex)
				break
			}
		}
	default:
		mgmtError(w, http.StatusBadRequest, "bad id")
		return
	}
	if errors.Is(err, errInboxGone) {
		mgmtError(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		mgmtError(w, http.StatusBadGateway, err.Error())
		return
	}
	mgmtOK(w, "answered")
}
