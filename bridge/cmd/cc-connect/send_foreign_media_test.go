package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// #1152 self-test: #1148's finished video (promo channel) was posted into the test channel.
func writeForeignMediaFixture(t *testing.T, boardFile string) (dataDir, video string) {
	t.Helper()
	root := t.TempDir()
	dataDir = filepath.Join(root, "data")
	notes := filepath.Join(root, "notes")
	handoff := filepath.Join(notes, "code-art-metaphor-video-20261125.handoff.md")
	video = filepath.Join(notes, "code-art-metaphor-video-20261125", "deliver", "A版纯古琴.mp4")
	for _, d := range []string{dataDir, filepath.Dir(video)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(video, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	row := `{"id":1148,"where":"` + handoff + `","chat":"discord:1571341010225729617","ws":"discord:1575000482429014116"}` + "\n"
	if err := os.MkdirAll(filepath.Join(dataDir, "team"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "team", boardFile), []byte(row), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BOARD_DIR", "")
	t.Setenv("CC_SESSION_KEY", "")
	t.Setenv("CC_SESSION", "")
	return dataDir, video
}

func TestParseSendArgs_RefusesOtherChannelsDeliverable(t *testing.T) {
	for _, board := range []string{"board.jsonl", "board-done.jsonl"} { // at work, and closed
		t.Run(board, func(t *testing.T) {
			dataDir, video := writeForeignMediaFixture(t, board)
			link := filepath.Join(t.TempDir(), "1148_A_chunguqin.mp4") // renamed link, as the self-test did
			if err := os.Symlink(video, link); err != nil {
				t.Fatal(err)
			}
			for _, p := range []string{video, link} {
				_, _, err := parseSendArgs([]string{"--data-dir", dataDir, "-s", "discord:1562782851852800020", "--video", p, "-m", "自测"})
				if err == nil || !strings.Contains(err.Error(), "#1148") || !strings.Contains(err.Error(), "不能发到 discord:1562782851852800020") {
					t.Fatalf("send of %s to test channel: err = %v, want refusal naming #1148", p, err)
				}
			}
		})
	}
}

func TestParseSendArgs_AllowsDeliverableInItsOwnChannels(t *testing.T) {
	dataDir, video := writeForeignMediaFixture(t, "board.jsonl")
	for _, s := range []string{"discord:1571341010225729617", "discord:1575000482429014116"} {
		if _, _, err := parseSendArgs([]string{"--data-dir", dataDir, "-s", s, "--video", video, "-m", "成片"}); err != nil {
			t.Fatalf("send to %s: %v", s, err)
		}
	}
	own := filepath.Join(t.TempDir(), "test-clip.mp4")
	if err := os.WriteFile(own, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := parseSendArgs([]string{"--data-dir", dataDir, "-s", "discord:1562782851852800020", "--video", own, "-m", "自测"}); err != nil {
		t.Fatalf("own test clip to test channel: %v", err)
	}
}

func TestParseSendArgs_AllowsSameChatTaskFromItsWorkspace(t *testing.T) {
	const workspace = "discord:1576000000000000001"
	for _, c := range []struct {
		name, handoff string
		refused       bool
	}{
		{"holds a task of the same chat", `{"chat":"discord:1571341010225729617"}`, false},
		{"holds a task of another chat", `{"chat":"discord:1562782851852800020"}`, true},
		{"task of the same chat already closed", `{"chat":"discord:1571341010225729617","closed":"2026-01-02T03:04:05Z"}`, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			dataDir, video := writeForeignMediaFixture(t, "board.jsonl")
			st := `{"handoffs":{"` + workspace + `":[` + c.handoff + `]}}`
			if err := os.WriteFile(filepath.Join(dataDir, "team_workspaces.json"), []byte(st), 0o600); err != nil {
				t.Fatal(err)
			}
			_, _, err := parseSendArgs([]string{"--data-dir", dataDir, "-s", workspace, "--video", video, "-m", "x"})
			if (err != nil) != c.refused {
				t.Fatalf("err = %v, want refused = %v", err, c.refused)
			}
		})
	}
}
