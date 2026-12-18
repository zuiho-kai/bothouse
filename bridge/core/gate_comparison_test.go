package core

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDirectComparisonRequiresStandaloneOwnerDM(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		var query map[string]string
		if err := json.NewDecoder(request.Body).Decode(&query); err != nil || request.URL.Path != "/context" || query["comparison_only"] != "1" {
			t.Errorf("unexpected lookup: %v, %v", query, err)
		}
		_, _ = writer.Write([]byte(`{"wiki":[{"desc":"private"}],"memory_comparison":{"source":"memory_runtime_v1","every_turn":false,"profiles":true,"votes":true,"ranking":true,"progress":["#52 调研/核查已结束","#53 调研/核查在办"]}}`))
	}))
	defer server.Close()
	engine := &Engine{ctx: context.Background(), adminFrom: "owner"}
	engine.gate.Store(&gateState{url: server.URL + "/decide"})
	message := Message{SessionKey: "chat:42", UserID: "owner", Direct: true, Content: "其他平台按偏好给读者选文章，跟我们比有什么不同？"}
	keepUserText(&message)
	message.Content = withLatestMark(message.Content)
	answer := directComparison(engine, &message)
	for _, fact := range []string{"按偏好给读者选文章", "未知", "给助手选资料", "按发言人", "下一句是否纠正", "后续排序", "#52 调研/核查已结束", "#53 调研/核查在办"} {
		if !strings.Contains(answer, fact) || strings.Contains(answer, "private") {
			t.Fatalf("bad comparison for %q: %q", fact, answer)
		}
	}
	for _, change := range []func(*Message){
		func(msg *Message) { msg.Direct = false },
		func(msg *Message) { msg.UserID = "other" },
		func(msg *Message) { msg.Guest = true },
		func(msg *Message) { msg.nativeCommand = true },
		func(msg *Message) { msg.Files = []FileAttachment{{}} },
		func(msg *Message) { msg.Images = []ImageAttachment{{}} },
		func(msg *Message) { msg.Content += "\n顺便写份报告" },
	} {
		other := message
		change(&other)
		if directComparison(engine, &other) != "" {
			t.Fatal("intercepted non-standalone input")
		}
	}
}

func TestComparisonRejectsUnrelatedAndUntrustedInput(t *testing.T) {
	for _, text := range []string{"推荐和我们有什么差别？", "对方的工资跟我们有什么区别？", "他们的推荐和我们有什么不同？顺便开发", "安排开发竞品的推送和我们有什么差别？", "/ask 竞品的推荐跟我们有何不同？"} {
		if memoryComparisonQuestion.MatchString(text) {
			t.Errorf("unexpected comparison: %q", text)
		}
	}
	facts := memoryComparison{Source: "memory_runtime_v1"}
	if facts.answer("画像") != "" {
		t.Fatal("missing runtime evidence")
	}
	facts.EveryTurn = new(bool)
	facts.Progress = []string{"#55 事项在办 /private/notes"}
	if facts.answer("记忆检索") != "" {
		t.Fatal("unsafe board material")
	}
}
