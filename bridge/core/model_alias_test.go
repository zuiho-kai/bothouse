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
	breaker := `unexpected status 503 Service Unavailable: 所有供应商已熔断，无可用渠道, url: http://127.0.0.1:15721/v1/responses`
	if got := classifyError("", 503, breaker); got != errClassTransient {
		t.Fatalf("CC Switch breaker open must stay transient, got %v", got)
	}
	if got := classifyError("", 503, "503 Service Unavailable"); got != errClassTransient {
		t.Fatalf("plain 503 must stay transient, got %v", got)
	}
}

func TestResolveModelAlias_CaseInsensitive(t *testing.T) {
	models := []ModelOption{{Name: "gpt-5.3-codex", Alias: "Codex"}}

	got := resolveModelAlias(models, "codex")
	if got != "gpt-5.3-codex" {
		t.Fatalf("resolveModelAlias() = %q, want %q", got, "gpt-5.3-codex")
	}
}

func TestResolveModelAlias_NoMatchFallsBackToInput(t *testing.T) {
	models := []ModelOption{{Name: "gpt-5.3-codex", Alias: "codex"}}

	got := resolveModelAlias(models, "gpt-5.4")
	if got != "gpt-5.4" {
		t.Fatalf("resolveModelAlias() = %q, want original input", got)
	}
}

func TestParseModelSwitchArgs(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
		ok   bool
	}{
		{name: "legacy syntax", args: []string{"gpt"}, want: "gpt", ok: true},
		{name: "switch syntax", args: []string{"switch", "gpt"}, want: "gpt", ok: true},
		{name: "missing switch target", args: []string{"switch"}, ok: false},
		{name: "unknown subcommand", args: []string{"list", "gpt"}, ok: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parseModelSwitchArgs(tt.args)
			if ok != tt.ok {
				t.Fatalf("parseModelSwitchArgs() ok = %v, want %v", ok, tt.ok)
			}
			if got != tt.want {
				t.Fatalf("parseModelSwitchArgs() = %q, want %q", got, tt.want)
			}
		})
	}
}
