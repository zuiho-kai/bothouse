package core

import "testing"

func TestWatchMention_CloudWebNumericIDUsesAngleBrackets(t *testing.T) {
	cases := []struct {
		plat, owner, want string
	}{
		{"cloud_web", "1574104789376172052", "<@1574104789376172052>"},
		{"cloud_web", "arjimitan", "@arjimitan"},
		{"cloud_web", "<@1574104789376172052>", "<@1574104789376172052>"},
		{"discord", "1574104789376172052", "<@1574104789376172052>"},
		{"feishu", "ou_123", `<at user_id="ou_123"></at>`},
	}
	for _, tc := range cases {
		if got := watchMention(tc.plat, tc.owner); got != tc.want {
			t.Errorf("watchMention(%q, %q) = %q, want %q", tc.plat, tc.owner, got, tc.want)
		}
	}
}
