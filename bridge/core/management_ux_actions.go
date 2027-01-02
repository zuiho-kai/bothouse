package core

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Canonical 4-state UI taxonomy for board items.
const (
	canonicalStateRunning  = "running"
	canonicalStateNeedsYou = "needs_you"
	canonicalStateInReview = "in_review"
	canonicalStateBlocked  = "blocked"
	canonicalStateDone     = "done"
)

// Decision categories for the Needs You inbox.
const (
	inboxCategoryApproval  = "approval"
	inboxCategoryReview    = "review"
	inboxCategoryRateLimit = "rate_limit"
	inboxCategoryBudget    = "budget"
	inboxCategoryResult    = "result"
)

// inboxProgressStaleAfter marks an active task progress entry stale when no heartbeat arrives within this window.
const inboxProgressStaleAfter = 5 * time.Minute

type inboxProgressItem struct {
	ID          string `json:"id"`
	BoardID     int    `json:"board_id,omitempty"`
	Project     string `json:"project"`
	Title       string `json:"title"`
	Summary     string `json:"summary"`
	HeartbeatAt string `json:"heartbeat_at,omitempty"`
	Stale       bool   `json:"stale"`
}

type inboxArchiveState struct {
	Archived map[string]string `json:"archived"`
}

func canonicalBoardState(state string) string {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "waiting":
		return canonicalStateNeedsYou
	case "review":
		return canonicalStateInReview
	case "stuck", "paused", "on_hold":
		return canonicalStateBlocked
	case "done":
		return canonicalStateDone
	default:
		return canonicalStateRunning
	}
}

func singleLineSummary(parts ...string) string {
	for _, raw := range parts {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		s = strings.ReplaceAll(s, "\r\n", "\n")
		if nl := strings.IndexByte(s, '\n'); nl >= 0 {
			s = strings.TrimSpace(s[:nl])
		}
		s = strings.Join(strings.Fields(s), " ")
		if s == "" {
			continue
		}
		runes := []rune(s)
		if len(runes) > 120 {
			return string(runes[:119]) + "…"
		}
		return s
	}
	return ""
}

func boardCheckpoint(it teamTaskBoardItem, state, note string) string {
	if state == "waiting" {
		return singleLineSummary(note, it.Status, it.What, it.Short)
	}
	return singleLineSummary(it.Status, note, it.What, it.Short)
}

func boardElapsedSeconds(it teamTaskBoardItem, metrics *teamTaskMetrics, now time.Time) int64 {
	if metrics != nil && metrics.TimeToUsable != nil && *metrics.TimeToUsable > 0 {
		return *metrics.TimeToUsable / 1000
	}
	if it.AtTS > 0 {
		sec := int64(now.Sub(time.Unix(int64(it.AtTS), 0)).Seconds())
		if sec > 0 {
			return sec
		}
	}
	if at, ok := teamTaskBoardLocal(it.At, now); ok {
		sec := int64(now.Sub(at).Seconds())
		if sec > 0 {
			return sec
		}
	}
	return 0
}

func boardCostInfo(*UsageLedger, *Engine, teamTaskBoardItem) (*float64, bool) {
	// Per-board cost ledger attribution is not tracked separately yet; report unpriced
	// rather than fabricating a zero or guessed amount.
	return nil, true
}

func inferAgentVendor(agentType, model string) string {
	// The CLI/account vendor comes from the agent type first; the model only
	// breaks the tie for agent types we do not recognize (a codex role on a
	// claude-* model must still group with codex accounts).
	for _, s := range []string{agentType, model} {
		key := strings.ToLower(strings.TrimSpace(s))
		switch {
		case strings.Contains(key, "claude") || strings.Contains(key, "anthropic"):
			return "claude"
		case strings.Contains(key, "codex") || strings.Contains(key, "openai") || strings.Contains(key, "gpt") || strings.Contains(key, "o1") || strings.Contains(key, "o3") || strings.Contains(key, "o4"):
			return "codex"
		case strings.Contains(key, "gemini") || strings.Contains(key, "antigravity") || strings.Contains(key, "agy"):
			return "gemini"
		}
	}
	return strings.ToLower(strings.TrimSpace(agentType))
}

func loginCommandForAgent(agentType string) string {
	switch inferAgentVendor(agentType, "") {
	case "claude":
		return "claude login"
	case "codex":
		return "codex login"
	case "gemini":
		return "gemini"
	default:
		if trimmed := strings.TrimSpace(agentType); trimmed != "" {
			return trimmed + " login"
		}
		return ""
	}
}

func hasQuotaWarning(q *RoleQuota) bool {
	if q == nil {
		return false
	}
	for _, w := range q.Windows {
		if w.UsedPercent >= 80 || (w.RemainingPercent >= 0 && w.RemainingPercent <= 20 && w.UsedPercent > 0) {
			return true
		}
	}
	return false
}

func collectBackupAccountHomes(engines map[string]*Engine, targetName, vendor, currentHome string) []string {
	if vendor == "" {
		return nil
	}
	seen := map[string]bool{}
	if currentHome != "" {
		seen[currentHome] = true
	}
	var out []string
	for name, peer := range engines {
		if name == targetName || peer == nil || peer.agent == nil {
			continue
		}
		if inferAgentVendor(peer.agent.Name(), modelOf(peer.agent)) != vendor {
			continue
		}
		home := strings.TrimSpace(accountHomeOf(peer.agent))
		if home == "" || seen[home] {
			continue
		}
		seen[home] = true
		out = append(out, home)
	}
	sort.Strings(out)
	return out
}

func classifyInboxDecisionCategory(it inboxItem) string {
	if it.DecisionCategory != "" {
		return it.DecisionCategory
	}
	if it.Kind == "result" {
		return inboxCategoryResult
	}
	lower := strings.ToLower(it.Title + " " + it.Text)
	if strings.Contains(lower, "rate limit") || strings.Contains(lower, "429") ||
		strings.Contains(lower, "cooling") || strings.Contains(lower, "限流") ||
		strings.Contains(lower, "冷却") {
		return inboxCategoryRateLimit
	}
	if strings.Contains(lower, "budget") || strings.Contains(lower, "spend cap") ||
		strings.Contains(lower, "spend limit") || strings.Contains(lower, "预算") ||
		strings.Contains(lower, "额度上限") {
		return inboxCategoryBudget
	}
	if strings.Contains(lower, "review") || strings.Contains(lower, "复审") ||
		strings.Contains(lower, "验收") {
		return inboxCategoryReview
	}
	return inboxCategoryApproval
}

func inboxRateLimitItems(engines []*Engine, now time.Time) []inboxItem {
	byName := make(map[string]*Engine, len(engines))
	for _, e := range engines {
		if e != nil {
			byName[e.name] = e
		}
	}
	var out []inboxItem
	for _, e := range engines {
		if e == nil || e.agent == nil {
			continue
		}
		until := e.quotaCooling()
		if !until.After(now) {
			continue
		}
		vendor := inferAgentVendor(e.agent.Name(), modelOf(e.agent))
		currentHome := strings.TrimSpace(accountHomeOf(e.agent))
		backups := collectBackupAccountHomes(byName, e.name, vendor, currentHome)
		out = append(out, inboxItem{
			// The deadline is part of the id so archiving one cooling episode does
			// not suppress the next rate-limit item for the same role.
			ID:               "ratelimit:" + e.name + ":" + strconv.FormatInt(until.Unix(), 10),
			Kind:             "exception",
			DecisionCategory: inboxCategoryRateLimit,
			Project:          e.name,
			Title:            fmt.Sprintf("%s rate-limited until %s", e.DisplayName(), until.Format("15:04")),
			Text:             fmt.Sprintf("Role %s hit upstream quota limit and is cooling until %s.", e.DisplayName(), until.Format(time.RFC3339)),
			Channel:          "bridge:" + e.name,
			ChannelName:      e.DisplayName(),
			Who:              e.DisplayName(),
			At:               now.Format(time.RFC3339Nano),
			CoolingUntil:     until.Format(time.RFC3339),
			Vendor:           vendor,
			AccountHome:      currentHome,
			BackupHomes:      backups,
		})
	}
	return out
}

func inboxProgressItems(engines []*Engine, now time.Time) []inboxProgressItem {
	lead := inboxLead(engines)
	if lead == nil {
		return nil
	}
	var out []inboxProgressItem
	for _, it := range readTeamTaskBoard(lead.team.dir) {
		if it.Backlog != "" || it.statusClosed() {
			continue
		}
		state, note := teamTaskBoardStateOf(it, now)
		if state != teamTaskRunning {
			continue
		}
		var hb time.Time
		if it.ProgressAt > 0 {
			hb = time.Unix(int64(it.ProgressAt), 0)
		} else if it.AtTS > 0 {
			hb = time.Unix(int64(it.AtTS), 0)
		} else if parsed, ok := teamTaskBoardLocal(it.At, now); ok {
			hb = parsed
		}
		stale := !hb.IsZero() && now.Sub(hb) > inboxProgressStaleAfter
		title := strings.TrimSpace(it.Short)
		if title == "" {
			title = strings.TrimSpace(it.What)
		}
		row := inboxProgressItem{
			ID:      "progress:" + strconv.Itoa(it.ID),
			BoardID: it.ID,
			Project: lead.name,
			Title:   "#" + strconv.Itoa(it.ID) + " " + title,
			Summary: boardCheckpoint(it, "running", note),
			Stale:   stale,
		}
		if !hb.IsZero() {
			row.HeartbeatAt = hb.Format(time.RFC3339)
		}
		out = append(out, row)
	}
	return out
}

func inboxArchivePath(engines []*Engine) string {
	lead := inboxLead(engines)
	if lead == nil || lead.team == nil || lead.team.dir == "" {
		return ""
	}
	return filepath.Join(lead.team.dir, "inbox-archived.json")
}

func readInboxArchived(path string) map[string]string {
	if path == "" {
		return map[string]string{}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return map[string]string{}
	}
	var st inboxArchiveState
	if err := json.Unmarshal(b, &st); err != nil {
		slog.Error("inbox: cannot read archive state", "path", path, "error", err)
		return map[string]string{}
	}
	if st.Archived == nil {
		return map[string]string{}
	}
	return st.Archived
}

func writeInboxArchived(path string, archived map[string]string) {
	if path == "" {
		return
	}
	b, err := json.Marshal(inboxArchiveState{Archived: archived})
	if err != nil {
		slog.Error("inbox: cannot encode archive state", "path", path, "error", err)
		return
	}
	if err := AtomicWriteFile(path, b, 0o600); err != nil {
		slog.Error("inbox: cannot persist archive state", "path", path, "error", err)
	}
}

// handleInboxArchive explicitly archives a single inbox item.
// Bulk clear-all for unhandled items is intentionally rejected.
func (m *ManagementServer) handleInboxArchive(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		mgmtError(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	var body struct {
		ID  string `json:"id"`
		All bool   `json:"all"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		mgmtError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if body.All {
		mgmtError(w, http.StatusBadRequest, "bulk clear-all is not allowed for unhandled inbox items")
		return
	}
	id := strings.TrimSpace(body.ID)
	if id == "" {
		mgmtError(w, http.StatusBadRequest, "item id is required")
		return
	}
	m.inboxMu.Lock()
	defer m.inboxMu.Unlock()
	engines := m.inboxEngines()
	path := inboxArchivePath(engines)
	archived := readInboxArchived(path)
	archived[id] = time.Now().Format(time.RFC3339Nano)
	writeInboxArchived(path, archived)
	mgmtJSON(w, http.StatusOK, map[string]any{"archived": id})
}

// handleProjectStop performs an atomic stop on active turns for a project/session
// and pauses automatic retries/watchdogs so a stopped run does not immediately respawn.
func (m *ManagementServer) handleProjectStop(w http.ResponseWriter, r *http.Request, projName string, e *Engine) {
	if r.Method != http.MethodPost {
		mgmtError(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	var body struct {
		SessionKey string `json:"session_key"`
		PauseWatch *bool  `json:"pause_watch"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	pauseWatch := true
	if body.PauseWatch != nil {
		pauseWatch = *body.PauseWatch
	}

	stoppedCount := 0
	sessionKey := strings.TrimSpace(body.SessionKey)
	if sessionKey != "" {
		iKey := e.interactiveKeyForSessionKey(sessionKey)
		e.revokeInteractiveAuthorization(iKey)
		noteTurnOutcome(e, iKey, outcomeStopped(outcomeReasonUserStop))
		if e.stopInteractiveSession(iKey, nil, nil) {
			stoppedCount++
		} else if found := e.findInteractiveKeyForSession(sessionKey); found != "" && found != iKey {
			e.revokeInteractiveAuthorization(found)
			noteTurnOutcome(e, found, outcomeStopped(outcomeReasonUserStop))
			if e.stopInteractiveSession(found, nil, nil) {
				stoppedCount++
			}
		}
	} else {
		e.interactiveMu.Lock()
		keys := make([]string, 0, len(e.interactiveStates))
		for k := range e.interactiveStates {
			keys = append(keys, k)
		}
		e.interactiveMu.Unlock()
		for _, k := range keys {
			e.revokeInteractiveAuthorization(k)
			noteTurnOutcome(e, k, outcomeStopped(outcomeReasonUserStop))
			if e.stopInteractiveSession(k, nil, nil) {
				stoppedCount++
			}
		}
	}

	canceledHolds := cancelCapacityPending(e, func(entry capPendingEntry) bool {
		return sessionKey == "" || entry.key == sessionKey || strings.HasSuffix(entry.key, ":"+sessionKey)
	})
	if pauseWatch {
		e.SetPaused(true)
	}

	mgmtJSON(w, http.StatusOK, map[string]any{
		"project":          projName,
		"stopped":          stoppedCount > 0 || len(canceledHolds) > 0,
		"stopped_sessions": stoppedCount,
		"canceled_retries": len(canceledHolds),
		"watch_paused":     pauseWatch,
		"message":          fmt.Sprintf("stopped %d active session(s); auto-retry and watchdog paused", stoppedCount),
	})
}

// handleRoleResetStuck clears stuck interactive states and capacity holds for a role
// and unpauses it so the workspace can accept new turns cleanly.
func (m *ManagementServer) handleRoleResetStuck(w http.ResponseWriter, r *http.Request, roleName string, e *Engine) {
	if r.Method != http.MethodPost {
		mgmtError(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	e.interactiveMu.Lock()
	keys := make([]string, 0, len(e.interactiveStates))
	for k := range e.interactiveStates {
		keys = append(keys, k)
	}
	e.interactiveMu.Unlock()

	for _, k := range keys {
		e.cleanupInteractiveState(k)
	}
	canceledHolds := cancelCapacityPending(e, func(capPendingEntry) bool { return true })
	if e.IsPaused() {
		e.SetPaused(false)
	}
	mgmtJSON(w, http.StatusOK, map[string]any{
		"role":             roleName,
		"status":           "reset",
		"reset_sessions":   len(keys),
		"canceled_retries": len(canceledHolds),
		"message":          fmt.Sprintf("reset %d session state(s) for %s", len(keys), e.DisplayName()),
	})
}
