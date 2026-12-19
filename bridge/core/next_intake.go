package core

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// A proposal can only describe the current, authenticated human message.
// No project, destination, command, file contents or replacement brief in the tool.
type nextPlan struct {
	Reference string    `json:"reference,omitempty"`
	Lead      string    `json:"lead"`
	Reviewer  string    `json:"reviewer,omitempty"`
	Criteria  string    `json:"criteria,omitempty"`
	Artifact  string    `json:"artifact,omitempty"`
	Limit     int       `json:"limit"`
	Intake    *nextStep `json:"intake,omitempty"`
}

type nextWorkers interface {
	NextWorkerNames() []string
	NewNextWorker(name, dir string, review bool) (Agent, error)
}

type nextIntake struct {
	order nativeOrder
	names []string
	plan  *nextPlan
}

func beginNextIntake(e *Engine, p Platform, m *Message, agent Agent, key string) (*nextIntake, string) {
	if e.next == nil || !m.nativeOrigin || m.FromBot || m.Guest || m.TaskForum != nil || m.authorization != nil || m.inputTurn != nil || m.Reference != nil || m.MessageID == "" || m.UserID == "" || m.SessionKey != key || m.resumedFrom != "" {
		return nil, ""
	}
	source, ok := p.(NextReplySource)
	if !ok {
		return nil, ""
	}
	workers, ok := agent.(nextWorkers)
	if !ok {
		return nil, ""
	}
	raw := *m
	raw.Content = strings.TrimSpace(userTextOf(m))
	if raw.Content == "" || strings.HasPrefix(raw.Content, "/") || strings.HasPrefix(raw.Content, "!") {
		return nil, ""
	}
	in := &nextIntake{order: nativeOrder{e: e, platform: p, source: source, msg: raw, cmd: "后台", route: messageRoute{agent: agent}}}
	if !in.order.allowed() || !in.order.canDevelop() {
		return nil, ""
	}
	in.names = workers.NextWorkerNames()
	if len(in.names) == 0 {
		return nil, ""
	}
	token := rand.Text()
	orders := &e.relaySessions.orders
	orders.mu.Lock()
	if orders.intakes == nil {
		orders.intakes = make(map[string]*nextIntake)
	}
	orders.intakes[token] = in
	orders.mu.Unlock()
	return in, token
}

func (o *nativeOrder) canDevelop() bool {
	src, ok := o.source.(interface{ NextWorkOwner(*Message) bool })
	if !ok {
		return false
	}
	if mode := channelAccessMode(o.e, o.route.agent, o.msg.SessionKey); mode != "" {
		level := AccessLevelOfMode(mode)
		if level != AccessFull && level != AccessEdit {
			return false
		}
	}
	o.e.userRolesMu.RLock()
	named := o.e.adminFrom != "" && o.e.adminFrom != "*"
	o.e.userRolesMu.RUnlock()
	return src.NextWorkOwner(&o.msg) || (named && o.e.isAdmin(o.msg.UserID))
}

func (in *nextIntake) instruction(token string) string {
	return fmt.Sprintf("[Next %s] For this person's new development, background, later-delivery or independent code review request, ONLY call the bothouse MCP tool propose_work once with this ticket before any work (ticket is the value after Next), then reply NO_REPLY. The bridge shows the confirmation. Do not propose for quotes, cancellations, hypothetical or negated orders. Chat normally otherwise. For review with a user-specified absolute source path, copy that exact path into reference. Available CLI identifiers: %s. Default %s.\n", token, strings.Join(in.names, ", "), in.order.route.agent.Name())
}

func proposeNextWork(_ context.Context, call TapCall) (string, error) {
	var args struct {
		Reference string `json:"reference"`
		Ticket    string `json:"ticket"`
		Lead      string `json:"lead"`
		Reviewer  string `json:"reviewer"`
		Artifact  string `json:"artifact"`
		Criteria  string `json:"criteria"`
		Repair    bool   `json:"repair"`
	}
	d := json.NewDecoder(strings.NewReader(string(call.Args)))
	d.DisallowUnknownFields()
	if err := d.Decode(&args); err != nil || call.Engine == nil {
		return "", errors.New("invalid proposal")
	}
	orders := &call.Engine.relaySessions.orders
	orders.mu.Lock()
	defer orders.mu.Unlock()
	in := orders.intakes[args.Ticket]
	if in == nil || in.order.msg.SessionKey != call.Caller.SessionKey || in.plan != nil {
		return "", errors.New("no matching open human turn")
	}
	plan := &nextPlan{Lead: args.Lead, Reviewer: args.Reviewer, Artifact: args.Artifact, Criteria: args.Criteria, Limit: 1}
	if !slices.Contains(in.names, plan.Lead) || strings.TrimSpace(plan.Criteria) == "" {
		return "", errors.New("choose an available author and concrete acceptance criteria")
	}
	if plan.Reviewer != "" {
		if !slices.Contains(in.names, plan.Reviewer) || plan.Reviewer == plan.Lead || plan.Artifact == "" {
			return "", errors.New("review requires a different available worker and a deliverable filename")
		}
		if ref := args.Reference; ref != "" {
			if !filepath.IsAbs(ref) || filepath.Clean(ref) != ref || ref == "/" || strings.ContainsAny(ref, "\x00\r\n") || !strings.Contains(in.order.msg.Content, ref) {
				return "", errors.New("reference must be an absolute source path from this message")
			}
			plan.Reference = ref
		}
		plan.Limit = 2
		if args.Repair {
			plan.Limit = 4
		}
	} else if args.Repair {
		return "", errors.New("repair requires independent review")
	}
	if plan.Artifact != "" && (!filepath.IsLocal(plan.Artifact) || strings.HasPrefix(plan.Artifact, ".") || strings.ContainsAny(plan.Artifact, "\"/\\\x00\t\r\n")) {
		return "", errors.New("expected one plain filename")
	}
	in.plan = plan
	return "Proposal recorded for this turn. No work started. Reply NO_REPLY.", nil
}

func endNextIntake(e *Engine, token string) {
	orders := &e.relaySessions.orders
	orders.mu.Lock()
	delete(orders.intakes, token)
	orders.mu.Unlock()
}

// Replace the model's acknowledgement with the queue's exact preview. The
// active chat's reported usage is available only at the terminal event.
func nextPreview(e *Engine, turn *interactiveTurn, event Event) string {
	if e.next == nil || turn.msgID == "" || turn.input != nil {
		return ""
	}
	orders := &e.relaySessions.orders
	orders.mu.Lock()
	var in *nextIntake
	for key, candidate := range orders.intakes {
		m := &candidate.order.msg
		if m.MessageID == turn.msgID && m.SessionKey == turn.sessionKey && candidate.plan != nil {
			in = candidate
			delete(orders.intakes, key)
			break
		}
	}
	orders.mu.Unlock()
	if in == nil {
		return ""
	}
	o := &in.order
	if _, exhausted := QuotaExhaustedReset(event); exhausted || turn.state.isStopped() || event.Error != nil || event.Metadata[MetaResultIsError] == true || event.Metadata[MetaStopBlockedReply] == true {
		return ""
	}
	if !o.allowed() || !o.canDevelop() {
		return "NO_REPLY"
	}
	step := nextStep{Agent: o.route.agent.Name(), Role: "intake", Elapsed: time.Since(turn.turnStart).Milliseconds()}
	step.record(event)
	r, err := e.next.Call(NextRequest{Op: "propose", Project: e.name, Platform: o.msg.Platform, Session: o.msg.SessionKey, User: o.msg.UserID, Event: o.msg.MessageID, Agent: step.Agent, Text: o.msg.Content, Plan: in.plan, Metrics: &nextMetrics{Steps: []nextStep{step}}})
	if err != nil && r.Reply == "" {
		return "未能登记提议，尚未派工。"
	}
	return r.Reply
}
