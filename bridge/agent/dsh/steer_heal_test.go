package dsh

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A stock dsh-acp (the hunks' context of dsh/runtime-patches/dsh-acp-steer.patch) gets all three
// edits; a second run changes nothing; an unknown version is left alone.
func TestApplySteerEdits(t *testing.T) {
	stock := "\tasync prompt(params, imageEnabled, requestSignal) {\n" +
		"\t\tthis.assertActive();\n\t\tif (this.inflight !== void 0) throw invalidParams$1(\"a prompt is already in flight for this session\");\n" +
		"\t}\n\t/** Cancel the active prompt, or autonomous work when no ACP prompt exists. */\n\tcancel() {\n\t}\n" +
		"\t\t\t\t\t\tresume: {}\n\t\t\t\t\t}\n\t\t\t\t},\n\t\t\t\tauthMethods: []\n"
	out, ok := applySteerEdits(stock)
	if !ok {
		t.Fatal("stock dsh-acp not patched")
	}
	for _, want := range []string{"return this.steerPrompt(", "async steerPrompt(", "_meta: { \"dsh/steer\": true }", "\tcancel() {"} {
		if !strings.Contains(out, want) {
			t.Fatalf("patched file lacks %q", want)
		}
	}
	if strings.Index(out, "async steerPrompt(") > strings.Index(out, "\tcancel() {") {
		t.Fatal("steerPrompt must go before cancel()")
	}
	if _, ok := applySteerEdits("const x = 1;\n"); ok {
		t.Fatal("unknown version must not be patched")
	}
}

// #882: a dsh-acp patched by an earlier bridge keeps the 0.2.1-only route call; the next session
// start rewrites that one call and leaves the rest of the file alone.
func TestHealSteerRewritesOldAdmission(t *testing.T) {
	pkg := filepath.Join(t.TempDir(), "lib", "node_modules", "@deepseek-ai", "dsh")
	js := filepath.Join(pkg, "node_modules", "@deepseek-ai", "dsh-acp", "lib", "index.js")
	if err := os.MkdirAll(filepath.Dir(js), 0o755); err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(pkg, "lib"), 0o755)
	os.WriteFile(filepath.Join(pkg, "package.json"), []byte(`{"name": "@deepseek-ai/dsh"}`), 0o644)
	os.WriteFile(filepath.Join(pkg, "lib", "bin.js"), nil, 0o644)
	stockCall := "const content = await admitAcpPrompt(this.ctx, promptSelection, params.prompt, imageEnabled, admissionController.signal);\n"
	old := "_meta: { \"dsh/steer\": true }\n" + stockCall + "\t\t\tconst content = await " + steerAdmitOld + ";\n"
	os.WriteFile(js, []byte(old), 0o644)
	os.WriteFile(filepath.Join(filepath.Dir(js), "..", "package.json"), []byte(`{"name":"@deepseek-ai/dsh-acp","version":"0.2.2"}`), 0o644)
	healSteer("/usr/local/bin/node", []string{filepath.Join(pkg, "lib", "bin.js"), "--profile", "acp"})
	b, _ := os.ReadFile(js)
	if strings.Contains(string(b), steerAdmitOld) || !strings.Contains(string(b), steerAdmit) {
		t.Fatalf("old admission call not rewritten:\n%s", b)
	}
	if !strings.Contains(string(b), stockCall) {
		t.Fatal("the stock prompt's own admission call must stay as it is")
	}
	// a fresh patch writes the same call
	if out, ok := applySteerEdits("\t\tthis.assertActive();\n\t\tif (this.inflight !== void 0) throw invalidParams$1(\"a prompt is already in flight for this session\");\n" +
		"\t/** Cancel the active prompt, or autonomous work when no ACP prompt exists. */\n\tcancel() {\n\t}\n" +
		"\t\t\t\t\t\tresume: {}\n\t\t\t\t\t}\n\t\t\t\t},\n\t\t\t\tauthMethods: []\n"); !ok || !strings.Contains(out, steerAdmit) || strings.Contains(out, steerAdmitOld) {
		t.Fatal("a fresh patch must use the version-independent admission call")
	}
}

// healSteer finds dsh-acp from `node <pkg>/lib/bin.js` and writes the patch back with a backup.
func TestHealSteerFromNodeArgs(t *testing.T) {
	src := os.Getenv("DSH_ACP_STOCK") // optional: a real stock index.js to check against
	if src == "" {
		t.Skip("DSH_ACP_STOCK not set")
	}
	stock, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	pkg := filepath.Join(t.TempDir(), "lib", "node_modules", "@deepseek-ai", "dsh")
	js := filepath.Join(pkg, "node_modules", "@deepseek-ai", "dsh-acp", "lib", "index.js")
	if err := os.MkdirAll(filepath.Dir(js), 0o755); err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(pkg, "lib"), 0o755)
	os.WriteFile(filepath.Join(pkg, "package.json"), []byte(`{"name": "@deepseek-ai/dsh"}`), 0o644)
	os.WriteFile(filepath.Join(pkg, "lib", "bin.js"), nil, 0o644)
	os.WriteFile(js, stock, 0o644)
	metadata, err := os.ReadFile(filepath.Join(filepath.Dir(src), "..", "package.json"))
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(filepath.Dir(js), "..", "package.json"), metadata, 0o644)
	healSteer("/usr/local/bin/node", []string{filepath.Join(pkg, "lib", "bin.js"), "--profile", "acp"})
	b, _ := os.ReadFile(js)
	if want := os.Getenv("DSH_ACP_WANT"); want != "" {
		w, _ := os.ReadFile(want)
		if string(w) != string(b) {
			t.Fatal("healed file differs from `patch` output")
		}
	}
	if !strings.Contains(string(b), steerHealMarker) {
		t.Fatal("not healed")
	}
	if _, err := os.Stat(js + ".bak-presteer"); err != nil {
		t.Fatal("no backup")
	}
}

func TestDshPackageDirFromWindowsNPMShim(t *testing.T) {
	root := t.TempDir()
	shim := filepath.Join(root, "dsh.cmd")
	pkg := filepath.Join(root, "node_modules", "@deepseek-ai", "dsh")
	js := filepath.Join(pkg, "node_modules", "@deepseek-ai", "dsh-acp", "lib", "index.js")
	if err := os.MkdirAll(filepath.Dir(js), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, "package.json"), []byte(`{"name": "@deepseek-ai/dsh"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shim, []byte("@echo off\r\n\"%dp0%\\node_modules\\@deepseek-ai\\dsh\\lib\\bin.js\" %*\r\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	stock := "\tasync prompt(params, imageEnabled, requestSignal) {\n" +
		"\t\tthis.assertActive();\n\t\tif (this.inflight !== void 0) throw invalidParams$1(\"a prompt is already in flight for this session\");\n" +
		"\t}\n\t/** Cancel the active prompt, or autonomous work when no ACP prompt exists. */\n\tcancel() {\n\t}\n" +
		"\t\t\t\t\t\tresume: {}\n\t\t\t\t\t}\n\t\t\t\t},\n\t\t\t\tauthMethods: []\n"
	if err := os.WriteFile(js, []byte(stock), 0o644); err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(pkg)
	if err != nil {
		t.Fatal(err)
	}
	if got := dshPackageDir(shim, nil); got != want {
		t.Fatalf("dshPackageDir(%q) = %q, want %q", shim, got, want)
	}
	os.WriteFile(filepath.Join(filepath.Dir(js), "..", "package.json"), []byte(`{"name":"@deepseek-ai/dsh-acp","version":"0.2.1"}`), 0o644)
	healSteer(shim, nil)
	healed, err := os.ReadFile(js)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(healed), steerHealMarker) {
		t.Fatal("healSteer did not patch dsh-acp reached through the Windows npm shim")
	}
}
