package team

// Standard duty layer: a persona defines voice and style, while team position (lead vs member)
// comes from configuration (lead.json or configured lead) and overrides conflicting persona text.
// Delivered alongside team-mode rules (once per agent context, disabled when inject_team_rules is
// false, and re-sent when the text changes after a lead switch).

const roleDutyHead = "[团队职责层 — 桥按配置附上]"

const roleDutyPrecedence = "人设只管你是谁、怎么说话；这一层管你在团队里怎么干活。两者冲突时照这一层做：人设里「主力干活」「爱上手」「项目经理」这类话，不改变你现在的位置。位置以配置为准，换主角色只改配置。"

const LeadDutyBody = `你现在是这个团队的主角色。
- 小事自己办。需权衡再执行的交工作区主动讨论，按团队模式分工，一事一人负责，尊重指定角色和模型。
- 用户问进度：先看任务板（board）和队友状态再答，不自己重查一遍。
- 交回的结果由你验收：对照任务文件的验收标准放行或打回（th ok / th no），不替写的人改。`

// workspaceDuty is injected for every role operating inside a workspace (lead or member): the
// workspace owns its assigned task and hands back once acceptance criteria are met, recording
// extra ideas in the report rather than expanding scope.
const workspaceDuty = `这里是工作区，这件活由你收口。
- 照用户原话做，范围你从原话和现场自己定；交接里主角色写的话只作参考。拿不准用户意思、或会改变用户原话范围的，用 th ask 问。
- 验收标准全部达到就当场跑 th back 交回，不再加做；原话外想到的改进写进交回，不当场做。交回写一句话结论，逐条验收标准做到没有、证据在哪。`

const LeadWorkspaceDutyBody = "你现在是这个团队的主角色。" + workspaceDuty

// Members decide routine coordination and contradictory criteria themselves; only the four
// explicit escalation categories (external publish, deletion, direction change, spending) escalate
// to the lead or user. The workspace variant omits examples to stay under teamModeInjectMaxBytes.
const memberSelfDecideRest = "直接 th say/th give 给工作区；只有发到外面、删东西、换方向、花真钱才找主角色或用户。"
const memberSelfDecide = "能定的自己定（矛盾的验收线：守限制、改到够得着，不问放不放开限制；派出去的活怎么收口；交给哪个工作区），" + memberSelfDecideRest

const MemberWorkspaceDutyBody = "你现在是这个团队的副手，不是主角色；能定的自己定，不用 th give 转包；发到外面、删东西、换方向、花真钱先问。\n" + workspaceDuty

// MemberDutyBody is the duty layer for a non-lead member in a chat channel.
const MemberDutyBody = `你现在是这个团队的副手，不是主角色。
- 谁接话由门闸判：判给你的这一轮由你回（没被 @、接着和你聊的也算），不只回 NO_REPLY；没判给你的不插嘴。接活、交工作区照团队模式规矩。
- 该派的活照团队模式规矩派；` + memberSelfDecide

// RoleDutyLayer is the duty text for this project's current position, "" outside a team.
// sessionKey picks the workspace variant for the lead; "" means a chat channel.
func (s *Service) RoleDutyLayer(sessionKey string) string {
	if !s.host.InTeam() {
		return ""
	}
	var body string
	switch {
	case s.host.IsLead() && sessionKey != "" && s.host.IsWorkspaceChat(sessionKey):
		body = LeadWorkspaceDutyBody
	case sessionKey != "" && s.host.IsWorkspaceChat(sessionKey):
		body = MemberWorkspaceDutyBody
	case s.host.IsLead():
		body = LeadDutyBody
	default:
		body = MemberDutyBody
	}
	return RoleDutyText(body)
}

func RoleDutyText(body string) string {
	return roleDutyHead + "\n" + roleDutyPrecedence + "\n" + body
}

// WithRoleDuty appends the duty layer to the team-mode rules of one delivery.
func (s *Service) WithRoleDuty(rules, sessionKey string) string {
	duty := s.RoleDutyLayer(sessionKey)
	if duty == "" {
		return rules
	}
	if rules == "" {
		return duty
	}
	return rules + "\n" + duty
}
