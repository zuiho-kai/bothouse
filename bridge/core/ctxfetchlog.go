package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// CtxFetchLogFile is <dataDir>/ctx-fetch.jsonl: one line per `bothouse ctx <id>` that returned a body.
// The gate (contrib/gate/ctxsvc.py ctx_usage) matches "id" against the [#id] it logged in
// gate-exp/push.jsonl ("cids") to get per-block use rates (#2410).
func CtxFetchLogFile(dataDir string) string { return filepath.Join(dataDir, "ctx-fetch.jsonl") }

// LogCtxFetch appends one fetch record; failures are ignored (logging must not break the fetch).
func LogCtxFetch(dataDir, id, project, session string) {
	if dataDir == "" {
		return
	}
	rec := map[string]string{
		"t":       time.Now().Format("2006-01-02 15:04:05"),
		"id":      strings.ToLower(strings.Trim(strings.TrimSpace(id), "[]#")),
		"project": project,
		"session": session,
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return
	}
	f, err := os.OpenFile(CtxFetchLogFile(dataDir), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}
