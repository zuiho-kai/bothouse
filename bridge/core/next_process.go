package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

// NextProcess serializes the short SQLite operations of all projects on one
// private pipe. Native execution and network delivery never hold its lock.
type NextProcess struct {
	mu                 sync.Mutex
	node, script, file string
	cmd                *exec.Cmd
	stdin              io.WriteCloser
	replies            *json.Decoder
	closed, started    bool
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

var errNextUnavailable = errors.New("Next scheduler unavailable")
var errNextRejected = errors.New("Next request rejected")

func (p *NextProcess) Call(req NextRequest) (NextReply, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return NextReply{}, errNextUnavailable
	}
	reply, err := p.exchange(req)
	if errors.Is(err, errNextUnavailable) {
		// A lost pipe can hide a committed write. Only repeat reads and the
		// revision-checked finish: the queue never emits a second receipt.
		switch req.Op {
		case "finish", "ping", "list", "current", "read":
			reply, err = p.exchange(req)
			reply.replayed = true
		}
	}
	if err != nil {
		return NextReply{}, err
	}
	if !reply.OK {
		if reply.Reply != "" {
			return reply, errNextRejected
		}
		return NextReply{}, errNextUnavailable
	}
	return reply, nil
}

func (p *NextProcess) exchange(req NextRequest) (NextReply, error) {
	if p.cmd == nil {
		if err := p.start(); err != nil {
			return NextReply{}, fmt.Errorf("run Next: %w", err)
		}
	}
	child := p.cmd.Process
	timer := time.AfterFunc(5*time.Second, func() { _ = child.Kill() })
	defer timer.Stop()
	var reply NextReply
	if json.NewEncoder(p.stdin).Encode(req) != nil || p.replies.Decode(&reply) != nil {
		p.stop()
		return NextReply{}, errNextUnavailable
	}
	return reply, nil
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

// Close releases the database before the process hands off the instance lock.
func (p *NextProcess) Close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	p.stop()
}
