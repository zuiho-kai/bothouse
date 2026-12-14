package core

import "testing"

// Equivalent spellings of a dense minute field must not slip past the cron anti-spin guard.
func TestCheckAntiSpinCron_EquivalentSpellings(t *testing.T) {
	cases := []struct {
		expr    string
		blocked bool
	}{
		{"*/5 * * * *", true},
		{"* * * * *", true},
		{"0-59 * * * *", true},
		{"0-59/2 * * * *", true},
		{"*/1,*/1 * * * *", true},
		{"0,1,2,3,4,5 * * * *", true},
		{"0,5,10,15,20,25,30,35,40,45,50,55 * * * *", true},
		{"@every 1m", true},
		{"*/2 9 * * *", true},
		{"*/10 * * * *", false},
		{"0 9 * * *", false},
		{"0,30 * * * *", false},
	}
	for _, c := range cases {
		err := CheckAntiSpinCron(&CronJob{CronExpr: c.expr, Prompt: "check"})
		if (err != nil) != c.blocked {
			t.Errorf("%q: blocked=%v, want %v", c.expr, err != nil, c.blocked)
		}
	}
	if err := CheckAntiSpinCron(&CronJob{CronExpr: "* * * * *", Poll: true, Exec: "true"}); err != nil {
		t.Errorf("poll job blocked: %v", err)
	}
}
