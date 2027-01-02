package antigravity

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

// streamSession keeps one agy process for a conversation. Permissions still go
// through the same isolated permission bridge as the legacy print transport.
type streamSession struct {
	*antigravitySession
	mu            sync.Mutex
	stdin         io.WriteCloser
	cancelProcess context.CancelFunc
	busy          bool
	streamed      bool
	turnTimer     *time.Timer
	turn          streamTurnEvidence
	// The stall watchdog stops a turn whose agy process writes nothing for
	// stallTimeout without an active foreground tool or pending approval.
	// When an active tool goes silent for stallTimeout, checkStall queries the
	// native trajectory to distinguish a foreground tool from a stream blocked
	// behind a backgrounded step.
	stallTimeout time.Duration
	stallTimer   *time.Timer
	lastProgress time.Time
	stalled      bool
	stalledTraj  trajStallState
	activeTools  map[int]bool
	tempFiles    []string
	quota        *nativeQuota
	// processCredentialIdentity is the file-backed login this process started with.
	// Immutable after construction so NeedsRecycle never needs s.mu.
	processCredentialIdentity string
	readyOnce                 sync.Once
	readyCh                   chan struct{}
	startupErr                error
	unsolicitedErr            error
}

// streamInitTimeout bounds waiting for agy's startup init event when resuming
// a conversation; measured silent-auth + init takes ~4s locally and
// antigravity/models.go uses 15s for CLI metadata, so 30s gives 2x headroom
// for slow auth without hanging engine startup.
const streamInitTimeout = 30 * time.Second

// stallTrajectoryProbeTimeout bounds checkStall's localhost GetCascadeTrajectory
// check; set below verifyFailedTurn's 10s native trajectory timeout.
const stallTrajectoryProbeTimeout = 5 * time.Second

var _ core.SessionRecycleChecker = (*streamSession)(nil)

type agyStreamEvent struct {
	Event          string `json:"event"`
	ConversationID string `json:"conversation_id"`
	Step           struct {
		ConversationID string `json:"conversation_id"`
		Index          *int   `json:"step_index"`
		State          string `json:"state"`
		Type           string `json:"step_type"`
		TextDelta      string `json:"text_delta"`
		ToolName       string `json:"tool_name"`
		ToolInfo       struct {
			Parameters map[string]any `json:"parameters"`
		} `json:"tool_info"`
	} `json:"step_update"`
	Result struct {
		ConversationID string `json:"conversation_id"`
		Status         string `json:"status"`
		Response       string `json:"response"`
		Error          string `json:"error"`
	} `json:"result"`
}

func newStreamSession(ctx context.Context, cmd string, extraArgs []string, workDir, model, mode, resumeID string, extraEnv []string, timeout, stallTimeout time.Duration) (*streamSession, error) {
	base, err := newAntigravitySession(ctx, cmd, extraArgs, workDir, model, mode, resumeID, extraEnv, timeout)
	if err != nil {
		return nil, err
	}
	processCtx, cancel := context.WithCancel(base.ctx)
	s := &streamSession{
		antigravitySession: base,
		cancelProcess:      cancel,
		stallTimeout:       stallTimeout,
		readyCh:            make(chan struct{}),
	}
	s.processCredentialIdentity = quotaTokenFileIdentity("")
	s.quota, err = newNativeQuota()
	if err != nil {
		cancel()
		_ = base.Close()
		return nil, fmt.Errorf("antigravity: initialize quota authentication: %w", err)
	}
	configDir := ""
	if base.permissionBridge != nil {
		configDir = base.permissionBridge.AgyConfigDir()
	}
	isResume := base.CurrentSessionID() != ""
	args := base.buildAntigravityArgs(base.CurrentSessionID(), isResume, mode, configDir, "")
	// Stream input supplies each prompt; no -p argument and no EOF between turns.
	// buildAntigravityArgs already asks for stream-json output (classic transport reads it too).
	args = append(args[:len(args)-2], "--input-format", "stream-json")
	args = append(args, "--csrf_token="+s.quota.csrf)
	proc := exec.CommandContext(processCtx, cmd, args...)
	proc.WaitDelay = time.Second
	proc.Dir = workDir
	proc.Env = core.MergeEnv(os.Environ(), extraEnv)
	if base.permissionBridge != nil {
		proc.Env = core.MergeEnv(proc.Env, base.permissionBridge.Env())
	}
	// Errors are surfaced by structured result events or the process exit status;
	// unstructured stderr may contain credentials from CLI/provider diagnostics.
	proc.Stderr = io.Discard
	stdout, err := proc.StdoutPipe()
	if err == nil {
		s.stdin, err = proc.StdinPipe()
	}
	if err == nil {
		err = proc.Start()
	}
	if err != nil {
		cancel()
		if stdout != nil {
			_ = stdout.Close()
		}
		if s.stdin != nil {
			_ = s.stdin.Close()
		}
		_ = base.Close()
		return nil, fmt.Errorf("antigravity: start stream transport: %w", err)
	}
	s.quota.pid = proc.Process.Pid
	base.wg.Add(1)
	go s.readStream(proc, stdout)
	if isResume {
		timer := time.NewTimer(streamInitTimeout)
		defer timer.Stop()
		var startErr error
		select {
		case <-s.readyCh:
			startErr = s.startupErr
		case <-ctx.Done():
			startErr = fmt.Errorf("antigravity: wait for stream init: %w", ctx.Err())
		case <-timer.C:
			startErr = fmt.Errorf("antigravity: timed out waiting for stream init after %s", streamInitTimeout)
		}
		if startErr != nil {
			_ = s.Close()
			return nil, startErr
		}
	}
	return s, nil
}

func (s *streamSession) resolveStartup(err error) {
	s.readyOnce.Do(func() {
		s.startupErr = err
		if s.readyCh != nil {
			close(s.readyCh)
		}
	})
}

func streamIdleResultError(status, detail string) error {
	if strings.Contains(strings.ToLower(detail), "not found") {
		return fmt.Errorf("antigravity: stream session failed (conversation not found)")
	}
	switch status {
	case "ERROR", "CANCELLED", "CANCELED":
	default:
		status = "UNKNOWN"
	}
	return fmt.Errorf("antigravity: stream session failed (%s)", status)
}

// CancelTurn: the stream transport keeps one agy process for the whole
// conversation and agy's stream-json input has no cancel event, so a single turn
// cannot be stopped without stopping the process. Returning ErrCancelTurnUnsupported
// makes core fall back to Close cleanly without logging an unexpected warning;
// the next message resumes the saved conversation in a new process (as after a
// turn timeout). Overrides the embedded per-turn CancelTurn, which only works
// for the one-process-per-turn transport.
func (s *streamSession) CancelTurn() error {
	return fmt.Errorf("antigravity: stream transport cannot cancel a single turn: %w", core.ErrCancelTurnUnsupported)
}

// NeedsRecycle implements core.SessionRecycleChecker. It reports whether a
// file-backed login changed to a different account after this stream process
// started. Lock-free and side-effect-free: Alive() only reports liveness, and
// the engine closes the idle process and resumes the saved conversation ID.
func (s *streamSession) NeedsRecycle() bool {
	initial := s.processCredentialIdentity
	if initial == "" {
		return false
	}
	current := quotaTokenFileIdentity("")
	return current != "" && current != initial
}

func (s *streamSession) Send(prompt, _ string, images []core.ImageAttachment, files []core.FileAttachment) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.Alive() {
		return fmt.Errorf("antigravity: stream session is closed")
	}
	if s.busy {
		return fmt.Errorf("antigravity: previous stream turn is still running")
	}
	s.openInbox()
	fullPrompt, saved, tempFiles := s.attachRefs(prompt, images, files)
	core.ArchiveAttachments(append([]string(nil), saved...)) // maomao fork: NAS media library
	s.tempFiles = tempFiles
	s.busy, s.streamed = true, false
	s.turn = streamTurnEvidence{}
	s.activeTools, s.stalled, s.stalledTraj = nil, false, trajStallState{}
	input := struct {
		Event   string            `json:"event"`
		Message map[string]string `json:"message"`
	}{Event: "user", Message: map[string]string{"content": fullPrompt}}
	if err := json.NewEncoder(s.stdin).Encode(input); err != nil {
		s.busy = false
		s.alive.Store(false)
		s.cancelProcess()
		return fmt.Errorf("antigravity: write stream prompt: %w", err)
	}
	if s.timeout > 0 {
		// Expiring a turn kills this process; the engine resumes the saved
		// conversation in a new process on the next message.
		s.turnTimer = time.AfterFunc(s.timeout, s.cancelProcess)
	}
	s.touchLocked()
	return nil
}

// touchLocked records stream progress and arms the stall watchdog for a busy turn.
func (s *streamSession) touchLocked() {
	s.lastProgress = time.Now()
	s.stalledTraj = trajStallState{}
	if s.stallTimeout > 0 && s.busy && s.stallTimer == nil {
		s.stallTimer = time.AfterFunc(s.stallTimeout, s.checkStall)
	}
}

func (s *streamSession) checkStall() {
	s.mu.Lock()
	timer := s.stallTimer
	if !s.busy || timer == nil {
		s.mu.Unlock()
		return
	}
	rearmIfWaiting := func() bool {
		idle := time.Since(s.lastProgress)
		pendingPerm := s.permissionBridge != nil && s.permissionBridge.HasPending()
		if !pendingPerm && idle >= s.stallTimeout {
			return false
		}
		wait := s.stallTimeout - idle
		if pendingPerm || wait <= 0 {
			wait = s.stallTimeout
		}
		timer.Reset(wait)
		s.mu.Unlock()
		return true
	}
	if rearmIfWaiting() {
		return
	}
	hasActiveTools := len(s.activeTools) > 0
	if hasActiveTools || s.turn.seen {
		quota := s.quota
		convID := s.turn.conversationID
		if convID == "" {
			convID = s.CurrentSessionID()
		}
		turnStart, turnLast := 0, -1
		if s.turn.seen {
			turnStart, turnLast = s.turn.start, s.turn.last
		}
		maxToolIdx := -1
		for idx := range s.activeTools {
			if idx > maxToolIdx {
				maxToolIdx = idx
			}
		}
		prevTraj := s.stalledTraj
		var traj *nativeTrajectory
		var logSig string
		var err error
		if quota != nil && convID != "" {
			s.mu.Unlock()
			probeCtx, cancel := context.WithTimeout(s.ctx, stallTrajectoryProbeTimeout)
			traj, err = quota.trajectory(probeCtx, convID)
			cancel()
			if err == nil && traj != nil {
				logSig = traj.runningTaskLogSignature(turnStart)
			}
			s.mu.Lock()
			if !s.busy || s.stallTimer != timer {
				s.mu.Unlock()
				return
			}
			if rearmIfWaiting() {
				return
			}
		}
		if len(s.activeTools) > 0 {
			stalled := false
			var nextTraj trajStallState
			if err != nil {
				slog.Warn("antigravity: stall trajectory probe failed", "error", err)
			} else if traj != nil {
				stalled, nextTraj = traj.stalledBehindTool(convID, turnStart, maxToolIdx, prevTraj, logSig, time.Now())
			}
			if !stalled {
				s.stalledTraj = nextTraj
				timer.Reset(s.stallTimeout)
				s.mu.Unlock()
				return
			}
		} else if quota != nil && convID != "" {
			stalled := true
			var nextTraj trajStallState
			if err != nil {
				slog.Warn("antigravity: stall trajectory probe failed", "error", err)
			} else if traj != nil {
				stalled, nextTraj = traj.stalledWithoutTool(convID, turnStart, turnLast, prevTraj, logSig, time.Now())
			}
			if !stalled {
				s.stalledTraj = nextTraj
				timer.Reset(s.stallTimeout)
				s.mu.Unlock()
				return
			}
		}
	}
	s.stalled = true
	s.alive.Store(false)
	s.mu.Unlock()
	slog.Warn("antigravity: no stream progress, stopping stalled turn", "timeout", s.stallTimeout)
	s.cancelProcess()
}

func (s *streamSession) emit(ev core.Event) {
	select {
	case s.events <- ev:
	case <-s.ctx.Done():
	}
}

func (s *streamSession) finishTurnLocked() {
	if s.turnTimer != nil {
		s.turnTimer.Stop()
		s.turnTimer = nil
	}
	if s.stallTimer != nil {
		s.stallTimer.Stop()
		s.stallTimer = nil
	}
	s.activeTools = nil
	s.stalledTraj = trajStallState{}
	for _, path := range s.tempFiles {
		_ = os.Remove(path)
	}
	s.tempFiles = nil
	s.busy = false
}

func (s *streamSession) readStream(proc *exec.Cmd, stdout io.ReadCloser) {
	defer s.wg.Done()
	defer s.quota.close()
	defer s.cancelProcess()
	defer s.stdin.Close()
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	var protocolErr error
	for scanner.Scan() {
		var ev agyStreamEvent
		if err := json.Unmarshal(scanner.Bytes(), &ev); err != nil {
			protocolErr = fmt.Errorf("antigravity: invalid stream event: %w", err)
			s.cancelProcess()
			break
		}
		s.handleStreamEvent(ev)
	}
	if err := scanner.Err(); err != nil {
		protocolErr = fmt.Errorf("antigravity: read stream: %w", err)
		s.cancelProcess()
	}
	err := proc.Wait()
	s.mu.Lock()
	busy, stalled, unsolicitedErr := s.busy, s.stalled, s.unsolicitedErr
	s.alive.Store(false)
	s.finishTurnLocked()
	s.mu.Unlock()
	var exitErr error
	switch {
	case protocolErr != nil:
		exitErr = protocolErr
	case stalled:
		exitErr = fmt.Errorf("antigravity: no progress for %s, stopped the stuck turn; the next message resumes this conversation", s.stallTimeout)
	case unsolicitedErr != nil:
		exitErr = unsolicitedErr
	case err != nil || busy:
		exitErr = fmt.Errorf("antigravity: stream process stopped before conversation ended (pending=%t, exit=%v)", busy, err)
	}
	if exitErr != nil {
		s.resolveStartup(exitErr)
		s.emit(core.Event{Type: core.EventError, Error: exitErr})
	} else {
		s.resolveStartup(fmt.Errorf("antigravity: stream process exited before init"))
	}
}

// trackToolLocked surfaces agy tool steps as progress so a long autonomous
// turn is visible and keeps the engine's idle timer alive. Tool output is not
// forwarded: it may contain credentials and the final answer summarizes it.
// Returns the event to emit after the caller releases s.mu.
func (s *streamSession) trackToolLocked(ev agyStreamEvent) (core.Event, bool) {
	step := ev.Step
	if step.Type != "tool" || step.Index == nil {
		return core.Event{}, false
	}
	idx := *step.Index
	name := step.ToolName
	if name == "" {
		name = "tool"
	}
	if step.State == "ACTIVE" {
		if s.activeTools[idx] {
			return core.Event{}, false
		}
		if s.activeTools == nil {
			s.activeTools = make(map[int]bool)
		}
		s.activeTools[idx] = true
		params := step.ToolInfo.Parameters
		if params == nil {
			params = map[string]any{}
		}
		return core.Event{Type: core.EventToolUse, ToolName: name, ToolInput: formatAgyToolInput(params), ToolInputRaw: params, SessionID: s.CurrentSessionID()}, true
	}
	wasActive := s.activeTools[idx]
	delete(s.activeTools, idx)
	if wasActive {
		// Report completion (DONE → success) so progress cards can mark the
		// step 成功/失败 like other agents; the output itself stays private.
		ok := step.State == "DONE"
		return core.Event{Type: core.EventToolResult, ToolName: name, ToolStatus: strings.ToLower(step.State), ToolSuccess: &ok, SessionID: s.CurrentSessionID()}, true
	}
	return core.Event{}, false
}

func (s *streamSession) handleStreamEvent(ev agyStreamEvent) {
	if ev.ConversationID != "" {
		s.chatID.Store(ev.ConversationID)
	}
	var outgoing [2]core.Event
	n := 0
	sawInit := false
	var startupFailure error
	s.mu.Lock()
	s.touchLocked()
	switch ev.Event {
	case "init":
		outgoing[n] = core.Event{Type: core.EventText, SessionID: s.CurrentSessionID()}
		n++
		sawInit = true
	case "step_update":
		if s.busy {
			s.turn.observe(ev)
			if toolEv, ok := s.trackToolLocked(ev); ok {
				outgoing[n] = toolEv
				n++
			}
		}
		if s.busy && ev.Step.Type == "agent_response" && ev.Step.TextDelta != "" {
			if strings.TrimSpace(ev.Step.TextDelta) != "" {
				s.streamed = true
			}
			outgoing[n] = core.Event{Type: core.EventText, Content: ev.Step.TextDelta, SessionID: s.CurrentSessionID()}
			n++
		}
	case "result":
		if !s.busy {
			if ev.Result.Status != "SUCCESS" {
				startupFailure = streamIdleResultError(ev.Result.Status, ev.Result.Error)
				s.unsolicitedErr = startupFailure
			}
		} else {
			if ev.Result.ConversationID != "" {
				s.chatID.Store(ev.Result.ConversationID)
			}
			content := ev.Result.Response
			if s.streamed {
				content = "" // the result repeats the streamed answer
			}
			succeeded := ev.Result.Status == "SUCCESS"
			var failure error
			if !succeeded {
				succeeded, failure = s.verifyFailedTurn(ev)
				if succeeded {
					slog.Warn("antigravity: CLI reported failure but the native turn completed cleanly; treating as success", "turn_start", s.turn.start, "turn_end", s.turn.last)
				}
			}
			streamed := s.streamed
			s.finishTurnLocked()
			if !succeeded {
				event := core.Event{Type: core.EventError, Error: failure, Content: ev.Result.Response, SessionID: s.CurrentSessionID()}
				if reset, ok := quotaFailureOf(failure); ok {
					// The provider's own record says this turn was refused for a spent
					// quota: hand the engine the typed fact (reset time, upstream
					// status) instead of leaving it to guess from the error text.
					// Permanent: a re-send of the same turn gets the same refusal.
					event.Metadata = core.WithQuotaExhausted(nil, reset)
					event.ErrorKind = core.ErrorKindPermanent
					event.ErrorStatus = providerStatusTooManyRequests
				}
				outgoing[n] = event
				n++
			} else if !streamed && strings.TrimSpace(content) == "" {
				outgoing[n] = core.Event{Type: core.EventError, Error: core.ErrEmptyAgentResponse, SessionID: s.CurrentSessionID()}
				n++
			} else {
				outgoing[n] = core.Event{Type: core.EventResult, Content: content, SessionID: s.CurrentSessionID(), Done: true}
				n++
			}
		}
	}
	s.mu.Unlock()
	for i := 0; i < n; i++ {
		s.emit(outgoing[i])
	}
	if sawInit {
		s.resolveStartup(nil)
	} else if startupFailure != nil {
		s.resolveStartup(startupFailure)
	}
}
