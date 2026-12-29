package core

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestNextProjectReviewRequiresProjectAndArchive(t *testing.T) {
	step := nextStep{Role: "review", digest: "abc", file: "bundle.zip"}
	good, code := true, 0
	event := Event{ToolName: "Bash", ToolSuccess: &good, ToolExitCode: &code, ToolInput: "ls bundle.zip", ToolResult: `{"sha256":"abc","observed":"listed archive"}`}
	step.checked(event)
	if step.Checks != 0 {
		t.Fatal("review credited a command without the project")
	}
	event.ToolInput = "python3 project/main.py"
	step.checked(event)
	if !step.inspected || step.Checks != 0 {
		t.Fatal("running only project may inform correction but cannot certify the archive")
	}
	event.ToolInput += " && shasum bundle.zip"
	step.checked(event)
	if step.Checks != 1 {
		t.Fatal("missing review of project and archive")
	}
}

func TestNextProjectShipsOnlyReviewedOutputs(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "author")
	for name, content := range map[string]string{
		"project/main.py":      "from lib.audit import run\nrun()\n",
		"project/lib/audit.py": "def run(): pass\n",
		"project/draft.py":     "unused",
		"project/.env":         "private",
		"inputs/source.py":     "private",
		"bundle.zip":           "untrusted",
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	capture := func(reply string) (string, []byte) {
		t.Helper()
		review, err := nextProjectSnapshot(dir, "bundle.zip", reply)
		if err != nil {
			t.Fatal(err)
		}
		data, _, err := nextFile(review, "bundle.zip")
		if err != nil {
			t.Fatal(err)
		}
		return review, data
	}
	review, data := capture(`{"files":["main.py","lib/audit.py"]}`)
	_, repeat := capture(`{"files":["lib/audit.py","main.py"]}`)
	if !bytes.Equal(data, repeat) {
		t.Fatal("manifest reordering defeats repair loop")
	}
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	if len(r.File) != 2 || r.File[0].Name != "lib/audit.py" || r.File[1].Name != "main.py" {
		t.Fatal("wrong shipment")
	}
	for _, file := range r.File {
		f, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		expected, err := os.ReadFile(filepath.Join(review, "project", file.Name))
		if err != nil || !bytes.Equal(got, expected) {
			t.Fatalf("review differs from ZIP at %q", file.Name)
		}
	}
	if _, err := os.Stat(filepath.Join(review, "project", "draft.py")); !os.IsNotExist(err) {
		t.Fatal("unshipped code visible to reviewer")
	}
	for _, name := range []string{"../inputs/source.py", ".env", "lib/../main.py", "/tmp/x", "missing", "lib"} {
		if _, err := nextProjectSnapshot(dir, "bundle.zip", `{"files":["`+name+`"]}`); err == nil {
			t.Fatalf("accepted %q", name)
		}
	}
	if err := os.Link(filepath.Join(dir, "inputs", "source.py"), filepath.Join(dir, "project", "linked.py")); err != nil {
		t.Fatal(err)
	}
	if _, err := nextProjectSnapshot(dir, "bundle.zip", `{"files":["linked.py"]}`); err == nil {
		t.Fatal("hard link to input")
	}
	if err := os.Symlink("../inputs", filepath.Join(dir, "project", "linked")); err != nil {
		t.Skip(err)
	}
	if _, err := nextProjectSnapshot(dir, "bundle.zip", `{"files":["linked/source.py"]}`); err == nil {
		t.Fatal("symlink to inputs")
	}
}

func TestNextProjectRevisionDraft(t *testing.T) {
	old, dir := t.TempDir(), t.TempDir()
	for _, name := range []string{"project/lib/tool.py", "project/.env", "project/.cache/view", "inputs/source.py", "private"} {
		path := filepath.Join(old, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(filepath.Join(old, "private"), filepath.Join(old, "project", "linked.py")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../inputs", filepath.Join(old, "project", "borrowed")); err != nil {
		t.Skip(err)
	}
	if !copyNextDraft(old, dir) {
		t.Fatal("revision discarded the author's project")
	}
	want := "project/lib/tool.py"
	got, err := os.ReadFile(filepath.Join(dir, "draft", want))
	if err != nil || string(got) != want {
		t.Fatalf("lost editable draft: %v", err)
	}
	for _, path := range []string{"project", "draft/.env", "draft/project/.env", "draft/project/.cache", "draft/project/linked.py", "draft/project/borrowed", "draft/inputs", "draft/private"} {
		if _, err := os.Lstat(filepath.Join(dir, path)); !os.IsNotExist(err) {
			t.Fatalf("unexpected prior file %q", path)
		}
	}
	if _, err := nextProjectSnapshot(dir, "bundle.zip", `{"files":["lib/tool.py"]}`); err == nil {
		t.Fatal("prior output auto-shipped")
	}
}
