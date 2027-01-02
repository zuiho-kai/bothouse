package core

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// UsageLogSource reads token usage from one CLI's own session logs, so the
// bridge does not keep a second record on the reply path.
//
// To add a backend: implement Files (where its logs live), SessionID (which
// agent session a file belongs to, read from the path so unrelated files are
// never opened) and ParseLine (one log line to zero or one record).
type UsageLogSource interface {
	// Name prefixes record keys and state entries, e.g. "claudecode".
	Name() string
	// Files lists candidate log files. Callers treat the returned slice as read-only.
	Files() ([]string, error)
	// SessionID returns the agent session id that owns path, or "".
	SessionID(path string) string
	// ParseLine turns one complete log line into a record. st holds per-file
	// state that survives between imports (e.g. the current model).
	// Returned records need Time, Model, token fields and Key; Role is filled in
	// by the importer.
	ParseLine(line []byte, sessionID string, st *UsageFileState) (UsageRecord, bool)
}

// UsageFileReader is implemented by sources whose files cannot be read as
// plain appended lines (e.g. compressed logs). ReadUsage returns the records
// after st and advances st; it must never return a record twice for the same
// st, and a file it cannot finish yet is left for the next call.
type UsageFileReader interface {
	ReadUsage(path, sessionID string, st *UsageFileState) ([]UsageRecord, error)
}

// UsageSessionFileLocator is an optional interface for sources that can locate
// log files for a known set of session IDs directly without scanning all
// session directories on disk.
type UsageSessionFileLocator interface {
	FilesForSessions(ids map[string]bool) ([]string, error)
}

// UsageFileState is the import progress of one log file.
type UsageFileState struct {
	Device   uint64 `json:"device,omitempty"`
	Inode    uint64 `json:"inode,omitempty"`
	Modified int64  `json:"modified,omitempty"`
	Changed  int64  `json:"changed,omitempty"`
	Offset   int64  `json:"offset"`
	Model    string `json:"model,omitempty"`
	// LastTotal is the last cumulative token count seen (Codex): a repeated
	// token_count with the same total is the same call, even on another day.
	LastTotal int64 `json:"last_total,omitempty"`
}

// An append keeps the cursor. A replacement or equal-length rewrite may
// contain different records even though the old offset is still in bounds.
func (st *UsageFileState) observe(info os.FileInfo) {
	stamp := newFileStamp(info)
	if stamp.size < st.Offset || (st.Modified != 0 && (st.Inode != stamp.ino || st.Device != stamp.dev ||
		(stamp.size == st.Offset && (stamp.modNano != st.Modified || stamp.ctimeNano != st.Changed)))) {
		*st = UsageFileState{}
	}
	st.Device, st.Inode = stamp.dev, stamp.ino
	st.Modified, st.Changed = stamp.modNano, stamp.ctimeNano
}

type usageImportState struct {
	Files map[string]*UsageFileState `json:"files"`
}

// UsageImporter incrementally copies usage from CLI logs into the ledger.
// Sessions are mapped to roles through the bridge's own session files
// (<dataDir>/sessions/<project>_<hash>.json, agent_session_id and
// past_agent_session_ids); logs of sessions the bridge does not own are skipped.
type UsageImporter struct {
	mu      sync.Mutex
	dataDir string
	ledger  *UsageLedger
	sources []UsageLogSource

	rolesDirStamp  FileStamp
	rolesFilePaths []string
	rolesFileStamp map[string]FileStamp
	rolesPerFile   map[string]map[string]string
	rolesMerged    map[string]string
	ownedIDs       map[string]bool
	rolesLoaded    bool

	stateStamp  FileStamp
	stateLoaded bool
	stateDirty  bool
	state       usageImportState

	// brokenSymlinks remembers dangling symlink paths (key -> link target) that were
	// already warned about so missing external volumes do not trigger repeated warnings
	// every sync cycle. Entries clear automatically when the target reappears or the
	// symlink is removed.
	brokenSymlinks map[string]string
}

func NewUsageImporter(dataDir string, ledger *UsageLedger, sources ...UsageLogSource) *UsageImporter {
	return &UsageImporter{dataDir: dataDir, ledger: ledger, sources: sources}
}

func (im *UsageImporter) statePath() string {
	return filepath.Join(im.dataDir, "usage", "import-state.json")
}

func (im *UsageImporter) loadStateLocked() usageImportState {
	path := im.statePath()
	stamp, err := StatFileStamp(path)
	if err == nil && im.stateLoaded && stamp == im.stateStamp {
		return im.state
	}
	st := usageImportState{Files: map[string]*UsageFileState{}}
	b, readErr := os.ReadFile(path)
	valid := readErr == nil && json.Unmarshal(b, &st) == nil
	if st.Files == nil {
		st.Files = map[string]*UsageFileState{}
	}
	im.state = st
	im.stateStamp = stamp
	im.stateLoaded = err == nil && valid
	return st
}

func (im *UsageImporter) saveStateLocked(st usageImportState) error {
	path := im.statePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	// A concurrent replacement after rename must not pair our offsets with another writer's stamp.
	im.stateLoaded = false
	return nil
}

func readSessionRolesFile(path string) (map[string]string, bool) {
	base := strings.TrimSuffix(filepath.Base(path), ".json")
	project := base
	if i := strings.LastIndex(base, "_"); i > 0 {
		project = base[:i]
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var snap struct {
		Sessions map[string]struct {
			AgentSessionID      string   `json:"agent_session_id"`
			PastAgentSessionIDs []string `json:"past_agent_session_ids"`
		} `json:"sessions"`
		PastAgentSessionIDs []string `json:"past_agent_session_ids"`
	}
	if json.Unmarshal(b, &snap) != nil {
		return nil, false
	}
	out := make(map[string]string, len(snap.PastAgentSessionIDs)+len(snap.Sessions))
	for _, id := range snap.PastAgentSessionIDs {
		out[id] = project
	}
	for _, s := range snap.Sessions {
		if s.AgentSessionID != "" {
			out[s.AgentSessionID] = project
		}
		for _, id := range s.PastAgentSessionIDs {
			if id != "" {
				out[id] = project
			}
		}
	}
	return out, true
}

func (im *UsageImporter) sessionRolesLocked() map[string]string {
	sessionsDir := filepath.Join(im.dataDir, "sessions")
	dirStamp, err := StatFileStamp(sessionsDir)
	if err != nil || !dirStamp.Exists() {
		im.rolesDirStamp = FileStamp{}
		im.rolesFilePaths = nil
		im.rolesFileStamp = nil
		im.rolesPerFile = nil
		im.rolesMerged = map[string]string{}
		im.ownedIDs = nil
		im.rolesLoaded = true
		return im.rolesMerged
	}
	changed := !im.rolesLoaded
	if !im.rolesLoaded || dirStamp != im.rolesDirStamp {
		entries, err := os.ReadDir(sessionsDir)
		if err != nil {
			im.rolesLoaded = false
			im.ownedIDs = nil
			return nil
		}
		paths := make([]string, 0, len(entries))
		present := make(map[string]struct{}, len(entries))
		for _, e := range entries {
			name := e.Name()
			if !strings.HasSuffix(name, ".json") {
				continue
			}
			p := filepath.Join(sessionsDir, name)
			paths = append(paths, p)
			present[p] = struct{}{}
		}
		for p := range im.rolesFileStamp {
			if _, ok := present[p]; !ok {
				delete(im.rolesFileStamp, p)
				delete(im.rolesPerFile, p)
				changed = true
			}
		}
		im.rolesFilePaths = paths
		im.rolesDirStamp = dirStamp
	}
	if im.rolesFileStamp == nil {
		im.rolesFileStamp = map[string]FileStamp{}
	}
	if im.rolesPerFile == nil {
		im.rolesPerFile = map[string]map[string]string{}
	}
	for _, p := range im.rolesFilePaths {
		fStamp, err := StatFileStamp(p)
		if err != nil || !fStamp.Exists() {
			if _, had := im.rolesFileStamp[p]; had {
				delete(im.rolesFileStamp, p)
				delete(im.rolesPerFile, p)
				changed = true
			}
			continue
		}
		if prev, ok := im.rolesFileStamp[p]; ok && prev == fStamp {
			continue
		}
		per, ok := readSessionRolesFile(p)
		if ok {
			im.rolesFileStamp[p] = fStamp
			im.rolesPerFile[p] = per
		} else {
			slog.Warn("usage import: read session roles failed", "path", p)
			delete(im.rolesFileStamp, p)
			delete(im.rolesPerFile, p)
		}
		changed = true
	}
	if changed || im.rolesMerged == nil {
		total := 0
		for _, p := range im.rolesFilePaths {
			total += len(im.rolesPerFile[p])
		}
		merged := make(map[string]string, total)
		for _, p := range im.rolesFilePaths {
			for id, proj := range im.rolesPerFile[p] {
				merged[id] = proj
			}
		}
		im.rolesMerged = merged
		im.ownedIDs = make(map[string]bool, len(merged))
		for id := range merged {
			im.ownedIDs[id] = true
		}
	}
	im.rolesLoaded = true
	return im.rolesMerged
}

// SessionRoles maps agent session ids to bridge project names.
func SessionRoles(dataDir string) map[string]string {
	roles := map[string]string{}
	files, _ := filepath.Glob(filepath.Join(dataDir, "sessions", "*.json"))
	for _, f := range files {
		per, ok := readSessionRolesFile(f)
		if !ok {
			continue
		}
		for id, project := range per {
			roles[id] = project
		}
	}
	return roles
}

// Sync imports everything appended since the last call.
func (im *UsageImporter) Sync() error {
	if im == nil {
		return nil
	}
	im.mu.Lock()
	defer im.mu.Unlock()
	roles := im.sessionRolesLocked()
	st := im.loadStateLocked()
	var firstErr error
	var seenBroken map[string]struct{}
	if len(im.brokenSymlinks) > 0 {
		seenBroken = make(map[string]struct{}, len(im.brokenSymlinks))
	}
	for _, src := range im.sources {
		var files []string
		var err error
		if locator, ok := src.(UsageSessionFileLocator); ok {
			files, err = locator.FilesForSessions(im.ownedIDs)
		} else {
			files, err = src.Files()
		}
		if err != nil {
			slog.Debug("usage import: list files", "source", src.Name(), "error", err)
			continue
		}
		for _, path := range files {
			sid := src.SessionID(path)
			role := roles[sid]
			if sid == "" || role == "" {
				continue
			}
			key := src.Name() + ":" + path
			fs := st.Files[key]
			existed := fs != nil
			if fs == nil {
				fs = &UsageFileState{}
			}
			next := *fs
			var records []UsageRecord
			if fr, ok := src.(UsageFileReader); ok {
				records, err = fr.ReadUsage(path, sid, &next)
			} else {
				records, err = readUsageLines(path, src, sid, &next)
			}
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					if target, dangling := isDanglingSymlink(path); dangling {
						if im.brokenSymlinks == nil {
							im.brokenSymlinks = map[string]string{}
						}
						if seenBroken != nil {
							seenBroken[key] = struct{}{}
						}
						if prev, warned := im.brokenSymlinks[key]; !warned || prev != target {
							im.brokenSymlinks[key] = target
							slog.Warn("usage import: skipping dangling symlink", "source", src.Name(), "path", path, "target", target)
						}
						continue
					}
				}
				if firstErr == nil {
					firstErr = fmt.Errorf("usage import %s: %w", path, err)
				}
				continue
			}
			if len(im.brokenSymlinks) > 0 {
				if _, wasBroken := im.brokenSymlinks[key]; wasBroken {
					delete(im.brokenSymlinks, key)
					slog.Info("usage import: dangling symlink recovered", "source", src.Name(), "path", path)
				}
			}
			for i := range records {
				records[i].Role = role
				records[i].SessionID = sid
			}
			if len(records) > 0 {
				if err := im.ledger.Upsert(records); err != nil {
					if firstErr == nil {
						firstErr = err
					}
					continue
				}
			}
			if !existed || next != *fs {
				st.Files[key] = &next
				im.stateDirty = true
			}
		}
	}
	if seenBroken != nil {
		for key := range im.brokenSymlinks {
			if _, stillPresent := seenBroken[key]; !stillPresent {
				delete(im.brokenSymlinks, key)
			}
		}
	}
	if im.stateDirty || !im.stateStamp.Exists() {
		if err := im.saveStateLocked(st); err != nil {
			if firstErr == nil {
				firstErr = err
			}
		} else {
			im.stateDirty = false
		}
	}
	return firstErr
}

// isDanglingSymlink reports whether path itself is a symlink whose target cannot
// currently be resolved.
func isDanglingSymlink(path string) (string, bool) {
	fi, err := os.Lstat(path)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		return "", false
	}
	target, _ := os.Readlink(path)
	return target, true
}

// readUsageLines parses complete lines after st.Offset and advances it. A
// trailing line without '\n' is still being written and is left for later.
// A file shorter than the offset was replaced, so it is read from the start;
// record keys make the re-read idempotent.
func readUsageLines(path string, src UsageLogSource, sid string, st *UsageFileState) ([]UsageRecord, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	st.observe(info)
	if info.Size() == st.Offset {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil {
		return nil, err
	}
	st.observe(info)
	if info.Size() == st.Offset {
		return nil, nil
	}
	if _, err := f.Seek(st.Offset, io.SeekStart); err != nil {
		return nil, err
	}
	var out []UsageRecord
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadBytes('\n')
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return out, err
		}
		st.Offset += int64(len(line))
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		if rec, ok := src.ParseLine(line, sid, st); ok {
			out = append(out, rec)
		}
	}
}
