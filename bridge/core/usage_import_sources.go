package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const usageDirCacheMaxEntries = 64

type claudeSubCache struct {
	subStamp FileStamp
	loaded   bool
	files    []string
}

type claudeProjCache struct {
	stamp     FileStamp
	loaded    bool
	mainFiles []string
	subDirs   map[string]*claudeSubCache
}

type claudeDirCacheEntry struct {
	mu        sync.Mutex
	lastUsed  atomic.Int64
	rootStamp FileStamp
	loaded    bool
	allDirty  bool
	projs     map[string]*claudeProjCache
	projNames []string
	allFiles  []string
}

type claudeDirCacheStore struct {
	mu      sync.Mutex
	entries map[string]*claudeDirCacheEntry
	clock   atomic.Int64
}

var claudeUsageCache = &claudeDirCacheStore{
	entries: make(map[string]*claudeDirCacheEntry),
}

func (c *claudeDirCacheStore) entryFor(dir string) *claudeDirCacheEntry {
	key := filepath.Clean(dir)
	tick := c.clock.Add(1)
	c.mu.Lock()
	defer c.mu.Unlock()
	if ent, ok := c.entries[key]; ok {
		ent.lastUsed.Store(tick)
		return ent
	}
	if len(c.entries) >= usageDirCacheMaxEntries {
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
	ent := &claudeDirCacheEntry{projs: map[string]*claudeProjCache{}}
	ent.lastUsed.Store(tick)
	c.entries[key] = ent
	return ent
}

func (ent *claudeDirCacheEntry) refreshProjNamesLocked(dir string) (bool, error) {
	rootStamp, err := StatFileStamp(dir)
	if err != nil {
		return false, err
	}
	if !rootStamp.Exists() {
		changed := ent.loaded || len(ent.allFiles) > 0
		ent.rootStamp = FileStamp{}
		ent.loaded = false
		ent.projs = map[string]*claudeProjCache{}
		ent.projNames = nil
		ent.allFiles = nil
		return changed, nil
	}
	if ent.loaded && ent.rootStamp == rootStamp {
		return false, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	present := make(map[string]struct{}, len(entries))
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		present[name] = struct{}{}
		names = append(names, name)
		if ent.projs[name] == nil {
			ent.projs[name] = &claudeProjCache{subDirs: map[string]*claudeSubCache{}}
		}
	}
	for name := range ent.projs {
		if _, ok := present[name]; !ok {
			delete(ent.projs, name)
		}
	}
	ent.projNames = names
	ent.rootStamp = rootStamp
	ent.loaded = true
	return true, nil
}

// ClaudeCodeUsageSource reads ~/.claude/projects/*/<sessionId>.jsonl and the
// subagent logs under */<sessionId>/subagents/. Each assistant line carries
// message.usage for one API response; one response (message.id) is written on
// several lines, so message.id is the dedup key.
type ClaudeCodeUsageSource struct{ Dir string } // Dir: the .claude/projects directory

func (ClaudeCodeUsageSource) Name() string { return "claudecode" }

func (s ClaudeCodeUsageSource) Files() ([]string, error) {
	if s.Dir == "" {
		return nil, nil
	}
	ent := claudeUsageCache.entryFor(s.Dir)
	ent.mu.Lock()
	defer ent.mu.Unlock()
	changed, err := ent.refreshProjNamesLocked(s.Dir)
	if err != nil || !ent.loaded {
		return nil, err
	}
	for _, proj := range ent.projNames {
		pc := ent.projs[proj]
		projDir := filepath.Join(s.Dir, proj)
		pStamp, err := StatFileStamp(projDir)
		if err != nil || !pStamp.Exists() {
			if len(pc.mainFiles) > 0 || len(pc.subDirs) > 0 {
				pc.mainFiles = nil
				pc.subDirs = map[string]*claudeSubCache{}
				changed = true
			}
			pc.stamp = FileStamp{}
			pc.loaded = false
			continue
		}
		if !pc.loaded || pc.stamp != pStamp {
			entries, err := os.ReadDir(projDir)
			if err != nil {
				continue
			}
			var mainFiles []string
			nextSubs := map[string]*claudeSubCache{}
			for _, e := range entries {
				name := e.Name()
				if strings.HasSuffix(name, ".jsonl") {
					mainFiles = append(mainFiles, filepath.Join(projDir, name))
					continue
				}
				if e.IsDir() || e.Type()&os.ModeSymlink != 0 {
					if prev := pc.subDirs[name]; prev != nil {
						nextSubs[name] = prev
					} else {
						nextSubs[name] = &claudeSubCache{}
					}
				}
			}
			pc.mainFiles = mainFiles
			pc.subDirs = nextSubs
			pc.stamp = pStamp
			pc.loaded = true
			changed = true
		}
		for sid, sc := range pc.subDirs {
			subDir := filepath.Join(projDir, sid, "subagents")
			subStamp, err := StatFileStamp(subDir)
			if err != nil || !subStamp.Exists() {
				if len(sc.files) > 0 {
					sc.files = nil
					changed = true
				}
				sc.subStamp = FileStamp{}
				sc.loaded = false
				continue
			}
			if !sc.loaded || sc.subStamp != subStamp {
				entries, err := os.ReadDir(subDir)
				if err != nil {
					continue
				}
				var files []string
				for _, e := range entries {
					name := e.Name()
					if !strings.HasSuffix(name, ".jsonl") {
						continue
					}
					files = append(files, filepath.Join(subDir, name))
				}
				sc.files = files
				sc.subStamp = subStamp
				sc.loaded = true
				changed = true
			}
		}
	}
	if changed || ent.allDirty {
		var mainAll, subAll []string
		for _, proj := range ent.projNames {
			pc := ent.projs[proj]
			mainAll = append(mainAll, pc.mainFiles...)
			for _, sc := range pc.subDirs {
				subAll = append(subAll, sc.files...)
			}
		}
		sort.Strings(mainAll)
		sort.Strings(subAll)
		ent.allFiles = append(mainAll, subAll...)
		ent.allDirty = false
	}
	return ent.allFiles, nil
}

// FilesForSessions implements UsageSessionFileLocator by checking each requested
// session id directly inside the cached project directories.
func (s ClaudeCodeUsageSource) FilesForSessions(ids map[string]bool) ([]string, error) {
	if s.Dir == "" || len(ids) == 0 {
		return nil, nil
	}
	// Bulk imports can own thousands of IDs across many projects. Walk the
	// cached project index once instead of probing every ID in every project.
	if len(ids) > 1 {
		files, err := s.Files()
		if err != nil {
			return nil, err
		}
		var matches []string
		for _, path := range files {
			if ids[s.SessionID(path)] {
				matches = append(matches, path)
			}
		}
		return matches, nil
	}
	ent := claudeUsageCache.entryFor(s.Dir)
	ent.mu.Lock()
	changed, err := ent.refreshProjNamesLocked(s.Dir)
	if changed {
		ent.allDirty = true
	}
	if err != nil || !ent.loaded || len(ent.projNames) == 0 {
		ent.mu.Unlock()
		return nil, err
	}
	projs := append([]string(nil), ent.projNames...)
	ent.mu.Unlock()

	var out []string
	for id, ok := range ids {
		if !ok || id == "" || strings.ContainsAny(id, `/\`) {
			continue
		}
		for _, proj := range projs {
			projDir := filepath.Join(s.Dir, proj)
			mainPath := filepath.Join(projDir, id+".jsonl")
			if fi, err := os.Stat(mainPath); err == nil && !fi.IsDir() {
				out = append(out, mainPath)
			}
			subDir := filepath.Join(projDir, id, "subagents")
			if entries, err := os.ReadDir(subDir); err == nil {
				for _, e := range entries {
					name := e.Name()
					if !strings.HasSuffix(name, ".jsonl") {
						continue
					}
					out = append(out, filepath.Join(subDir, name))
				}
			}
		}
	}
	if len(out) > 1 {
		sort.Strings(out)
	}
	return out, nil
}

func (ClaudeCodeUsageSource) SessionID(path string) string {
	if filepath.Base(filepath.Dir(path)) == "subagents" {
		return filepath.Base(filepath.Dir(filepath.Dir(path)))
	}
	return strings.TrimSuffix(filepath.Base(path), ".jsonl")
}

func (ClaudeCodeUsageSource) ParseLine(line []byte, sid string, _ *UsageFileState) (UsageRecord, bool) {
	var l struct {
		Type      string    `json:"type"`
		Timestamp time.Time `json:"timestamp"`
		RequestID string    `json:"requestId"`
		Message   struct {
			ID    string `json:"id"`
			Model string `json:"model"`
			Usage *struct {
				Input      int64 `json:"input_tokens"`
				CacheWrite int64 `json:"cache_creation_input_tokens"`
				CacheRead  int64 `json:"cache_read_input_tokens"`
				Output     int64 `json:"output_tokens"`
			} `json:"usage"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &l) != nil || l.Type != "assistant" || l.Message.Usage == nil || l.Timestamp.IsZero() {
		return UsageRecord{}, false
	}
	id := l.Message.ID
	if id == "" {
		id = l.RequestID
	}
	if id == "" {
		return UsageRecord{}, false // cannot dedup a line without either id
	}
	u := l.Message.Usage
	model := l.Message.Model
	if model == "" {
		model = "unknown"
	}
	return UsageRecord{Time: l.Timestamp.Local(), Model: model, Input: u.Input, Output: u.Output,
		CacheRead: u.CacheRead, CacheWrite: u.CacheWrite, Known: true, Key: "claudecode:" + id}, true
}

// CodexUsageSource reads <codex_home>/sessions/YYYY/MM/DD/rollout-*-<id>.jsonl
// (and archived_sessions). token_count events repeat; total_token_usage is
// cumulative, so an event counts once per distinct total_tokens value and
// contributes its last_token_usage. The model comes from turn_context lines.
type CodexUsageSource struct{ Home string } // Home: CODEX_HOME, usually ~/.codex

func (CodexUsageSource) Name() string { return "codex" }

type codexDayCache struct {
	stamp  FileStamp
	loaded bool
	files  []string
}

type codexMonthCache struct {
	stamp  FileStamp
	loaded bool
	days   map[string]*codexDayCache
}

type codexYearCache struct {
	stamp  FileStamp
	loaded bool
	months map[string]*codexMonthCache
}

type codexHomeCacheEntry struct {
	mu            sync.Mutex
	lastUsed      atomic.Int64
	sessionsStamp FileStamp
	sessionsReady bool
	allDirty      bool
	years         map[string]*codexYearCache
	archivedStamp FileStamp
	archivedReady bool
	archivedFiles []string
	allFiles      []string
	bySession     map[string][]string
}

type codexHomeCacheStore struct {
	mu      sync.Mutex
	entries map[string]*codexHomeCacheEntry
	clock   atomic.Int64
}

var codexUsageCache = &codexHomeCacheStore{
	entries: make(map[string]*codexHomeCacheEntry),
}

func (c *codexHomeCacheStore) entryFor(home string) *codexHomeCacheEntry {
	key := filepath.Clean(home)
	tick := c.clock.Add(1)
	c.mu.Lock()
	defer c.mu.Unlock()
	if ent, ok := c.entries[key]; ok {
		ent.lastUsed.Store(tick)
		return ent
	}
	if len(c.entries) >= usageDirCacheMaxEntries {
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
	ent := &codexHomeCacheEntry{
		years:     map[string]*codexYearCache{},
		bySession: map[string][]string{},
	}
	ent.lastUsed.Store(tick)
	c.entries[key] = ent
	return ent
}

func readCodexRolloutDir(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, "rollout-") && strings.HasSuffix(name, ".jsonl") {
			out = append(out, filepath.Join(dir, name))
		}
	}
	return out, nil
}

func (ent *codexHomeCacheEntry) refreshLocked(home string, src CodexUsageSource) error {
	changed := false

	sessionsDir := filepath.Join(home, "sessions")
	sessionsStamp, err := StatFileStamp(sessionsDir)
	if err != nil {
		return err
	}
	if !sessionsStamp.Exists() {
		if ent.sessionsReady || len(ent.years) > 0 {
			ent.sessionsStamp = FileStamp{}
			ent.sessionsReady = false
			ent.years = map[string]*codexYearCache{}
			changed = true
		}
	} else {
		if !ent.sessionsReady || ent.sessionsStamp != sessionsStamp {
			entries, err := os.ReadDir(sessionsDir)
			if err == nil {
				present := make(map[string]struct{}, len(entries))
				for _, e := range entries {
					name := e.Name()
					present[name] = struct{}{}
					if ent.years[name] == nil {
						ent.years[name] = &codexYearCache{months: map[string]*codexMonthCache{}}
						changed = true
					}
				}
				for y := range ent.years {
					if _, ok := present[y]; !ok {
						delete(ent.years, y)
						changed = true
					}
				}
				ent.sessionsStamp = sessionsStamp
				ent.sessionsReady = true
			}
		}
		for year, yc := range ent.years {
			yearDir := filepath.Join(sessionsDir, year)
			yStamp, err := StatFileStamp(yearDir)
			if err != nil || !yStamp.Exists() {
				if len(yc.months) > 0 {
					yc.months = map[string]*codexMonthCache{}
					changed = true
				}
				yc.stamp = FileStamp{}
				yc.loaded = false
				continue
			}
			if !yc.loaded || yc.stamp != yStamp {
				entries, err := os.ReadDir(yearDir)
				if err != nil {
					continue
				}
				present := make(map[string]struct{}, len(entries))
				for _, e := range entries {
					name := e.Name()
					present[name] = struct{}{}
					if yc.months[name] == nil {
						yc.months[name] = &codexMonthCache{days: map[string]*codexDayCache{}}
						changed = true
					}
				}
				for m := range yc.months {
					if _, ok := present[m]; !ok {
						delete(yc.months, m)
						changed = true
					}
				}
				yc.stamp = yStamp
				yc.loaded = true
			}
			for month, mc := range yc.months {
				monthDir := filepath.Join(yearDir, month)
				mStamp, err := StatFileStamp(monthDir)
				if err != nil || !mStamp.Exists() {
					if len(mc.days) > 0 {
						mc.days = map[string]*codexDayCache{}
						changed = true
					}
					mc.stamp = FileStamp{}
					mc.loaded = false
					continue
				}
				if !mc.loaded || mc.stamp != mStamp {
					entries, err := os.ReadDir(monthDir)
					if err != nil {
						continue
					}
					present := make(map[string]struct{}, len(entries))
					for _, e := range entries {
						name := e.Name()
						present[name] = struct{}{}
						if mc.days[name] == nil {
							mc.days[name] = &codexDayCache{}
							changed = true
						}
					}
					for d := range mc.days {
						if _, ok := present[d]; !ok {
							delete(mc.days, d)
							changed = true
						}
					}
					mc.stamp = mStamp
					mc.loaded = true
				}
				for day, dc := range mc.days {
					dayDir := filepath.Join(monthDir, day)
					dStamp, err := StatFileStamp(dayDir)
					if err != nil || !dStamp.Exists() {
						if len(dc.files) > 0 {
							dc.files = nil
							changed = true
						}
						dc.stamp = FileStamp{}
						dc.loaded = false
						continue
					}
					if !dc.loaded || dc.stamp != dStamp {
						files, err := readCodexRolloutDir(dayDir)
						if err != nil {
							continue
						}
						dc.files = files
						dc.stamp = dStamp
						dc.loaded = true
						changed = true
					}
				}
			}
		}
	}

	if changed {
		ent.allDirty = true
	}
	archivedDir := filepath.Join(home, "archived_sessions")
	archivedStamp, err := StatFileStamp(archivedDir)
	if err != nil {
		return err
	}
	if !archivedStamp.Exists() {
		if ent.archivedReady || len(ent.archivedFiles) > 0 {
			ent.archivedStamp = FileStamp{}
			ent.archivedReady = false
			ent.archivedFiles = nil
			ent.allDirty = true
		}
	} else if !ent.archivedReady || ent.archivedStamp != archivedStamp {
		files, err := readCodexRolloutDir(archivedDir)
		if err == nil {
			ent.archivedFiles = files
			ent.archivedStamp = archivedStamp
			ent.archivedReady = true
			ent.allDirty = true
		}
	}

	if ent.allDirty {
		var sessAll []string
		for _, yc := range ent.years {
			for _, mc := range yc.months {
				for _, dc := range mc.days {
					sessAll = append(sessAll, dc.files...)
				}
			}
		}
		sort.Strings(sessAll)
		all := make([]string, 0, len(sessAll)+len(ent.archivedFiles))
		all = append(all, sessAll...)
		all = append(all, ent.archivedFiles...)
		bySession := make(map[string][]string, len(all))
		for _, p := range all {
			if sid := src.SessionID(p); sid != "" {
				bySession[sid] = append(bySession[sid], p)
			}
		}
		ent.allFiles = all
		ent.bySession = bySession
		ent.allDirty = false
	}
	return nil
}

func (s CodexUsageSource) Files() ([]string, error) {
	if s.Home == "" {
		return nil, nil
	}
	ent := codexUsageCache.entryFor(s.Home)
	ent.mu.Lock()
	defer ent.mu.Unlock()
	if err := ent.refreshLocked(s.Home, s); err != nil {
		return nil, err
	}
	return ent.allFiles, nil
}

// FilesForSessions implements UsageSessionFileLocator using the directory-stamp
// cached rollout index so unchanged date directories are not rescanned.
func (s CodexUsageSource) FilesForSessions(ids map[string]bool) ([]string, error) {
	if s.Home == "" || len(ids) == 0 {
		return nil, nil
	}
	ent := codexUsageCache.entryFor(s.Home)
	ent.mu.Lock()
	defer ent.mu.Unlock()
	if err := ent.refreshLocked(s.Home, s); err != nil {
		return nil, err
	}
	var out []string
	for id, ok := range ids {
		if !ok || id == "" {
			continue
		}
		out = append(out, ent.bySession[id]...)
	}
	if len(out) > 1 {
		sort.Strings(out)
	}
	return out, nil
}

// CodexHomeFromOptions returns the CODEX_HOME an agent's options use: the
// codex_home option, else CODEX_HOME in its env, else "".
func CodexHomeFromOptions(opts map[string]any) string {
	if v, ok := opts["codex_home"].(string); ok && v != "" {
		return v
	}
	switch m := opts["env"].(type) {
	case map[string]string:
		return m["CODEX_HOME"]
	case map[string]any:
		v, _ := m["CODEX_HOME"].(string)
		return v
	}
	return ""
}

// codexSessionIDLen is the length of the UUID at the end of a rollout file name.
const codexSessionIDLen = 36 // SPEC: canonical UUID text form 8-4-4-4-12

func (CodexUsageSource) SessionID(path string) string {
	base := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	if len(base) < codexSessionIDLen {
		return ""
	}
	return base[len(base)-codexSessionIDLen:]
}

type codexLogUsage struct {
	Input      int64 `json:"input_tokens"`
	Cached     int64 `json:"cached_input_tokens"`
	CacheWrite int64 `json:"cache_write_input_tokens"`
	Output     int64 `json:"output_tokens"`
	Total      int64 `json:"total_tokens"`
}

func (CodexUsageSource) ParseLine(line []byte, sid string, st *UsageFileState) (UsageRecord, bool) {
	var l struct {
		Timestamp time.Time `json:"timestamp"`
		Type      string    `json:"type"`
		Payload   struct {
			Type  string `json:"type"`
			Model string `json:"model"`
			Info  *struct {
				Total codexLogUsage `json:"total_token_usage"`
				Last  codexLogUsage `json:"last_token_usage"`
			} `json:"info"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &l) != nil {
		return UsageRecord{}, false
	}
	if l.Type == "turn_context" {
		if l.Payload.Model != "" {
			st.Model = l.Payload.Model
		}
		return UsageRecord{}, false
	}
	if l.Type != "event_msg" || l.Payload.Type != "token_count" || l.Payload.Info == nil || l.Timestamp.IsZero() {
		return UsageRecord{}, false
	}
	total, last := l.Payload.Info.Total, l.Payload.Info.Last
	if total.Total == 0 || total.Total == st.LastTotal {
		return UsageRecord{}, false
	}
	st.LastTotal = total.Total
	model := st.Model
	if model == "" {
		model = "unknown"
	}
	// OpenAI input_tokens includes cached tokens; the ledger's Input excludes them.
	return UsageRecord{Time: l.Timestamp.Local(), Model: model, Input: max(0, last.Input-last.Cached), Output: last.Output,
		CacheRead: last.Cached, CacheWrite: last.CacheWrite, Known: true,
		Key: "codex:" + sid + ":" + strconv.FormatInt(total.Total, 10)}, true
}
