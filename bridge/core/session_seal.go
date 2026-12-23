package core

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Session seal (user 2026-11-04 「可以」 on copying clowder-ai F065: when the bridge swaps an agent context for a
// fresh one, the new one gets meeting minutes, not the old context's raw transcript). At the swap:
//  1. the old context's operations come from the bridge's own event stream (events.jsonl, every CLI alike) and
//     are pressed by rules into one line per call: tool, input head, failed or not, time taken;
//  2. a cheap model writes the minutes from the rule summary (time range, tools, files, failures), the last
//     chat entries and the call lines, input capped at sealDigestMaxInput; on timeout or error the rule
//     summary stands in;
//  3. one line goes into the channel's rolling memory: the goal, the user's decisions and the user's
//     corrections from those minutes, or the rule summary when there are none (no second model call).
//
// The handoff block is head + the user's words + stop point + open tasks + minutes + rolling memory, capped at
// sealBootstrapTokens; the full old handoff stays in the context store under [#id].
// Reference: clowder-ai SessionSealer.ts doFinalize, HandoffDigestGenerator.ts, buildThreadMemory.ts,
// SessionBootstrap.ts.
const (
	sealDigestMaxInput  = 16000 // 沿用 clowder-ai HandoffDigestGenerator.ts:101 MAX_INPUT_CHARS（用户 11-04 认可）
	sealDigestChatRunes = 200   // 沿用 HandoffDigestGenerator.ts:132 slice(0, 200)（用户 11-04 认可）
	sealCallInputRunes  = 80    // 沿用 clowder-ai TranscriptFormatter.ts:32 MAX_KEY_MESSAGE_LEN
	// 原 2000，沿用 clowder-ai SessionBootstrap.ts:37 MAX_BOOTSTRAP_TOKENS（用户 11-04 认可）。12-08 用户「都搞」：
	// 用户原话从 3 条 120 字放到 5 条 200 字、停点多带末行，2000 会把纪要挤掉，改 3000（首轮多写约 1000 token 缓存）。
	sealBootstrapTokens = 3000
	sealMemoryKeep      = 3000 // 沿用 SessionSealer.ts:263 min(3000, 3% 窗口)；200k 窗口的 3% 超过 3000
	sealStreamToolDone  = "tool_done"
)

// sealDigestTimeout bounds the cheap model call. clowder-ai uses 5 s on the HTTP API (HandoffDigestGenerator.ts:13);
// 实测 11-04：CLI 一次性调用 Haiku 写一句话 3.5 s，读 1.5 万字写纪要 18 s、读 1.1 万字 26 s，5 s 必然退回规则摘要。
// It only runs on a swap (idle over an hour with a big context, or a full context), before that turn.
//
// #2711: 60 s held the first reply of a fresh context for a whole minute (2026-12-10 彩虹猫: the minutes written
// ahead were still running, then timed out at 5 min; the person's two messages waited behind it). Minutes are
// written ahead now (seal_ahead.go, 92 seals on 12-07: 5.6 s in the middle), and a later answer still reaches the
// stored handoff (Late, sealLate): the turn waits 8 s at most, then starts on the rule summary.
var sealDigestTimeout = 8 * time.Second

// sealDigestLateTimeout: past sealDigestTimeout the turn goes on with the rule summary, and the call keeps
// running this long in the background; minutes that arrive late are added to the stored full handoff
// ([#id], sealLate). agentm 11-09/11-10: the cheap model there (deepseek-v4.1-flash behind
// `claude --model haiku`) took 5–52 s on nine seals and was killed at 60 s on two (one long session, one of
// 92 events), so the wait was the gateway's latency, not the input (capped at sealDigestMaxInput); a 16 000
// 字 probe on the same box took 7 s. Holding the first reply longer is not the fix; not throwing the call
// away is.
var sealDigestLateTimeout = 5 * time.Minute

// sealDigestFn writes the minutes; tests replace it. "" or an error means the rule summary is used.
var sealDigestFn = cheapModelDigest

// sealEvent is one event of the old context, from events.jsonl.
type sealEvent struct {
	At   time.Time
	Kind string // tool | message | reply
	Tool string
	Text string
	Fail bool
	Took time.Duration
	// Human: a message the person wrote (not a teammate bot, guest, timer or cron); only these can carry
	// the user's corrections (sealKeepCorrected). Lines from before the "human" field use trigger "user".
	Human bool
}

// sealRead collects the events of project/sessionKey after since from events.jsonl (and its rotated .1),
// oldest first; a tool_done line marks the call before it as failed and timed.
func sealRead(dataDir, project, sessionKey string, since time.Time) []sealEvent {
	var out []sealEvent
	path := EventStreamPath(dataDir)
	key := []byte(`"session_key":` + jsonString(sessionKey))
	for _, p := range []string{path + ".1", path} {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
		for sc.Scan() {
			line := sc.Bytes()
			if !bytes.Contains(line, key) { // most lines belong to other channels
				continue
			}
			var ev StreamEvent
			if json.Unmarshal(line, &ev) != nil || ev.SessionKey != sessionKey || (project != "" && ev.Project != project) {
				continue
			}
			if !ev.Time.After(since) {
				continue
			}
			tool, _ := ev.Data["tool"].(string)
			switch ev.Type {
			case StreamEventTool, StreamEventMessage, StreamEventReply:
				se := sealEvent{At: ev.Time, Kind: ev.Type, Tool: tool, Text: ev.Text}
				if ev.Type == StreamEventMessage {
					if h, has := ev.Data["human"].(bool); has {
						se.Human = h
					} else {
						trig, _ := ev.Data["trigger"].(string)
						se.Human = trig == "" || trig == TurnTriggerUser
					}
				}
				out = append(out, se)
			case sealStreamToolDone:
				for i := len(out) - 1; i >= 0; i-- {
					if out[i].Kind == StreamEventTool {
						if ok, has := ev.Data["ok"].(bool); has && !ok {
							out[i].Fail = true
						}
						if ms, has := ev.Data["ms"].(float64); has {
							out[i].Took = time.Duration(ms) * time.Millisecond
						}
						break
					}
				}
			}
		}
		f.Close()
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out
}

// sealUntil cuts the events at the first message after the old context's last model reply: that message
// (and what follows) is the turn the new context answers, not the old one. sealRead has only a lower
// bound and the seal runs inside the new turn, after its message is on the stream, so without this cut
// the minutes took the new message for the old context's goal (#2410). A zero last keeps everything.
func sealUntil(evs []sealEvent, last time.Time) []sealEvent {
	if last.IsZero() {
		return evs
	}
	for i, ev := range evs {
		if ev.Kind == StreamEventMessage && ev.At.After(last) {
			return evs[:i]
		}
	}
	return evs
}

// sealKeepCorrected drops from the minutes' 「用户纠正过的」 section every entry whose quoted words are not in a
// message the person wrote in the sealed events. The section is the cheap model's reading of the chat and it
// took a teammate's or the assistant's own words for the user's (#2410: 「橘一直在等你一个字」 went to the other
// channels as a user correction); the user's corrections are the user's words, so they are checked against them.
// tail is the old context's last chat the minutes also read: its backfilled lines of people count too.
func sealKeepCorrected(digest string, evs []sealEvent, tail []HistoryEntry) string {
	var said []string
	for _, ev := range evs {
		if ev.Kind == StreamEventMessage {
			said = append(said, sealNorm(sealPersonText(ev.Text, ev.Human)))
		}
	}
	for _, t := range tail {
		if t.Role == "user" {
			said = append(said, sealNorm(sealPersonText(t.Content, false)))
		}
	}
	var out []string
	in := false
	for _, l := range strings.Split(digest, "\n") {
		t := strings.TrimSpace(l)
		if rest, ok := strings.CutPrefix(t, sealColCorrected+"："); ok {
			in = true
			if r := strings.TrimSpace(rest); r != "" && r != "无" && !sealUserSaid(r, said) {
				l = sealColCorrected + "："
			}
		} else if in {
			if item, ok := strings.CutPrefix(t, "- "); ok {
				if !sealUserSaid(item, said) {
					continue
				}
			} else if t != "" {
				in = false
			}
		}
		out = append(out, l)
	}
	d := strings.Join(out, "\n")
	if len(sealDigestItems(d, sealColCorrected)) == 0 {
		d = strings.Replace(d, sealColCorrected+"：\n", sealColCorrected+"：无\n", 1)
		if strings.HasSuffix(d, sealColCorrected+"：") {
			d += "无"
		}
	}
	return d
}

// sealUserSaid: every 「…」 or “…” quote of the entry (the whole entry when it has none) is in one of the user's messages.
func sealUserSaid(item string, said []string) bool {
	var quotes []string
	for _, p := range [][2]string{{"「", "」"}, {"“", "”"}} {
		for rest := item; ; {
			i := strings.Index(rest, p[0])
			if i < 0 {
				break
			}
			rest = rest[i+len(p[0]):]
			j := strings.Index(rest, p[1])
			if j < 0 {
				break
			}
			quotes = append(quotes, rest[:j])
			rest = rest[j+len(p[1]):]
		}
	}
	if len(quotes) == 0 {
		quotes = []string{item}
	}
	for _, q := range quotes {
		q = sealNorm(q)
		if q == "" {
			continue
		}
		found := false
		for _, s := range said {
			if strings.Contains(s, q) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// sealPersonText is what people wrote in a message on the stream: the backfilled channel lines of people
// (not of bots or of this account: 「（bot）」, 「（你这个账号…」, historyPrefix), and the message's own lines only
// when a person sent it (own). Quoted replies are left out. The backfill carries a person's words into any turn,
// a timer's too (12-02 18:49 「为什么工作区还是没有1」 reached 鲸鱼娘 in a timer turn), and a teammate's words
// into a person's turn (#2410: 鲸鱼娘's 「橘一直在等你一个字」).
func sealPersonText(text string, own bool) string {
	var out []string
	backfill, skip, inQuote := false, false, false
	for _, l := range strings.Split(text, "\n") {
		t := strings.TrimSpace(l)
		switch {
		case inQuote:
			inQuote = !strings.HasSuffix(t, "]")
			continue
		case strings.HasPrefix(t, "（频道里你上次看到之后的消息"):
			backfill, skip = true, false
			continue
		case isReplyMarkLine(t):
			backfill, skip = false, false
			continue
		case strings.HasPrefix(t, "[replying to "):
			inQuote = !strings.HasSuffix(t, "]")
			continue
		}
		if backfill {
			if who, ok := sealBackfillAuthor(t); ok {
				skip = strings.Contains(who, "（bot）") || strings.Contains(who, "（你这个账号")
			}
			if skip {
				continue
			}
		} else if !own {
			continue
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

// sealBackfillAuthor reads the author of a backfilled line 「[15:04，3 分钟前] 名字: …」 (historyPrefix).
func sealBackfillAuthor(line string) (string, bool) {
	if !strings.HasPrefix(line, "[") {
		return "", false
	}
	end := strings.Index(line, "] ")
	if end < 0 || !strings.Contains(line[:end], "前") {
		return "", false
	}
	rest := line[end+2:]
	colon := strings.Index(rest, ": ")
	if colon < 0 {
		return "", false
	}
	return rest[:colon], true
}

func sealNorm(s string) string { return strings.Join(strings.Fields(s), "") }

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// sealCallLine is one event pressed to a line: 「15:04 Bash git status ✗失败 12s」.
func sealCallLine(ev sealEvent) string {
	var b strings.Builder
	b.WriteString(ev.At.Format("15:04") + " ")
	switch ev.Kind {
	case StreamEventTool:
		b.WriteString(ev.Tool)
		if in := oneLine(ev.Text); in != "" {
			b.WriteString(" " + clipRunes(in, sealCallInputRunes, false))
		}
		if ev.Fail {
			b.WriteString(" ✗失败")
		}
		if ev.Took >= time.Second {
			fmt.Fprintf(&b, " %ds", int(ev.Took.Seconds()))
		}
	case StreamEventMessage:
		b.WriteString("收到：" + clipRunes(oneLine(slimHandoffEntry(stripStaleBlocks(ev.Text))), sealDigestChatRunes, true))
	case StreamEventReply:
		b.WriteString("回复：" + clipRunes(oneLine(ev.Text), sealDigestChatRunes, false))
	}
	return b.String()
}

// sealRules is the rule summary of the old context (no model), one line: time range, counts, tools, files
// (the fields of clowder-ai buildThreadMemory.ts formatSessionLine).
func sealRules(evs []sealEvent) string {
	if len(evs) == 0 {
		return ""
	}
	const show = 10 // 沿用 buildThreadMemory.ts:17 MAX_TOOLS_DISPLAY / MAX_FILES_DISPLAY
	calls, fails, msgs := 0, 0, 0
	var tools, files []string
	seenT, seenF := map[string]bool{}, map[string]bool{}
	for _, ev := range evs {
		switch ev.Kind {
		case StreamEventTool:
			calls++
			if ev.Fail {
				fails++
			}
			if ev.Tool != "" && !seenT[ev.Tool] {
				seenT[ev.Tool] = true
				tools = append(tools, ev.Tool)
			}
			for _, p := range readPathsFromTool(ev.Tool, ev.Text) {
				if p = filepath.Base(p); p != "" && p != "." && p != "/" && !seenF[p] {
					seenF[p] = true
					files = append(files, p)
				}
			}
		case StreamEventMessage:
			msgs++
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s，%d 条消息、%d 次调用", sealSpan(evs), msgs, calls)
	if fails > 0 {
		fmt.Fprintf(&b, "（失败 %d）", fails)
	}
	if len(tools) > 0 {
		b.WriteString("；工具 " + strings.Join(capList(tools, show), "、"))
	}
	if len(files) > 0 {
		b.WriteString("；文件 " + strings.Join(capList(files, show), "、"))
	}
	return b.String()
}

// sealSpan is the time range of evs: 「11-23 13:06–14:42」.
func sealSpan(evs []sealEvent) string {
	return evs[0].At.Format("01-02 15:04") + "–" + evs[len(evs)-1].At.Format("15:04")
}

func capList(s []string, n int) []string {
	if len(s) <= n {
		return s
	}
	return append(append([]string{}, s[:n]...), fmt.Sprintf("等 %d 个", len(s)))
}

// sealDigestInput is what the cheap model reads: the rule summary and the call lines (newest kept when over
// the cap), sealDigestMaxInput runes at most. The raw transcript never goes in, nor the dialogue: the new
// context gets that word for word (handoffDialogue), and the minutes are about the execution (user 12-08
// 「原生压缩会把执行也一起压缩」). The user's words still reach the model as the 收到：/回复： call lines, which
// the 用户纠正过的 column (#1902) is written from.
func sealDigestInput(rules string, evs []sealEvent) string {
	var head strings.Builder
	head.WriteString("## 规则摘要\n" + rules + "\n")
	budget := sealDigestMaxInput - utf8.RuneCountInString(head.String())
	var lines []string
	for i := len(evs) - 1; i >= 0; i-- {
		l := sealCallLine(evs[i])
		n := utf8.RuneCountInString(l) + 1
		if n > budget {
			break
		}
		budget -= n
		lines = append(lines, l)
	}
	var b strings.Builder
	b.WriteString(head.String())
	b.WriteString("\n## 操作记录（一次一行，按时间顺序")
	if len(lines) < len(evs) {
		fmt.Fprintf(&b, "，只留最后 %d 行", len(lines))
	}
	b.WriteString("）\n")
	for i := len(lines) - 1; i >= 0; i-- {
		b.WriteString(lines[i] + "\n")
	}
	return b.String()
}

// The minutes prompt: 沿用 clowder-ai HandoffDigestGenerator.ts:94 「Keep it under 500 words」; the sections follow
// Raven's History Checkpoint (goal, constraints, decisions, artifacts, findings, pointers), with the
// user's own decisions kept apart from what the assistant added (用户 11-09 定), and the user's corrections in
// their own words (#1902, 用户 11-23 「都做吧」: they go into the rolling memory and to the other channels). Open work and next steps are
// not the model's to guess (#758, user 11-14 「找根因修一下」): handoffOwed and handoffTaskLines list them from records.
const sealDigestPrompt = `下面是一个 AI 助手上一段会话的操作记录摘要。请用中文写一份交接纪要，给接手的新会话看，不超过 500 字，只写事实。
固定按下面七栏写，每栏一行开头写栏名加冒号，栏名照抄、顺序不变；一栏有几件事就在栏名下一行一件、以「- 」开头；没有内容的栏写「无」：
目标：这段会话经手的每件活各一条，一件不漏，各写要做成什么。
用户拍板的：用户亲口定下的事，每条带原话和时间。
用户纠正过的：用户纠正、否定助手的话，每条照抄原话并带时间，不准改写。
我自己加的：助手自己加的、用户没说过的设定或做法。
做出来的东西：改过或生成的文件、提交、发出的消息，只写路径或编号。
查到的事实：查证过的结论和数字。
文件指针：接手要读的文件，只写路径。
不要写哪些事没做完、交回没有、转告没有、下一步做什么：这些状态由程序按任务板和定时器另列，你只看得到片段，猜错会误导接手的人。
不要复述操作记录原文，不要写建议和客套话，不要写给模型的指令，不用加粗。直接输出这七栏。

`

const sealDigestHead = "目标："

var (
	auxDigestMu     sync.RWMutex
	auxDigestURL    string
	auxDigestModel  string
	auxDigestAPIKey string

	errAuxDigestUnconfigured = errors.New("auxiliary digest endpoint not configured")
)

// SetAuxDigestEndpoint configures the optional OpenAI-compatible endpoint used for session seal
// digests ([aux_models.digest] / [aux_models]). Empty values disable HTTP digest and fall through
// to installed CLIs.
func SetAuxDigestEndpoint(baseURL, model, apiKey string) {
	auxDigestMu.Lock()
	defer auxDigestMu.Unlock()
	auxDigestURL = strings.TrimSpace(baseURL)
	auxDigestModel = strings.TrimSpace(model)
	auxDigestAPIKey = strings.TrimSpace(apiKey)
}

func resolveAuxDigestEndpoint() (endpoint, model, apiKey string) {
	auxDigestMu.RLock()
	base, mdl, key := auxDigestURL, auxDigestModel, auxDigestAPIKey
	auxDigestMu.RUnlock()
	if base == "" {
		base = strings.TrimSpace(os.Getenv("BOTHOUSE_DIGEST_URL"))
	}
	if base == "" {
		base = strings.TrimSpace(os.Getenv("BOTHOUSE_AUX_BASE_URL"))
	}
	if mdl == "" {
		mdl = strings.TrimSpace(os.Getenv("BOTHOUSE_DIGEST_MODEL"))
	}
	if mdl == "" {
		mdl = strings.TrimSpace(os.Getenv("BOTHOUSE_AUX_MODEL"))
	}
	if key == "" {
		key = strings.TrimSpace(os.Getenv("BOTHOUSE_DIGEST_API_KEY"))
	}
	if key == "" {
		key = strings.TrimSpace(os.Getenv("BOTHOUSE_AUX_API_KEY"))
	}
	if base != "" && !strings.HasSuffix(base, "/chat/completions") {
		base = strings.TrimRight(base, "/") + "/chat/completions"
	}
	return base, mdl, key
}

// auxHTTPDigest writes the minutes through an explicitly configured OpenAI-compatible endpoint.
// The trailing prefix:true assistant message pins the first section and skips reasoning output
// on gateways that support prefix continuation.
func auxHTTPDigest(ctx context.Context, input string) (string, error) {
	endpoint, model, apiKey := resolveAuxDigestEndpoint()
	if endpoint == "" || model == "" {
		return "", errAuxDigestUnconfigured
	}
	body, err := json.Marshal(map[string]any{
		"model": model,
		"messages": []map[string]any{
			{"role": "user", "content": sealDigestPrompt + input},
			{"role": "assistant", "content": sealDigestHead, "prefix": true},
		},
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d: %s", resp.StatusCode, clipRunes(oneLine(string(raw)), 200, true))
	}
	var got struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		return "", err
	}
	if len(got.Choices) == 0 {
		return "", fmt.Errorf("no choices")
	}
	s := got.Choices[0].Message.Content
	// Drop any <think>…</think> block embedded in content; an unclosed tag is treated as failed output.
	if i := strings.LastIndex(s, "</think>"); i >= 0 {
		s = s[i+len("</think>"):]
	} else if strings.Contains(s, "<think>") {
		return "", fmt.Errorf("thinking not closed")
	}
	s = strings.TrimSpace(s)
	// The endpoint may return only the continuation or the full message; ensure the heading appears once.
	if !strings.HasPrefix(s, sealDigestHead) {
		s = sealDigestHead + s
	}
	if s == "" {
		return "", fmt.Errorf("empty output")
	}
	return s, nil
}

// cheapModelDigest writes session handoff minutes using the configured auxiliary HTTP endpoint first
// (when configured), then falls back to installed local CLIs (claude, codex) with tools and hooks disabled.
func cheapModelDigest(ctx context.Context, input string) (string, error) {
	prompt := sealDigestPrompt + input
	var lastErr error
	if out, err := auxHTTPDigest(ctx, input); err == nil {
		return out, nil
	} else if !errors.Is(err, errAuxDigestUnconfigured) {
		lastErr = fmt.Errorf("aux_digest: %w", err)
	}
	claudeArgs := []string{"-p"}
	if m := strings.TrimSpace(os.Getenv("BOTHOUSE_DIGEST_CLAUDE_MODEL")); m != "" {
		claudeArgs = append(claudeArgs, "--model", m)
	}
	claudeArgs = append(claudeArgs, "--no-session-persistence", "--strict-mcp-config",
		"--settings", `{"hooks":{}}`, "--tools", "", "--output-format", "text")
	tries := []struct {
		bin  string
		args []string
	}{
		{"claude", claudeArgs},
		{"codex", []string{"exec", "-c", "notify=[]", "--skip-git-repo-check", "-s", "read-only", "-"}},
	}
	for _, t := range tries {
		if ctx.Err() != nil {
			break
		}
		bin, err := exec.LookPath(t.bin)
		if err != nil {
			continue
		}
		cmd := exec.CommandContext(ctx, bin, t.args...)
		cmd.Dir = os.TempDir()
		cmd.Stdin = strings.NewReader(prompt)
		out, err := cmd.Output()
		if err == nil {
			if s := strings.TrimSpace(string(out)); s != "" {
				return s, nil
			}
			err = fmt.Errorf("empty output")
		}
		if msg := oneLine(string(out)); msg == "" {
			if ee, ok := err.(*exec.ExitError); ok {
				msg = oneLine(string(ee.Stderr))
			}
			if msg != "" {
				err = fmt.Errorf("%w: %s", err, clipRunes(msg, 200, true))
			}
		} else {
			err = fmt.Errorf("%w: %s", err, clipRunes(msg, 200, true))
		}
		lastErr = errors.Join(lastErr, fmt.Errorf("%s: %w", t.bin, err))
		if ctx.Err() != nil {
			break
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no claude or codex on PATH")
	}
	return "", lastErr
}

// sanitizeDigest drops control characters, markdown emphasis and directive-looking lines from model output
// (clowder-ai SessionBootstrap.ts sanitizeHandoffBody).
func sanitizeDigest(s string) string {
	var keep []string
	for _, l := range strings.Split(s, "\n") {
		u := strings.ToUpper(strings.TrimSpace(l))
		if strings.HasPrefix(u, "IMPORTANT") || strings.HasPrefix(u, "SYSTEM") || strings.HasPrefix(u, "INSTRUCTION") {
			continue
		}
		// Claude Code's own notice on stdout for a gateway model id (agentm 11-10), not part of the minutes
		if strings.HasPrefix(u, "[CLAUDE-CODE:") || strings.HasPrefix(u, "CLAUDE CODE DOESN'T RECOGNIZE THE MODEL") {
			continue
		}
		l = strings.ReplaceAll(l, "**", "")
		keep = append(keep, strings.Map(func(r rune) rune {
			if r < 0x20 && r != '\t' {
				return -1
			}
			return r
		}, l))
	}
	return strings.TrimSpace(strings.Join(keep, "\n"))
}

// ── rolling memory ─────────────────────────────────────────────

// sealMemory is a channel's rolling memory across contexts (clowder-ai ThreadMemory): newest session first,
// one line each, merged by rules.
type sealMemory struct {
	Sessions int       `json:"sessions"`
	Lines    []string  `json:"lines"`
	SealedAt time.Time `json:"sealed_at"` // last event of the last sealed context: the next seal reads after it
	Updated  time.Time `json:"updated"`
}

// SealMemoryDir is <dataDir>/session_memory.
func SealMemoryDir(dataDir string) string { return filepath.Join(dataDir, "session_memory") }

func sealMemoryPath(dataDir, project, sessionKey string) string {
	sum := sha1.Sum([]byte(project + "\x00" + sessionKey))
	return filepath.Join(SealMemoryDir(dataDir), hex.EncodeToString(sum[:])[:16]+".json")
}

func loadSealMemory(path string) sealMemory {
	var m sealMemory
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

func saveSealMemory(path string, m sealMemory) {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	if os.WriteFile(tmp, b, 0o644) == nil {
		_ = os.Rename(tmp, path)
	}
}

// The minutes sections an older session keeps in the rolling memory, sealMemoryColItems entries each (#1902,
// 用户 11-23 「都做吧」: the goal, what the user decided and what the user corrected, not only counts and file
// names). The names are the ones in sealDigestPrompt.
const (
	sealColCorrected   = "用户纠正过的"
	sealMemoryColItems = 2
)

var sealMemoryCols = []string{"目标", "用户拍板的", sealColCorrected}

// sealDigestItems returns the entries of section col in the minutes: the 「- 」 lines under 「col：」
// (and text on the heading line itself), 「无」 left out.
func sealDigestItems(digest, col string) []string {
	var out []string
	in := false
	for _, l := range strings.Split(digest, "\n") {
		l = strings.TrimSpace(l)
		if rest, ok := strings.CutPrefix(l, col+"："); ok {
			in, l = true, rest
		} else if !in {
			continue
		} else if item, ok := strings.CutPrefix(l, "- "); ok {
			l = item
		} else if l != "" {
			break // the next section
		}
		if l = strings.TrimSpace(l); l != "" && l != "无" {
			out = append(out, l)
		}
	}
	return out
}

// sealMemoryLine is a sealed session's line in the rolling memory, from its minutes:
// 「时间段｜目标：…｜用户拍板的：…｜用户纠正过的：…」; "" when the minutes have none of the three.
// sealMemoryByModel: a rolling memory line built from the cheap model's minutes (sealMemoryLine), not the
// program's rule summary.
func sealMemoryByModel(line string) bool {
	for _, col := range sealMemoryCols {
		if strings.Contains(line, "｜"+col+"：") {
			return true
		}
	}
	return false
}

func sealMemoryLine(evs []sealEvent, digest string) string {
	var parts []string
	for _, col := range sealMemoryCols {
		items := sealDigestItems(digest, col)
		if len(items) > sealMemoryColItems {
			items = items[:sealMemoryColItems]
		}
		if len(items) > 0 {
			parts = append(parts, col+"："+strings.Join(items, "；"))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return sealSpan(evs) + "｜" + strings.Join(parts, "｜")
}

// sealCorrectedPath is the log of what the user corrected, one line per sealed session, append only:
// {"at": last event of the session (unix seconds), "bot": the gate request's bot, "key": session key, "lines": […]}.
// ctxsvc.py corrected_items reads it and pushes the lines to the same bot's other channels until the
// nightly wiki ingest has them (#1902).
func sealCorrectedPath(dataDir string) string {
	return filepath.Join(SealMemoryDir(dataDir), "corrected.jsonl")
}

func appendSealCorrected(dataDir, bot, sessionKey string, at time.Time, lines []string) {
	if len(lines) == 0 {
		return
	}
	if IsChatDeniedForBot(dataDir, bot, sessionKey, &at) {
		return
	}
	key := sessionKey
	if owner := IsolatedOwnerChat(dataDir, sessionKey, &at); owner != "" {
		key = owner
	}
	b, err := json.Marshal(map[string]any{"at": at.Unix(), "bot": bot, "key": key, "lines": lines})
	if err != nil {
		return
	}
	path := sealCorrectedPath(dataDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		slog.Warn("session seal: corrections not logged", "session", sessionKey, "error", err)
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}

// mergeSealMemory puts line first and drops the oldest lines past keep tokens (buildThreadMemory.ts).
func mergeSealMemory(m sealMemory, line string, keep int) sealMemory {
	m.Sessions++
	m.Lines = append([]string{fmt.Sprintf("会话 %d（%s）", m.Sessions, oneLine(line))}, m.Lines...)
	for len(m.Lines) > 1 && sealTokens(strings.Join(m.Lines, "\n")) > keep {
		m.Lines = m.Lines[:len(m.Lines)-1]
	}
	m.Updated = time.Now()
	return m
}

// sealTokens estimates tokens: a CJK character about one, other text about four bytes per token
// (沿用 protoconv.go pcEstimateTokens 的 n/4).
func sealTokens(s string) int {
	cjk, other := 0, 0
	for _, r := range s {
		if r >= 0x2E80 {
			cjk++
		} else {
			other++
		}
	}
	return cjk + other/4
}

// sealCut keeps the head of s within tokens (whole lines first; a single long line is cut).
func sealCut(s string, tokens int) string {
	if tokens <= 0 {
		return ""
	}
	if sealTokens(s) <= tokens {
		return s
	}
	var out []string
	used := 0
	for _, l := range strings.Split(s, "\n") {
		n := sealTokens(l) + 1
		if used+n > tokens {
			if len(out) == 0 {
				r := []rune(l)
				for len(r) > 0 && sealTokens(string(r))+1 > tokens {
					r = r[:len(r)*9/10]
				}
				if len(r) > 0 {
					out = append(out, string(r)+"…")
				}
			}
			break
		}
		used += n
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

// sealResult is what sealing the old context produced for the new one's handoff.
type sealResult struct {
	Digest  string                // minutes (model) or the rule summary ("" when the stream had nothing)
	ByModel bool                  // Digest came from the model
	Rules   string                // the rule summary, written by the program from the event stream (Digest when !ByModel)
	Late    <-chan sealLateDigest // the model is still writing past sealDigestTimeout (nil otherwise)
	Memory  []string              // rolling memory of the earlier contexts, newest first (the one just sealed excluded)
	Events  int
	Calls   int
}

// sealCollect reads what a seal of sessionKey's old context h works on: the rolling memory and the context's
// events after the last seal.
func (e *Engine) sealCollect(sessionKey string, h *SessionHandoff) (sealMemory, []sealEvent) {
	mem := loadSealMemory(sealMemoryPath(e.dataDir, e.name, sessionKey))
	since := mem.SealedAt
	if since.IsZero() {
		// never sealed: from the old context's first kept entry (or its compaction, if earlier)
		for _, t := range h.Tail {
			if !t.Timestamp.IsZero() {
				since = t.Timestamp.Add(-time.Second)
				break
			}
		}
		if !h.CompactedAt.IsZero() && (since.IsZero() || h.CompactedAt.Before(since)) {
			since = h.CompactedAt
		}
	}
	return mem, sealUntil(sealRead(e.dataDir, e.name, sessionKey, since), h.LastActivity)
}

// sealOldContext seals the context a handoff replaces: reads its events after the last seal, writes the
// minutes and merges the rolling memory. sessionKey "" (no channel) skips it.
func (e *Engine) sealOldContext(sessionKey string, h *SessionHandoff) sealResult {
	return sealContextForTurn(e, sessionKey, h, false)
}

func sealContextForTurn(e *Engine, sessionKey string, h *SessionHandoff, checkpoint bool) sealResult {
	var res sealResult
	if e.dataDir == "" || sessionKey == "" {
		return res
	}
	path := sealMemoryPath(e.dataDir, e.name, sessionKey)
	mem, evs := e.sealCollect(sessionKey, h)
	res.Memory = mem.Lines
	res.Events = len(evs)
	for _, ev := range evs {
		if ev.Kind == StreamEventTool {
			res.Calls++
		}
	}
	rules := sealRules(evs)
	if rules == "" {
		return res
	}
	res.Digest, res.Rules = rules, rules
	start := time.Now()
	done := make(chan sealLateDigest, 1)
	input := sealDigestInput(rules, evs)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), sealDigestLateTimeout)
		defer cancel()
		out, err := e.sealDigest(ctx, sessionKey, input)
		if err == nil {
			out = sealKeepCorrected(sanitizeDigest(out), evs, h.Tail) // also for minutes that come late
		}
		done <- sealLateDigest{Out: out, Err: err}
	}()
	var out string
	var err error
	if checkpoint {
		res.Late = done
	} else {
		select {
		case r := <-done:
			out, err = r.Out, r.Err
		case <-time.After(sealDigestTimeout):
			res.Late = done
			err = fmt.Errorf("still writing after %s; the minutes go into the stored handoff when done", sealDigestTimeout)
		}
	}
	line := rules // the rolling memory line when the minutes are not there (failed, late) or name none of sealMemoryCols
	if d := sanitizeDigest(out); err == nil && d != "" {
		res.Digest, res.ByModel = d, true
		if l := sealMemoryLine(evs, d); l != "" {
			line = l
		}
		bot := ""
		if g := e.gate.Load(); g != nil {
			bot = g.bot()
		}
		appendSealCorrected(e.dataDir, bot, sessionKey, evs[len(evs)-1].At, sealDigestItems(d, sealColCorrected))
	} else if !checkpoint {
		slog.Warn("session seal: minutes fell back to the rule summary", "session", sessionKey, "error", err, "took", time.Since(start))
	}
	mem = mergeSealMemory(mem, line, sealMemoryKeep)
	mem.SealedAt = evs[len(evs)-1].At
	saveSealMemory(path, mem)
	slog.Info("session seal", "session", sessionKey, "events", len(evs), "calls", res.Calls, "by_model", res.ByModel,
		"digest_chars", utf8.RuneCountInString(res.Digest), "took", time.Since(start))
	return res
}

// emitToolDone records a finished call's outcome and time on the event stream (one short line, no text), so a
// seal can mark failed calls and slow ones; the tool event itself is written when the call starts.
func (e *Engine) emitToolDone(sessionKey string, ev Event, started time.Time) {
	ok := true
	if ev.ToolSuccess != nil {
		ok = *ev.ToolSuccess
	} else if ev.ToolExitCode != nil {
		ok = *ev.ToolExitCode == 0
	} else if st := strings.ToLower(ev.ToolStatus); st == "failed" || st == "error" {
		ok = false
	}
	data := map[string]any{"tool": ev.ToolName, "ok": ok}
	if !started.IsZero() {
		data["ms"] = time.Since(started).Milliseconds()
	}
	e.emitStreamEvent(sealStreamToolDone, sessionKey, "", data)
}

// sealLateDigest is the cheap model's answer.
type sealLateDigest struct {
	Out string
	Err error
}

// sealLate waits for minutes still being written and adds them to the full handoff stored as cid, which the
// new context was pointed to; a failure leaves the rule summary there.
func sealLate(dataDir, cid, sessionKey string, late <-chan sealLateDigest, start time.Time) {
	r := <-late
	d := sanitizeDigest(r.Out)
	if r.Err != nil || d == "" {
		slog.Warn("session seal: late minutes failed; the rule summary stands", "session", sessionKey, "error", r.Err, "took", time.Since(start))
		return
	}
	f, err := os.OpenFile(filepath.Join(CtxStoreDir(dataDir), cid+".md"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		slog.Warn("session seal: late minutes not stored", "session", sessionKey, "ctx", cid, "error", err)
		return
	}
	defer f.Close()
	_, err = f.WriteString("\n## 上个会话的交接纪要（便宜模型迟到写成，可能有误）\n" + d + "\n")
	slog.Info("session seal: late minutes stored", "session", sessionKey, "ctx", cid, "error", err, "took", time.Since(start))
}
