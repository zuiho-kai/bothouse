package core

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// A task done after a reference (copy a clip, an article's form, a UI, a picture, a reference
// implementation) carries a 「## 原件」 section in its handoff: what the original is made of, what
// we use, and the evidence (#1897). Its deliverable reaches the user only after a judge who did
// not read the handoff compared it with the original side by side (the lead's th ok with the
// attachments). So the bridge does not post the attachments of such a report itself — not on a
// text-only release (th ok without files). The unchecked post after leadAcceptTimeout does post them,
// marked as not judged yet (#1951, user 11-24 「每次成品你也可以给我发看看什么成分……我说我都不知道
// 你干什么样了」): nobody judged in time, so the user sees the product rather than nothing.
// User 11-23 「根因……你就要思考为什么会这样，怎么规避」「别的场景也是一样」: four versions of a
// copied clip went to the user as attachments of a released or timed-out report, never judged
// against the original.

// refSectionRe is the 「原件」 heading the handoff check requires for a reference task.
var refSectionRe = regexp.MustCompile(`(?m)^#{1,4}[ \t]*原件`)

// refWithheldNote is told in the chat channel when a reference task's attachments were withheld.
const refWithheldNote = "（这件是照原件做的：成品 %d 个还没过原件对照，先不贴；主角色对照原件判过后再发）"

// refUncheckedNote goes with a reference task's attachments posted at timeout, unjudged (#1951).
const refUncheckedNote = "（这件是照原件做的：成品 %d 个验收人还没判，也还没过原件对照，先贴给你看看）"

// refGated: item's handoff notes carry a 「原件」 section.
func refGated(item *teamTaskBoardItem) bool {
	if item == nil {
		return false
	}
	path := strings.TrimSpace(item.Where)
	if path == "" || strings.Contains(path, "://") {
		return false
	}
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		path = filepath.Join(home, path[2:])
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return refSectionRe.Match(b)
}

// refLeadPrompt tells the lead how a reference task's deliverable goes out.
func refLeadPrompt(hid int) string {
	return fmt.Sprintf("\n这件活的交接有「原件」节（照参考做的活）：附件不会随文字放行；%d 分钟没判会照原文贴出，附件也贴，标「验收人还没判」。"+
		"成品要发给用户，只能走 th ok %d \"<逐条>\" <成品路径…>：先对照原件判，判不像就不放行。"+
		"判不像用 th no %d \"<哪里不像>\" 打回；只放行文字就不带成品路径。\n", int(leadAcceptTimeout/time.Minute), hid, hid)
}
