package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// #2157: a report that names the cut by path must carry the video, not just the path.
func TestExitVideoNamedByPath(t *testing.T) {
	dir := t.TempDir()
	cut := filepath.Join(dir, "1-睡前交代一句-56s.mp4")
	if err := os.WriteFile(cut, []byte("fake mp4 bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	body := "[report] #2157 背景：照原片学着做宣传片。\n宣传片做好了，56 秒。\n要你做的：看片。\n给你的：无\n我加的：无\n细节：\n- 成品 " + cut + "\n"
	files := exitFilesFor("discord:ws", body, nil, nil, false)
	if len(files) != 1 || files[0].FileName != filepath.Base(cut) || !isVideoFile(files[0]) {
		t.Fatalf("named cut not attached: %+v", files)
	}
	if p := reportDeliverableProblems("discord:ws", body, nil); p != nil {
		t.Fatalf("report naming its cut bounced: %v", p)
	}
}

func TestReportVideoClaimNeedsTheCut(t *testing.T) {
	noFile := "[report] #2157 背景：出宣传片。\n宣传片出好了，56 秒。\n要你做的：看片。\n给你的：无\n我加的：无\n"
	p := reportDeliverableProblems("discord:ws", noFile, nil)
	if len(p) != 1 || !strings.Contains(p[0], "没带上成品视频") {
		t.Fatalf("video claim without the cut not bounced: %v", p)
	}
	linked := noFile + "细节：成片在 https://www.bilibili.com/video/BV1xx411c7mD\n"
	if p := reportDeliverableProblems("discord:ws", linked, nil); p != nil {
		t.Fatalf("report with a video link bounced: %v", p)
	}
	// A document report saying 「成品是定稿文件」 is not a video claim (#1097 stays).
	docOnly := "[report] #7 背景：改两份稿。\n成品是定稿文件，已写好。\n要你做的：审一下。\n给你的：https://gist.github.com/x/1\n我加的：无\n"
	if p := reportDeliverableProblems("discord:ws", docOnly, nil); p != nil {
		t.Fatalf("document wording treated as a video: %v", p)
	}
	// Analysing a video is not making one (the user asked for exactly that analysis on 11-29).
	for _, head := range []string{"视频分析完成，三个原因。", "视频分析已完成，三个原因。"} {
		analysis := "[report] #8 背景：分析那条片为什么播放量高。\n" + head + "\n要你做的：没有。\n给你的：无\n我加的：无\n"
		if p := reportDeliverableProblems("discord:ws", analysis, nil); p != nil {
			t.Fatalf("video analysis treated as a produced video: %v", p)
		}
	}
}

func verdictPassCall(t *testing.T, e *Engine, board int, verdict string, noVideo bool) *httptest.ResponseRecorder {
	t.Helper()
	s := &APIServer{engines: map[string]*Engine{e.name: e}}
	b, _ := json.Marshal(map[string]any{"board": board, "action": "pass", "verdict": verdict, "no_video": noVideo})
	w := httptest.NewRecorder()
	s.handleTeamReportVerdict(w, httptest.NewRequest(http.MethodPost, "/team/report/verdict", bytes.NewReader(b)))
	return w
}

func heldVideoFixture(t *testing.T, body, notes string) (*Engine, *reportTestPlatform, *teamTaskBoardItem) {
	t.Helper()
	e, p := reportFixture(t)
	e.platformReady = map[Platform]bool{p: true}
	e.SetTeam(t.TempDir(), "lead", true)
	store, err := NewTimerStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e.timerScheduler = NewTimerScheduler(store)
	t.Cleanup(e.timerScheduler.Stop)
	where := ""
	if notes != "" {
		where = filepath.Join(t.TempDir(), "handoff.md")
		if err := os.WriteFile(where, []byte(notes), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	item := teamTaskBoardItem{ID: 1, What: "验证任务", Chat: "discord:chat1", WS: exitWSKey, Where: where}
	writeReviewBoard(t, e, item)
	e.holdReportForLead(e.ctx, p, "chat1", "ws1", "alpha", body, exitWSKey, 1, "背景：任务。\n已完成。\n要你做的：没有。\n给你的：无\n我加的：无", "", "", &item)
	return e, p, &item
}

// Missing video claims stay held at both exit and pass unless the lead explicitly declares no_video.
func TestExplicitNoVideoPassGate(t *testing.T) {
	const (
		codeNotes  = "## 总目标\n修首页排版。\n底分支：develop\n"
		mixedNotes = "## 总目标\n修播放脚本，并提供一条样片。\n底分支：develop\n"
		tail       = "\n给你的：无\n我加的：无\n细节：\n- 根因是 `src/player.ts:12`\n"
	)
	cases := []struct {
		name, notes, body string
		noVideo           bool
		wantCode          int
	}{
		{
			name:     "background video wording blocked without explicit no_video",
			notes:    codeNotes,
			body:     "#1 背景：首页改版，导出的短片排在第二屏。\n首页排版已改好。\n要你做的：没有。" + tail,
			noVideo:  false,
			wantCode: http.StatusConflict,
		},
		{
			name:     "background video wording allowed with explicit no_video",
			notes:    codeNotes,
			body:     "#1 背景：首页改版，导出的短片排在第二屏。\n首页排版已改好。\n要你做的：没有。" + tail,
			noVideo:  true,
			wantCode: http.StatusOK,
		},
		{
			name:     "mixed delivery wording blocked without explicit no_video",
			notes:    mixedNotes,
			body:     "#1 背景：修播放脚本，并附上生成的样片。\n两项都好了。\n要你做的：没有。" + tail,
			noVideo:  false,
			wantCode: http.StatusConflict,
		},
		{
			name:     "mixed delivery alternative wording blocked without explicit no_video",
			notes:    "## 总目标\n修播放脚本，另要一条样片。\n底分支：develop\n",
			body:     "#1 背景：修播放脚本，看合成的短片。\n两项都好了。\n要你做的：没有。" + tail,
			noVideo:  false,
			wantCode: http.StatusConflict,
		},
		{
			name:     "made cut in summary blocked without explicit no_video",
			notes:    codeNotes,
			body:     "#1 背景：修出片脚本。\n脚本修好了，样片已出。\n要你做的：没有。" + tail,
			noVideo:  false,
			wantCode: http.StatusConflict,
		},
		{
			name:     "explicit no_video still allows action without review ask",
			notes:    codeNotes,
			body:     "#1 背景：修复播放器，看不到之前生成的视频。\n列表已修好。\n要你做的：刷新页面。" + tail,
			noVideo:  true,
			wantCode: http.StatusOK,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e, p, item := heldVideoFixture(t, c.body, c.notes)
			if dp := reportDeliverableProblems("discord:ws", c.body, item); len(dp) == 0 {
				t.Fatalf("reportDeliverableProblems did not flag video wording")
			}
			w := verdictPassCall(t, e, 1, "逐条：已核对完成", c.noVideo)
			if w.Code != c.wantCode {
				t.Fatalf("POST /team/report/verdict status = %d %q, want %d", w.Code, w.Body.String(), c.wantCode)
			}
			if c.wantCode == http.StatusConflict {
				if !strings.Contains(w.Body.String(), "成品视频没随交回") || !strings.Contains(w.Body.String(), "--no-video") {
					t.Fatalf("409 body = %q, want missing video message with --no-video hint", w.Body.String())
				}
				if got := p.sentTo("discord:chat1"); len(got) != 0 {
					t.Fatalf("refused report posted: %q", got)
				}
			} else if got := p.sentTo("discord:chat1"); len(got) != 1 {
				t.Fatalf("passed report posts = %d, want 1", len(got))
			}
		})
	}
}

// Explicit no_video only exempts the missing-video check; review asks without deliverables stay blocked.
func TestNoVideoDoesNotBypassReviewAsk(t *testing.T) {
	reviewTodos := []string{
		"请将待审稿通过或退回。",
		"请把待审稿通过后告诉我。",
		"待审稿通过或退回。",
		"待审稿通过后再发，请先审一下文稿。",
		"待审稿通过并经你核对后发布。",
		"待审稿通过并由你审阅后再发布。",
		"待审稿通过并上线后刷新页面。",
		"请核对页面改动。",
	}
	for _, todo := range reviewTodos {
		for _, noVideo := range []bool{false, true} {
			name := todo
			if noVideo {
				name += "/no_video"
			}
			t.Run(name, func(t *testing.T) {
				body := "#1 背景：复核候选文稿，看不到之前生成的视频。\n文字已调整。\n要你做的：" + todo + "\n给你的：无\n我加的：无\n"
				e, p, _ := heldVideoFixture(t, body, "")
				w := verdictPassCall(t, e, 1, "逐条：已核对", noVideo)
				if w.Code != http.StatusConflict {
					t.Fatalf("status = %d %q, want 409", w.Code, w.Body.String())
				}
				if noVideo && !strings.Contains(w.Body.String(), "要你做的") {
					t.Fatalf("expected review-ask block when no_video=true, got %q", w.Body.String())
				}
				if got := p.sentTo("discord:chat1"); len(got) != 0 {
					t.Fatalf("refused report posted: %q", got)
				}
			})
		}
	}

	t.Run("no_video with none-prefix todo passes", func(t *testing.T) {
		body := "#1 背景：复核候选文稿，看不到之前生成的视频。\n页面已更新。\n要你做的：暂无，待审稿通过后再点一次按钮。\n给你的：无\n我加的：无\n"
		e, p, _ := heldVideoFixture(t, body, "")
		w := verdictPassCall(t, e, 1, "逐条：已核对", true)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d %q, want 200", w.Code, w.Body.String())
		}
		if got := p.sentTo("discord:chat1"); len(got) != 1 {
			t.Fatalf("passed report posts = %d, want 1", len(got))
		}
	})

	t.Run("no_video with review link passes", func(t *testing.T) {
		body := "#1 背景：复核候选文稿，看不到之前生成的视频。\n页面已更新。\n要你做的：请核对页面改动。\n给你的：https://example.com/preview\n我加的：无\n"
		e, p, _ := heldVideoFixture(t, body, "")
		w := verdictPassCall(t, e, 1, "逐条：已核对", true)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d %q, want 200", w.Code, w.Body.String())
		}
		got := p.sentTo("discord:chat1")
		if len(got) != 2 || !strings.HasPrefix(got[0], "🔍 验收中 #1") || !strings.Contains(got[0], "https://example.com/preview") {
			t.Fatalf("posts = %q, want the 验收中 post carrying the preview link then the passed verdict", got)
		}
		if passed := got[1:]; len(passed) != 1 || !strings.HasPrefix(passed[0], "#1 验收通过") {
			t.Fatalf("passed report posts = %q, want 1 starting with 「#1 验收通过」", passed)
		} else if strings.Contains(passed[0], "https://example.com/preview") || strings.Contains(passed[0], "页面已更新") {
			t.Fatalf("passed post repeated already-shown link/summary: %q", passed[0])
		}
	})
}

// An analysis task cites the clip it studied in its details; that source is not its product.
func TestExitVideoDoesNotAttachAnalysedSource(t *testing.T) {
	src := filepath.Join(t.TempDir(), "BV1EM4h6pESb.mp4")
	if err := os.WriteFile(src, []byte("source"), 0o600); err != nil {
		t.Fatal(err)
	}
	body := "[report] #8 背景：分析这条片为什么播放量高。\n视频分析完成，三个原因。\n要你做的：没有。\n给你的：无\n我加的：无\n细节：原片下载在 " + src + "\n"
	if files := exitFilesFor("discord:ws", body, nil, nil, false); len(files) != 0 {
		t.Fatalf("analysed source attached: %+v", files)
	}
	// The skeleton puts the product's full path in 「给你的」; that one goes without a claim.
	give := "[report] #8 背景：出片。\n好了。\n要你做的：看片。\n给你的：" + src + "\n我加的：无\n"
	if files := exitFilesFor("discord:ws", give, nil, nil, false); len(files) != 1 {
		t.Fatalf("path in 「给你的」 not attached: %+v", files)
	}
}

func TestExitVideoSkipsReferenceAndQuotedPaths(t *testing.T) {
	dir := t.TempDir()
	ref := filepath.Join(dir, "ref.mp4")
	if err := os.WriteFile(ref, []byte("ref"), 0o600); err != nil {
		t.Fatal(err)
	}
	product := filepath.Join(dir, "成片.mp4")
	if err := os.WriteFile(product, []byte("cut"), 0o600); err != nil {
		t.Fatal(err)
	}
	body := "[report] #9 背景：照原片做宣传片。\n宣传片出好了。\n要你做的：看片。\n给你的：无\n我加的：无\n细节：\n- 参考原片 " + ref + "\n- 成片 " + product + "\n"
	files := exitFilesFor("discord:ws", body, nil, nil, false)
	if len(files) != 1 || files[0].FileName != "成片.mp4" {
		t.Fatalf("reference clip attached with the cut: %+v", files)
	}
	quoted := "[report] #9 背景：出片。\n宣传片出好了。\n要你做的：看片。\n给你的：无\n我加的：无\n细节：\n```\n$ ls out\n" + product + "\n```\n"
	if files := exitFilesFor("discord:ws", quoted, nil, nil, false); len(files) != 0 {
		t.Fatalf("path quoted in command output attached: %+v", files)
	}
}

// A cut named by its role (成片/样片) counts even when the sentence has no produced verb.
func TestExitVideoNamedByRole(t *testing.T) {
	dir := t.TempDir()
	cut := filepath.Join(dir, "成片-720p.mp4")
	if err := os.WriteFile(cut, []byte("fake"), 0o600); err != nil {
		t.Fatal(err)
	}
	body := "[report] #9 背景：出片。\n细节：文件在 " + cut + "\n"
	files := exitFilesFor("discord:ws", body, nil, nil, false)
	if len(files) != 1 || files[0].FileName != filepath.Base(cut) {
		t.Fatalf("role-named cut not attached: %+v", files)
	}
}

func TestFitExitVideosCompressesOverLimit(t *testing.T) {
	old := exitVideoTranscoder
	t.Cleanup(func() { exitVideoTranscoder = old })
	calls := 0
	exitVideoTranscoder = func(_ context.Context, data []byte, name string, limit int) ([]byte, error) {
		calls++
		if limit != exitVideoMaxBytes {
			t.Fatalf("limit = %d, want %d", limit, exitVideoMaxBytes)
		}
		return []byte("small"), nil
	}
	files := []FileAttachment{
		{FileName: "cut.mp4", MimeType: "video/mp4", Data: make([]byte, exitVideoMaxBytes+1)},
		{FileName: "tiny.mp4", MimeType: "video/mp4", Data: []byte("tiny")},
	}
	got, notes := fitExitVideos(context.Background(), files)
	if calls != 1 || len(got) != 2 || len(got[0].Data) != 5 || got[0].FileName != "cut.mp4" {
		t.Fatalf("calls=%d got=%+v", calls, got)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "压到") {
		t.Fatalf("note = %v", notes)
	}
}

func TestFitExitVideosFailureIsNamed(t *testing.T) {
	old := exitVideoTranscoder
	t.Cleanup(func() { exitVideoTranscoder = old })
	exitVideoTranscoder = func(context.Context, []byte, string, int) ([]byte, error) {
		return nil, errors.New("ffmpeg missing")
	}
	files := []FileAttachment{{FileName: "cut.mp4", MimeType: "video/mp4", Data: make([]byte, exitVideoMaxBytes+1)}}
	got, notes := fitExitVideos(context.Background(), files)
	if len(got) != 1 || len(got[0].Data) != exitVideoMaxBytes+1 {
		t.Fatalf("oversized video not kept as a fallback: %+v", got)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "按原文件发") {
		t.Fatalf("note = %v", notes)
	}
}

type videoNotePlatform struct {
	exitFilePlatform
	mu     sync.Mutex
	videos []exitSent
}

func (p *videoNotePlatform) SendVideo(_ context.Context, rc any, video []byte, format, fileName string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	s, _ := rc.(string)
	p.videos = append(p.videos, exitSent{s, fileName})
	return nil
}

// Bothouse send --video used to skip the note that --file/--image do, so the cut stayed in the
// workspace channel; #2157 makes it follow the report.
func TestSendVideosNotedForExit(t *testing.T) {
	p := &videoNotePlatform{exitFilePlatform: exitFilePlatform{exitImgPlatform: exitImgPlatform{exitTestPlatform: exitTestPlatform{inputTestPlatform: inputTestPlatform{stubPlatformEngine: stubPlatformEngine{n: "discord"}}}}}}
	as := &inputTestSession{events: make(chan Event, 32), prompts: make(chan string, 32), id: "t1"}
	a := &inputTestAgent{session: as, requested: make(chan string, 32)}
	e := NewEngine("orange", a, []Platform{p}, "", LangEnglish)
	e.dataDir = t.TempDir()
	e.workspaceChatForTest = func(s string) bool { return strings.Contains(s, "ws1") }
	t.Cleanup(func() { e.cancel(); _ = e.Stop() })
	t.Cleanup(func() { takeWorkspaceFiles(exitWSKey, time.Time{}, false) }) // leave no video for the next test
	video := FileAttachment{FileName: "cut.mp4", MimeType: "video/mp4", Data: []byte("cut")}
	if err := e.SendVideosToSessionWithOptions(exitWSKey, []FileAttachment{video}, SendOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := p.videosTo(exitWSKey); len(got) != 1 || got[0] != "cut.mp4" {
		t.Fatalf("video did not go to the workspace channel: %v", got)
	}
	kept := takeWorkspaceFiles(exitWSKey, time.Time{}, true)
	if len(kept) != 1 || kept[0].FileName != "cut.mp4" {
		t.Fatalf("sent video was not noted for the exit: %+v", kept)
	}
	if !exitVideoAttached(exitWSKey, "[report] #1 背景：出片。\n宣传片做好了。\n", nil) {
		t.Fatal("a noted video did not satisfy the video check")
	}
}

func (p *videoNotePlatform) videosTo(rc string) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for _, s := range p.videos {
		if s.rc == rc {
			out = append(out, s.text)
		}
	}
	return out
}

// Real encoder check: a cut over the upload line becomes a playable mp4 under it (skips when
// ffmpeg is absent, like the rest of the media features).
func TestTranscodeExitVideoReal(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "big.mp4")
	gen := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=1280x720:rate=30",
		"-t", "12", "-c:v", "libx264", "-preset", "ultrafast", "-b:v", "12M", "-pix_fmt", "yuv420p", "-y", src)
	if err := gen.Run(); err != nil {
		t.Skipf("cannot generate a test clip: %v", err)
	}
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) <= exitVideoMaxBytes {
		t.Fatalf("test clip only %d bytes; raise the bitrate", len(data))
	}
	small, err := transcodeExitVideo(context.Background(), data, "成片-56s.mp4", exitVideoMaxBytes)
	if err != nil {
		t.Fatalf("transcode: %v", err)
	}
	if len(small) == 0 || len(small) > exitVideoMaxBytes {
		t.Fatalf("transcoded size = %d, limit %d", len(small), exitVideoMaxBytes)
	}
	if dur := exitVideoDuration(context.Background(), writeTempVideo(t, small)); dur < 10*time.Second || dur > 14*time.Second {
		t.Fatalf("transcoded clip duration = %v, want about 12s", dur)
	}
}

func writeTempVideo(t *testing.T, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "small.mp4")
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// Opt-in check against a real cut: BH2157_VIDEO=<path> [BH2157_OUT=<path>] go test -run
// TestTranscodeRealCutOptIn -v ./core. Skipped in normal runs (the file is not in the repo).
func TestTranscodeRealCutOptIn(t *testing.T) {
	in := os.Getenv("BH2157_VIDEO")
	if in == "" {
		t.Skip("set BH2157_VIDEO to a cut to run")
	}
	data, err := os.ReadFile(in)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	small, err := transcodeExitVideo(context.Background(), data, filepath.Base(in), exitVideoMaxBytes)
	if err != nil {
		t.Fatalf("transcode: %v", err)
	}
	if len(small) > exitVideoMaxBytes {
		t.Fatalf("still %d bytes", len(small))
	}
	if out := os.Getenv("BH2157_OUT"); out != "" {
		if err := os.WriteFile(out, small, 0o600); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %s", out)
	}
	t.Logf("%s: %d -> %d bytes (%.1f MiB -> %.1f MiB) in %s", filepath.Base(in),
		len(data), len(small), float64(len(data))/(1<<20), float64(len(small))/(1<<20), time.Since(start).Round(time.Millisecond))
}

// #2167: a report that describes the rule ("多出来的动作（比如生成图片视频…）会被拦") or quotes
// someone is not a claim that a video was delivered; real claims still count.
func TestReportClaimTextDropsExamplesAndRules(t *testing.T) {
	notClaims := []string{
		"派活、转话、答提问、开工复述四处往下传前程序对原话，多出来的动作（比如生成图片视频、登号、批量、花钱）会被拦。",
		"用户说「出图出视频出成品」时才算要出片",
	}
	for _, s := range notClaims {
		if reportVideoClaimRe.MatchString(reportClaimText(s)) {
			t.Fatalf("description counted as video claim: %q -> %q", s, reportClaimText(s))
		}
	}
	claims := []string{"视频已出好，放在 out/a.mp4", "做了宣传片，成片 30 秒"}
	for _, s := range claims {
		if !reportVideoClaimRe.MatchString(reportClaimText(s)) {
			t.Fatalf("real claim missed: %q", s)
		}
	}
}
