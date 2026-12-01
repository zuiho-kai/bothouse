package discord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"
	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/core/model"
)

type forumTagAPI struct {
	taskForumAPI
	edits int
	tags  []discordgo.ForumTag
}

func (a *forumTagAPI) ChannelEdit(id string, edit *discordgo.ChannelEdit, _ ...discordgo.RequestOption) (*discordgo.Channel, error) {
	a.edits++
	a.tags = slices.Clone(*edit.AvailableTags)
	for i := range a.tags {
		if a.tags[i].ID == "" {
			a.tags[i].ID = fmt.Sprint("new", i)
		}
	}
	return &discordgo.Channel{ID: id, AvailableTags: a.tags}, nil
}
func TestTaskForumTagsUpgradeInPlace(t *testing.T) {
	tags := []string{core.TaskForumTagWaiting, core.TaskForumTagReview, core.TaskForumTagRelease, core.TaskForumTagRunning, core.TaskForumTagPaused, core.TaskForumTagDone}
	forum := &discordgo.Channel{ID: "forum", AvailableTags: []discordgo.ForumTag{{ID: "run", Name: core.TaskForumTagRunning}, {ID: "wait", Name: core.TaskForumTagWaiting, Moderated: true}, {ID: "custom", Name: "自定义", EmojiName: "🌱"}}}
	api := &forumTagAPI{}
	ids, err := ensureForumTags(api, forum, tags)
	if err != nil {
		t.Fatal(err)
	}
	if ids[core.TaskForumTagRunning] != "run" || ids[core.TaskForumTagWaiting] != "wait" || ids["自定义"] != "custom" {
		t.Fatalf("IDs changed: %v", ids)
	}
	for i, name := range tags {
		if api.tags[i].Name != name || api.tags[i].EmojiName != core.TaskForumTagEmoji(name) {
			t.Fatalf("order/icons: %+v", api.tags)
		}
	}
	if !api.tags[0].Moderated || api.tags[len(tags)].ID != "custom" {
		t.Fatal("custom/moderation lost")
	}
	forum.AvailableTags = api.tags
	forum.Topic = taskForumTopic
	if _, err = ensureForumTags(api, forum, tags); err != nil || api.edits != 1 {
		t.Fatalf("unchanged tags edited: %d %v", api.edits, err)
	}
}

type forumRoundTrip func(*http.Request) (*http.Response, error)

func (f forumRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestTaskForumMentionAllowsOnlyDispatcher(t *testing.T) {
	session, _ := discordgo.New("Bot test")
	sent := []discordgo.MessageSend{}
	session.Client = &http.Client{Transport: forumRoundTrip(func(req *http.Request) (*http.Response, error) {
		var body discordgo.MessageSend
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		sent = append(sent, body)
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"id":"message"}`)), Request: req}, nil
	})}
	p := &Platform{session: session}
	if err := p.PostTaskUserNode(context.Background(), "thread", "❓ 选择 A @everyone <@456> <@&789>"+strings.Repeat("问", maxDiscordLen), "123"); err != nil {
		t.Fatal(err)
	}
	if len(sent) < 2 || !strings.HasPrefix(sent[0].Content, "<@123> ❓") {
		t.Fatalf("messages: %+v", sent)
	}
	for i, msg := range sent {
		m := msg.AllowedMentions
		if m == nil || len(m.Parse) != 0 || len(m.Roles) != 0 || m.RepliedUser {
			t.Fatalf("mention scope escaped: %+v", m)
		}
		if i == 0 {
			if !slices.Equal(m.Users, []string{"123"}) {
				t.Fatal(m)
			}
		} else if len(m.Users) != 0 {
			t.Fatal("repeated mention")
		}
		if len([]rune(msg.Content)) > maxDiscordLen {
			t.Fatal("mention prefix exceeded message budget")
		}
	}
}

type archivedPostAPI struct {
	taskForumAPI
	archived  bool
	title     string
	tags      []string
	card      string
	sent      []string
	ops       []string
	reopenErr error
}

func archivedThreadRESTError() error {
	return &discordgo.RESTError{
		Response:     &http.Response{StatusCode: http.StatusBadRequest, Status: "400 Bad Request"},
		ResponseBody: []byte(`{"message": "Thread is archived", "code": 50083}`),
		Message:      &discordgo.APIErrorMessage{Code: discordgo.ErrCodePerformedOperationOnArchivedThread, Message: "Thread is archived"},
	}
}

func (a *archivedPostAPI) ChannelMessageSendComplex(_ string, data *discordgo.MessageSend, _ ...discordgo.RequestOption) (*discordgo.Message, error) {
	if a.archived {
		return nil, archivedThreadRESTError()
	}
	a.sent = append(a.sent, data.Content)
	a.ops = append(a.ops, "message-send")
	return &discordgo.Message{ID: "msg"}, nil
}

func (a *archivedPostAPI) ChannelEdit(id string, edit *discordgo.ChannelEdit, _ ...discordgo.RequestOption) (*discordgo.Channel, error) {
	if edit.Archived != nil {
		if !*edit.Archived && a.reopenErr != nil {
			return nil, a.reopenErr
		}
		a.archived = *edit.Archived
		if a.archived {
			a.ops = append(a.ops, "archive")
		} else {
			a.ops = append(a.ops, "reopen")
		}
	}
	metaChanged := (edit.Name != "" && edit.Name != a.title) || (edit.AppliedTags != nil && !slices.Equal(*edit.AppliedTags, a.tags))
	if a.archived && metaChanged {
		return nil, archivedThreadRESTError()
	}
	if edit.Name != "" {
		a.title = edit.Name
	}
	if edit.AppliedTags != nil {
		a.tags = slices.Clone(*edit.AppliedTags)
	}
	a.ops = append(a.ops, "channel-edit")
	return &discordgo.Channel{ID: id}, nil
}

func (a *archivedPostAPI) ChannelMessageEditComplex(m *discordgo.MessageEdit, _ ...discordgo.RequestOption) (*discordgo.Message, error) {
	if a.archived {
		return nil, archivedThreadRESTError()
	}
	if m.Content != nil {
		a.card = *m.Content
	}
	a.ops = append(a.ops, "message-edit")
	return &discordgo.Message{ID: m.ID, ChannelID: m.Channel}, nil
}

func TestTaskForumUpdateArchivedPostReopensForCardEdit(t *testing.T) {
	forum := model.TaskForum{ID: "forum", Tags: map[string]string{core.TaskForumTagDone: "tag-done"}}
	api := &archivedPostAPI{
		archived: true,
		title:    "#1 task",
		tags:     []string{"tag-done"},
		card:     "old card",
	}
	p := &Platform{}
	post := model.TaskForumPost{
		Title:    "#1 task",
		Tag:      core.TaskForumTagDone,
		Card:     "updated card",
		Archived: true,
	}
	if err := p.updateTaskPost(api, forum, "thread-1", post); err != nil {
		t.Fatalf("updateTaskPost failed on already-archived thread: %v", err)
	}
	if !api.archived || api.card != "updated card" {
		t.Fatalf("unexpected post state: archived=%v card=%q", api.archived, api.card)
	}
	wantOps := []string{"channel-edit", "reopen", "channel-edit", "message-edit", "archive", "channel-edit"}
	if !slices.Equal(api.ops, wantOps) {
		t.Fatalf("ops = %v, want %v", api.ops, wantOps)
	}
}

func TestTaskForumUpdateArchivedPostReturnsReopenError(t *testing.T) {
	forum := model.TaskForum{ID: "forum", Tags: map[string]string{core.TaskForumTagDone: "tag-done"}}
	transient := errors.New("rate limited")
	api := &archivedPostAPI{
		archived:  true,
		title:     "#1 task",
		tags:      []string{"tag-done"},
		card:      "old card",
		reopenErr: transient,
	}
	p := &Platform{}
	err := p.updateTaskPost(api, forum, "thread-1", model.TaskForumPost{
		Title:    "#1 task",
		Tag:      core.TaskForumTagDone,
		Card:     "updated card",
		Archived: true,
	})
	if !errors.Is(err, transient) {
		t.Fatalf("err = %v, want %v", err, transient)
	}
	if errors.Is(unrecoverableErr(err), core.ErrDeliveryUnrecoverable) {
		t.Fatalf("transient reopen failure classified as unrecoverable: %v", err)
	}
}

func TestTaskForumPostNodeArchivedReopensAndPreservesReopenErr(t *testing.T) {
	api := &archivedPostAPI{archived: true}
	if err := postTaskNodeParts(api, "thread-1", []string{"node"}, nil); err != nil {
		t.Fatalf("postTaskNodeParts failed on archived thread: %v", err)
	}
	if api.archived || !slices.Equal(api.sent, []string{"node"}) || !slices.Equal(api.ops, []string{"reopen", "channel-edit", "message-send"}) {
		t.Fatalf("unexpected post state: archived=%v sent=%v ops=%v", api.archived, api.sent, api.ops)
	}

	transient := errors.New("HTTP 502 Bad Gateway")
	api = &archivedPostAPI{archived: true, reopenErr: transient}
	err := taskForumUnrecoverableErr(postTaskNodeParts(api, "thread-1", []string{"node"}, &discordgo.MessageAllowedMentions{Users: []string{"u1"}}))
	if !errors.Is(err, transient) {
		t.Fatalf("err = %v, want %v", err, transient)
	}
	if errors.Is(err, core.ErrDeliveryUnrecoverable) {
		t.Fatalf("transient reopen failure classified as unrecoverable: %v", err)
	}
}

type taskForumSendRecord struct {
	forumContent   string
	channelContent string
	editContent    string
	nodeContents   []string
}

type mentionCaptureAPI struct {
	taskForumAPI
	rec taskForumSendRecord
}

func (a *mentionCaptureAPI) GuildThreadsActive(string, ...discordgo.RequestOption) (*discordgo.ThreadsList, error) {
	return &discordgo.ThreadsList{}, nil
}
func (a *mentionCaptureAPI) ChannelMessageSendComplex(ch string, data *discordgo.MessageSend, _ ...discordgo.RequestOption) (*discordgo.Message, error) {
	if ch == "priv" {
		a.rec.channelContent = data.Content
		return &discordgo.Message{ID: "card-msg", ChannelID: ch}, nil
	}
	a.rec.nodeContents = append(a.rec.nodeContents, data.Content)
	return &discordgo.Message{ID: "node-msg", ChannelID: ch}, nil
}
func (a *mentionCaptureAPI) MessageThreadStartComplex(ch, msg string, _ *discordgo.ThreadStart, _ ...discordgo.RequestOption) (*discordgo.Channel, error) {
	return &discordgo.Channel{ID: msg, ParentID: ch}, nil
}
func (a *mentionCaptureAPI) ForumThreadStartComplex(_ string, _ *discordgo.ThreadStart, data *discordgo.MessageSend, _ ...discordgo.RequestOption) (*discordgo.Channel, error) {
	a.rec.forumContent = data.Content
	return &discordgo.Channel{ID: "forum-post"}, nil
}
func (a *mentionCaptureAPI) ChannelEdit(id string, _ *discordgo.ChannelEdit, _ ...discordgo.RequestOption) (*discordgo.Channel, error) {
	return &discordgo.Channel{ID: id}, nil
}
func (a *mentionCaptureAPI) ChannelMessageEditComplex(m *discordgo.MessageEdit, _ ...discordgo.RequestOption) (*discordgo.Message, error) {
	if m.Content != nil {
		a.rec.editContent = *m.Content
	}
	return &discordgo.Message{ID: m.ID, ChannelID: m.Channel}, nil
}

func TestTaskForumFlattensMentionsAcrossOutgoingPaths(t *testing.T) {
	s, _ := discordgo.New("Bot test")
	var httpBodies []string
	s.Client = &http.Client{Transport: forumRoundTrip(func(req *http.Request) (*http.Response, error) {
		var body discordgo.MessageSend
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		httpBodies = append(httpBodies, body.Content)
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"id":"node-msg"}`)), Request: req}, nil
	})}
	_ = s.State.GuildAdd(&discordgo.Guild{
		ID:    "g1",
		Roles: []*discordgo.Role{{ID: "333", Name: "reviewers"}},
		Members: []*discordgo.Member{
			{User: &discordgo.User{ID: "444", Username: "alice", GlobalName: "Alice"}},
		},
	})
	_ = s.State.ChannelAdd(&discordgo.Channel{ID: "th1", GuildID: "g1", ParentID: "forum1", Type: discordgo.ChannelTypeGuildPublicThread})

	peer := &Platform{botID: "222", botName: "bot-b"}
	peer.botRoleIDs.Store("g1", "555")
	teamPlatforms.Store("222", peer)
	personNames.Store("bob", "666")
	t.Cleanup(func() {
		teamPlatforms.Delete("222")
		personNames.Delete("bob")
	})

	p := &Platform{session: s, botID: "111", botName: "bot-a"}
	api := &mentionCaptureAPI{}

	rawCard := "owner <@111> helper <@!222> botrole <@&555> role <@&333> member <@444> person <@666> unknown <@999>"
	wantPlain := "owner @bot-a helper @bot-b botrole @bot-b role @reviewers member @Alice person @bob unknown @999"

	post := model.TaskForumPost{Marker: "#1", Title: "#1 task", Card: rawCard, Tag: core.TaskForumTagRunning}
	if _, err := p.openTaskPost(api, model.TaskForum{ID: "forum1", GuildID: "g1"}, post); err != nil {
		t.Fatal(err)
	}
	if _, err := p.openTaskPost(api, model.TaskForum{ID: "priv", GuildID: "g1", Channel: "priv"}, post); err != nil {
		t.Fatal(err)
	}
	if err := p.updateTaskPost(api, model.TaskForum{ID: "forum1", GuildID: "g1"}, "th1", post); err != nil {
		t.Fatal(err)
	}
	if post.Card != rawCard {
		t.Fatalf("caller post.Card mutated: %q", post.Card)
	}

	for name, got := range map[string]string{
		"forum open":   api.rec.forumContent,
		"channel open": api.rec.channelContent,
		"edit":         api.rec.editContent,
	} {
		if got != wantPlain || strings.Contains(got, "<@") {
			t.Fatalf("%s = %q, want %q", name, got, wantPlain)
		}
	}

	nodeText := "handoff <@111> <@!222> <@&333> <@444> <@999>"
	wantNode := "handoff @bot-a @bot-b @reviewers @Alice @999"
	if err := p.PostTaskNode(context.Background(), "th1", nodeText); err != nil {
		t.Fatal(err)
	}
	if len(httpBodies) != 1 || httpBodies[0] != wantNode {
		t.Fatalf("PostTaskNode = %v, want [%q]", httpBodies, wantNode)
	}

	// PostTaskUserNode keeps the leading <@user> mention while flattening mentions in the body.
	httpBodies = nil
	bodyWithMention := "wait <@222> <@&333> <@999>"
	if err := p.PostTaskUserNode(context.Background(), "th1", bodyWithMention, "444"); err != nil {
		t.Fatal(err)
	}
	wantUserNode := "<@444> wait @bot-b @reviewers @999"
	if len(httpBodies) != 1 || httpBodies[0] != wantUserNode {
		t.Fatalf("PostTaskUserNode = %v, want [%q]", httpBodies, wantUserNode)
	}
}
