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
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

const (
	milestoneStallAfter = 3 * teamTaskBoardStuckAfter
)

type MilestoneConfirm func(channel, message, user string, id int, version int64) bool

type milestonePoster interface {
	SetMilestoneConfirm(MilestoneConfirm)
	UpsertMilestoneCard(ctx context.Context, channel, message, marker, title, body, label, action string) (string, error)
	PinChannelBoard(ctx context.Context, channel, message string) error
	TaskTextSender
}

type milestoneCardState struct {
	Chat         string
	Message      string
	Digest       string
	Pinned       bool
	Version      int64
	ResumeAt     int64
	Paused       bool
	Alerted      int64
	Closed       bool
	SummaryAt    int64
	SummaryEvent string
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

var milestoneLocalPath = regexp.MustCompile(`(?:~/|/(?:Users|home|var|private|tmp|opt|etc)/|[A-Za-z]:\\)[^\s，。；、]+`)

func milestoneText(text string, limit int) string {
	text = milestoneLocalPath.ReplaceAllString(RedactDiagnosticSecrets(text), "…")
	return quietText(truncateRunes(strings.Join(strings.Fields(text), " "), limit))
}

func milestoneWait(item teamTaskBoardItem, lang *I18n) (string, string) {
	if !goalBlocked(&item) {
		return "", ""
	}
	if item.waitsOn(teamWaitLead) || item.waitsOn(teamWaitUser) && item.Ask == nil {
		return lang.T(MsgGoalAwaitLead), ""
	}
	if len(item.WaitTask) == 0 || !item.waitsOn(teamWaitExternal) {
		return item.PauseWhy, ""
	}
	refs := make([]string, len(item.WaitTask))
	for index, id := range item.WaitTask {
		refs[index] = "#" + strconv.Itoa(id)
	}
	owner := firstNonEmpty(item.dispatcherName, item.Dispatcher, item.GoalOwner, teamTaskBoardOwner(item.Who))
	return lang.Tf(MsgGoalAwaitTasks, strings.Join(refs, ", ")), lang.Tf(MsgGoalResumeTask, owner, item.ID)
}

func milestoneRemaining(plan *milestonePlan) string {
	if plan == nil || strings.TrimSpace(plan.Remaining) == "" {
		return ""
	}
	if len(plan.Items) != 0 && plan.Achieved == len(plan.Items) && (plan.RemainingAt == 0 || plan.RemainingAt < plan.ProgressAt) {
		return ""
	}
	return plan.Remaining
}

func milestoneDetails(goal teamTaskBoardItem, items []teamTaskBoardItem, state *milestoneCardState, lang *I18n, now time.Time) (title, body, alert string, episode int64) {
	words := strings.Split(lang.T(MsgGoalCardLabels), "|")
	plan := goal.Milestones
	if plan == nil {
		plan = &milestonePlan{}
	}
	active := map[string]bool{}
	names := []string{}
	blocked, steps, reviewing := 0, 0, 0
	reason, action := milestoneWait(goal, lang)
	next := firstNonEmpty(milestoneRemaining(plan), action)
	for _, step := range items {
		if step.Probe || step.Chat != goal.Chat || !slices.Contains(goal.GoalSteps, step.ID) || step.DoneAt != "" {
			continue
		}
		steps++
		if goalBlocked(&step) {
			blocked++
			why, resume := milestoneWait(step, lang)
			reason = firstNonEmpty(reason, why, step.Short)
			next = firstNonEmpty(next, resume)
		} else if !step.ReturnedAt.IsZero() {
			reviewing++
			names = append(names, words[15]+" · "+milestoneText(step.Short, 32))
		} else if step.WS != "" && step.wsActive && !step.StepPending && !active[step.WS] {
			active[step.WS] = true
			reason = firstNonEmpty(reason, step.wsStuckWhy)
			names = append(names, milestoneText(firstNonEmpty(step.Short, fmt.Sprintf("#%d", step.ID)), 32))
		} else if next == "" {
			next = step.Short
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
	case reviewing > 0 && reviewing+blocked == steps:
		status = words[15]
	case len(plan.Items) != 0 && plan.Achieved == len(plan.Items):
		status = words[4]
	case episode != 0:
		status = words[3]
		reason = firstNonEmpty(reason, milestoneRemaining(plan), words[16])
	}
	title = fmt.Sprintf("%s #%d · %s · %s", words[18], goal.ID, milestoneText(goal.Short, 45), status)
	var text strings.Builder
	if goal.Milestones != nil || goal.Short == "" {
		fmt.Fprintln(&text, milestoneText(strings.TrimPrefix(goal.What, "长程目标："), 500))
	}
	auto := strings.Split(lang.T(MsgGoalAuto), "|")
	if goal.Milestones == nil {
		fmt.Fprintf(&text, "%s · %s %d\n", lang.T(MsgGoalUnmeasured), words[11], steps)
	} else if plan.ConfirmedBy == "" {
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
		if item.Goal && !item.Probe {
			goals[item.ID] = item
		}
	}
	needDone := false
	for id, state := range states {
		if _, ok := goals[id]; !ok && !state.Closed {
			needDone = true
			break
		}
	}
	if needDone {
		if doneSnap, _ := loadTeamTaskBoardSnapshot(dir, team.TaskBoardDoneFile); doneSnap != nil {
			for id, state := range states {
				if _, ok := goals[id]; ok || state.Closed {
					continue
				}
				if done, ok := doneSnap.itemRefByID(id); ok && done.DoneAt != "" {
					goals[id] = cloneTeamTaskBoardItem(done)
				}
			}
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

func coveredMilestoneGroup(group teamTaskBoardItem, items []teamTaskBoardItem) bool {
	if !group.WholeTask || len(group.GoalSteps) == 0 {
		return false
	}
	for _, parent := range items {
		if !parent.Goal || parent.Probe || parent.DoneAt != "" || parent.Chat != group.Chat || parent.ID == group.ID || parent.Milestones == nil {
			continue
		}
		if !slices.ContainsFunc(group.GoalSteps, func(step int) bool { return !slices.Contains(parent.GoalSteps, step) }) {
			return true
		}
	}
	return false
}

func syncMilestoneCard(ctx context.Context, poster milestonePoster, engine *Engine, channel string, goal teamTaskBoardItem, items []teamTaskBoardItem, state *milestoneCardState, now time.Time) error {
	plan := goal.Milestones
	if plan == nil {
		state.Closed = goal.DoneAt != ""
		if state.Closed || goal.UserPaused || goal.Halted || coveredMilestoneGroup(goal, items) {
			state.SummaryAt, state.SummaryEvent = 0, ""
			return nil
		}
		title, body, _, _ := milestoneDetails(goal, items, state, engine.i18n, now)
		return sendGoalSummary(ctx, poster, engine, goal, items, state, title+"\n"+body, now)
	}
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
	state.SummaryAt, state.SummaryEvent = 0, ""
	if state.Closed || episode == 0 || state.Alerted == episode || engine.holdProgress(goal.Chat) != "" {
		return pinErr
	}
	key := fmt.Sprintf("stage:milestone:%d:%d", goal.ID, episode)
	ctx = WithAllowHumanMentions(ctx, plan.ConfirmedBy)
	if err := sendGoalNotice(ctx, poster, goal.Chat, key, strings.TrimSpace(alert)+"\n"+title+"\n"+body); err != nil {
		return errors.Join(pinErr, err)
	}
	state.Alerted = episode
	return pinErr
}

func sendGoalSummary(ctx context.Context, poster milestonePoster, engine *Engine, goal teamTaskBoardItem, items []teamTaskBoardItem, state *milestoneCardState, text string, now time.Time) error {
	blocked := []string{}
	if goalBlocked(&goal) {
		blocked = append(blocked, goal.PauseWhy)
	}
	for _, step := range items {
		if step.Chat == goal.Chat && !step.Probe && step.DoneAt == "" && slices.Contains(goal.GoalSteps, step.ID) && goalBlocked(&step) {
			blocked = append(blocked, fmt.Sprintf("%d:%s", step.ID, step.PauseWhy))
		}
	}
	slices.Sort(blocked)
	event := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("0:0:0:%q", blocked))))
	if state.SummaryAt == 0 && len(blocked) == 0 {
		state.SummaryAt, state.SummaryEvent = now.UnixNano(), event
		return nil
	}
	if state.SummaryEvent == event {
		return nil
	}
	if engine.holdProgress(goal.Chat) != "" {
		return nil
	}
	key := fmt.Sprintf("stage:goal-summary:%d:%d:%s", goal.ID, state.SummaryAt, event)
	if err := sendGoalNotice(ctx, poster, goal.Chat, key, text); err != nil {
		return err
	}
	state.SummaryAt, state.SummaryEvent = now.UnixNano(), event
	return nil
}

func sendGoalNotice(ctx context.Context, poster milestonePoster, chat, key, text string) error {
	message, err := poster.SendTaskTextPart(ctx, chat, key, text)
	if err != nil {
		return err
	}
	if message == "" {
		return errors.New("missing milestone summary receipt")
	}
	return nil
}
