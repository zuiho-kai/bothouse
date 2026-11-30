package discord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/model"

	"github.com/bwmarrin/discordgo"
	"github.com/chenhg5/cc-connect/core"
)

type progressREST struct {
	botID       string
	seenAuth    []string
	messages    map[string][]*discordgo.Message
	thread      bool
	loseACK     bool
	failHistory bool
	postStatus  int // non-zero: reply to POST /messages with this HTTP status
	sends       int
	guild       string
	channelType discordgo.ChannelType
	components  []string // raw components of each POST
	edits       []string // raw body of each PATCH
	callbacks   []string // raw body of each interaction callback
	anyMentions bool     // accept sends that do not suppress mentions (preview cards)
	renames     []string // raw body of each channel PATCH (thread rename)
	renameCode  int      // non-zero: reply to a channel PATCH with this HTTP status
	// reopenStatus makes a channel PATCH archived=false fail with this status.
	reopenStatus int
	// archiveTimestamp is returned as ThreadMetadata.ArchiveTimestamp on GET.
	archiveTimestamp time.Time
	// threadArchived makes GET /channels/<id> report an already archived thread.
	threadArchived bool
	archives       []string // channel IDs PATCHed with archived=true
	unarchives     []string // channel IDs PATCHed with archived=false
	// archivedThreads refuses POSTs to these channels with Discord 50083 until
	// a PATCH archived=false clears the entry.
	archivedThreads map[string]bool
	threadCreates   []string // raw body of each POST .../threads
}

func (r *progressREST) RoundTrip(req *http.Request) (*http.Response, error) {
	r.seenAuth = append(r.seenAuth, req.Header.Get("Authorization"))
	if err := req.Context().Err(); err != nil {
		return nil, err
	}
	path := strings.Split(strings.Trim(req.URL.Path, "/"), "/")
	channel := ""
	for i, v := range path {
		if v == "channels" && i+1 < len(path) {
			channel = path[i+1]
		}
	}
	code := 200
	var body any = map[string]any{}
	switch {
	case req.Method == "GET" && strings.HasSuffix(req.URL.Path, "/messages"):
		if r.failHistory {
			return nil, errors.New("history unavailable")
		}
		body = r.messages[channel]
		if body == nil {
			body = []any{}
		}
	case req.Method == "POST" && strings.HasSuffix(req.URL.Path, "/messages"):
		if r.archivedThreads[channel] {
			b, _ := json.Marshal(map[string]any{"code": 50083, "message": "Cannot execute action on an archived thread"})
			return &http.Response{StatusCode: 400, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(string(b))), Request: req}, nil
		}
		// Components are interfaces discordgo cannot decode; keep them raw.
		var data struct {
			Embeds          []*discordgo.MessageEmbed         `json:"embeds"`
			AllowedMentions *discordgo.MessageAllowedMentions `json:"allowed_mentions"`
			Components      json.RawMessage                   `json:"components"`
		}
		if err := json.NewDecoder(req.Body).Decode(&data); err != nil {
			return nil, err
		}
		if !r.anyMentions && (data.AllowedMentions == nil || len(data.AllowedMentions.Parse) > 0 || len(data.AllowedMentions.Users) > 0) {
			return nil, errors.New("mentions not suppressed")
		}
		if r.postStatus != 0 {
			b, _ := json.Marshal(map[string]any{"code": 50001, "message": "Missing Access"})
			return &http.Response{StatusCode: r.postStatus, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(string(b))), Request: req}, nil
		}
		r.sends++
		r.components = append(r.components, string(data.Components))
		m := &discordgo.Message{ID: fmt.Sprint(r.sends + 100), ChannelID: channel, Author: &discordgo.User{ID: "bot"}, Embeds: data.Embeds, Timestamp: time.Now()}
		if r.botID != "" {
			m.Author.ID = r.botID
		}
		r.messages[channel] = append([]*discordgo.Message{m}, r.messages[channel]...)
		body = m
		if r.loseACK {
			r.loseACK = false
			return nil, errors.New("lost successful POST response")
		}
	case req.Method == "PATCH" && !strings.Contains(req.URL.Path, "/messages/"):
		raw, _ := io.ReadAll(req.Body)
		r.renames = append(r.renames, string(raw))
		var patch struct {
			Archived *bool `json:"archived"`
		}
		_ = json.Unmarshal(raw, &patch)
		if patch.Archived != nil && *patch.Archived {
			r.archives = append(r.archives, channel)
		}
		if patch.Archived != nil && !*patch.Archived {
			r.unarchives = append(r.unarchives, channel)
			if r.archivedThreads != nil {
				delete(r.archivedThreads, channel)
			}
			if r.reopenStatus != 0 {
				h := http.Header{"Content-Type": []string{"application/json"}}
				b, _ := json.Marshal(map[string]any{"message": "You are being rate limited.", "retry_after": 1, "global": false})
				if r.reopenStatus == 429 {
					h.Set("Retry-After", "1")
				}
				return &http.Response{StatusCode: r.reopenStatus, Header: h, Body: io.NopCloser(strings.NewReader(string(b))), Request: req}, nil
			}
		}
		if r.renameCode != 0 {
			h := http.Header{"Content-Type": []string{"application/json"}}
			b, _ := json.Marshal(map[string]any{"code": 50083, "message": "Thread is archived"})
			if r.renameCode == 429 {
				// Source: Discord's thread rename limit is 2 per 10 minutes per channel.
				h.Set("Retry-After", "600")
				b, _ = json.Marshal(map[string]any{"message": "You are being rate limited.", "retry_after": 600, "global": false})
			}
			return &http.Response{StatusCode: r.renameCode, Header: h, Body: io.NopCloser(strings.NewReader(string(b))), Request: req}, nil
		}
		body = &discordgo.Channel{ID: channel, Type: discordgo.ChannelTypeGuildPublicThread}
	case req.Method == "PATCH":
		raw, _ := io.ReadAll(req.Body)
		r.edits = append(r.edits, string(raw))
		body = &discordgo.Message{ID: "101", ChannelID: channel}
	case req.Method == "POST" && strings.HasSuffix(req.URL.Path, "/callback"):
		raw, _ := io.ReadAll(req.Body)
		r.callbacks = append(r.callbacks, string(raw))
		code = 204
		body = nil
	case strings.HasSuffix(req.URL.Path, "/threads"):
		r.thread = true
		raw, _ := io.ReadAll(req.Body)
		r.threadCreates = append(r.threadCreates, string(raw))
		body = &discordgo.Channel{ID: "101", Type: discordgo.ChannelTypeGuildPublicThread}
	case req.Method == "GET":
		if channel == "101" && !r.thread {
			code = 404
			body = map[string]any{"code": 10003, "message": "Unknown Channel"}
		} else {
			ch := &discordgo.Channel{ID: channel, Type: r.channelType, GuildID: r.guild}
			if !r.archiveTimestamp.IsZero() {
				ch.ThreadMetadata = &discordgo.ThreadMetadata{ArchiveTimestamp: r.archiveTimestamp}
			}
			if r.threadArchived || r.archivedThreads[channel] {
				ch.ThreadMetadata = &discordgo.ThreadMetadata{Archived: true}
			}
			body = ch
		}
	default:
		return nil, fmt.Errorf("unexpected API request %s %s", req.Method, req.URL.Path)
	}
	b, _ := json.Marshal(body)
	return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(string(b))), Request: req}, nil
}

func TestPublicTaskWorkerUsesOwnAccountSameThread(t *testing.T) {
	transport := &progressREST{messages: map[string][]*discordgo.Message{}}
	newPlatform := func(id, token string) *Platform {
		session, err := discordgo.New(token)
		if err != nil {
			t.Fatal(err)
		}
		session.Client = &http.Client{Transport: transport}
		session.MaxRestRetries = 0
		return &Platform{session: session, botID: id}
	}
	lead, worker := newPlatform("lead", "Bot fixture-lead"), newPlatform("worker", "Bot fixture-worker")
	task := &model.Task{ID: "task-member", Title: "Task", ChannelID: "room", CreatedAt: time.Now(), UpdatedAt: time.Now()}
	transport.botID = "lead"
	if err := lead.EnsureTaskCard(context.Background(), task, core.LangEnglish); err != nil {
		t.Fatal(err)
	}
	for _, auth := range transport.seenAuth {
		if auth != "Bot fixture-lead" {
			t.Fatal("card used wrong account")
		}
	}
	transport.seenAuth = nil
	transport.botID, transport.loseACK = "worker", true
	ev := model.TaskEvent{ID: "task-member:2", Summary: "gjiang: Started", ReporterProject: "gjiang", Timestamp: time.Now(), IsKeyFact: true}
	if err := worker.PublishTaskFact(context.Background(), task, ev, core.LangEnglish); err == nil {
		t.Fatal("lost ACK was not surfaced")
	}
	if err := worker.PublishTaskFact(context.Background(), task, ev, core.LangEnglish); err != nil {
		t.Fatal(err)
	}
	if transport.sends != 2 || len(transport.messages[task.ThreadID]) != 1 || transport.messages[task.ThreadID][0].Author.ID != "worker" {
		t.Fatal("worker fact duplicated or sent outside shared thread")
	}
	for _, auth := range transport.seenAuth {
		if auth != "Bot fixture-worker" {
			t.Fatal("worker fact used creator account")
		}
	}
}

func TestPublicTaskWorkerDetailResumesAfterLostACK(t *testing.T) {
	transport := &progressREST{messages: map[string][]*discordgo.Message{}, botID: "worker"}
	session, _ := discordgo.New("Bot fixture-worker")
	session.Client = &http.Client{Transport: transport}
	session.MaxRestRetries = 0
	worker := &Platform{session: session, botID: "worker"}
	task := &model.Task{ID: "shared-task", ChannelID: "room", ThreadID: "shared-thread"}
	ev := model.TaskEvent{ID: "shared-task:7", Seq: 7, Summary: "Worker result", Detail: strings.Repeat("进展🙂", maxDiscordLen), Timestamp: time.Now()}
	parts := core.SplitMessageCodeFenceAware(ev.ThreadText(), maxDiscordLen)
	// Simulate a partial delivery: first part confirmed, the next POST lost ACK.
	if err := worker.publishTaskFactPart(context.Background(), task, ev, core.LangEnglish, taskFactMarker(task, ev, 0, len(parts)), parts[0]); err != nil {
		t.Fatal(err)
	}
	transport.loseACK = true
	if err := worker.PublishTaskFact(context.Background(), task, ev, core.LangEnglish); err == nil {
		t.Fatal("lost detail ACK was not surfaced")
	}
	if err := worker.PublishTaskFact(context.Background(), task, ev, core.LangEnglish); err != nil {
		t.Fatal(err)
	}
	messages := transport.messages[task.ThreadID]
	if transport.sends != len(parts) || len(messages) != len(parts) || len(transport.messages[task.ChannelID]) != 0 {
		t.Fatal("missing detail, duplicate delivery, or escaped shared thread")
	}
	for i, part := range parts {
		m := messages[len(messages)-1-i]
		if m.Author.ID != "worker" || m.Embeds[0].Description != part {
			t.Fatal("worker identity or public result text lost")
		}
	}
	for _, auth := range transport.seenAuth {
		if auth != "Bot fixture-worker" {
			t.Fatal("detail used creator account")
		}
	}
}

func TestPublicTaskCardLostACKReconciliation(t *testing.T) {
	transport := &progressREST{messages: map[string][]*discordgo.Message{}, loseACK: true}
	session, _ := discordgo.New("Bot fixture")
	session.Client = &http.Client{Transport: transport}
	session.MaxRestRetries = 0
	p := &Platform{session: session, botID: "bot"}
	task := &model.Task{ID: "task-test", Title: "检查绑定", Agent: "fish", ChannelID: "room", CreatedAt: time.Now(), UpdatedAt: time.Now(), State: model.TaskStateInProgress, LatestProgress: "@everyone 公开进展"}
	if err := p.EnsureTaskCard(context.Background(), task, core.LangChinese); err == nil {
		t.Fatal("lost ACK not reported")
	}
	if task.MessageID != "" {
		t.Fatal("pretended to have ACK")
	}
	if err := p.EnsureTaskCard(context.Background(), task, core.LangChinese); err != nil {
		t.Fatal(err)
	}
	if transport.sends != 1 || task.MessageID != "101" || task.ThreadID != "101" {
		t.Fatalf("duplicate card or missing mapping: sends=%d %+v", transport.sends, task)
	}
	ev := model.TaskEvent{ID: "task-test:1", Summary: "关键结果", Timestamp: time.Now(), IsKeyFact: true}
	transport.loseACK = true
	if err := p.PublishTaskFact(context.Background(), task, ev, core.LangChinese); err == nil {
		t.Fatal("lost fact ACK not reported")
	}
	// New Platform/manager mimics restart with no in-memory dedup map.
	p = &Platform{session: session, botID: "bot"}
	if err := p.PublishTaskFact(context.Background(), task, ev, core.LangChinese); err != nil {
		t.Fatal(err)
	}
	if transport.sends != 2 {
		t.Fatal("duplicate fact after restart")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := p.EnsureTaskCard(ctx, task, core.LangChinese); err == nil {
		t.Fatal("ignored context")
	}
}

func TestPublicTaskPermalinkUsesActualChannel(t *testing.T) {
	for _, tc := range []struct {
		name, guild, wantGuild string
		kind                   discordgo.ChannelType
	}{
		{"guild", "999", "999", discordgo.ChannelTypeGuildText},
		{"private-thread", "999", "999", discordgo.ChannelTypeGuildPrivateThread},
		{"dm", "", "@me", discordgo.ChannelTypeDM},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transport := &progressREST{messages: map[string][]*discordgo.Message{}, guild: tc.guild, channelType: tc.kind}
			session, _ := discordgo.New("Bot fixture")
			session.Client = &http.Client{Transport: transport}
			session.MaxRestRetries = 0
			p := &Platform{session: session, botID: "bot"}
			// Existing message/thread with no URL exercises old journal upgrades.
			task := &model.Task{ID: "task-old", ChannelID: "111", MessageID: "222", ThreadID: "333", CreatedAt: time.Now(), UpdatedAt: time.Now()}
			if err := p.EnsureTaskCard(context.Background(), task, core.LangChinese); err != nil {
				t.Fatal(err)
			}
			want := "https://discord.com/channels/" + tc.wantGuild + "/111/222"
			if task.CardURL != want || transport.sends != 0 {
				t.Fatalf("wrong permalink or duplicate: %+v sends=%d", task, transport.sends)
			}
		})
	}
}

func TestPublicTaskCardCannotEstablishAbsence(t *testing.T) {
	transport := &progressREST{messages: map[string][]*discordgo.Message{}, failHistory: true}
	session, _ := discordgo.New("Bot fixture")
	session.Client = &http.Client{Transport: transport}
	session.MaxRestRetries = 0
	p := &Platform{session: session, botID: "bot"}
	task := &model.Task{ID: "task-test", Title: "test", ChannelID: "room", CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := p.EnsureTaskCard(context.Background(), task, core.LangEnglish); err == nil || transport.sends != 0 {
		t.Fatal("created blindly after history failure")
	}
}

func TestPublicTaskResultDoesNotClaimAcceptance(t *testing.T) {
	for _, lang := range []core.Language{core.LangEnglish, core.LangChinese, core.LangTraditionalChinese, core.LangJapanese, core.LangSpanish} {
		task := &model.Task{ID: "t", Title: "task", Agent: "fish", State: model.TaskStateResultReady, ResultSummary: "result"}
		embed := RenderTaskCardEmbed(task, string(lang))
		if embed.Fields[1].Value != core.NewI18n(lang).T(core.MsgTaskResultReady) {
			t.Fatalf("wrong state %s", lang)
		}
		for _, f := range embed.Fields {
			if strings.HasPrefix(f.Name, "task_") {
				t.Fatal("missing translation", lang, f.Name)
			}
		}
	}
}

// Regression (#108 review 2): only a permanent refusal is reported as
// undeliverable; transient failures keep retrying.
func TestPublicTaskFactPermanentRefusalClassified(t *testing.T) {
	for _, tc := range []struct {
		status    int
		permanent bool
	}{{403, true}, {404, true}, {500, false}} {
		transport := &progressREST{messages: map[string][]*discordgo.Message{}, botID: "worker", postStatus: tc.status}
		session, _ := discordgo.New("Bot fixture-worker")
		session.Client = &http.Client{Transport: transport}
		session.MaxRestRetries = 0
		p := &Platform{session: session, botID: "worker"}
		task := &model.Task{ID: "task-refused", ThreadID: "thread", ChannelID: "room"}
		err := p.PublishTaskFact(context.Background(), task, model.TaskEvent{ID: "task-refused:2", Summary: "x", Timestamp: time.Now(), IsKeyFact: true}, core.LangEnglish)
		if err == nil || errors.Is(err, core.ErrTaskFactUndeliverable) != tc.permanent {
			t.Fatalf("status %d: err=%v permanent=%v", tc.status, err, tc.permanent)
		}
	}
}

// The task thread shows one message per update: no repeated "key update"
// header, the reporter's own words instead of the "see task thread" pointer,
// and a short sequence marker instead of the internal event id.
func TestPublicTaskFactIsOneTidyMessage(t *testing.T) {
	transport := &progressREST{messages: map[string][]*discordgo.Message{}, botID: "worker"}
	session, _ := discordgo.New("Bot fixture-worker")
	session.Client = &http.Client{Transport: transport}
	session.MaxRestRetries = 0
	worker := &Platform{session: session, botID: "worker"}
	task := &model.Task{ID: "task-abc", ChannelID: "room", ThreadID: "thread"}
	ev := model.TaskEvent{ID: "task-abc:10", Seq: 10, Summary: "C酱 更新了进度，详见任务线程", Detail: "started", Pointer: true, Timestamp: time.Now()}
	for i := 0; i < 2; i++ { // the retry finds the posted message by its marker
		if err := worker.PublishTaskFact(context.Background(), task, ev, core.LangChinese); err != nil {
			t.Fatal(err)
		}
	}
	messages := transport.messages[task.ThreadID]
	if len(messages) != 1 || transport.sends != 1 {
		t.Fatalf("want one message, got %d (sends %d)", len(messages), transport.sends)
	}
	e := messages[0].Embeds[0]
	if e.Title != "" || e.Description != "started" || e.Footer == nil || e.Footer.Text != "#10" {
		t.Fatalf("untidy fact: title=%q description=%q footer=%+v", e.Title, e.Description, e.Footer)
	}
	assigned := model.TaskEvent{ID: "task-abc:9", Seq: 9, Summary: "已派给 肥鱼", Detail: "只测试置顶", Timestamp: time.Now()}
	if err := worker.PublishTaskFact(context.Background(), task, assigned, core.LangChinese); err != nil {
		t.Fatal(err)
	}
	if got := transport.messages[task.ThreadID][0].Embeds[0].Description; got != "已派给 肥鱼\n只测试置顶" {
		t.Fatalf("summary and detail should share one message, got %q", got)
	}
}

// Renaming the thread is cosmetic: an archived thread or the rename rate limit
// must not fail the card or hold up the thread's messages.
func TestPublicTaskThreadRenameFailureDoesNotBlockCard(t *testing.T) {
	for _, code := range []int{400, 429} {
		transport := &progressREST{messages: map[string][]*discordgo.Message{}, botID: "lead", renameCode: code}
		session, _ := discordgo.New("Bot fixture-lead")
		session.Client = &http.Client{Transport: transport}
		session.MaxRestRetries = 0
		p := &Platform{session: session, botID: "lead"}
		task := &model.Task{ID: "task-r", Title: "New title", ChannelID: "room", MessageID: "100", ThreadID: "thr", CardURL: "https://discord.com/channels/g/room/100", CreatedAt: time.Now(), UpdatedAt: time.Now()}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := p.EnsureTaskCard(ctx, task, core.LangEnglish); err != nil {
			t.Fatalf("status %d: rename failure blocked the card: %v", code, err)
		}
		if ctx.Err() != nil {
			t.Fatalf("status %d: rename waited out the deadline", code)
		}
		cancel()
		if len(transport.renames) != 1 || strings.Contains(transport.renames[0], `"archived"`) {
			t.Fatalf("status %d: want one plain rename without an archived field, got %q", code, transport.renames)
		}
		// The failed title is not retried on every card update.
		if err := p.EnsureTaskCard(context.Background(), task, core.LangEnglish); err != nil || len(transport.renames) != 1 {
			t.Fatalf("status %d: rename retried (%d) or failed: %v", code, len(transport.renames), err)
		}
		if err := p.PublishTaskFact(context.Background(), task, model.TaskEvent{ID: "task-r:2", Seq: 2, Summary: "update", Timestamp: time.Now()}, core.LangEnglish); err != nil || len(transport.messages["thr"]) != 1 {
			t.Fatalf("status %d: thread message not sent: %v", code, err)
		}
	}
}

// Several cards can live in one user thread and each counts from 1; the
// second card's update must not be mistaken for the first card's.
func TestPublicTaskFactsOfCardsSharingUserThread(t *testing.T) {
	transport := &progressREST{messages: map[string][]*discordgo.Message{}, botID: "lead"}
	session, _ := discordgo.New("Bot fixture-lead")
	session.Client = &http.Client{Transport: transport}
	session.MaxRestRetries = 0
	p := &Platform{session: session, botID: "lead"}
	first := &model.Task{ID: "task-a", ChannelID: "userthread", ThreadID: "userthread"}
	second := &model.Task{ID: "task-b", ChannelID: "userthread", ThreadID: "userthread"}
	if err := p.PublishTaskFact(context.Background(), first, model.TaskEvent{ID: "task-a:1", Seq: 1, Summary: "first card", Timestamp: time.Now()}, core.LangEnglish); err != nil {
		t.Fatal(err)
	}
	if err := p.PublishTaskFact(context.Background(), second, model.TaskEvent{ID: "task-b:1", Seq: 1, Summary: "second card", Timestamp: time.Now()}, core.LangEnglish); err != nil {
		t.Fatal(err)
	}
	messages := transport.messages["userthread"]
	if len(messages) != 2 || messages[0].Embeds[0].Description != "second card" {
		t.Fatalf("second card's update was dropped: %d messages", len(messages))
	}
	if e := messages[0].Embeds[0]; e.Title != "" || e.Footer == nil || e.Footer.Text != "#task-b:1" {
		t.Fatalf("untidy shared-thread fact: title=%q footer=%+v", e.Title, e.Footer)
	}
}

// A finished card's thread is archived in place. Archiving keeps every
// message; Discord reopens a public thread when someone posts again, so the
// bridge never deletes or unarchives on its own.
func TestArchiveTaskThreadArchivesOnceAndSkipsUserThread(t *testing.T) {
	transport := &progressREST{messages: map[string][]*discordgo.Message{}, botID: "bot", channelType: discordgo.ChannelTypeGuildPublicThread}
	session, _ := discordgo.New("Bot fixture")
	session.Client = &http.Client{Transport: transport}
	session.MaxRestRetries = 0
	p := &Platform{session: session, botID: "bot"}
	task := &model.Task{ID: "task-a", ChannelID: "room", ThreadID: "thread-a"}

	if err := p.ArchiveTaskThread(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	if len(transport.archives) != 1 || transport.archives[0] != "thread-a" {
		t.Fatalf("archives = %v, want [thread-a]", transport.archives)
	}

	// A thread Discord already archived is success, not a second PATCH.
	transport.threadArchived = true
	if err := p.ArchiveTaskThread(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	if len(transport.archives) != 1 {
		t.Fatalf("already archived thread patched again: %v", transport.archives)
	}

	// The card may live in the user's own thread; that thread is not ours.
	task.ThreadID = task.ChannelID
	if err := p.ArchiveTaskThread(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	if len(transport.archives) != 1 {
		t.Fatalf("archived the user's own thread: %v", transport.archives)
	}
}

// The thread's own auto-archive must not undercut the bridge's result_ready
// wait: 10080 minutes is Discord's maximum and stays beyond both scan waits.
func TestTaskThreadCreationUsesLongAutoArchive(t *testing.T) {
	transport := &progressREST{messages: map[string][]*discordgo.Message{}, botID: "bot"}
	session, _ := discordgo.New("Bot fixture")
	session.Client = &http.Client{Transport: transport}
	session.MaxRestRetries = 0
	p := &Platform{session: session, botID: "bot"}
	task := &model.Task{ID: "task-new", Title: "新任务", ChannelID: "room", CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := p.EnsureTaskCard(context.Background(), task, core.LangChinese); err != nil {
		t.Fatal(err)
	}
	if len(transport.threadCreates) != 1 || !strings.Contains(transport.threadCreates[0], `"auto_archive_duration":10080`) {
		t.Fatalf("thread creation body = %q, want auto_archive_duration 10080", transport.threadCreates)
	}
}

// A thread archived by the bridge is not reopened just to apply a cosmetic
// title change; the archived marker stays untouched.
func TestPublicTaskThreadRenameSkipsArchivedThread(t *testing.T) {
	transport := &progressREST{messages: map[string][]*discordgo.Message{}, botID: "lead"}
	session, _ := discordgo.New("Bot fixture-lead")
	session.Client = &http.Client{Transport: transport}
	session.MaxRestRetries = 0
	p := &Platform{session: session, botID: "lead"}
	archivedAt := time.Now().Add(-time.Hour)
	task := &model.Task{ID: "task-r", Title: "New title", ThreadTitle: "Old title", ChannelID: "room", MessageID: "100", ThreadID: "thr", CardURL: "https://discord.com/channels/g/room/100", ThreadArchivedAt: &archivedAt, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := p.EnsureTaskCard(context.Background(), task, core.LangEnglish); err != nil {
		t.Fatal(err)
	}
	if len(transport.renames) != 0 {
		t.Fatalf("rename reopened archived thread: %q", transport.renames)
	}
}

// The sweep's activity gate uses the newest message when a human replied after
// the card's last progress event.
func TestPublicTaskThreadLastActivityUsesNewestMessage(t *testing.T) {
	recent := time.Now().Add(-2 * time.Minute).Truncate(time.Second)
	transport := &progressREST{messages: map[string][]*discordgo.Message{
		"thread-a": {{ID: "m1", Timestamp: recent}},
	}, botID: "bot", channelType: discordgo.ChannelTypeGuildPublicThread}
	session, _ := discordgo.New("Bot fixture")
	session.Client = &http.Client{Transport: transport}
	session.MaxRestRetries = 0
	p := &Platform{session: session, botID: "bot"}
	task := &model.Task{ID: "task-a", ChannelID: "room", ThreadID: "thread-a"}
	got, err := p.TaskThreadLastActivity(context.Background(), task)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Equal(recent) {
		t.Fatalf("last activity = %s, want %s", got, recent)
	}

	transport.threadArchived = true
	got, err = p.TaskThreadLastActivity(context.Background(), task)
	if err != nil || !got.IsZero() {
		t.Fatalf("archived thread activity = %s, %v; want zero, nil", got, err)
	}
}

// An acceptance posted after Discord auto-archived the thread reopens it and
// retries instead of being dropped as ErrTaskFactUndeliverable.
func TestPublishTaskFactReopensArchivedThread(t *testing.T) {
	transport := &progressREST{messages: map[string][]*discordgo.Message{}, botID: "bot", channelType: discordgo.ChannelTypeGuildPublicThread, archivedThreads: map[string]bool{"thread-a": true}}
	session, _ := discordgo.New("Bot fixture")
	session.Client = &http.Client{Transport: transport}
	session.MaxRestRetries = 0
	p := &Platform{session: session, botID: "bot"}
	task := &model.Task{ID: "task-a", ChannelID: "room", ThreadID: "thread-a"}
	ev := model.TaskEvent{ID: "task-a:3", Seq: 3, Summary: "已验收", Timestamp: time.Now()}
	if err := p.PublishTaskFact(context.Background(), task, ev, core.LangChinese); err != nil {
		t.Fatalf("fact after archive: %v", err)
	}
	if len(transport.messages["thread-a"]) != 1 {
		t.Fatalf("fact not delivered after reopen: %d messages", len(transport.messages["thread-a"]))
	}
	if len(transport.unarchives) != 1 || transport.unarchives[0] != "thread-a" {
		t.Fatalf("unarchives = %v, want [thread-a]", transport.unarchives)
	}
}

// If the reopen after 50083 is itself a transient refusal (429), the fact is
// retryable; it must not be classified as permanently undeliverable.
func TestPublishTaskFactKeepsRetryableReopenError(t *testing.T) {
	transport := &progressREST{
		messages:        map[string][]*discordgo.Message{},
		botID:           "bot",
		channelType:     discordgo.ChannelTypeGuildPublicThread,
		archivedThreads: map[string]bool{"thread-a": true},
		reopenStatus:    429,
	}
	session, _ := discordgo.New("Bot fixture")
	session.Client = &http.Client{Transport: transport}
	session.MaxRestRetries = 0
	// Production discordgo sleeps and retries a 429; the fixture disables that
	// so the caller sees the same rate-limit error a bounded call would return.
	session.ShouldRetryOnRateLimit = false
	p := &Platform{session: session, botID: "bot"}
	task := &model.Task{ID: "task-a", ChannelID: "room", ThreadID: "thread-a"}
	ev := model.TaskEvent{ID: "task-a:3", Seq: 3, Summary: "已验收", Timestamp: time.Now()}
	err := p.PublishTaskFact(context.Background(), task, ev, core.LangChinese)
	if err == nil {
		t.Fatal("reopen failure was ignored")
	}
	if errors.Is(err, core.ErrTaskFactUndeliverable) || errors.Is(err, core.ErrDeliveryUnrecoverable) {
		t.Fatalf("transient reopen failure treated as permanent: %v", err)
	}
	var rateLimited *discordgo.RateLimitError
	if !errors.As(err, &rateLimited) {
		t.Fatalf("err = %v, want the 429 reopen error", err)
	}
	if len(transport.messages["thread-a"]) != 0 {
		t.Fatal("fact was posted into the archived thread")
	}
}

// A manual reopen with no new message is activity through ArchiveTimestamp;
// the sweep must use it instead of ignoring the thread.
func TestPublicTaskThreadLastActivityUsesArchiveTimestamp(t *testing.T) {
	reopened := time.Now().Add(-4 * time.Minute).Truncate(time.Second)
	transport := &progressREST{
		messages:         map[string][]*discordgo.Message{},
		botID:            "bot",
		channelType:      discordgo.ChannelTypeGuildPublicThread,
		archiveTimestamp: reopened,
	}
	session, _ := discordgo.New("Bot fixture")
	session.Client = &http.Client{Transport: transport}
	session.MaxRestRetries = 0
	p := &Platform{session: session, botID: "bot"}
	task := &model.Task{ID: "task-a", ChannelID: "room", ThreadID: "thread-a"}
	got, err := p.TaskThreadLastActivity(context.Background(), task)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Equal(reopened) {
		t.Fatalf("last activity = %s, want ArchiveTimestamp %s", got, reopened)
	}
}

// #2181: forum-backed tasks keep their workspace task card in task.ChannelID and point
// task.CardURL to that card without opening a second legacy thread under the card.
func TestEnsureTaskCardForumPostPostsWorkspaceCardWithoutSecondThread(t *testing.T) {
	transport := &progressREST{
		messages: map[string][]*discordgo.Message{},
		botID:    "bot",
		guild:    "g1",
	}
	session, _ := discordgo.New("Bot fixture")
	session.Client = &http.Client{Transport: transport}
	session.MaxRestRetries = 0
	p := &Platform{session: session, botID: "bot"}
	task := &model.Task{
		ID:             "task-forum-card",
		ChannelID:      "ws-room",
		Title:          "任务卡回归",
		State:          model.TaskStateInProgress,
		LatestProgress: "正在验证",
		ForumPost:      true,
		ThreadID:       "forum-post-1",
		CardURL:        "https://discord.com/channels/g1/forum-post-1/forum-post-1",
	}
	if err := p.EnsureTaskCard(context.Background(), task, core.LangChinese); err != nil {
		t.Fatalf("EnsureTaskCard(forum): %v", err)
	}
	if len(transport.messages["ws-room"]) != 1 || task.MessageID != "101" {
		t.Fatalf("workspace messages=%d messageID=%q, want 1 message and ID=101", len(transport.messages["ws-room"]), task.MessageID)
	}
	if want := "https://discord.com/channels/g1/ws-room/101"; task.CardURL != want {
		t.Fatalf("CardURL = %q, want %q", task.CardURL, want)
	}
	if !task.ForumPost || task.ThreadID != "forum-post-1" {
		t.Fatalf("forum binding changed unexpectedly: ForumPost=%v ThreadID=%q", task.ForumPost, task.ThreadID)
	}
	if len(transport.threadCreates) != 0 || len(transport.renames) != 0 {
		t.Fatalf("forum-backed card must not create or rename a legacy thread: creates=%v renames=%v", transport.threadCreates, transport.renames)
	}

	task.LatestProgress = "第二步"
	if err := p.EnsureTaskCard(context.Background(), task, core.LangChinese); err != nil {
		t.Fatalf("EnsureTaskCard(forum update): %v", err)
	}
	if transport.sends != 1 || len(transport.edits) != 2 || len(transport.threadCreates) != 0 {
		t.Fatalf("update should edit existing card without reposting: sends=%d edits=%d creates=%v", transport.sends, len(transport.edits), transport.threadCreates)
	}
	if want := "https://discord.com/channels/g1/ws-room/101"; task.CardURL != want {
		t.Fatalf("CardURL after update = %q, want %q", task.CardURL, want)
	}
}
