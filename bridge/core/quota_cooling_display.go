package core

import (
	"fmt"
	"time"
)

// quotaCoolingNow is the clock the cooldown reply reads, once per reply. A seam so a
// test can put the deadline a microsecond away from the same instant the decision saw;
// 仓库里同样的写法见 channelBoardHub.now（channel_board.go:206）与 handoffWatch.now
// （team_watch.go:104）。
var quotaCoolingNow = time.Now

// quotaCoolingWhen renders the cooldown deadline the way the person reading the
// chat sees it: local wall clock, the UTC offset spelled out, and nothing that
// needs a machine to decode.
//
// RFC3339 timestamps with T and numeric offsets are hard to scan in chat, and machines
// may run in different time zones, so display local wall-clock time with explicit UTC offset.
// Layout matches the repository's local time format "2006-01-02 15:04".
func quotaCoolingWhen(until time.Time) string {
	at := until.Local()
	_, offset := at.Zone()
	sign := "+"
	if offset < 0 {
		sign = "-"
		offset = -offset
	}
	return fmt.Sprintf("%s (UTC%s%02d:%02d)", at.Format("2006-01-02 15:04"), sign, offset/3600, offset%3600/60)
}

// quotaCoolingWait renders the remaining wait from an explicit pair of times, so
// callers and tests agree on "now" and one reply never mixes two clocks.
//
// 计时规则复用 timer.go 的 formatRemaining（唯一一份），这里只负责把「到点/已过点」
// 说成 0s，而不是 timer 的 "overdue"——额度提示里"大约还要 overdue"读不通。
func quotaCoolingWait(until, now time.Time) string {
	d := until.Sub(now)
	if d <= 0 {
		return "0s"
	}
	got := formatRemaining(d)
	if got == "0s" {
		return "1s" // 不足半秒不能显示还剩 0s（验收 2026-11-06 提的第二处）
	}
	return got
}
