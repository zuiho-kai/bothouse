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
