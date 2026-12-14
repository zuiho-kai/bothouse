package cloudweb

import "testing"

func TestMentionAliases_MatchesBareNumericMentionID(t *testing.T) {
	members := []hubMember{
		{ID: "arjimitan", Name: "Ar基米", MentionID: "1574104789376172052"},
		{ID: "jimitan", Name: "基米碳", MentionID: "1573744480320884786"},
	}
	for _, text := range []string{
		"<@1574104789376172052> 到了检查时间还没交回",
		"@1574104789376172052 到了检查时间还没交回",
	} {
		got := mentionedIDs(text, members)
		if !got["arjimitan"] || len(got) != 1 {
			t.Fatalf("mentionedIDs(%q) = %v, want only arjimitan", text, got)
		}
	}
}
