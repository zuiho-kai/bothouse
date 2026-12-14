package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Teammates without quota, for every role's context (#2868).
//
// 2026-12-11: grok had been exhausted since 10:10; at 20:11 橘 @-ed it with work and learned of it
// only from grok's own error. The bridge knew, and the only place a role could read it was the
// lead's "team" block, which since #1903 goes once per context (so a later change never arrives)
// and only to the primary role (橘 was the deputy that day). This block is the quota part alone:
// every role, chat and workspace, once per context and again when the list changes (injectBlock
// keys on the text). No timer: it is built from the status files when a turn is put together.

const teamQuotaBlockName = "team_quota"

// teamQuotaLines: one line per live teammate that cannot take work, sorted. A cooling line
// carries the fixed deadline and never the time left, so an unchanged state is not resent.
func teamQuotaLines(e *Engine, now time.Time) []string {
	t := e.team
	if t == nil || t.dir == "" {
		return nil
	}
	files, _ := filepath.Glob(filepath.Join(t.dir, "*"+teamStatusFileExt))
	var lines []string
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
		// Only what the bridge knows: "unknown" is not "no quota", and the lead's own block words it.
		if !f.CoolingUntil.After(now) && f.QuotaStatus != "exhausted" && f.CoolingWhy != teamCoolingRelayBalance {
			continue
		}
		name := f.Name
		if name == "" {
			name = f.Project
		}
		lines = append(lines, name+"："+f.quotaDispatchNote(now))
	}
	sort.Strings(lines)
	return lines
}

// teamQuotaBlock is the text for this delivery, "" when there is nothing to say. When every
// teammate named earlier in this context is back, it says so once.
func teamQuotaBlock(e *Engine, session *Session) string {
	lines := teamQuotaLines(e, time.Now())
	if len(lines) == 0 {
		if session == nil || !session.onceSent(teamQuotaBlockName) {
			return ""
		}
		return "（队友额度，系统自动附上，不用回应）\n之前标了没额度的队友，现在都不在没额度名单里了，可以照常派活"
	}
	return "（队友额度，系统自动附上，不用回应）\n下面的队友现在没额度，接不了活；@ 她或派给她，这句送不到她：\n" + strings.Join(lines, "\n")
}

// onceSent reports whether the block name was already sent in this agent context.
func (s *Session) onceSent(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.TurnCtx == nil {
		return false
	}
	_, ok := s.TurnCtx.Once[name]
	return ok
}
