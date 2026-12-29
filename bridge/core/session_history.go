package core

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

// Session history on disk:
//
// The session store file (<data>/sessions/<project>_<hash>.json) holds session metadata only. Each
// session's history lives next to it, one JSON object per line, appended as the conversation goes:
//
//	<data>/sessions/<project>_<hash>.history/<session id>.jsonl
//
// Startup scans each history file incrementally to record lightweight metadata (entry count, rune
// count for token estimation, last-message preview, and assistant reply timestamps) without holding
// full historical message bodies in memory. Full entries are loaded on demand when requested.
//
// A store file written by an older bridge still has "history" inside each session. load() moves it
// out once: the old file is copied to <store>.pre-history.bak first, then the entries are written to
// the per-session files and the store file is saved without them.

// sessionHistoryBackupSuffix names the copy of the store file kept by the one-time migration.
const sessionHistoryBackupSuffix = ".pre-history.bak"

// sessionHistoryMemCap bounds flushed in-memory History retention on a persisted
// session; once flushed entries exceed this size they are folded into disk-backed
// summary metadata and released from RAM.
const sessionHistoryMemCap = 64 * 1024

// SessionHistoryDir is the directory holding the per-session history files of a store file.
func SessionHistoryDir(storePath string) string {
	return strings.TrimSuffix(storePath, ".json") + ".history"
}

func sessionHistoryPath(storePath, id string) string {
	safe := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		}
		return '_'
	}, id)
	if safe == "" {
		safe = "_"
	}
	return filepath.Join(SessionHistoryDir(storePath), safe+".jsonl")
}

// ReadSessionHistory returns the stored history of one session of a store file, oldest first.
// A missing file is an empty history.
func ReadSessionHistory(storePath, id string) ([]HistoryEntry, error) {
	entries, _, err := readSessionHistoryFile(sessionHistoryPath(storePath, id))
	return entries, err
}

func previewHistoryEntry(e HistoryEntry) *HistoryEntry {
	preview := e.Content
	if utf8.RuneCountInString(preview) > 200 {
		preview = string([]rune(preview)[:200])
	}
	return &HistoryEntry{
		Role:      e.Role,
		Content:   preview,
		Timestamp: e.Timestamp,
	}
}

type sessionHistorySummary struct {
	count          int
	runes          int
	last           *HistoryEntry
	assistantTimes []time.Time
	clean          bool
}

// scanSessionHistoryFile streams a per-session JSONL history file line by line
// to collect lightweight summary metadata without retaining message contents.
// If r is non-nil it is reset and reused across calls to avoid per-file buffer allocations.
func scanSessionHistoryFile(path string, r *bufio.Reader) (sessionHistorySummary, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return sessionHistorySummary{clean: true}, nil
		}
		return sessionHistorySummary{clean: false}, err
	}
	defer f.Close()

	sum := sessionHistorySummary{clean: true}
	if r == nil {
		r = bufio.NewReaderSize(f, 32*1024)
	} else {
		r.Reset(f)
	}
	sawBytes := false
	endedWithNewline := true
	var lastEntry HistoryEntry
	hasLast := false
	for {
		line, readErr := r.ReadBytes('\n')
		if len(line) > 0 {
			sawBytes = true
			endedWithNewline = line[len(line)-1] == '\n'
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 {
				var e HistoryEntry
				if json.Unmarshal(trimmed, &e) != nil {
					sum.clean = false
				} else {
					sum.count++
					sum.runes += utf8.RuneCountInString(e.Content)
					lastEntry = e
					hasLast = true
					if e.Role == "assistant" {
						sum.assistantTimes = append(sum.assistantTimes, e.Timestamp)
					}
				}
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return sum, readErr
		}
	}
	if hasLast {
		sum.last = previewHistoryEntry(lastEntry)
	}
	if sawBytes && !endedWithNewline {
		sum.clean = false
	}
	return sum, nil
}

// readSessionHistoryFile also reports whether the file is clean: every line parsed and the last one
// ends with a newline. A file that is not clean (a write cut short) is rewritten on the next save,
// so a later append never lands on the tail of a broken line.
func readSessionHistoryFile(path string) (entries []HistoryEntry, clean bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, true, nil
		}
		return nil, false, err
	}
	defer f.Close()
	clean = true
	r := bufio.NewReaderSize(f, 32*1024)
	sawBytes := false
	endedWithNewline := true
	for {
		line, readErr := r.ReadBytes('\n')
		if len(line) > 0 {
			sawBytes = true
			endedWithNewline = line[len(line)-1] == '\n'
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 {
				var e HistoryEntry
				if json.Unmarshal(trimmed, &e) != nil {
					clean = false
				} else {
					entries = append(entries, e)
				}
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return entries, false, readErr
		}
	}
	if sawBytes && !endedWithNewline {
		clean = false
	}
	return entries, clean, nil
}

func encodeSessionHistory(entries []HistoryEntry) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf) // one object and a newline per Encode
	enc.SetEscapeHTML(false)
	for _, e := range entries {
		if err := enc.Encode(e); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

func appendSessionHistoryFile(path string, entries []HistoryEntry) error {
	if len(entries) == 0 {
		return nil
	}
	data, err := encodeSessionHistory(entries)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// rewriteSessionHistoryFile replaces the file with entries; no entries removes it.
func rewriteSessionHistoryFile(path string, entries []HistoryEntry) error {
	if len(entries) == 0 {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	data, err := encodeSessionHistory(entries)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return AtomicWriteFile(path, data, 0o644)
}

func (s *Session) histMemBytesLocked() int {
	total := 0
	for _, e := range s.History {
		total += len(e.Role) + len(e.Content) + 64
	}
	return total
}

func (s *Session) foldHistoryEntriesLocked(entries []HistoryEntry) {
	for _, e := range entries {
		s.histDiskCount++
		s.histDiskRunes += utf8.RuneCountInString(e.Content)
		s.histDiskLast = previewHistoryEntry(e)
		if e.Role == "assistant" {
			s.histDiskAssistantTimes = append(s.histDiskAssistantTimes, e.Timestamp)
		}
	}
}

func (s *Session) setDiskSummaryLocked(entries []HistoryEntry) {
	s.histDiskCount = 0
	s.histDiskRunes = 0
	s.histDiskLast = nil
	s.histDiskAssistantTimes = nil
	s.foldHistoryEntriesLocked(entries)
}

func (s *Session) fullHistoryLocked() []HistoryEntry {
	if s.histDiskCount == 0 || s.histPath == "" {
		out := make([]HistoryEntry, len(s.History))
		copy(out, s.History)
		return out
	}
	disk, _, err := readSessionHistoryFile(s.histPath)
	if err != nil {
		slog.Error("session: failed to read history", "path", s.histPath, "error", err)
	}
	// If disk holds both folded entries and already-flushed in-memory entries
	// (s.histSaved), avoid duplicating the s.histSaved tail.
	if len(disk) > s.histDiskCount {
		disk = disk[:s.histDiskCount]
	}
	out := make([]HistoryEntry, 0, len(disk)+len(s.History))
	out = append(out, disk...)
	out = append(out, s.History...)
	return out
}

// flushHistoryLocked brings the session's history file up to date with s.History: the entries added
// since the last flush are appended; after a clear or a merge the file is replaced. s.mu must be held.
// On failure nothing is marked saved, so the next save tries again.
func (s *Session) flushHistoryLocked(storePath, id string) {
	path := sessionHistoryPath(storePath, id)
	s.histPath = path
	var err error
	if s.histRewrite || len(s.History) < s.histSaved {
		var all []HistoryEntry
		if s.histDiskCount > 0 {
			all = s.fullHistoryLocked()
		} else {
			all = s.History
		}
		err = rewriteSessionHistoryFile(path, all)
		if err != nil {
			slog.Error("session: failed to write history", "path", path, "error", err)
			return
		}
		s.histRewrite = false
		if s.histDiskCount > 0 || s.histMemBytesLocked() > sessionHistoryMemCap {
			s.setDiskSummaryLocked(all)
			s.History = nil
			s.histSaved = 0
		} else {
			s.histSaved = len(s.History)
		}
		return
	}
	if len(s.History) > s.histSaved {
		err = appendSessionHistoryFile(path, s.History[s.histSaved:])
		if err != nil {
			slog.Error("session: failed to write history", "path", path, "error", err)
			return
		}
		s.histSaved = len(s.History)
	}
	if s.histSaved == len(s.History) && len(s.History) > 0 && s.histMemBytesLocked() > sessionHistoryMemCap {
		s.foldHistoryEntriesLocked(s.History)
		s.History = nil
		s.histSaved = 0
	}
}

// loadHistories indexes every loaded session's history file without holding full message text in
// memory. Sessions that still carry history inside the store file (written by an older bridge) are
// migrated: storeData, the store file as read, is kept as a backup, and their entries go to the
// history files. It reports whether the store file has to be saved again to drop the inline history.
func (sm *SessionManager) loadHistories(storeData []byte) (migrated bool) {
	for _, s := range sm.sessions {
		if len(s.History) > 0 {
			migrated = true
			break
		}
	}
	if migrated {
		bak := sm.storePath + sessionHistoryBackupSuffix
		if _, err := os.Stat(bak); os.IsNotExist(err) {
			if err := AtomicWriteFile(bak, storeData, 0o644); err != nil {
				slog.Error("session: failed to back up store before history migration", "path", bak, "error", err)
			} else {
				slog.Info("session: store backed up before history migration", "path", bak)
			}
		}
	}
	moved := 0
	scanBuf := bufio.NewReaderSize(nil, 32*1024)
	for id, s := range sm.sessions {
		path := sessionHistoryPath(sm.storePath, id)
		s.histPath = path
		inline := s.History
		if len(inline) == 0 {
			sum, err := scanSessionHistoryFile(path, scanBuf)
			if err != nil {
				slog.Error("session: failed to scan history", "path", path, "error", err)
			}
			s.History = nil
			s.histSaved = 0
			s.histDiskCount = sum.count
			s.histDiskRunes = sum.runes
			s.histDiskLast = sum.last
			s.histDiskAssistantTimes = sum.assistantTimes
			s.histRewrite = !sum.clean
			continue
		}
		stored, clean, err := readSessionHistoryFile(path)
		if err != nil {
			slog.Error("session: failed to read history", "path", path, "error", err)
		}
		s.History = stored
		s.histSaved = len(stored)
		s.histRewrite = !clean
		// An older bridge may have run again after a migration and written new entries inline:
		// keep what the file has and add only the inline entries newer than its last one.
		add := inline
		if n := len(stored); n > 0 {
			last := stored[n-1].Timestamp
			add = nil
			for _, e := range inline {
				if e.Timestamp.After(last) {
					add = append(add, e)
				}
			}
		}
		s.History = append(s.History, add...)
		moved += len(add)
		s.flushHistoryLocked(sm.storePath, id)
		if len(s.History) > 0 && s.histSaved == len(s.History) {
			s.foldHistoryEntriesLocked(s.History)
			s.History = nil
			s.histSaved = 0
		}
	}
	if migrated {
		slog.Info("session: history moved to per-session files", "dir", SessionHistoryDir(sm.storePath), "entries", moved)
	}
	return migrated
}
