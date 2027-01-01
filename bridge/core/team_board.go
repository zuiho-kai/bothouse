package core

// maomao fork: live "who is doing what" board.
//
// The primary role reads every project's status file (see team.go) and keeps one message per
// channel that lists each teammate on one line, edited in place, so the channel shows who is
// working on what without new messages piling up. Only real work appears: a turn that used a
// tool or ran longer than teamBoardWorkAfter. Plain chat replies leave the board unchanged.

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

// teamBoardInterval is how often the lead refreshes its boards (a var so tests can shorten it).
var teamBoardInterval = 10 * time.Second

// teamBoardFileCheck: how often the lead looks whether board.jsonl changed (a stat, no read).
var teamBoardFileCheck = time.Second

const (
	teamBoardWorkAfter = time.Minute
	teamBoardTaskRunes = 40
	teamBoardFileExt   = ".board"
)

// boardChat is what the lead remembers about one channel's board.
type boardChat struct {
	SessionKey string `json:"session_key"`
	MessageID  string `json:"message_id"`
	Content    string `json:"content"`
	// Live: the state the board was last posted with (BoardPoster's live), compared like Content.
	Live bool `json:"live,omitempty"`
	// GaveUpAt is when the platform stopped letting us edit this board (e.g.
	// it sits in an archived thread). Until the channel has newer activity the
	// board is left alone: no retries and no new board that would bump the
	// thread. Newer activity earns one more try, so a reopened thread heals.
	GaveUpAt time.Time `json:"gave_up_at,omitzero"`
}

type teamWGTracker struct {
	mu      sync.Mutex
	stopped bool
	wg      sync.WaitGroup
}

var (
	teamWGsMu sync.Mutex
	teamWGs   = map[*Engine]*teamWGTracker{}
)

func teamWGOf(e *Engine) *teamWGTracker {
	teamWGsMu.Lock()
	defer teamWGsMu.Unlock()
	if e.ctx.Err() != nil {
		return nil
	}
	tr := teamWGs[e]
	if tr == nil {
		tr = &teamWGTracker{}
		teamWGs[e] = tr
	}
	return tr
}

func startTeamGoroutine(e *Engine, fn func()) bool {
	tr := teamWGOf(e)
	if tr == nil {
		return false
	}
	tr.mu.Lock()
	if tr.stopped || e.ctx.Err() != nil {
		tr.mu.Unlock()
		return false
	}
	tr.wg.Add(1)
	tr.mu.Unlock()
	go func() {
		defer tr.wg.Done()
		fn()
	}()
	return true
}

// SetTeamBoard turns the live board on or off. It only runs on the primary role; a
// project that is no longer the lead removes the boards it posted before.
func (e *Engine) SetTeamBoard(on bool) {
	t := e.team
	if t == nil {
		return
	}
	t.mu.Lock()
	t.boardEnabled = on
	t.mu.Unlock()
	if !on || !e.isTeamLead() {
		t.mu.Lock()
		t.board = false
		t.mu.Unlock()
		if _, err := os.Stat(filepath.Join(t.dir, e.name+teamBoardFileExt)); err == nil {
			every, tries := teamBoardRetireEvery, teamBoardRetireTries
			startTeamGoroutine(e, func() {
				retireTeamBoardsWith(e, every, tries)
			})
		}
		return
	}
	t.mu.Lock()
	start := on && !t.board
	t.board = on
	if start {
		t.boardGen++
	}
	gen := t.boardGen
	t.mu.Unlock()
	if start {
		interval, fileCheck, retireTries := teamBoardInterval, teamBoardFileCheck, teamBoardRetireTries
		startTeamGoroutine(e, func() {
			runTeamBoardWith(e, gen, interval, fileCheck, retireTries)
		})
	}
}

// waitTeamBoard waits for active team writer, board publisher, or retirement goroutines to exit. Call after e.cancel().
func waitTeamBoard(e *Engine) {
	teamWGsMu.Lock()
	tr := teamWGs[e]
	delete(teamWGs, e)
	teamWGsMu.Unlock()
	if tr == nil {
		return
	}
	tr.mu.Lock()
	tr.stopped = true
	tr.mu.Unlock()
	tr.wg.Wait()
}

// runTeamBoard refreshes the boards until the board is turned off or a newer loop (gen) started.
func (e *Engine) runTeamBoard(gen uint64) {
	runTeamBoardWith(e, gen, teamBoardInterval, teamBoardFileCheck, teamBoardRetireTries)
}

func runTeamBoardWith(e *Engine, gen uint64, interval, fileCheck time.Duration, retireTries int) {
	tick := time.NewTicker(interval)
	defer tick.Stop()
	t := e.team
	statePath := filepath.Join(t.dir, e.name+teamBoardFileExt)
	boards := map[string]*boardChat{}
	if raw, err := os.ReadFile(statePath); err == nil {
		if err := json.Unmarshal(raw, &boards); err != nil {
			slog.Warn("team board: bad state file", "path", statePath, "error", err)
		}
	}
	cardTries := 0 // retireBoardPyCards runs on the first ticks until done (platforms may still be connecting)
	// The task board file changes on th give, [report], [ask] and board update/pause/done: the
	// boards follow within fileCheck instead of the next interval tick.
	fileTick := time.NewTicker(fileCheck)
	defer fileTick.Stop()
	var fileMod, poolMod time.Time
	var pending bool
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-tick.C:
		case <-fileTick.C:
			st, err := os.Stat(filepath.Join(t.dir, team.TaskBoardFile))
			if err != nil {
				continue
			}
			if st.ModTime().Equal(fileMod) {
				if !pending {
					continue
				}
				pool, err := os.Stat(teamWorkspacePath(e.dataDir))
				if err != nil || pool.ModTime().Equal(poolMod) {
					continue
				}
				poolMod = pool.ModTime()
			}
			fileMod = st.ModTime()
		}
		if ProcessRetiring() { // #2481: a retired process leaves this to the new one (handover.go)
			continue
		}
		t = e.team
		if t == nil {
			return
		}
		t.mu.Lock()
		on, cur := t.board, t.boardGen
		t.mu.Unlock()
		if !on || cur != gen {
			return
		}
		if cardTries < retireTries {
			cardTries++
			if e.retireBoardPyCards(t.dir) {
				cardTries = retireTries // all gone (or none): stop looking
			}
		}
		pending = dispatchReadySteps(e, readTeamTaskBoard(t.dir))
		files := readTeamFiles(t.dir, time.Now())
		if e.updateTeamBoards(files, boards) {
			if out, err := json.MarshalIndent(boards, "", "  "); err == nil {
				if err := AtomicWriteFile(statePath, out, 0o600); err != nil {
					slog.Warn("team board: save state failed", "error", err)
				}
			}
		}
		// The task forum shows the same board, in the same pass (team_task_forum.go).
		e.syncTaskForum()
		// ①等你定 / ②停了 in the chat itself (team_chat_state.go).
		e.updateTeamChatStates(time.Now())
	}
}

func stepGroup(items []teamTaskBoardItem, step *teamTaskBoardItem) *teamTaskBoardItem {
	for index := range items {
		group := &items[index]
		if group.ID == step.StepGoal && group.Goal && group.WholeTask && group.Chat == step.Chat && slices.Contains(group.GoalSteps, step.ID) {
			return group
		}
	}
	return nil
}

func dispatchReadySteps(lead *Engine, items []teamTaskBoardItem) bool {
	var closed map[int]bool
	var openIDs map[int]bool
	var blocked map[int]bool
	chats := map[string]bool{}
	for _, item := range items {
		if !item.StepPending || item.StepGoal <= 0 || item.DependsOn == nil || item.Chat == "" || item.WS != "" || goalBlocked(&item) || chats[item.Chat] {
			continue
		}
		if blocked == nil {
			blocked = followBlocked(items)
			closed = closedBoardIDs(lead.team.dir)
			openIDs = make(map[int]bool, len(items))
			for _, active := range items {
				openIDs[active.ID] = true
			}
		}
		parent := stepGroup(items, &item)
		if blocked[item.ID] || goalBlocked(parent) ||
			blocked[parent.SplitAnchor] || !boardDepsClosedOutsideOpen(item.DependsOn, closed, openIDs) || chatConnecting(lead, item.Chat) {
			continue
		}
		chats[item.Chat] = true
		out, err := lead.runLeadScript(item.Chat, "th", "ready")
		if err != nil {
			slog.Warn("team board: step handoff failed", "chat", item.Chat, "error", err, "detail", strings.TrimSpace(string(out)))
		} else if len(out) != 0 {
			slog.Info("team board: assigned ready steps", "chat", item.Chat, "result", strings.TrimSpace(string(out)))
		}
	}
	return len(chats) != 0
}

func boardDepsClosedOutsideOpen(deps []int, closed, openIDs map[int]bool) bool {
	for _, d := range deps {
		if d != 0 && (openIDs[d] || !closed[d]) {
			return false
		}
	}
	return true
}

// teamBoardRetireTries bounds how long a former lead keeps trying to delete its
// old boards (platforms may still be connecting right after start).
var (
	teamBoardRetireTries = 30
	teamBoardRetireEvery = teamBoardInterval
)

// retireTeamBoards deletes this project's old boards (e.g. after the lead moved
// to another bot), then the state file. Boards that fail with a temporary error
// stay in the file so the next start tries again; boards the platform reports as
// unremovable are dropped after one try.
func (e *Engine) retireTeamBoards() {
	retireTeamBoardsWith(e, teamBoardRetireEvery, teamBoardRetireTries)
}

func retireTeamBoardsWith(e *Engine, every time.Duration, tries int) {
	statePath := filepath.Join(e.team.dir, e.name+teamBoardFileExt)
	tick := time.NewTicker(every)
	defer tick.Stop()
	for try := 0; try < tries; try++ {
		select {
		case <-e.ctx.Done():
			return
		case <-tick.C:
		}
		// At start SetTeamBoard can run before the relay manager is set, so a stale lead.json
		// naming a role that no longer exists is trusted and the real lead looks like a former
		// one. Re-check before deleting: if this project is the lead (board on) after all, keep
		// the boards and edit them in place instead of deleting and reposting every channel's
		// pinned table (user, 2026-11-05: 「频道已经没有东西更新了，突然间来一个任务表更新」).
		if e.isTeamLead() {
			t := e.team
			t.mu.Lock()
			on := t.boardEnabled
			t.mu.Unlock()
			if on {
				slog.Info("team board: still the lead, old boards kept", "project", e.name)
				e.SetTeamBoard(true)
				return
			}
		}
		raw, err := os.ReadFile(statePath)
		if err != nil {
			return
		}
		boards := map[string]*boardChat{}
		if err := json.Unmarshal(raw, &boards); err != nil {
			slog.Warn("team board: bad state file", "path", statePath, "error", err)
			return
		}
		for chat, b := range boards {
			platform, _, _ := strings.Cut(chat, ":")
			remover, ok := e.platformForName(platform).(BoardRemover)
			if !ok {
				continue
			}
			if b.MessageID != "" {
				ctx, cancel := context.WithTimeout(e.ctx, 15*time.Second)
				err := remover.RemoveBoard(ctx, b.SessionKey, b.MessageID)
				cancel()
				if errors.Is(err, ErrDeliveryUnrecoverable) {
					// Retrying cannot help (archived thread, lost access): forget it.
					slog.Warn("team board: old board cannot be removed, giving up", "chat", chat, "error", err)
					delete(boards, chat)
					continue
				}
				if err != nil {
					slog.Warn("team board: remove old board failed", "chat", chat, "error", err)
					continue
				}
			}
			slog.Info("team board: removed old board (no longer lead)", "chat", chat)
			delete(boards, chat)
		}
		if len(boards) == 0 {
			if err := os.Remove(statePath); err != nil {
				slog.Warn("team board: remove state failed", "error", err)
			}
			return
		}
		if out, err := json.MarshalIndent(boards, "", "  "); err == nil {
			if err := AtomicWriteFile(statePath, out, 0o600); err != nil {
				slog.Warn("team board: save retirement state failed", "error", err)
			}
		}
	}
}

// boardPyCardsFile: <team_status_dir>/board-cards.state, {"<Discord channel id>": "<message id>"},
// the pinned task cards contrib/gate/board.py posted with a Discord token before the native board
// rendered board.jsonl (#597 K9). Those cards are no longer edited.
const boardPyCardsFile = "board-cards.state"

// retireBoardPyCards deletes board.py's old pinned cards, so a channel shows one task board (the
// native one) and no frozen copy. Deleted or unremovable cards leave the file; it is removed when
// empty. Reports whether nothing is left to retire.
func (e *Engine) retireBoardPyCards(dir string) bool {
	path := filepath.Join(dir, boardPyCardsFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		return true
	}
	cards := map[string]string{}
	if err := json.Unmarshal(raw, &cards); err != nil {
		slog.Warn("team board: bad board.py card state, left alone", "path", path, "error", err)
		return true
	}
	remover, ok := e.platformForName("discord").(BoardRemover)
	if !ok {
		return len(cards) == 0
	}
	changed := false
	for ch, mid := range cards {
		key := ch
		if !strings.Contains(key, ":") {
			key = "discord:" + ch
		}
		if mid != "" {
			ctx, cancel := context.WithTimeout(e.ctx, 15*time.Second)
			err := remover.RemoveBoard(ctx, key, mid)
			cancel()
			if err != nil && !errors.Is(err, ErrDeliveryUnrecoverable) {
				slog.Warn("team board: remove board.py card failed, will retry", "chat", key, "error", err)
				continue
			}
			if err != nil {
				slog.Warn("team board: board.py card cannot be removed, giving up", "chat", key, "error", err)
			} else {
				slog.Info("team board: removed board.py pinned card (moved to the team board)", "chat", key)
			}
		}
		delete(cards, ch)
		changed = true
	}
	if len(cards) == 0 {
		if err := os.Remove(path); err != nil {
			slog.Warn("team board: remove board.py card state failed", "error", err)
		}
		return true
	}
	if changed {
		if out, err := json.Marshal(cards); err == nil {
			if err := AtomicWriteFile(path, out, 0o600); err != nil {
				slog.Warn("team board: save board.py card state failed", "error", err)
			}
		}
	}
	return false
}

// updateTeamBoards posts or edits each channel's board; it reports whether boards changed.
func (e *Engine) updateTeamBoards(files []teamFile, boards map[string]*boardChat) bool {
	// A channel gets a board once real work shows up there; after that it stays and is kept current.
	// lastActive is each channel's newest work time, used to retry a given-up board.
	lastActive := map[string]time.Time{}
	noteActive := func(chat string, ts ...time.Time) {
		for _, t := range ts {
			if t.After(lastActive[chat]) {
				lastActive[chat] = t
			}
		}
	}
	// Workspace channels (isTeamWorkspaceChat) get the task board plus other channels' running
	// items; a team chat channel (isTeamChat) the task board alone; any other channel no board.
	// A board exists only while it has an item in work or waiting on the user. Looked up once per
	// chat per pass.
	kinds := map[string]teamBoardKind{}
	kindOf := func(chat string) teamBoardKind {
		k, ok := kinds[chat]
		if !ok {
			k = e.teamBoardKindOf(chat)
			kinds[chat] = k
		}
		return k
	}
	// Only open items: no 今天做完 block (user, 2026-10-28: 「完成的也没必要显示」).
	var items []teamTaskBoardItem
	now := time.Now()
	iso := e.loadChannelIsolator()
	if e.team != nil {
		place := e.teamTaskBoardPlacer()
		items = e.dropGoneTeamTaskBoard(placeTeamTaskBoard(place, readTeamTaskBoard(e.team.dir)))
		syncMilestoneCards(e, items, now)
	}
	var links []teamTaskLink
	for _, f := range files {
		links = append(links, f.Tasks...)
	}
	for _, it := range items { // a chat with task-board items gets a board too (board.py no longer posts its own card)
		for _, key := range it.chats() {
			if boards[key] == nil && kindOf(key) != teamBoardNone {
				boards[key] = &boardChat{SessionKey: key}
			}
		}
	}
	for _, f := range files {
		for _, task := range f.Tasks {
			if !listedTaskState(task.State) || !boardTaskURL(task.URL) || task.SessionKey == "" {
				continue
			}
			// A listed task card is a board item: it creates/keeps the workspace board even with
			// no tool activity. Bot busy/idle alone no longer creates one (no 谁在干啥 lines).
			chat := chatOf(task.SessionKey)
			if boards[chat] == nil && kindOf(chat) == teamBoardFull {
				boards[chat] = &boardChat{SessionKey: task.SessionKey}
			}
			noteActive(chat, task.UpdatedAt)
			for _, m := range task.Members {
				noteActive(chat, m.UpdatedAt)
			}
		}
		for _, s := range f.Sessions {
			if !s.Worked || s.Chat == "" {
				continue
			}
			noteActive(chatOf(s.Key), s.Since, s.DoneAt)
		}
	}
	changed := false
	for chat, b := range boards {
		kind := kindOf(chat)
		if kind == teamBoardSummary && !teamTaskBoardHasEntries(items, chat) && b.MessageID == "" {
			// A team chat gets its table once it has task-board items here (a side chat that handed
			// off once is a team chat too); after that the one pinned table stays and is edited in
			// place, also when empty (user, 2026-10-30: 全频道只留一张，不再发新的).
			kind = teamBoardNone
		}
		if kind == teamBoardNone {
			// A board posted before boards were limited to workspaces and team chats with items: delete it.
			if e.removeTeamBoard(chat, b) {
				delete(boards, chat)
				changed = true
			}
			continue
		}
		if !b.GaveUpAt.IsZero() {
			if !lastActive[chat].After(b.GaveUpAt) {
				continue
			}
			// New activity since we gave up: try once more (thread may be reopened).
			b.GaveUpAt = time.Time{}
			changed = true
		}
		// The board keeps its task-card index entries and board.py items; the 谁在干啥 member
		// roster is gone (user, 2026-10-28: 「老是刷新没必要」), so bot busy/idle no longer edits it.
		var content string
		live := teamTaskBoardLive(items, chat, time.Now())
		index, indexLive := renderTeamTaskIndex(files, chat, e.i18n.CurrentLang())
		if kind == teamBoardFull {
			content = withTeamTaskBoard(index, func(budget int) string {
				return renderWorkspaceTaskBoardFitFor(items, chat, e.name, iso, now, budget)
			})
			live = live || indexLive
		} else {
			body := renderTeamTaskTableFor(items, links, chat, e.name, iso, now, true)
			if runeLen(teamTaskTableHeader(now)+"\n"+body) > backfillMaxMsgRunes {
				// A waiting question too long for one post: name it on its row and leave the whole
				// text to its post (the row links there) instead of cutting it by lines below.
				body = renderTeamTaskTableFor(items, links, chat, e.name, iso, now, false)
			}
			if body == "" {
				body = "现在没有在做或等你看的"
			}
			if body == teamTaskTableBody(b.Content) {
				content = b.Content // unchanged: keep the time it last changed
			} else {
				content = teamTaskTableHeader(now) + "\n" + body
			}
		}
		content = cutTeamBoardLines(content, backfillMaxMsgRunes, "")
		if content == "" {
			// Nothing in work or waiting on the user here: delete the board instead of keeping
			// an empty one; the next item posts a new one.
			if e.removeTeamBoard(chat, b) {
				if b.MessageID != "" {
					changed = true
				}
				delete(boards, chat)
			}
			continue
		}
		// The card state comes from the same data as the text: a task-board item still in work.
		if content == b.Content && live == b.Live {
			continue
		}
		platform, _, _ := strings.Cut(chat, ":")
		pf := e.platformForName(platform)
		poster, ok := pf.(BoardPoster)
		if !ok {
			continue
		}
		ctx, cancel := context.WithTimeout(e.ctx, 15*time.Second)
		prevID := b.MessageID
		id, err := poster.UpsertBoard(ctx, b.SessionKey, b.MessageID, content, live)
		cancel()
		// A successful send can be followed by a failed pin. Persist its ID
		// before retrying so recovery edits/pins the same board.
		if id != "" && id != b.MessageID {
			b.MessageID = id
			changed = true
		}
		if errors.Is(err, ErrDeliveryUnrecoverable) {
			slog.Warn("team board: board can no longer be edited, giving up until new activity", "chat", chat, "error", err)
			// Never earlier than the activity just seen, so it is not retried again.
			b.GaveUpAt = time.Now()
			if lastActive[chat].After(b.GaveUpAt) {
				b.GaveUpAt = lastActive[chat]
			}
			changed = true
			continue
		}
		if err != nil {
			slog.Warn("team board: update failed", "chat", chat, "error", err)
			// a missing permission (pin) is said once in that channel, in plain words
			e.permissionNotice(e.ctx, pf, b.SessionKey, err)
			continue
		}
		if id != "" && id != prevID {
			// a new board was posted and pinned: the pin permission is there again
			e.clearPermissionNotice(b.SessionKey, PermPinMessages)
		}
		b.MessageID, b.Content, b.Live = id, content, live
		changed = true
	}
	return changed
}

// teamTaskBoardHasEntries: chat's task board has an open item. 待办 does not count: a chat that only
// queued small fixes behind bugs gets no new pinned board (the chat runs `board backlog` to see them);
// a board it already had stays and ends with the 「待办 N 件」 count.
func teamTaskBoardHasEntries(items []teamTaskBoardItem, chat string) bool {
	for _, it := range items {
		if it.shownIn(chat) && it.Backlog == "" {
			return true
		}
	}
	return false
}

// teamBoardKind: what board a channel gets.
type teamBoardKind int

const (
	teamBoardNone    teamBoardKind = iota // no board; an old one is deleted
	teamBoardSummary                      // team chat: the pinned task-board summary only, while it has items
	teamBoardFull                         // workspace: who is doing what, task board, other channels
)

// teamBoardKindOf: the board chat gets (isTeamWorkspaceChat, else isTeamChat).
func (e *Engine) teamBoardKindOf(chat string) teamBoardKind {
	switch {
	case e.isTeamWorkspaceChat(chat):
		return teamBoardFull
	case e.isTeamChat(chat), standsInFor(e.agent) != "":
		// An agent that stands in for a CLI (an app's own team agent) hands work out inside its own
		// team, never to a workspace, so its chats are not recorded as team chats; their task-board items still need the board.
		return teamBoardSummary
	}
	return teamBoardNone
}

// removeTeamBoard deletes chat's board message (BoardRemover); it reports whether the board is
// gone or can never be removed, so the caller forgets it. A temporary error keeps it for a retry.
func (e *Engine) removeTeamBoard(chat string, b *boardChat) bool {
	if b.MessageID == "" {
		return true
	}
	platform, _, _ := strings.Cut(chat, ":")
	remover, ok := e.platformForName(platform).(BoardRemover)
	if !ok {
		slog.Warn("team board: platform cannot remove boards, board outside a workspace left", "chat", chat)
		return false
	}
	ctx, cancel := context.WithTimeout(e.ctx, 15*time.Second)
	err := remover.RemoveBoard(ctx, b.SessionKey, b.MessageID)
	cancel()
	switch {
	case errors.Is(err, ErrDeliveryUnrecoverable):
		slog.Warn("team board: board outside a workspace cannot be removed, giving up", "chat", chat, "error", err)
	case err != nil:
		slog.Warn("team board: remove board outside a workspace failed, will retry", "chat", chat, "error", err)
		return false
	default:
		slog.Info("team board: removed board outside a workspace", "chat", chat)
	}
	return true
}

type teamStatusFileCached struct {
	stamp FileStamp
	file  teamFile
	valid bool
}

type teamFilesDirCacheEntry struct {
	mu       sync.Mutex
	lastUsed atomic.Int64
	dirStamp FileStamp
	loaded   bool
	paths    []string
	files    map[string]*teamStatusFileCached
}

type teamFilesDirCacheStore struct {
	mu      sync.Mutex
	entries map[string]*teamFilesDirCacheEntry
	clock   atomic.Int64
}

var teamFilesCache = &teamFilesDirCacheStore{
	entries: make(map[string]*teamFilesDirCacheEntry),
}

func (c *teamFilesDirCacheStore) entryFor(dir string) *teamFilesDirCacheEntry {
	key := filepath.Clean(dir)
	tick := c.clock.Add(1)
	c.mu.Lock()
	defer c.mu.Unlock()
	if ent, ok := c.entries[key]; ok {
		ent.lastUsed.Store(tick)
		return ent
	}
	if len(c.entries) >= boardCacheMaxEntries {
		var oldestKey string
		var oldestTick int64
		for k, v := range c.entries {
			lu := v.lastUsed.Load()
			if oldestKey == "" || lu < oldestTick {
				oldestKey = k
				oldestTick = lu
			}
		}
		if oldestKey != "" {
			delete(c.entries, oldestKey)
		}
	}
	ent := &teamFilesDirCacheEntry{files: map[string]*teamStatusFileCached{}}
	ent.lastUsed.Store(tick)
	c.entries[key] = ent
	return ent
}

func isTeamBridgeMetaJSON(name string) bool {
	switch name {
	case taskForumFile, "goal-follow.json", "milestone-cards.json", taskForumQuoteCacheFile:
		return true
	}
	return false
}

// readTeamFiles loads every fresh status file in dir, sorted by project.
func readTeamFiles(dir string, now time.Time) []teamFile {
	if dir == "" {
		return nil
	}
	cleanDir := filepath.Clean(dir)
	dirStamp, err := StatFileStamp(cleanDir)
	if err != nil || !dirStamp.Exists() {
		return nil
	}
	ent := teamFilesCache.entryFor(cleanDir)
	ent.mu.Lock()
	defer ent.mu.Unlock()
	if !ent.loaded || ent.dirStamp != dirStamp {
		entries, err := os.ReadDir(cleanDir)
		if err != nil {
			return nil
		}
		paths := make([]string, 0, len(entries))
		present := make(map[string]struct{}, len(entries))
		for _, e := range entries {
			name := e.Name()
			if !strings.HasSuffix(name, teamStatusFileExt) {
				continue
			}
			p := filepath.Join(cleanDir, name)
			paths = append(paths, p)
			present[p] = struct{}{}
		}
		for p := range ent.files {
			if _, ok := present[p]; !ok {
				delete(ent.files, p)
			}
		}
		ent.paths = paths
		ent.dirStamp = dirStamp
		ent.loaded = true
	}

	var files []teamFile
	for _, path := range ent.paths {
		fStamp, err := StatFileStamp(path)
		if err != nil || !fStamp.Exists() {
			delete(ent.files, path)
			continue
		}
		cached := ent.files[path]
		if cached == nil || cached.stamp != fStamp {
			cached = &teamStatusFileCached{stamp: fStamp}
			// A project can share a metadata basename. The status writer emits
			// project first, so inspect the first key before reading a large file.
			if isTeamBridgeMetaJSON(filepath.Base(path)) {
				f, err := os.Open(path)
				if err != nil {
					continue
				}
				dec := json.NewDecoder(f)
				_, err = dec.Token()
				key, keyErr := dec.Token()
				f.Close()
				if err == nil && keyErr == nil && key != "project" {
					ent.files[path] = cached
					continue
				}
			}
			raw, rErr := os.ReadFile(path)
			if rErr != nil {
				delete(ent.files, path)
				continue
			}
			var f teamFile
			if json.Unmarshal(raw, &f) == nil && !f.Updated.IsZero() {
				cached.file = f
				cached.valid = true
			}
			ent.files[path] = cached
		}
		if cached.valid && now.Sub(cached.file.Updated) <= teamStaleAfter {
			files = append(files, cached.file)
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Project < files[j].Project })
	return files
}

var teamMemberStatus = map[string]string{
	"queued": "待开始", "running": "进行中", "waiting": "等待中",
	"completed": "已完成", "failed": "失败", "cancelled": "已取消", "interrupted": "已中断",
}
