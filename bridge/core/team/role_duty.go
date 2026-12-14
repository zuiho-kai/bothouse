package team

// Standard duty layer (user 2026-11-10「能不能搞点标准人设，现在别人通用人设 + 主角色 人设，防止这种再出现」).
//
// A persona says who a role is and how it talks; how the role works in the team depends on its
// position, and the position comes from configuration (isTeamLead: lead.json, else the configured
// lead), never from the persona text. Whoever is the lead gets the same lead duties, whoever is
// not gets the member duties, so switching the lead needs no persona edit. agentm (2026-11-10,
// #1369/#1372) showed why: its lead ran Codex with a persona saying 「主力干活担当」「不服就上手改」
// and did big jobs itself instead of handing them to a workspace. The layer therefore says it
// overrides the persona where they disagree.
//
// It rides with the team-mode rules (contextRules → teamRulesOnce): once per agent context, off
// with inject_team_rules, and sent again when the text changes, so a lead switch reaches the
// next turn of both the old and the new lead.

const roleDutyHead = "[团队职责层 — 桥按配置附上]"

const roleDutyPrecedence = "人设只管你是谁、怎么说话；这一层管你在团队里怎么干活。两者冲突时照这一层做：人设里「主力干活」「爱上手」「项目经理」这类话，不改变你现在的位置。位置以配置为准，换主角色只改配置。"

const LeadDutyBody = `你现在是这个团队的主角色。
- 简单请求自己直接办，不因成员空闲转派。复杂任务照团队模式规矩按需分工，一件事一个负责人，尊重指定角色和模型。
- 用户问进度：先看任务板（board）和队友状态再答，不自己重查一遍。
- 交回的结果由你验收：对照任务文件的验收标准放行或打回（th ok / th no），不替写的人改。`

// workspaceDuty is what every role gets in a workspace, lead or not: the workspace owns the job it
// received. Before #2182 a non-lead role there got MemberDutyBody, whose 「你不给队友派活」 contradicted
// the 派活方式 line of the team-mode rules.
// 「达到就交回」(#2643): #2629 met every criterion at 21:42, then kept adding a merge of report text
// and attachments nobody asked for, ran out of quota and returned at 23:18 (user 12-09「怎么那么久」).
// Extras the workspace thinks of go into the report, not into more work.
const workspaceDuty = `这里是工作区，这件活由你收口。
- 照用户原话做，范围你从原话和现场自己定；交接里主角色写的话只作参考。拿不准用户意思、或会改变用户原话范围的，用 th ask 问。
- 验收标准全部达到就当场跑 th back 交回，不再加做；原话外想到的改进写进交回，不当场做。交回写一句话结论，逐条验收标准做到没有、证据在哪。`

const LeadWorkspaceDutyBody = "你现在是这个团队的主角色。" + workspaceDuty

// memberSelfDecide (#2684, user 12-10「他是傻子，为什么你不直接交给工作区改还是怎么样」「这个不是改了么，
// 怎么还有」): the member layers said 「要拍板、升级找主角色」 and 「不替主角色验收」, so a member pushed a
// contradictory acceptance line (#2662) to the lead instead of fixing it via a workspace — the same
// mistake as 12-08 22:44 (「为什么你不直接交给工作区？…你自己干」), which only house-rules R-small had fixed.
// Old text, kept for history:
//
//	MemberWorkspaceDutyBody: 「你现在是这个团队的副手，不是主角色；要拍板、升级找主角色。」
//	MemberDutyBody line 3:   「- 该派的活照团队模式规矩派；不替主角色验收，要拍板、升级找主角色。」
//
// #3039 (user 12-14「agent 互相审完就定，少往你那儿推」): replay of #2662 showed the 12-10 wording still let a member
// fix the line and then ask the user 「要不要放开限制」, because team-mode-rules said 「会缩小范围的决定不要自己定」.
// Both places now say a contradictory line is not a scope cut. Old text, kept for history:
//
//	memberSelfDecide: 「能定的自己定（矛盾的验收线、自己派出去的活怎么收口、交给哪个工作区），」
//	team-mode-rules:  「- 会缩小或改变用户原话范围的决定（砍功能、换方向等），…」
//
// Only the four R-ask kinds go to the lead or the user. The workspace copy drops the examples to stay
// under teamModeInjectMaxBytes.
const memberSelfDecideRest = "直接 th say/th give 给工作区；只有发到外面、删东西、换方向、花真钱才找主角色或用户。"
const memberSelfDecide = "能定的自己定（矛盾的验收线：守限制、改到够得着，不问放不放开限制；派出去的活怎么收口；交给哪个工作区），" + memberSelfDecideRest

const MemberWorkspaceDutyBody = "你现在是这个团队的副手，不是主角色；能定的自己定，不用 th give 转包；发到外面、删东西、换方向、花真钱先问。\n" + workspaceDuty

// MemberDutyBody: a member in a chat channel dispatches too (user 12-10「这个不是修了么，副手照样派」,
// #2643); #2182 had dropped 「你不给队友派活」 only from the workspace copy.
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
