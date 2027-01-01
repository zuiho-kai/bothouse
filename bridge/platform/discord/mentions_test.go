package discord

import (
	"testing"

	"github.com/bwmarrin/discordgo"
)

func TestReplaceMentions(t *testing.T) {
	alias := map[string]string{"Claude橘": "1", "橘": "1", "龙娘": "2"}
	cases := map[string]string{
		"@Claude橘 顺带一句":            "<@1> 顺带一句",
		"@橘 看看，@龙娘 也看":             "<@1> 看看，<@2> 也看",
		"邮箱 a@b.com 不动":            "邮箱 a@b.com 不动",
		"```\n@橘 in code\n``` @龙娘": "```\n@橘 in code\n``` <@2>",
		"@everyone 其他人":            "@everyone 其他人",
		"<@1> 已经是真 mention":        "<@1> 已经是真 mention",
	}
	for in, want := range cases {
		if got := replaceMentions(in, alias); got != want {
			t.Errorf("%q → %q, want %q", in, got, want)
		}
	}
}

func TestMarkSelfMention(t *testing.T) {
	cases := []struct{ in, want string }{
		// only me: strip as before so "/new" etc. still parse
		{"<@111> /new", "/new"},
		{"<@!111>", ""},
		// me plus another bot: keep a readable marker so the agent knows it was addressed too
		{"<@111> <@222>", "@橘(你) <@222>"},
		{"<@222> <@!111> 看看", "<@222> @橘(你) 看看"},
		{"@everyone <@111> 看看", "@everyone @橘(你) 看看"},
		{"<@&333> <@111>", ""}, // my role + me: still only me
	}
	for _, c := range cases {
		if got := markSelfMention(c.in, "111", "333", "橘"); got != c.want {
			t.Errorf("markSelfMention(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	if got := markSelfMention("<@111> <@222> 看看", "111", "", ""); got != "<@222> 看看" {
		t.Errorf("empty bot name fallback = %q, want %q", got, "<@222> 看看")
	}
}

func TestNameCalled(t *testing.T) {
	team := []string{"龙娘", "鲸鱼娘", "彩虹猫"}
	cases := []struct {
		text string
		want bool
	}{
		// a line opening with her name: a call
		{"橘，你看这个", true},
		{"橘 你看这个", true},
		{"橘？", true},
		{"橘", true},
		{"橘你来定", true},
		{"Claude橘：你来", true},
		{"龙娘、橘，你们看看", true},
		{"龙娘和橘 你们俩对一下", true},
		{"我算完了\n橘，你核对一下", true}, // a later line opening with her name
		// the name inside a sentence: talk about her (user 2026-10-23「我都艾特你了，他还在判断」)
		{"行了橘，别贫了", false},
		{"好的，我先等橘回复，这个你怎么看", false},
		{"收到！橘你先忙", false},
		{"那橘你呢", false},
		{"橘说得对", false},
		{"橘在忙，等她", false},
		{"跟橘的审美一样圆", false},
		{"橘子很好吃", false},
		{"```\n橘，\n```", false}, // code block
		{"龙娘，你来", false},
	}
	for _, c := range cases {
		if got := nameCalled(c.text, "Claude橘", team...); got != c.want {
			t.Errorf("nameCalled(%q) = %v, want %v", c.text, got, c.want)
		}
	}
}

func TestLinkTeamMentionsPerson(t *testing.T) {
	personNames.Store("alice_dev", "1000000000000000105")
	personNames.Store("小翟", "1000000000000000105")
	defer personNames.Delete("alice_dev")
	defer personNames.Delete("小翟")
	cases := map[string]string{
		"@alice_dev ③做完了":              "<@1000000000000000105> ③做完了",
		"请 @小翟 拍板":                    "请 <@1000000000000000105> 拍板",
		"@alice_dev8 别人":               "@alice_dev8 别人",
		"```\n@alice_dev in code\n```": "```\n@alice_dev in code\n```",
		"@陌生人 保持原样":                   "@陌生人 保持原样",
		"alice_dev 开头不带 @ 不转":          "alice_dev 开头不带 @ 不转",
	}
	for in, want := range cases {
		if got := linkTeamMentions(in, "self"); got != want {
			t.Errorf("%q → %q, want %q", in, got, want)
		}
	}
}

func TestNotePersonNames(t *testing.T) {
	defer personNames.Delete("alice")
	defer personNames.Delete("爱丽丝")
	notePersonNames(&discordgo.MessageCreate{Message: &discordgo.Message{
		Author: &discordgo.User{ID: "42", Username: "alice", GlobalName: "爱丽丝"}}})
	notePersonNames(&discordgo.MessageCreate{Message: &discordgo.Message{
		Author: &discordgo.User{ID: "7", Username: "somebot", Bot: true}}})
	for n, want := range map[string]string{"alice": "42", "爱丽丝": "42"} {
		if v, _ := personNames.Load(n); v != want {
			t.Errorf("%s → %v, want %s", n, v, want)
		}
	}
	if _, ok := personNames.Load("somebot"); ok {
		t.Error("bot recorded as a person")
	}
}

// #2099: 彩虹猫 11-27 18:36 quoted 「`@鲸鱼娘 @橘`」 in a progress note and both were woken.
func TestReplaceMentionsSkipsInlineCode(t *testing.T) {
	alias := map[string]string{"橘": "1", "鲸鱼娘": "3"}
	in := "测试原句 `@鲸鱼娘 @橘`，@橘 看一下"
	want := "测试原句 `@鲸鱼娘 @橘`，<@1> 看一下"
	if got := replaceMentions(in, alias); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestBotMentionInCodeIsNotACall(t *testing.T) {
	inCode := "例子 `<@9> 你看` 结束"
	if hasExplicitDiscordBotMention(inCode, "9", "") {
		t.Fatal("a bot's mention only in code must not wake the bot")
	}
	m := &discordgo.MessageCreate{Message: &discordgo.Message{Content: inCode, Mentions: []*discordgo.User{{ID: "9"}}}}
	if isDiscordBotMention(m, "9", "", false) {
		t.Fatal("Discord lists the code mention; it still must not count")
	}
	m.Content = inCode + " <@9> 真的叫你"
	if !isDiscordBotMention(m, "9", "", false) || !hasExplicitDiscordBotMention(m.Content, "9", "") {
		t.Fatal("a real mention beside the code example must count")
	}
}
