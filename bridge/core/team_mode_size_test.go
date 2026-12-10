package core

import (
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core/team"
)

// teamModeInjectMaxBytes caps what one delivery actually carries (contextRules): the team-mode rules of a
// mode, the duty layer of a position and aboutHint. Source: #574 第6条：常驻规则定总量，加一删一. #1588: the
// cap used to cover the rules file only, so the duty layer grew outside it and each 「加一删一」 inside cut
// half sentences instead; it now covers the whole injection. Value: the largest injection on develop
// 590a4aa23 (mixed + lead chat duty + aboutHint) before #1588 merged the dispatch rules into one place.
// #1792 raised it to 6389: the review/test rule now names when the core tests must run before a merge
// and where the other member walks the change through; the three per-mode self-check lines merged into it.
const teamModeInjectMaxBytes = 6389 + 1 + len(aboutHint)

func TestTeamModeRulesSizeCap(t *testing.T) {
	for _, mode := range []string{DispatchSolo, DispatchTeam, DispatchMixed} {
		for name, body := range map[string]string{"lead": team.LeadDutyBody, "lead-workspace": team.LeadWorkspaceDutyBody, "member": team.MemberDutyBody, "member-workspace": team.MemberWorkspaceDutyBody} {
			if n := len(teamModeRulesFor(mode) + "\n" + team.RoleDutyText(body) + "\n" + aboutHint); n > teamModeInjectMaxBytes {
				t.Fatalf("%s/%s 每轮注入超出总量：加一条先删或合一条（%d 字节，上限 %d）", mode, name, n, teamModeInjectMaxBytes)
			}
		}
	}
}

// #2182: the workspace rules once said 「不拆给队友」 while the mixed section said 「其他成员更合适就派给成员」.
// A workspace now carries its channel's 派活方式 line, and nothing it gets forbids what that line allows.
func TestWorkspaceRulesCarryDispatchMode(t *testing.T) {
	for _, mode := range []string{DispatchSolo, DispatchTeam, DispatchMixed} {
		got := WorkspaceRulesFor(mode) + "\n" + team.RoleDutyText(team.MemberWorkspaceDutyBody)
		if !strings.Contains(got, "- 派活方式：") || !strings.HasPrefix(got, workspaceRulesText+"\n") {
			t.Fatalf("%s: workspace rules lack the 派活方式 line:\n%s", mode, got)
		}
		for _, no := range []string{"不拆给", "不再拆", "不给队友派活"} {
			if strings.Contains(got, no) {
				t.Fatalf("%s: workspace rules still say %q", mode, no)
			}
		}
	}
}

// #2643: a member dispatches in a chat channel as in a workspace (user 12-10「副手照样派」), and a
// workspace returns as soon as every criterion is met (#2629 kept adding unasked work for 1.5 hours).
func TestDutyLayersLetMembersDispatchAndReturnWhenMet(t *testing.T) {
	for name, body := range map[string]string{"member": team.MemberDutyBody, "member-workspace": team.MemberWorkspaceDutyBody, "lead-workspace": team.LeadWorkspaceDutyBody} {
		if strings.Contains(body, "不给队友派活") {
			t.Fatalf("%s still says 不给队友派活:\n%s", name, body)
		}
	}
	for name, body := range map[string]string{"member-workspace": team.MemberWorkspaceDutyBody, "lead-workspace": team.LeadWorkspaceDutyBody} {
		if !strings.Contains(body, "全部达到就当场跑 th back 交回") {
			t.Fatalf("%s lacks the return-when-met line:\n%s", name, body)
		}
	}
}

// #2684: a member decides what it can (a contradictory acceptance line, how to close work it handed
// out, which workspace gets it) and only brings the four R-ask kinds to the lead or the user (user
// 12-10「为什么你不直接交给工作区改」「这个不是改了么，怎么还有」).
func TestMemberDutyDecidesItselfNotEscalate(t *testing.T) {
	for name, body := range map[string]string{"member": team.MemberDutyBody, "member-workspace": team.MemberWorkspaceDutyBody} {
		for _, no := range []string{"升级找主角色", "不替主角色验收", "要拍板、升级"} {
			if strings.Contains(body, no) {
				t.Fatalf("%s still says %q:\n%s", name, no, body)
			}
		}
		for _, want := range []string{"能定的自己定", "th give", "发到外面、删东西、换方向、花真钱"} {
			if !strings.Contains(body, want) {
				t.Fatalf("%s lacks %q:\n%s", name, want, body)
			}
		}
	}
}
