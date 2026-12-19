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
	mu                 sync.Mutex // protects admission and the waiting tail, not pipe I/O
	tail               *nextBatch
	node, script, file string
	cmd                *exec.Cmd
	stdin              io.WriteCloser
	replies            *json.Decoder
	closed, started    bool
}

// Only adjacent opens already waiting for the pipe can share a transaction.
// The first caller owns the exchange and closes done after publishing replies.
type nextBatch struct {
	done    chan struct{}
	opens   []NextRequest
	replies []NextReply
	err     error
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
	if p.closed {
		p.mu.Unlock()
		return NextReply{}, errNextUnavailable
	}
	prev := p.tail
	if req.Op == "open" && prev != nil && prev.opens != nil && len(prev.opens) < 64 {
		index := len(prev.opens)
		prev.opens = append(prev.opens, req)
		p.mu.Unlock()
		<-prev.done
		return prev.result(index)
	}
	b := &nextBatch{done: make(chan struct{})}
	if prev != nil && req.Op == "open" {
		b.opens = []NextRequest{req}
	}
	p.tail = b
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		if p.tail == b {
			p.tail = nil
		}
		close(b.done)
		p.mu.Unlock()
	}()

	if prev != nil {
		<-prev.done
		p.mu.Lock()
		opens := b.opens
		b.opens = nil // seal before writing, later requests wait their turn
		p.mu.Unlock()
		if len(opens) > 1 {
			b.err = p.exchange(opens, &b.replies)
			if b.err == nil && len(b.replies) != len(opens) {
				b.err = errNextUnavailable
			}
			return b.result(0)
		}
	}

	var reply NextReply
	err := p.exchange(req, &reply)
	if errors.Is(err, errNextUnavailable) {
		// A lost pipe can hide a committed write. Only repeat reads and the
		// revision-checked finish: the queue never emits a second receipt.
		switch req.Op {
		case "finish", "ping", "list", "current", "read":
			reply = NextReply{}
			err = p.exchange(req, &reply)
			reply.replayed = true
		}
	}
	if err != nil {
		return NextReply{}, err
	}
	return nextResult(reply)
}

func (b *nextBatch) result(i int) (NextReply, error) {
	if b.err != nil {
		return NextReply{}, b.err
	}
	return nextResult(b.replies[i])
}

func nextResult(reply NextReply) (NextReply, error) {
	if !reply.OK {
		if reply.Reply != "" {
			return reply, errNextRejected
		}
		return NextReply{}, errNextUnavailable
	}
	return reply, nil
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

// Close releases the database before the process hands off the instance lock.
func (p *NextProcess) Close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.closed = true
	tail := p.tail
	p.mu.Unlock()
	if tail != nil {
		<-tail.done
	}
	p.mu.Lock()
	p.stop()
	p.mu.Unlock()
}
