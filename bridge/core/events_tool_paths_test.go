package core

import (
	"reflect"
	"testing"
)

func TestToolEventPaths(t *testing.T) {
	cases := []struct {
		name  string
		input string
		raw   map[string]any
		want  []string
	}{
		{"write tool: the path alone", "/tmp/a/b.md", nil, []string{"/tmp/a/b.md"}},
		{"patch as JSON, path after a long diff", `[{"diff":"@@ -1 +1 @@\n-a\n+b","kind":"update","path":"scripts/run.py"}]`, nil, []string{"scripts/run.py"}},
		{"raw input with the content first", "", map[string]any{"content": "x\ny", "file_path": "/w/out.html"}, []string{"/w/out.html"}},
		{"key in another case", `{"CodeContent":"...","TargetFile":"/w/x.go"}`, nil, []string{"/w/x.go"}},
		{"shell command", `cd ~/work/x && cat > /tmp/out.txt; sed -n 1,5p notes/a.md 2>/dev/null`, nil, []string{"~/work/x", "/tmp/out.txt", "/dev/null"}},
		{"nothing", "date", nil, nil},
	}
	for _, c := range cases {
		if got := toolEventPaths(c.input, c.raw); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}
