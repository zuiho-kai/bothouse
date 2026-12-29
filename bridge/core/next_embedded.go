package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
)

// EmbeddedNext owns the in-process scheduler and its single SQLite database.
// Only short queue operations are serialized. No platform or model I/O runs here.
type EmbeddedNext struct {
	nextCalls
	js interface {
		Call([]byte) ([]byte, error)
		Close()
	}
}

func (p *EmbeddedNext) Call(req NextRequest) (NextReply, error) {
	return p.call(req, p.exchange)
}

func (p *EmbeddedNext) exchange(request, reply any) error {
	raw, err := json.Marshal(request)
	if err != nil {
		return fmt.Errorf("encode Next request: %w", err)
	}
	result, err := p.js.Call(raw)
	if err != nil {
		return fmt.Errorf("%w: %w", errNextUnavailable, err)
	}
	if err := json.Unmarshal(result, reply); err != nil {
		return fmt.Errorf("%w: invalid response: %w", errNextUnavailable, err)
	}
	return nil
}

// Close drains accepted operations before releasing the database for handover.
func (p *EmbeddedNext) Close() {
	p.drain()
	p.js.Close()
}

type nextCalls struct {
	mu     sync.Mutex
	tail   *nextBatch
	closed bool
}

// Only adjacent opens already waiting for the queue can share a transaction.
// The first caller owns the exchange and closes done after publishing replies.
type nextBatch struct {
	done    chan struct{}
	opens   []NextRequest
	replies []NextReply
	err     error
}

var errNextUnavailable = errors.New("Next scheduler unavailable")
var errNextRejected = errors.New("Next request rejected")

func (p *nextCalls) call(req NextRequest, exchange func(any, any) error) (NextReply, error) {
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
			b.err = exchange(opens, &b.replies)
			if b.err == nil && len(b.replies) != len(opens) {
				b.err = errNextUnavailable
			}
			return b.result(0)
		}
	}

	var reply NextReply
	err := exchange(req, &reply)
	if errors.Is(err, errNextUnavailable) {
		// A dispatcher error can follow a committed transaction. Only retry
		// reads or revision-checked completion, never admission or a clock tick.
		switch req.Op {
		case "finish", "ping", "list", "current", "read", "revisions":
			reply = NextReply{}
			err = exchange(req, &reply)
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

func (p *nextCalls) drain() {
	p.mu.Lock()
	p.closed = true
	tail := p.tail
	p.mu.Unlock()
	if tail != nil {
		<-tail.done
	}
}
