package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// #2407: the life page goes in as its section titles and size only; the body stays in the file.
func TestLifePageBlockTitlesOnly(t *testing.T) {
	f := filepath.Join(t.TempDir(), "days.md")
	body := "# 我的小日子\n\n## 兜里\n秘密的糖\n\n## 答应过\n" + strings.Repeat("很长的一行\n", 500)
	if err := os.WriteFile(f, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	e := &Engine{}
	e.SetLifePage(f)
	got := e.lifePageBlock()
	for _, want := range []string{lifePageHead, "小标题：兜里；答应过", "用到再读这个文件", lifePageEnd} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %q", want, got)
		}
	}
	if strings.Contains(got, "秘密的糖") || len([]rune(got)) > 300 {
		t.Fatalf("body leaked or too long (%d): %q", len([]rune(got)), got)
	}
}
