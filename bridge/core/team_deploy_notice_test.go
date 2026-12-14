package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core/team"
)

type deployReceiver struct {
	*exitTestPlatform
	fail bool
}

func (receiver *deployReceiver) PostDeployNote(ctx context.Context, chat, content string) (string, error) {
	if receiver.fail {
		return "", errors.New("offline")
	}
	return "message", receiver.Send(ctx, chat, content)
}

func TestDeployReportsByOriginalChat(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	engine, platform, _, _ := watchFixture(t, "", "#7 example")
	if err := engine.ClaimTeamWorkspaceTask("discord:chatB", "ws2", "workspace2", "", "#11 other", 11); err != nil {
		t.Fatal(err)
	}
	engine.i18n.SetLang(LangChinese)
	receiver := &deployReceiver{exitTestPlatform: platform, fail: true}
	engine.markPlatformUnavailable(platform)
	engine.markPlatformReady(receiver)
	old := CurrentCommit
	t.Cleanup(func() { CurrentCommit = old })
	CurrentCommit = "111111111"
	lead := filepath.Join(engine.dataDir, "collaboration", "runtime", "lead")
	if err := os.MkdirAll(lead, 0700); err != nil {
		t.Fatal(err)
	}
	const compare = `#!/bin/sh
[ "$1 $2 $3" = "deployed-changes 111111111 222222222" ] || exit 1
echo '{"7":"7777777777777777777777777777777777777777","8":"8888888888888888888888888888888888888888","9":"9999999999999999999999999999999999999999","10":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","11":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}'
`
	if err := os.WriteFile(filepath.Join(lead, "board"), []byte(compare), 0700); err != nil {
		t.Fatal(err)
	}
	var items []teamTaskBoardItem
	for id := 7; id <= 13; id++ {
		chat := "chatA"
		if id == 11 {
			chat = "chatB"
		}
		item := teamTaskBoardItem{ID: id, Short: fmt.Sprintf("任务%d", id), Bound: "generation", Chat: "discord:" + chat}
		body := fmt.Sprintf("https://github.com/zuiho-kai/bothouse/pull/%d 合入提交 %s", id, strings.Repeat(fmt.Sprintf("%x", id), 40))
		if id == 12 {
			body += " 前置 https://github.com/zuiho-kai/bothouse/pull/7 合入提交 777777777"
		}
		report := pendingReport{Board: id, HeldBound: item.Bound, Platform: "discord", Chat: chat, Headline: "已合入，未上线", Body: body}
		engine.trackDeployReport(&item, report)
		engine.trackDeployReport(&item, report)
		items = append(items, item)
	}
	writeReviewBoard(t, engine, items[:4]...)
	if err := os.Rename(filepath.Join(engine.team.dir, team.TaskBoardFile), filepath.Join(engine.team.dir, team.TaskBoardDoneFile)); err != nil {
		t.Fatal(err)
	}
	writeReviewBoard(t, engine, items[4:]...)
	engine.markDeployed()
	CurrentCommit = "none"
	engine.markDeployed()
	CurrentCommit = "222222222"
	engine.markDeployed()
	if len(platform.out) != 0 {
		t.Fatalf("unexpected delivery: %v", platform.out)
	}
	receiver.fail = false
	engine.markDeployed()
	engine.markDeployed()
	for chat, lines := range map[string]string{"discord:chatA": "#7 任务7\n#8 任务8\n#9 任务9\n#10 任务10", "discord:chatB": "#11 任务11"} {
		messages := receiver.sentTo(chat)
		if len(messages) != 1 || messages[0] != engine.i18n.Tf(MsgDeployReports, CurrentCommit, lines) {
			t.Fatalf("%s received %q", chat, messages)
		}
		t.Logf("%s received once:\n%s", chat, messages[0])
	}
	if len(readTeamTaskBoard(engine.team.dir)) != 3 || len(readTeamTaskBoardFile(engine.team.dir, team.TaskBoardDoneFile)) != 4 {
		t.Fatal("deployment changed the board")
	}
}
