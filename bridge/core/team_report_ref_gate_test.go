package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

// #1897: a held report on a task whose handoff has a 「原件」 section keeps its attachments off the
// chat channel on a text-only release and says so in the text; the same report on a task without
// one still posts them (#1888).
func TestHeldReportRefTaskWithholdsAttachments(t *testing.T) {
	for _, ref := range []bool{true, false} {
		for _, route := range []string{"pass", "timeout", "direct"} {
			t.Run(fmt.Sprintf("ref=%v/%s", ref, route), func(t *testing.T) {
				e, p, key := heldMediaFixture(t, "")
				notes := filepath.Join(t.TempDir(), "handoff.md")
				body := "# 交接\n## 用户原话\n- 照着原片做\n"
				if ref {
					body += "## 原件\n- 陈：原件=动图；我们=动图；证据=/tmp/x.png\n"
				}
				if err := os.WriteFile(notes, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
				writeTaskBoard(t, e.team.dir, team.TaskBoardFile, `{"id":1885,"what":"样片","status":"在做","chat":"discord:111","ws":"discord:222","where":"`+filepath.ToSlash(notes)+`"}`+"\n") // ToSlash: a raw Windows path's backslashes break the JSON line
				switch route {
				case "pass":
					if err := e.deliverHeldReport(key, "逐条：看了四段", false); err != nil {
						t.Fatal(err)
					}
				case "timeout":
					e.recoverPendingReports(true)
				case "direct":
					e.dropHeldReport(key, "test: direct exit instead")
					e.workspaceChatForTest = func(string) bool { return true }
					e.noteWorkspaceFiles("discord:222", []FileAttachment{{FileName: "demo-v4.mp4", MimeType: "video/mp4", Data: []byte("mp4")}})
					e.postExitHeadline(e.ctx, p, "discord:111", "111", "222", "橘", team.ExitKindReport,
						"[report] #1885 背景：样片。\n第四版做好了\n要你做的：看片。\n给你的：无\n我加的：无\n细节：无", "discord:222", 1885, "背景：样片。\n第四版做好了", e.boardItemByID(1885))
				}
				media := p.sentMedia()
				said := strings.Join(p.getSent(), "\n")
				if route == "timeout" {
					assertHeldReportException(t, e, 1885, "acceptance_timeout")
					if len(media) != 0 || said != "" {
						t.Fatalf("timeout published reference report: media=%q text=%q", media, said)
					}
					return
				}
				if ref && len(media) != 0 {
					t.Fatalf("reference task: attachments %q reached the chat channel without the judge", media)
				}
				if !ref && len(media) == 0 {
					t.Fatal("task without a reference lost its attachments")
				}
				if ref && route != "direct" && !strings.Contains(said, "还没过原件对照") {
					t.Fatalf("chat text does not say the attachments were withheld:\n%s", said)
				}
			})
		}
	}
}

// Releasing a held report remembers its result in task_forum.json in the background so it does not
// wait for a busy board pass. Engine shutdown (waitTeamBoard) must wait for that write so neither
// Stop nor test TempDir cleanup races with task_forum.json persistence.
func TestHeldReportPassWaitsForForumResultWrite(t *testing.T) {
	e, p, key := heldMediaFixture(t, "")
	e.teamExit.mu.Lock()
	boardID := strconv.Itoa(e.loadReportsLocked()[key].Board)
	e.teamExit.mu.Unlock()
	e.syncTaskForum()
	if ps := e.taskForumReadSaved().Posts[boardID]; ps == nil || ps.Thread == "" {
		t.Fatalf("expected forum post for board item %s before release, got %+v", boardID, ps)
	}
	rt := e.taskForumRT()
	rt.mu.Lock()
	locked := true
	defer func() {
		if locked {
			rt.mu.Unlock()
		}
	}()

	if err := e.deliverHeldReport(key, "verified", false); err != nil {
		t.Fatalf("deliverHeldReport blocked or failed while task forum lock was held: %v", err)
	}
	e.cancel()
	waited := make(chan struct{})
	go func() {
		waitTeamBoard(e)
		close(waited)
	}()
	select {
	case <-waited:
		t.Fatal("waitTeamBoard returned while taskForumRememberResult was still waiting to write task_forum.json")
	case <-time.After(50 * time.Millisecond):
	}
	locked = false
	rt.mu.Unlock()
	select {
	case <-waited:
	case <-time.After(2 * time.Second):
		t.Fatal("waitTeamBoard did not finish after task forum lock was released")
	}
	if got := e.taskForumReadSaved().Posts[boardID].Result; got == "" {
		t.Fatalf("expected remembered result in task_forum.json after waitTeamBoard, got empty (sent=%q)", p.getSent())
	}
}
