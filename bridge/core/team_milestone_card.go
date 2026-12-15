package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

const milestoneStallAfter = 3 * teamTaskBoardStuckAfter

type MilestoneConfirm func(channel, message, user string, id int, version int64) bool

type milestonePoster interface {
	SetMilestoneConfirm(MilestoneConfirm)
	UpsertMilestoneCard(ctx context.Context, channel, message, marker, title, body, label, action string) (string, error)
	PinChannelBoard(ctx context.Context, channel, message string) error
	TaskTextSender
}

type milestoneCardState struct {
	Chat     string
	Message  string
	Digest   string
	Pinned   bool
	Version  int64
	ResumeAt int64
	Paused   bool
	Alerted  int64
	Closed   bool
}

func milestoneStatePath(dir string) string { return filepath.Join(dir, "milestone-cards.json") }

func readMilestoneCards(dir string) (map[int]milestoneCardState, error) {
	states := map[int]milestoneCardState{}
	raw, err := os.ReadFile(milestoneStatePath(dir))
	if errors.Is(err, os.ErrNotExist) {
		return states, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &states); err != nil || states == nil {
		return nil, errors.New("invalid milestone card state")
	}
	return states, nil
}

func hasMilestoneCard(dir string, goal *teamTaskBoardItem, chat string) bool {
	if goal == nil || goal.Milestones == nil || goal.Chat != chat {
		return false
	}
	states, err := readMilestoneCards(dir)
	state := states[goal.ID]
	return err == nil && state.Chat == chat && state.Pinned && state.Message != "" && state.Version == goal.Milestones.Version && !state.Closed
}

func confirmMilestones(engine *Engine, platform Platform) MilestoneConfirm {
	return func(channel, message, user string, id int, version int64) bool {
		chat := platform.Name() + ":" + channel
		dir := taskBoardDir(engine)
		states, err := readMilestoneCards(dir)
		state := states[id]
		if err != nil || ProcessRetiring() || !engine.isTeamLead() || engine.isChatDenied(chat, nil) || state.Chat != chat || message == "" || state.Message != message || state.Version != version || user == "" || !state.Pinned {
			return false
		}
		_, owner := engine.ownerUserForSession(chat)
		err = editMilestones(dir, id, func(goal *teamTaskBoardItem) error {
			plan := goal.Milestones
			if goal.Assigner != nil {
				owner = askUser(platform, goal, owner)
			}
			if user != owner || goal.Chat != chat || plan.Version != version || plan.ConfirmedBy != "" || len(plan.Items) < 3 || len(plan.Items) > 6 {
				return errors.New("invalid milestone confirmation")
			}
			plan.ConfirmedBy, plan.ProgressAt, plan.Achieved = user, time.Now().UnixNano(), plan.count()
			return nil
		})
		return err == nil
	}
}

func (state *milestoneCardState) stall(plan *milestonePlan, paused bool, now time.Time) int64 {
	if state.Paused && !paused {
		state.ResumeAt = now.UnixNano()
	}
	state.Paused = paused
	since := max(plan.ProgressAt, state.ResumeAt)
	if since == 0 && plan.ConfirmedBy == "" {
		since = plan.Version
	}
	if paused || plan.Achieved == len(plan.Items) || since <= 0 || now.Sub(time.Unix(0, since)) < milestoneStallAfter {
		return 0
	}
	return since
}

func milestoneText(text string, limit int) string {
	return quietText(truncateRunes(strings.Join(strings.Fields(text), " "), limit))
}

func milestoneDetails(goal teamTaskBoardItem, items []teamTaskBoardItem, state *milestoneCardState, lang *I18n, now time.Time) (title, body, alert string, episode int64) {
	words := strings.Split(lang.T(MsgGoalCardLabels), "|")
	plan := goal.Milestones
	active := map[string]bool{}
	names := []string{}
	blocked, steps := 0, 0
	reason := goal.PauseWhy
	next := firstNonEmpty(plan.Remaining, goal.Next)
	for _, step := range items {
		if step.Probe || step.Chat != goal.Chat || !slices.Contains(goal.GoalSteps, step.ID) || step.DoneAt != "" {
			continue
		}
		steps++
		if goalBlocked(&step) {
			blocked++
			reason = firstNonEmpty(reason, step.PauseWhy, step.Short)
		} else if !step.ReturnedAt.IsZero() {
			names = append(names, words[15]+" · "+milestoneText(step.Short, 32))
		} else if step.WS != "" && step.wsActive && !step.StepPending && !active[step.WS] {
			active[step.WS] = true
			reason = firstNonEmpty(reason, step.wsStuckWhy)
			names = append(names, milestoneText(firstNonEmpty(step.Short, fmt.Sprintf("#%d", step.ID)), 32))
		}
	}
	paused := goalBlocked(&goal) || steps > 0 && blocked == steps
	episode = state.stall(plan, paused, now)
	status := words[1]
	switch {
	case goal.DoneAt != "":
		status = words[5]
	case paused:
		status = words[2]
	case plan.Achieved == len(plan.Items):
		status = words[4]
	case episode != 0:
		status = words[3]
		reason = firstNonEmpty(reason, plan.Remaining, words[16])
	}
	title = fmt.Sprintf("%s #%d · %s · %s", words[18], goal.ID, milestoneText(goal.Short, 45), status)
	var text strings.Builder
	fmt.Fprintln(&text, milestoneText(strings.TrimPrefix(goal.What, "长程目标："), 500))
	auto := strings.Split(lang.T(MsgGoalAuto), "|")
	if plan.ConfirmedBy == "" {
		fmt.Fprintf(&text, "**%s** · %s %d %s\n", auto[0], words[11], len(plan.Items)-plan.count(), words[17])
	}
	if plan.ConfirmedBy != "" {
		fmt.Fprintf(&text, "**%s%s %d/%d** · %s %d %s\n", strings.Repeat("▰", plan.Achieved), strings.Repeat("▱", len(plan.Items)-plan.Achieved), plan.Achieved, len(plan.Items), words[11], len(plan.Items)-plan.Achieved, words[17])
	}
	for _, item := range plan.Items {
		mark := "○"
		if plan.ConfirmedBy == "" && strings.TrimSpace(item.Evidence) == "" {
			fmt.Fprintf(&text, "○ %s · %s\n", milestoneText(item.Name, 60), auto[1])
			if next == "" {
				next = words[14] + " · " + item.Name
			}
			continue
		}
		if item.met() {
			mark = "✓"
		} else if next == "" && !item.met() {
			next = words[14] + " · " + item.Name
		}
		value := func(number float64) string {
			if item.Op == "bool" {
				if number == 1 {
					return words[12]
				}
				return words[13]
			}
			return strconv.FormatFloat(number, 'g', -1, 64)
		}
		op := map[string]string{"gte": "≥", "lte": "≤", "bool": "="}[item.Op]
		fmt.Fprintf(&text, "%s %s · %s → %s %s\n", mark, milestoneText(item.Name, 60), value(item.Current), op, value(item.Target))
	}
	if goal.DoneAt != "" {
		reason, next = "", ""
	}
	next = milestoneText(firstNonEmpty(next, words[10]), 120)
	reason = milestoneText(firstNonEmpty(reason, words[10]), 120)
	fmt.Fprintf(&text, "%s %d · %s %s\n%s · %s\n%s · %s", words[6], len(active), words[7], firstNonEmpty(milestoneText(strings.Join(names, "、"), 160), words[10]), words[8], reason, words[9], next)
	if episode != 0 {
		mention := ""
		if plan.ConfirmedBy != "" {
			mention = "<@" + plan.ConfirmedBy + ">"
		}
		alert = lang.Tf(MsgGoalStalled, mention, milestoneText(goal.Short, 45), reason, next)
	}
	return title, text.String(), alert, episode
}

func syncMilestoneCards(engine *Engine, items []teamTaskBoardItem, now time.Time) {
	dir := engine.team.dir
	states, err := readMilestoneCards(dir)
	if err != nil {
		slog.Warn("read milestone cards", "error", err)
		return
	}
	goals := map[int]teamTaskBoardItem{}
	for _, item := range items {
		if item.Goal && item.Milestones != nil && !item.Probe {
			goals[item.ID] = item
		}
	}
	for id, state := range states {
		if _, ok := goals[id]; !ok && !state.Closed {
			for _, done := range readTeamTaskBoardFile(dir, team.TaskBoardDoneFile) {
				if saved, exists := states[done.ID]; exists && !saved.Closed && done.Milestones != nil && done.DoneAt != "" {
					goals[done.ID] = done
				}
			}
			break
		}
	}
	if len(goals) == 0 {
		return
	}
	platform := engine.platformForName("discord")
	poster, ok := platform.(milestonePoster)
	if !ok {
		return
	}
	poster.SetMilestoneConfirm(confirmMilestones(engine, platform))
	for id, goal := range goals {
		channel, ok := strings.CutPrefix(goal.Chat, "discord:")
		if !ok || channel == "" || engine.isChatDenied(goal.Chat, nil) || engine.teamBoardKindOf(goal.Chat) != teamBoardSummary || ProcessRetiring() || !engine.isTeamLead() {
			continue
		}
		state := states[id]
		if state.Chat != goal.Chat {
			state = milestoneCardState{Chat: goal.Chat}
		}
		ctx, cancel := context.WithTimeout(engine.ctx, 12*time.Second)
		err := syncMilestoneCard(ctx, poster, engine, channel, goal, items, &state, now)
		cancel()
		if err != nil {
			slog.Warn("sync milestone card", "goal", id, "error", err)
		}
		if state == states[id] {
			continue
		}
		states[id] = state
		raw, err := json.Marshal(states)
		if err == nil {
			err = AtomicWriteFile(milestoneStatePath(dir), raw, 0600)
		}
		if err != nil {
			slog.Error("save milestone cards", "error", err)
			return
		}
	}
}

func syncMilestoneCard(ctx context.Context, poster milestonePoster, engine *Engine, channel string, goal teamTaskBoardItem, items []teamTaskBoardItem, state *milestoneCardState, now time.Time) error {
	plan := goal.Milestones
	if len(plan.Items) < 3 || len(plan.Items) > 6 || plan.Achieved < 0 || plan.Achieved > len(plan.Items) {
		return errors.New("invalid milestone plan")
	}
	title, body, alert, episode := milestoneDetails(goal, items, state, engine.i18n, now)
	marker := fmt.Sprintf("cc-goal:%d", goal.ID)
	action := ""
	if plan.ConfirmedBy == "" && !state.Paused {
		action = fmt.Sprintf("%s:%d", marker, plan.Version)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(title+"\x00"+body+"\x00"+action)))
	if digest != state.Digest || state.Message == "" {
		message, err := poster.UpsertMilestoneCard(ctx, channel, state.Message, marker, title, body, engine.i18n.T(MsgGoalConfirm), action)
		if err != nil {
			return err
		}
		if message == "" {
			return errors.New("missing milestone message id")
		}
		if message != state.Message {
			state.Pinned = false
		}
		state.Message, state.Digest, state.Version = message, digest, plan.Version
	}
	var pinErr error
	if !state.Pinned {
		pinErr = poster.PinChannelBoard(ctx, channel, state.Message)
		state.Pinned = pinErr == nil
	}
	state.Closed = goal.DoneAt != ""
	if episode == 0 || state.Alerted == episode || engine.holdProgress(goal.Chat) != "" {
		return pinErr
	}
	key := fmt.Sprintf("stage:milestone:%d:%d", goal.ID, episode)
	message, err := poster.SendTaskTextPart(WithAllowHumanMentions(ctx, plan.ConfirmedBy), goal.Chat, key, alert)
	if err != nil {
		return err
	}
	if message == "" {
		return errors.New("missing milestone alert receipt")
	}
	state.Alerted = episode
	return pinErr
}
