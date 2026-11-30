package core

import (
	"context"
	"errors"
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

// A code fix whose 「背景」 only mentions videos delivers no video; a cut named in 「背景」 alone is still one.
func TestVideoInBackgroundIsNotAClaim(t *testing.T) {
	e := NewEngine("orange", &stubAgent{}, nil, "", LangEnglish)
	const tail = "\n给你的：无\n我加的：无\n细节：\n"
	const codeRef = "- 根因是 `src/player.ts:12`\n"
	// The report names its cut in the background and in its file list only.
	const cutInBackground = "#1 背景：改片尾，共两项：换字幕、做一条样片。\n两项都好了，全长一分钟。\n要你做的：没有。"
	cases := []struct {
		name, body string
		hold       bool
	}{
		{"fix, background mentions videos", "#1 背景：首页改版，导出的短片原来排在第二屏。\n首页排版已改好。\n要你做的：没有。" + tail + codeRef, false},
		{"fix, waits for the reviewer", "#1 背景：合成视频的上传按钮没有反应。\n按钮已修好。\n要你做的：暂无，待审稿通过后再点一次按钮。" + tail + codeRef, false},
		{"fix by pull request", "#1 背景：合成视频的上传按钮没有反应。\n按钮已修好。\n要你做的：没有。" + tail + "- PR /pull/7\n", false},
		{"cut, background only", cutInBackground + tail, true},
		{"cut, background and file list", cutInBackground + tail + "片名-成片-1080p.mp4: h264 1080x1920\n", true},
		{"cut, no give line", cutInBackground + "\n我加的：无\n细节：\n片名-成片-720p.mp4: h264 720x1280\n", true},
		{"cut, file list beside code", cutInBackground + tail + codeRef + "片名-成片-1080p.mp4: h264 1080x1920\n", true},
		{"fix saying it made a cut", "#1 背景：修出片脚本。\n脚本修好了，样片已出。\n要你做的：没有。" + tail + codeRef, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			exit := len(reportDeliverableProblems("discord:ws", c.body, nil)) > 0
			why := e.heldReportReviewProblem(&pendingReport{Key: c.name, Session: "discord:ws", Body: c.body})
			if !c.hold && why != "" {
				t.Fatalf("code fix held: %s", why)
			}
			if pass := strings.Contains(why, "成品视频没随交回"); exit != c.hold || pass != c.hold {
				t.Fatalf("held at exit=%v, at pass=%v, want %v", exit, pass, c.hold)
			}
		})
	}
}

// A handoff that names a video file wants one: its report is read whole even when it points at code.
func TestVideoInHandoffKeepsTheClaim(t *testing.T) {
	notes := filepath.Join(t.TempDir(), "h.md")
	body := "#1 背景：出样片。\n新版一分钟。\n要你做的：没有。\n给你的：无\n我加的：无\n细节：\n- 片长改在 src/Film.tsx:12\n"
	for text, want := range map[string]bool{"交付 片名.mp4": true, "修片长": false} {
		if err := os.WriteFile(notes, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := reportVideoClaim(body, &teamTaskBoardItem{Where: notes}) != ""; got != want {
			t.Fatalf("handoff %q: claim=%v, want %v", text, got, want)
		}
	}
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
