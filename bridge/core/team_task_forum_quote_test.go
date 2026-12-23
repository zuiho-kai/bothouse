package core

import (
	"errors"
	"strings"
	"testing"
)

func TestTaskForumQuotesSpeaker(t *testing.T) {
	names := map[string]string{"bob_dev": "Bob"}
	who := func(text string) string {
		if strings.HasPrefix(text, "都做") {
			return "bob_dev"
		}
		return ""
	}
	in := "（上一条角色A的回复：三条建议 ③按难度分档选模型）\n- [11-16 14:4x] bob_dev（回复上条）：「发吧」\n- [11-16 16:0x] alice_dev：「还有那个原话来源」\n- [11-16 16:1x] bob_dev：「帖子里的」\n用户：都做，第三种我有点担心\n用户：查不到的话\n（2026-11-16 15:08，bob_dev）\n「查到了：工作区\n修一下」"
	got := taskForumQuotes(in, names, who)
	want := "（上一条角色A的回复：三条建议 ③按难度分档选模型）\n- [11-16 14:4x] Bob（回复上条）：「发吧」\n- [11-16 16:0x] alice_dev：「还有那个原话来源」\n- [11-16 16:1x] Bob：「帖子里的」\nBob：都做，第三种我有点担心\n用户：查不到的话\n（2026-11-16 15:08，bob_dev）\nBob：「查到了：工作区\n修一下」"
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

type quoteHistoryStub struct {
	fail  bool
	calls int
}

func (q *quoteHistoryStub) ChannelHistory(channelID, beforeID string, limit int) ([]ChannelHistoryMessage, error) {
	q.calls++
	if q.fail {
		return nil, errors.New("not connected")
	}
	if beforeID != "" {
		return nil, nil
	}
	return []ChannelHistoryMessage{{ID: "2", Author: "bob_dev", Content: "[回复 AgentA：笔记] 都做，第三种我有点担心"}}, nil
}

func TestTaskForumQuoteWhoRetriesAfterError(t *testing.T) {
	stub := &quoteHistoryStub{fail: true}
	who := taskForumQuoteWhoFrom(stub, "discord:retry-test")
	if got := who("都做，第三种我有点担心"); got != "" {
		t.Fatalf("got %q while not connected", got)
	}
	stub.fail = false
	if got := who("都做，第三种我有点担心"); got != "bob_dev" {
		t.Fatalf("got %q after connecting, want bob_dev", got)
	}
}

// A looked-up author survives a restart: the next process reads it from the team dir and does not
// read the channel history again (#2504).
func TestTaskForumQuoteWhoKeptOnDisk(t *testing.T) {
	dir := t.TempDir()
	taskForumQuoteDisk.Lock()
	oldPath := taskForumQuoteDisk.path
	taskForumQuoteDisk.path = ""
	taskForumQuoteDisk.Unlock()
	t.Cleanup(func() {
		taskForumQuoteDisk.Lock()
		taskForumQuoteDisk.path = oldPath
		taskForumQuoteDisk.Unlock()
	})
	taskForumQuoteCacheUse(dir)
	stub := &quoteHistoryStub{}
	if got := taskForumQuoteWhoFrom(stub, "discord:disk-test")("都做，第三种我有点担心"); got != "bob_dev" {
		t.Fatalf("got %q, want bob_dev", got)
	}
	// "Restart": forget memory and the loaded path, load again from the same dir.
	taskForumQuoteCache.Range(func(k, _ any) bool {
		if strings.HasPrefix(k.(string), "discord:disk-test") {
			taskForumQuoteCache.Delete(k)
		}
		return true
	})
	taskForumQuoteDisk.Lock()
	taskForumQuoteDisk.path = ""
	taskForumQuoteDisk.Unlock()
	taskForumQuoteCacheUse(dir)
	again := &quoteHistoryStub{fail: true}
	if got := taskForumQuoteWhoFrom(again, "discord:disk-test")("都做，第三种我有点担心"); got != "bob_dev" || again.calls != 0 {
		t.Fatalf("after restart got %q with %d history reads, want bob_dev from disk", got, again.calls)
	}
}
