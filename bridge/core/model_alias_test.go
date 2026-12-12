package core

import "testing"

func TestConfiguredModelAlias(t *testing.T) {
	SetModelAliases(map[string]string{" Astra ": "gpt-6.3-astra", "empty": " "})
	t.Cleanup(func() { SetModelAliases(nil) })
	if got, ok := configuredModelAlias("ASTRA"); !ok || got != "gpt-6.3-astra" {
		t.Fatalf("astra -> %q %v", got, ok)
	}
	if _, ok := configuredModelAlias("empty"); ok {
		t.Fatal("an empty target is no alias")
	}
	if _, ok := configuredModelAlias("gpt-6.3-astra"); ok {
		t.Fatal("a full ID is not an alias")
	}
}

func TestModelNotFoundIsPermanent(t *testing.T) {
	relay := `unexpected status 503 Service Unavailable: {"error":{"code":"model_not_found","message":"分组 auto 下模型 astra 无可用渠道（distributor）"}}`
	if got := classifyError("", 503, relay); got != errClassPermanent {
		t.Fatalf("relay model_not_found 503: got %v, want permanent", got)
	}
	if got := classifyError("", 0, "The model `gpt-9` does not exist or you do not have access to it."); got != errClassPermanent {
		t.Fatalf("openai does-not-exist: got %v", got)
	}
	if got := classifyError("", 503, "503 Service Unavailable"); got != errClassTransient {
		t.Fatalf("plain 503 must stay transient, got %v", got)
	}
}
