package core

import (
	"log/slog"
	"os"
	"strings"
)

// Answered messages (#2534). Which platform messages a finished turn answered, by id, one per
// line, next to the project's turn journal. A held message has no turn of its own to look at, and
// the last-seen mark can go back when a retiring process's session state is taken over: 12-07 a
// message answered at 20:14 came back at every install until 20:33, was answered again three
// times and reported as "no progress". Every live process appends to the one file.

func answeredPath(dataDir, project string) string {
	return TurnJournalPath(dataDir, project) + ".answered"
}

func readAnswered(dataDir, project string) map[string]bool {
	out := map[string]bool{}
	data, err := os.ReadFile(answeredPath(dataDir, project))
	if err != nil {
		return out
	}
	for _, id := range strings.Fields(string(data)) {
		out[id] = true
	}
	return out
}

// noteAnswered records the messages of the turn on interactiveKey, which just ended with an answer:
// its own message msgID and those its prompt carried.
func noteAnswered(e *Engine, interactiveKey, msgID string) {
	j := e.turnJournalStore()
	if j == nil {
		return
	}
	var ids []string
	if en, ok := j.Get(j.Active(interactiveKey)); ok {
		ids = append(append(ids, en.CarriedIDs...), en.MessageID)
	}
	ids = append(ids, msgID)
	appendAnswered(e, interactiveKey, ids)
}

func appendAnswered(e *Engine, interactiveKey string, ids []string) {
	var b strings.Builder
	for _, id := range ids {
		if id != "" {
			b.WriteString(id + "\n")
		}
	}
	if b.Len() == 0 {
		return
	}
	f, err := os.OpenFile(answeredPath(e.dataDir, e.name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		slog.Warn("answered messages: not recorded", "key", interactiveKey, "error", err)
		return
	}
	defer f.Close()
	if _, err := f.WriteString(b.String()); err != nil {
		slog.Warn("answered messages: not recorded", "key", interactiveKey, "error", err)
	}
}

// noteCarried: message id was put into the turn running on interactiveKey.
func noteCarried(e *Engine, interactiveKey, id string) {
	j := e.turnJournalStore()
	if j == nil || id == "" {
		return
	}
	if _, err := j.Update(j.Active(interactiveKey), func(x *TurnJournalEntry) { x.CarriedIDs = append(x.CarriedIDs, id) }); err != nil {
		slog.Warn("answered messages: carried id not recorded", "key", interactiveKey, "error", err)
	}
}

// messageIDs: every platform message the entry stands for.
func (en *TurnJournalEntry) messageIDs() []string {
	var out []string
	for _, id := range append(append([]string{en.MessageID}, en.QueuedMessageIDs...), en.CarriedIDs...) {
		if id != "" {
			out = append(out, id)
		}
	}
	return out
}

// pairIDs returns ids as one per message; a list that does not match the messages one to one (an
// entry written before #2534) says nothing about any single one of them.
func pairIDs(msgs, ids []string) []string {
	if len(ids) == len(msgs) {
		return ids
	}
	return make([]string, len(msgs))
}

// heldMessages: what a held entry would send and the id of each.
func (en *TurnJournalEntry) heldMessages() (msgs, ids []string) {
	ids = append(make([]string, len(en.QueuedMessages)), pairIDs(en.HeldMessages, en.QueuedMessageIDs)...)
	return append(append(msgs, en.QueuedMessages...), en.HeldMessages...), ids
}

// dropAnswered leaves in a held entry the messages not answered yet, each once.
func (en *TurnJournalEntry) dropAnswered(answered func(id string) bool) {
	msgs, ids := en.heldMessages()
	en.QueuedMessages, en.HeldMessages, en.QueuedMessageIDs = nil, nil, nil
	seen := map[string]bool{}
	for i, id := range ids {
		if id != "" && (seen[id] || answered != nil && answered(id)) {
			continue
		}
		seen[id] = true
		en.HeldMessages = append(en.HeldMessages, msgs[i])
		en.QueuedMessageIDs = append(en.QueuedMessageIDs, id)
	}
}
