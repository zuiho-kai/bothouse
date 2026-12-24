package dsh

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/chenhg5/cc-connect/core"
)

// DSH replays a resumed session's own sandbox/mode and approval/policy events, and those win
// over DSH_PERMISSION_MODE, which only sets a fresh session's preset. So a member whose mode
// changed since the session was saved would keep the old preset on resume (#3144): resume is
// refused and the engine falls back to a fresh session with a handoff (core/engine_turn.go).

// dshPresetPermission is what each preset DSH_PERMISSION_MODE names sets (DSH's own presets:
// danger-full-access = sandbox danger-full-access + policy never, workspace-write = sandbox
// workspace-write + policy ask, read-only = sandbox read-only + policy ask).
var dshPresetPermission = map[string]struct{ sandbox, policy string }{
	dshFullAccess:     {sandbox: "danger-full-access", policy: "never"},
	dshWorkspaceWrite: {sandbox: "workspace-write", policy: "ask"},
	dshReadOnly:       {sandbox: "read-only", policy: "ask"},
}

// pinnedPermission returns the last sandbox/mode (data.mode) and approval/policy (data.policy)
// in session sessionID's log under home; ok is false when the log is missing or has neither.
func pinnedPermission(home, sessionID string) (sandbox, policy string, ok bool) {
	path := core.FindDSHSessionLog(home, sessionID)
	if path == "" {
		return "", "", false
	}
	text, err := core.ReadDSHLog(path)
	if err != nil {
		return "", "", false
	}
	br := bufio.NewReader(bytes.NewReader(text))
	for {
		raw, err := br.ReadBytes('\n') // tool results can be megabytes on one line
		if len(raw) > 0 && (bytes.Contains(raw, []byte(`"sandbox/mode"`)) || bytes.Contains(raw, []byte(`"approval/policy"`))) {
			var l struct {
				Type string `json:"type"`
				Data struct {
					Mode   string `json:"mode"`
					Policy string `json:"policy"`
				} `json:"data"`
			}
			if json.Unmarshal(raw, &l) == nil {
				switch {
				case l.Type == "sandbox/mode" && l.Data.Mode != "":
					sandbox = l.Data.Mode
				case l.Type == "approval/policy" && l.Data.Policy != "":
					policy = l.Data.Policy
				}
			}
		}
		if err != nil { // io.EOF included
			break
		}
	}
	return sandbox, policy, sandbox != "" || policy != ""
}

// StartSessionStrict (local input API) refuses the same resumes StartSession does. Strict resume
// has no fresh-session fallback (core/engine_turn.go), so the input request fails with this error.
func (a *Agent) StartSessionStrict(ctx context.Context, id string) (core.AgentSession, error) {
	if err := a.checkResumePermission(ctx, id); err != nil {
		return nil, err
	}
	a.args = prepareSteer(a.cmd, a.args, a.home)
	a.refreshChannelFolderPersona()
	return a.Agent.StartSessionStrict(ctx, id)
}

// checkResumePermission refuses to resume sessionID when the preset its log pinned differs from
// the one the effective mode (core.SessionMode(ctx, a.GetMode())) picks. Nothing is checked for a
// fresh session, the continue sentinel, a preset the config's env names (the user's choice
// stands), or a log without permission events.
func (a *Agent) checkResumePermission(ctx context.Context, sessionID string) error {
	if sessionID == "" || sessionID == core.ContinueSession || a.userPermissionMode {
		return nil
	}
	sandbox, policy, ok := pinnedPermission(a.home, sessionID)
	if !ok {
		return nil
	}
	target := dshPermissionMode(core.SessionMode(ctx, a.GetMode()))
	want := dshPresetPermission[target]
	if (sandbox != "" && sandbox != want.sandbox) || (policy != "" && policy != want.policy) {
		return fmt.Errorf("dsh: %w: session %s has sandbox=%s policy=%s, requested %s", core.ErrSessionPermissionChanged, sessionID, sandbox, policy, target)
	}
	return nil
}
