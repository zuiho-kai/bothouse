package core

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// commands are exact. They do not participate in the prefix table: adding a
// "next" prefix would change an existing user's /ne shortcut.
func nativeCommand(text string) string {
	fields := strings.Fields(text)
	if len(fields) > 0 {
		switch fields[0] {
		case "/确认", "/放弃", "/后台", "/改口", "/取消", "/结果", "/进度", "/验收":
			return fields[0][1:]
		}
	}
	return ""
}

type nativeOrders struct {
	intakes  map[string]*nextIntake
	mu       sync.Mutex
	draining atomic.Bool
	running  map[string]*nativeOrder
}

type nativeOrder struct {
	authorDir string // published under nativeOrders.mu for an in-flight revision
	draftDir  string

	file     *FileAttachment
	plan     *nextPlan
	step     *nextStep
	e        *Engine
	platform Platform
	source   NextReplySource
	msg      Message
	route    messageRoute
	cmd      string
	id       string
	revision int
	stop     chan struct{}
	usage    map[string]int
	query    *NextRequest
}

type nativeOrderKey struct{}

func (o *nativeOrder) allowed() bool {
	select {
	case <-o.stop:
		return false
	default:
	}
	e, m := o.e, &o.msg
	if e.ctx.Err() != nil || e.IsPaused() || e.isChatDenied(m.SessionKey, nil) || !o.source.NextReplyAllowed(m) {
		return false
	}
	count := 0
	for _, p := range e.platforms {
		if p.Name() == m.Platform {
			if p != o.platform {
				return false
			}
			count++
		}
	}
	if count != 1 {
		return false
	}
	e.userRolesMu.RLock()
	disabled, roles := e.disabledCmds, e.userRoles
	e.userRolesMu.RUnlock()
	if roles != nil {
		if r := roles.ResolveRole(m.UserID); r != nil {
			disabled = r.DisabledCmds
		}
	}
	if (o.cmd == "确认" || o.plan != nil) && (!o.canDevelop() || disabled["后台"]) {
		return false
	}
	return !disabled["next"] && !disabled[o.cmd] && !(o.cmd == "改口" && disabled["后台"])
}

// A send can wait behind unrelated traffic. Validate the exact source and the
// current revision after that wait, immediately before using the original reply.
func (o *nativeOrder) reply(text string, final bool) bool {
	if text == "" || o.e.waitOutgoing(o.platform) != nil || !o.allowed() {
		return false
	}
	if final && !o.waitForFollowup() {
		return false
	}
	if o.query != nil {
		current, err := o.e.next.Call(*o.query)
		if err != nil || current.Reply != text {
			return false // never replace an obsolete query with a second automatic result
		}
	} else if final || (o.id != "" && o.revision > 0 && o.stop == nil) {
		req := o.request("current")
		if !final {
			req.Kind = "revision"
		}
		current, err := o.e.next.Call(req)
		if err != nil || !current.Run {
			return false
		}
	}
	if !o.allowed() {
		return false
	}
	stage := "ack"
	if final {
		stage = "final"
	}
	ctx := WithNextDelivery(o.e.ctx, o.msg.MessageID, stage)
	if o.id != "" {
		ctx = context.WithValue(ctx, nextReceiptKey{}, nextTarget{ID: o.id, Revision: o.revision})
	}
	if final && o.file != nil && (o.msg.Direct || (o.plan != nil && o.plan.ChannelFile && o.msg.Platform == "discord")) {
		ctx = context.WithValue(ctx, nextAttachmentKey{}, o.file)
	}
	if err := o.platform.Reply(ctx, o.msg.ReplyCtx, text); err != nil {
		slog.Warn("next: reply not confirmed", "project", o.e.name, "revision", o.revision)
		return false
	}
	if final || (o.query != nil && o.cmd == "结果" && o.id != "") {
		req := o.request("received")
		if !final {
			req.Kind = "query"
		}
		if _, err := o.e.next.Call(req); err != nil {
			slog.Warn("next: receipt mark unavailable", "project", o.e.name)
		}
	}
	return true
}

// The websocket reader also delivers acknowledgements. Let it return before
// waiting for the receipt, but preserve command order at the queue boundary.
func (o *nativeOrder) respond(text string, run bool) {
	if !o.e.startMessageWorker(func() {
		ack := o.reply(text, false)
		if run {
			if ack {
				o.execute()
			} else {
				o.cancel()
				o.release()
			}
		}
	}) && run {
		o.cancel()
		o.release()
	}
}

func (o *nativeOrder) request(op string) NextRequest {
	return NextRequest{Op: op, Project: o.e.name, ID: o.id, Revision: o.revision}
}

// Only a live adapter can attest the original message. Never reinterpret an
// alias, quoted text, an imported conversation or a timer as an order.
func handleNativeOrder(e *Engine, p Platform, m *Message, route messageRoute) bool {
	if e.next == nil {
		return false
	}
	cmd := nativeCommand(m.Content)
	if cmd == "" {
		return false
	}
	source, ok := p.(NextReplySource)
	if !ok {
		return false
	}
	if _, custom := e.commands.Resolve(cmd); custom || e.skills.Resolve(cmd) != nil {
		return false
	}
	if !m.nativeOrigin || m.FromBot || m.Guest || m.TaskForum != nil || m.authorization != nil || m.UserID == "" || m.MessageID == "" || m.SessionKey == "" || strings.ContainsAny(m.MessageID, " \r\n\t") {
		return true
	}
	o := &nativeOrder{e: e, platform: p, source: source, msg: *m, route: route, cmd: cmd}
	if !o.allowed() {
		return true
	}
	if e.matchBannedWord(m.Content) != "" {
		o.respond(e.i18n.T(MsgBannedWordBlocked), false)
		return true
	}
	if why := workspaceTurnRefused(e, m.SessionKey, turnTriggerOf(m), false); why != "" {
		o.respond(why, false)
		return true
	}
	req := NextRequest{Op: "command", Project: e.name, Platform: m.Platform, Session: m.SessionKey,
		User: m.UserID, Event: m.MessageID, Agent: route.agent.Name(), Text: m.Content}
	if cmd == "改口" {
		req.CanDevelop = o.canDevelop()
	}
	o.submit(req)
	return true
}

// Both command and model-selected actions enter the same admission, cancellation,
// acknowledgement and execution path. The original message never changes.
func (o *nativeOrder) submit(req NextRequest) {
	e, m, cmd := o.e, &o.msg, o.cmd
	// Serialize queue mutation and cancellation only. No model or network wait
	// under this lock. Two different people in one channel have distinct owners.
	orders := &e.relaySessions.orders
	orders.mu.Lock()
	if nextAdmissionHeld(e, cmd) {
		orders.mu.Unlock()
		o.respond("正在切换服务，未接收新任务或改口。请稍后重发。", false)
		return
	}
	answer, err := e.next.Call(req)
	if err == nil && answer.ID != "" {
		o.id, o.revision, o.plan = answer.ID, answer.Revision, answer.Plan
	}
	if err == nil && answer.ID != "" && (answer.Run || cmd == "取消") {
		if prev := orders.running[answer.ID]; prev != nil {
			if answer.Run && req.Op == "follow" && req.Action == "revise" && prev.revision+1 == o.revision {
				o.draftDir = prev.authorDir
			}
			close(prev.stop)
			delete(orders.running, answer.ID)
		}
		if answer.Run {
			o.stop = make(chan struct{})
			if orders.running == nil {
				orders.running = make(map[string]*nativeOrder)
			}
			orders.running[o.id] = o
		}
	}
	orders.mu.Unlock()
	if err != nil {
		o.respond("任务队列未确认，请稍后问我进度。", false)
		return
	}
	if answer.Reply == "" {
		return
	}
	// This command is independent of any earlier turn still running in the
	// same channel. Do not mark the active turn or advance the channel cursor.
	if req.Op == "command" && e.turnJournalStore() != nil {
		appendAnswered(e, m.SessionKey, []string{m.MessageID})
	}
	if cmd == "进度" || cmd == "结果" {
		req.Op = "read"
		o.query = &req
	}
	o.respond(answer.Reply, answer.Run)
}

func (o *nativeOrder) release() {
	orders := &o.e.relaySessions.orders
	orders.mu.Lock()
	defer orders.mu.Unlock()
	if orders.running[o.id] == o {
		delete(orders.running, o.id)
	}
}

func (o *nativeOrder) cancel() {
	req := o.request("finish")
	req.Status = "cancelled"
	if _, err := o.e.next.Call(req); err != nil {
		slog.Warn("next: could not record cancellation")
	}
}

func (o *nativeOrder) execute() {
	defer o.release()
	if !o.allowed() {
		o.cancel()
		return
	}
	claim, err := o.e.next.Call(o.request("claim"))
	if err != nil {
		o.reply("领取未确认，请稍后问我进度。", false)
		return
	}
	if !claim.Run {
		return
	}
	if !o.allowed() {
		o.cancel()
		return
	}
	// Native relays already bind the role, workspace, knowledge, session and
	// quota. Never grant an extra permission to a background model request.
	ctx := context.WithValue(o.e.ctx, discussionPermissionKey{}, true)
	ctx = context.WithValue(ctx, nativeOrderKey{}, o)
	session := fmt.Sprintf("relay:next:%s:%d", o.id, o.revision)
	if o.e.maxTurnTime > 0 {
		timer := time.AfterFunc(o.e.maxTurnTime, func() {
			orders := &o.e.relaySessions.orders
			orders.mu.Lock()
			defer orders.mu.Unlock()
			if orders.running[o.id] == o {
				close(o.stop)
				delete(orders.running, o.id)
			}
		})
		defer timer.Stop()
	}
	finish := o.request("finish")
	var result string
	var runErr error
	if claim.Plan != nil {
		start := time.Now()
		o.plan = claim.Plan
		metrics := &nextMetrics{}
		for _, step := range []*nextStep{claim.Plan.Intake, claim.Plan.Followup} {
			if step != nil {
				metrics.Steps = append(metrics.Steps, *step)
				metrics.Elapsed += step.Elapsed
			}
		}
		result, runErr = o.develop(ctx, session, claim.Text, metrics)
		metrics.Elapsed += time.Since(start).Milliseconds()
		finish.Metrics = metrics
		finish.Usage = metrics.usage()
	} else {
		result, runErr = o.e.handleTrackedRelay(ctx, o.e.name, o.msg.SessionKey, o.msg.SessionKey, claim.Text, o.route.agent, o.route.sessions, session, true, o.stop, nil)
		finish.Usage = o.usage
	}
	if runErr != nil || strings.TrimSpace(result) == "" || result == "(empty response)" {
		finish.Status, finish.Reason = "failed", "执行端没有返回可核对的结果。"
		if runErr != nil && claim.Plan != nil {
			finish.Reason = runErr.Error()
		}
	} else {
		finish.Status, finish.Result = "done", result
	}
	// Let an in-flight change supersede this version before it becomes terminal.
	// Always submit finish so a superseded attempt can still report its usage.
	o.waitForFollowup()
	reply, err := o.e.next.Call(finish)
	if err == nil && reply.replayed && reply.Reply == "" && o.allowed() {
		// Only this execution owns delivery. A retried finish returns no
		// text when the first child committed before its pipe broke. Read
		// back the saved receipt and still recheck the revision at send time.
		reply, err = o.e.next.Call(NextRequest{Op: "read", Project: o.e.name, Platform: o.msg.Platform,
			Session: o.msg.SessionKey, User: o.msg.UserID, Event: o.msg.MessageID, Agent: o.route.agent.Name(), Kind: "delivery", Text: "/结果 #" + o.id})
	}
	if err != nil {
		slog.Warn("next: completion not confirmed", "project", o.e.name)
		return
	}
	if reply.Reply != "" {
		o.reply(reply.Reply, true)
	}
}
