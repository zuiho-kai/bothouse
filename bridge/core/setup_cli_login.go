package core

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	cliLoginTimeout      = 5 * time.Minute // 来源：OAuth 浏览器登录等待上限，与 dsh/collab/cli-login.mjs 一致
	cliLoginPollInterval = 1 * time.Second // 来源：沿用 bridge.mjs CHECK_POLL_MS（1 秒轮询登录状态）
)

var cliLoginArgs = map[string][]string{
	"claudecode": {"auth", "login"},
	"codex":      {"login"},
}

// cliLoginView reports one-click CLI login progress: idle | running | logged_in | failed.
type cliLoginView struct {
	State    string `json:"state"`
	ElapsedS int64  `json:"elapsed_s"`
	Error    string `json:"error,omitempty"`
	Typed    string `json:"typed,omitempty"`
}

type cliLoginManager struct {
	mu      sync.Mutex
	jobs    map[string]*cliInstallJob
	goos    string
	findBin func(ctx context.Context, agentType string) string
	isIn    func(ctx context.Context, agentType string) bool
	run     func(ctx context.Context, bin string, args []string, sink io.Writer) error
	now     func() time.Time
	timeout time.Duration
	poll    time.Duration
}

func newCLILoginManager() *cliLoginManager {
	return &cliLoginManager{
		jobs:    map[string]*cliInstallJob{},
		goos:    runtime.GOOS,
		findBin: findCLIBinForLogin,
		isIn:    isCLILoggedIn,
		run:     runCLILoginCmd,
		now:     time.Now,
		timeout: cliLoginTimeout,
		poll:    cliLoginPollInterval,
	}
}

var cliLogins = newCLILoginManager()

func findCLIBinForLogin(ctx context.Context, agentType string) string {
	for _, s := range cliSpecs {
		if s.agentType == agentType {
			_, p, _ := lookSpecBin(ctx, s.bins)
			return p
		}
	}
	return ""
}

func isCLILoggedIn(ctx context.Context, agentType string) bool {
	for _, c := range DetectLocalCLIs(ctx) {
		if c.AgentType == agentType {
			return c.Login == "logged_in"
		}
	}
	return false
}

func runCLILoginCmd(ctx context.Context, bin string, args []string, sink io.Writer) error {
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" && strings.EqualFold(filepath.Ext(bin), ".cmd") {
		line := `"` + `"` + bin + `" ` + strings.Join(args, " ") + `"`
		cmd = exec.CommandContext(ctx, "cmd.exe", "/d", "/s", "/c", line)
		setVerbatimCmdLine(cmd, "cmd.exe /d /s /c "+line)
	} else {
		cmd = exec.CommandContext(ctx, bin, args...)
	}
	dirs := extraBinDirs()
	if filepath.IsAbs(bin) {
		dirs = append([]string{filepath.Dir(bin)}, dirs...)
	}
	cmd.Env = append(os.Environ(), "PATH="+strings.Join(dirs, string(os.PathListSeparator))+string(os.PathListSeparator)+os.Getenv("PATH"))
	cmd.Stdout, cmd.Stderr = sink, sink
	return cmd.Run()
}

func (m *cliLoginManager) view(agentType string) cliLoginView {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.viewLocked(agentType)
}

func (m *cliLoginManager) viewLocked(agentType string) cliLoginView {
	v := cliLoginView{State: "idle", Typed: cliLoginCmd[agentType]}
	j := m.jobs[agentType]
	if j == nil {
		return v
	}
	end := j.ended
	if j.state == "running" {
		end = m.now()
	}
	v.State = j.state
	v.ElapsedS = int64(end.Sub(j.started).Seconds() + 0.5)
	v.Error = j.err
	return v
}

func (m *cliLoginManager) start(agentType string, onLoggedIn func()) cliLoginView {
	args, ok := cliLoginArgs[agentType]
	if !ok {
		return cliLoginView{State: "failed", Error: "该工具暂不支持一键登录，请按提示在终端登录", Typed: cliLoginCmd[agentType]}
	}
	m.mu.Lock()
	if j := m.jobs[agentType]; j != nil && j.state == "running" {
		v := m.viewLocked(agentType)
		m.mu.Unlock()
		return v
	}
	job := &cliInstallJob{state: "running", started: m.now()}
	m.jobs[agentType] = job
	m.mu.Unlock()

	if m.isIn(context.Background(), agentType) {
		onLoggedIn()
		m.mu.Lock()
		job.state, job.ended = "logged_in", m.now()
		v := m.viewLocked(agentType)
		m.mu.Unlock()
		return v
	}
	bin := m.findBin(context.Background(), agentType)
	if bin == "" {
		m.mu.Lock()
		job.state, job.err, job.ended = "failed", "这台电脑上没找到对应的命令行工具", m.now()
		v := m.viewLocked(agentType)
		m.mu.Unlock()
		return v
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), m.timeout)
		defer cancel()
		errCh := make(chan error, 1)
		go func() {
			errCh <- m.run(ctx, bin, args, lockedSink{&m.mu, job})
		}()
		ticker := time.NewTicker(m.poll)
		defer ticker.Stop()

		finish := func(state, errMsg string) {
			if state == "logged_in" {
				onLoggedIn()
			}
			m.mu.Lock()
			defer m.mu.Unlock()
			job.ended = m.now()
			job.state = state
			job.err = errMsg
		}

		for {
			select {
			case err := <-errCh:
				if m.isIn(context.Background(), agentType) {
					finish("logged_in", "")
					return
				}
				if err == nil {
					finish("failed", "登录命令已结束，但仍未检测到登录状态")
					return
				}
				if errors.Is(ctx.Err(), context.DeadlineExceeded) {
					finish("failed", "等待登录超时，请重试或改用终端命令登录")
					return
				}
				m.mu.Lock()
				if len(job.partial) > 0 {
					job.add([]byte("\n"))
				}
				msg := whyCLIInstallFailed(job.lines)
				m.mu.Unlock()
				if msg == "" {
					msg = err.Error()
				}
				finish("failed", msg)
				return
			case <-ticker.C:
				if m.isIn(context.Background(), agentType) {
					cancel()
					finish("logged_in", "")
					return
				}
			}
		}
	}()

	return m.view(agentType)
}

func (m *ManagementServer) handleSetupCLILogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AgentType string `json:"agent_type"`
	}
	if r.Method == http.MethodGet {
		req.AgentType = r.URL.Query().Get("agent_type")
	} else if !decodeBody(w, r, &req) {
		return
	}
	if _, ok := cliLoginArgs[req.AgentType]; !ok {
		mgmtError(w, http.StatusBadRequest, "不支持一键登录该命令行："+req.AgentType)
		return
	}
	if r.Method == http.MethodGet {
		mgmtJSON(w, http.StatusOK, cliLogins.view(req.AgentType))
		return
	}
	mgmtJSON(w, http.StatusOK, cliLogins.start(req.AgentType, func() {
		type loginRefresher interface{ RefreshQuotaAccountAfterLogin() bool }
		m.mu.RLock()
		var agents []loginRefresher
		for _, engine := range m.engines {
			if engine.agent.Name() == req.AgentType {
				if agent, ok := engine.agent.(loginRefresher); ok {
					agents = append(agents, agent)
				}
			}
		}
		m.mu.RUnlock()
		for _, agent := range agents {
			if agent.RefreshQuotaAccountAfterLogin() {
				break
			}
		}
	}))
}
