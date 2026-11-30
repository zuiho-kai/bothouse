package core

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

// 管理页搜索、翻页的参数（q/offset/limit/t）要原样转给 gate 的 /forum，不带参数时照旧请求 /forum。
func TestHandleForumForwardsQuery(t *testing.T) {
	var got []string
	gate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.URL.RequestURI())
		w.Write([]byte(`{"threads":[]}`))
	}))
	defer gate.Close()
	_, port, _ := net.SplitHostPort(gate.Listener.Addr().String())
	p, _ := strconv.Atoi(port)
	old := gateAddr
	t.Cleanup(func() { gateAddrMu.Lock(); gateAddr = old; gateAddrMu.Unlock() })
	SetLocalGatePort(p)

	m := &ManagementServer{}
	for _, q := range []string{"", "q=rsi&offset=50&limit=50", "t=g1234"} {
		u := "/api/v1/forum"
		if q != "" {
			u += "?" + q
		}
		rec := httptest.NewRecorder()
		m.handleForum(rec, httptest.NewRequest(http.MethodGet, u, nil))
		var resp struct {
			Data forumResp `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || !resp.Data.Running || resp.Data.Error != "" {
			t.Fatalf("%q: resp=%s err=%v", q, rec.Body.String(), err)
		}
	}
	want := []string{"/forum", "/forum?q=rsi&offset=50&limit=50", "/forum?t=g1234"}
	if len(got) != len(want) {
		t.Fatalf("gate saw %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("gate saw %v, want %v", got, want)
		}
	}
}
