package core

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/chenhg5/cc-connect/core/team"
)

// Videos go back with a workspace's [report]/[ask] the way images (team_exit_images.go) and
// documents (team_exit_files.go) do. #2157 (11-29): a workspace made a promo video, its report
// named the cut and `bothouse send --video` had posted it in the workspace channel only; the
// chat got the text and no video (「视频呢」). Three gaps together caused that:
//   - SendVideosToSession never noted what it sent, so the exit had no video to carry (--file and
//     --image were noted);
//   - the exit read local paths only for images and documents, so a cut named in the report was
//     just a path the user cannot open;
//   - media was exempt from the size line, so a 32 MiB cut went to Discord whole and got rejected
//     with only a log line.
// Now videos follow the report like documents, and one over the upload line is re-encoded to fit
// (exitVideoMaxBytes) instead of being sent whole; when even that fails the chat says so.

// exitVideoMaxBytes is the size a video is compressed under before upload: the same safe line as
// a document attachment (Discord's default upload limit is 10 MiB; exitFileMaxBytes is 8 MiB).
const exitVideoMaxBytes = exitFileMaxBytes

// exitVideoCompressTimeout bounds one re-encode; a 56 s 720p cut takes seconds, the bound only
// stops a pathological file from holding the post.
var exitVideoCompressTimeout = 2 * time.Minute

// exitVideoPathRe: a local path to a video file (absolute or ~/); mirrors exitDocPathRe.
var exitVideoPathRe = regexp.MustCompile(`(?i)(?:~/|/)[^\s"'` + "`" + `<>()（）「」，。；：、]*\.(?:mp4|mov|webm|mkv|m4v|avi)`)

// reportVideoClaimRe: the part the user reads says a video or a cut was produced. 「成品」 alone
// is not enough (#1097's document reports say 「成品是定稿文件」); the video words or a produced
// verb with 成片/正片/样片 are.
var reportVideoClaimRe = regexp.MustCompile(`(?i)(出|做|剪|渲|导|生成|拼|合成|输出|交付)[^。\n]{0,10}(视频|成片|正片|样片|短片|宣传片|片子|mv|video)|(视频|成片|正片|样片|短片|宣传片|片子)[^。\n]{0,6}(出好了|做好了|剪好了|渲好了|导出了|生成了|出炉了|已出|已做好|出来了)|(完成|做完)[^。\n]{0,4}(成片|正片|样片|短片|宣传片|片子)`)

// reportCodeRefRe: the report points at code — a source file with its line (a fix's 「根因是 X（文件:行）」)
// or a pull request. handoffBaseRe: the handoff names the branch the code starts from. reportVideoFileRe: it
// names a video file, path or bare name.
var (
	reportCodeRefRe   = regexp.MustCompile(`(?i)/pull/\d+|\.(?:go|py|tsx?|jsx?|mjs|rs|kt|swift|java|css|sh|ps1)` + "`?" + `:\d+`)
	handoffBaseRe     = regexp.MustCompile(`底分支[：:]\s*[^\s（(无待]`)
	reportVideoFileRe = regexp.MustCompile(`(?i)\.(?:mp4|mov|webm|mkv|m4v|avi)\b`)
)

// handoffAddedRe: a section the bridge appends to a handoff (its heading up to the next one): earlier
// decisions, the report skeleton and things at hand, none of which is what the task asks for.
var handoffAddedRe = regexp.MustCompile(`(?s)\n## (?:旧定案|交回骨架|手里现成的)[^\n]*\n.*?(\n## |\z)`)

// madeModifierRe: 「生成的」 before a noun tells which video is meant, not that the task makes one.
var madeModifierRe = regexp.MustCompile(`(?:出|做|剪|渲|导|生成|拼|合成|输出|交付)[好完过出]?的`)

// handoffAsks: what handoff text asks for, without the sections the bridge appended.
func handoffAsks(notes string) string {
	for {
		cut := handoffAddedRe.ReplaceAllString(notes, "$1")
		if cut == notes {
			return cut
		}
		notes = cut
	}
}

// codeOnlyReport: the task delivers code and no video. The handoff must say so itself: it names a base
// branch and asks for no video. The report points at code, and neither names a video file.
func codeOnlyReport(body string, item *teamTaskBoardItem) bool {
	if item == nil || !reportCodeRefRe.MatchString(body) || reportVideoFileRe.MatchString(body) {
		return false
	}
	asks := handoffAsks(readNotes(item.Where))
	return handoffBaseRe.MatchString(asks) && !reportVideoFileRe.MatchString(asks) &&
		!reportVideoClaimRe.MatchString(madeModifierRe.ReplaceAllString(asks, ""))
}

// reportVideoClaim: the words in which the part for the user says this task made a video, "" when it does
// not. 「生成的视频」 in the 「背景」 of a code-only report names an existing video, and the 「要你做的」 label
// is no verb; everything else is read as in any other report.
func reportVideoClaim(body string, item *teamTaskBoardItem) string {
	head, _ := team.ExitSplit(body)
	if codeOnlyReport(body, item) {
		background, rest := team.SplitBackground(head)
		head = madeModifierRe.ReplaceAllString(background, "") + "\n" + rest
	}
	return reportVideoClaimRe.FindString(head)
}

// namedVideoPaths lists the existing local video files text names, each once, in order.
func namedVideoPaths(text string) []string {
	seen := map[string]bool{}
	fenced := fencedSpans(text)
	var out []string
	for _, m := range exitVideoPathRe.FindAllStringIndex(text, -1) {
		if !pathStartsHere(text, m[0]) {
			continue // part of a URL or a longer word, not a local path
		}
		quoted := false
		for _, f := range fenced {
			if m[0] >= f[0] && m[0] < f[1] {
				quoted = true
				break
			}
		}
		if quoted {
			continue // command output or a quoted log, not the report speaking
		}
		path := team.ExpandHome(text[m[0]:m[1]])
		if seen[path] {
			continue
		}
		seen[path] = true
		if isReferenceVideoName(filepath.Base(path)) {
			continue // the original a cut was modelled on, not this task's product
		}
		st, err := os.Stat(path)
		if err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
			continue
		}
		out = append(out, path)
	}
	return out
}

// pathStartsHere: the byte at start opens a path, not the tail of a URL or a longer word. The
// character before it is a rune, not a byte: 「给你的：/tmp/x.mp4」 puts a three-byte Chinese colon
// right before the path, and a byte check read only its last byte and dropped the path (#2157).
func pathStartsHere(text string, start int) bool {
	if start <= 0 {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(text[:start])
	return strings.ContainsRune(" \t\n:：(（「`'\"*-—", r)
}

// isReferenceVideoName: a clip the report cites (the original, a source material) rather than the
// one this task made. The handoff's own reference is /Users/zuiho/work/ref/... (#2157).
func isReferenceVideoName(base string) bool {
	base = strings.ToLower(base)
	for _, w := range []string{"ref", "reference", "参考", "原片", "素材", "source"} {
		if strings.Contains(base, w) {
			return true
		}
	}
	return false
}

// notesProducedVideos: videos the handoff file names that were written after it was bound, like
// notesProducedDocs.
func notesProducedVideos(where string, since time.Time) []string {
	notes := readNotes(where)
	if notes == "" || since.IsZero() {
		return nil
	}
	self := team.ExpandHome(strings.TrimSpace(where))
	var out []string
	for _, p := range namedVideoPaths(notes) {
		if p == self || strings.HasSuffix(p, ".原话.md") {
			continue
		}
		if st, err := os.Stat(p); err == nil && st.ModTime().After(since) {
			out = append(out, p)
		}
	}
	return out
}

// exitVideoPaths is where this exit's videos come from. A video the user-facing part names is
// the deliverable (the skeleton puts a product's full path in 「给你的」). A cut whose filename is
// 成片/样片 counts anywhere. Only when the report says it produced a video do details paths and
// the handoff count too — a report about analysing a clip cites its file in the details, and that
// source is not this task's product (#1404's lesson for documents).
func exitVideoPaths(body string, item *teamTaskBoardItem) []string {
	head, _ := team.ExitSplit(body)
	if paths := namedVideoPaths(head); len(paths) > 0 {
		return paths
	}
	claim := reportVideoClaimRe.MatchString(head)
	if claim {
		if paths := namedVideoPaths(body); len(paths) > 0 {
			return paths
		}
		if item != nil {
			return notesProducedVideos(item.Where, boundTime(item))
		}
	}
	var cuts []string
	for _, p := range namedVideoPaths(body) {
		if isFinalVideo(p) || isReviewSampleVideo(p) {
			cuts = append(cuts, p)
		}
	}
	return cuts
}

// fitExitVideos re-encodes each video over the upload line to fit, and names what it did in the
// chat note. Small videos pass through untouched; one that cannot be re-encoded goes whole with a
// note, so a deliverable is never dropped silently (the platform may still refuse it).
func fitExitVideos(ctx context.Context, files []FileAttachment) ([]FileAttachment, []string) {
	out := make([]FileAttachment, 0, len(files))
	var notes []string
	for _, f := range files {
		if !isVideoFile(f) || len(f.Data) <= exitVideoMaxBytes {
			out = append(out, f)
			continue
		}
		small, err := exitVideoTranscoder(ctx, f.Data, f.FileName, exitVideoMaxBytes)
		if err != nil || len(small) == 0 || len(small) > exitVideoMaxBytes {
			// The encoder is missing or refused the file: keep the original instead of dropping
			// the deliverable. The note tells the user it may be refused by the chat platform.
			slog.Warn("team exit: video over the upload line could not be compressed; sending it whole",
				"file", f.FileName, "bytes", len(f.Data), "limit", exitVideoMaxBytes, "error", err)
			notes = append(notes, fmt.Sprintf("%s 有 %d MiB，超过上传上限，压小了没成功，按原文件发（聊天软件可能拒收）",
				f.FileName, mib(len(f.Data))))
			out = append(out, f)
			continue
		}
		slog.Info("team exit: video compressed to fit the upload line", "file", f.FileName,
			"before", len(f.Data), "after", len(small))
		notes = append(notes, fmt.Sprintf("%s 有 %d MiB，超过上传上限，压到 %d MiB 发出来了",
			f.FileName, mib(len(f.Data)), mib(len(small))))
		out = append(out, FileAttachment{MimeType: "video/mp4", Data: small, FileName: compressedExitVideoName(f.FileName)})
	}
	return out, notes
}

func mib(n int) int { return (n + (1 << 20) - 1) >> 20 }

// exitVideoNote turns what happened to over-limit videos into one chat line; "" when nothing was
// compressed or left out.
func exitVideoNote(notes []string) string {
	if len(notes) == 0 {
		return ""
	}
	return "🎬 " + strings.Join(notes, "\n🎬 ")
}

// compressedExitVideoName keeps the cut's name (the version label and edition grouping read it)
// and makes the container mp4, which the transcoder writes.
func compressedExitVideoName(name string) string {
	base := strings.TrimSuffix(filepath.Base(name), filepath.Ext(name))
	if base == "" || base == "." {
		base = "video"
	}
	return base + ".mp4"
}

func exitVideoExt(name string) string {
	switch ext := strings.ToLower(filepath.Ext(name)); ext {
	case ".mp4", ".mov", ".webm", ".mkv", ".m4v", ".avi":
		return ext
	}
	return ".mp4"
}

// exitVideoTranscoder is the re-encode; a variable so tests exercise fitExitVideos without ffmpeg.
var exitVideoTranscoder = transcodeExitVideo

// transcodeExitVideo re-encodes data to an H.264 mp4 under limit. It computes the bitrate from the
// clip's duration (ffprobe) and retries lower twice before giving up.
func transcodeExitVideo(ctx context.Context, data []byte, name string, limit int) ([]byte, error) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, fmt.Errorf("ffmpeg not found: %w", err)
	}
	dir, err := os.MkdirTemp("", "bothouse-exit-video-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	src := filepath.Join(dir, "in"+exitVideoExt(name))
	if err := os.WriteFile(src, data, 0o600); err != nil {
		return nil, err
	}
	dur := exitVideoDuration(ctx, src)
	target := int64(limit) - (256 << 10) // leave room for the container and audio
	if target < int64(limit)*3/4 {
		target = int64(limit) * 3 / 4
	}
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		out := filepath.Join(dir, fmt.Sprintf("out-%d.mp4", attempt))
		args := []string{"-v", "error", "-y", "-i", src, "-c:v", "libx264", "-preset", "veryfast"}
		if dur > 0 {
			kbps := int(float64(target*8)/dur.Seconds()/1000) - 64
			kbps = kbps * (100 - 12*attempt) / 100
			if kbps < 200 {
				kbps = 200
			}
			if kbps > 8000 {
				kbps = 8000
			}
			args = append(args, "-b:v", fmt.Sprintf("%dk", kbps),
				"-maxrate", fmt.Sprintf("%dk", kbps*6/5), "-bufsize", fmt.Sprintf("%dk", kbps*2))
		} else {
			args = append(args, "-crf", fmt.Sprintf("%d", 30+attempt*4))
		}
		width := 1280
		if attempt >= 2 {
			width = 854
		}
		args = append(args, "-vf", fmt.Sprintf("scale='min(%d,iw)':-2", width),
			"-c:a", "aac", "-b:a", "64k", "-movflags", "+faststart", out)
		runCtx, cancel := context.WithTimeout(ctx, exitVideoCompressTimeout)
		cmd := exec.CommandContext(runCtx, ffmpegPath, args...)
		var stderr strings.Builder
		cmd.Stderr = &stderr
		err := cmd.Run()
		cancel()
		if err != nil {
			lastErr = fmt.Errorf("ffmpeg: %w (%s)", err, strings.TrimSpace(stderr.String()))
			continue
		}
		b, err := os.ReadFile(out)
		if err != nil {
			lastErr = err
			continue
		}
		if len(b) > 0 && len(b) <= limit {
			return b, nil
		}
		lastErr = fmt.Errorf("still %d bytes, limit %d", len(b), limit)
	}
	return nil, lastErr
}

// exitVideoDuration asks ffprobe for the clip length; 0 when it cannot tell (the transcoder then
// falls back to CRF).
func exitVideoDuration(ctx context.Context, path string) time.Duration {
	probe, err := exec.LookPath("ffprobe")
	if err != nil {
		return 0
	}
	runCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(runCtx, probe, "-v", "error", "-show_entries", "format=duration",
		"-of", "default=nw=1:nk=1", path).Output()
	if err != nil {
		return 0
	}
	sec, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil || sec <= 0 {
		return 0
	}
	return time.Duration(sec * float64(time.Second))
}
