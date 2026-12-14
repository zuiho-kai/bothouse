package cloudweb

import "testing"

// After the primary role moved from 1 to 2 (lead.json), 2's @ is the one handed back — also to the
// role that was set up as the lead, which has no team_lead_bot.
func TestDispatchedByFollowsCurrentLead(t *testing.T) {
	for _, configured := range []string{"1", ""} {
		p := &Platform{teamLead: configured}
		p.SetCurrentLead(func() string { return "2" })
		if got := p.dispatchedBy(wireInboundMessage{FromBot: true, UserMentionID: "2"}, true); got != "2" {
			t.Errorf("team_lead_bot %q: current lead's @ → %q, want 2", configured, got)
		}
		if got := p.dispatchedBy(wireInboundMessage{FromBot: true, UserMentionID: "1"}, true); got != "" {
			t.Errorf("team_lead_bot %q: former lead's @ → %q, want none", configured, got)
		}
		if p.HasConfiguredTeamLead() != (configured != "") {
			t.Errorf("team_lead_bot %q: team membership changed with the current lead", configured)
		}
	}
	p := &Platform{teamLead: "1"}
	if got := p.dispatchedBy(wireInboundMessage{FromBot: true, UserMentionID: "1"}, true); got != "1" {
		t.Errorf("no lead lookup: got %q, want team_lead_bot", got)
	}
}
