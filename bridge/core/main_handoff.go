package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"
)

// Handoff written by the session's own model (user 2026-12-08: 「A」 — keep starting a fresh session instead
// of compacting, and have the main model write the handoff; 「要搞通用化 产品化」). Before a context is replaced,
// the agent runs one more turn on a fork of it and writes what the next context needs; the cheap-model minutes
// (session_seal.go) stay as the fallback when the agent cannot fork, the turn fails or it takes too long.
//
// The turn runs on a fork, so the old session's transcript (its LastActivity, which idle time counts from) and
// the channel are untouched: nothing is sent to the channel, no board or watch state changes, and the user
// coming back to a warm session resumes it as it was.
//
// When it runs:
//   - over the size limit: right after the turn that crossed it (sealAheadAfterTurn), while the cache is warm;
//   - idle: mainHandoffIdle before coldFreshIdle, i.e. before the prompt cache expires (armSealAhead). A cold
//     read of the whole context would cost what the fresh session saves.
//
// The fresh context's first turn takes the stored handoff when it was written from the same last reply
// (takeMainHandoff). A turn after it was written makes it stale; the next idle stretch writes it again.

// SessionForker is implemented by agents that can run a turn on a copy of a saved session.
// StartForkedSession starts a session with sessionID's context that saves to a new session ID, leaving
// sessionID as it was.
type SessionForker interface {
	StartForkedSession(ctx context.Context, sessionID string) (AgentSession, error)
}

var errMainHandoffUnsupported = errors.New("agent cannot fork a session")

const (
	// mainHandoffTimeout bounds the forked turn: one reply without tools. The idle write starts this much
	// (plus a minute) before coldFreshIdle, so it still reads a warm cache.
	mainHandoffTimeout = 4 * time.Minute
	mainHandoffLead    = mainHandoffTimeout + time.Minute
	// mainHandoffMaxRunes caps the stored handoff; the index form cuts it further (sealBootstrapTokens) and
	// the full form keeps all of it.
	mainHandoffMaxRunes = 12000
)

// mainHandoffWait is how long a fresh context's first turn waits for a handoff still being written before it
// falls back to the cheap minutes. A var so tests can shorten it.
var mainHandoffWait = 90 * time.Second

// MsgMainHandoffPrompt asks the old context's model for the handoff. %s is the old transcript's path.
const MsgMainHandoffPrompt MsgKey = "main_handoff_prompt"

func init() {
	messages[MsgMainHandoffPrompt] = map[Language]string{
		LangChinese: `[桥发的交接请求，不是用户发的。这一轮的回复不会发到频道，只给接手的新会话看。]
这个会话马上要换成新会话，新会话看不到这里的上下文。现在写一份交接，让新会话不用再问用户、不用重查就能接着干。
不要调用任何工具，不要读文件、不要跑命令，只凭这个会话里已有的内容写。按下面各栏写，栏名照抄、顺序不变；一栏有几件事就一行一件、以「- 」开头；没有内容的栏写「无」：
用户原话：这个会话里用户说过的每一句话，逐句照抄，不改写、不合并、不省略，有时间就带时间。定时消息、系统消息、工作区交回不算用户原话。
当前任务和验收标准：在做的每件活，各写要做成什么、怎样算做完。
做到哪：每件活停在哪一步。
没做完的：还差的步骤。
正在等什么：在跑的后台命令（命令、日志路径或 run id）、等工作区交回的活、定好的回看或定时任务。
已核实的事实：查证过的结论和数字，各带出处。
已排除的路：试过不行或决定不走的做法，各带原因。
关键文件路径：接手要读或要改的文件。
旧会话记录：%s
只输出这几栏，不写客套话，不用加粗。`,
		LangEnglish: `[Handoff request from the bridge, not from the user. This reply is not sent to the channel; only the fresh session that takes over reads it.]
This session is about to be replaced by a fresh one that cannot see this context. Write a handoff now so the fresh session can carry on without asking the user again or re-checking.
Do not call any tool, read any file or run any command: write only from what this session already has. Use the sections below, names as written and in this order; one item per line starting with "- "; write "none" for an empty section:
User's words: every message the user wrote in this session, verbatim, one by one, not reworded, merged or left out, with its time when known. Scheduled, system and workspace-report messages are not the user's words.
Current tasks and acceptance criteria: each piece of work, what it must achieve and when it counts as done.
Where it stands: the step each piece of work stopped at.
Not done: the steps still missing.
Waiting on: background commands still running (command, log path or run id), work waiting for a workspace report, scheduled look-backs or timers.
Verified facts: conclusions and numbers that were checked, each with its source.
Ruled out: approaches tried and failed or decided against, each with the reason.
Key files: files the next session must read or change.
Old transcript: %s
Output only these sections; no pleasantries, no bold.`,
	}
}

// mainHandoffFile is the stored handoff of one channel.
type mainHandoffFile struct {
	Session      string    `json:"session"`       // the old agent session
	LastActivity time.Time `json:"last_activity"` // its last reply when the handoff was written
	Out          string    `json:"out"`
}

type mainHandoffRun struct {
	session string
	last    time.Time
	done    chan struct{}
}

// mainHandoffState holds the writes still running and the last one tried, by channel.
type mainHandoffState struct {
	mu    sync.Mutex
	runs  map[string]*mainHandoffRun
	tried map[string]string // mainHandoffTry of the last write: a failed one is not tried again for the same reply
}

func mainHandoffTry(id string, last time.Time) string {
	return id + "@" + last.UTC().Format(time.RFC3339Nano)
}

func mainHandoffPath(dataDir, project, sessionKey string) string {
	return strings.TrimSuffix(sealMemoryPath(dataDir, project, sessionKey), ".json") + ".main"
}

// mainHandoffIdle is the idle time after which the idle write runs: mainHandoffLead before coldFreshIdle,
// half of it when coldFreshIdle is short.
func (e *Engine) mainHandoffIdle() time.Duration {
	if e.coldFreshIdle >= 2*mainHandoffLead {
		return e.coldFreshIdle - mainHandoffLead
	}
	return e.coldFreshIdle / 2
}

// loadMainHandoff returns the stored handoff of sessionKey when it was written for session id's reply at last.
func loadMainHandoff(path, id string, last time.Time) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var f mainHandoffFile
	if json.Unmarshal(b, &f) != nil || f.Session != id || !f.LastActivity.Equal(last) {
		return ""
	}
	return f.Out
}

// prewriteMainHandoff writes and stores the handoff of agent session id (whose handoff is h) for sessionKey's
// next context. It blocks for the forked turn: run it in a goroutine. An error means nothing was stored.
func (e *Engine) prewriteMainHandoff(sessionKey, id string, h *SessionHandoff, timeout time.Duration) error {
	if e.dataDir == "" || sessionKey == "" || id == "" || h == nil {
		return errors.New("no channel or session")
	}
	if _, ok := e.agent.(SessionForker); !ok {
		return errMainHandoffUnsupported
	}
	path := mainHandoffPath(e.dataDir, e.name, sessionKey)
	if loadMainHandoff(path, id, h.LastActivity) != "" {
		return nil
	}
	run := &mainHandoffRun{session: id, last: h.LastActivity, done: make(chan struct{})}
	e.mainHandoff.mu.Lock()
	if cur := e.mainHandoff.runs[sessionKey]; cur != nil && cur.session == id && cur.last.Equal(run.last) {
		e.mainHandoff.mu.Unlock()
		<-cur.done
		if loadMainHandoff(path, id, h.LastActivity) != "" {
			return nil
		}
		return errors.New("the same write failed")
	}
	if e.mainHandoff.runs == nil {
		e.mainHandoff.runs = map[string]*mainHandoffRun{}
		e.mainHandoff.tried = map[string]string{}
	}
	e.mainHandoff.runs[sessionKey] = run
	e.mainHandoff.tried[sessionKey] = mainHandoffTry(id, h.LastActivity)
	e.mainHandoff.mu.Unlock()
	defer func() {
		e.mainHandoff.mu.Lock()
		if e.mainHandoff.runs[sessionKey] == run {
			delete(e.mainHandoff.runs, sessionKey)
		}
		e.mainHandoff.mu.Unlock()
		close(run.done)
	}()

	start := time.Now()
	base := e.ctx
	if base == nil {
		base = context.Background()
	}
	ctx, cancel := context.WithTimeout(base, timeout)
	defer cancel()
	out, err := e.writeMainHandoff(ctx, sessionKey, id, h)
	if err == nil {
		var b []byte
		if b, err = json.Marshal(mainHandoffFile{Session: id, LastActivity: h.LastActivity, Out: out}); err == nil {
			if err = os.MkdirAll(SealMemoryDir(e.dataDir), 0o755); err == nil {
				err = AtomicWriteFile(path, b, 0o600)
			}
		}
	}
	slog.Info("main handoff: written", "session", sessionKey, "agent_session", id, "context_tokens", h.ContextTokens,
		"chars", len([]rune(out)), "error", err, "took", time.Since(start))
	return err
}

// writeMainHandoff runs the handoff turn on a fork of agent session id and returns the reply. A tool call or a
// permission request ends it as failed: the turn is to write from what the context has, and a tool's side
// effects (messages, board) must not happen outside the channel's own turns.
func (e *Engine) writeMainHandoff(ctx context.Context, sessionKey, id string, h *SessionHandoff) (string, error) {
	agent := e.agent
	f, ok := agent.(SessionForker)
	if !ok {
		return "", errMainHandoffUnsupported
	}
	env := append(e.roleSessionEnv(sessionKey), "CC_AGENT="+agent.Name())
	s, err := startWithSessionEnv(agent, env, func() (AgentSession, error) {
		// the channel's model and instructions, so the fork reads the same cached prefix
		e.applySessionModel(agent, sessionKey)
		e.applySessionInstructions(agent, sessionKey)
		return f.StartForkedSession(WithSessionSettings(ctx, e.sessionSettingsFor(sessionKey)), id)
	})
	if err != nil {
		return "", fmt.Errorf("start fork: %w", err)
	}
	defer func() {
		fork := s.CurrentSessionID()
		_ = s.Close()
		if d, ok := agent.(SessionDeleter); ok && fork != "" && fork != id {
			if err := d.DeleteSession(context.Background(), fork); err != nil {
				slog.Debug("main handoff: fork not deleted", "fork", fork, "error", err)
			}
		}
	}()
	old := h.Path
	if old == "" {
		old = "-"
	}
	prompt := fmt.Sprintf(e.i18n.TPrompt(MsgMainHandoffPrompt), old)
	sent := make(chan error, 1)
	go func() { sent <- s.Send(prompt, "", nil, nil) }()
	var text strings.Builder
	events := s.Events()
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case err := <-sent:
			if err != nil {
				return "", fmt.Errorf("send: %w", err)
			}
			sent = nil
		case ev, open := <-events:
			if !open {
				return "", errors.New("the fork ended without a reply")
			}
			switch ev.Type {
			case EventText:
				text.WriteString(ev.Content)
			case EventToolUse, EventPermissionRequest:
				return "", fmt.Errorf("the fork called a tool (%s)", ev.ToolName)
			case EventError:
				return "", fmt.Errorf("the fork failed: %v", ev.Error)
			case EventResult:
				out := ev.Content
				if strings.TrimSpace(out) == "" {
					out = text.String()
				}
				out = strings.TrimSpace(sanitizeDigest(out))
				if out == "" {
					return "", errors.New("empty reply")
				}
				return clipRunes(out, mainHandoffMaxRunes, false), nil
			}
		}
	}
}

// takeMainHandoff returns the handoff written for agent session id (h) and removes it from the store. A write
// still running is waited for (mainHandoffWait at most). With none, it is written now when the cache is still
// warm and none was tried for this reply (the size limit hit with no write ahead, e.g. after a restart); a cold
// context gets "" and the cheap minutes, as reading it all again would cost more than the fresh session saves.
func (e *Engine) takeMainHandoff(sessionKey, id string, h *SessionHandoff) string {
	if e.dataDir == "" || sessionKey == "" || id == "" || h == nil {
		return ""
	}
	if _, ok := e.agent.(SessionForker); !ok {
		return ""
	}
	path := mainHandoffPath(e.dataDir, e.name, sessionKey)
	e.mainHandoff.mu.Lock()
	run := e.mainHandoff.runs[sessionKey]
	tried := e.mainHandoff.tried[sessionKey] == mainHandoffTry(id, h.LastActivity)
	e.mainHandoff.mu.Unlock()
	if run != nil && run.session == id && run.last.Equal(h.LastActivity) {
		select {
		case <-run.done:
		case <-time.After(mainHandoffWait):
			slog.Warn("main handoff: still writing; the cheap minutes are used", "session", sessionKey, "agent_session", id)
			return ""
		}
	}
	out := loadMainHandoff(path, id, h.LastActivity)
	if out == "" && !tried && !h.LastActivity.IsZero() && time.Since(h.LastActivity) < e.coldFreshIdle {
		if e.prewriteMainHandoff(sessionKey, id, h, mainHandoffWait) == nil {
			out = loadMainHandoff(path, id, h.LastActivity)
		}
	}
	_ = os.Remove(path) // used, or written for another reply
	return out
}

// sealWithMainHandoff is sealOldContext with the main model's handoff as the minutes when there is one.
func (e *Engine) sealWithMainHandoff(sessionKey, id string, h *SessionHandoff) sealResult {
	d := e.takeMainHandoff(sessionKey, id, h)
	if d == "" {
		return e.sealOldContext(sessionKey, h)
	}
	mem, evs := e.sealCollect(sessionKey, h)
	res := sealResult{Digest: d, ByModel: true, ByMain: true, Memory: mem.Lines, Events: len(evs)}
	for _, ev := range evs {
		if ev.Kind == StreamEventTool {
			res.Calls++
		}
	}
	_ = os.Remove(sealAheadPath(e.dataDir, e.name, sessionKey)) // cheap minutes written as a fallback
	if rules := sealRules(evs); rules != "" {
		mem = mergeSealMemory(mem, rules, sealMemoryKeep)
		mem.SealedAt = evs[len(evs)-1].At
		saveSealMemory(sealMemoryPath(e.dataDir, e.name, sessionKey), mem)
	}
	slog.Info("session seal", "session", sessionKey, "events", len(evs), "calls", res.Calls, "by_main_model", true)
	return res
}
