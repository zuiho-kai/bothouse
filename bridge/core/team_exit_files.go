package core

import (
	"context"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

// Documents go back with a workspace's [report]/[ask], like its images (team_exit_images.go).
// agentm #36 (11-10): the workspace wrote a review report, named its path in the report and
// registered it as the task's output, yet the chat channel got only the text, because the exit
// forward carried images alone; the user could not open a server path (「这个老是不发文件上去」).
// Now the post also carries: the files the workspace sent with `bothouse send --file`, and, when
// the report says it produced a document (see exitDocPaths), the local documents it names by path, when the report names none, the documents the handoff
// file names that were written after the handoff was bound. A report that says it produced a
// document but has no file and no link goes back to the workspace to add one.

// exitFileMaxBytes keeps an attachment under Discord's default 10 MiB upload limit; exitFileMax
// keeps a report that names many evidence files from flooding the channel.
const (
	exitFileMaxBytes = 8 << 20
	exitFileMax      = 5
)

type exitFile struct {
	file FileAttachment
	at   time.Time
}

var exitFileStore = struct {
	m map[string][]exitFile // teamChatKey(workspace session) -> files sent there since the last exit
}{m: map[string][]exitFile{}}

// noteWorkspaceFiles remembers files a workspace session sent in its own channel.
func (e *Engine) noteWorkspaceFiles(sessionKey string, files []FileAttachment) {
	if len(files) == 0 || sessionKey == "" || !e.isTeamWorkspaceChat(sessionKey) {
		return
	}
	key := teamChatKey(sessionKey)
	now := time.Now()
	exitImageStore.mu.Lock()
	defer exitImageStore.mu.Unlock()
	for _, f := range files {
		if len(f.Data) > 0 {
			exitFileStore.m[key] = append(exitFileStore.m[key], exitFile{file: f, at: now})
		}
	}
}

// takeWorkspaceFiles hands over and forgets the files the workspace sent after since; peek keeps them.
func takeWorkspaceFiles(sessionKey string, since time.Time, peek bool) []FileAttachment {
	key := teamChatKey(sessionKey)
	exitImageStore.mu.Lock()
	list := exitFileStore.m[key]
	if !peek {
		delete(exitFileStore.m, key)
	}
	exitImageStore.mu.Unlock()
	var out []FileAttachment
	for _, it := range list {
		if since.IsZero() || !it.at.Before(since) {
			out = append(out, it.file)
		}
	}
	return out
}

// exitDocPathRe: a local path to a document-like file (absolute or ~/). Images are handled by
// exitImagePathRe; source code is not a deliverable and stays a path.
var exitDocPathRe = regexp.MustCompile(`(?i)(?:~/|/)[^\s"'` + "`" + `<>()（）「」，。；：、]*\.(?:md|markdown|txt|pdf|html?|csv|docx?|xlsx?|pptx?)`)

// exitURLRe: a link the user can open (a PR, a page, a gist).
var exitURLRe = regexp.MustCompile(`https?://[^\s<>()（）「」，。；]+`)

// namedDocPaths lists the existing local document files text names, each once, in order.
func namedDocPaths(text string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range exitDocPathRe.FindAllStringIndex(text, -1) {
		if !pathStartsHere(text, m[0]) {
			continue // part of a URL or a longer word, not a local path
		}
		path := team.ExpandHome(text[m[0]:m[1]])
		if seen[path] {
			continue
		}
		seen[path] = true
		st, err := os.Stat(path)
		if err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
			continue
		}
		out = append(out, path)
	}
	return out
}

func readExitFile(path string) (FileAttachment, bool) {
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		return FileAttachment{}, false
	}
	mt := mime.TypeByExtension(strings.ToLower(filepath.Ext(path)))
	if mt == "" {
		mt = http.DetectContentType(data)
	}
	return FileAttachment{MimeType: mt, Data: data, FileName: filepath.Base(path)}, true
}

// notesProducedDocs: the documents the handoff file names that were written after the handoff
// was bound (what this handoff produced), not the handoff itself or its exported words.
func notesProducedDocs(where string, since time.Time) []string {
	notes := readNotes(where)
	if notes == "" || since.IsZero() {
		return nil
	}
	self := team.ExpandHome(strings.TrimSpace(where))
	var out []string
	for _, p := range namedDocPaths(notes) {
		if p == self || strings.HasSuffix(p, ".原话.md") {
			continue
		}
		if st, err := os.Stat(p); err == nil && st.ModTime().After(since) {
			out = append(out, p)
		}
	}
	return out
}

// exitDocPaths is where this exit's documents come from: the ones the body names, else the ones
// its handoff produced — only when the part the user reads says a document was produced. #1404
// (11-10): #1393 and #1399 cited the wiki pages they updated (guomo-magpie.md, deployment.md) as
// records; both went to the user as attachments (「这没必要给我附件」「现在每个都带有点笨了」).
// A document is attached when it is the deliverable (agentm #36: 「完成中文审查报告」), not
// when the report only mentions a page it touched.
func exitDocPaths(body string, item *teamTaskBoardItem) []string {
	head, _ := team.ExitSplit(body)
	if !reportDocClaimRe.MatchString(head) {
		return nil
	}
	if paths := namedDocPaths(body); len(paths) > 0 {
		return paths
	}
	if item == nil {
		return nil
	}
	return notesProducedDocs(item.Where, boundTime(item))
}

// exitFilesFor is what goes back with this exit besides images: kept (files the workspace sent,
// taken earlier) or the ones it sent now, then the documents found by path; each once.
func exitFilesFor(sessionKey, body string, item *teamTaskBoardItem, kept []FileAttachment, take bool) []FileAttachment {
	all := append([]FileAttachment{}, kept...)
	if take {
		all = append(all, takeWorkspaceFiles(sessionKey, boundTime(item), false)...)
	}
	for _, p := range exitVideoPaths(body, item) {
		if f, ok := readExitFile(p); ok {
			all = append(all, f)
		}
	}
	for _, p := range exitDocPaths(body, item) {
		if f, ok := readExitFile(p); ok {
			all = append(all, f)
		}
	}
	linked := exitURLRe.MatchString(body)
	seen := map[string]bool{}
	var out []FileAttachment
	for _, f := range all {
		if linked && !isMediaFile(f) {
			continue // the report links the page this document is on; the user reads it there
		}
		k := f.FileName + "\x00" + strconv.Itoa(len(f.Data))
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, f)
	}
	return filterExitVideos(out)
}

// capExitFiles keeps what one exit post can carry: documents over exitFileMaxBytes and files past
// exitFileMax are left out, and leftOutNote names them in the chat (#2048: they used to be dropped
// with no word, and the user thought every attachment had arrived).
func capExitFiles(files []FileAttachment) (kept []FileAttachment, leftOut []string) {
	for _, f := range files {
		switch {
		case len(f.Data) > exitFileMaxBytes && !isMediaFile(f): // pictures and videos keep going whole, as before
			leftOut = append(leftOut, fmt.Sprintf("%s（%d MiB，超过单个 %d MiB）", f.FileName, (len(f.Data)+(1<<20)-1)>>20, exitFileMaxBytes>>20))
		case len(kept) >= exitFileMax:
			leftOut = append(leftOut, fmt.Sprintf("%s（一次最多附 %d 个）", f.FileName, exitFileMax))
		default:
			kept = append(kept, f)
		}
	}
	return kept, leftOut
}

func leftOutNote(leftOut []string) string {
	return fmt.Sprintf("📎 另有 %d 个文件没附上：%s", len(leftOut), strings.Join(leftOut, "、"))
}

// isMediaFile: pictures, sound and video go to the user even when the report has links (they look
// at screenshots and samples); documents (text, pdf, office, html…) do not. User 11-10: 「附件除非是没有
// 对应的链接才给我，否则不用给我」 — a report with a release page, PR or web link carries no documents.
func isMediaFile(f FileAttachment) bool {
	if isVideoFile(f) {
		return true
	}
	mt := strings.ToLower(f.MimeType)
	if ext := mime.TypeByExtension(strings.ToLower(filepath.Ext(f.FileName))); ext != "" {
		mt = strings.ToLower(ext)
	}
	return strings.HasPrefix(mt, "image/") || strings.HasPrefix(mt, "audio/")
}

func isVideoFile(f FileAttachment) bool {
	mt := strings.ToLower(f.MimeType)
	if ext := mime.TypeByExtension(strings.ToLower(filepath.Ext(f.FileName))); ext != "" {
		mt = strings.ToLower(ext)
	}
	if strings.HasPrefix(mt, "video/") {
		return true
	}
	switch strings.ToLower(filepath.Ext(f.FileName)) {
	case ".mp4", ".mov", ".webm", ".mkv", ".m4v", ".avi":
		return true
	}
	return false
}

var (
	exitVideoRoleRe = regexp.MustCompile(`(?:样片带段号|带段号样片|带段号|段号版|段号|审片版|审片|成片|正片|成品|样片)`)
	exitVideoSepRe  = regexp.MustCompile(`[-_\s.]+`)
)

func isReviewSampleVideo(name string) bool {
	base := strings.TrimSuffix(filepath.Base(name), filepath.Ext(name))
	return strings.Contains(base, "带段号") || strings.Contains(base, "段号") || strings.Contains(base, "审片")
}

func isFinalVideo(name string) bool {
	if isReviewSampleVideo(name) {
		return false
	}
	base := strings.TrimSuffix(filepath.Base(name), filepath.Ext(name))
	return strings.Contains(base, "成片") || strings.Contains(base, "正片") || strings.Contains(base, "成品")
}

func exitVideoPriority(name string) int {
	switch {
	case isReviewSampleVideo(name):
		return 0
	case isFinalVideo(name):
		return 3
	case strings.Contains(strings.TrimSuffix(filepath.Base(name), filepath.Ext(name)), "样片"):
		return 1
	default:
		return 2
	}
}

func exitVideoEditionKey(name string) string {
	base := strings.ToLower(strings.TrimSuffix(filepath.Base(name), filepath.Ext(name)))
	base = exitVideoRoleRe.ReplaceAllString(base, "-")
	var parts []string
	for _, tok := range exitVideoSepRe.Split(base, -1) {
		switch tok {
		case "", "2160p", "1440p", "1080p", "720p", "480p", "4k", "send":
			continue
		}
		parts = append(parts, tok)
	}
	return strings.Join(parts, "-")
}

// filterExitVideos keeps at most one video per edition when posting to the chat channel (#2130):
// when a final cut (成片) is present, numbered review samples (样片带段号) stay local in held-media
// for review instead of being posted alongside the final cut.
func filterExitVideos(files []FileAttachment) []FileAttachment {
	best := map[string]int{}
	hasFinal := false
	for i, f := range files {
		if !isVideoFile(f) {
			continue
		}
		if isFinalVideo(f.FileName) {
			hasFinal = true
		}
		k := exitVideoEditionKey(f.FileName)
		prev, ok := best[k]
		if !ok || exitVideoPriority(f.FileName) > exitVideoPriority(files[prev].FileName) {
			best[k] = i
		}
	}
	if len(best) == 0 {
		return files
	}
	out := make([]FileAttachment, 0, len(files))
	for i, f := range files {
		if isVideoFile(f) {
			if best[exitVideoEditionKey(f.FileName)] != i {
				continue
			}
			if hasFinal && isReviewSampleVideo(f.FileName) {
				continue
			}
		}
		out = append(out, f)
	}
	return out
}

// postExitFiles posts files in the chat channel after the exit's text. Best effort.
// #2200: each video attachment is preceded by a version label line and uploaded with an ASCII
// filename (e.g. "1148_1_A_guqin.mp4" or "1148_1.mp4") so platforms like Discord do not strip Chinese.
// Files the task already posted in chat, and those in skip (the lead sends them with this pass), stay out.
func (e *Engine) postExitFiles(ctx context.Context, p Platform, rc any, chat string, boardID int, files []FileAttachment, skip map[string]bool) {
	files = unpostedFiles(unpostedFiles(files, postedMedia(e.dataDir, chat, boardID)), skip)
	if len(files) == 0 {
		return
	}
	sender, ok := p.(FileSender)
	if !ok {
		slog.Warn("team exit: platform cannot send files; documents stay as paths", "platform", p.Name(), "files", len(files))
		return
	}
	// Videos over the upload line are re-encoded to fit before the size line sees them (#2157);
	// what could not fit is named in the chat instead of failing with only a log line.
	files, videoNotes := fitExitVideos(ctx, files)
	files, leftOut := capExitFiles(files)
	note := exitVideoNote(videoNotes)
	if len(leftOut) > 0 {
		if note != "" {
			note += "\n"
		}
		note += leftOutNote(leftOut)
	}
	if note != "" {
		defer func() {
			if err := authorizedOutput(ctx, func() error { return p.Send(ctx, rc, note) }); err != nil {
				slog.Warn("team exit: attachment note failed", "note", note, "error", err)
			}
		}()
	}
	sent := 0
	for _, item := range prepareFileSends(files, boardID, nil) {
		if item.label != "" {
			if err := e.waitOutgoing(p); err != nil {
				slog.Warn("team exit: video label rate wait failed", "error", err)
				break
			}
			if err := authorizedOutput(ctx, func() error { return p.Send(ctx, rc, item.label) }); err != nil {
				slog.Warn("team exit: video label post failed", "file", item.file.FileName, "label", item.label, "error", err)
			}
		}
		if err := e.waitOutgoing(p); err != nil {
			slog.Warn("team exit: file send rate wait failed", "error", err)
			break
		}
		if err := authorizedOutput(ctx, func() error { return sender.SendFile(ctx, rc, item.file) }); err != nil {
			slog.Warn("team exit: file post failed", "file", item.file.FileName, "error", err)
			continue
		}
		notePostedMedia(e.dataDir, chat, boardID, item.file.sum)
		sent++
	}
	slog.Info("team exit: documents posted with the exit", "files", sent, "of", len(files))
}

// reportDocClaimRe: the user-facing part says a document was produced. #1097 (11-24): #1095
// said 「两份英文定稿和中文对照已写好」 and named the file in its details; 定稿 was not a document
// word here, so the lead's `ws-pass --verdict` released the text alone and the user asked
// 「你没发我定稿啊 为什么会这样」. Drafts (定稿, 初稿, 终稿, 稿子, 稿件) count as documents.
var reportDocClaimRe = regexp.MustCompile(`(?i)(产出|写了|写好|写成|写完|整理了|整理好|生成了?|出了|完成了?|交付|附上)[^。\n]{0,16}(报告|文档|文稿|报文|纪要|手册|说明书|方案稿|草稿|定稿|初稿|终稿|稿子|稿件|report|document)|(报告|文档|文稿|纪要|定稿|初稿|终稿|稿子|稿件|report)[^。\n]{0,6}(已产出|已生成|已写好|已完成|写好了|已出)`)

// reportDeliverableProblems: a report that says it produced a document must carry it — a local
// file (named, sent, or found through its handoff) or a link. Only when the bridge finds none
// does the workspace get it back.
func reportDeliverableProblems(sessionKey, body string, item *teamTaskBoardItem) []string {
	head, _ := team.ExitSplit(body)
	var problems []string
	if m := reportDocClaimRe.FindString(reportClaimText(head)); m != "" {
		if !(exitURLRe.MatchString(body) || len(exitDocPaths(body, item)) > 0 ||
			len(takeWorkspaceFiles(sessionKey, boundTime(item), true)) > 0) {
			problems = append(problems, "汇报说「"+m+"」，但没带上成品：本机文件写出完整路径（桥会作为附件一起发到聊天频道），已发到 PR 或网页的写出链接")
		}
	}
	// #2157: a report that says a video was made carries the cut itself (a local path, a sent
	// video, or a link). A path the user cannot open is not a delivered video.
	if m := reportVideoClaimRe.FindString(reportClaimText(head)); m != "" {
		if !(exitURLRe.MatchString(body) || exitVideoAttached(sessionKey, body, item)) {
			problems = append(problems, "汇报说「"+m+"」，但没带上成品视频：本机文件写出完整路径（桥会压到能上传的大小一起发到聊天频道），已发到 B 站或网页的写出链接")
		}
	}
	return problems
}

// heldReportCarriesVideo: the held report has a video — one already taken with the hold, one the
// report names by path (or its handoff produced), or one the workspace sent.
func heldReportCarriesVideo(e *Engine, rec *pendingReport) bool {
	heldReportImages.mu.Lock()
	held := heldReportImages.files[rec.Key]
	has := false
	for _, f := range held {
		if isVideoFile(f) {
			has = true
			break
		}
	}
	heldReportImages.mu.Unlock()
	if has {
		return true
	}
	return exitVideoAttached(rec.Session, rec.Body, e.boardItemByID(rec.Board))
}

// exitVideoAttached: this exit carries a video — one the report names by path (or its handoff
// produced), or one the workspace sent here with --video/--file.
func exitVideoAttached(sessionKey, body string, item *teamTaskBoardItem) bool {
	if len(exitVideoPaths(body, item)) > 0 {
		return true
	}
	for _, f := range takeWorkspaceFiles(sessionKey, boundTime(item), true) {
		if isVideoFile(f) {
			return true
		}
	}
	return false
}

// reportReviewAskRe: the 「要你做的」 part asks the user to look at something (a draft to review, a
// cut to watch, a sample to pick).
var reportReviewAskRe = regexp.MustCompile(`审|看|过目|挑|试听|试玩|读一?下|核对`)

// heldReportReviewProblem: why the lead may not pass held report key as text alone, "" when it may.
// #1097 (11-24): #1095's 「要你做的：审两份定稿」 went out as text, the drafts stayed with the lead
// (「你没发我定稿啊 为什么会这样」). When 「要你做的」 asks the user to review or look at something, the
// post must carry it: a file or image that goes out with the text, or a link. The lead attaching
// files on the same pass (ws-pass <files> --verdict) carries it itself.
func (e *Engine) heldReportReviewProblem(rec *pendingReport) string {
	return heldReportReviewProblemWithNoVideo(e, rec, false)
}

// heldReportReviewProblemWithNoVideo: like heldReportReviewProblem, except when noVideo is true
// the lead explicitly declared the task delivers no video, so only the missing-video check is
// exempted; the review-ask check still enforces attachments or links.
func heldReportReviewProblemWithNoVideo(e *Engine, rec *pendingReport, noVideo bool) string {
	head, _ := team.ExitSplit(rec.Body)
	// #2157: a report that says it made a video may not be passed as text alone unless the cut
	// is attached or the part the user reads links it. The exit check already tells the lead;
	// this keeps a lead that misses the note from shipping a path the user cannot open again.
	if !noVideo {
		if claim := reportVideoClaimRe.FindString(reportClaimText(head)); claim != "" {
			linked := exitURLRe.MatchString(head + "\n" + rec.Headline + "\n" + strings.Join(chatItems(rec.Body), "\n"))
			if !linked && !heldReportCarriesVideo(e, rec) {
				return "汇报说「" + claim + "」，但成品视频没随交回，贴给用户的那几段里也没有链接（只写在细节里的用户看不到）：" +
					"放行时带上成品（ws-pass <成品> \"<给用户的话>\" --verdict ...），或 ws-forward 打回让工作区用 --video 交回视频或把链接写进「给你的」；" +
					"若本任务不交付视频，放行时加 --no-video"
			}
		}
	}
	todo := team.UserTodo(head)
	m := reportReviewAskRe.FindString(todo)
	// #1982 (11-25): #1981 said 「新网页已上线」「要你做的：打开网页看一眼」 with the address only in its
	// details; the chat gets the four parts (and the 「材料逐条」 block), the details go to the forum
	// post, so the user asked 「为什么没给我网页？」. A link counts only where the user reads it.
	if m == "" || exitURLRe.MatchString(head+"\n"+rec.Headline+"\n"+strings.Join(chatItems(rec.Body), "\n")) {
		return ""
	}
	heldReportImages.mu.Lock()
	n := len(heldReportImages.m[rec.Key]) + len(heldReportImages.files[rec.Key])
	heldReportImages.mu.Unlock()
	if n+len(reportNamedImages(rec.Body))+len(exitFilesFor(rec.Session, rec.Body, e.boardItemByID(rec.Board), nil, false)) > 0 {
		return ""
	}
	return "汇报「要你做的」要用户" + m + "（" + truncateStr(todo, 80) + "），但这份汇报没有随交回的文件、视频、图片，贴给用户的那几段里也没有链接（只写在细节里的用户看不到），只放行文字用户收不到要" + m +
		"的东西：成品在手就带上放行（ws-pass <成品> \"<给用户的话>\" --verdict ...），否则 ws-forward 打回让工作区用 --file/--video 交回成品或把链接写进「要你做的」那几段"
}
