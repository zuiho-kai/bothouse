package core

import (
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
)

// ProjectStartFailure describes a project that failed to start or was skipped
// for an error (for example, its agent CLI is missing, multi-workspace base_dir
// creation failed, or hot-load run_as_user checks failed). Projects stopped
// intentionally with `module disable` are never recorded here.
type ProjectStartFailure struct {
	Project string
	Reason  string
}

var projectStartNotice struct {
	sync.Mutex
	pending  []ProjectStartFailure
	notified map[string]bool // key: project + "\x00" + reason
}

func projectStartNoticeKey(f ProjectStartFailure) string {
	return f.Project + "\x00" + f.Reason
}

// ClearProjectStartFailures resets queued and sent startup failure notices (for tests).
func ClearProjectStartFailures() {
	projectStartNotice.Lock()
	projectStartNotice.pending = nil
	projectStartNotice.notified = nil
	projectStartNotice.Unlock()
}

// ClearProjectStartFailure forgets prior failure notices for project after it
// starts cleanly, so a later failure for the same reason will notify again.
func ClearProjectStartFailure(project string) {
	if project == "" {
		return
	}
	prefix := project + "\x00"
	projectStartNotice.Lock()
	for k := range projectStartNotice.notified {
		if strings.HasPrefix(k, prefix) {
			delete(projectStartNotice.notified, k)
		}
	}
	projectStartNotice.Unlock()
}

// RecordProjectStartFailure queues a startup project failure to be sent once
// platforms are ready via FlushProjectStartFailures. Duplicate project+reason
// pairs within one startup are recorded only once.
func RecordProjectStartFailure(project, reason string) {
	project = strings.TrimSpace(project)
	reason = strings.TrimSpace(reason)
	if project == "" {
		return
	}
	if reason == "" {
		reason = "unknown error"
	}
	f := ProjectStartFailure{Project: project, Reason: reason}
	projectStartNotice.Lock()
	for _, existing := range projectStartNotice.pending {
		if existing.Project == f.Project && existing.Reason == f.Reason {
			projectStartNotice.Unlock()
			return
		}
	}
	projectStartNotice.pending = append(projectStartNotice.pending, f)
	projectStartNotice.Unlock()
}

// FlushProjectStartFailures sends all queued startup project failure notices
// once through the team lead engine (or the first engine that can reach the
// owner privately). Called from main once platforms are up.
func FlushProjectStartFailures(engines []*Engine, store *CronStore) {
	projectStartNotice.Lock()
	pending := projectStartNotice.pending
	projectStartNotice.pending = nil
	projectStartNotice.Unlock()
	for _, f := range pending {
		NotifyProjectStartFailure(engines, store, f)
	}
}

// NotifyProjectStartFailure sends a single summary notice for a project that
// failed to start, including any cron jobs attached to that project.
// It delivers to the current team lead's session first (waking the lead via
// leadAutowake so it can investigate or handle it); when no team lead session
// is reachable, it falls back to telling the owner privately via tellOwner.
// Repeated calls for the same project+reason are suppressed until
// ClearProjectStartFailure is called.
func NotifyProjectStartFailure(engines []*Engine, store *CronStore, f ProjectStartFailure) bool {
	f.Project = strings.TrimSpace(f.Project)
	f.Reason = strings.TrimSpace(f.Reason)
	if f.Project == "" {
		return false
	}
	if f.Reason == "" {
		f.Reason = "unknown error"
	}
	key := projectStartNoticeKey(f)
	projectStartNotice.Lock()
	if projectStartNotice.notified == nil {
		projectStartNotice.notified = map[string]bool{}
	}
	if projectStartNotice.notified[key] {
		projectStartNotice.Unlock()
		return false
	}
	projectStartNotice.Unlock()

	text := formatProjectStartNotice(f, store)
	ordered := orderEnginesLeadFirst(engines)
	markNotified := func() {
		projectStartNotice.Lock()
		if projectStartNotice.notified == nil {
			projectStartNotice.notified = map[string]bool{}
		}
		projectStartNotice.notified[key] = true
		projectStartNotice.Unlock()
	}

	if lead, chat, ok := wakeProjectStartNoticeLead(ordered, store, f, text); ok {
		markNotified()
		slog.Info("project start notice: team lead notified", "project", f.Project, "lead", lead.name, "chat", chat)
		return true
	}

	for _, e := range ordered {
		if e != nil && tellOwner(e, "", text) == nil {
			markNotified()
			slog.Info("project start notice: fallback owner notified", "project", f.Project, "via", e.name)
			return true
		}
	}
	slog.Error("project start notice: reached nobody", "project", f.Project, "reason", f.Reason, "notice", text)
	return false
}

func wakeProjectStartNoticeLead(ordered []*Engine, store *CronStore, f ProjectStartFailure, text string) (*Engine, string, bool) {
	prompt := formatProjectStartLeadPrompt(f.Project, text)
	desc := "项目启动失败：" + f.Project
	for _, e := range ordered {
		if e == nil || !e.isTeamLead() {
			continue
		}
		for _, chat := range projectStartNoticeLeadChats(e, store, f.Project) {
			plat, _, ok := strings.Cut(chat, ":")
			if !ok || plat == "" {
				continue
			}
			if leadAutowakeHook == nil && e.lookupReadyPlatform(plat) == nil {
				continue
			}
			if leadAutowake(e, chat, desc, prompt, 0) {
				return e, chat, true
			}
		}
	}
	return nil, "", false
}

func projectStartNoticeLeadChats(lead *Engine, store *CronStore, failedProject string) []string {
	var candidates []string
	seen := map[string]bool{}
	add := func(sessionKey string) {
		chat := chatOf(strings.TrimSpace(sessionKey))
		if chat == "" || seen[chat] {
			return
		}
		plat, id, ok := strings.Cut(chat, ":")
		if !ok || plat == "" || id == "" {
			return
		}
		if plat == "relay" || plat == "cron" {
			return
		}
		if lead.isTeamWorkspaceChat(chat) {
			return
		}
		seen[chat] = true
		candidates = append(candidates, chat)
	}

	// 1. Loaded non-workspace parent chats on team-workspace platforms.
	for _, c := range lead.teamLeadChats() {
		add(c)
	}
	// 2. Recorded team workspace parent chats (works right after restart before sessions load).
	for _, c := range teamWorkspaceParentChats(lead) {
		add(c)
	}
	// 3. Any other loaded non-workspace sessions on this lead's platforms.
	for _, manager := range lead.allSessionManagers() {
		for _, key := range manager.UserKeys() {
			add(key)
		}
	}
	// 4. Cron jobs attached to the failed project or lead (fallback channel hint).
	if store != nil {
		for _, j := range store.ListByProject(failedProject) {
			if j != nil {
				add(j.SessionKey)
			}
		}
		for _, j := range store.ListByProject(lead.name) {
			if j != nil {
				add(j.SessionKey)
			}
		}
	}

	// Prefer chats whose platform is actually ready on this lead engine.
	ready := make([]string, 0, len(candidates))
	other := make([]string, 0, len(candidates))
	for _, c := range candidates {
		plat, _, _ := strings.Cut(c, ":")
		if lead.lookupReadyPlatform(plat) != nil {
			ready = append(ready, c)
		} else {
			other = append(other, c)
		}
	}
	return append(ready, other...)
}

func teamWorkspaceParentChats(e *Engine) []string {
	if e == nil || e.dataDir == "" {
		return nil
	}
	teamWorkspaceStore.mu.Lock()
	defer teamWorkspaceStore.mu.Unlock()
	st, err := loadTeamWorkspacesLocked(teamWorkspacePath(e.dataDir))
	if err != nil || st == nil || len(st.Parents) == 0 {
		return nil
	}
	out := make([]string, 0, len(st.Parents))
	for chat := range st.Parents {
		out = append(out, chat)
	}
	sort.Strings(out)
	return out
}

func formatProjectStartLeadPrompt(project, notice string) string {
	return fmt.Sprintf("[项目启动失败通知] 这条汇总先发给你（当前主角色），没有直接私信用户。\n\n%s\n\n"+
		"你是当前主角色：请排查原因或安排处理；需要让用户知道时在本频道简要汇报，确实不用打扰用户时处理完回 NO_REPLY。",
		notice)
}

func orderEnginesLeadFirst(engines []*Engine) []*Engine {
	if len(engines) <= 1 {
		return engines
	}
	out := make([]*Engine, 0, len(engines))
	for _, e := range engines {
		if e != nil && e.isTeamLead() {
			out = append(out, e)
		}
	}
	for _, e := range engines {
		if e != nil && !e.isTeamLead() {
			out = append(out, e)
		}
	}
	return out
}

func formatProjectStartNotice(f ProjectStartFailure, store *CronStore) string {
	var b strings.Builder
	fmt.Fprintf(&b, "⚠️ 项目「%s」启动失败，当前不可用。\n原因：%s", f.Project, truncateStr(f.Reason, 400))

	var disabled, enabled []*CronJob
	if store != nil {
		for _, j := range store.ListByProject(f.Project) {
			if j == nil {
				continue
			}
			if !j.Enabled {
				disabled = append(disabled, j)
			} else {
				enabled = append(enabled, j)
			}
		}
	}
	if len(disabled) > 0 {
		fmt.Fprintf(&b, "\n已停用的定时任务（%d 个）：", len(disabled))
		for _, j := range disabled {
			fmt.Fprintf(&b, "\n- %s（ID: %s）", cronJobLabel(j), j.ID)
			if j.LastError != "" {
				if j.FailStreak > 0 {
					fmt.Fprintf(&b, "：连续失败 %d 次，上次报错：%s", j.FailStreak, truncateStr(j.LastError, 160))
				} else {
					fmt.Fprintf(&b, "：上次报错：%s", truncateStr(j.LastError, 160))
				}
			} else {
				b.WriteString("：已停用")
			}
		}
	}
	if len(enabled) > 0 {
		fmt.Fprintf(&b, "\n受影响但仍启用的定时任务（%d 个，项目恢复前执行会报 project %q not found）：", len(enabled), f.Project)
		for _, j := range enabled {
			fmt.Fprintf(&b, "\n- %s（ID: %s）", cronJobLabel(j), j.ID)
			if j.FailStreak > 0 && j.LastError != "" {
				fmt.Fprintf(&b, "：连续失败 %d 次，上次报错：%s", j.FailStreak, truncateStr(j.LastError, 160))
			}
		}
	}
	if len(disabled) > 0 {
		b.WriteString("\n恢复办法：修复上述原因后重启或重载桥；确认项目恢复后用 bothouse cron enable <任务ID> 重新启用已停用任务。")
	} else {
		b.WriteString("\n恢复办法：修复上述原因后重启或重载桥。")
	}
	return b.String()
}
