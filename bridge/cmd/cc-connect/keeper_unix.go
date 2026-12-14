//go:build !windows

package main

import (
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

// Keeper (#2481 overlapped restart). Under launchd the job's process is a small keeper; the
// bridge runs as its child (the worker). Installing a new build sends the keeper SIGHUP
// (safe-restart: launchctl kill SIGHUP): it tells the worker to retire (SIGUSR2) — the worker
// gives up its listeners and lock and only finishes the turns it runs (core/handover.go) — and
// starts a worker from the binary now on disk at once. launchd still sees one job with one pid.
// SIGTERM (daemon stop/restart, logout) stops every worker as before.

const (
	workerEnv         = "BOTHOUSE_WORKER"
	keeperRetiringEnv = "BOTHOUSE_KEEPER_RETIRING"
)

// keeperRetireWait: how long the keeper waits for a worker to give up its listeners and lock
// before it stops it the old way. The worker only stops services there; seconds are enough.
var keeperRetireWait = 30 * time.Second

// keeperStopWait stays under launchd's exit timeout (5 s on this job).
var keeperStopWait = 4500 * time.Millisecond

// retireSignals: a worker starts listening for SIGUSR2 at once, so a retire sent while it is
// still starting is not the default action (exit) of an unhandled signal.
var retireSignals = make(chan os.Signal, 1)

func init() {
	if os.Getenv(workerEnv) != "" {
		signal.Notify(retireSignals, syscall.SIGUSR2)
	}
}

// keeperWanted: this process is the launchd job of the bridge service on macOS.
func keeperWanted() bool {
	if runtime.GOOS != "darwin" || os.Getenv(workerEnv) != "" || len(os.Args) != 1 {
		return false
	}
	label := os.Getenv("BOTHOUSE_LAUNCHD_LABEL")
	if label == "" {
		label = "com.bothouse.service"
	}
	return os.Getenv("XPC_SERVICE_NAME") == label
}

// KeeperPIDPath: safe-restart reads it to know the job can hand over instead of restarting.
func keeperPIDPath(dataDir string) string { return filepath.Join(dataDir, "run", "keeper.pid") }

type workerExit struct {
	pid  int
	code int
}

func runKeeper() int {
	dataDir := filepath.Dir(filepath.Dir(resolveSocketPath("")))
	_ = os.MkdirAll(filepath.Join(dataDir, "logs"), 0o755)
	logf, err := os.OpenFile(filepath.Join(dataDir, "logs", "keeper.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		logf = os.Stderr
	}
	lg := log.New(logf, "", log.LstdFlags)
	exe, err := os.Executable()
	if err != nil {
		lg.Printf("keeper: cannot find the executable: %v", err)
		return 1
	}
	exe = core.BinaryFromBackupPath(exe)
	_ = os.MkdirAll(filepath.Join(dataDir, "run"), 0o755)
	_ = os.WriteFile(keeperPIDPath(dataDir), []byte(strconv.Itoa(os.Getpid())), 0o644)
	defer os.Remove(keeperPIDPath(dataDir))

	// signals before the first worker starts, so none is lost in between
	sig := make(chan os.Signal, 4)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)

	retiring := map[int]bool{}
	inheritedRaw := os.Getenv(keeperRetiringEnv)
	_ = os.Unsetenv(keeperRetiringEnv)

	exits := make(chan workerExit, 16)
	for _, pid := range parseRetiringPIDs(inheritedRaw) {
		retiring[pid] = true
		go waitInheritedWorker(pid, exits)
	}
	if len(retiring) > 0 {
		lg.Printf("keeper %d: inherited %d retiring worker(s): %s", os.Getpid(), len(retiring), formatRetiringPIDs(retiring))
	}

	start := func() (*os.Process, error) {
		cmd := exec.Command(exe, os.Args[1:]...)
		cmd.Env = append(os.Environ(), workerEnv+"=1")
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		// its own process group: a worker that retires outlives the keeper's group if launchd
		// stops the job, and finishes its turns
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		go func() {
			err := cmd.Wait()
			code := 0
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				code = ee.ExitCode()
				if code < 0 {
					code = 1 // killed by a signal
				}
			} else if err != nil {
				code = 1
			}
			exits <- workerExit{pid: cmd.Process.Pid, code: code}
		}()
		return cmd.Process, nil
	}

	cur, err := start()
	if err != nil {
		lg.Printf("keeper: start worker failed: %v", err)
		return 1
	}
	lg.Printf("keeper %d: worker %d started (%s)", os.Getpid(), cur.Pid, exe)
	for {
		select {
		case s := <-sig:
			if s == syscall.SIGHUP {
				next, err := keeperHandover(lg, dataDir, exe, cur, retiring, start)
				if err != nil {
					lg.Printf("keeper: handover failed: %v", err)
				}
				if next != nil {
					cur = next
				}
				continue
			}
			lg.Printf("keeper: %s: stopping worker %d and %d retiring", s, cur.Pid, len(retiring))
			_ = cur.Signal(syscall.SIGTERM)
			for pid := range retiring {
				_ = syscall.Kill(pid, syscall.SIGTERM)
			}
			deadline := time.After(keeperStopWait)
			for {
				select {
				case ev := <-exits:
					if ev.pid == cur.Pid {
						return 0
					}
				case <-deadline:
					return 0
				}
			}
		case ev := <-exits:
			if retiring[ev.pid] {
				delete(retiring, ev.pid)
				lg.Printf("keeper: retired worker %d exited (%d)", ev.pid, ev.code)
				continue
			}
			if ev.pid == cur.Pid {
				lg.Printf("keeper: worker %d exited (%d); %d retiring keep running on their own", ev.pid, ev.code, len(retiring))
				return ev.code
			}
		}
	}
}

// keeperHandover retires cur and re-execs the keeper from the latest binary on disk so the
// launchd top-level process stays on a valid signed inode (preserving macOS TCC grants).
// If syscall.Exec fails, it falls back to starting the next worker directly.
func keeperHandover(lg *log.Logger, dataDir, exe string, cur *os.Process, retiring map[int]bool, start func() (*os.Process, error)) (*os.Process, error) {
	t0 := time.Now()
	pid := cur.Pid
	if err := cur.Signal(syscall.SIGUSR2); err != nil {
		lg.Printf("keeper: worker %d did not take the retire signal (%v); handing over", pid, err)
	} else {
		retiring[pid] = true
		released := false
		for time.Since(t0) < keeperRetireWait {
			if st, ok := core.ReadHandoverState(dataDir, pid); ok && st.Released {
				released = true
				break
			}
			if syscall.Kill(pid, 0) != nil {
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
		if !released && syscall.Kill(pid, 0) == nil {
			lg.Printf("keeper: worker %d did not retire in %s; stopping it", pid, keeperRetireWait)
			_ = cur.Signal(syscall.SIGTERM)
			for i := 0; i < 50 && syscall.Kill(pid, 0) == nil; i++ {
				time.Sleep(200 * time.Millisecond)
			}
		}
	}

	targetExe := exe
	if _, err := os.Stat(targetExe); err != nil {
		if curExe, exErr := os.Executable(); exErr == nil {
			targetExe = core.BinaryFromBackupPath(curExe)
		}
	}

	env := buildKeeperExecEnv(os.Environ(), retiring)
	lg.Printf("keeper %d: worker %d retiring (%s), execing %s (retiring=%s)",
		os.Getpid(), pid, time.Since(t0).Round(time.Millisecond), targetExe, formatRetiringPIDs(retiring))
	if err := syscall.Exec(targetExe, os.Args, env); err != nil {
		lg.Printf("keeper: exec %s failed (%v); falling back to starting worker directly", targetExe, err)
	}

	next, err := start()
	if err != nil {
		return nil, fmt.Errorf("start worker: %w", err)
	}
	lg.Printf("keeper: worker %d retiring, worker %d started (%s)", pid, next.Pid, time.Since(t0).Round(time.Millisecond))
	return next, nil
}

func parseRetiringPIDs(raw string) []int {
	if raw == "" {
		return nil
	}
	seen := map[int]bool{}
	var pids []int
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		pid, err := strconv.Atoi(part)
		if err != nil || pid <= 0 || seen[pid] {
			continue
		}
		seen[pid] = true
		pids = append(pids, pid)
	}
	return pids
}

func formatRetiringPIDs(retiring map[int]bool) string {
	if len(retiring) == 0 {
		return ""
	}
	pids := make([]int, 0, len(retiring))
	for pid, ok := range retiring {
		if ok && pid > 0 {
			pids = append(pids, pid)
		}
	}
	sort.Ints(pids)
	parts := make([]string, len(pids))
	for i, pid := range pids {
		parts[i] = strconv.Itoa(pid)
	}
	return strings.Join(parts, ",")
}

func buildKeeperExecEnv(base []string, retiring map[int]bool) []string {
	prefix := keeperRetiringEnv + "="
	env := make([]string, 0, len(base)+1)
	for _, entry := range base {
		if strings.HasPrefix(entry, prefix) {
			continue
		}
		env = append(env, entry)
	}
	if formatted := formatRetiringPIDs(retiring); formatted != "" {
		env = append(env, prefix+formatted)
	}
	return env
}

func waitInheritedWorker(pid int, exits chan<- workerExit) {
	var ws syscall.WaitStatus
	for {
		_, err := syscall.Wait4(pid, &ws, 0, nil)
		if err == syscall.EINTR {
			continue
		}
		code := 0
		if err == nil {
			if ws.Exited() {
				code = ws.ExitStatus()
			} else if ws.Signaled() {
				code = 1
			}
		}
		exits <- workerExit{pid: pid, code: code}
		return
	}
}
