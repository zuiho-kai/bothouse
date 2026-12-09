package core

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// proactive_level.go: the level of a chat's proactive messages, set with one sentence (#2313,
// user 12-04 「做一下试试」 on Mythos's plan: 「用一句话调档」). The user says 「少发点」 in the chat,
// the role runs `bothouse proactive level 少`. Only the user changes it; it is never moved by the
// bridge on its own. It persists across restarts.
const (
	proactiveLevelOff    = "关"
	proactiveLevelLow    = "少"
	proactiveLevelNormal = "正常"
	proactiveLevelMore   = "多"
)

const proactiveLevelsFile = "proactive_levels.json"

// normalizeProactiveLevel accepts the four names and their plain English forms.
func normalizeProactiveLevel(s string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "关", "off", "0":
		return proactiveLevelOff, true
	case "少", "low", "less", "1":
		return proactiveLevelLow, true
	case "正常", "normal", "default", "2":
		return proactiveLevelNormal, true
	case "多", "more", "high", "3":
		return proactiveLevelMore, true
	}
	return "", false
}

// levelLocked: the chat's level. Called with o.mu held.
func (o *proactiveOutbox) levelLocked(chat string) string {
	o.loadLevelsLocked()
	if l := o.levels[chat]; l != "" {
		return l
	}
	return proactiveLevelNormal
}

func (o *proactiveOutbox) levelsFile() string {
	if o.levelsPath != "" {
		return o.levelsPath
	}
	if d := bridgeDataDir.Load(); d != nil && *d != "" {
		return filepath.Join(*d, proactiveLevelsFile)
	}
	return ""
}

func (o *proactiveOutbox) loadLevelsLocked() {
	if o.levelsRead {
		return
	}
	path := o.levelsFile()
	if path == "" {
		return // no data dir yet: in memory until there is one
	}
	o.levelsRead = true
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var m map[string]string
	if err := json.Unmarshal(data, &m); err != nil {
		slog.Warn("proactive: levels file unreadable, starting at 正常", "path", path, "error", err)
		return
	}
	for chat, l := range m {
		if n, ok := normalizeProactiveLevel(l); ok {
			o.levels[chat] = n
		}
	}
}

// setLevel sets the chat's level and saves it. Returns the level before.
func (o *proactiveOutbox) setLevel(chat, level string) (string, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	before := o.levelLocked(chat)
	if level == proactiveLevelNormal {
		delete(o.levels, chat)
	} else {
		o.levels[chat] = level
	}
	path := o.levelsFile()
	if path == "" {
		return before, nil
	}
	data, _ := json.MarshalIndent(o.levels, "", "  ")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return before, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return before, err
	}
	if err := os.Rename(tmp, path); err != nil {
		return before, err
	}
	slog.Info("proactive: level set by the user", "chat", chat, "from", before, "to", level)
	return before, nil
}

// ProactiveLevelResult is what `bothouse proactive level` prints.
type ProactiveLevelResult struct {
	Chat   string `json:"chat"`
	Level  string `json:"level"`
	Before string `json:"before,omitempty"`
	Means  string `json:"means"`
	Note   string `json:"note,omitempty"`
}

func proactiveLevelMeans(level string) string {
	switch level {
	case proactiveLevelOff:
		return "定时盯着的事不再主动找你；定时任务本身没取消，日报这类每天一次的照常发"
	case proactiveLevelLow:
		return "只有要你拍板、或者盯的事出事才找你"
	case proactiveLevelMore:
		return "盯的事有变化就说，不再按「没回两小时不发」压着"
	}
	return "盯的事有变化、要你拍板、出事、有新点子才说；你没回，两小时内不再追"
}

// handleProactiveLevel: GET shows the chat's level, POST {level} sets it.
func (s *APIServer) handleProactiveLevel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Project    string `json:"project"`
		SessionKey string `json:"session_key"`
		Level      string `json:"level"`
	}
	if r.Method == http.MethodGet {
		req.Project, req.SessionKey = r.URL.Query().Get("project"), r.URL.Query().Get("session_key")
	} else if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	if req.SessionKey == "" {
		http.Error(w, "session_key is required", http.StatusBadRequest)
		return
	}
	e, err := s.engineFor(req.Project)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if e.proactive == nil {
		http.Error(w, "this bridge has no proactive outbox", http.StatusConflict)
		return
	}
	chat := proactiveChat(req.SessionKey)
	res := ProactiveLevelResult{Chat: chat}
	if !e.proactiveOn.Load() {
		res.Note = "主动消息控量现在是关的（[proactive] enabled），档位已记下，打开后生效；工作区进度播报现在就照这个档位"
	}
	if r.Method == http.MethodGet {
		e.proactive.mu.Lock()
		res.Level = e.proactive.levelLocked(chat)
		e.proactive.mu.Unlock()
		res.Means = proactiveLevelMeans(res.Level)
		apiJSON(w, http.StatusOK, res)
		return
	}
	level, ok := normalizeProactiveLevel(req.Level)
	if !ok {
		http.Error(w, fmt.Sprintf("unknown level %q: use 关 / 少 / 正常 / 多 (off / low / normal / more)", req.Level), http.StatusBadRequest)
		return
	}
	before, err := e.proactive.setLevel(chat, level)
	if err != nil {
		http.Error(w, "level not saved: "+err.Error(), http.StatusInternalServerError)
		return
	}
	res.Level, res.Before, res.Means = level, before, proactiveLevelMeans(level)
	apiJSON(w, http.StatusOK, res)
}
