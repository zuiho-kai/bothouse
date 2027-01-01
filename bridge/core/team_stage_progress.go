package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type workspaceStages struct {
	Pending []stageFact `json:"pending,omitempty"`
	Sent    []stageFact `json:"sent,omitempty"`
	Last    time.Time   `json:"last,omitzero"`
}

func (fact stageFact) quiet() bool {
	return fact.Stage == MsgStageQueued || fact.Stage == MsgStageStalled
}

func (fact stageFact) supersedes(older stageFact) bool {
	switch fact.Stage {
	case MsgStageEffective:
		return older.Stage == MsgStageInstalled
	case MsgStageCounted, MsgStageIsolated:
		return older.Stage == MsgStageRegression || older.Stage == fact.Stage && fact.Count > older.Count
	case MsgStageIndependentPass:
		return older.Stage == MsgStageVerified
	}
	return false
}

func sameStageFact(a, b stageFact) bool {
	return a.Stage == b.Stage && a.Count == b.Count
}

func (stages *workspaceStages) add(facts []stageFact, now time.Time) bool {
	changed := false
	for _, fact := range facts {
		known := func(other stageFact) bool { return sameStageFact(other, fact) || other.supersedes(fact) }
		if slices.ContainsFunc(stages.Sent, known) || slices.ContainsFunc(stages.Pending, known) {
			for index := range stages.Pending {
				if sameStageFact(stages.Pending[index], fact) && stages.Pending[index].Text == "" && fact.Text != "" {
					stages.Pending[index].Text = fact.Text
					stages.Last = now
					changed = true
				}
			}
			continue
		}
		if fact.quiet() && (len(stages.Pending) != 0 || now.Sub(stages.Last) < stageQuietAfter) {
			continue
		}
		stages.Pending = slices.DeleteFunc(stages.Pending, func(previous stageFact) bool {
			return previous.quiet() || fact.supersedes(previous) || fact.Stage == MsgStageResumed && (previous.Stage == MsgStageAuthorization || previous.Stage == MsgStageConnection)
		})
		stages.Pending = append(stages.Pending, fact)
		stages.Last = now
		changed = true
	}
	return changed
}

func (fact stageFact) message(engine *Engine) string {
	fixed := engine.i18n.T(fact.Stage)
	if fact.Count > 0 {
		fixed = engine.i18n.Tf(fact.Stage, fact.Count)
	}
	if fact.Text != "" {
		return resultSentence(fact.Text)
	}
	return fixed
}

func (stages workspaceStages) message(engine *Engine) string {
	var pieces []string
	seenResults := map[string]bool{}
	var next MsgKey
	for _, fact := range stages.Pending {
		duplicateResult := fact.Text != "" && seenResults[fact.Text]
		if fact.Text != "" {
			seenResults[fact.Text] = true
		}
		if !duplicateResult {
			if piece := fact.message(engine); piece != "" {
				pieces = append(pieces, piece)
			}
		}
		switch fact.Stage {
		case MsgStageMerged, MsgStageInstalled, MsgStageEffective, MsgStageRegression, MsgStageCounted, MsgStageIsolated, MsgStageVerified, MsgStageIndependentPass, MsgStageCompared, MsgStageReproduced:
			next = MsgStageNeedReturn
		default:
			next = ""
		}
	}
	if next != "" {
		has := func(stage MsgKey) bool {
			matches := func(fact stageFact) bool { return fact.Stage == stage }
			return slices.ContainsFunc(stages.Sent, matches) || slices.ContainsFunc(stages.Pending, matches)
		}
		switch {
		case has(MsgStageVerified) || has(MsgStageIndependentPass):
		case has(MsgStageEffective) || has(MsgStageRegression) || has(MsgStageCounted) || has(MsgStageIsolated) || has(MsgStageReproduced):
			next = MsgStageNeedCheck
		case has(MsgStageMerged) || has(MsgStageInstalled):
			next = MsgStageNeedEffect
		}
		pieces = append(pieces, engine.i18n.T(next))
	}
	return joinResultPieces(pieces)
}

func queueWorkspaceFacts(engine *Engine, platform Platform, workspace string, handoff TeamHandoff, facts []stageFact, now time.Time) {
	if handoff.Board <= 0 || handoff.At.IsZero() || !teamHandoffOpen(handoff) || !engine.progressOn.Load() {
		return
	}
	event := stageEvent{engine: engine, platform: platform, board: handoff.Board, workspace: workspace, claim: teamHandoffID(handoff)}
	if len(facts) != 0 {
		pending := false
		ok, err := newHandoffWatch(engine).updateHandoff(workspace, handoff, func(current *TeamHandoff) {
			stages := workspaceStages{Last: current.At}
			if current.Stages != nil {
				stages = *current.Stages
				stages.Pending = slices.Clone(stages.Pending)
			}
			if stages.add(facts, now) {
				current.Stages = &stages
			}
			pending = len(stages.Pending) != 0
		})
		if err != nil {
			slog.Error("stage: cannot persist workspace facts", "board", handoff.Board, "error", err)
			return
		}
		if !ok || !pending {
			return
		}
	}
	if platform == nil {
		slog.Warn("stage: platform unavailable; facts pending", "board", handoff.Board)
		return
	}
	event.queue(handoff.Chat)
}

func (event stageEvent) blocked(handoff TeamHandoff) bool {
	watch := newHandoffWatch(event.engine)
	if event.facts[0].Stage == MsgStageQueued {
		held, queued := watch.heldBehindPeer(event.workspace)
		return queued && !held.Before(handoff.At) && time.Since(held) >= peerHeldAfter && !watch.peerActiveSince(event.workspace, held)
	}
	for _, engine := range watch.engines() {
		if run := engine.watchBackgroundRun(event.workspace); run != "" {
			dir := filepath.Join(engine.backgroundRunsDir(), run)
			started, err := os.Stat(filepath.Join(dir, "cmd"))
			if err != nil {
				slog.Warn("stage: cannot date background work", "board", event.board, "error", err)
				return false
			}
			_, stuck := backgroundRunNews(dir, run, time.Now())
			return !started.ModTime().Before(handoff.At) && stuck != ""
		}
	}
	return false
}

func (event stageEvent) settle(handoff TeamHandoff, received bool) bool {
	hasRemaining := false
	_, err := newHandoffWatch(event.engine).updateHandoff(event.workspace, handoff, func(current *TeamHandoff) {
		stages := *current.Stages
		stages.Pending = slices.DeleteFunc(slices.Clone(stages.Pending), func(fact stageFact) bool {
			return slices.ContainsFunc(event.facts, func(delivered stageFact) bool {
				return sameStageFact(delivered, fact) && (fact.Text == "" || delivered.Text == fact.Text)
			})
		})
		if received {
			stages.Sent = append(slices.Clone(stages.Sent), event.facts...)
			current.QuietSent = slices.ContainsFunc(event.facts, stageFact.quiet)
			hasRemaining = len(stages.Pending) > 0
		}
		current.Stages = &stages
	})
	if err != nil {
		slog.Error("stage: cannot save channel receipt", "board", event.board, "error", err)
		return false
	}
	return hasRemaining
}

type stageChunk struct {
	lines  []string
	keys   []string
	events []stageEvent
}

// packStageChunks groups stage lines into chunks that each fit one channel message when the
// platform implements TaskTextSender. An event whose own line exceeds one message stays in its
// own single-event chunk so its delivery key remains stable across partial retries.
func packStageChunks(platform Platform, lines, keys []string, events []stageEvent) []stageChunk {
	sender, supported := platform.(TaskTextSender)
	if !supported || len(events) <= 1 {
		return []stageChunk{{lines: lines, keys: keys, events: events}}
	}
	var chunks []stageChunk
	var cur stageChunk
	for i := range events {
		isolated := events[i].sentParts > 0 || len(sender.PrepareTaskText(lines[i])) > 1
		if len(cur.lines) > 0 {
			if !isolated {
				candidate := strings.Join(append(slices.Clone(cur.lines), lines[i]), "\n")
				if len(sender.PrepareTaskText(candidate)) <= 1 {
					cur.lines = append(cur.lines, lines[i])
					cur.keys = append(cur.keys, keys[i])
					cur.events = append(cur.events, events[i])
					continue
				}
			}
			chunks = append(chunks, cur)
			cur = stageChunk{}
		}
		cur.lines = append(cur.lines, lines[i])
		cur.keys = append(cur.keys, keys[i])
		cur.events = append(cur.events, events[i])
		if isolated {
			chunks = append(chunks, cur)
			cur = stageChunk{}
		}
	}
	if len(cur.lines) > 0 {
		chunks = append(chunks, cur)
	}
	return chunks
}

func (event stageEvent) deliver(chat, key, text string) error {
	_, err := event.deliverParts(chat, key, text, 0)
	return err
}

func (event stageEvent) deliverParts(chat, key, text string, startPart int) (int, error) {
	sender, supported := event.platform.(TaskTextSender)
	if !supported {
		return 0, newHandoffWatch(event.engine).send(event.platform, chat, text)
	}
	parts := sender.PrepareTaskText(text)
	if len(parts) == 0 {
		return 0, errors.New("empty stage batch")
	}
	if startPart < 0 {
		startPart = 0
	}
	ctx, cancel := context.WithTimeout(event.engine.ctx, 30*time.Second)
	defer cancel()
	sent := startPart
	for i := startPart; i < len(parts); i++ {
		partKey := key
		if len(parts) > 1 {
			partKey = fmt.Sprintf("%s:p%d", key, i)
		}
		receipt, err := sender.SendTaskTextPart(ctx, chat, partKey, parts[i])
		if err != nil {
			return sent, err
		}
		if strings.TrimSpace(receipt) == "" {
			return sent, errors.New("missing stage receipt from original channel")
		}
		sent = i + 1
	}
	return sent, nil
}
