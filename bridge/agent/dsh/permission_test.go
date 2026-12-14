package dsh

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

const pinnedFullAccessLog = `{"type":"session/start","seq":1,"time":1,"data":{}}
{"type":"sandbox/mode","seq":2,"time":2,"data":{"mode":"danger-full-access"}}
{"type":"approval/policy","seq":3,"time":3,"data":{"policy":"never"}}
{"type":"user/message","seq":4,"time":4,"data":{"content":[{"type":"text","text":"hi"}],"source":{"kind":"user"}}}
`

// writeDSHLog writes session id's log as DSH lays it out: <home>/sessions/<cwd slug>/<id>/session.v4.jsonl.
func writeDSHLog(t *testing.T, home, id, text string) {
	t.Helper()
	dir := filepath.Join(home, "sessions", "E--work", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "session.v4.jsonl"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPinnedPermissionReadsLastEvents(t *testing.T) {
	home := t.TempDir()
	const id = "11111111-2222-3333-4444-555555555555"
	writeDSHLog(t, home, id, pinnedFullAccessLog+
		`{"type":"sandbox/mode","seq":5,"time":5,"data":{"mode":"read-only"}}`+"\n")
	sandbox, policy, ok := pinnedPermission(home, id)
	if !ok || sandbox != "read-only" || policy != "never" {
		t.Fatalf("pinnedPermission = %q %q %v, want read-only never true", sandbox, policy, ok)
	}
	if _, _, ok := pinnedPermission(home, "missing-id"); ok {
		t.Fatal("pinnedPermission found a missing log")
	}
}

// The log pins danger-full-access + never; a member now in default mode must not resume it
// (DSH would replay the old preset over DSH_PERMISSION_MODE): both entries refuse, no process starts.
func TestDSHResumeRefusedWhenPermissionPresetChanged(t *testing.T) {
	a, record := newPermTestAgent(t, "default", nil)
	const id = "aaaaaaaa-0000-0000-0000-000000000001"
	writeDSHLog(t, a.home, id, pinnedFullAccessLog)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if s, err := a.StartSession(ctx, id); !errors.Is(err, core.ErrSessionPermissionChanged) {
		if s != nil {
			s.Close()
		}
		t.Fatalf("StartSession(old id) err = %v, want the preset-changed refusal", err)
	}
	if s, err := a.StartSessionStrict(ctx, id); !errors.Is(err, core.ErrSessionPermissionChanged) {
		if s != nil {
			s.Close()
		}
		t.Fatalf("StartSessionStrict(old id) err = %v, want the preset-changed refusal", err)
	}
	if _, err := os.Stat(record); !os.IsNotExist(err) {
		t.Fatalf("a DSH process was started for a refused resume (record: %v)", err)
	}
}

func TestDSHResumePermissionAllowed(t *testing.T) {
	const id = "aaaaaaaa-0000-0000-0000-000000000002"
	for name, c := range map[string]struct {
		mode string
		env  map[string]any
		log  string
	}{
		"same preset (danger-full-access)": {mode: "danger-full-access", log: pinnedFullAccessLog},
		"same preset (workspace-write)":    {mode: "workspace-write", log: strings.ReplaceAll(strings.ReplaceAll(pinnedFullAccessLog, "danger-full-access", "workspace-write"), "never", "ask")},
		"legacy yolo keeps workspace-write": {mode: "yolo", log: strings.ReplaceAll(strings.ReplaceAll(pinnedFullAccessLog, "danger-full-access", "workspace-write"), "never", "ask")},
		"log has no events":                {mode: "default", log: `{"type":"turn/start","seq":1,"time":1,"data":{}}` + "\n"},
		"no log":                           {mode: "default"},
		"user env names preset":            {mode: "default", env: map[string]any{"DSH_PERMISSION_MODE": "workspace-write"}, log: pinnedFullAccessLog},
	} {
		t.Run(name, func(t *testing.T) {
			a, _ := newPermTestAgent(t, c.mode, c.env)
			if c.log != "" {
				writeDSHLog(t, a.home, id, c.log)
			}
			if err := a.checkResumePermission(id); err != nil {
				t.Fatalf("checkResumePermission = %v, want resume allowed", err)
			}
		})
	}
	// Fresh sessions and the continue sentinel are never checked.
	a, _ := newPermTestAgent(t, "default", nil)
	for _, sid := range []string{"", "__continue__"} {
		if err := a.checkResumePermission(sid); err != nil {
			t.Fatalf("checkResumePermission(%q) = %v", sid, err)
		}
	}
}
