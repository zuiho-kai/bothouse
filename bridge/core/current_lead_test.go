package core

import "testing"

type leadFollowPlatform struct {
	*passWakeTestPlatform
	configured string
	current    func() string
}

func (p *leadFollowPlatform) ConfiguredLeadID() string       { return p.configured }
func (p *leadFollowPlatform) SetCurrentLead(f func() string) { p.current = f }

// Who a teammate hands its finished work back to: the role lead.json names, else team_lead_bot.
func TestCurrentLeadID(t *testing.T) {
	const idA, idB, idSub, idOther = "1001", "1002", "1003", "2001"
	setup := func(t *testing.T, configuredA string) (dataDir string, lead func(name string) string) {
		teamDir := t.TempDir()
		dataDir = t.TempDir()
		rm := NewRelayManager(t.TempDir())
		engines, platforms := map[string]*Engine{}, map[string]*leadFollowPlatform{}
		for _, m := range []struct{ name, id, configured string }{
			{"a", idA, configuredA}, {"b", idB, idA}, {"sub", idSub, idA}, {"other", idOther, idOther},
		} {
			e, base, _ := passWakeEngine(t, m.name, teamDir, dataDir, m.name, "<@"+m.id+">", m.name == "a")
			p := &leadFollowPlatform{passWakeTestPlatform: base, configured: m.configured}
			e.platforms, e.platformReady = []Platform{p}, map[Platform]bool{p: true}
			rm.RegisterEngine(m.name, e)
			e.relayManager = rm
			engines[m.name], platforms[m.name] = e, p
		}
		// "off": a role in the same process with no connection here
		off, _, _ := passWakeEngine(t, "off", teamDir, dataDir, "off", "", false)
		off.platformReady = map[Platform]bool{}
		rm.RegisterEngine("off", off)
		off.relayManager = rm
		return dataDir, func(name string) string { return currentLeadID(engines[name], platforms[name]) }
	}
	for _, configuredA := range []string{idA, ""} { // Discord: the lead names itself; cloud_web: it names no one
		t.Run("lead option "+configuredA, func(t *testing.T) {
			dataDir, lead := setup(t, configuredA)
			check := func(step string, want map[string]string) {
				t.Helper()
				for name, id := range want {
					if got := lead(name); got != id {
						t.Errorf("%s: lead of %s = %q, want %q", step, name, got, id)
					}
				}
			}
			configured := map[string]string{"a": configuredA, "b": idA, "sub": idA, "other": idOther}
			check("no lead.json", configured)
			writePassWakeLeadSelection(t, dataDir, "b", "B")
			check("lead.json names b", map[string]string{"a": idB, "b": idB, "sub": idB, "other": idOther})
			writePassWakeLeadSelection(t, dataDir, "gone", "Gone")
			check("lead.json names a removed role", configured)
			writePassWakeLeadSelection(t, dataDir, "off", "Off")
			check("lead.json names a role that is not on this platform", configured)
			writePassWakeLeadSelection(t, dataDir, "other", "Other")
			check("lead.json names another team's role", configured)
			writePassWakeLeadSelection(t, dataDir, "", "")
			check("empty lead.json", configured)
		})
	}
}

// The engine gives the platform the lookup when it starts it.
func TestEngineStartWiresCurrentLead(t *testing.T) {
	dataDir := t.TempDir()
	e, base, _ := passWakeEngine(t, "sub", t.TempDir(), dataDir, "sub", "<@1003>", false)
	p := &leadFollowPlatform{passWakeTestPlatform: base, configured: "1001"}
	e.platforms = []Platform{p}
	if err := e.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Stop() })
	if p.current == nil || p.current() != "1001" {
		t.Fatal("platform was not given the current lead")
	}
}
