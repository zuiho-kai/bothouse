package core

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

// Show the product while it is judged (user 12-01 「做」: 「所有成品一出来就先贴给你，标『验收中』。PR、文档、
// 片子都这样，你不用等验收那一圈走完。」). holdReportForLead keeps the four-part report for the lead as
// before; the product itself (images, videos, files, and the report's first lines for a link or a
// document) goes to the task's chat channel at once, marked 「验收中」. The lead's verdict follows
// as its own line: 「#号 验收通过」 on the released report, 「#号 已打回：…」 when it is sent back.

// These are package functions, not Engine methods (engine_shape_test.go ratchet): e is the
// engine that holds the record, passed in.

// shownMark is the mark _show.py (collaboration/local) reads in held-media/<id>/: the product was
// already posted, so ws-forward's and ws-pass's local hooks do not post it a second time.
const shownMark = ".shown-to-user"

// reportLinkRe: any web link in a report (a PR, a published page, a shared document).
var reportLinkRe = regexp.MustCompile(`https?://\S+`)

// heldReportHasProduct: something the user can look at came back with this handback.
func heldReportHasProduct(sessionKey, body string, item *teamTaskBoardItem, imgs []ImageAttachment, files []FileAttachment) bool {
	if len(imgs)+len(files) > 0 || reportLinkRe.MatchString(body) {
		return true
	}
	if len(reportNamedImages(body)) > 0 || len(exitDocPaths(body, item)) > 0 {
		return true
	}
	return len(exitFilesFor(sessionKey, body, item, nil, false)) > 0
}

// showHeldWanted: the held report's product goes to the user now. A report waiting outside is
// progress, not a product; test and probe tasks post nothing (same rule as _show.py).
func showHeldWanted(sessionKey, body string, item *teamTaskBoardItem, waiting bool, imgs []ImageAttachment, files []FileAttachment) bool {
	if waiting || item == nil || isTestWorkTitle(item.What) || isTestWorkTitle(item.Short) {
		return false
	}
	return heldReportHasProduct(sessionKey, body, item, imgs, files)
}

// showingHeadline is the first line of the 「验收中」 post.
func showingHeadline(hid int, name string) string {
	return fmt.Sprintf("🔍 验收中 #%d「%s」：成品先给你看，验收结论随后补，不用回。", hid, name)
}

// showingText is the 「验收中」 post: the headline, then what was done and what is given (the chat
// copy of the four parts without its ③ head), or the report's first lines when it has none.
func showingText(hid int, name, hline, body string) string {
	out := showingHeadline(hid, name)
	full := spaceExitLines(heldHeadlineText(name, hline, false))
	if done := chatDoneText(name, full, false, false); done != "" {
		done = strings.TrimPrefix(done, "③做完【"+name+"】")
		return out + "\n做了什么：" + done
	}
	head, _ := team.ExitSplit(body)
	lines := strings.Split(strings.TrimSpace(head), "\n")
	if len(lines) > 6 {
		lines = lines[:6]
	}
	return out + "\n" + strings.Join(lines, "\n")
}

func clearReportShown(e *Engine, key string) {
	e.teamExit.mu.Lock()
	defer e.teamExit.mu.Unlock()
	if rec := e.loadReportsLocked()[key]; rec != nil && !rec.delivered() {
		rec.ShownAt = time.Time{}
		e.saveReportsLocked()
	}
}

// showHeldReport posts the product of held report key to its chat channel once, marked 「验收中」.
// e is the engine that holds the record (the acceptor); markDir is held-media/<id>/ where the
// workspace engine saved the attachments for the lead.
func showHeldReport(e *Engine, ctx context.Context, p Platform, key, markDir string, imgs []ImageAttachment, files []FileAttachment) {
	e.teamExit.mu.Lock()
	rec := e.loadReportsLocked()[key]
	if rec == nil || !rec.Held || rec.delivered() || !rec.ShownAt.IsZero() {
		e.teamExit.mu.Unlock()
		return
	}
	rec.ShownAt = time.Now()
	e.saveReportsLocked()
	cp := *rec
	e.teamExit.mu.Unlock()
	rcr, ok := p.(ReplyContextReconstructor)
	if !ok {
		clearReportShown(e, key)
		return
	}
	rc, err := rcr.ReconstructReplyCtx(cp.Platform + ":" + cp.Chat)
	if err != nil {
		clearReportShown(e, key)
		slog.Warn("report show: chat unreachable; product not shown", "board_item", cp.Board, "chat", cp.Chat, "error", err)
		return
	}
	// 🔍 验收中 card and its attachments are system posts: they follow aux_channels to the log channel (12-08).
	rc = markSystemNotice(p, rc)
	if octx, err := e.turnOutputContext(cp.Authorization); err == nil {
		ctx = octx
	}
	item := e.boardItemByID(cp.Board)
	name := fmt.Sprintf("#%d", cp.Board)
	if item != nil {
		name = teamTaskBoardShort(*item)
	}
	if err := e.sendRenderedWithContext(ctx, p, rc, showingText(cp.Board, name, cp.Headline, cp.Body)); err != nil {
		clearReportShown(e, key)
		slog.Warn("report show: the 验收中 post failed", "board_item", cp.Board, "error", err)
		return
	}
	// postedMedia (content hash) keeps ws-pass from posting the same pictures and files again.
	e.postHeldImages(ctx, p, rc, cp.Chat, cp.Board, imgs, cp.Body, nil)
	e.postExitFiles(ctx, p, rc, exitImageChat(p.Name(), cp.Chat), cp.Board, exitFilesFor(cp.Session, cp.Body, item, files, false), nil)
	if markDir != "" {
		if err := os.MkdirAll(markDir, 0o700); err == nil {
			_ = os.WriteFile(filepath.Join(markDir, shownMark), []byte(showingHeadline(cp.Board, name)), 0o600)
		}
	}
	slog.Info("report show: product posted while the lead judges it", "board_item", cp.Board, "chat", cp.Chat)
}

// heldReleaseLine returns the single-line verdict header when a report's summary and links were
// already posted in the 「验收中」 message, so releasing it does not duplicate them.
func heldReleaseLine(rec pendingReport, name string, unchecked bool) string {
	if rec.ShownAt.IsZero() || rec.Board <= 0 {
		return ""
	}
	tag := "验收通过"
	if unchecked {
		tag = leadUncheckedMark
	}
	if name != "" && name != fmt.Sprintf("#%d", rec.Board) {
		return fmt.Sprintf("#%d %s「%s」", rec.Board, tag, name)
	}
	return fmt.Sprintf("#%d %s", rec.Board, tag)
}

// rejectBrief: the first sentence of a rejection, for the chat channel.
func rejectBrief(why string) string {
	s := strings.Join(strings.Fields(why), " ")
	s = strings.TrimPrefix(strings.TrimPrefix(s, "打回："), "打回:")
	if i := strings.IndexAny(s, "。！？\n"); i > 0 {
		s = s[:i]
	}
	r := []rune(strings.TrimSpace(s))
	if len(r) > 80 {
		r = append(r[:80], '…')
	}
	return string(r)
}

// tellShownRejected posts 「#号 已打回：原因」 in the chat channel of a rejected report whose product
// the user already saw marked 「验收中」.
func tellShownRejected(e *Engine, rec pendingReport, why string) {
	if rec.ShownAt.IsZero() || rec.Board <= 0 {
		return
	}
	var p Platform
	for _, x := range e.platforms {
		if x != nil && x.Name() == rec.Platform {
			p = x
			break
		}
	}
	rcr, ok := p.(ReplyContextReconstructor)
	if p == nil || !ok {
		return
	}
	rc, err := rcr.ReconstructReplyCtx(rec.Platform + ":" + rec.Chat)
	if err != nil {
		slog.Warn("report show: chat unreachable; rejection not told", "board_item", rec.Board, "error", err)
		return
	}
	ctx := e.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if octx, err := e.turnOutputContext(rec.Authorization); err == nil {
		ctx = octx
	}
	rc = markSystemNotice(p, rc) // the 打回 line is a system post: aux_channels log channel (12-08)
	text := fmt.Sprintf("#%d 已打回：%s", rec.Board, rejectBrief(why))
	if err := e.sendRenderedWithContext(ctx, p, rc, text); err != nil {
		slog.Warn("report show: rejection post failed", "board_item", rec.Board, "error", err)
	}
}
