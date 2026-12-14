package core

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	// source: matches contrib/lead/bgrun wake_session tail length.
	bgrunTailLines = 15
	// source: per-line and total character caps; keep equal to TAIL_LINE_CHARS / TAIL_TOTAL_CHARS in
	// contrib/lead/bgrun (_log_tail). The message names the log path, so the session can read the rest.
	bgrunTailLineChars  = 300
	bgrunTailTotalChars = 3000
	// source: bounded tail read for wake prompt snippet.
	bgrunLogTailBytes = 64 * 1024
	// source: exceeds contrib/lead/bgrun three-attempt retry budget (~105s).
	bgrunPostWakeGrace = 2 * time.Minute
	// source: matches contrib/lead/bgrun _hold_or_collect window.
	bgrunSiblingCollectWindow = 60 * time.Second
)

type bgrunRecord struct {
	dir         string
	name        string
	session     string
	project     string
	handoff     string
	rc          string
	wakeText    string
	hasExit     bool
	hasWakeSent bool
	hasWakeHeld bool
	alive       bool
	exitMod     time.Time
	latestMod   time.Time
}

// recoverBackgroundRuns scans each engine's background runs directory on scheduler
// startup and schedules wake timers for recent completed or killed runs whose
// completion wake never reached the bridge (for example, when launchd killed the
// supervisor while dialBridge was waiting on a restarting api.sock).
func (ts *TimerScheduler) recoverBackgroundRuns() {
	if ts == nil || ts.store == nil {
		return
	}
	ts.mu.RLock()
	engines := make([]*Engine, 0, len(ts.engines))
	for _, e := range ts.engines {
		if e != nil && e.dataDir != "" {
			engines = append(engines, e)
		}
	}
	ts.mu.RUnlock()
	if len(engines) == 0 {
		return
	}
	sort.Slice(engines, func(i, j int) bool { return engines[i].name < engines[j].name })

	seenDirs := make(map[string]bool)
	now := time.Now()
	for _, e := range engines {
		dir := filepath.Clean(e.backgroundRunsDir())
		if seenDirs[dir] {
			continue
		}
		seenDirs[dir] = true
		ts.recoverBackgroundRunsDir(dir, engines, now)
	}
}

func (ts *TimerScheduler) recoverBackgroundRunsDir(runsDir string, engines []*Engine, now time.Time) {
	entries, err := os.ReadDir(runsDir)
	if err != nil {
		return
	}
	type siblingKey struct {
		session string
		handoff string
	}
	records := make([]bgrunRecord, 0, len(entries))
	liveSiblings := make(map[siblingKey]bool)
	latestCompletedWake := make(map[siblingKey]time.Time)

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		rec, ok := readBgrunRecord(filepath.Join(runsDir, entry.Name()), entry.Name())
		if !ok {
			continue
		}
		records = append(records, rec)
		sk := siblingKey{session: rec.session, handoff: rec.handoff}
		if !rec.hasExit && rec.alive {
			liveSiblings[sk] = true
		}
		if rec.hasWakeSent || hasLegacyCompletionWake(rec.name, rec.wakeText) {
			if cur, exists := latestCompletedWake[sk]; !exists || rec.exitMod.After(cur) {
				latestCompletedWake[sk] = rec.exitMod
			}
		}
	}

	type groupKey struct {
		project string
		session string
		handoff string
	}
	groups := make(map[groupKey][]bgrunRecord)
	engByName := make(map[string]*Engine, len(engines))
	for _, e := range engines {
		engByName[e.name] = e
	}

	for _, rec := range records {
		if rec.hasWakeSent || hasLegacyCompletionWake(rec.name, rec.wakeText) {
			continue
		}
		if !rec.hasExit && rec.alive {
			continue
		}
		if rec.hasExit && rec.alive && !strings.Contains(rec.wakeText, "叫醒失败 3 次") && now.Sub(rec.exitMod) < bgrunPostWakeGrace {
			continue
		}
		if now.Sub(rec.latestMod) > turnResumeMaxAge {
			continue
		}
		sk := siblingKey{session: rec.session, handoff: rec.handoff}
		if rec.hasWakeHeld && liveSiblings[sk] {
			continue
		}
		if !rec.hasWakeHeld && strings.HasPrefix(rec.wakeText, "攒着：") {
			if t, ok := latestCompletedWake[sk]; ok && !t.Before(rec.exitMod.Add(-bgrunSiblingCollectWindow)) {
				continue
			}
		}

		eng := resolveBackgroundRunEngine(rec.project, rec.session, engines)
		if eng == nil {
			slog.Warn("timer: cannot resolve engine for unwoken background run", "run", rec.name, "project", rec.project, "session", rec.session)
			continue
		}
		// Without TaskHandoff a free workspace has no task for deliverToTask to route or drop,
		// so skip waking an empty pool slot. When TaskHandoff is known, deliverToTask handles
		// moved, paused, and closed tasks safely.
		if rec.handoff == "" && eng.isTeamWorkspaceChat(rec.session) {
			if free, ferr := eng.teamWorkspaceFree(rec.session); ferr == nil && free {
				_ = os.WriteFile(filepath.Join(rec.dir, "wake-sent"), []byte("skipped: workspace free\n"), 0o644)
				continue
			}
		}
		if !rec.hasExit {
			if err := markKilledBackgroundRun(&rec); err != nil {
				slog.Warn("timer: mark killed background run failed", "run", rec.name, "error", err)
				continue
			}
		}
		k := groupKey{project: eng.name, session: rec.session, handoff: rec.handoff}
		groups[k] = append(groups[k], rec)
	}

	keys := make([]groupKey, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].project != keys[j].project {
			return keys[i].project < keys[j].project
		}
		if keys[i].session != keys[j].session {
			return keys[i].session < keys[j].session
		}
		return keys[i].handoff < keys[j].handoff
	})

	for _, k := range keys {
		eng := engByName[k.project]
		group := groups[k]
		sort.Slice(group, func(i, j int) bool {
			if !group[i].latestMod.Equal(group[j].latestMod) {
				return group[i].latestMod.Before(group[j].latestMod)
			}
			return group[i].name < group[j].name
		})
		ts.deliverRecoveredBackgroundRuns(eng, group, now)
	}
}

func readBgrunRecord(dir, name string) (bgrunRecord, bool) {
	sessRaw, err := os.ReadFile(filepath.Join(dir, "session"))
	if err != nil {
		return bgrunRecord{}, false
	}
	session := strings.TrimSpace(string(sessRaw))
	if session == "" {
		return bgrunRecord{}, false
	}

	rec := bgrunRecord{
		dir:     dir,
		name:    name,
		session: session,
	}
	if projRaw, err := os.ReadFile(filepath.Join(dir, "project")); err == nil {
		rec.project = strings.TrimSpace(string(projRaw))
	}
	if handoffRaw, err := os.ReadFile(filepath.Join(dir, "handoff")); err == nil {
		rec.handoff = strings.TrimSpace(string(handoffRaw))
	}
	rec.alive = backgroundRunAlive(dir)
	if exitInfo, err := os.Stat(filepath.Join(dir, "exit")); err == nil {
		rec.hasExit = true
		rec.exitMod = exitInfo.ModTime()
		if exitRaw, rerr := os.ReadFile(filepath.Join(dir, "exit")); rerr == nil {
			rec.rc = strings.TrimSpace(string(exitRaw))
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "wake-sent")); err == nil {
		rec.hasWakeSent = true
	}
	if _, err := os.Stat(filepath.Join(dir, "wake-held")); err == nil {
		rec.hasWakeHeld = true
	}
	if wakeRaw, err := os.ReadFile(filepath.Join(dir, "wake")); err == nil {
		rec.wakeText = string(wakeRaw)
	}
	for _, fn := range []string{"exit", "wake", "log", "cmd", "pid", "session"} {
		if st, err := os.Stat(filepath.Join(dir, fn)); err == nil && st.ModTime().After(rec.latestMod) {
			rec.latestMod = st.ModTime()
		}
	}
	if rec.latestMod.IsZero() {
		if st, err := os.Stat(dir); err == nil {
			rec.latestMod = st.ModTime()
		}
	}
	return rec, true
}

func hasLegacyCompletionWake(runName, wakeText string) bool {
	if wakeText == "" || runName == "" {
		return false
	}
	promptPrefix := "Prompt: 后台命令结束：运行号 " + runName
	hasPrompt := false
	hasSuccess := false
	for _, line := range strings.Split(wakeText, "\n") {
		if strings.HasPrefix(line, promptPrefix) {
			hasPrompt = true
		}
		if strings.HasPrefix(line, "叫醒成功") || strings.HasPrefix(line, "Timer created:") {
			hasSuccess = true
		}
	}
	return hasPrompt && hasSuccess
}

func markKilledBackgroundRun(rec *bgrunRecord) error {
	if err := os.WriteFile(filepath.Join(rec.dir, "exit"), []byte("137\n"), 0o644); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(rec.dir, "log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err == nil {
		_, _ = f.WriteString("[bgrun] 监督进程异常退出，桥重启补写退出码 137\n")
		_ = f.Close()
	}
	rec.hasExit = true
	rec.rc = "137"
	return nil
}

func resolveBackgroundRunEngine(project, session string, engines []*Engine) *Engine {
	if project != "" {
		for _, e := range engines {
			if e.name == project {
				return e
			}
		}
		// An explicit project that is absent or removed must not misroute to another engine.
		return nil
	}
	if len(engines) == 1 {
		return engines[0]
	}
	if owner := lookupWorkspaceOwner(engines[0].dataDir, session); owner != "" {
		for _, e := range engines {
			if e.watchOwns(nil, owner) {
				return e
			}
		}
	}
	for _, e := range engines {
		if e.sessions != nil && e.sessions.ActiveSessionID(session) != "" {
			return e
		}
	}
	return nil
}

func lookupWorkspaceOwner(dataDir, session string) string {
	if dataDir == "" {
		return ""
	}
	key := teamChatKey(session)
	teamWorkspaceStore.mu.Lock()
	st, err := loadTeamWorkspacesLocked(teamWorkspacePath(dataDir))
	teamWorkspaceStore.mu.Unlock()
	if err != nil || st == nil {
		return ""
	}
	var fallback string
	for _, list := range [][]TeamHandoff{st.Handoffs[key], st.ScriptWatches[key]} {
		for i := len(list) - 1; i >= 0; i-- {
			h := list[i]
			if h.Owner == "" {
				continue
			}
			if teamHandoffOpen(h) {
				return h.Owner
			}
			if fallback == "" {
				fallback = h.Owner
			}
		}
	}
	return fallback
}

func existingRecoveredJobID(store *TimerStore, project, handoff, desc string, now time.Time) string {
	// Scan by project rather than SessionKey because deliverToTask rewrites SessionKey when a task moves.
	for _, j := range store.ListByProject(project) {
		if j.Description == desc && j.TaskHandoff == handoff && now.Sub(j.CreatedAt) <= turnResumeMaxAge {
			return j.ID
		}
	}
	return ""
}

func (ts *TimerScheduler) deliverRecoveredBackgroundRuns(eng *Engine, group []bgrunRecord, now time.Time) {
	primary := group[len(group)-1]
	rc := primary.rc
	if rc == "" {
		rc = "137"
	}
	desc := fmt.Sprintf("bgrun 结束：%s exit=%s", primary.name, rc)
	jobID := existingRecoveredJobID(ts.store, eng.name, primary.handoff, desc, now)
	if jobID == "" {
		tail := tailFileLines(filepath.Join(primary.dir, "log"), bgrunTailLines)
		var earlier strings.Builder
		for _, o := range group[:len(group)-1] {
			orc := o.rc
			if orc == "" {
				orc = "137"
			}
			fmt.Fprintf(&earlier, "先结束的：运行号 %s，退出码 %s，日志 %s\n", o.name, orc, filepath.Join(o.dir, "log"))
		}
		logPath := filepath.Join(primary.dir, "log")
		message := fmt.Sprintf("后台命令结束：运行号 %s，退出码 %s（142 是超时）。日志 %s 末尾：\n%s\n%s接着做依赖它的下一步；没有要做的就不用回复。",
			primary.name, rc, logPath, tail, earlier.String())

		job := &TimerJob{
			ID:           GenerateTimerID(),
			Project:      eng.name,
			SessionKey:   primary.session,
			ScheduledAt:  now,
			Description:  desc,
			Prompt:       message,
			InjectIfBusy: true,
			Forward:      true,
			TaskHandoff:  primary.handoff,
			CreatedAt:    now,
		}
		if err := ts.AddJob(job); err != nil {
			slog.Error("timer: recover background run failed", "project", eng.name, "session", primary.session, "run", primary.name, "error", err)
			return
		}
		jobID = job.ID
		slog.Info("timer: recovered unwoken background run", "project", eng.name, "session", primary.session, "run", primary.name, "count", len(group), "job", jobID)
	}

	for i, r := range group {
		_ = os.Remove(filepath.Join(r.dir, "wake-held"))
		if wf, err := os.OpenFile(filepath.Join(r.dir, "wake"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
			_, _ = fmt.Fprintf(wf, "Timer created: %s\n叫醒成功（桥重启补发）\n", jobID)
			_ = wf.Close()
		}
		sent := jobID + "\n"
		if i < len(group)-1 {
			sent = "collected-by:" + primary.name + "\n"
		}
		_ = os.WriteFile(filepath.Join(r.dir, "wake-sent"), []byte(sent), 0o644)
	}
}

func tailFileLines(path string, n int) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return ""
	}
	size := info.Size()
	if size > bgrunLogTailBytes {
		if _, err := f.Seek(size-bgrunLogTailBytes, io.SeekStart); err != nil {
			return ""
		}
	}
	raw, err := io.ReadAll(f)
	if err != nil {
		return ""
	}
	text := string(raw)
	lines := strings.Split(text, "\n")
	if len(lines) > n {
		// Preserve trailing newline behavior of `tail -n 15` when file ends in '\n'.
		if lines[len(lines)-1] == "" && len(lines) > n+1 {
			lines = lines[len(lines)-(n+1):]
		} else {
			lines = lines[len(lines)-n:]
		}
	}
	return capBgrunTail(strings.Join(lines, "\n"))
}

// capBgrunTail mirrors contrib/lead/bgrun _log_tail: cut each line to bgrunTailLineChars, keep the
// last lines within bgrunTailTotalChars.
func capBgrunTail(text string) string {
	parts := strings.Split(text, "\n")
	for i, p := range parts {
		if r := []rune(p); len(r) > bgrunTailLineChars {
			parts[i] = string(r[:bgrunTailLineChars]) + fmt.Sprintf("…（本行共 %d 字，已截）", len(r))
		}
	}
	size, keep := 0, len(parts)
	for keep > 0 {
		l := len([]rune(parts[keep-1])) + 1
		if size+l > bgrunTailTotalChars+1 && keep < len(parts) {
			break
		}
		size += l
		keep--
	}
	if keep > 0 {
		return "（前面略）\n" + strings.Join(parts[keep:], "\n")
	}
	return strings.Join(parts, "\n")
}
