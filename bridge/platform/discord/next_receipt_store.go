package discord

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/chenhg5/cc-connect/core"
)

// One confirmed Discord message per file. A restart needs only the target,
// never the original conversation, attachment, or a cached authorization.
type nextReceiptStore struct {
	dir, project string
	fallback     sync.Map // no data directory or a failed write
}

type storedNextTarget struct {
	ID       string `json:"id"`
	Revision *int   `json:"revision"` // zero identifies a proposal; missing is invalid
}

// Bind the lookup to the project, bot, guild, channel, sender and message.
// No identifiers from Discord or project names become path components.
func (s *nextReceiptStore) path(key [5]string) string {
	digest := sha256.Sum256([]byte(s.project + "\x00" + strings.Join(key[:], "\x00")))
	return filepath.Join(s.dir, hex.EncodeToString(digest[:])+".json")
}

func (s *nextReceiptStore) Store(key [5]string, r nextReceipt) {
	if s.dir != "" {
		data, err := json.Marshal(storedNextTarget{ID: r.id, Revision: &r.revision})
		if err == nil {
			err = os.MkdirAll(s.dir, 0o700)
		}
		if err == nil {
			err = core.AtomicWriteFile(s.path(key), data, 0o600)
		}
		if err == nil {
			return
		}
		// Discord has already delivered it. Don't cause a resend.
		slog.Warn("discord: Next receipt only available until restart", "error", err)
	}
	s.fallback.Store(key, r)
}

func (s *nextReceiptStore) Load(key [5]string) (nextReceipt, bool) {
	if value, ok := s.fallback.Load(key); ok {
		return value.(nextReceipt), true
	}
	if s.dir == "" {
		return nextReceipt{}, false
	}
	data, err := os.ReadFile(s.path(key))
	if err != nil {
		if !os.IsNotExist(err) {
			slog.Warn("discord: read Next receipt", "error", err)
		}
		return nextReceipt{}, false
	}
	var target storedNextTarget
	if json.Unmarshal(data, &target) != nil || target.ID == "" || target.Revision == nil || *target.Revision < 0 {
		slog.Warn("discord: invalid Next receipt")
		return nextReceipt{}, false
	}
	return nextReceipt{key[4], target.ID, *target.Revision}, true
}
