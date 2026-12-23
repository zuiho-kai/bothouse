package core

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Workspace route audit log: records one "route" entry when a task is routed and one
// "turn" entry per finished workspace turn in <data_dir>/workspace_route.jsonl.

const workspaceRouteLogFile = "workspace_route.jsonl"

type routeLogLine struct {
	TS         string  `json:"ts"`
	Day        string  `json:"day"`
	Event      string  `json:"event"` // route | turn | failover
	Task       int     `json:"task,omitempty"`
	Session    string  `json:"session"`
	Route      string  `json:"route,omitempty"` // split | direct
	Lane       string  `json:"lane,omitempty"`  // configured lane name when split
	Class      string  `json:"class,omitempty"` // requested lane name or "any"
	Model      string  `json:"model,omitempty"`
	Reason     string  `json:"reason,omitempty"`
	Handoff    string  `json:"handoff,omitempty"`
	CostUSD    float64 `json:"cost_usd"`
	CLICostUSD float64 `json:"cli_cost_usd,omitempty"`
	DurationMS int64   `json:"duration_ms,omitempty"`
}

var routeLogMu sync.Mutex

func (e *Engine) appendRouteLog(l routeLogLine) {
	if e == nil || e.dataDir == "" {
		return
	}
	now := time.Now()
	l.TS, l.Day = now.Format(time.RFC3339), now.Format("2006-01-02")
	b, err := json.Marshal(l)
	if err != nil {
		return
	}
	routeLogMu.Lock()
	defer routeLogMu.Unlock()
	f, err := os.OpenFile(filepath.Join(e.dataDir, workspaceRouteLogFile), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		slog.Warn("workspace route log: open failed", "error", err)
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}

// noteWorkspaceTurn logs one finished turn of a routed workspace session.
func (e *Engine) noteWorkspaceTurn(sessionKey string, meta map[string]any, d time.Duration) {
	r, ok := cachedWorkspaceRoute(sessionKey)
	if !ok {
		return
	}
	cli, _ := meta[MetaTurnCostUSD].(float64)
	l := routeLogLine{Event: "turn", Task: r.task, Session: teamChatKey(sessionKey), CLICostUSD: cli, DurationMS: d.Milliseconds()}
	if r.cheap {
		l.Route, l.Lane, l.Model = "split", r.lane, r.model
	} else {
		l.Route, l.Model, l.CostUSD = "direct", e.leadModelName(), cli
	}
	e.appendRouteLog(l)
}
