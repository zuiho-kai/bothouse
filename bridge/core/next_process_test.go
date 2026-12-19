package core

import (
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func nativeTestQueue(t *testing.T) *NextProcess {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node 24 required for the native queue")
	}
	script := filepath.Join("..", "..", "next", "runtime", "serve.mjs")
	p, err := StartNextRuntime(node, script, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

func claimNativeTestOrder(t *testing.T, p *NextProcess) NextRequest {
	t.Helper()
	order, err := p.Call(NextRequest{Op: "command", Project: "test", Agent: "worker", Platform: "chat",
		Session: "room", User: "person", Event: "1", Text: "/后台 整理账单"})
	if err != nil || !order.Run {
		t.Fatalf("order: %+v, %v", order, err)
	}
	req := NextRequest{Op: "claim", Project: "test", ID: order.ID, Revision: order.Revision}
	if claim, err := p.Call(req); err != nil || !claim.Run {
		t.Fatalf("claim: %+v, %v", claim, err)
	}
	req.Op, req.Status, req.Result = "finish", "done", "合计 140 元"
	return req
}

func TestNextProcessResumesBeforeFirstCompletion(t *testing.T) {
	p := nativeTestQueue(t)
	finish := claimNativeTestOrder(t, p)
	if err := p.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	result, err := p.Call(finish)
	if err != nil || !strings.Contains(result.Reply, finish.Result) {
		t.Fatalf("first finish after child exit: %q, %v", result.Reply, err)
	}
	if again, err := p.Call(finish); err != nil || again.Reply != "" {
		t.Fatalf("duplicate receipt: %+v, %v", again, err)
	}
	for _, op := range []string{"ping", "list", "current", "read"} {
		if err := p.cmd.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		req := NextRequest{Op: op, Project: finish.Project, ID: finish.ID, Revision: finish.Revision}
		if op == "read" {
			req = NextRequest{Op: op, Project: finish.Project, Agent: "worker", Platform: "chat",
				Session: "room", User: "person", Event: "2", Text: "/结果 #" + finish.ID}
		}
		reply, err := p.Call(req)
		if err != nil || !reply.OK || op == "current" && !reply.Run ||
			op == "read" && !strings.Contains(reply.Reply, finish.Result) ||
			op == "list" && strings.Count(string(reply.Rows), finish.Result) != 1 {
			t.Fatalf("read after child exit: %s %+v, %v", op, reply, err)
		}
	}
}

// The child committed the operation. Lose the acknowledgement before it
// reaches the caller, so a retry cannot assume the original write failed.
type nextLostReply struct {
	io.WriteCloser
	replies *json.Decoder
	first   NextReply
}

func (w *nextLostReply) Write(b []byte) (int, error) {
	n, err := w.WriteCloser.Write(b)
	if err != nil {
		return n, err
	}
	if err = w.replies.Decode(&w.first); err != nil {
		return n, err
	}
	return n, io.ErrUnexpectedEOF
}

func TestNextProcessLostAcknowledgement(t *testing.T) {
	p := nativeTestQueue(t)
	finish := claimNativeTestOrder(t, p)
	lost := &nextLostReply{WriteCloser: p.stdin, replies: p.replies}
	p.stdin = lost
	replayed, err := p.Call(finish)
	if !strings.Contains(lost.first.Reply, finish.Result) || err != nil || !replayed.OK || replayed.Reply != "" {
		t.Fatalf("committed finish: %+v, replay %+v, %v", lost.first, replayed, err)
	}
	list, err := p.Call(NextRequest{Op: "list", Project: finish.Project})
	if err != nil || strings.Count(string(list.Rows), finish.Result) != 1 {
		t.Fatalf("stored result: %s, %v", list.Rows, err)
	}
	lost = &nextLostReply{WriteCloser: p.stdin, replies: p.replies}
	p.stdin = lost
	_, err = p.Call(NextRequest{Op: "open", Project: "test", Kind: "chat", Event: "one", Agent: "worker"})
	if !lost.first.Run || !errors.Is(err, errNextUnavailable) || p.cmd != nil {
		t.Fatalf("an ambiguous dispatch was replayed: %+v, %v", lost.first, err)
	}
}
