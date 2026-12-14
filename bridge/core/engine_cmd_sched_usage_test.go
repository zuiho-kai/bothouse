package core

import "testing"

func TestCmdCronUsageWhenMissingID(t *testing.T) {
	store, err := NewCronStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	scheduler := NewCronScheduler(store)

	for _, locale := range []struct {
		lang   Language
		prefix string
	}{
		{LangChinese, "用法："},
		{LangTraditionalChinese, "用法："},
		{LangEnglish, "Usage: "},
		{LangJapanese, "使い方: "},
		{LangSpanish, "Uso: "},
	} {
		for _, sub := range []string{"enable", "disable", "mute", "unmute", "del"} {
			t.Run(string(locale.lang)+"/"+sub, func(t *testing.T) {
				p := &stubPlatformEngine{n: "test"}
				e := NewEngine("test", &stubAgent{}, []Platform{p}, "", locale.lang)
				e.cronScheduler = scheduler
				msg := &Message{SessionKey: "test:user1", UserID: "user1", Platform: "test", ReplyCtx: "ctx"}
				command := "/cron " + sub
				if !e.handleCommand(p, msg, command) {
					t.Fatalf("command %q was not handled", command)
				}
				sent := p.getSent()
				want := locale.prefix + command + " <id>"
				if len(sent) != 1 || sent[0] != want {
					t.Fatalf("replies = %q, want exactly %q", sent, want)
				}
			})
		}
	}
}
