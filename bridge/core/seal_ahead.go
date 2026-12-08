package core

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"
)

// Minutes written ahead (#2521). The seal's model call (session_seal.go) ran inside the first turn of the
// fresh context, so the person waited for it: 92 seals on 2026-12-07, 5.6 s in the middle, 22 s at worst. Which
// context will be replaced is known earlier: its last turn left it over the size limit, it has been idle for
// coldFreshIdle, or /new was typed. The minutes are written then, in the background, and kept on disk with the
// hash of what the model read. sealOldContext uses them only when it would send the model exactly that input;
// anything else (more happened meanwhile, the call failed, a restart cut it) is written as before.

// sealAheadFile is the stored form.
type sealAheadFile struct {
	Input string `json:"input"` // sealAheadHash of the model's input
	Out   string `json:"out"`
}

// sealAheadRun is a call still running.
type sealAheadRun struct {
	input string // sealAheadHash
	done  chan struct{}
}

// sealAheadState is the engine's side of it: the running call and the idle timer of each session.
type sealAheadState struct {
	mu     sync.Mutex
	runs   map[string]*sealAheadRun
	timers map[string]*time.Timer
}

func sealAheadHash(input string) string {
	sum := sha1.Sum([]byte(input))
	return hex.EncodeToString(sum[:])
}

func sealAheadPath(dataDir, project, sessionKey string) string {
	return strings.TrimSuffix(sealMemoryPath(dataDir, project, sessionKey), ".json") + ".ahead"
}

// loadSealAhead returns the stored minutes for input ("" when there are none).
func loadSealAhead(path, input string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var f sealAheadFile
	if json.Unmarshal(b, &f) != nil || f.Input != sealAheadHash(input) {
		return ""
	}
	return f.Out
}

// sealDigest is the model call of a seal: the minutes written ahead for this very input, or a new call.
func (e *Engine) sealDigest(ctx context.Context, sessionKey, input string) (string, error) {
	path := sealAheadPath(e.dataDir, e.name, sessionKey)
	e.sealAhead.mu.Lock()
	run := e.sealAhead.runs[sessionKey]
	e.sealAhead.mu.Unlock()
	if run != nil && run.input == sealAheadHash(input) {
		select {
		case <-run.done:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	out := loadSealAhead(path, input)
	_ = os.Remove(path)
	if out != "" {
		slog.Info("session seal: minutes were written ahead", "session", sessionKey)
		return out, nil
	}
	return sealDigestFn(ctx, input)
}

// sealWriteAhead writes the minutes of agent session id, which sessionKey's next turn will replace. It blocks
// for the model call: run it in a goroutine.
func (e *Engine) sealWriteAhead(sessionKey, id string, session *Session) {
	if e.dataDir == "" || sessionKey == "" || id == "" || e.isTeamWorkspaceChat(sessionKey) {
		return // a workspace's next turn is another job: its handoff file, not the old context
	}
	h, err := e.contextHandoff(e.agent, session, id)
	if err != nil || h == nil {
		return
	}
	_, evs := e.sealCollect(sessionKey, h)
	rules := sealRules(evs)
	if rules == "" {
		return
	}
	input := sealDigestInput(rules, evs, h.Tail)
	path := sealAheadPath(e.dataDir, e.name, sessionKey)
	if loadSealAhead(path, input) != "" {
		return
	}
	run := &sealAheadRun{input: sealAheadHash(input), done: make(chan struct{})}
	e.sealAhead.mu.Lock()
	if cur := e.sealAhead.runs[sessionKey]; cur != nil && cur.input == run.input {
		e.sealAhead.mu.Unlock()
		return
	}
	if e.sealAhead.runs == nil {
		e.sealAhead.runs = map[string]*sealAheadRun{}
	}
	e.sealAhead.runs[sessionKey] = run
	e.sealAhead.mu.Unlock()
	defer func() {
		e.sealAhead.mu.Lock()
		if e.sealAhead.runs[sessionKey] == run {
			delete(e.sealAhead.runs, sessionKey)
		}
		e.sealAhead.mu.Unlock()
		close(run.done)
	}()

	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), sealDigestLateTimeout)
	defer cancel()
	out, err := sealDigestFn(ctx, input)
	if err == nil && out != "" {
		var b []byte
		if b, err = json.Marshal(sealAheadFile{Input: run.input, Out: out}); err == nil {
			if err = os.MkdirAll(SealMemoryDir(e.dataDir), 0o755); err == nil {
				err = AtomicWriteFile(path, b, 0o600)
			}
		}
	}
	slog.Info("session seal: wrote ahead", "session", sessionKey, "agent_session", id, "error", err, "took", time.Since(start))
}

// sealAheadAfterTurn runs when sessionKey has no turn left: a context over the size limit is replaced by the
// next message, a big one by the first message after coldFreshIdle.
func (e *Engine) sealAheadAfterTurn(sessionKey, chat string, session *Session) {
	if !e.coldFreshEnabled || e.dataDir == "" || session == nil || e.isTeamWorkspaceChat(sessionKey) {
		return
	}
	id := session.GetAgentSessionID()
	if id == "" || id == ContinueSession {
		return
	}
	if h := e.contextOverLimit(e.agent, session, chat); h != nil {
		e.writeHandoffAhead(sessionKey, id, session, h)
		return
	}
	e.armSealAhead(sessionKey, session, e.mainHandoffIdle())
}

// writeHandoffAhead writes agent session id's handoff (h) before its context is replaced: the main model's
// (main_handoff.go), or the cheap minutes when that fails or the agent cannot fork.
func (e *Engine) writeHandoffAhead(sessionKey, id string, session *Session, h *SessionHandoff) {
	if err := e.prewriteMainHandoff(sessionKey, id, h, mainHandoffTimeout); err != nil {
		e.sealWriteAhead(sessionKey, id, session)
	}
}

// idleHandoffDue returns agent session id's handoff when freshOnColdCache will replace it once it has been
// idle for coldFreshIdle (big enough), nil otherwise. Unlike coldCacheHandoff it does not wait for the idle
// time: the handoff is written while the cache is still warm.
func (e *Engine) idleHandoffDue(id string) *SessionHandoff {
	r, ok := e.agent.(SessionHandoffReader)
	if id == "" || id == ContinueSession || !ok {
		return nil
	}
	h, err := r.ReadSessionHandoff(id)
	if err != nil || h == nil || h.LastActivity.IsZero() || h.ContextTokens < e.coldFreshMinTokens {
		return nil
	}
	return h
}

// armSealAhead writes the handoff once the context has been idle for wait (mainHandoffIdle: before the cache
// expires) when freshOnColdCache will replace it at coldFreshIdle. A turn re-arms it, so a handoff written
// before the turn is never used (takeMainHandoff checks the last reply).
func (e *Engine) armSealAhead(sessionKey string, session *Session, wait time.Duration) {
	id := session.GetAgentSessionID()
	e.sealAhead.mu.Lock()
	defer e.sealAhead.mu.Unlock()
	if e.sealAhead.timers == nil {
		e.sealAhead.timers = map[string]*time.Timer{}
	}
	if t := e.sealAhead.timers[sessionKey]; t != nil {
		t.Stop()
	}
	e.sealAhead.timers[sessionKey] = time.AfterFunc(wait, func() {
		if e.ctx.Err() != nil || session.Busy() || session.GetAgentSessionID() != id {
			return
		}
		if h := e.idleHandoffDue(id); h != nil {
			e.writeHandoffAhead(sessionKey, id, session, h)
		}
	})
}

// armSealAheadOnStart arms the idle timers a restart dropped.
func (e *Engine) armSealAheadOnStart() {
	if !e.coldFreshEnabled || e.sessions == nil {
		return
	}
	for _, key := range e.sessions.UserKeys() {
		s := e.sessions.FindByID(e.sessions.ActiveSessionID(key))
		if s == nil || s.GetAgentSessionID() == "" || isScheduledSideKey(key) || e.isTeamWorkspaceChat(key) {
			continue
		}
		if idle := time.Since(s.GetUpdatedAt()); idle < e.coldFreshIdle {
			e.armSealAhead(key, s, max(e.mainHandoffIdle()-idle, 0))
		}
	}
}
