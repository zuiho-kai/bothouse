package core

import (
	"errors"
	"strings"
)

// #2230: one CLI, several logged-in accounts. Each account the channel page adds keeps its own login
// directory (Claude Code CLAUDE_CONFIG_DIR, Codex CODEX_HOME); "" is the CLI's own default login, which
// is never rewritten. Same rules as Orca's account hot-swap (docs/agents/codex-hot-swap): a switch does
// not log anything in again; a reply already running finishes under its account, and the conversation's
// next turn starts its process under the new one (interactiveState.accountHome, needRecycle).

// ErrNoAccountHome: the project's agent keeps no login directory it can be pointed at.
var ErrNoAccountHome = errors.New("this agent cannot switch accounts")

func accountHomeOf(a Agent) string {
	if s, ok := a.(AccountHomeSwitcher); ok {
		return s.AccountHome()
	}
	return ""
}

// SetAccountHomeSaveFunc sets how a switch is kept in config.toml (option = the agent's option key).
func (e *Engine) SetAccountHomeSaveFunc(fn func(option, dir string) error) {
	e.accountHomeSaveFunc = fn
}

// AccountHome is the login directory the project's agent runs with ("" = the CLI's default login).
func (e *Engine) AccountHome() (string, error) {
	s, ok := e.agent.(AccountHomeSwitcher)
	if !ok {
		return "", ErrNoAccountHome
	}
	return s.AccountHome(), nil
}

// SwitchAccountHome points the project's agent (and its workspace agents) at dir and keeps it in
// config.toml. changed = false when it already ran there.
func (e *Engine) SwitchAccountHome(dir string) (changed bool, err error) {
	s, ok := e.agent.(AccountHomeSwitcher)
	if !ok {
		return false, ErrNoAccountHome
	}
	dir = strings.TrimSpace(dir)
	if s.AccountHome() == dir {
		return false, nil
	}
	if e.accountHomeSaveFunc != nil {
		if err := e.accountHomeSaveFunc(s.AccountHomeOption(), dir); err != nil {
			return false, err
		}
	}
	s.SetAccountHome(dir)
	e.interactiveMu.Lock()
	pool := e.workspacePool
	e.interactiveMu.Unlock()
	if pool != nil {
		for _, ws := range pool.All() {
			ws.mu.Lock()
			if w, ok := ws.agent.(AccountHomeSwitcher); ok {
				w.SetAccountHome(dir)
			}
			ws.mu.Unlock()
		}
	}
	return true, nil
}
