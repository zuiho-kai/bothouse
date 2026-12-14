package core

// The team's primary role right now. lead.json is the record (`bothouse handoff switch` and the
// lead commands write it); team_lead_bot in a role's platform options says which team the role is
// in and who leads that team until lead.json names someone else.

// currentLead is the engine of the primary role with a ready connection on p's platform, nil when
// there is none.
func currentLead(e *Engine, p Platform) *Engine {
	for _, x := range e.watchEngines() {
		if x.isTeamLead() && x.lookupReadyPlatform(p.Name()) != nil {
			return x
		}
	}
	return nil
}

// currentLeadID is the mention id of the primary role of p's team: the role lead.json names, else
// p's team_lead_bot — also when the named role is not on this platform, is not connected, or
// belongs to another team.
func currentLeadID(e *Engine, p TeamLeadFollower) string {
	configured := p.ConfiguredLeadID()
	selected, ok := e.selectedTeamLead()
	if !ok {
		return configured
	}
	for _, x := range e.watchEngines() {
		if x.name != selected {
			continue
		}
		lead, ok := x.lookupReadyPlatform(p.Name()).(TeamLeadFollower)
		if !ok || leadTeam(lead) != leadTeam(p) {
			return configured
		}
		if id := watchOwnerID(lead.SelfMention()); id != "" {
			return id
		}
	}
	return configured
}

// leadTeam identifies p's team by the bot its members name in team_lead_bot; the lead a cloud_web
// team was set up with names none, so there it is the bot itself.
func leadTeam(p TeamLeadFollower) string {
	if id := p.ConfiguredLeadID(); id != "" {
		return id
	}
	return watchOwnerID(p.SelfMention())
}
