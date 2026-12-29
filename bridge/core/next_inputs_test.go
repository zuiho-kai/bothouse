package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNextInputsStayPrivateAndBoundToTheOriginalFiles(t *testing.T) {
	o := &nativeOrder{e: &Engine{dataDir: t.TempDir()}, plan: &nextPlan{}, msg: Message{
		Files: []FileAttachment{
			{FileName: "../AGENTS.md", Data: []byte("private instruction")},
			{FileName: "AGENTS.md", Data: []byte("second file")},
		},
		Images: []ImageAttachment{{FileName: "界面.png", Data: []byte("picture")}},
	}}
	inputs, err := o.captureNextInputs()
	if err != nil {
		t.Fatal(err)
	}
	o.plan.Inputs = inputs
	o.msg = Message{} // confirmation, review and revisions carry no upload
	plan, err := json.Marshal(o.plan)
	if err != nil || strings.Contains(string(plan), "private instruction") || strings.Contains(string(plan), "..") {
		t.Fatal("queue received private content or path")
	}
	for i := 0; i < 2; i++ {
		dir := t.TempDir()
		brief, err := o.stageNextInputs(dir)
		if err != nil || strings.Contains(brief, "private instruction") || strings.Contains(brief, inputs[0].Key) {
			t.Fatalf("private content in brief or missing inputs: %v", err)
		}
		for name, want := range map[string]string{"01-AGENTS.md": "private instruction", "02-AGENTS.md": "second file", "03-界面.png": "picture"} {
			path := filepath.Join(dir, "inputs", name)
			got, err := os.ReadFile(path)
			if err != nil || string(got) != want || !strings.Contains(brief, "inputs/"+name) {
				t.Fatalf("wrong or missing input %s: %v", name, err)
			}
			if err := os.Chmod(path, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("altered by author"), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.WriteFile(filepath.Join(o.e.dataDir, "next", "inputs", inputs[0].Key), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := o.stageNextInputs(t.TempDir()); err == nil {
		t.Fatal("used a changed source")
	}
}

type uploadHistoryPlatform struct{ historyPlatform }

func (*uploadHistoryPlatform) NextWorkOwner(*Message) bool { return true }
func (*uploadHistoryPlatform) NextReplyAllowed(m *Message) bool {
	return len(m.Images) == 1 && m.Images[0].FileName == "input.png"
}

func TestNextIntakeExcludesHistoryImages(t *testing.T) {
	old := backfillDownload
	backfillDownload = func(string) ([]byte, error) { return []byte("history"), nil }
	t.Cleanup(func() { backfillDownload = old })
	p := &uploadHistoryPlatform{}
	p.n = "discord"
	p.history = []ChannelHistoryMessage{{ID: "101", Time: time.Now(), Attachments: []ChannelHistoryAttachment{{FileName: "old.png", URL: "https://example.invalid/old.png", ContentType: "image/png"}}}}
	a := &receiptWorker{}
	e := NewEngine("test", a, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	e.next = offlineNext{}
	m := Message{nativeOrigin: true, Platform: p.Name(), Mentioned: true, SessionKey: "discord:room", ChannelID: "room", UserID: "me", MessageID: "102", Content: "Use this input", Images: []ImageAttachment{{FileName: "input.png", Data: []byte("own")}}}
	e.withHeardContext(p, &m, e.sessions.GetOrCreateActive(m.SessionKey), m.SessionKey)
	if len(m.Images) != 2 {
		t.Fatal("chat did not receive the history image")
	}
	in, ticket := beginNextIntake(e, p, &m, a, e.sessions, m.SessionKey)
	defer endNextIntake(e, ticket)
	if in == nil || !in.order.allowed() {
		t.Fatal("history image blocked original attachment")
	}
	if len(m.Images) != 2 {
		t.Fatal("intake changed the chat images")
	}
}

func TestNextOriginalUploadCannotBeDelivered(t *testing.T) {
	dir := t.TempDir()
	o := &nativeOrder{e: &Engine{dataDir: t.TempDir()}, msg: Message{Files: []FileAttachment{{FileName: "source.csv", Data: []byte("original")}}}}
	inputs, err := o.captureNextInputs()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "project"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"original", "edited"} {
		if err := os.WriteFile(filepath.Join(dir, "project", "output.csv"), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		_, _, singleErr := nextFile(filepath.Join(dir, "project"), "output.csv", inputs...)
		_, zipErr := nextProjectSnapshot(dir, "release.zip", `{"files":["output.csv"]}`, inputs...)
		if (singleErr == nil) != (text == "edited") || (zipErr == nil) != (text == "edited") {
			t.Errorf("delivery of %q: single=%v zip=%v", text, singleErr, zipErr)
		}
	}
}
