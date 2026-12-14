package core

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// #3110: the panel keeps its token in localStorage, which a link or a frame cannot carry. A signed API
// call hands the browser the /dsh/-only cookie, so the channels page then opens without ?token=.
func TestSignedAPICallHandsOverDSHCookie(t *testing.T) {
	panel := setupDSHProxyTest(t, newProxyFakeDSH(t), "secret")
	c := dshTestClient(t)

	req, _ := http.NewRequest(http.MethodGet, panel.URL+"/api/v1/status", nil)
	req.Header.Set("Authorization", "Bearer secret")
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	var got *http.Cookie
	for _, ck := range res.Cookies() {
		if ck.Name == dshProxyCookie {
			got = ck
		}
	}
	if got == nil || !got.HttpOnly || got.Path != "/dsh/" || got.SameSite != http.SameSiteLaxMode || strings.Contains(got.Value, "secret") {
		t.Fatalf("signed call cookie = %+v, want HttpOnly Path=/dsh/ Lax without the raw token", got)
	}

	// A plain navigation, no token anywhere in the address, now reaches the page.
	nav, _ := http.NewRequest(http.MethodGet, panel.URL+"/dsh/collab/desk", nil)
	nav.Header.Set("Sec-Fetch-Dest", "document")
	nav.Header.Set("Sec-Fetch-Mode", "navigate")
	res, err = c.Do(nav)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("page after signed call: status %d, want 200", res.StatusCode)
	}

	// A wrong token gets no cookie.
	c2 := dshTestClient(t)
	req, _ = http.NewRequest(http.MethodGet, panel.URL+"/api/v1/status", nil)
	req.Header.Set("Authorization", "Bearer wrong")
	res, err = c2.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	for _, ck := range res.Cookies() {
		if ck.Name == dshProxyCookie {
			t.Fatalf("unauthorized call set the /dsh/ cookie")
		}
	}
}

// #3110: a panel reached through a proxy or over the LAN (plain HTTP, not localhost) is no secure
// context, so the browser sends no Sec-Fetch-*. A page load there went to a bare 401 text; it now goes
// to the sign-in like the #3149 case, and a frame (no HTML Accept) keeps the notice.
func TestDSHProxyUnauthenticatedPageWithoutFetchMetadata(t *testing.T) {
	panel := setupDSHProxyTest(t, newProxyFakeDSH(t), "secret")
	c := dshTestClient(t)
	req, _ := http.NewRequest(http.MethodGet, panel.URL+"/dsh/collab", nil)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/login?next=%2Fdsh%2Fcollab" {
		t.Fatalf("page without Fetch Metadata: %d %q, want 303 to the sign-in", res.StatusCode, res.Header.Get("Location"))
	}

	req, _ = http.NewRequest(http.MethodGet, panel.URL+"/dsh/collab", nil)
	req.Header.Set("Sec-Fetch-Dest", "iframe")
	req.Header.Set("Accept", "text/html")
	res, err = c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized || strings.Contains(string(body), "<a ") {
		t.Fatalf("frame: %d %q, want the bare 401 notice with no panel link", res.StatusCode, body)
	}
}

// #3110: a page opened on its own (the channels page not running) had no way back to the panel.
func TestDSHProxyNoticePageLinksBackToPanel(t *testing.T) {
	panel := setupDSHProxyTest(t, nil, "secret")
	c := dshSignIn(t, panel, "secret")
	req, _ := http.NewRequest(http.MethodGet, panel.URL+"/dsh/collab/devices", nil)
	req.Header.Set("Sec-Fetch-Dest", "document")
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(body), `<a href="/" target="_top">`) {
		t.Fatalf("not-running page: %d %q, want 503 with a link back to the panel", res.StatusCode, body)
	}
}
