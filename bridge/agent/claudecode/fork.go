package claudecode

import (
	"context"
	"errors"

	"github.com/chenhg5/cc-connect/core"
)

// forkKey marks a StartSession context whose resume is to save to a new session ID (--fork-session).
type forkKey struct{}

var _ core.SessionForker = (*Agent)(nil)

// StartForkedSession resumes sessionID's context with --fork-session: the turn saves to a new session, and
// sessionID's transcript stays as it was (core/main_handoff.go writes the handoff on such a fork).
func (a *Agent) StartForkedSession(ctx context.Context, sessionID string) (core.AgentSession, error) {
	if sessionID == "" || sessionID == core.ContinueSession {
		return nil, errors.New("claudecode: fork needs a saved session")
	}
	return a.startSessionWithEnv(context.WithValue(ctx, forkKey{}, true), sessionID, nil)
}
