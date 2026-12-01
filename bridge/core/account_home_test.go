package core

import "testing"

type accountAgent struct {
	stubAgent
	home string
}

func (a *accountAgent) AccountHome() string       { return a.home }
func (a *accountAgent) SetAccountHome(dir string) { a.home = dir }
func (a *accountAgent) AccountHomeOption() string { return "account_home" }

// #2230: a switch points the agent (and its workspace agents) at the account and saves it; the same
// account again changes nothing; an agent without a login directory refuses.
func TestSwitchAccountHome(t *testing.T) {
	ag := &accountAgent{}
	e := NewEngine("test", ag, nil, "", LangEnglish)
	var saved []string
	save := func(option, dir string) error { saved = append(saved, option+"="+dir); return nil }
	ws := &accountAgent{}
	e.workspacePool = newWorkspacePool(DefaultWorkspaceIdleTimeout)
	e.workspacePool.GetOrCreate("/w").agent = ws

	changed, err := switchAccountHome(e, " /acct/b ", save)
	if err != nil || !changed || ag.home != "/acct/b" || ws.home != "/acct/b" {
		t.Fatalf("switch: changed=%v err=%v agent=%q ws=%q", changed, err, ag.home, ws.home)
	}
	if changed, _ := switchAccountHome(e, "/acct/b", save); changed {
		t.Fatal("same account again must not change anything")
	}
	if len(saved) != 1 || saved[0] != "account_home=/acct/b" {
		t.Fatalf("saved %v", saved)
	}
	if accountHomeOf(ag) != "/acct/b" || accountHomeOf(&stubAgent{}) != "" {
		t.Fatal("accountHomeOf")
	}
	plain := NewEngine("test", &stubAgent{}, nil, "", LangEnglish)
	if _, err := switchAccountHome(plain, "/x", nil); err != ErrNoAccountHome {
		t.Fatalf("want ErrNoAccountHome, got %v", err)
	}
}
