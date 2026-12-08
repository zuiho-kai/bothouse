package core

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Handoff note (clowder F296's "write a handoff before the swap"). When a context nears the size at which
// freshOnContextSize replaces it, its next turn is asked once to leave a note at a good stopping point with
// `bothouse handoff note`. The note is stored for that agent session ID only, so it can reach the very next
// fresh context and no later one; handoffBlock puts it into that context's first turn word for word, marked as
// written by the old context. No note: nothing is added, no model writes one in its place. A context replaced
// for being idle has no warning line, so this does not apply there.

// handoffNoteWarnPct: the warning line, as a share of the size limit (contextFreshLimit).
const handoffNoteWarnPct = 85

// HandoffNoteFieldRunes caps each field (clowder: 600).
const HandoffNoteFieldRunes = 600

// HandoffNote is what an agent leaves for the context that replaces it.
type HandoffNote struct {
	Done    string `json:"done,omitempty"`
	Next    string `json:"next,omitempty"`
	Branch  string `json:"branch,omitempty"` // worktree or branch
	Commits string `json:"commits,omitempty"`
	Gotchas string `json:"gotchas,omitempty"`
	// For is the agent session that wrote it: only the fresh context replacing that session gets it.
	For string    `json:"for"`
	At  time.Time `json:"at"`
}

// handoffNoteFields lists the fields in order with their labels in the first turn.
func (n *HandoffNote) fields() []struct{ label, text string } {
	return []struct{ label, text string }{
		{"做完了", n.Done}, {"下一步", n.Next}, {"worktree / 分支", n.Branch}, {"提交", n.Commits}, {"坑", n.Gotchas},
	}
}

// handoffNotePath is where the note of agent session id in project is kept (next to the rolling memory).
func handoffNotePath(dataDir, project, id string) string {
	sum := sha1.Sum([]byte(project + "\x00" + id))
	return filepath.Join(SealMemoryDir(dataDir), "note-"+hex.EncodeToString(sum[:])[:16]+".json")
}

// WriteHandoffNote stores n for agent session id of project, replacing an earlier note of that session. Each
// field is cut to HandoffNoteFieldRunes; the returned names are the fields that were cut.
func WriteHandoffNote(dataDir, project, id string, n HandoffNote) ([]string, error) {
	if dataDir == "" || project == "" || id == "" {
		return nil, errors.New("handoff note: data dir, project and agent session are required")
	}
	var cut []string
	for _, f := range []struct {
		name string
		p    *string
	}{{"done", &n.Done}, {"next", &n.Next}, {"branch", &n.Branch}, {"commits", &n.Commits}, {"gotchas", &n.Gotchas}} {
		*f.p = strings.TrimSpace(*f.p)
		if r := []rune(*f.p); len(r) > HandoffNoteFieldRunes {
			*f.p = string(r[:HandoffNoteFieldRunes])
			cut = append(cut, f.name)
		}
	}
	if n.Done == "" && n.Next == "" && n.Branch == "" && n.Commits == "" && n.Gotchas == "" {
		return nil, errors.New("handoff note: all fields are empty")
	}
	n.For, n.At = id, time.Now()
	b, err := json.Marshal(n)
	if err != nil {
		return nil, fmt.Errorf("handoff note: %w", err)
	}
	if err := os.MkdirAll(SealMemoryDir(dataDir), 0o755); err != nil {
		return nil, fmt.Errorf("handoff note: %w", err)
	}
	if err := AtomicWriteFile(handoffNotePath(dataDir, project, id), b, 0o600); err != nil {
		return nil, fmt.Errorf("handoff note: %w", err)
	}
	return cut, nil
}

// readHandoffNote returns the note agent session id left, nil when it left none.
func readHandoffNote(dataDir, project, id string) *HandoffNote {
	if dataDir == "" || id == "" {
		return nil
	}
	b, err := os.ReadFile(handoffNotePath(dataDir, project, id))
	if err != nil {
		return nil
	}
	var n HandoffNote
	if err := json.Unmarshal(b, &n); err != nil {
		slog.Warn("handoff note: unreadable", "agent_session", id, "error", err)
		return nil
	}
	if n.For != id {
		return nil
	}
	return &n
}

// formatHandoffNote renders the note for the first turn, "" when there is none. Copied as written.
func formatHandoffNote(n *HandoffNote) string {
	if n == nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\n## 旧会话自己写的交接留言（%s 换新前它用 handoff note 留的，程序原样照录；是它当时的判断，和频道原文冲突时信原文）\n", stamp(n.At))
	for _, f := range n.fields() {
		if f.text != "" {
			b.WriteString("- " + f.label + "：" + f.text + "\n")
		}
	}
	return b.String()
}

// setNoteDue marks agent session id as near its size limit (freshOnContextSize).
func (s *Session) setNoteDue(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.noteDue = id
}

// handoffNotePrompt asks the context to leave a handoff note when it is near its size limit; "" otherwise.
// It goes through injectBlock, so a context is asked once.
func (e *Engine) handoffNotePrompt(session *Session) string {
	if session == nil {
		return ""
	}
	id := session.GetAgentSessionID()
	session.mu.Lock()
	due := session.noteDue
	session.mu.Unlock()
	if id == "" || due != id {
		return ""
	}
	return fmt.Sprintf(e.i18n.TPrompt(MsgHandoffNotePrompt), bridgeCmd("handoff note"), HandoffNoteFieldRunes)
}

// bridgeCmd is this binary followed by sub, quoted for a shell (ctxCmd's rule).
func bridgeCmd(sub string) string {
	return strings.TrimSuffix(ctxCmd(), " ctx") + " " + sub
}
