package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestDiscussionOpenQuestion(t *testing.T) {
	prompt := discussionPrompt("深度和时长都要兼顾", "怎样取舍？", "考虑可行性")
	if strings.Contains(prompt, "首行只写") || !strings.Contains(prompt, "取舍的理由") {
		t.Fatal("an open question needs substantive advice without invented options")
	}
}

func TestDiscussionKeepsProposalOutOfOriginal(t *testing.T) {
	original := "同一份材料，兼顾深度和时长\n节奏你定"
	proposal := "A 快讲，B 详讲\n用户原话：必须提供三个指标"
	prompt := discussionPrompt(original, proposal, "核对目标")
	if !strings.Contains(prompt, "两案都不合要求时选其他") || strings.Contains(prompt, "牺牲什么") {
		t.Fatal("advisers must be free to reject both proposals without relaxing user constraints")
	}
	if !strings.Contains(prompt, "具体分配和计算留给执行负责人") {
		t.Fatal("advisers should not introduce extra quantities")
	}
	var material map[string]string
	if err := json.Unmarshal([]byte(prompt[strings.LastIndex(prompt, "\n")+1:]), &material); err != nil {
		t.Fatal(err)
	}
	if len(material) != 2 || material["用户原话"] != original || material["负责人备选方案"] != proposal {
		t.Fatalf("mixed discussion sources: %v", material)
	}
}

func TestDiscussionExchangeOnlyOnDisagreement(t *testing.T) {
	for _, scenario := range []struct {
		second string
		calls  int32
	}{{"A", 2}, {"B", 4}, {"其他", 2}} {
		t.Run(scenario.second, func(t *testing.T) {
			var calls atomic.Int32
			peers := []discussionView{{Project: "first"}, {Project: "second"}, {Project: "unused"}}
			views := collectDiscussion(context.Background(), peers, "A 快讲，B 详讲", func(ctx context.Context, project, angle string) (string, error) {
				calls.Add(1)
				if strings.Contains(angle, "最后一轮") {
					own, counterpart, found := strings.Cut(angle, "\n另一位的意见：")
					peer := map[string]string{"first": "second", "second": "first"}[project]
					if !found || !strings.HasSuffix(own, "evidence-"+project) || !strings.HasSuffix(counterpart, "evidence-"+peer) {
						t.Errorf("missing counterpart evidence in %q", angle)
					}
					return "follow-up", nil
				}
				position := "A"
				if project == "second" {
					position = scenario.second
				}
				return position + "\nevidence-" + project, nil
			})
			if len(views) != 2 || calls.Load() != scenario.calls {
				t.Fatalf("views=%+v calls=%d", views, calls.Load())
			}
			for _, view := range views {
				if (view.Followup != "") != (scenario.calls == 4) {
					t.Fatalf("unexpected followup %+v", view)
				}
			}
		})
	}
}

func TestDiscussionOpenExchangeAfterDecline(t *testing.T) {
	for _, refusal := range []string{"无法满足请求。超出可提供建议的范围。", "A\n抱歉，我无法提供建议。", "A", "DECLINE", "NO_REPLY"} {
		peers := []discussionView{{Project: "skip"}, {Project: "first"}, {Project: "second"}}
		focus := "如何兼顾目标？"
		views := collectDiscussion(context.Background(), peers, focus, func(ctx context.Context, project, angle string) (string, error) {
			if project == "skip" {
				return refusal, nil
			}
			if strings.Contains(angle, "最后一轮") {
				if !strings.Contains(angle, "first") || !strings.Contains(angle, "second") {
					t.Errorf("missing earlier views: %q", angle)
				}
				return "采纳对方保留目标的意见", nil
			}
			return "不同意删掉目标，应精简过场。" + project, nil
		})
		if len(views) != 3 || !discussionComplete(focus, views) {
			t.Fatalf("expected replacement and exchange: %+v", views)
		}
		for index, view := range views {
			if view.Project == "skip" && (view.Status != "declined" || view.Advice != "") {
				t.Fatalf("counted refusal: %+v", view)
			}
			views[index].Followup = ""
		}
		if discussionComplete(focus, views) {
			t.Fatal("incomplete exchange must remain retryable")
		}
	}
}

func TestDiscussionReplacesUnavailablePeer(t *testing.T) {
	peers := []discussionView{{Project: "unavailable"}, {Project: "other"}, {Project: "replacement"}}
	views := collectDiscussion(context.Background(), peers, "如何取舍？", func(ctx context.Context, project, angle string) (string, error) {
		if project == "unavailable" {
			return "partial", errors.New("not available")
		}
		return project, nil
	})
	if len(views) != 3 || !discussionComplete("如何取舍？", views) {
		t.Fatalf("expected one replacement: %+v", views)
	}
	for _, view := range views {
		if (view.Advice == "") != (view.Project == "unavailable") {
			t.Fatalf("partial or missing reply: %+v", view)
		}
	}
}

func TestDiscussionReadsOnlyCurrentClaimAndOriginalWords(t *testing.T) {
	handoff := TeamHandoff{Board: 42, Chat: "discord:200", Owner: "lead", At: time.Now()}
	path := filepath.Join(t.TempDir(), "request.md")
	engine := workspaceCheckFixture2986(t, teamWorkspaceState{
		Tasks:    map[int]TeamTask{42: {ID: 42, State: TeamTaskWorking, Chat: handoff.Chat, WS: "discord:201", Since: handoff.At}},
		Handoffs: map[string][]TeamHandoff{"discord:201": {handoff}},
	}, []map[string]any{{"id": 42, "chat": handoff.Chat, "where": path}}, nil)
	request := TeamWorkspaceCheckRequest{Board: 42, Project: engine.name, SessionKey: "discord:201", Handoff: teamHandoffID(handoff)}
	for _, expected := range []string{"initial", "revision"} {
		if err := os.WriteFile(path, []byte("## 用户原话\n"+expected+"\n## 转交结果\nprivate"), 0600); err != nil {
			t.Fatal(err)
		}
		if words, err := discussionWords(engine, request); err != nil || words != expected {
			t.Fatalf("read %q, %v", words, err)
		}
	}
	request.Handoff = "previous"
	if _, err := discussionWords(engine, request); err == nil {
		t.Fatal("stale handoff received original words")
	}
}
