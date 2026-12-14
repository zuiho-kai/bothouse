package core

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

type supervisedChild struct {
	cmd     *exec.Cmd
	stdin   io.Closer
	exited  chan struct{}
	started time.Time
}

func startSupervisedChild(bin string, args, env []string, dir, logPath string, onExit func(error)) (supervisedChild, error) {
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return supervisedChild{}, err
	}
	logf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return supervisedChild{}, err
	}
	cmd := exec.Command(bin, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	if len(env) > 0 {
		cmd.Env = env
	}
	cmd.Stdout, cmd.Stderr = logf, logf
	hideWindow(cmd)
	in, err := cmd.StdinPipe()
	if err != nil {
		_ = logf.Close()
		return supervisedChild{}, err
	}
	if err := cmd.Start(); err != nil {
		_ = in.Close()
		_ = logf.Close()
		return supervisedChild{}, err
	}
	exited := make(chan struct{})
	go func() {
		waitErr := cmd.Wait()
		_ = logf.Close()
		if onExit != nil {
			onExit(waitErr)
		}
		close(exited)
	}()
	return supervisedChild{cmd: cmd, stdin: in, exited: exited, started: time.Now()}, nil
}

func (c supervisedChild) running() bool {
	if c.cmd == nil || c.exited == nil {
		return false
	}
	select {
	case <-c.exited:
		return false
	default:
		return true
	}
}

func (c supervisedChild) stop(grace time.Duration, sig syscall.Signal) {
	if c.stdin != nil {
		_ = c.stdin.Close()
	}
	if c.cmd == nil || c.cmd.Process == nil || c.exited == nil {
		return
	}
	select {
	case <-c.exited:
		return
	case <-time.After(grace):
	}
	if sig != 0 {
		_ = c.cmd.Process.Signal(sig)
		select {
		case <-c.exited:
			return
		case <-time.After(grace):
		}
	}
	_ = c.cmd.Process.Kill()
	<-c.exited
}

func nextProcBackoff(cur, max time.Duration) time.Duration {
	if cur <= 0 {
		return time.Second
	}
	cur *= 2
	if cur > max {
		return max
	}
	return cur
}

func sleepOrDone(done <-chan struct{}, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-done:
		return false
	case <-t.C:
		return true
	}
}

func runSupervisedLoop(done, kick <-chan struct{}, getExited func() <-chan struct{}, initialWait time.Duration, step func() (wait time.Duration, stop bool)) {
	t := time.NewTimer(initialWait)
	defer t.Stop()
	for {
		wait, stop := step()
		if stop {
			return
		}
		if !t.Stop() {
			select {
			case <-t.C:
			default:
			}
		}
		t.Reset(wait)
		var exited <-chan struct{}
		if getExited != nil {
			exited = getExited()
		}
		select {
		case <-done:
			return
		case <-kick:
		case <-t.C:
		case <-exited:
		}
	}
}

func exitedOrNever(c chan struct{}) <-chan struct{} {
	if c == nil {
		return nil
	}
	return c
}
