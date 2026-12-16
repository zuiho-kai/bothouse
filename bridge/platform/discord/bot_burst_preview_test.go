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
	t.Cleanup(func() { stopBotBursts(p) })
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
