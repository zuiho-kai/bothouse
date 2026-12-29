package core

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// This standalone Node oracle is linked only into tests. Its pipe lets tests
// interrupt an exchange after a commit and compare durable queue behavior.
type NextProcess struct {
	nextCalls
	node, script, file string
	cmd                *exec.Cmd
	stdin              io.WriteCloser
	replies            *json.Decoder
	started            bool
}

func StartNextRuntime(node, script, dataDir string) (*NextProcess, error) {
	dir := filepath.Join(dataDir, "next")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("create Next storage: %w", err)
	}
	p := &NextProcess{node: node, script: script, file: filepath.Join(dir, "native.sqlite")}
	if _, err := p.Call(NextRequest{Op: "ping"}); err != nil {
		p.Close()
		return nil, fmt.Errorf("start Next: %w", err)
	}
	return p, nil
}

func (p *NextProcess) start() error {
	cmd := exec.Command(p.node, "--disable-warning=ExperimentalWarning", p.script, p.file)
	if p.started {
		cmd.Args = append(cmd.Args, "--resume")
	}
	// No agent environment, login variables, Node options or management token.
	cmd.Env = []string{}
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	p.started = true
	p.cmd, p.stdin, p.replies = cmd, in, json.NewDecoder(out)
	return nil
}

func (p *NextProcess) Call(req NextRequest) (NextReply, error) {
	return p.call(req, p.exchange)
}

func (p *NextProcess) exchange(req, reply any) error {
	if p.cmd == nil {
		if err := p.start(); err != nil {
			return fmt.Errorf("run Next: %w", err)
		}
	}
	child := p.cmd.Process
	timer := time.AfterFunc(5*time.Second, func() { _ = child.Kill() })
	defer timer.Stop()
	if json.NewEncoder(p.stdin).Encode(req) != nil || p.replies.Decode(reply) != nil {
		p.stop()
		return errNextUnavailable
	}
	return nil
}

func (p *NextProcess) stop() {
	if p.cmd == nil {
		return
	}
	child := p.cmd.Process
	timer := time.AfterFunc(2*time.Second, func() { _ = child.Kill() })
	defer timer.Stop()
	_ = p.stdin.Close()
	_ = p.cmd.Wait()
	p.cmd = nil
}

func (p *NextProcess) Close() {
	p.drain()
	p.mu.Lock()
	p.stop()
	p.mu.Unlock()
}
