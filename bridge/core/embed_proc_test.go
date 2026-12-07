package core

import (
	"context"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

// fakeEmbedPy stands in for embed_svc.py: answers /warm on EMBED_PORT and writes its EMBED_IDLE / HF_HOME down.
const fakeEmbedPy = `import http.server, json, os
open(os.path.join(os.environ["HF_HOME"], "..", "env.txt"), "w").write(os.environ["EMBED_IDLE"] + " " + os.environ.get("HF_HUB_OFFLINE", ""))
class H(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        n = int(self.headers.get("Content-Length") or 0)
        req = json.loads(self.rfile.read(n))
        with open(os.path.join(os.environ["HF_HOME"], "..", "warms.txt"), "a") as f:
            f.write(json.dumps(req, sort_keys=True) + "\n")
        b = b'{"embed": false, "rerank": false}'
        self.send_response(200); self.send_header("Content-Length", str(len(b))); self.end_headers(); self.wfile.write(b)
    def log_message(self, *a): pass
http.server.HTTPServer(("127.0.0.1", int(os.environ["EMBED_PORT"])), H).serve_forever()
`

// setupFakeEmbed: the setup commands are recorded instead of run (the "venv" step links the venv's python to any
// python3), embed_svc.py is fakeEmbedPy, timings short, memory as given.
func setupFakeEmbed(t *testing.T, memMB uint64) (dataDir, base string, calls *[]string) {
	t.Helper()
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not on PATH")
	}
	dataDir = t.TempDir()
	base = "http://127.0.0.1:" + strconv.Itoa(PickFreePort(0))
	var mu sync.Mutex
	var got []string
	oldFS, oldRun, oldPy, oldUV, oldMem := GateScriptFS, embedRun, embedPython, embedUV, totalMemoryMB
	oldWait, oldCheck, oldRetry := embedStartWait, embedCheck, embedRetry
	t.Cleanup(func() {
		GateScriptFS, embedRun, embedPython, embedUV, totalMemoryMB = oldFS, oldRun, oldPy, oldUV, oldMem
		embedStartWait, embedCheck, embedRetry = oldWait, oldCheck, oldRetry
	})
	GateScriptFS = fstest.MapFS{"contrib/gate/embed_svc.py": {Data: []byte(fakeEmbedPy)}}
	embedPython = func(string) (string, error) { return py, nil }
	embedUV = func(string) (string, error) { return "uv", nil }
	totalMemoryMB = func() uint64 { return memMB }
	embedStartWait, embedCheck, embedRetry = 10*time.Second, 200*time.Millisecond, time.Second
	embedRun = func(_ context.Context, _ time.Duration, name, dir string, env []string, args ...string) (string, error) {
		mu.Lock()
		got = append(got, filepath.Base(name)+" "+strings.Join(args, " "))
		mu.Unlock()
		if name == "uv" && args[0] == "venv" {
			venv := args[len(args)-1]
			if err := os.MkdirAll(filepath.Join(venv, "bin"), 0o755); err != nil {
				return "", err
			}
			// a script, not a symlink: /usr/bin/python3 is an xcrun shim that looks itself up by the name it was run as
			return "", os.WriteFile(filepath.Join(venv, "bin", "python"), []byte("#!/bin/sh\nexec '"+py+"' \"$@\"\n"), 0o755)
		}
		return "", nil
	}
	return dataDir, base, &got
}

func waitEmbed(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s (status %+v)", what, EmbedStatusNow())
}

// TestEmbedSupervisorRerankOnly: only the rerank switch on, nothing installed: bothouse makes the venv, installs the
// pinned packages, downloads the reranker and only the embedding model's tokenizer, starts the service, asks it to
// load the reranker, reports ready, keeps the models resident on a big machine, and stops the service with Stop.
func TestEmbedSupervisorRerankOnly(t *testing.T) {
	dataDir, base, calls := setupFakeEmbed(t, 128*1024)
	e := NewEmbedSupervisor(dataDir, base, false, true)
	e.Run()
	t.Cleanup(e.Stop)
	waitEmbed(t, "ready", func() bool { s := EmbedStatusNow(); return s != nil && s.State == EmbedStateReady })
	s := EmbedStatusNow()
	if !s.Resident || s.External {
		t.Fatalf("status %+v, want resident and not external", s)
	}
	all := strings.Join(*calls, "\n")
	for _, want := range []string{"uv venv", "uv pip install", "torch==", "--torch-backend auto",
		"-c " + embedDownloadScript + " " + rerankModelRepo + " ",
		embedModelRepo + " tok"} {
		if !strings.Contains(all, want) {
			t.Errorf("setup calls lack %q:\n%s", want, all)
		}
	}
	env, _ := os.ReadFile(filepath.Join(e.home(), "env.txt"))
	if got := strings.TrimSpace(string(env)); got != "0 1" {
		t.Errorf("EMBED_IDLE / HF_HUB_OFFLINE = %q, want resident (0) and offline (1)", got)
	}
	waitEmbed(t, "a warm for the reranker", func() bool {
		b, _ := os.ReadFile(filepath.Join(e.home(), "warms.txt"))
		return strings.Contains(string(b), `{"embed": false, "rerank": true, "wait": false}`)
	})
	e.Stop()
	waitEmbed(t, "the service to stop", func() bool {
		c := http.Client{Timeout: 200 * time.Millisecond}
		_, err := c.Post(base+"/warm", "application/json", strings.NewReader("{}"))
		return err != nil
	})

	// a second start finds everything installed: no setup call again
	*calls = nil
	e2 := NewEmbedSupervisor(dataDir, base, false, true)
	e2.Run()
	t.Cleanup(e2.Stop)
	waitEmbed(t, "ready again", func() bool { s := EmbedStatusNow(); return s != nil && s.State == EmbedStateReady })
	if len(*calls) != 0 {
		t.Fatalf("second start ran setup again: %v", *calls)
	}
}

// TestEmbedSupervisorSmallMachineUnloads: under 32 GB the models are dropped after 5 idle minutes.
func TestEmbedSupervisorSmallMachineUnloads(t *testing.T) {
	dataDir, base, _ := setupFakeEmbed(t, 16*1024)
	e := NewEmbedSupervisor(dataDir, base, true, true)
	e.Run()
	t.Cleanup(e.Stop)
	waitEmbed(t, "ready", func() bool { s := EmbedStatusNow(); return s != nil && s.State == EmbedStateReady })
	if EmbedStatusNow().Resident {
		t.Fatal("16 GB machine reported resident")
	}
	env, _ := os.ReadFile(filepath.Join(e.home(), "env.txt"))
	if got := strings.Fields(string(env)); len(got) == 0 || got[0] != embedIdle {
		t.Fatalf("EMBED_IDLE = %q, want %s", env, embedIdle)
	}
}

// TestEmbedSupervisorUsesExternal: a service already answering on the port (launchd, by hand) is used, not replaced.
func TestEmbedSupervisorUsesExternal(t *testing.T) {
	dataDir, base, calls := setupFakeEmbed(t, 128*1024)
	ln, err := net.Listen("tcp", strings.TrimPrefix(base, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("{}")) })}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	e := NewEmbedSupervisor(dataDir, base, false, true)
	e.Run()
	t.Cleanup(e.Stop)
	waitEmbed(t, "external ready", func() bool { s := EmbedStatusNow(); return s != nil && s.State == EmbedStateReady && s.External })
	if len(*calls) != 0 {
		t.Fatalf("installed although a service answers: %v", *calls)
	}
}

// TestEmbedSupervisorOffDoesNothing: both switches off: no status, no warm, nothing started.
func TestEmbedSupervisorOffDoesNothing(t *testing.T) {
	dataDir, base, calls := setupFakeEmbed(t, 128*1024)
	e := NewEmbedSupervisor(dataDir, base, false, false)
	e.Run()
	t.Cleanup(e.Stop)
	WarmEmbed()
	time.Sleep(300 * time.Millisecond)
	if EmbedStatusNow() != nil || len(*calls) != 0 {
		t.Fatalf("off supervisor did something: %+v %v", EmbedStatusNow(), *calls)
	}
}
