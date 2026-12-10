package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSecretStore_PutUndoResolve(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", SecretStoreFile)
	if s, err := LoadSecretStore(path); err != nil || len(s) != 0 {
		t.Fatalf("missing store = %v %v", s, err)
	}
	if _, err := PutSecret(path, "a", SecretEntry{Value: "one"}); err != nil {
		t.Fatal(err)
	}
	undo, err := PutSecret(path, "a", SecretEntry{Value: "two"})
	if err != nil {
		t.Fatal(err)
	}
	undoNew, err := PutSecret(path, "b", SecretEntry{Value: "bee"})
	if err != nil {
		t.Fatal(err)
	}
	s, _ := LoadSecretStore(path)
	if s["a"].Value != "two" || s["b"].Value != "bee" {
		t.Fatalf("store = %v", s)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", fi.Mode())
	}
	if err := undoNew(); err != nil {
		t.Fatal(err)
	}
	if err := undo(); err != nil {
		t.Fatal(err)
	}
	s, _ = LoadSecretStore(path)
	if s["a"].Value != "one" || len(s) != 1 {
		t.Fatalf("after undo = %v", s)
	}
	out, missing := ResolveSecretRefs("x=${secret:a};y=${secret:gone};z=${HOME}", s)
	if out != "x=one;y=;z=${HOME}" || len(missing) != 1 || missing[0] != "gone" {
		t.Fatalf("resolve = %q %v", out, missing)
	}
	if got := SecretNames(map[string]SecretEntry{"z": {}, "a": {}}); got[0] != "a" || got[1] != "z" {
		t.Fatalf("names = %v", got)
	}
}

func TestSecretStore_NameRules(t *testing.T) {
	for _, ok := range []string{"feishu_app_secret", "A1", "x.y-z"} {
		if err := ValidSecretName(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "-x", "a b", "admin-token", "ssh-vps", "a/b"} {
		if ValidSecretName(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if _, err := PutSecret(filepath.Join(t.TempDir(), SecretStoreFile), "ssh-x", SecretEntry{}); err == nil {
		t.Error("PutSecret took a reserved name")
	}
}
