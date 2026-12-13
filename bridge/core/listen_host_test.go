package core

import (
	"net"
	"strconv"
	"testing"
)

func TestLocalListenHostDefaultsToLoopback(t *testing.T) {
	for in, want := range map[string]string{"": "127.0.0.1", "0.0.0.0": "0.0.0.0", "::": "::", "100.64.0.1": "100.64.0.1"} {
		if got := LocalListenHost(in); got != want {
			t.Errorf("LocalListenHost(%q) = %q, want %q", in, got, want)
		}
	}
}

// A port held only on [::1] (what a wildcard listener also answers on) is not free, though
// portFree never binds the wildcard address itself.
func TestPortFreeSeesLoopbackOnlyHolder(t *testing.T) {
	l, err := net.Listen("tcp", "[::1]:0")
	if err != nil {
		t.Skip("no IPv6 loopback:", err)
	}
	defer l.Close()
	if p := l.Addr().(*net.TCPAddr).Port; portFree(p) {
		t.Fatalf("portFree(%d) = true while [::1]:%d listens", p, p)
	}
}

func TestPickFreePortReturnsUsableLoopbackPort(t *testing.T) {
	p := PickFreePort(0)
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p)))
	if err != nil {
		t.Fatalf("PickFreePort gave %d, but 127.0.0.1:%d is taken: %v", p, p, err)
	}
	l.Close()
}
