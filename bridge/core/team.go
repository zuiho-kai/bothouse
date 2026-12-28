package core

// maomao fork: team status board.
//
// Several projects (one bot each) form a team: a main bot that decides who speaks and sub bots
// it @-s. Each project with team_status_dir set writes <dir>/<project>.json every few seconds:
// which of its sessions (one per Discord channel / DM) are busy, since when, on what task, and
// what finished recently. A project with team_status_inject reads the other projects' files and
// prepends a one-line-per-teammate summary to each turn, so the main bot knows who is busy in
// this channel before it hands out work. Each channel is its own session, so a teammate busy in
// another channel or a DM is listed for context but marked as not blocking work here.

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	teamPollInterval  = 2 * time.Second
	teamHeartbeat     = 20 * time.Second
	teamStaleAfter    = time.Minute      // a file not rewritten this long = its process is gone
	teamRecentDone    = 10 * time.Minute // finished tasks shown this long
	teamTaskMaxRunes  = 80
	teamStatusFileExt = ".json"
)

type teamState struct {
	dir               string
	name              string // display name, e.g. 龙娘
	inject            bool
	board             bool // post a live "who is doing what" message per channel (lead only)
	boardEnabled      bool
	boardGen          uint64 // running board loop's generation: a loop that wakes to a newer one exits
	workspacesEnabled bool
	dynamicLead       *bool // nil until a channel host reports its current primary role
	members           int   // configured roles sharing dir (SetTeamMembers); 0 = unknown
	mu                sync.Mutex
	seen              map[string]*teamSession // sessionKey → state
}

// leadSelection is the small cross-process contract shared by the bridge,
// DSH collab, and the optional gate. An absent or empty lead means that the
// configured wizard fallback remains in effect.
type leadSelection struct {
	Lead string `json:"lead"`
	Name string `json:"name,omitempty"`
	At   string `json:"at,omitempty"`
}

func (e *Engine) leadStatePath() string {
	if e.dataDir == "" {
		return ""
	}
	return filepath.Join(e.dataDir, "lead.json")
}

func (e *Engine) readLeadSelection() (string, bool) {
	path := e.leadStatePath()
	if path == "" {
		return "", false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	var selection leadSelection
	if json.Unmarshal(b, &selection) != nil || strings.TrimSpace(selection.Lead) == "" {
		return "", false
	}
	return strings.TrimSpace(selection.Lead), true
}

// selectedTeamLead is the shared lead selection, ignored when it names a role
// this bridge cannot find. lead.json lives in the shared data directory and can
// outlive a removed role; trusting it then would leave the whole team silent,
// so the configured lead takes over instead.
func (e *Engine) selectedTeamLead() (string, bool) {
	selected, ok := e.readLeadSelection()
	if !ok {
		return "", false
	}
	if selected == e.name || e.leadCandidateKnown(selected) {
		return selected, true
	}
	return "", false
}

// leadCandidateKnown reports whether name is a role this bridge can see: a
// project running in this process, or a teammate writing to the shared team
// status board. Without a relay manager there is no member list to check
// against, so the selection is trusted as before.
func (e *Engine) leadCandidateKnown(name string) bool {
	rm := e.relayManager
	if rm == nil || rm.HasEngine(name) {
		return true
	}
	if t := e.team; t != nil && t.dir != "" && !strings.ContainsAny(name, `/\`) {
		if _, err := os.Stat(filepath.Join(t.dir, name+teamStatusFileExt)); err == nil {
			return true
		}
	}
	return false
}

type teamSession struct {
	session *Session
	chat    string
	task    string
	busy    bool
	worked  bool // this turn used a tool, so it is real work rather than a chat reply
	since   time.Time
	doneAt  time.Time
	relay   *teamRelayWork // independent lifecycle; survives team configuration reload
}

type teamRelayWork struct {
	mu    sync.Mutex
	entry teamEntry
}

type teamWorkOutcome string

const (
	teamWorkCompleted   teamWorkOutcome = "completed"
	teamWorkFailed      teamWorkOutcome = "failed"
	teamWorkUnconfirmed teamWorkOutcome = "unconfirmed"
)

type teamEntry struct {
	Outcome teamWorkOutcome `json:"outcome,omitempty"`
	Key     string          `json:"key"`
	Chat    string          `json:"chat,omitempty"`
	Task    string          `json:"task,omitempty"`
	Busy    bool            `json:"busy"`
	Worked  bool            `json:"worked,omitempty"`
	Since   time.Time       `json:"since,omitzero"`
	DoneAt  time.Time       `json:"done_at,omitzero"`
}

type teamFile struct {
	Project string    `json:"project"`
	Name    string    `json:"name"`
	Updated time.Time `json:"updated"`
	// StaleAfterMs: readers (DSH collab team-status.mjs) treat the file as gone once Updated is older than this;
	// the writer owns the number, readers do not keep a copy (#2051).
	StaleAfterMs int64          `json:"stale_after_ms,omitempty"`
	Sessions     []teamEntry    `json:"sessions"`
	Tasks        []teamTaskLink `json:"tasks,omitempty"`
	// CoolingUntil (maomao fork): the bot's model is cooling down after "at
	// capacity" until then; schedulers (outing-tick) hold off.
	CapacityUntil    time.Time `json:"capacity_until,omitzero"`
	LegacyQuotaUntil time.Time `json:"legacy_quota_until,omitzero"`
	QuotaScoped      bool      `json:"quota_scoped,omitempty"`
	CoolingUntil     time.Time `json:"cooling_until,omitzero"`
	QuotaStatus      string    `json:"quota_status,omitempty"`
	// CoolingWhy: "relay_balance" while the upstream relay refuses for its balance and the
	// bridge probes it (relay_low.go, #3052); CoolingUntil is then only the next probe.
	CoolingWhy string `json:"cooling_why,omitempty"`
	// Mention (maomao fork): how teammates address this bot on its platform (SelfMentioner),
	// so a voice-desk dispatch can hand work to it in the right channel.
	Mention string `json:"mention,omitempty"`
}

// DisplayName is the project's name for people: team_name when set (the wizard writes the name the
// user typed there when the project name had to be role-N), else the project name.
func (e *Engine) DisplayName() string {
	if p := e.displayName.Load(); p != nil && *p != "" {
		return *p
	}
	return e.name
}

// SetTeam enables the status board for this project. dir == "" disables it.
func (e *Engine) SetTeam(dir, name string, inject bool) {
	e.displayName.Store(&name) // team_name is also the project's name in the panel, board or not
	if dir == "" {
		e.team = nil
		return
	}
	if strings.HasPrefix(dir, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, dir[2:])
		}
	}
	if name == "" {
		name = e.name
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		slog.Warn("team: cannot create status dir", "dir", dir, "error", err)
		return
	}
	old := e.team
	t := &teamState{dir: dir, name: name, inject: inject, seen: map[string]*teamSession{}}
	if old != nil { // config reload: keep what we know
		old.mu.Lock()
		t.seen = old.seen
		t.board = old.board
		t.boardEnabled = old.boardEnabled
		t.boardGen = old.boardGen
		t.workspacesEnabled = old.workspacesEnabled
		if old.dynamicLead != nil {
			v := *old.dynamicLead
			t.dynamicLead = &v
		}
		old.mu.Unlock()
	}
	e.team = t
	if old == nil {
		// Restore before the first heartbeat can replace the persisted cooldown.
		path := filepath.Join(dir, e.name+".json")
		data, err := os.ReadFile(path)
		if err == nil {
			var saved teamFile
			if err := json.Unmarshal(data, &saved); err != nil {
				slog.Warn("team: cannot decode saved cooldown", "path", path, "error", err)
			} else if saved.QuotaScoped && saved.Project == e.name {
				e.capMu.Lock()
				e.capUntil = saved.CapacityUntil
				if saved.LegacyQuotaUntil.After(e.quotaUntil) {
					e.quotaUntil = saved.LegacyQuotaUntil
				}
				e.capMu.Unlock()
			} else if !saved.QuotaScoped && saved.Project == e.name && saved.CoolingUntil.After(time.Now()) {
				e.capMu.Lock()
				if saved.CoolingUntil.After(e.quotaUntil) {
					e.quotaUntil = saved.CoolingUntil
				}
				e.capMu.Unlock()
				slog.Info("team: restored provider cooldown", "project", e.name, "cooling_until", saved.CoolingUntil)
			}
		} else if !os.IsNotExist(err) {
			slog.Warn("team: cannot read saved cooldown", "path", path, "error", err)
		}
		wg := teamWGOf(e)
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.runTeamWriter()
		}()
	}
	slog.Info("team status enabled", "dir", dir, "name", name, "inject", inject)
}

// teamNoteTurn records that msg starts (or is folded into) a turn of session.
func (e *Engine) teamNoteTurn(msg *Message, session *Session) {
	t := e.team
	if t == nil {
		return
	}
	// What the user wrote, not the bridge's notes; a cron/timer turn (a th give wake-up too)
	// has its job label, not the prompt the bridge sends the agent (#597 G36: the wake-up prompt
	// showed as the task on 谁在干啥). Same text as the channel board (boardDescOf).
	task := boardDescOf(msg)
	t.mu.Lock()
	defer t.mu.Unlock()
	ts := t.seen[msg.SessionKey]
	if ts == nil {
		ts = &teamSession{}
		t.seen[msg.SessionKey] = ts
	}
	if session != nil && !session.Busy() { // a fresh turn, not one folded into a running turn
		ts.worked = false
	}
	ts.session = session
	ts.chat = msg.ChatName
	if task != "" {
		ts.task = task
	}
}

// teamNoteWork marks the current turn of sessionKey as real work (it used a tool).
func (e *Engine) teamNoteWork(sessionKey string) {
	t := e.team
	if t == nil {
		return
	}
	t.mu.Lock()
	if ts := t.seen[sessionKey]; ts != nil {
		ts.worked = true
	}
	t.mu.Unlock()
}

func (e *Engine) runTeamWriter() {
	tick := time.NewTicker(teamPollInterval)
	defer tick.Stop()
	var last []byte
	var lastWrite time.Time
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-tick.C:
		}
		if ProcessRetiring() { // #2481: a retired process leaves this to the new one (handover.go)
			continue
		}
		t := e.team
		if t == nil {
			continue
		}
		now := time.Now()
		f := teamFile{Project: e.name, Name: t.name, Mention: e.selfMention(), StaleAfterMs: teamStaleAfter.Milliseconds()}
		t.mu.Lock()
		for key, ts := range t.seen {
			if ts.relay != nil {
				ts.relay.mu.Lock()
				en := ts.relay.entry
				ts.relay.mu.Unlock()
				if !en.Busy && now.Sub(en.DoneAt) > teamRecentDone {
					delete(t.seen, key)
					continue
				}
				f.Sessions = append(f.Sessions, en)
				continue
			}
			busy := ts.session != nil && ts.session.Busy()
			if busy && !ts.busy {
				ts.since = now
			}
			if !busy && ts.busy {
				ts.doneAt = now
			}
			ts.busy = busy
			if !busy && (ts.doneAt.IsZero() || now.Sub(ts.doneAt) > teamRecentDone) {
				continue
			}
			// A turn that runs long without tools (deep reasoning) also counts as work.
			worked := ts.worked || (busy && now.Sub(ts.since) > teamBoardWorkAfter)
			en := teamEntry{Key: key, Chat: ts.chat, Task: ts.task, Busy: busy, Worked: worked}
			if busy {
				en.Since = ts.since
			} else {
				en.DoneAt = ts.doneAt
			}
			f.Sessions = append(f.Sessions, en)
		}
		pp := e.publicProgress
		t.mu.Unlock()
		if pp != nil {
			f.Tasks = pp.taskLinks()
		}
		sort.Slice(f.Sessions, func(i, j int) bool { return f.Sessions[i].Key < f.Sessions[j].Key })
		f.QuotaScoped = true
		e.capMu.Lock()
		f.CapacityUntil, f.LegacyQuotaUntil = e.capUntil, e.quotaUntil
		e.capMu.Unlock()
		f.CoolingUntil, f.QuotaStatus = teamQuotaAvailability(e, now, f.CapacityUntil, f.LegacyQuotaUntil)
		f.CoolingUntil = f.CoolingUntil.Truncate(time.Second) // whole seconds: outing-tick parses it with Python fromisoformat
		f.CoolingWhy = ""
		if relayLowActive(e) {
			f.CoolingWhy = teamCoolingRelayBalance
		}
		body, _ := json.Marshal(struct {
			S        []teamEntry
			C        time.Time
			Capacity time.Time
			Legacy   time.Time
			Quota    string
			Why      string
			T        []teamTaskLink
		}{f.Sessions, f.CoolingUntil, f.CapacityUntil, f.LegacyQuotaUntil, f.QuotaStatus, f.CoolingWhy, f.Tasks})
		if string(body) == string(last) && now.Sub(lastWrite) < teamHeartbeat {
			continue
		}
		f.Updated = now
		out, _ := json.MarshalIndent(f, "", "  ")
		path := filepath.Join(t.dir, e.name+teamStatusFileExt)
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, out, 0o644); err == nil {
			err = os.Rename(tmp, path)
			if err != nil {
				slog.Warn("team: write status failed", "error", err)
			}
		}
		last, lastWrite = body, now
	}
}

// chatOf reduces a session key "<platform>:<chat>[:<user>]" to "<platform>:<chat>", so a
// per-user session and a shared-in-channel session of the same chat compare equal.
func chatOf(key string) string {
	parts := strings.SplitN(key, ":", 3)
	// QQ uses qq:g:<groupID> for shared groups and qq:<groupID>:<userID>
	// for per-user sessions. A two-part qq:<id> addresses a private chat.
	if len(parts) == 3 && parts[0] == "qq" {
		if parts[1] == "g" {
			groupID, _, _ := strings.Cut(parts[2], ":")
			return "qq:g:" + groupID
		}
		if isAllDigits(parts[1]) && isAllDigits(parts[2]) {
			return "qq:g:" + parts[1]
		}
	}
	if len(parts) >= 2 {
		return parts[0] + ":" + parts[1]
	}
	return key
}

// teamSummary describes what the other team members are doing, for a turn in sessionKey.
// Idle teammates are listed as free, with how to @ them. Empty when there is no live teammate.
func (e *Engine) teamSummary(sessionKey string) (string, string) {
	t := e.team
	if t == nil || !t.inject {
		return "", ""
	}
	files, _ := filepath.Glob(filepath.Join(t.dir, "*"+teamStatusFileExt))
	here := chatOf(sessionKey)
	iso := e.loadChannelIsolator()
	now := time.Now()
	var lines, keys []string
	for _, path := range files {
		if filepath.Base(path) == e.name+teamStatusFileExt {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var f teamFile
		if json.Unmarshal(raw, &f) != nil || now.Sub(f.Updated) > teamStaleAfter {
			continue
		}
		quotaNote := f.quotaDispatchNote(now)
		if quotaNote != "" {
			lines = append(lines, f.Name+"："+quotaNote)
			keys = append(keys, f.Name+"|quota|"+quotaNote)
			if len(f.Sessions) == 0 {
				continue
			}
		}
		if len(f.Sessions) == 0 {
			// An idle teammate is listed too (#1329): a team made by the wizard has no roster in the
			// lead's persona, so without this line the lead never learns who it can hand work to and
			// splits everything into its own sub-agents.
			line := f.Name + "：空着，可以派活"
			if f.Mention != "" {
				line += "（@ 用 " + f.Mention + "）"
			}
			lines = append(lines, line)
			keys = append(keys, f.Name+"|idle")
			continue
		}
		for _, s := range f.Sessions {
			sAt := s.DoneAt
			if s.Busy {
				sAt = s.Since
			}
			if iso.IsDenied(e.name, s.Key, &sAt) || iso.IsDenied(e.name, s.Key, nil) {
				continue
			}
			where := "#" + s.Chat
			if chatOf(s.Key) == here {
				where = "本频道"
			} else if s.Chat == "" {
				where = "私聊/别处"
			}
			taskText := s.Task
			if chars := []rune(taskText); len(chars) > 40 {
				taskText = string(chars[:40])
			}
			task := ""
			if taskText != "" {
				task = "「" + taskText + "」"
			}
			if s.Busy {
				line := fmt.Sprintf("%s：在%s忙了 %s %s", f.Name, where, roundDur(now.Sub(s.Since)), task)
				if where != "本频道" && quotaNote == "" {
					// Busy only counts in the channel the work goes to.
					line = strings.TrimRight(line, " ") + teamElsewhereNote
				}
				lines = append(lines, line)
			} else {
				ended := "做完" // preserve legacy entries with an empty outcome
				switch s.Outcome {
				case teamWorkFailed:
					ended = "派工失败"
				case teamWorkUnconfirmed:
					ended = "结束，结果未确认"
				}
				lines = append(lines, fmt.Sprintf("%s：%s前在%s%s %s", f.Name, roundDur(now.Sub(s.DoneAt)), where, ended, task))
			}
			keys = append(keys, fmt.Sprintf("%s|%s|%t|%s", f.Name, where, s.Busy, taskText))
		}
	}
	if len(lines) == 0 {
		return "", ""
	}
	sort.Strings(lines)
	sort.Strings(keys)
	// The key leaves out elapsed times so an unchanged board is not resent.
	return "（队友状态，系统自动附上，不用回应）\n" + strings.Join(lines, "\n"), strings.Join(keys, "\n")
}

// teamElsewhereNote ends a status line for work in another channel or a DM: each channel is
// its own session, so that work does not keep the teammate from taking work here.
// teamCoolingRelayBalance: teamFile.CoolingWhy while the relay refuses for its balance.
const teamCoolingRelayBalance = "relay_balance"

const teamElsewhereNote = "（别的频道，不影响在这里派活）"

// Empty means there is positive evidence for dispatch. Old files without
// quota_status are unknown, so mixed-version peers never advertise availability.
func (f teamFile) quotaDispatchNote(now time.Time) string {
	if f.CoolingWhy == teamCoolingRelayBalance {
		// #3052: not a spent quota and no fixed end; the role resumes its own work when it is back.
		return relayLowWhy + "，正在自动重试"
	}
	if f.CoolingUntil.After(now) {
		return "额度冷却到 " + f.CoolingUntil.Local().Format("01-02 15:04") + "，先别派活，派给别人"
	}
	switch f.QuotaStatus {
	case "available":
		return ""
	case "exhausted":
		return "额度耗尽，恢复时间拿不到，先别派活，派给别人"
	default:
		return "额度未知，查不到用量，先别派活"
	}
}

func roundDur(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d 秒", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟", int(d.Minutes()))
	default:
		return fmt.Sprintf("%.1f 小时", d.Hours())
	}
}

// isTeamLead reports whether this project is the primary role (the one that reads
// the others' status; maomao fork).
func (e *Engine) isTeamLead() bool {
	t := e.team
	if t == nil {
		return false
	}
	if path := e.leadStatePath(); path != "" {
		if selected, ok := e.selectedTeamLead(); ok {
			return selected == e.name
		}
		// No explicit selection means the configured wizard lead remains active.
		return t.inject
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.dynamicLead != nil {
		return *t.dynamicLead
	}
	return t.inject
}

// setDynamicTeamLead applies a primary-role update received from the channel
// host and refreshes lead-only board/workspace services on the transition.
func (e *Engine) setDynamicTeamLead(lead bool) {
	t := e.team
	if t == nil {
		return
	}
	t.mu.Lock()
	changed := t.dynamicLead == nil || *t.dynamicLead != lead
	v := lead
	t.dynamicLead = &v
	boardEnabled, workspacesEnabled := t.boardEnabled, t.workspacesEnabled
	t.mu.Unlock()
	if !changed {
		return
	}
	if boardEnabled {
		e.SetTeamBoard(true)
	} else {
		e.SetTeamBoard(false)
	}
	if workspacesEnabled {
		e.SetTeamWorkspaces(true)
	} else {
		e.SetTeamWorkspaces(false)
	}
}

// selfMention is how teammates address this project's bot (first platform that knows it).
func (e *Engine) selfMention() string {
	for _, p := range e.platforms {
		if m, ok := p.(SelfMentioner); ok {
			if s := m.SelfMention(); s != "" {
				return s
			}
		}
	}
	return ""
}
