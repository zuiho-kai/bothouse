package discord

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/chenhg5/cc-connect/core"
)

type fakeDiscordMessageStore struct {
	mu   sync.Mutex
	seq  atomic.Int64
	msgs map[string]*discordgo.Message
}

func newFakeDiscordMessageStore() *fakeDiscordMessageStore {
	return &fakeDiscordMessageStore{msgs: map[string]*discordgo.Message{}}
}

func (s *fakeDiscordMessageStore) put(m *discordgo.Message) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := *m
	s.msgs[m.ID] = &cp
}

func (s *fakeDiscordMessageStore) handler(t *testing.T, authorID string) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		path := r.URL.Path
		const prefix = "/api/v9/channels/"
		if !strings.HasPrefix(path, prefix) {
			http.NotFound(w, r)
			return
		}
		rest := strings.TrimPrefix(path, prefix)
		parts := strings.Split(rest, "/")
		if len(parts) < 2 || parts[1] != "messages" {
			http.NotFound(w, r)
			return
		}
		channelID := parts[0]

		switch {
		case len(parts) == 2 && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode([]*discordgo.Message{})

		case len(parts) == 2 && r.Method == http.MethodPost:
			var body struct {
				Content string `json:"content"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			id := fmt.Sprintf("msg-%d", s.seq.Add(1))
			msg := &discordgo.Message{
				ID:        id,
				ChannelID: channelID,
				Content:   body.Content,
				Author:    &discordgo.User{ID: authorID, Username: "sender", Bot: true},
				Timestamp: time.Now(),
			}
			s.put(msg)
			_ = json.NewEncoder(w).Encode(msg)

		case len(parts) == 3 && r.Method == http.MethodPatch:
			id := parts[2]
			var body struct {
				Content *string `json:"content"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			s.mu.Lock()
			msg, ok := s.msgs[id]
			if !ok {
				s.mu.Unlock()
				http.NotFound(w, r)
				return
			}
			if body.Content != nil {
				msg.Content = *body.Content
			}
			cp := *msg
			s.mu.Unlock()
			_ = json.NewEncoder(w).Encode(&cp)

		case len(parts) == 3 && r.Method == http.MethodDelete:
			id := parts[2]
			s.mu.Lock()
			delete(s.msgs, id)
			s.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)

		case len(parts) == 3 && r.Method == http.MethodGet:
			id := parts[2]
			s.mu.Lock()
			msg, ok := s.msgs[id]
			var cp *discordgo.Message
			if ok {
				c := *msg
				cp = &c
			}
			s.mu.Unlock()
			if cp == nil {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(cp)

		default:
			http.NotFound(w, r)
		}
	})
}

func withFastBotBurstTimings(t *testing.T, burstWait, idleGrace time.Duration) {
	t.Helper()
	oldWait := botBurstWait
	oldGrace := livePreviewIdleGrace
	botBurstWait = burstWait
	livePreviewIdleGrace = idleGrace
	t.Cleanup(func() {
		botBurstWait = oldWait
		livePreviewIdleGrace = oldGrace
	})
}

func newTestBotReceiver(t *testing.T, s *discordgo.Session, delivered *[]*core.Message, mu *sync.Mutex) *Platform {
	t.Helper()
	p := &Platform{
		session:   s,
		botID:     "200",
		botName:   "main",
		allowFrom: "*",
		allowBots: "100",
	}
	p.botRoleIDs.Store("guild", "role-200")
	p.channelNameCache.Store("ch1", "test")
	p.handler = func(_ core.Platform, msg *core.Message) {
		mu.Lock()
		*delivered = append(*delivered, msg)
		mu.Unlock()
	}
	t.Cleanup(func() { p.stopBotBursts() })
	return p
}

func botMessageEvent(id, content string, mentions ...*discordgo.User) *discordgo.MessageCreate {
	return &discordgo.MessageCreate{Message: &discordgo.Message{
		ID:        id,
		GuildID:   "guild",
		ChannelID: "ch1",
		Author:    &discordgo.User{ID: "100", Username: "sender", Bot: true},
		Timestamp: time.Now(),
		Content:   content,
		Mentions:  mentions,
	}}
}

func waitDeliveredCount(t *testing.T, mu *sync.Mutex, delivered *[]*core.Message, want int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(*delivered)
		mu.Unlock()
		if n >= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	n := len(*delivered)
	mu.Unlock()
	t.Fatalf("delivered %d messages before timeout %v; want %d", n, timeout, want)
}

func TestBotBurst_HoldsActiveLivePreviewAndDropsDeletedPreview(t *testing.T) {
	withFastBotBurstTimings(t, 40*time.Millisecond, 120*time.Millisecond)

	store := newFakeDiscordMessageStore()
	srv := httptest.NewServer(store.handler(t, "100"))
	defer srv.Close()
	sess := newTestDiscordSession(t, srv)

	sender := &Platform{session: sess, botID: "100", botName: "sender"}
	var mu sync.Mutex
	var delivered []*core.Message
	receiver := newTestBotReceiver(t, sess, &delivered, &mu)

	handle, err := sender.SendPreviewStart(context.Background(), replyContext{channelID: "ch1"}, "<@200> 我这轮是只读独立")
	if err != nil {
		t.Fatalf("SendPreviewStart() error = %v", err)
	}
	ph := handle.(*discordPreviewHandle)
	t.Cleanup(func() { clearLivePreview(ph.messageID) })

	mention200 := &discordgo.User{ID: "200", Bot: true}
	receiver.handleMessageCreate(sess, botMessageEvent(ph.messageID, "<@200> 我这轮是只读独立", mention200))

	// Keep touching the preview past botBurstWait; sibling bot must not receive the partial draft.
	for range 4 {
		time.Sleep(25 * time.Millisecond)
		if err := sender.UpdateMessage(context.Background(), handle, "<@200> 我这轮是只读独立审计中"); err != nil {
			t.Fatalf("UpdateMessage() error = %v", err)
		}
	}
	mu.Lock()
	earlyCount := len(delivered)
	mu.Unlock()
	if earlyCount != 0 {
		t.Fatalf("dispatched %d partial preview message(s) while preview was still active", earlyCount)
	}

	if err := sender.DeletePreviewMessage(context.Background(), handle); err != nil {
		t.Fatalf("DeletePreviewMessage() error = %v", err)
	}

	finalMsg := &discordgo.Message{
		ID:        "final-1",
		GuildID:   "guild",
		ChannelID: "ch1",
		Author:    &discordgo.User{ID: "100", Username: "sender", Bot: true},
		Content:   "<@200> 我这轮是只读独立审计，结论如下。",
		Mentions:  []*discordgo.User{mention200},
		Timestamp: time.Now(),
	}
	store.put(finalMsg)
	receiver.handleMessageCreate(sess, &discordgo.MessageCreate{Message: finalMsg})

	waitDeliveredCount(t, &mu, &delivered, 1, time.Second)
	mu.Lock()
	defer mu.Unlock()
	if len(delivered) != 1 {
		t.Fatalf("got %d deliveries, want 1", len(delivered))
	}
	if delivered[0].Content != "【sender】我这轮是只读独立审计，结论如下。" {
		t.Fatalf("Content = %q, want complete final reply only", delivered[0].Content)
	}
}

func TestBotBurst_RefreshesSurvivingInPlaceEditedPreview(t *testing.T) {
	withFastBotBurstTimings(t, 40*time.Millisecond, 90*time.Millisecond)

	store := newFakeDiscordMessageStore()
	srv := httptest.NewServer(store.handler(t, "100"))
	defer srv.Close()
	sess := newTestDiscordSession(t, srv)

	sender := &Platform{session: sess, botID: "100", botName: "sender"}
	var mu sync.Mutex
	var delivered []*core.Message
	receiver := newTestBotReceiver(t, sess, &delivered, &mu)

	handle, err := sender.SendPreviewStart(context.Background(), replyContext{channelID: "ch1"}, "<@200> draft line")
	if err != nil {
		t.Fatalf("SendPreviewStart() error = %v", err)
	}
	ph := handle.(*discordPreviewHandle)
	t.Cleanup(func() { clearLivePreview(ph.messageID) })

	mention200 := &discordgo.User{ID: "200", Bot: true}
	receiver.handleMessageCreate(sess, botMessageEvent(ph.messageID, "<@200> draft line", mention200))

	if err := sender.UpdateMessage(context.Background(), handle, "<@200> final frozen result"); err != nil {
		t.Fatalf("UpdateMessage() error = %v", err)
	}

	// No DeletePreviewMessage; once idle grace expires, flush must fetch the edited content.
	waitDeliveredCount(t, &mu, &delivered, 1, time.Second)
	mu.Lock()
	defer mu.Unlock()
	if delivered[0].Content != "【sender】final frozen result" {
		t.Fatalf("Content = %q, want %q", delivered[0].Content, "【sender】final frozen result")
	}
}

func TestBotBurst_DeduplicatesRepeatedSenderPrefixAcrossChunks(t *testing.T) {
	withFastBotBurstTimings(t, 40*time.Millisecond, 120*time.Millisecond)

	store := newFakeDiscordMessageStore()
	srv := httptest.NewServer(store.handler(t, "100"))
	defer srv.Close()
	sess := newTestDiscordSession(t, srv)

	var mu sync.Mutex
	var delivered []*core.Message
	receiver := newTestBotReceiver(t, sess, &delivered, &mu)
	receiver.groupReplyAllGuilds = []string{"*"}

	mention200 := &discordgo.User{ID: "200", Bot: true}
	m1 := botMessageEvent("chunk-1", "<@200> first part", mention200)
	m2 := botMessageEvent("chunk-2", "second part")
	store.put(m1.Message)
	store.put(m2.Message)

	receiver.handleMessageCreate(sess, m1)
	receiver.handleMessageCreate(sess, m2)

	waitDeliveredCount(t, &mu, &delivered, 1, time.Second)
	mu.Lock()
	defer mu.Unlock()
	want := "【sender】first part\n\nsecond part"
	if delivered[0].Content != want {
		t.Fatalf("Content = %q, want %q", delivered[0].Content, want)
	}
	if strings.Count(delivered[0].Content, "【sender】") != 1 {
		t.Fatalf("sender prefix repeated in %q", delivered[0].Content)
	}
}

func TestBotBurst_DeletedLeadingMentionPreviewDoesNotLeakMetadata(t *testing.T) {
	withFastBotBurstTimings(t, 40*time.Millisecond, 120*time.Millisecond)

	t.Run("deleted_only_dispatches_nothing", func(t *testing.T) {
		store := newFakeDiscordMessageStore()
		srv := httptest.NewServer(store.handler(t, "100"))
		defer srv.Close()
		sess := newTestDiscordSession(t, srv)

		sender := &Platform{session: sess, botID: "100", botName: "sender"}
		var mu sync.Mutex
		var delivered []*core.Message
		receiver := newTestBotReceiver(t, sess, &delivered, &mu)

		handle, err := sender.SendPreviewStart(context.Background(), replyContext{channelID: "ch1"}, "<@200> partial")
		if err != nil {
			t.Fatalf("SendPreviewStart() error = %v", err)
		}
		ph := handle.(*discordPreviewHandle)
		t.Cleanup(func() { clearLivePreview(ph.messageID) })

		receiver.handleMessageCreate(sess, botMessageEvent(ph.messageID, "<@200> partial", &discordgo.User{ID: "200", Bot: true}))
		if err := sender.DeletePreviewMessage(context.Background(), handle); err != nil {
			t.Fatalf("DeletePreviewMessage() error = %v", err)
		}

		time.Sleep(120 * time.Millisecond)
		mu.Lock()
		n := len(delivered)
		mu.Unlock()
		if n != 0 {
			t.Fatalf("got %d deliveries for deleted preview only, want 0", n)
		}
	})

	t.Run("surviving_unmentioned_message_ignores_deleted_mention", func(t *testing.T) {
		store := newFakeDiscordMessageStore()
		srv := httptest.NewServer(store.handler(t, "100"))
		defer srv.Close()
		sess := newTestDiscordSession(t, srv)

		sender := &Platform{session: sess, botID: "100", botName: "sender"}
		var mu sync.Mutex
		var delivered []*core.Message
		receiver := newTestBotReceiver(t, sess, &delivered, &mu)
		receiver.groupReplyAllGuilds = []string{"*"}

		handle, err := sender.SendPreviewStart(context.Background(), replyContext{channelID: "ch1"}, "<@200> partial")
		if err != nil {
			t.Fatalf("SendPreviewStart() error = %v", err)
		}
		ph := handle.(*discordPreviewHandle)
		t.Cleanup(func() { clearLivePreview(ph.messageID) })

		receiver.handleMessageCreate(sess, botMessageEvent(ph.messageID, "<@200> partial", &discordgo.User{ID: "200", Bot: true}))

		plain := botMessageEvent("msg-2", "plain follow-up")
		store.put(plain.Message)
		receiver.handleMessageCreate(sess, plain)

		if err := sender.DeletePreviewMessage(context.Background(), handle); err != nil {
			t.Fatalf("DeletePreviewMessage() error = %v", err)
		}

		waitDeliveredCount(t, &mu, &delivered, 1, time.Second)
		mu.Lock()
		defer mu.Unlock()
		if delivered[0].MessageID != "msg-2" {
			t.Fatalf("MessageID = %q, want %q", delivered[0].MessageID, "msg-2")
		}
		if delivered[0].Mentioned {
			t.Fatal("Mentioned leaked from deleted leading preview")
		}
		if delivered[0].Content != "【sender】plain follow-up" {
			t.Fatalf("Content = %q, want %q", delivered[0].Content, "【sender】plain follow-up")
		}
	})
}

func TestBotBurst_DeletedTrailingChunkDoesNotLeakMetadata(t *testing.T) {
	withFastBotBurstTimings(t, 40*time.Millisecond, 120*time.Millisecond)

	store := newFakeDiscordMessageStore()
	srv := httptest.NewServer(store.handler(t, "100"))
	defer srv.Close()
	sess := newTestDiscordSession(t, srv)

	var mu sync.Mutex
	var delivered []*core.Message
	receiver := newTestBotReceiver(t, sess, &delivered, &mu)

	first := botMessageEvent("first", "plain first")
	second := botMessageEvent("second", "<@200> deleted mention", &discordgo.User{ID: "200", Bot: true})
	store.put(first.Message)
	store.put(second.Message)

	prefix := "【sender】"
	meta1 := botBurstMeta{prefix: prefix, rawContent: first.Content, guildID: "guild", botRoleID: "role-200", replyAll: true, authorID: "100"}
	meta2 := botBurstMeta{prefix: prefix, rawContent: second.Content, guildID: "guild", botRoleID: "role-200", replyAll: true, authorID: "100"}
	msg1 := &core.Message{
		Content:  prefix + "plain first",
		Images:   []core.ImageAttachment{{MimeType: "image/png", FileName: "one.png", Data: []byte("1")}},
		ReplyCtx: replyContext{channelID: "ch1", messageID: "first"},
	}
	msg2 := &core.Message{
		Content: prefix + "deleted mention", Mentioned: true,
		Images:   []core.ImageAttachment{{MimeType: "image/png", FileName: "two.png", Data: []byte("2")}},
		ReplyCtx: replyContext{channelID: "ch1", messageID: "second", lead: "100"},
	}

	receiver.holdBotMessage(sess, first, msg1, meta1, nil)
	receiver.holdBotMessage(sess, second, msg2, meta2, nil)

	store.mu.Lock()
	delete(store.msgs, second.ID)
	store.mu.Unlock()

	waitDeliveredCount(t, &mu, &delivered, 1, time.Second)
	mu.Lock()
	defer mu.Unlock()
	if delivered[0].Mentioned {
		t.Fatalf("Mentioned leaked from deleted trailing chunk")
	}
	if rc, ok := delivered[0].ReplyCtx.(replyContext); !ok || rc.lead != "" {
		t.Fatalf("ReplyCtx.lead = %q, want empty", rc.lead)
	}
	if len(delivered[0].Images) != 1 || delivered[0].Images[0].FileName != "one.png" {
		t.Fatalf("Images = %#v, want only one.png from surviving first chunk", delivered[0].Images)
	}
}

func TestBotBurst_SurvivingChunksDoNotDuplicateImages(t *testing.T) {
	withFastBotBurstTimings(t, 40*time.Millisecond, 120*time.Millisecond)

	store := newFakeDiscordMessageStore()
	srv := httptest.NewServer(store.handler(t, "100"))
	defer srv.Close()
	sess := newTestDiscordSession(t, srv)

	var mu sync.Mutex
	var delivered []*core.Message
	receiver := newTestBotReceiver(t, sess, &delivered, &mu)

	first := botMessageEvent("first", "plain first")
	second := botMessageEvent("second", "<@200> surviving mention", &discordgo.User{ID: "200", Bot: true})
	store.put(first.Message)
	store.put(second.Message)

	prefix := "【sender】"
	meta1 := botBurstMeta{prefix: prefix, rawContent: first.Content, guildID: "guild", botRoleID: "role-200", replyAll: true, authorID: "100"}
	meta2 := botBurstMeta{prefix: prefix, rawContent: second.Content, guildID: "guild", botRoleID: "role-200", replyAll: true, authorID: "100"}
	msg1 := &core.Message{
		Content:  prefix + "plain first",
		Images:   []core.ImageAttachment{{MimeType: "image/png", FileName: "one.png", Data: []byte("1")}},
		ReplyCtx: replyContext{channelID: "ch1", messageID: "first"},
	}
	msg2 := &core.Message{
		Content: prefix + "surviving mention", Mentioned: true,
		Images:   []core.ImageAttachment{{MimeType: "image/png", FileName: "two.png", Data: []byte("2")}},
		ReplyCtx: replyContext{channelID: "ch1", messageID: "second"},
	}

	receiver.holdBotMessage(sess, first, msg1, meta1, nil)
	receiver.holdBotMessage(sess, second, msg2, meta2, nil)

	waitDeliveredCount(t, &mu, &delivered, 1, time.Second)
	mu.Lock()
	defer mu.Unlock()
	var names []string
	for _, img := range delivered[0].Images {
		names = append(names, img.FileName)
	}
	if len(names) != 2 || names[0] != "one.png" || names[1] != "two.png" {
		t.Fatalf("image names = %#v, want [one.png two.png]", names)
	}
}

func TestBotBurst_DeletePreviewKeepsProtectionUntilDeleteCompletesOrOnError(t *testing.T) {
	withFastBotBurstTimings(t, 30*time.Millisecond, 250*time.Millisecond)

	t.Run("holds_while_delete_in_flight", func(t *testing.T) {
		store := newFakeDiscordMessageStore()
		deleteStarted := make(chan struct{})
		releaseDelete := make(chan struct{})
		base := store.handler(t, "100")
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/messages/") {
				close(deleteStarted)
				<-releaseDelete
			}
			base.ServeHTTP(w, r)
		}))
		defer srv.Close()
		sess := newTestDiscordSession(t, srv)

		sender := &Platform{session: sess, botID: "100", botName: "sender"}
		var mu sync.Mutex
		var delivered []*core.Message
		receiver := newTestBotReceiver(t, sess, &delivered, &mu)

		handle, err := sender.SendPreviewStart(context.Background(), replyContext{channelID: "ch1"}, "<@200> partial")
		if err != nil {
			t.Fatalf("SendPreviewStart() error = %v", err)
		}
		ph := handle.(*discordPreviewHandle)
		t.Cleanup(func() { clearLivePreview(ph.messageID) })

		receiver.handleMessageCreate(sess, botMessageEvent(ph.messageID, "<@200> partial", &discordgo.User{ID: "200", Bot: true}))

		delDone := make(chan error, 1)
		go func() {
			delDone <- sender.DeletePreviewMessage(context.Background(), handle)
		}()
		<-deleteStarted

		// Wait past botBurstWait while DELETE is still in flight; preview must remain protected.
		time.Sleep(80 * time.Millisecond)
		mu.Lock()
		earlyCount := len(delivered)
		mu.Unlock()
		if earlyCount != 0 {
			close(releaseDelete)
			t.Fatalf("dispatched %d preview(s) while DeletePreviewMessage was in flight", earlyCount)
		}

		close(releaseDelete)
		if err := <-delDone; err != nil {
			t.Fatalf("DeletePreviewMessage() error = %v", err)
		}

		time.Sleep(80 * time.Millisecond)
		mu.Lock()
		finalCount := len(delivered)
		mu.Unlock()
		if finalCount != 0 {
			t.Fatalf("dispatched %d preview(s) after DeletePreviewMessage succeeded", finalCount)
		}
	})

	t.Run("retains_protection_on_delete_error", func(t *testing.T) {
		store := newFakeDiscordMessageStore()
		base := store.handler(t, "100")
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/messages/") {
				http.Error(w, "boom", http.StatusInternalServerError)
				return
			}
			base.ServeHTTP(w, r)
		}))
		defer srv.Close()
		sess := newTestDiscordSession(t, srv)

		sender := &Platform{session: sess, botID: "100", botName: "sender"}
		var mu sync.Mutex
		var delivered []*core.Message
		receiver := newTestBotReceiver(t, sess, &delivered, &mu)

		handle, err := sender.SendPreviewStart(context.Background(), replyContext{channelID: "ch1"}, "<@200> partial")
		if err != nil {
			t.Fatalf("SendPreviewStart() error = %v", err)
		}
		ph := handle.(*discordPreviewHandle)
		t.Cleanup(func() { clearLivePreview(ph.messageID) })

		receiver.handleMessageCreate(sess, botMessageEvent(ph.messageID, "<@200> partial", &discordgo.User{ID: "200", Bot: true}))

		if err := sender.DeletePreviewMessage(context.Background(), handle); err == nil {
			t.Fatal("expected DeletePreviewMessage error on HTTP 500")
		}
		if !isLivePreview(ph.messageID) {
			t.Fatal("livePreview protection cleared despite failed DeletePreviewMessage")
		}

		if err := sender.UpdateMessage(context.Background(), handle, "<@200> recovered final"); err != nil {
			t.Fatalf("UpdateMessage() error = %v", err)
		}
		waitDeliveredCount(t, &mu, &delivered, 1, time.Second)
		mu.Lock()
		defer mu.Unlock()
		if delivered[0].Content != "【sender】recovered final" {
			t.Fatalf("Content = %q, want %q", delivered[0].Content, "【sender】recovered final")
		}
	})
}

func TestBotBurst_MentionEditFilteringInMentionOnlyGuild(t *testing.T) {
	withFastBotBurstTimings(t, 40*time.Millisecond, 90*time.Millisecond)

	t.Run("drops_when_mention_removed_before_flush", func(t *testing.T) {
		store := newFakeDiscordMessageStore()
		srv := httptest.NewServer(store.handler(t, "100"))
		defer srv.Close()
		sess := newTestDiscordSession(t, srv)

		sender := &Platform{session: sess, botID: "100", botName: "sender"}
		var mu sync.Mutex
		var delivered []*core.Message
		receiver := newTestBotReceiver(t, sess, &delivered, &mu)
		receiver.botName = "helper"

		handle, err := sender.SendPreviewStart(context.Background(), replyContext{channelID: "ch1"}, "<@200> initial draft")
		if err != nil {
			t.Fatalf("SendPreviewStart() error = %v", err)
		}
		ph := handle.(*discordPreviewHandle)
		t.Cleanup(func() { clearLivePreview(ph.messageID) })

		receiver.handleMessageCreate(sess, botMessageEvent(ph.messageID, "<@200> initial draft", &discordgo.User{ID: "200", Bot: true}))
		if err := sender.UpdateMessage(context.Background(), handle, "helper, mention removed"); err != nil {
			t.Fatalf("UpdateMessage() error = %v", err)
		}

		time.Sleep(180 * time.Millisecond)
		mu.Lock()
		n := len(delivered)
		mu.Unlock()
		if n != 0 {
			t.Fatalf("delivered %d message(s) after explicit mention was edited out, want 0", n)
		}
	})

	t.Run("delivers_live_preview_when_mention_added_on_freeze", func(t *testing.T) {
		store := newFakeDiscordMessageStore()
		srv := httptest.NewServer(store.handler(t, "100"))
		defer srv.Close()
		sess := newTestDiscordSession(t, srv)

		sender := &Platform{session: sess, botID: "100", botName: "sender"}
		var mu sync.Mutex
		var delivered []*core.Message
		receiver := newTestBotReceiver(t, sess, &delivered, &mu)

		handle, err := sender.SendPreviewStart(context.Background(), replyContext{channelID: "ch1"}, "draft without mention")
		if err != nil {
			t.Fatalf("SendPreviewStart() error = %v", err)
		}
		ph := handle.(*discordPreviewHandle)
		t.Cleanup(func() { clearLivePreview(ph.messageID) })

		receiver.handleMessageCreate(sess, botMessageEvent(ph.messageID, "draft without mention"))
		if err := sender.UpdateMessage(context.Background(), handle, "<@200> frozen with mention"); err != nil {
			t.Fatalf("UpdateMessage() error = %v", err)
		}

		waitDeliveredCount(t, &mu, &delivered, 1, time.Second)
		mu.Lock()
		defer mu.Unlock()
		if !delivered[0].Mentioned || delivered[0].Content != "【sender】frozen with mention" {
			t.Fatalf("got Mentioned=%v Content=%q, want Mentioned=true Content=%q", delivered[0].Mentioned, delivered[0].Content, "【sender】frozen with mention")
		}
	})

	t.Run("drops_live_preview_that_never_gains_mention", func(t *testing.T) {
		store := newFakeDiscordMessageStore()
		srv := httptest.NewServer(store.handler(t, "100"))
		defer srv.Close()
		sess := newTestDiscordSession(t, srv)

		sender := &Platform{session: sess, botID: "100", botName: "sender"}
		var mu sync.Mutex
		var delivered []*core.Message
		receiver := newTestBotReceiver(t, sess, &delivered, &mu)

		handle, err := sender.SendPreviewStart(context.Background(), replyContext{channelID: "ch1"}, "draft without mention")
		if err != nil {
			t.Fatalf("SendPreviewStart() error = %v", err)
		}
		ph := handle.(*discordPreviewHandle)
		t.Cleanup(func() { clearLivePreview(ph.messageID) })

		receiver.handleMessageCreate(sess, botMessageEvent(ph.messageID, "draft without mention"))

		time.Sleep(180 * time.Millisecond)
		mu.Lock()
		n := len(delivered)
		mu.Unlock()
		if n != 0 {
			t.Fatalf("delivered %d unmentioned preview(s), want 0", n)
		}
	})

	t.Run("delivers_via_message_update_without_duplicate_redispatch", func(t *testing.T) {
		store := newFakeDiscordMessageStore()
		srv := httptest.NewServer(store.handler(t, "100"))
		defer srv.Close()
		sess := newTestDiscordSession(t, srv)

		var mu sync.Mutex
		var delivered []*core.Message
		receiver := newTestBotReceiver(t, sess, &delivered, &mu)

		initial := botMessageEvent("ext-1", "initial without mention")
		store.put(initial.Message)
		receiver.handleMessageCreate(sess, initial)

		updated := botMessageEvent("ext-1", "<@200> edited with mention", &discordgo.User{ID: "200", Bot: true})
		store.put(updated.Message)
		receiver.handleMessageUpdate(sess, &discordgo.MessageUpdate{Message: updated.Message})

		waitDeliveredCount(t, &mu, &delivered, 1, time.Second)

		// A subsequent edit to the already-dispatched message must not trigger another turn.
		editedAgain := botMessageEvent("ext-1", "<@200> edited a second time", &discordgo.User{ID: "200", Bot: true})
		store.put(editedAgain.Message)
		receiver.handleMessageUpdate(sess, &discordgo.MessageUpdate{Message: editedAgain.Message})

		time.Sleep(120 * time.Millisecond)
		mu.Lock()
		defer mu.Unlock()
		if len(delivered) != 1 {
			t.Fatalf("delivered %d messages, want exactly 1", len(delivered))
		}
		if delivered[0].Content != "【sender】edited with mention" {
			t.Fatalf("Content = %q, want %q", delivered[0].Content, "【sender】edited with mention")
		}
	})
}

func TestLivePreviews_LazySweepAndConcurrentRefresh(t *testing.T) {
	withFastBotBurstTimings(t, 30*time.Millisecond, 35*time.Millisecond)

	p := &Platform{botID: "100"}
	p.markLivePreview("stale-unobserved")
	time.Sleep(50 * time.Millisecond)

	// New preview triggers lazy sweep of expired unqueried entries.
	p.markLivePreview("fresh-1")
	t.Cleanup(func() { clearLivePreview("fresh-1") })

	livePreviewMu.Lock()
	_, staleExists := livePreviews["stale-unobserved"]
	livePreviewMu.Unlock()
	if staleExists {
		t.Fatal("expired preview remained in livePreviews after markLivePreview sweep")
	}

	// Concurrent touchLivePreview and hasActiveLivePreview must not evict an active refreshed entry.
	var wg sync.WaitGroup
	stopCh := make(chan struct{})
	wg.Add(2)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stopCh:
				return
			default:
				touchLivePreview("fresh-1")
				time.Sleep(5 * time.Millisecond)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stopCh:
				return
			default:
				_ = hasActiveLivePreview([]string{"fresh-1"})
				time.Sleep(5 * time.Millisecond)
			}
		}
	}()
	time.Sleep(75 * time.Millisecond)
	close(stopCh)
	wg.Wait()

	if !isLivePreview("fresh-1") {
		t.Fatal("fresh-1 was unexpectedly evicted despite continuous touchLivePreview")
	}
	p.clearOwnedLivePreviews()
	if isLivePreview("fresh-1") {
		t.Fatal("fresh-1 remained after clearOwnedLivePreviews")
	}
}

func TestBotBurst_StopCancelsPendingBurstTimers(t *testing.T) {
	withFastBotBurstTimings(t, 60*time.Millisecond, 120*time.Millisecond)

	store := newFakeDiscordMessageStore()
	srv := httptest.NewServer(store.handler(t, "100"))
	defer srv.Close()
	sess := newTestDiscordSession(t, srv)

	var mu sync.Mutex
	var delivered []*core.Message
	receiver := newTestBotReceiver(t, sess, &delivered, &mu)
	receiver.markLivePreview("owned-preview")

	msg := botMessageEvent("stop-1", "<@200> pending work", &discordgo.User{ID: "200", Bot: true})
	store.put(msg.Message)
	receiver.handleMessageCreate(sess, msg)

	if err := receiver.Stop(); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}
	if isLivePreview("owned-preview") {
		t.Fatal("Stop() did not clear owned live preview")
	}

	time.Sleep(120 * time.Millisecond)
	mu.Lock()
	n := len(delivered)
	mu.Unlock()
	if n != 0 {
		t.Fatalf("delivered %d message(s) after Stop(), want 0", n)
	}
}

func TestBotBurst_ConcurrentCreateAndUpdateDeduplicated(t *testing.T) {
	withFastBotBurstTimings(t, 40*time.Millisecond, 120*time.Millisecond)

	t.Run("concurrent_create_and_update", func(t *testing.T) {
		store := newFakeDiscordMessageStore()
		base := store.handler(t, "100")

		downloadStarted := make(chan struct{})
		releaseDownload := make(chan struct{})
		var downloadOnce sync.Once
		var downloads atomic.Int32

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/att.png" {
				downloads.Add(1)
				downloadOnce.Do(func() { close(downloadStarted) })
				<-releaseDownload
				w.Header().Set("Content-Type", "image/png")
				_, _ = w.Write([]byte("png-bytes"))
				return
			}
			base.ServeHTTP(w, r)
		}))
		defer srv.Close()
		sess := newTestDiscordSession(t, srv)

		var mu sync.Mutex
		var delivered []*core.Message
		receiver := newTestBotReceiver(t, sess, &delivered, &mu)

		att := &discordgo.MessageAttachment{
			ID:          "att-1",
			URL:         srv.URL + "/att.png",
			Filename:    "att.png",
			ContentType: "image/png",
			Width:       16,
			Height:      16,
		}
		mention200 := &discordgo.User{ID: "200", Bot: true}
		created := botMessageEvent("race-1", "<@200> initial", mention200)
		created.Attachments = []*discordgo.MessageAttachment{att}
		store.put(created.Message)

		createDone := make(chan struct{})
		go func() {
			defer close(createDone)
			receiver.handleMessageCreate(sess, created)
		}()

		<-downloadStarted

		updated := botMessageEvent("race-1", "<@200> updated", mention200)
		updated.Attachments = []*discordgo.MessageAttachment{att}
		store.put(updated.Message)
		receiver.handleMessageUpdate(sess, &discordgo.MessageUpdate{Message: updated.Message})

		if got := downloads.Load(); got != 1 {
			close(releaseDownload)
			t.Fatalf("attachment downloads while CREATE in flight = %d, want 1", got)
		}

		close(releaseDownload)
		<-createDone

		waitDeliveredCount(t, &mu, &delivered, 1, time.Second)
		time.Sleep(80 * time.Millisecond)

		mu.Lock()
		defer mu.Unlock()
		if len(delivered) != 1 {
			t.Fatalf("delivered %d messages, want 1", len(delivered))
		}
		if delivered[0].Content != "【sender】updated" {
			t.Fatalf("Content = %q, want %q", delivered[0].Content, "【sender】updated")
		}
		if len(delivered[0].Images) != 1 || delivered[0].Images[0].FileName != "att.png" {
			t.Fatalf("Images = %#v, want single att.png", delivered[0].Images)
		}
		if got := downloads.Load(); got != 1 {
			t.Fatalf("total attachment downloads = %d, want 1", got)
		}
	})

	t.Run("concurrent_updates", func(t *testing.T) {
		store := newFakeDiscordMessageStore()
		base := store.handler(t, "100")

		downloadStarted := make(chan struct{})
		releaseDownload := make(chan struct{})
		var downloadOnce sync.Once
		var downloads atomic.Int32

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/att.png" {
				downloads.Add(1)
				downloadOnce.Do(func() { close(downloadStarted) })
				<-releaseDownload
				w.Header().Set("Content-Type", "image/png")
				_, _ = w.Write([]byte("png-bytes"))
				return
			}
			base.ServeHTTP(w, r)
		}))
		defer srv.Close()
		sess := newTestDiscordSession(t, srv)

		var mu sync.Mutex
		var delivered []*core.Message
		receiver := newTestBotReceiver(t, sess, &delivered, &mu)

		initial := botMessageEvent("race-upd-1", "initial without mention")
		store.put(initial.Message)
		receiver.handleMessageCreate(sess, initial)

		att := &discordgo.MessageAttachment{
			ID:          "att-1",
			URL:         srv.URL + "/att.png",
			Filename:    "att.png",
			ContentType: "image/png",
			Width:       16,
			Height:      16,
		}
		mention200 := &discordgo.User{ID: "200", Bot: true}
		u1 := botMessageEvent("race-upd-1", "<@200> first edit", mention200)
		u1.Attachments = []*discordgo.MessageAttachment{att}
		store.put(u1.Message)

		u1Done := make(chan struct{})
		go func() {
			defer close(u1Done)
			receiver.handleMessageUpdate(sess, &discordgo.MessageUpdate{Message: u1.Message})
		}()

		<-downloadStarted

		u2 := botMessageEvent("race-upd-1", "<@200> second edit", mention200)
		u2.Attachments = []*discordgo.MessageAttachment{att}
		store.put(u2.Message)
		receiver.handleMessageUpdate(sess, &discordgo.MessageUpdate{Message: u2.Message})

		close(releaseDownload)
		<-u1Done

		waitDeliveredCount(t, &mu, &delivered, 1, time.Second)
		time.Sleep(80 * time.Millisecond)

		mu.Lock()
		defer mu.Unlock()
		if len(delivered) != 1 {
			t.Fatalf("delivered %d messages, want 1", len(delivered))
		}
		if delivered[0].Content != "【sender】second edit" {
			t.Fatalf("Content = %q, want %q", delivered[0].Content, "【sender】second edit")
		}
		if len(delivered[0].Images) != 1 || delivered[0].Images[0].FileName != "att.png" {
			t.Fatalf("Images = %#v, want single att.png", delivered[0].Images)
		}
	})

	t.Run("hold_bot_message_replaces_same_id", func(t *testing.T) {
		var mu sync.Mutex
		var delivered []*core.Message
		receiver := newTestBotReceiver(t, nil, &delivered, &mu)

		ev := botMessageEvent("same-id", "<@200> first", &discordgo.User{ID: "200", Bot: true})
		meta := botBurstMeta{prefix: "【sender】", rawContent: ev.Content, guildID: "guild", botRoleID: "role-200", authorID: "100", explicitMention: true}
		msg1 := &core.Message{
			MessageID: "same-id",
			Content:   "【sender】first",
			Mentioned: true,
			Images:    []core.ImageAttachment{{MimeType: "image/png", FileName: "one.png", Data: []byte("1")}},
			ReplyCtx:  replyContext{channelID: "ch1", messageID: "same-id"},
		}
		msg2 := &core.Message{
			MessageID: "same-id",
			Content:   "【sender】second",
			Mentioned: true,
			Images:    []core.ImageAttachment{{MimeType: "image/png", FileName: "one.png", Data: []byte("1")}},
			ReplyCtx:  replyContext{channelID: "ch1", messageID: "same-id"},
		}
		receiver.holdBotMessage(nil, ev, msg1, meta, nil)
		receiver.holdBotMessage(nil, ev, msg2, meta, nil)

		receiver.botBurstMu.Lock()
		b := receiver.botBursts["ch1:100"]
		itemCount := len(b.items)
		imgCount := len(b.msg.Images)
		receiver.botBurstMu.Unlock()
		if itemCount != 1 {
			t.Fatalf("burst items = %d, want 1", itemCount)
		}
		if imgCount != 1 {
			t.Fatalf("burst msg images = %d, want 1", imgCount)
		}

		waitDeliveredCount(t, &mu, &delivered, 1, time.Second)
		mu.Lock()
		defer mu.Unlock()
		if delivered[0].Content != "【sender】second" || len(delivered[0].Images) != 1 {
			t.Fatalf("got Content=%q len(Images)=%d, want 【sender】second and 1 image", delivered[0].Content, len(delivered[0].Images))
		}
	})
}

func TestBotBurst_UpdateDuringFlushFetchReevaluatesInsteadOfDispatchingStale(t *testing.T) {
	withFastBotBurstTimings(t, 40*time.Millisecond, 120*time.Millisecond)

	t.Run("mention_revoked_during_fetch", func(t *testing.T) {
		store := newFakeDiscordMessageStore()
		base := store.handler(t, "100")

		fetchStarted := make(chan struct{})
		releaseFetch := make(chan struct{})
		var getCalls atomic.Int32

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Path == "/api/v9/channels/ch1/messages/fetch-revoke-1" && getCalls.Add(1) == 1 {
				store.mu.Lock()
				snapshot := *store.msgs["fetch-revoke-1"]
				store.mu.Unlock()
				close(fetchStarted)
				<-releaseFetch
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(&snapshot)
				return
			}
			base.ServeHTTP(w, r)
		}))
		defer srv.Close()
		sess := newTestDiscordSession(t, srv)

		var mu sync.Mutex
		var delivered []*core.Message
		receiver := newTestBotReceiver(t, sess, &delivered, &mu)

		mention200 := &discordgo.User{ID: "200", Bot: true}
		initial := botMessageEvent("fetch-revoke-1", "<@200> initial draft", mention200)
		store.put(initial.Message)
		receiver.handleMessageCreate(sess, initial)

		<-fetchStarted

		revoked := botMessageEvent("fetch-revoke-1", "mention removed")
		store.put(revoked.Message)
		receiver.handleMessageUpdate(sess, &discordgo.MessageUpdate{Message: revoked.Message})

		close(releaseFetch)

		time.Sleep(150 * time.Millisecond)
		mu.Lock()
		n := len(delivered)
		mu.Unlock()
		if n != 0 {
			t.Fatalf("delivered %d message(s) after mention was revoked during fetch, want 0", n)
		}

		// Since the message was not dispatched, a subsequent edit adding the mention must still succeed.
		restored := botMessageEvent("fetch-revoke-1", "<@200> restored mention", mention200)
		store.put(restored.Message)
		receiver.handleMessageUpdate(sess, &discordgo.MessageUpdate{Message: restored.Message})

		waitDeliveredCount(t, &mu, &delivered, 1, time.Second)
		mu.Lock()
		defer mu.Unlock()
		if delivered[0].Content != "【sender】restored mention" {
			t.Fatalf("Content = %q, want %q", delivered[0].Content, "【sender】restored mention")
		}
	})

	t.Run("content_modified_during_fetch", func(t *testing.T) {
		store := newFakeDiscordMessageStore()
		base := store.handler(t, "100")

		fetchStarted := make(chan struct{})
		releaseFetch := make(chan struct{})
		var getCalls atomic.Int32

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Path == "/api/v9/channels/ch1/messages/fetch-edit-1" && getCalls.Add(1) == 1 {
				store.mu.Lock()
				snapshot := *store.msgs["fetch-edit-1"]
				store.mu.Unlock()
				close(fetchStarted)
				<-releaseFetch
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(&snapshot)
				return
			}
			base.ServeHTTP(w, r)
		}))
		defer srv.Close()
		sess := newTestDiscordSession(t, srv)

		var mu sync.Mutex
		var delivered []*core.Message
		receiver := newTestBotReceiver(t, sess, &delivered, &mu)

		mention200 := &discordgo.User{ID: "200", Bot: true}
		initial := botMessageEvent("fetch-edit-1", "<@200> stale body", mention200)
		store.put(initial.Message)
		receiver.handleMessageCreate(sess, initial)

		<-fetchStarted

		edited := botMessageEvent("fetch-edit-1", "<@200> fresh body", mention200)
		store.put(edited.Message)
		receiver.handleMessageUpdate(sess, &discordgo.MessageUpdate{Message: edited.Message})

		close(releaseFetch)

		waitDeliveredCount(t, &mu, &delivered, 1, time.Second)
		time.Sleep(80 * time.Millisecond)

		mu.Lock()
		defer mu.Unlock()
		if len(delivered) != 1 {
			t.Fatalf("delivered %d messages, want 1", len(delivered))
		}
		if delivered[0].Content != "【sender】fresh body" {
			t.Fatalf("Content = %q, want %q", delivered[0].Content, "【sender】fresh body")
		}
	})
}

func TestBotBurst_StopDuringFlushFetchAbortsDispatch(t *testing.T) {
	withFastBotBurstTimings(t, 40*time.Millisecond, 120*time.Millisecond)

	store := newFakeDiscordMessageStore()
	base := store.handler(t, "100")

	recentFetchStarted := make(chan struct{})
	releaseRecentFetch := make(chan struct{})
	var listOnce sync.Once

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/v9/channels/ch1/messages" {
			listOnce.Do(func() { close(recentFetchStarted) })
			<-releaseRecentFetch
		}
		base.ServeHTTP(w, r)
	}))
	defer srv.Close()
	sess := newTestDiscordSession(t, srv)

	var mu sync.Mutex
	var delivered []*core.Message
	receiver := newTestBotReceiver(t, sess, &delivered, &mu)

	msg := botMessageEvent("stop-fetch-1", "<@200> pending dispatch", &discordgo.User{ID: "200", Bot: true})
	store.put(msg.Message)
	receiver.handleMessageCreate(sess, msg)

	<-recentFetchStarted

	if err := receiver.Stop(); err != nil {
		close(releaseRecentFetch)
		t.Fatalf("Stop() error = %v", err)
	}
	close(releaseRecentFetch)

	time.Sleep(120 * time.Millisecond)
	mu.Lock()
	n := len(delivered)
	mu.Unlock()
	if n != 0 {
		t.Fatalf("delivered %d message(s) after Stop() during flush network fetch, want 0", n)
	}

	receiver.botBurstMu.Lock()
	_, marked := receiver.dispatchedBotMsgs["stop-fetch-1"]
	receiver.botBurstMu.Unlock()
	if marked {
		t.Fatal("dispatchedBotMsgs recorded stop-fetch-1 despite Stop() during fetch")
	}
}

func TestBotBurst_DeletedChunkAfterUpdateIsNeverRevived(t *testing.T) {
	withFastBotBurstTimings(t, 40*time.Millisecond, 120*time.Millisecond)

	t.Run("updated_then_deleted_404_before_refetch", func(t *testing.T) {
		store := newFakeDiscordMessageStore()
		base := store.handler(t, "100")

		recentStarted := make(chan struct{})
		releaseRecent := make(chan struct{})
		var recentOnce sync.Once
		var getBCalls atomic.Int32

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Path == "/api/v9/channels/ch1/messages/chunk-b" {
				getBCalls.Add(1)
			}
			if r.Method == http.MethodGet && r.URL.Path == "/api/v9/channels/ch1/messages" {
				var pause bool
				recentOnce.Do(func() {
					close(recentStarted)
					pause = true
				})
				if pause {
					<-releaseRecent
				}
			}
			base.ServeHTTP(w, r)
		}))
		defer srv.Close()
		sess := newTestDiscordSession(t, srv)

		var mu sync.Mutex
		var delivered []*core.Message
		receiver := newTestBotReceiver(t, sess, &delivered, &mu)
		receiver.groupReplyAllGuilds = []string{"*"}

		mention200 := &discordgo.User{ID: "200", Bot: true}
		chunkA := botMessageEvent("chunk-a", "<@200> surviving A", mention200)
		chunkB := botMessageEvent("chunk-b", "<@200> initial B", mention200)
		store.put(chunkA.Message)
		store.put(chunkB.Message)
		receiver.handleMessageCreate(sess, chunkA)
		receiver.handleMessageCreate(sess, chunkB)

		<-recentStarted

		tEdit := time.Now().Add(100 * time.Millisecond)
		updatedB := botMessageEvent("chunk-b", "<@200> updated B before delete", mention200)
		updatedB.EditedTimestamp = &tEdit
		receiver.handleMessageUpdate(sess, &discordgo.MessageUpdate{Message: updatedB.Message})

		store.mu.Lock()
		delete(store.msgs, "chunk-b")
		store.mu.Unlock()

		close(releaseRecent)

		waitDeliveredCount(t, &mu, &delivered, 1, time.Second)
		time.Sleep(80 * time.Millisecond)

		mu.Lock()
		defer mu.Unlock()
		if len(delivered) != 1 {
			t.Fatalf("delivered %d messages, want 1", len(delivered))
		}
		if delivered[0].Content != "【sender】surviving A" {
			t.Fatalf("Content = %q, want %q", delivered[0].Content, "【sender】surviving A")
		}
		if got := getBCalls.Load(); got < 2 {
			t.Fatalf("GET chunk-b calls = %d, want >= 2 (refetch must hit 404)", got)
		}
	})

	t.Run("get_returns_404_while_pending_update_queued", func(t *testing.T) {
		store := newFakeDiscordMessageStore()
		base := store.handler(t, "100")

		fetchAStarted := make(chan struct{})
		releaseFetchA := make(chan struct{})
		var fetchAOnce sync.Once

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Path == "/api/v9/channels/ch1/messages/chunk-a-404" {
				var pause bool
				fetchAOnce.Do(func() {
					close(fetchAStarted)
					pause = true
				})
				if pause {
					<-releaseFetchA
				}
			}
			base.ServeHTTP(w, r)
		}))
		defer srv.Close()
		sess := newTestDiscordSession(t, srv)

		var mu sync.Mutex
		var delivered []*core.Message
		receiver := newTestBotReceiver(t, sess, &delivered, &mu)
		receiver.groupReplyAllGuilds = []string{"*"}

		mention200 := &discordgo.User{ID: "200", Bot: true}
		chunkA := botMessageEvent("chunk-a-404", "<@200> surviving A", mention200)
		chunkB := botMessageEvent("chunk-b-404", "<@200> initial B", mention200)
		store.put(chunkA.Message)
		store.put(chunkB.Message)
		receiver.handleMessageCreate(sess, chunkA)
		receiver.handleMessageCreate(sess, chunkB)

		<-fetchAStarted

		tEdit := time.Now().Add(100 * time.Millisecond)
		updatedB := botMessageEvent("chunk-b-404", "<@200> updated B", mention200)
		updatedB.EditedTimestamp = &tEdit
		receiver.handleMessageUpdate(sess, &discordgo.MessageUpdate{Message: updatedB.Message})

		store.mu.Lock()
		delete(store.msgs, "chunk-b-404")
		store.mu.Unlock()

		close(releaseFetchA)

		waitDeliveredCount(t, &mu, &delivered, 1, time.Second)
		time.Sleep(80 * time.Millisecond)

		mu.Lock()
		defer mu.Unlock()
		if len(delivered) != 1 {
			t.Fatalf("delivered %d messages, want 1", len(delivered))
		}
		if delivered[0].Content != "【sender】surviving A" {
			t.Fatalf("Content = %q, want %q", delivered[0].Content, "【sender】surviving A")
		}
	})
}

func TestBotBurst_StaleEditedTimestampUpdateDoesNotOverrideNewerState(t *testing.T) {
	withFastBotBurstTimings(t, 40*time.Millisecond, 120*time.Millisecond)

	t.Run("stale_update_does_not_retrigger_revoked_mention", func(t *testing.T) {
		store := newFakeDiscordMessageStore()
		base := store.handler(t, "100")

		fetchKeepStarted := make(chan struct{})
		releaseFetchKeep := make(chan struct{})
		var keepOnce sync.Once
		var getRevokeCalls atomic.Int32

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Path == "/api/v9/channels/ch1/messages/ts-revoke-1" {
				getRevokeCalls.Add(1)
			}
			if r.Method == http.MethodGet && r.URL.Path == "/api/v9/channels/ch1/messages/ts-keep-1" {
				var pause bool
				keepOnce.Do(func() {
					close(fetchKeepStarted)
					pause = true
				})
				if pause {
					<-releaseFetchKeep
				}
			}
			base.ServeHTTP(w, r)
		}))
		defer srv.Close()
		sess := newTestDiscordSession(t, srv)

		var mu sync.Mutex
		var delivered []*core.Message
		receiver := newTestBotReceiver(t, sess, &delivered, &mu)

		t1 := time.Now().Add(100 * time.Millisecond)
		t2 := time.Now().Add(200 * time.Millisecond)
		mention200 := &discordgo.User{ID: "200", Bot: true}

		revokeInitial := botMessageEvent("ts-revoke-1", "<@200> draft with mention", mention200)
		store.put(revokeInitial.Message)
		receiver.handleMessageCreate(sess, revokeInitial)

		keepMsg := botMessageEvent("ts-keep-1", "<@200> surviving chunk", mention200)
		store.put(keepMsg.Message)
		receiver.handleMessageCreate(sess, keepMsg)

		// Newer edit on REST revokes the mention before flush fetches ts-revoke-1.
		revokedAtT2 := botMessageEvent("ts-revoke-1", "mention removed at t2")
		revokedAtT2.EditedTimestamp = &t2
		store.put(revokedAtT2.Message)

		<-fetchKeepStarted

		// Delayed older UPDATE with an earlier EditedTimestamp arrives during flush.
		staleAtT1 := botMessageEvent("ts-revoke-1", "<@200> stale mention at t1", mention200)
		staleAtT1.EditedTimestamp = &t1
		receiver.handleMessageUpdate(sess, &discordgo.MessageUpdate{Message: staleAtT1.Message})

		close(releaseFetchKeep)

		waitDeliveredCount(t, &mu, &delivered, 1, time.Second)
		time.Sleep(80 * time.Millisecond)

		mu.Lock()
		defer mu.Unlock()
		if len(delivered) != 1 {
			t.Fatalf("delivered %d messages, want 1", len(delivered))
		}
		if delivered[0].Content != "【sender】surviving chunk" {
			t.Fatalf("Content = %q, want %q", delivered[0].Content, "【sender】surviving chunk")
		}
		if got := getRevokeCalls.Load(); got != 1 {
			t.Fatalf("GET ts-revoke-1 calls = %d, want 1 (stale update must not re-fetch)", got)
		}
	})

	t.Run("stale_update_does_not_overwrite_newer_rest_body", func(t *testing.T) {
		store := newFakeDiscordMessageStore()
		base := store.handler(t, "100")

		recentStarted := make(chan struct{})
		releaseRecent := make(chan struct{})
		var recentOnce sync.Once
		var getCalls atomic.Int32

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Path == "/api/v9/channels/ch1/messages/ts-body-1" {
				getCalls.Add(1)
			}
			if r.Method == http.MethodGet && r.URL.Path == "/api/v9/channels/ch1/messages" {
				var pause bool
				recentOnce.Do(func() {
					close(recentStarted)
					pause = true
				})
				if pause {
					<-releaseRecent
				}
			}
			base.ServeHTTP(w, r)
		}))
		defer srv.Close()
		sess := newTestDiscordSession(t, srv)

		var mu sync.Mutex
		var delivered []*core.Message
		receiver := newTestBotReceiver(t, sess, &delivered, &mu)

		t1 := time.Now().Add(100 * time.Millisecond)
		t2 := time.Now().Add(200 * time.Millisecond)
		mention200 := &discordgo.User{ID: "200", Bot: true}

		initial := botMessageEvent("ts-body-1", "<@200> initial body", mention200)
		store.put(initial.Message)
		receiver.handleMessageCreate(sess, initial)

		fresh := botMessageEvent("ts-body-1", "<@200> fresh body at t2", mention200)
		fresh.EditedTimestamp = &t2
		store.put(fresh.Message)

		<-recentStarted

		stale := botMessageEvent("ts-body-1", "<@200> stale body at t1", mention200)
		stale.EditedTimestamp = &t1
		receiver.handleMessageUpdate(sess, &discordgo.MessageUpdate{Message: stale.Message})

		close(releaseRecent)

		waitDeliveredCount(t, &mu, &delivered, 1, time.Second)
		time.Sleep(80 * time.Millisecond)

		mu.Lock()
		defer mu.Unlock()
		if len(delivered) != 1 {
			t.Fatalf("delivered %d messages, want 1", len(delivered))
		}
		if delivered[0].Content != "【sender】fresh body at t2" {
			t.Fatalf("Content = %q, want %q", delivered[0].Content, "【sender】fresh body at t2")
		}
		if got := getCalls.Load(); got != 1 {
			t.Fatalf("GET ts-body-1 calls = %d, want 1", got)
		}
	})

	t.Run("pending_update_and_non404_fallback_keep_newer_edited_timestamp", func(t *testing.T) {
		store := newFakeDiscordMessageStore()
		base := store.handler(t, "100")

		recentStarted := make(chan struct{})
		releaseRecent := make(chan struct{})
		var recentOnce sync.Once
		var getCalls atomic.Int32

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Path == "/api/v9/channels/ch1/messages/ts-fallback-1" {
				if getCalls.Add(1) >= 2 {
					http.Error(w, "transient error", http.StatusInternalServerError)
					return
				}
			}
			if r.Method == http.MethodGet && r.URL.Path == "/api/v9/channels/ch1/messages" {
				var pause bool
				recentOnce.Do(func() {
					close(recentStarted)
					pause = true
				})
				if pause {
					<-releaseRecent
				}
			}
			base.ServeHTTP(w, r)
		}))
		defer srv.Close()
		sess := newTestDiscordSession(t, srv)

		var mu sync.Mutex
		var delivered []*core.Message
		receiver := newTestBotReceiver(t, sess, &delivered, &mu)

		t1 := time.Now().Add(100 * time.Millisecond)
		t2 := time.Now().Add(200 * time.Millisecond)
		mention200 := &discordgo.User{ID: "200", Bot: true}

		initial := botMessageEvent("ts-fallback-1", "<@200> initial body", mention200)
		store.put(initial.Message)
		receiver.handleMessageCreate(sess, initial)

		<-recentStarted

		newer := botMessageEvent("ts-fallback-1", "<@200> newer body at t2", mention200)
		newer.EditedTimestamp = &t2
		receiver.handleMessageUpdate(sess, &discordgo.MessageUpdate{Message: newer.Message})

		older := botMessageEvent("ts-fallback-1", "<@200> older body at t1", mention200)
		older.EditedTimestamp = &t1
		receiver.handleMessageUpdate(sess, &discordgo.MessageUpdate{Message: older.Message})

		close(releaseRecent)

		waitDeliveredCount(t, &mu, &delivered, 1, time.Second)
		time.Sleep(80 * time.Millisecond)

		mu.Lock()
		defer mu.Unlock()
		if len(delivered) != 1 {
			t.Fatalf("delivered %d messages, want 1", len(delivered))
		}
		if delivered[0].Content != "【sender】newer body at t2" {
			t.Fatalf("Content = %q, want %q", delivered[0].Content, "【sender】newer body at t2")
		}
		if got := getCalls.Load(); got < 2 {
			t.Fatalf("GET ts-fallback-1 calls = %d, want >= 2", got)
		}
	})
}

func TestBotBurst_RefetchLimitWithPendingUpdateDropsStaleBurst(t *testing.T) {
	withFastBotBurstTimings(t, 40*time.Millisecond, 120*time.Millisecond)

	store := newFakeDiscordMessageStore()
	base := store.handler(t, "100")
	mention200 := &discordgo.User{ID: "200", Bot: true}
	t0 := time.Now().Add(100 * time.Millisecond)

	var receiver *Platform
	var getCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/v9/channels/ch1/messages/refetch-cap-1" {
			call := int(getCalls.Add(1))
			prev := botMessageEvent("refetch-cap-1", "<@200> initial draft", mention200)
			if call > 1 {
				tPrev := t0.Add(time.Duration(call-1) * 10 * time.Millisecond)
				prev = botMessageEvent("refetch-cap-1", fmt.Sprintf("<@200> draft v%d", call-1), mention200)
				prev.EditedTimestamp = &tPrev
			}
			tNext := t0.Add(time.Duration(call) * 10 * time.Millisecond)
			var next *discordgo.MessageCreate
			if call <= maxBotBurstRefetches {
				next = botMessageEvent("refetch-cap-1", fmt.Sprintf("<@200> draft v%d", call), mention200)
			} else {
				next = botMessageEvent("refetch-cap-1", "mention revoked at limit")
			}
			next.EditedTimestamp = &tNext
			receiver.handleMessageUpdate(nil, &discordgo.MessageUpdate{Message: next.Message})
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(prev.Message)
			return
		}
		base.ServeHTTP(w, r)
	}))
	defer srv.Close()
	sess := newTestDiscordSession(t, srv)

	var mu sync.Mutex
	var delivered []*core.Message
	receiver = newTestBotReceiver(t, sess, &delivered, &mu)

	initial := botMessageEvent("refetch-cap-1", "<@200> initial draft", mention200)
	store.put(initial.Message)
	receiver.handleMessageCreate(sess, initial)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		receiver.botBurstMu.Lock()
		flushing := receiver.flushingBotMsgs["refetch-cap-1"]
		receiver.botBurstMu.Unlock()
		if getCalls.Load() == int32(maxBotBurstRefetches+1) && flushing == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(80 * time.Millisecond)

	if got := getCalls.Load(); got != int32(maxBotBurstRefetches+1) {
		t.Fatalf("GET refetch-cap-1 calls = %d, want %d", got, maxBotBurstRefetches+1)
	}

	mu.Lock()
	n := len(delivered)
	mu.Unlock()
	if n != 0 {
		t.Fatalf("delivered %d message(s) after hitting refetch cap with pending revoke, want 0", n)
	}

	receiver.botBurstMu.Lock()
	_, marked := receiver.dispatchedBotMsgs["refetch-cap-1"]
	pending := len(receiver.pendingBotUpdates)
	receiver.botBurstMu.Unlock()
	if marked {
		t.Fatal("dispatchedBotMsgs recorded refetch-cap-1 despite dropping stale burst at refetch limit")
	}
	if pending != 0 {
		t.Fatalf("pendingBotUpdates len = %d, want 0", pending)
	}
}

func TestBotBurst_QueuedUpdateAppliedOnFirstFetch500Fallback(t *testing.T) {
	withFastBotBurstTimings(t, 120*time.Millisecond, 200*time.Millisecond)

	waitFlushed := func(t *testing.T, p *Platform, id string, getCalls *atomic.Int32) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			p.botBurstMu.Lock()
			inBurst := p.hasBotBurstItemLocked(id)
			flushing := p.flushingBotMsgs[id]
			p.botBurstMu.Unlock()
			if getCalls.Load() >= 1 && !inBurst && flushing == 0 {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s to flush", id)
	}

	t.Run("revoked_mention_while_queued_not_dispatched_on_500", func(t *testing.T) {
		store := newFakeDiscordMessageStore()
		base := store.handler(t, "100")
		var getCalls atomic.Int32

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Path == "/api/v9/channels/ch1/messages/queued-revoke-1" {
				getCalls.Add(1)
				http.Error(w, "upstream error", http.StatusInternalServerError)
				return
			}
			base.ServeHTTP(w, r)
		}))
		defer srv.Close()
		sess := newTestDiscordSession(t, srv)

		var mu sync.Mutex
		var delivered []*core.Message
		receiver := newTestBotReceiver(t, sess, &delivered, &mu)

		mention200 := &discordgo.User{ID: "200", Bot: true}
		initial := botMessageEvent("queued-revoke-1", "<@200> initial draft with mention", mention200)
		receiver.handleMessageCreate(sess, initial)

		receiver.botBurstMu.Lock()
		queued := receiver.hasBotBurstItemLocked("queued-revoke-1")
		receiver.botBurstMu.Unlock()
		if !queued {
			t.Fatal("expected queued-revoke-1 to be in botBursts before update")
		}

		tEdit := time.Now().Add(100 * time.Millisecond)
		revoked := botMessageEvent("queued-revoke-1", "mention revoked while queued")
		revoked.EditedTimestamp = &tEdit
		receiver.handleMessageUpdate(sess, &discordgo.MessageUpdate{Message: revoked.Message})

		waitFlushed(t, receiver, "queued-revoke-1", &getCalls)
		time.Sleep(60 * time.Millisecond)

		mu.Lock()
		n := len(delivered)
		mu.Unlock()
		if n != 0 {
			t.Fatalf("delivered %d message(s) after queued revoke + REST 500, want 0", n)
		}
		receiver.botBurstMu.Lock()
		_, marked := receiver.dispatchedBotMsgs["queued-revoke-1"]
		receiver.botBurstMu.Unlock()
		if marked {
			t.Fatal("dispatchedBotMsgs recorded queued-revoke-1 despite revoked mention")
		}
	})

	t.Run("newer_queued_update_beats_older_and_initial_on_500", func(t *testing.T) {
		store := newFakeDiscordMessageStore()
		base := store.handler(t, "100")
		var getCalls atomic.Int32

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Path == "/api/v9/channels/ch1/messages/queued-update-1" {
				getCalls.Add(1)
				http.Error(w, "upstream error", http.StatusInternalServerError)
				return
			}
			base.ServeHTTP(w, r)
		}))
		defer srv.Close()
		sess := newTestDiscordSession(t, srv)

		var mu sync.Mutex
		var delivered []*core.Message
		receiver := newTestBotReceiver(t, sess, &delivered, &mu)

		t1 := time.Now().Add(100 * time.Millisecond)
		t2 := time.Now().Add(200 * time.Millisecond)
		mention200 := &discordgo.User{ID: "200", Bot: true}

		initial := botMessageEvent("queued-update-1", "<@200> initial draft", mention200)
		receiver.handleMessageCreate(sess, initial)

		newer := botMessageEvent("queued-update-1", "<@200> updated queued body", mention200)
		newer.EditedTimestamp = &t2
		receiver.handleMessageUpdate(sess, &discordgo.MessageUpdate{Message: newer.Message})

		older := botMessageEvent("queued-update-1", "<@200> stale queued body", mention200)
		older.EditedTimestamp = &t1
		receiver.handleMessageUpdate(sess, &discordgo.MessageUpdate{Message: older.Message})

		waitDeliveredCount(t, &mu, &delivered, 1, 2*time.Second)

		mu.Lock()
		defer mu.Unlock()
		if len(delivered) != 1 {
			t.Fatalf("delivered %d messages, want 1", len(delivered))
		}
		if delivered[0].Content != "【sender】updated queued body" {
			t.Fatalf("Content = %q, want %q", delivered[0].Content, "【sender】updated queued body")
		}
	})
}

func TestBotBurst_LeadingSelfMentionKeepsRecipientMarker(t *testing.T) {
	withFastBotBurstTimings(t, 40*time.Millisecond, 90*time.Millisecond)

	var mu sync.Mutex
	var delivered []*core.Message
	receiver := newTestBotReceiver(t, nil, &delivered, &mu)
	mentionSelf := &discordgo.User{ID: "200", Bot: true}
	ev := botMessageEvent("self-mention", "<@200> ，刚才你忙 NAS 把任务漏掉了。", mentionSelf)
	receiver.handleMessageCreate(nil, ev)

	waitDeliveredCount(t, &mu, &delivered, 1, time.Second)
	mu.Lock()
	defer mu.Unlock()
	if got := delivered[0].Content; got != "【sender】@你 ，刚才你忙 NAS 把任务漏掉了。" {
		t.Fatalf("Content = %q, want explicit recipient marker", got)
	}
}
