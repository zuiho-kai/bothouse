package core

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// 桌宠开关 (#3091): GET reads the state func, POST {action} drives start/stop through the control
// func and answers the fresh state, POST /size resizes one role's pet.
func TestPetControlEndpoint(t *testing.T) {
	m, _, _ := testManagementServer(t, "tok")
	ts := httptest.NewServer(m.buildHandler(http.NewServeMux()))
	t.Cleanup(ts.Close)
	state := PetControlStatus{State: "stopped", Log: "/x/desktop.log"}
	actions := []string{}
	m.SetPetControlFuncs(
		func() PetControlStatus { return state },
		func(action string) error {
			actions = append(actions, action)
			if action == "start" {
				state.State = "starting"
			} else {
				state = PetControlStatus{State: "stopped", Log: "/x/desktop.log"}
			}
			return nil
		},
		func(role string, size int) error {
			if role != "bridge:deep" {
				return errors.New("not bound")
			}
			state.Sizes = map[string]int{role: size}
			return nil
		},
	)
	var got PetControlStatus
	r := mgmtGet(t, ts.URL+"/api/v1/plugins/pet", "tok")
	if !r.OK || json.Unmarshal(r.Data, &got) != nil || got.State != "stopped" {
		t.Fatalf("status = %s (%s)", r.Data, r.Error)
	}
	r = mgmtPost(t, ts.URL+"/api/v1/plugins/pet", "tok", map[string]any{"action": "start"})
	if !r.OK || json.Unmarshal(r.Data, &got) != nil || got.State != "starting" {
		t.Fatalf("start = %s (%s)", r.Data, r.Error)
	}
	r = mgmtPost(t, ts.URL+"/api/v1/plugins/pet", "tok", map[string]any{"action": "pet"})
	if r.OK {
		t.Fatal("an unknown action was accepted")
	}
	r = mgmtPost(t, ts.URL+"/api/v1/plugins/pet/size", "tok", map[string]any{"role": "bridge:deep", "size": 300})
	if !r.OK || json.Unmarshal(r.Data, &got) != nil || got.Sizes["bridge:deep"] != 300 {
		t.Fatalf("size = %s (%s)", r.Data, r.Error)
	}
	if r = mgmtPost(t, ts.URL+"/api/v1/plugins/pet/size", "tok", map[string]any{"role": "bridge:other", "size": 300}); r.OK {
		t.Fatal("an unbound role was resized")
	}
	if r = mgmtPost(t, ts.URL+"/api/v1/plugins/pet/size", "tok", map[string]any{"role": "bridge:deep", "size": -5}); r.OK {
		t.Fatal("a non-positive size was accepted")
	}
	mgmtPost(t, ts.URL+"/api/v1/plugins/pet", "tok", map[string]any{"action": "stop"})
	want := []string{"start", "stop"}
	if len(actions) != len(want) {
		t.Fatalf("actions = %v, want %v", actions, want)
	}
	for i := range want {
		if actions[i] != want[i] {
			t.Fatalf("actions = %v, want %v", actions, want)
		}
	}
}

// Without a wired control the routes answer 503, not a panic — the setup wizard never wires it.
func TestPetControlUnwired(t *testing.T) {
	m, _, _ := testManagementServer(t, "tok")
	ts := httptest.NewServer(m.buildHandler(http.NewServeMux()))
	t.Cleanup(ts.Close)
	r := mgmtGet(t, ts.URL+"/api/v1/plugins/pet", "tok")
	if r.OK {
		t.Fatal("unwired pet control answered ok")
	}
}
