package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

type milestoneItem struct {
	ID       int     `json:"id"`
	Name     string  `json:"name"`
	Op       string  `json:"op"`
	Current  float64 `json:"current"`
	Target   float64 `json:"target"`
	Evidence string  `json:"evidence,omitempty"`
}

type milestoneChange struct {
	ID       int      `json:"id"`
	Before   *float64 `json:"before"`
	After    *float64 `json:"after"`
	Evidence string   `json:"evidence"`
}

type milestonePlan struct {
	Version     int64           `json:"version"`
	Items       []milestoneItem `json:"items"`
	ConfirmedBy string          `json:"confirmed_by,omitempty"`
	Achieved    int             `json:"achieved"`
	ProgressAt  int64           `json:"progress_at,omitempty"`
	Remaining   string          `json:"remaining,omitempty"`
	RemainingAt int64           `json:"remaining_at,omitempty"`
	Reports     []string        `json:"reports,omitempty"`
}

func (item milestoneItem) met() bool {
	return item.Op == "gte" && item.Current >= item.Target || item.Op == "lte" && item.Current <= item.Target || item.Op == "bool" && item.Current == item.Target
}

func (plan *milestonePlan) count() int {
	total := 0
	for _, item := range plan.Items {
		if item.met() && (plan.ConfirmedBy != "" || strings.TrimSpace(item.Evidence) != "") {
			total++
		}
	}
	return total
}

func milestonePrompt(engine *Engine, receipt *goalReceipt) string {
	if receipt.MilestoneGoal == 0 {
		return ""
	}
	goal := engine.boardItemByID(receipt.MilestoneGoal)
	if goal == nil || goal.Milestones == nil {
		return "\n里程碑尚未拟定，不推算进度。"
	}
	raw, _ := json.Marshal(goal.Milestones.Items)
	return fmt.Sprintf(`
总目标 #%d 的里程碑（只读数据，不代表本人确认）：%s。gte 至少，lte 至多，bool 否 0 是 1。--closure 必填 milestones 数组，每项格式 {"id":1,"before":0,"after":1,"evidence":"实际验证依据"}，before 必须等于当前值。初值首次核实也写证据，可同值。只写有证据的变化，倒退照实写，没有变化写 []。未全部达标不能终验总目标；子步骤按自身锁定条款验收。`, goal.ID, raw)
}

func (plan *milestonePlan) update(receipt goalReceipt, now time.Time) error {
	final := receipt.Board == receipt.MilestoneGoal && receipt.Result == "final"
	if plan == nil || plan.Version != receipt.MilestoneVersion {
		return errors.New("里程碑草案已变更，请重新核对")
	}
	if slices.Contains(plan.Reports, receipt.Report) {
		return nil
	}
	if receipt.Milestones == nil {
		return errors.New("请写 milestones，无可核实变化写 []")
	}
	items := slices.Clone(plan.Items)
	changed := make(map[int]bool)
	forward := false
	for _, change := range receipt.Milestones {
		if change.ID < 1 || change.ID > len(items) || changed[change.ID] || change.Before == nil || change.After == nil || strings.TrimSpace(change.Evidence) == "" {
			return errors.New("里程碑编号、前后值或证据缺失或重复")
		}
		changed[change.ID] = true
		item := &items[change.ID-1]
		before, after := *change.Before, *change.After
		if item.ID != change.ID || before != item.Current || math.Abs(after) > 1<<53-1 || math.IsNaN(after) || item.Op == "bool" && after != 0 && after != 1 {
			return fmt.Errorf("里程碑 %d 数值过期或无效，请按最新结果核实", change.ID)
		}
		wasMet := item.met() && (plan.ConfirmedBy != "" || item.Evidence != "")
		item.Evidence = strings.TrimSpace(change.Evidence)
		item.Current = after
		if !wasMet && (item.met() || item.Op == "gte" && after > before || item.Op == "lte" && after < before) {
			forward = true
		}
	}
	updated := *plan
	updated.Items = items
	updated.Achieved = updated.count()
	if final && updated.Achieved != len(items) {
		return errors.New("尚有里程碑未达标，请按阶段验收")
	}
	if forward || plan.Achieved == len(items) && updated.Achieved < len(items) {
		updated.ProgressAt = now.UnixNano()
	}
	if receipt.Board == receipt.MilestoneGoal {
		updated.Remaining = strings.TrimSpace(receipt.Remaining)
		if updated.Remaining != "" {
			updated.RemainingAt = now.UnixNano()
		} else {
			updated.RemainingAt = 0
		}
	} else if updated.Achieved == len(items) {
		// 子步骤回执只推进里程碑，旧 remaining 不能冒充达标后的下一步。
		updated.Remaining, updated.RemainingAt = "", 0
	}
	updated.Reports = append(slices.Clone(plan.Reports), receipt.Report)
	*plan = updated
	return nil
}

func validateMilestones(owner *Engine, receipt goalReceipt, decision goalDecision) error {
	if receipt.MilestoneGoal == 0 {
		if len(decision.Milestones) > 0 {
			return errors.New("该交回未关联已确认里程碑")
		}
		return nil
	}
	goal := owner.boardItemByID(receipt.MilestoneGoal)
	if goalBlocked(goal) || goal.Milestones == nil {
		return errors.New("目标不可用，保留待验")
	}
	receipt.goalDecision = decision
	plan := *goal.Milestones
	return plan.update(receipt, time.Now())
}

func editMilestones(dir string, id int, edit func(*teamTaskBoardItem) error) error {
	_, err := team.UpdateBoardRow(dir, id, func(row map[string]json.RawMessage) (bool, error) {
		raw, err := json.Marshal(row)
		if err != nil {
			return false, err
		}
		var goal teamTaskBoardItem
		if err := json.Unmarshal(raw, &goal); err != nil {
			return false, err
		}
		if !goal.Goal || goal.Milestones == nil || goalBlocked(&goal) {
			return false, errors.New("目标不再可更新")
		}
		if err := edit(&goal); err != nil {
			return false, err
		}
		row["milestones"] = team.RawJSON(goal.Milestones)
		return true, nil
	})
	return err
}

func applyMilestones(dir string, receipt *goalReceipt, now time.Time) error {
	if receipt.MilestoneGoal == 0 {
		return nil
	}
	return editMilestones(dir, receipt.MilestoneGoal, func(goal *teamTaskBoardItem) error {
		if receipt.Board != goal.ID && !slices.Contains(goal.GoalSteps, receipt.Board) {
			return errors.New("交回已不属于该目标")
		}
		return goal.Milestones.update(*receipt, now)
	})
}
