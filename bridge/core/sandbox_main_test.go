package core

import (
	"context"
	"errors"
	"net"
	"os"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/tests/testutil"
)

// 本包测试跑在临时 HOME 里，见 tests/testutil/sandbox.go 与 docs/code-standards.md。
// 向导的飞书机器人 open_id 查询不连网：默认查不到，要用的测试自己换。
func TestMain(m *testing.M) {
	// #699 D: board.py run by a test asks CC_BIN (this test binary) to move a task's state:
	// answer as a bridge that has no record of it, instead of running the whole suite again.
	if len(os.Args) > 2 && os.Args[1] == "workspace" && os.Args[2] == "transition" {
		os.Stdout.WriteString(`{"known":false}` + "\n")
		os.Exit(0)
	}
	// #3339: board.py asks `workspace check` before resume/return; answer as a bridge that allows it,
	// the same fixture the Python board tests use (test_board_review.py NOBRIDGE).
	if len(os.Args) > 2 && os.Args[1] == "workspace" && os.Args[2] == "check" {
		os.Stdout.WriteString(`{"allowed":true,"message":"current task verified"}` + "\n")
		os.Exit(0)
	}
	wizardFeishuBotOpenID = func(context.Context, string, string, string) (string, error) {
		return "", errors.New("no network in core tests")
	}
	// the gate port: a free one, never the 9930 a real bothouse on this machine may hold
	if l, err := net.Listen("tcp", "127.0.0.1:0"); err == nil {
		gateAddr = l.Addr().String()
		l.Close()
	}
	// #134: every temporary-error re-send (at capacity included) waits a backoff step first; tests
	// would sit out the live 15s, so they use 1ms unless they set their own.
	rateLimitBackoffBase = time.Millisecond
	// #2195: the download-source probe reaches GitHub; tests never do, GitHub goes first unless a test says so.
	githubSlow = func() bool { return false }
	// the handback precheck asks gh about PR checks; tests never do, a test that needs it stubs it.
	reportPRChecks = func(context.Context, string) ([]prCheck, error) {
		return nil, errors.New("no gh in core tests")
	}
	// the seal's minutes go to magpie or `claude -p`/`codex exec`; tests never call a model (a seal under a
	// loaded run took seconds and timed out TestTurnResume_RecoveryNoticePolicy). A test that needs it stubs it.
	sealDigestFn = func(context.Context, string) (string, error) {
		return "", errors.New("no model in core tests")
	}
	// #2078: the DSH web self-heal reads this machine's real listeners. A test only ever looks for its
	// own fake hosts, so it sees the ports this test process serves or has claimed — never another
	// service on the Mac (FutuOpenD's login console took the probes as account and password).
	dshWebListenersFn = func(ctx context.Context) []string {
		var own []string
		for _, p := range dshWebListenersCtx(ctx) {
			if _, claimed := dshWebPortClaimed(p); claimed || pidListeningOnPortCtx(ctx, p) == os.Getpid() {
				own = append(own, p)
			}
		}
		return own
	}
	os.Exit(testutil.RunSandboxed(m))
}
