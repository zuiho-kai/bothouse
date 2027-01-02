package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

// agy 1.4.0 can copy an earlier errorMessage into a later successful result.
// Bind the stream's current user-input boundary to a fresh authenticated native
// trajectory before correcting that specific defect. Text alone is not proof.
type streamTurnEvidence struct {
	conversationID string
	start, last    int
	seen, invalid  bool
	failed         bool
	finalResponse  bool
}

func (t *streamTurnEvidence) observe(ev agyStreamEvent) {
	s := ev.Step
	if s.Index == nil || *s.Index < 0 || s.ConversationID == "" {
		t.invalid = true
		return
	}
	if !t.seen {
		if s.Type != "user_input" || s.State != "DONE" {
			t.invalid = true
			return
		}
		t.seen, t.start, t.conversationID = true, *s.Index, s.ConversationID
	}
	// A PreInvocation inbox hook adds user_input inside this Send, not a new
	// bridge turn. Keep the original boundary so earlier failures remain visible.
	if s.ConversationID != t.conversationID || *s.Index < t.start || *s.Index < t.last {
		t.invalid = true
	}
	if s.State == "ERROR" {
		t.failed = true
	} else if s.State != "ACTIVE" && s.State != "DONE" {
		t.invalid = true
	}
	if s.Type == "error_message" {
		t.failed = true
	}
	t.last = *s.Index
	t.finalResponse = s.Type == "agent_response" && s.State == "DONE"
}

type nativeTrajectoryStep struct {
	Type     string          `json:"type"`
	Status   string          `json:"status"`
	Error    json.RawMessage `json:"error"`
	Metadata struct {
		CreatedAt string `json:"createdAt"`
		StartedAt string `json:"startedAt"`
		ToolCall  struct {
			Name          string `json:"name"`
			ArgumentsJSON string `json:"argumentsJson"`
		} `json:"toolCall"`
	} `json:"metadata"`
	TaskDetails *struct {
		LogURI              string `json:"logUri"`
		MovedToBackgroundAt string `json:"movedToBackgroundAt"`
	} `json:"taskDetails"`
	RunCommand struct {
		CommandLine string `json:"commandLine"`
		Cwd         string `json:"cwd"`
		ShellName   string `json:"shellName"`
		ExitCode    *int   `json:"exitCode"`
	} `json:"runCommand"`
	ErrorMessage *struct {
		Error nativeErrorRecord `json:"error"`
	} `json:"errorMessage"`
	PlannerResponse struct {
		Response         string `json:"response"`
		ModifiedResponse string `json:"modifiedResponse"`
		StopReason       string `json:"stopReason"`
	} `json:"plannerResponse"`
}

type nativeTrajectory struct {
	Status        string `json:"status"`
	NumTotalSteps int    `json:"numTotalSteps"`
	Trajectory    struct {
		CascadeID string                 `json:"cascadeId"`
		Steps     []nativeTrajectoryStep `json:"steps"`
	} `json:"trajectory"`
}

// trajStallState tracks content-free native trajectory progress between
// stall probes when stream-json output is head-of-line blocked behind a
// backgrounded step.
type trajStallState struct {
	status     string
	steps      int
	lastStatus string
	logSig     string
}

func (s *streamSession) verifyFailedTurn(ev agyStreamEvent) (bool, error) {
	t, r := s.turn, ev.Result
	// Provider errors can contain credentials or full tool output. Never use
	// them (or the answer) as a diagnostic. Classify only proven native facts.
	status := r.Status
	switch status {
	case "ERROR", "CANCELLED", "CANCELED":
	default:
		status = "UNKNOWN"
	}
	failure := fmt.Errorf("antigravity: stream turn failed (%s)", status)
	var reset string
	var quotaRefused bool
	reject := func(reason string) (bool, error) {
		// Reason codes only: no provider error, response, trajectory or credentials.
		slog.Info("antigravity: retaining CLI failure", "reason", reason, "turn_start", t.start, "turn_end", t.last)
		if quotaRefused {
			// The text stays exactly as before; the typed fact (reset time) is
			// what lets the engine word the notice and cool the provider down.
			return false, &quotaFailure{base: failure, reset: reset}
		}
		return false, failure
	}
	switch {
	case r.Status != "ERROR":
		return reject("status-" + strings.ToLower(status))
	case strings.TrimSpace(r.Response) == "":
		// A provider refusal reaches the CLI as "run ended with error and no
		// response" and agy's result line carries no reason: the three quota
		// failures of 2026-11-17 17:53-17:56 all ended that way. The native
		// record is the only place the typed refusal exists, so read it before
		// settling for the generic text. A short bounded probe: this runs beside
		// a failure that is already known, not a verification that may wait.
		var read bool
		reset, quotaRefused, read = s.quotaRefusal(t, r.ConversationID)
		if !read {
			// agy 1.5.28 prints the result line and exits right after a refusal,
			// so the native record is gone before it can be read. The result's
			// own error field is then the only record left; only its countdown
			// is taken.
			if d, ok := core.QuotaCoolingDuration(r.Error); ok {
				reset, quotaRefused = d.String(), true
			}
		}
		return reject("empty-response")
	case s.quota == nil:
		return reject("no-native-session")
	case !t.seen:
		return reject("turn-not-seen")
	case t.invalid:
		return reject("turn-invalid")
	case !t.finalResponse:
		return reject("no-final-response")
	case t.conversationID != r.ConversationID || t.conversationID != s.CurrentSessionID():
		return reject("conversation-mismatch")
	}
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	trajectory, err := s.settledTrajectory(ctx, t)
	if err != nil {
		// Native transport errors are deliberately content-free. Never log the
		// provider error, trajectory, response, credentials or reasoning here.
		slog.Warn("antigravity: cannot verify current turn; retaining CLI failure", "error", err)
		return false, failure
	}
	// A refusal can also arrive with an answer attached; the same typed record
	// still proves why the turn ended.
	reset, quotaRefused = trajectory.quotaReset(t)
	// agy can report ERROR for a turn whose every native step completed (it
	// copies an older errorMessage, or fails after the final answer). The
	// trajectory, not the CLI status, decides: a clean turn is a success.
	reason := "stream-step-failed" // the stream itself saw a step fail in this turn
	if !t.failed {
		reason = trajectory.currentTurnRejection(t, r.Response)
	}
	if reason == "" {
		return true, nil
	}
	if outcomes := trajectory.commandOutcomes(t, r.Response); outcomes.count > 0 {
		// A command diagnostic and a proven quota refusal are independent facts.
		failure = outcomes.failure(status)
		outcomes.log(t)
		return reject(reason)
	}
	if trajectory.currentTurnEnvelopeRejection(t, r.Response) == "" {
		for i := t.start; i <= t.last; i++ {
			step := trajectory.Trajectory.Steps[i]
			if step.Type == "CORTEX_STEP_TYPE_PLANNER_RESPONSE" && step.PlannerResponse.StopReason == "STOP_REASON_CLIENT_STREAM_ERROR" {
				// Native enum only: never expose provider text or infer recovery
				// from a later answer. This is still a failed turn.
				failure = fmt.Errorf("antigravity: stream turn failed (%s; stream_step=%d kind=upstream-stream-interrupted)", status, i)
				return reject(reason)
			}
		}
	}
	if trajectory.confirmsCompletedTaskStop(t, r.Response) {
		return false, fmt.Errorf("antigravity: manage_task: %w", core.ErrTaskAlreadyCompleted)
	}
	return reject(reason)
}

// settledTrajectory re-reads the native trajectory while agy is still writing
// the turn (status not idle yet, or the final step not recorded), so a check
// racing the CLI's own bookkeeping does not keep a false failure.
func (s *streamSession) settledTrajectory(ctx context.Context, t streamTurnEvidence) (*nativeTrajectory, error) {
	const attempts, gap = 4, 750 * time.Millisecond
	var trajectory *nativeTrajectory
	var err error
	for i := 0; i < attempts; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return trajectory, nil
			case <-time.After(gap):
			}
		}
		trajectory, err = s.quota.trajectory(ctx, t.conversationID)
		if err != nil {
			return nil, err
		}
		if trajectory.settled(t) {
			break
		}
	}
	return trajectory, nil
}

func (n *nativeTrajectory) settled(t streamTurnEvidence) bool {
	return n.Status == "CASCADE_RUN_STATUS_IDLE" && n.NumTotalSteps == len(n.Trajectory.Steps) && len(n.Trajectory.Steps) > t.last
}

func (s nativeTrajectoryStep) isDaemonTask() bool {
	if s.Metadata.ToolCall.ArgumentsJSON == "" {
		return false
	}
	var args struct {
		IsDaemon bool `json:"IsDaemon"`
	}
	return json.Unmarshal([]byte(s.Metadata.ToolCall.ArgumentsJSON), &args) == nil && args.IsDaemon
}

func (s nativeTrajectoryStep) hasUnexpiredSchedule(now time.Time) bool {
	if s.Metadata.ToolCall.Name != "schedule" || s.Metadata.ToolCall.ArgumentsJSON == "" {
		return false
	}
	var args struct {
		DurationSeconds int  `json:"DurationSeconds"`
		IsDaemon        bool `json:"IsDaemon"`
	}
	if json.Unmarshal([]byte(s.Metadata.ToolCall.ArgumentsJSON), &args) != nil || args.IsDaemon || args.DurationSeconds <= 0 {
		return false
	}
	movedAt := ""
	if s.TaskDetails != nil {
		movedAt = s.TaskDetails.MovedToBackgroundAt
	}
	for _, raw := range []string{s.Metadata.StartedAt, movedAt, s.Metadata.CreatedAt} {
		if raw == "" {
			continue
		}
		if started, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			return now.Before(started.Add(time.Duration(args.DurationSeconds) * time.Second))
		}
	}
	return false
}

func fileURIToPath(rawURI string) (string, bool) {
	u, err := url.Parse(rawURI)
	if err != nil || !strings.EqualFold(u.Scheme, "file") {
		return "", false
	}
	if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
		return "", false
	}
	p := u.Path
	if p == "" {
		return "", false
	}
	if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	return filepath.FromSlash(p), true
}

// runningTaskLogSignature returns a content-free size/mtime fingerprint of
// local task logs referenced by running non-daemon steps while the cascade is
// idle awaiting reactive wakeup. Callers should run this outside s.mu.
func (n *nativeTrajectory) runningTaskLogSignature(turnStart int) string {
	if n == nil || n.Status != "CASCADE_RUN_STATUS_IDLE" || turnStart < 0 || turnStart >= len(n.Trajectory.Steps) {
		return ""
	}
	var b strings.Builder
	for i := turnStart; i < len(n.Trajectory.Steps); i++ {
		step := n.Trajectory.Steps[i]
		if step.Status != "CORTEX_STEP_STATUS_RUNNING" || step.isDaemonTask() {
			continue
		}
		if step.TaskDetails == nil || step.TaskDetails.LogURI == "" {
			continue
		}
		path, ok := fileURIToPath(step.TaskDetails.LogURI)
		if !ok {
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		fmt.Fprintf(&b, "%d:%d:%d;", i, info.Size(), info.ModTime().UnixNano())
	}
	return b.String()
}

// stalledBehindTool reports whether a silent stream with an open tool step is
// wedged in agy's stream-json output (for example, head-of-line blocked on a
// backgrounded run_command after the cascade stalled or finished without
// emitting a result). When the cascade is idle waiting for an active
// background task's reactive wakeup, step growth, running task log growth, or
// an unexpired finite schedule timer counts as live progress; an idle cascade
// with no running non-daemon steps stops immediately, and a silent stagnant
// background task stops after a full unchanged interval.
func (n *nativeTrajectory) stalledBehindTool(conversationID string, turnStart, maxActiveToolIdx int, prev trajStallState, logSig string, now time.Time) (bool, trajStallState) {
	steps := n.Trajectory.Steps
	if n.Trajectory.CascadeID != conversationID || n.NumTotalSteps != len(steps) || len(steps) == 0 || turnStart < 0 || turnStart >= len(steps) {
		return false, trajStallState{}
	}
	last := steps[len(steps)-1]
	if n.Status == "CASCADE_RUN_STATUS_IDLE" {
		hasRunningTask := false
		for _, step := range steps[turnStart:] {
			if step.Status != "CORTEX_STEP_STATUS_RUNNING" || step.isDaemonTask() {
				continue
			}
			if step.hasUnexpiredSchedule(now) {
				return false, trajStallState{}
			}
			hasRunningTask = true
		}
		cur := trajStallState{
			status:     n.Status,
			steps:      len(steps),
			lastStatus: last.Status,
			logSig:     logSig,
		}
		if !hasRunningTask {
			return true, cur
		}
		if prev.steps > 0 && cur == prev {
			return true, cur
		}
		return false, cur
	}
	if n.Status != "CASCADE_RUN_STATUS_RUNNING" || len(steps) <= maxActiveToolIdx+1 {
		return false, trajStallState{}
	}
	if last.Status == "CORTEX_STEP_STATUS_RUNNING" && last.Type != "CORTEX_STEP_TYPE_PLANNER_RESPONSE" {
		return false, trajStallState{}
	}
	cur := trajStallState{
		status:     n.Status,
		steps:      len(steps),
		lastStatus: last.Status,
	}
	if prev.steps > 0 && cur == prev {
		return true, cur
	}
	return false, cur
}

// stalledWithoutTool checks native trajectory progress when stream-json went
// silent with no tracked activeTools (for example, background steps or
// scheduled timers that never emitted a stream tool event). Unlike
// stalledBehindTool, it requires positive native evidence of progress or an
// active non-planner/scheduled step so genuinely hung planner turns still stop
// promptly on the first stall interval.
func (n *nativeTrajectory) stalledWithoutTool(conversationID string, turnStart, turnLast int, prev trajStallState, logSig string, now time.Time) (bool, trajStallState) {
	steps := n.Trajectory.Steps
	if n.Trajectory.CascadeID != conversationID || n.NumTotalSteps != len(steps) || len(steps) == 0 || turnStart < 0 || turnStart >= len(steps) {
		return true, trajStallState{}
	}
	last := steps[len(steps)-1]
	if n.Status == "CASCADE_RUN_STATUS_IDLE" {
		hasRunningTask := false
		for _, step := range steps[turnStart:] {
			if step.Status != "CORTEX_STEP_STATUS_RUNNING" || step.isDaemonTask() {
				continue
			}
			if step.hasUnexpiredSchedule(now) {
				return false, trajStallState{}
			}
			hasRunningTask = true
		}
		cur := trajStallState{
			status:     n.Status,
			steps:      len(steps),
			lastStatus: last.Status,
			logSig:     logSig,
		}
		if !hasRunningTask {
			return true, cur
		}
		if prev.steps > 0 && cur == prev {
			return true, cur
		}
		return false, cur
	}
	if n.Status != "CASCADE_RUN_STATUS_RUNNING" {
		return true, trajStallState{}
	}
	if last.Status == "CORTEX_STEP_STATUS_RUNNING" && last.Type != "CORTEX_STEP_TYPE_PLANNER_RESPONSE" {
		return false, trajStallState{}
	}
	if len(steps) <= turnLast+1 {
		return true, trajStallState{}
	}
	cur := trajStallState{
		status:     n.Status,
		steps:      len(steps),
		lastStatus: last.Status,
	}
	if prev.steps > 0 && cur == prev {
		return true, cur
	}
	return false, cur
}

// currentTurnRejection returns "" when the native record proves the current
// turn completed cleanly and produced exactly this response; otherwise a
// content-free reason code.
func (n *nativeTrajectory) currentTurnRejection(t streamTurnEvidence, response string) string {
	if reason := n.currentTurnEnvelopeRejection(t, response); reason != "" {
		return reason
	}
	for _, step := range n.Trajectory.Steps[t.start:] {
		switch {
		case step.Type == "":
			return "trajectory-unexpected-step"
		case step.Type == "CORTEX_STEP_TYPE_ERROR_MESSAGE" || step.ErrorMessage != nil:
			return "trajectory-error-step"
		case step.Status != "CORTEX_STEP_STATUS_DONE" || (len(step.Error) > 0 && string(step.Error) != "null"):
			return "trajectory-step-not-done"
		case step.RunCommand.ExitCode != nil && *step.RunCommand.ExitCode != 0:
			// DONE means the command exited, not that it succeeded.
			return "trajectory-command-failed"
		case step.Type == "CORTEX_STEP_TYPE_PLANNER_RESPONSE" && step.PlannerResponse.StopReason == "STOP_REASON_CLIENT_STREAM_ERROR":
			return "trajectory-stream-interrupted"
		}
	}
	return ""
}

// Identity, completeness and answer binding must pass before attributing any
// command diagnostic to this turn, even when an earlier command failed.
func (n *nativeTrajectory) currentTurnEnvelopeRejection(t streamTurnEvidence, response string) string {
	steps := n.Trajectory.Steps
	switch {
	case n.Status != "CASCADE_RUN_STATUS_IDLE":
		return "trajectory-not-idle"
	case n.Trajectory.CascadeID != t.conversationID:
		return "trajectory-wrong-conversation"
	case n.NumTotalSteps != len(steps):
		return "trajectory-truncated"
	case t.start < 1 || t.last <= t.start || t.last != len(steps)-1:
		return "trajectory-turn-bounds"
	case steps[t.start].Type != "CORTEX_STEP_TYPE_USER_INPUT":
		return "trajectory-boundary"
	}
	last := steps[t.last]
	if last.Type != "CORTEX_STEP_TYPE_PLANNER_RESPONSE" || last.Status != "CORTEX_STEP_STATUS_DONE" ||
		(len(last.Error) > 0 && string(last.Error) != "null") || last.PlannerResponse.StopReason != "STOP_REASON_STOP_PATTERN" {
		return "trajectory-no-final-answer"
	}
	// The CLI result adds a trailing newline to the native response. Compare
	// only surrounding whitespace; do not normalize or infer semantic equality.
	response = strings.TrimSpace(response)
	if response == "" || (response != strings.TrimSpace(last.PlannerResponse.Response) && response != strings.TrimSpace(last.PlannerResponse.ModifiedResponse)) {
		return "trajectory-response-mismatch"
	}
	return ""
}

// Long conversations exceed 8 MiB as JSON (seen at ~370 steps), which made
// every current-turn verification fail and kept historical-error false ERRORs.
const nativeTrajectoryLimit = 64 << 20

func (q *nativeQuota) trajectory(ctx context.Context, conversationID string) (*nativeTrajectory, error) {
	if err := q.lock(ctx); err != nil {
		return nil, fmt.Errorf("antigravity: waiting for native trajectory: %w", err)
	}
	defer q.mu.Unlock()
	if q.closed || q.pid <= 0 {
		return nil, errors.New("antigravity: native CLI session unavailable")
	}
	addresses, err := q.addresses(ctx)
	if err != nil {
		return nil, err
	}
	body, _ := json.Marshal(map[string]string{"cascadeId": conversationID})
	for _, address := range addresses {
		raw, err := fetchNativeRPC(ctx, address, q.csrf, "GetCascadeTrajectory", body, nativeTrajectoryLimit)
		if err != nil {
			continue
		}
		var trajectory nativeTrajectory
		if json.Unmarshal(raw, &trajectory) != nil {
			return nil, errors.New("antigravity: invalid native trajectory response")
		}
		q.address = address
		return &trajectory, nil
	}
	return nil, errors.New("antigravity: native trajectory query failed")
}
