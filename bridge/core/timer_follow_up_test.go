package core

import (
	"runtime"
	"strings"
	"testing"
)

func TestFollowUpTimerDelivery(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("later-fire uses a POSIX shell")
	}
	engine := newTestEngine()
	engine.i18n.SetLang(LangAuto)
	for _, test := range []struct {
		name    string
		command string
		want    string
	}{
		{"scheduled", "exit 0", ""},
		{"legacy", "echo 'Error: anti-spin guard: private details' >&2; exit 0", "排得太密"},
		{"limited", "exit 75", "排得太密"},
		{"failure", "echo 'private details' >&2; exit 1", "检查提醒"},
	} {
		t.Run(test.name, func(t *testing.T) {
			platform := &stubPlatformEngine{n: "test"}
			job := &TimerJob{Description: "到点回来看 #42 private details", Exec: "helper=/internal/later-fire; " + test.command}
			err := engine.executeTimerShell(platform, "chat", job)
			sent := platform.getSent()
			if test.want == "" {
				if err != nil || len(sent) != 0 {
					t.Fatalf("scheduled: err=%v sent=%q", err, sent)
				}
				return
			}
			if err == nil || len(sent) != 1 || !strings.Contains(sent[0], "#42") || !strings.Contains(sent[0], test.want) {
				t.Fatalf("failed follow-up: err=%v sent=%q", err, sent)
			}
			for _, forbidden := range []string{"✅", "private", "later-fire", "anti-spin", "exit code"} {
				if strings.Contains(sent[0], forbidden) {
					t.Fatalf("unexpected output: %q", sent[0])
				}
			}
		})
	}
}
