package cloudweb

import (
	"maps"
	"reflect"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

// Adding a role names the lead on a cloud_web role already running: it applies without a restart;
// any other changed option is reported.
func TestReloadOptionsAppliesTeamLeadLive(t *testing.T) {
	start := map[string]any{"transport": "websocket", "ws_url": "ws://hub/ws?bot=a&mention_id=1", "token": "t",
		"share_session_in_channel": true, "group_reply_all": true, "cc_project": "a", "cc_data_dir": "/d"}
	pl, err := New(start)
	if err != nil {
		t.Fatal(err)
	}
	p := pl.(*Platform)
	if p.HasConfiguredTeamLead() {
		t.Fatal("lead set before reload")
	}
	reloaded := maps.Clone(start)
	delete(reloaded, "cc_project") // config.toml holds no cc_* keys
	delete(reloaded, "cc_data_dir")
	reloaded["team_lead_bot"] = "2"
	if r := p.ReloadOptions(reloaded); len(r) != 0 {
		t.Fatalf("restart keys = %v, want none", r)
	}
	if p.lead() != "2" {
		t.Fatalf("team_lead_bot = %q, want 2", p.lead())
	}
	reloaded["ws_url"] = "ws://other/ws?bot=a"
	reloaded["group_reply_all"] = false
	if r := p.ReloadOptions(reloaded); !reflect.DeepEqual(r, []string{"ws_url"}) {
		t.Fatalf("restart keys = %v, want [ws_url] (group_reply_all applies live)", r)
	}
	if p.replyAll() {
		t.Fatal("group_reply_all = true after reload, want false")
	}
}

func TestCloudWebReloadAllowFromLive(t *testing.T) {
	start := map[string]any{
		"transport": "websocket", "ws_url": "ws://hub/ws?bot=a&mention_id=1", "token": "t",
		"allow_from": "user1", "cc_project": "a", "cc_data_dir": "/d",
	}
	pl, err := New(start)
	if err != nil {
		t.Fatal(err)
	}
	p := pl.(*Platform)
	reloaded := maps.Clone(start)
	delete(reloaded, "cc_project")
	delete(reloaded, "cc_data_dir")
	reloaded["allow_from"] = "user1,user2"
	if r := p.ReloadOptions(reloaded); len(r) != 0 {
		t.Fatalf("restart keys = %v, want none", r)
	}
	if !core.AllowList(p.allowFromCSV(), "user2") {
		t.Fatalf("allow_from not reloaded: %q", p.allowFromCSV())
	}
	p.SetAllowFrom("user3")
	if !core.AllowList(p.allowFromCSV(), "user3") || core.AllowList(p.allowFromCSV(), "user1") {
		t.Fatalf("SetAllowFrom not applied: %q", p.allowFromCSV())
	}
}
