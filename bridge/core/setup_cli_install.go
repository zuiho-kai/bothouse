package core

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// #2353: the admin setup wizard's 安装 button. The command comes from the same list the channel page uses
// (SupportedCLIs, i.e. cliSpecs); this runs it on the bridge machine and reports progress, like the channel page's own.
const cliInstallTimeout = 10 * time.Minute // 来源：与 dsh/collab/bridge.mjs INSTALL_TIMEOUT_MS（装桥下载约 40 MB，慢网 10 分钟）同值

type cliInstallJob struct {
	State   string `json:"state"` // running | done | failed
	Started int64  `json:"started"`
	Output  string `json:"output,omitempty"`
	Error   string `json:"error,omitempty"`
}

var cliInstalls = struct {
	sync.Mutex
	jobs map[string]*cliInstallJob
}{jobs: map[string]*cliInstallJob{}}

// cliInstallPlan turns a cliSpecs install line into a command: "npm i -g <pkgs>" through npm, "… | bash" through bash.
func cliInstallPlan(install string) (name string, args []string, ok bool) {
	switch {
	case strings.HasPrefix(install, "npm i -g "):
		npm := findNPM()
		if npm == "" {
			return "", nil, false
		}
		args = append([]string{"i", "-g"}, strings.Fields(strings.TrimPrefix(install, "npm i -g "))...)
		return npm, append(args, "--no-fund", "--no-audit"), true
	case runtime.GOOS != "windows" && (strings.HasSuffix(install, "| bash") || strings.HasSuffix(install, "| sh")):
		return "/bin/bash", []string{"-c", install}, true
	}
	return "", nil, false
}

func findNPM() string {
	if p, err := exec.LookPath("npm"); err == nil {
		return p
	}
	names := []string{"npm"}
	if runtime.GOOS == "windows" {
		names = []string{"npm.cmd", "npm.exe"}
	}
	for _, d := range extraBinDirs() {
		for _, n := range names {
			if fileExists(filepath.Join(d, n)) {
				return filepath.Join(d, n)
			}
		}
	}
	return ""
}

func (m *ManagementServer) handleSetupCLIInstall(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AgentType string `json:"agent_type"`
	}
	if r.Method == http.MethodGet {
		req.AgentType = r.URL.Query().Get("agent_type")
		cliInstalls.Lock()
		job := cliInstalls.jobs[req.AgentType]
		var cp cliInstallJob
		if job != nil {
			cp = *job
		}
		cliInstalls.Unlock()
		if job == nil {
			mgmtJSON(w, http.StatusOK, map[string]any{"state": "idle"})
			return
		}
		mgmtJSON(w, http.StatusOK, cp)
		return
	}
	if !decodeBody(w, r, &req) {
		return
	}
	install := ""
	for _, c := range SupportedCLIs() {
		if c.AgentType == req.AgentType {
			install = c.Install
		}
	}
	name, args, ok := cliInstallPlan(install)
	if !ok {
		mgmtError(w, http.StatusBadRequest, "no one-line install for "+req.AgentType+" here"+func() string {
			if install != "" {
				return ": " + install
			}
			return ""
		}())
		return
	}
	cliInstalls.Lock()
	if j := cliInstalls.jobs[req.AgentType]; j != nil && j.State == "running" {
		cliInstalls.Unlock()
		mgmtJSON(w, http.StatusOK, *j)
		return
	}
	job := &cliInstallJob{State: "running", Started: time.Now().Unix()}
	cliInstalls.jobs[req.AgentType] = job
	cliInstalls.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), cliInstallTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, name, args...)
		// npm starts with `#!/usr/bin/env node`: put npm's own folder and the usual install dirs on PATH.
		path := strings.Join(append([]string{filepath.Dir(name)}, extraBinDirs()...), string(os.PathListSeparator))
		cmd.Env = append(os.Environ(), "PATH="+path+string(os.PathListSeparator)+os.Getenv("PATH"))
		var buf bytes.Buffer
		cmd.Stdout, cmd.Stderr = &buf, &buf
		err := cmd.Run()
		out := buf.String()
		if len(out) > 2000 {
			out = out[len(out)-2000:]
		}
		cliInstalls.Lock()
		job.Output = out
		if err != nil {
			job.State, job.Error = "failed", err.Error()
		} else {
			job.State = "done"
		}
		cliInstalls.Unlock()
	}()
	mgmtJSON(w, http.StatusOK, map[string]any{"state": "running", "started": job.Started})
}
