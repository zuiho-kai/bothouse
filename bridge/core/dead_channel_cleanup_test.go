package core

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type goneWorkspacePlatform struct {
	*deletingGuild
	mu          sync.Mutex
	poolCalls   map[string]int
	goneChats   map[string]bool
	unreadyPlat bool
	platName    string
}

func (p *goneWorkspacePlatform) Name() string {
	if p.platName != "" {
		return p.platName
	}
	return p.deletingGuild.Name()
}

func (p *goneWorkspacePlatform) TeamGuildChannels(ctx context.Context, channelID string) (TeamChannel, []TeamChannel, error) {
	p.mu.Lock()
	if p.poolCalls == nil {
		p.poolCalls = map[string]int{}
	}
	p.poolCalls[channelID]++
	unready := p.unreadyPlat
	gone := p.goneChats[channelID]
	p.mu.Unlock()
	if unready {
		return TeamChannel{}, nil, fmt.Errorf("%w: gateway capabilities not known yet", ErrPlatformNotReady)
	}
	if gone {
		return TeamChannel{}, nil, fmt.Errorf("%w: %w: HTTP 404 Not Found, Unknown Channel (10003)", ErrTeamWorkspacePermanent, ErrChannelGone)
	}
	return p.deletingGuild.TeamGuildChannels(ctx, channelID)
}

func TestSweepIdleTeamWorkspacesPrunesGoneChannelAndSkipsUnreadyPlatform(t *testing.T) {
	dataDir := t.TempDir()
	sessPath := filepath.Join(dataDir, "sessions.json")

	discordPlat := &goneWorkspacePlatform{
		deletingGuild: &deletingGuild{fakeWorkspaceGuild: newWorkspaceGuild()},
		goneChats:     map[string]bool{"4040": true},
		platName:      "discord",
	}
	cloudPlat := &goneWorkspacePlatform{
		deletingGuild: &deletingGuild{fakeWorkspaceGuild: newWorkspaceGuild()},
		unreadyPlat:   true,
		platName:      "cloud_web",
	}

	e := NewEngine("lead", &stubAgent{}, []Platform{discordPlat, cloudPlat}, sessPath, LangEnglish)
	t.Cleanup(e.cancel)
	e.SetDataDir(dataDir)
	e.SetTeam(t.TempDir(), "lead", true)
	e.SetTeamWorkspaces(true)

	deadSess := e.sessions.GetOrCreateActive("discord:4040")
	deadSess.AgentSessionID = "agent-sid-preserved"
	e.sessions.GetOrCreateActive("discord:200")
	e.sessions.GetOrCreateActive("cloud_web:room-1")
	e.sessions.GetOrCreateActive("cloud_web:room-2")
	e.sessions.Save()

	var logBuf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	defer slog.SetDefault(prev)

	e.sweepIdleTeamWorkspaces(time.Now())
	e.sweepIdleTeamWorkspaces(time.Now())

	discordPlat.mu.Lock()
	goneCalls := discordPlat.poolCalls["4040"]
	discordPlat.mu.Unlock()
	if goneCalls != 1 {
		t.Fatalf("gone channel 4040 pool calls across two sweeps = %d, want 1", goneCalls)
	}

	// Verify dead channel was pruned from persisted sessions while keeping agent session ID for usage accounting.
	reloaded := NewSessionManager(sessPath)
	for _, k := range reloaded.UserKeys() {
		if chatOf(k) == "discord:4040" {
			t.Fatalf("dead channel session key %q still persisted", k)
		}
	}
	known := reloaded.KnownAgentSessionIDs()
	if _, ok := known["agent-sid-preserved"]; !ok {
		t.Fatalf("agent session ID from pruned dead channel was not preserved in past agent IDs")
	}

	// Unready cloud_web must not warn on pool unreadable and should stop after the first unready room per sweep.
	if strings.Contains(logBuf.String(), "cloud_web") {
		t.Fatalf("unready cloud_web emitted warning logs:\n%s", logBuf.String())
	}
	cloudPlat.mu.Lock()
	totalCloudCalls := cloudPlat.poolCalls["room-1"] + cloudPlat.poolCalls["room-2"]
	cloudPlat.mu.Unlock()
	if totalCloudCalls > 2 {
		t.Fatalf("unready cloud_web should abort platform scan on first ErrPlatformNotReady; total calls across 2 sweeps = %d", totalCloudCalls)
	}
}

type goneMissedPlatform struct {
	stubPlatformEngine
	mu    sync.Mutex
	calls map[string]int
}

func (p *goneMissedPlatform) MissedMessages(channelID, _ string, _ time.Time) ([]*Message, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.calls == nil {
		p.calls = map[string]int{}
	}
	p.calls[channelID]++
	return nil, fmt.Errorf("discord: missed messages: %w: HTTP 404 Unknown Channel", ErrChannelGone)
}

func TestRestartCatchUpPrunesGoneChannel(t *testing.T) {
	dataDir := t.TempDir()
	sessPath := filepath.Join(dataDir, "sessions.json")
	p := &goneMissedPlatform{stubPlatformEngine: stubPlatformEngine{n: "discord"}}
	e := NewEngine("worker", &stubAgent{}, []Platform{p}, sessPath, LangEnglish)
	t.Cleanup(func() { _ = e.Stop() })
	e.SetDataDir(dataDir)

	s := e.sessions.GetOrCreateActive("discord:9090:u1")
	s.AgentSessionID = "agent-sid-catchup"
	s.SetLastSeenMsgID("100")
	e.sessions.Save()

	e.catchUpMissed(p, nil)

	// Simulate restart loading the same persisted sessions file.
	e2 := NewEngine("worker", &stubAgent{}, []Platform{p}, sessPath, LangEnglish)
	t.Cleanup(func() { _ = e2.Stop() })
	e2.SetDataDir(dataDir)
	e2.catchUpMissed(p, nil)

	p.mu.Lock()
	calls := p.calls["9090"]
	p.mu.Unlock()
	if calls != 1 {
		t.Fatalf("gone channel 9090 missed-message calls across restart = %d, want 1", calls)
	}
	if _, ok := e2.sessions.KnownAgentSessionIDs()["agent-sid-catchup"]; !ok {
		t.Fatalf("agent session ID from pruned channel was not preserved")
	}
}

func TestTaskForumPermanentErrCoversNonTeamAndWorkspaceCategory(t *testing.T) {
	cases := []struct {
		name string
		err  error
	}{
		{"not a guild text channel", fmt.Errorf("discord: channel 1: %w", ErrNotTeamChannel)},
		{"workspace category has no task forum", fmt.Errorf("wrapped: %w", ErrTaskForumWorkspaceCategory)},
		{"channel gone", fmt.Errorf("wrapped: %w", ErrChannelGone)},
		{"delivery unrecoverable", ErrDeliveryUnrecoverable},
		{"workspace permanent", ErrTeamWorkspacePermanent},
		{"missing permission", &MissingPermissionError{Perm: PermManageChannels, Err: errors.New("50013")}},
	}
	for _, tc := range cases {
		if !taskForumPermanentErr(tc.err) {
			t.Errorf("taskForumPermanentErr(%s) = false, want true", tc.name)
		}
	}
	if taskForumPermanentErr(errors.New("temporary network error")) {
		t.Errorf("taskForumPermanentErr(transient) = true, want false")
	}
}
