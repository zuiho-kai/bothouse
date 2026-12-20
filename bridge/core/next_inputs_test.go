package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
