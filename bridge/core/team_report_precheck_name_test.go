package core

import "testing"

// #2522: restart.md.before is not restart.md, and a blocker line quoted by the program names no product.
func TestMissingReportProductsWholeName(t *testing.T) {
	none := func(string) bool { return false }
	body := "备份 /tmp/a/restart.md.before\n- 卡点「x」—— 原因：/tmp/a/gone.md 没了\n成品 /tmp/a/real.md。"
	if got := missingReportProducts(body, none); len(got) != 1 || got[0] != "/tmp/a/real.md" {
		t.Fatalf("got %q", got)
	}
}
