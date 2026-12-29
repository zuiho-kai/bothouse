package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/platform/livestream"
)

func TestLivePetFollowsHeartbeatWithoutDashboard(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DSH_HOME", dir)
	room := roomTarget(dir, "studio", "main", false)
	send := room.send
	reply := livestream.PublicReply{Pet: "main", Text: "fixture"}
	if err := send(t.Context(), reply); err == nil {
		t.Fatal("missing registration accepted")
	}
	start := func(instance string) liveRegistration {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/health":
				if r.Method != "GET" || r.Header.Get("X-DSH-Pet-Token") != "" {
					t.Error("unsafe discovery")
				}
				fmt.Fprintf(w, `{"name":"dsh-pet-live","pid":123,"port":%d,"live":true,"playing":true,"instance":%q}`, r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr).Port, instance)
			case "/live/cue":
				if r.Header.Get("X-DSH-Pet-Token") != "private-"+instance {
					t.Error("wrong stage credential")
				}
				fmt.Fprint(w, `{"ok":true,"type":"say","pet":"main","receivers":1}`)
			default:
				t.Error("unexpected request", r.URL.Path)
			}
		}))
		t.Cleanup(srv.Close)
		return liveRegistration{Name: "dsh-pet-live", Instance: instance, Token: "private-" + instance, PID: 123, Port: srv.Listener.Addr().(*net.TCPAddr).Port, PlayerURL: srv.URL + "/live?pet=main"}
	}
	save := func(path string, record liveRegistration) {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "live-runtime.json"), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	first := start("one")
	save(filepath.Join(dir, "dsh-pet"), first)
	if _, client := room.discover(t.Context()); client != nil {
		t.Fatal("shared registration used with multiple rooms")
	}
	solo := roomTarget(dir, "studio", "main", true)
	if stage, _ := solo.discover(t.Context()); stage.Port != first.Port {
		t.Fatal("independent stage not detected")
	}
	for _, rt := range []liveRegistration{first, start("two")} {
		save(room.dir, rt)
		if err := send(t.Context(), reply); err != nil {
			t.Fatal(err)
		}
		stage, _ := room.discover(t.Context())
		if stage.State != "ready" || stage.Port != rt.Port || stage.PlayerURL != rt.PlayerURL {
			t.Fatal("missed active stage", stage)
		}
		rt.Instance = "stale"
		save(room.dir, rt)
		if err := send(t.Context(), reply); err == nil {
			t.Fatal("reused port accepted")
		}
	}
	if _, client := roomTarget(dir, "other", "main", false).discover(t.Context()); client != nil {
		t.Fatal("crossed room boundaries")
	}
}

// Connect the same listener to a local pet, a hosted pet and back to automatic mode.
func TestExternalPetSwitching(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DSH_HOME", dir)
	path := filepath.Join(dir, "config.toml")
	old := config.ConfigPath
	config.ConfigPath = path
	t.Cleanup(func() { config.ConfigPath = old })
	if err := os.WriteFile(path, []byte("[[livestream_rooms]]\nname='studio'\npublic_model='unchanged'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	calls := make(chan string, 5)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			if r.Header.Get("X-DSH-Pet-Token") != "" {
				t.Error("credential sent to heartbeat")
			}
			fmt.Fprintf(w, `{"name":"dsh-pet-live","port":%d,"pid":34,"instance":"live","live":true,"playing":true}`, r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr).Port)
		case "/live/cue":
			calls <- r.Header.Get("X-DSH-Pet-Token")
			fmt.Fprint(w, `{"ok":true,"type":"say","pet":"main","receivers":1}`)
		default:
			t.Error("unexpected stage request", r.URL.Path)
		}
	}))
	defer server.Close()
	port := server.Listener.Addr().(*net.TCPAddr).Port
	home := filepath.Join(dir, "dsh-pet")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	record := fmt.Sprintf(`{"name":"dsh-pet-live","pid":34,"port":%d,"instance":"live","token":"local-test"}`, port)
	if err := os.WriteFile(filepath.Join(home, "live-runtime.json"), []byte(record), 0600); err != nil {
		t.Fatal(err)
	}
	change := core.RoomEdit{Action: "stage", Name: "studio", Pet: "main", PetPort: port}
	send := roomBroadcast(path, dir, "studio")
	check := func(want string) {
		t.Helper()
		if err := config.UpdateLivestreamRoom(change, dir); err != nil {
			t.Fatal(err)
		}
		if err := send(t.Context(), livestream.PublicReply{Text: "fixture"}); err != nil {
			t.Fatal(err)
		}
		if got := <-calls; got != want {
			t.Fatal("wrong stage credential")
		}
		rows, err := listRooms(path)
		if err != nil || rows[0].Model != "unchanged" || rows[0].PetPort != change.PetPort || rows[0].PetURL != change.PetURL {
			t.Fatal("room selection did not persist", err)
		}
	}
	check("local-test")
	change.PetPort = 0
	change.PetURL = server.URL
	check("")
	token := "remote-fixture"
	change.PetToken = &token
	check(token)
	change.PetToken = nil
	check(token)
	raw, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(raw), token) {
		t.Fatal("token in room file")
	}
	rows, _ := listRooms(path)
	if !rows[0].HasPetToken {
		t.Fatal("missing saved credential")
	}
	if err := (&liveLauncher{path: path, dataDir: dir}).control(t.Context(), "studio", "stop-stage"); err == nil {
		t.Fatal("allowed shutdown of external server")
	}
	change.PetURL = ""
	if err := config.UpdateLivestreamRoom(change, dir); err != nil {
		t.Fatal(err)
	}
	if err := send(t.Context(), livestream.PublicReply{Text: "fixture"}); err == nil {
		t.Fatal("automatic mode used previous URL")
	}
	rows, _ = listRooms(path)
	if rows[0].HasPetToken || rows[0].PetURL != "" {
		t.Fatal("retained external settings")
	}
}
