package core

import (
	"context"
	"testing"
)

type probeAgent struct {
	stubAgent
	notFound bool
	calls    int
}

func (a *probeAgent) ProbeModel(context.Context, string) (bool, string) {
	a.calls++
	return a.notFound, "分组 auto 下模型 x 无可用渠道"
}

func TestUpstreamLacksModel(t *testing.T) {
	a := &probeAgent{notFound: true}
	if _, missing := upstreamLacksModel(context.Background(), a, "astra-nope"); !missing || a.calls != 1 {
		t.Fatalf("missing=%v calls=%d", missing, a.calls)
	}
	a.notFound = false
	if _, missing := upstreamLacksModel(context.Background(), a, "gpt-x"); missing {
		t.Fatal("an existing model must not be reported missing")
	}
	if _, missing := upstreamLacksModel(context.Background(), struct{}{}, "gpt-x"); missing {
		t.Fatal("an agent without a prober never blocks a switch")
	}
}
