package core

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

type panelQueue struct{ calls []NextRequest }

func (q *panelQueue) Call(req NextRequest) (NextReply, error) {
	q.calls = append(q.calls, req)
	return NextReply{OK: true, Rows: []byte("[]")}, nil
}

func TestNextPanelPagesAndRevisions(t *testing.T) {
	const project = "one/二"
	const id = "0123456789abcdef0123456789abcdef"
	const history = "/api/v1/next/revisions?project=one%2F%E4%BA%8C&id="
	const list = "/api/v1/next?project=one%2F%E4%BA%8C"
	q := &panelQueue{}
	m := NewManagementServer(0, "test-panel", nil)
	m.RegisterEngine(project, &Engine{next: q})
	h := m.buildHandler(http.NewServeMux())
	for _, tc := range []struct {
		url, auth string
		code      int
		op, kind  string
		offset    int
	}{
		{history + id, "", 401, "", "", 0},
		{history + id + "&token=test-panel", "", 401, "", "", 0},
		{history + id[:8], "test-panel", 400, "", "", 0},
		{history + id, "test-panel", 200, "revisions", "", 0},
		{"/api/v1/next/revisions?project=other&id=" + id, "test-panel", 404, "", "", 0},
		{list, "test-panel", 200, "list", "", 0},
		{list + "&kind=active", "test-panel", 200, "list", "active", 0},
		{list + "&kind=pending&offset=40", "test-panel", 200, "list", "pending", 40},
		{list + "&kind=command", "test-panel", 400, "", "", 0},
		{list + "&kind=pending&offset=-1", "test-panel", 400, "", "", 0},
	} {
		q.calls = nil
		req := httptest.NewRequest(http.MethodGet, tc.url, nil)
		if tc.auth != "" {
			req.Header.Set("Authorization", "Bearer "+tc.auth)
		}
		res := httptest.NewRecorder()
		h.ServeHTTP(res, req)
		if res.Code != tc.code {
			t.Fatalf("%s: got %d, want %d", tc.url, res.Code, tc.code)
		}
		if tc.op == "" {
			if len(q.calls) != 0 {
				t.Fatal("rejected request reached Next")
			}
			continue
		}
		if len(q.calls) != 1 || res.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("expected one uncached read")
		}
		got := q.calls[0]
		if got.Op != tc.op || got.Project != project || got.Kind != tc.kind || got.Offset != tc.offset ||
			tc.op == "revisions" && got.ID != id || tc.kind != "" && got.Limit != 40 {
			t.Fatalf("%s: wrong query %+v", tc.url, got)
		}
	}
}
