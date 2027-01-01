package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

func postedStepStage(owner *Engine, source *pendingReport, step *teamTaskBoardItem) bool {
	if !returnedStep(source, step) || !reportInboxResult(source) || !source.Batch || source.Failed || source.Whole || source.Kind != team.ExitKindReport ||
		step.GoalVersion != 1 || len(step.ClosureChanges) != 0 || step.Reviewer != owner.name || source.PassedBy != owner.name ||
		source.Session != step.WSWas || source.DeliveredAt.Before(step.ReturnedAt) || source.Key != reportKey(source.Platform, source.Chat, source.Workspace, source.Kind+"\x00"+source.HeldBound, step.ID, source.Body) {
		return false
	}
	proof := source.Closure
	if proof == nil || proof.Result != "stage" || proof.Report != source.Key || proof.validateArchived(nil) != nil || strings.TrimSpace(proof.Coverage) == "" ||
		goalModelID(proof.Worker) == "" || proof.Worker != source.WorkModel || goalModelID(proof.Reviewer) == "" || goalModelID(proof.Reviewer) == goalModelID(proof.Worker) {
		return false
	}
	goal := owner.boardItemByID(proof.Board)
	if goalBlocked(goal) || !proof.matches(goal) || !swapReceiptMatchesDir(taskBoardDir(owner), goal, proof) || !goal.Goal || goal.WholeTask || goal.Chat != step.Chat || !slices.Contains(goal.GoalSteps, step.ID) || !slices.Contains(goal.DependsOn, step.ID) {
		return false
	}
	if proof.MilestoneGoal != 0 && (proof.MilestoneGoal != goal.ID || goal.Milestones == nil || goal.Milestones.Version != proof.MilestoneVersion || !slices.Contains(goal.Milestones.Reports, source.Key)) {
		return false
	}
	var archived goalReceipt
	raw, err := os.ReadFile(filepath.Join(taskBoardDir(owner), "closures", fmt.Sprintf("%d-%s.json", goal.ID, source.Key)))
	expected := *proof
	expected.Posted = true
	return err == nil && json.Unmarshal(raw, &archived) == nil && reflect.DeepEqual(archived, expected)
}

func stepSourceCurrent(owner *Engine, report *pendingReport, step *teamTaskBoardItem) bool {
	owner.teamExit.mu.Lock()
	source := owner.loadReportsLocked()[report.StageReport]
	var original pendingReport
	if source != nil {
		original = *source
	}
	owner.teamExit.mu.Unlock()
	return source != nil && original.Key == report.StageReport && original.Body == report.Body && original.HeldBound == report.HeldBound &&
		report.Closure.Worker == original.WorkModel && report.Closure.StepGoal > 0 && report.Closure.matches(step) && swapReceiptMatchesDir(taskBoardDir(owner), step, report.Closure) && postedStepStage(owner, &original, step)
}

func recoverStepStage(owner *Engine, source *pendingReport, step *teamTaskBoardItem) error {
	if !postedStepStage(owner, source, step) {
		return errors.New("阶段存档、交接版本或原文不符，须按当前子步骤重新交回独立验收")
	}
	task, found, err := owner.TeamTask(step.ID)
	if err != nil || found && task.State != TeamTaskReturned {
		return errors.New("当前子步骤尚未交回，不能补验")
	}
	review := &pendingReport{
		Key: reportKey(source.Platform, source.Chat, source.Workspace, "step-review", step.ID, source.Key), StageReport: source.Key,
		Board: step.ID, HeldBound: step.Bound, Held: true, CreatedAt: time.Now(), JobID: GenerateTimerID(),
		Platform: source.Platform, Chat: source.Chat, Workspace: source.Workspace, Session: source.Session, Bot: source.Bot,
		Kind: source.Kind, Body: source.Body, Headline: source.Headline, ReviewCheck: source.ReviewCheck, WorkModel: source.WorkModel,
	}
	review.Closure = newGoalReceipt(owner, step, review)
	review.Closure.Worker = source.WorkModel
	review.Closure.MilestoneGoal, review.Closure.MilestoneVersion = 0, 0
	if !review.Closure.current(owner) {
		return errors.New("子步骤所属分组暂停或已变更，等待核实")
	}
	owner.teamExit.mu.Lock()
	reports := owner.loadReportsLocked()
	if existing := reports[review.Key]; existing != nil {
		owner.teamExit.mu.Unlock()
		return nil
	}
	for _, other := range reports {
		if other.Board == step.ID && other.Held && !other.delivered() {
			owner.teamExit.mu.Unlock()
			return errors.New("已有另一份交回待验，先核对当前交接")
		}
	}
	reports[review.Key] = review
	err = owner.saveReportsLocked()
	if err != nil {
		delete(reports, review.Key)
	}
	copy := *review
	owner.teamExit.mu.Unlock()
	if err == nil {
		recoverGoalReview(owner, copy, false)
	}
	return err
}

func notifyStepBlock(owner *Engine, report *pendingReport, reason string) {
	dir := taskBoardDir(owner)
	step := owner.boardItemByID(report.Board)
	if step == nil || step.DoneAt != "" || step.Bound != report.HeldBound || followHalted(*step) {
		return
	}
	target := followRoots(readTeamTaskBoard(dir))[step.ID]
	if target.ID == 0 || followHalted(target) {
		return
	}
	now := time.Now()
	if err := followTransaction(dir, func(book followBook) bool {
		record := book.bind(target, owner.name, now)
		if record.Pending != "" || !record.remember("step-review:"+report.Key+":"+reason) {
			return false
		}
		record.request(fmt.Sprintf("子步骤 #%d 未放行：%s。请沿原交接核实缺项，不可用总目标阶段记录替代。", step.ID, reason), now)
		return true
	}); err != nil {
		slog.Warn("cannot record blocked step review", "board", step.ID, "error", err)
	}
}
