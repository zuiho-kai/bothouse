package acp

import (
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/chenhg5/cc-connect/core"
)

// Mid-turn input over ACP (a DSH extension; ACP itself rejects a second session/prompt while one
// is in flight). The agent advertises agentCapabilities._meta[steerMetaKey] = true. A
// session/prompt that carries _meta[steerMetaKey] = true is folded into the running turn
// (consumed at its next model step, without interrupting the tool call in progress) and answered
// at once with _meta[steeredMetaKey] = true; its output streams through the prompt already in
// flight, which settles after the steered work too. With no prompt in flight the agent rejects it,
// so a steer request never starts a turn of its own.
const (
	steerMetaKey   = "dsh/steer"
	steeredMetaKey = "dsh/steered"
)

// steerReporter is implemented by *Agent; optional so test callbacks need not implement it.
type steerReporter interface{ reportSteerSupported(bool) }

var _ core.MidTurnSender = (*acpSession)(nil)

// SendMidTurn folds input into the prompt in flight. It never starts a turn: when the agent does
// not support steering or no prompt is running it returns an error, and the gate queues the
// message for the next turn instead.
func (s *acpSession) SendMidTurn(prompt string, messageID string, images []core.ImageAttachment, files []core.FileAttachment) error {
	if !s.Alive() {
		return fmt.Errorf("acp: session closed")
	}
	if !s.steerSupported.Load() {
		return fmt.Errorf("acp: agent does not accept mid-turn input")
	}
	if !s.promptInFlight.Load() {
		return fmt.Errorf("acp: no prompt in flight")
	}
	sid := s.currentACPSessionID()
	if sid == "" {
		return fmt.Errorf("acp: no agent session id")
	}
	// Unlike sendLocked, keep the private-output state (it belongs to the running turn).
	params := map[string]any{
		"sessionId": sid,
		"prompt":    s.promptBlocks(prompt, messageID, images, files),
		"_meta":     map[string]any{steerMetaKey: true},
	}
	res, lost, err := s.tr.callWithReceipt(s.ctx, "session/prompt", params, nil)
	if lost {
		return fmt.Errorf("acp: steer: %w: %w", core.ErrMidTurnUnconfirmed, err)
	}
	if err != nil {
		return fmt.Errorf("acp: steer: %w", err)
	}
	var out struct {
		Meta map[string]any `json:"_meta"`
	}
	decodeErr := json.Unmarshal(res, &out)
	steered, acknowledged := out.Meta[steeredMetaKey].(bool)
	if decodeErr != nil || !acknowledged {
		return fmt.Errorf("acp: steer: %w", core.ErrMidTurnUnconfirmed)
	}
	if !steered {
		return fmt.Errorf("acp: steer not acknowledged")
	}
	slog.Info("acp: steered into running prompt", "session_id", sid, "prompt_len", len(prompt), "images", len(images))
	return nil
}
