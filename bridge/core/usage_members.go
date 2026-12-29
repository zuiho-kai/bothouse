package core

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const usageUnassigned = "system"

// Usage attribution is separate from token ingestion: CLI logs remain the only
// source of token counts. Only completed bridge turns have bounded ownership;
// background output, old logs and interrupted turns stay unassigned.
type usageTurn struct {
	Role      string    `json:"role"`
	SessionID string    `json:"session_id"`
	Member    string    `json:"member"`
	Start     time.Time `json:"start"`
	End       time.Time `json:"end"`
}

func (e *Engine) recordUsageTurn(msg *Message, sid string, start, end time.Time) {
	if e.dataDir == "" || sid == "" || msg == nil {
		return
	}
	member := usageUnassigned
	if callerKindOf(msg.UserID, msg.FromBot, msg.timerJobID != "" || msg.cronJobID != "", msg.inputTurn != nil) == CallerHuman && msg.Platform != "" && msg.UserID != "" {
		member = msg.Platform + ":" + msg.UserID
	}
	turn := usageTurn{Role: e.name, SessionID: sid, Member: member, Start: start, End: end}
	if err := writeUsageTurn(filepath.Join(e.dataDir, "usage", "turns"), turn); err != nil {
		slog.Warn("usage attribution: write turn", "error", err)
	}
}

func writeUsageTurn(dir string, turn usageTurn) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	b, err := json.Marshal(turn)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".turn-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), f.Name()+".json")
}

type usageTurnsCache struct {
	mu        sync.Mutex
	byFile    map[string]usageTurn
	bySession map[string][]usageTurn
}

func (c *usageTurnsCache) load(dir string) (map[string][]usageTurn, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			if len(c.byFile) > 0 {
				c.byFile = nil
				c.bySession = nil
			}
			return nil, nil
		}
		return nil, err
	}
	if c.byFile == nil {
		c.byFile = make(map[string]usageTurn, len(entries))
		c.bySession = map[string][]usageTurn{}
	}
	present := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		present[name] = struct{}{}
		if _, ok := c.byFile[name]; ok {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		var turn usageTurn
		if err := json.Unmarshal(b, &turn); err != nil {
			return nil, fmt.Errorf("read usage attribution: %w", err)
		}
		c.byFile[name] = turn
		c.bySession[turn.SessionID] = append(c.bySession[turn.SessionID], turn)
	}
	removed := false
	for name := range c.byFile {
		if _, ok := present[name]; !ok {
			delete(c.byFile, name)
			removed = true
		}
	}
	if removed {
		rebuilt := make(map[string][]usageTurn, len(c.bySession))
		for _, turn := range c.byFile {
			rebuilt[turn.SessionID] = append(rebuilt[turn.SessionID], turn)
		}
		c.bySession = rebuilt
	}
	// Return a shallow snapshot of the session map so concurrent readers cannot
	// race with future cache updates.
	snap := make(map[string][]usageTurn, len(c.bySession))
	for sid, list := range c.bySession {
		snap[sid] = list[:len(list):len(list)]
	}
	return snap, nil
}

func readUsageTurns(dir string) (map[string][]usageTurn, error) {
	var c usageTurnsCache
	return c.load(dir)
}

func usageMember(record UsageRecord, turns map[string][]usageTurn) string {
	member := usageUnassigned
	for _, turn := range turns[record.SessionID] {
		if turn.Role == record.Role && !record.Time.Before(turn.Start) && record.Time.Before(turn.End) {
			// Overlapping owners cannot be attributed reliably (e.g. a shared backend
			// session); keep their tokens visible without charging a guessed person.
			if member != usageUnassigned && member != turn.Member {
				return usageUnassigned
			}
			member = turn.Member
		}
	}
	return member
}
