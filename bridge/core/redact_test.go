package core

import (
	"strings"
	"testing"
)

func TestRedactArgs_FlagValue(t *testing.T) {
	args := []string{"--api-key", "sk-secret-123", "--verbose"}
	out := RedactArgs(args)

	if out[1] != "***" {
		t.Errorf("expected redacted, got %q", out[1])
	}
	if out[2] != "--verbose" {
		t.Errorf("non-sensitive arg modified: %q", out[2])
	}
}

func TestRedactArgs_EqualFormat(t *testing.T) {
	args := []string{"--api-key=sk-secret-123", "--verbose"}
	out := RedactArgs(args)

	if !strings.HasPrefix(out[0], "--api-key=") || !strings.HasSuffix(out[0], "***") {
		t.Errorf("expected --api-key=***, got %q", out[0])
	}
}

func TestRedactArgs_MultipleFlags(t *testing.T) {
	args := []string{"--token", "tok-123", "--secret", "s3cr3t", "--model", "gpt-4"}
	out := RedactArgs(args)

	if out[1] != "***" {
		t.Errorf("--token value not redacted: %q", out[1])
	}
	if out[3] != "***" {
		t.Errorf("--secret value not redacted: %q", out[3])
	}
	if out[5] != "gpt-4" {
		t.Errorf("--model value should not be redacted: %q", out[5])
	}
}

func TestRedactArgs_NoModifyOriginal(t *testing.T) {
	args := []string{"--api-key", "sk-secret"}
	_ = RedactArgs(args)
	if args[1] != "sk-secret" {
		t.Error("original args should not be modified")
	}
}

func TestRedactArgs_ShortFlag(t *testing.T) {
	args := []string{"-k", "my-key"}
	out := RedactArgs(args)
	if out[1] != "***" {
		t.Errorf("-k value not redacted: %q", out[1])
	}
}

func TestRedactArgs_Empty(t *testing.T) {
	out := RedactArgs(nil)
	if len(out) != 0 {
		t.Errorf("expected empty, got %v", out)
	}
}

func TestRedactDiagnosticSecrets_Variants(t *testing.T) {
	redacted := []struct {
		name, in, leak string
	}{
		{"backtick-token-value", "token=`demoVal12345`", "demoVal12345"},
		{"backtick-key-assignment", "`OPENAI_API_KEY` = demoVal12345", "demoVal12345"},
		{"backtick-bearer", "Bearer `demoBearer123`", "demoBearer123"},
		{"backtick-authorization", "Authorization: `Bearer demoBearer123`", "demoBearer123"},
		{"suffixed-secret-key", "secret_key=demoVal12345", "demoVal12345"},
		{"camelcase-secret-key", "secretKey: demoVal12345", "demoVal12345"},
		{"suffixed-token-prod", "token_prod=demoVal12345", "demoVal12345"},
		{"suffixed-api-key-v2", `api_key_v2: "demoVal12345"`, "demoVal12345"},
		{"private-key", "private_key=demoVal12345", "demoVal12345"},
		{"passphrase", "passphrase=demoVal12345", "demoVal12345"},
		{"token-expired-suffix-value", "token: expired.demoVal123", "demoVal123"},
		{"chinese-period-after-secret", "发现 token=demoVal12345。", "demoVal12345"},
	}
	for _, tc := range redacted {
		t.Run("redact/"+tc.name, func(t *testing.T) {
			got := RedactDiagnosticSecrets(tc.in)
			if strings.Contains(got, tc.leak) || got == tc.in {
				t.Fatalf("credential not masked: in=%q got=%q", tc.in, got)
			}
		})
	}

	unchanged := []struct {
		name, in string
	}{
		{"token-expired", "token: expired"},
		{"token-invalid", "token: invalid"},
		{"token-missing", "token: missing"},
		{"token-expired-chinese-period", "已处理 token: expired。"},
		{"token-expired-ascii-period", "Handled token: expired."},
		{"token-invalid-chinese-comma", "排查 token: invalid，重试恢复"},
		{"non-secret-tokenizer", "tokenizer=v2"},
		{"non-secret-secretary", "secretary=alice"},
	}
	for _, tc := range unchanged {
		t.Run("keep/"+tc.name, func(t *testing.T) {
			if got := RedactDiagnosticSecrets(tc.in); got != tc.in {
				t.Fatalf("benign diagnostic altered: in=%q got=%q", tc.in, got)
			}
		})
	}
}
