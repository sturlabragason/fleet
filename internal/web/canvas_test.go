package web

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sturlabragason/fleet/internal/canvas"
	"github.com/sturlabragason/fleet/internal/fleet"
)

func canvasServer(t *testing.T) (string, *httptest.Server) {
	t.Helper()
	home := t.TempDir()
	srv := httptest.NewServer(New(&fleet.Fleet{Home: home}, tok, "127.0.0.1:0", nil))
	t.Cleanup(srv.Close)
	return home, srv
}

// canvasGet returns a GET's status and headers; the body is closed.
func canvasGet(t *testing.T, srv *httptest.Server, path string) (int, http.Header) {
	t.Helper()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+path, nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode, resp.Header
}

func TestCanvasFile(t *testing.T) {
	home, srv := canvasServer(t)
	if _, err := canvas.Put(home, "a1", "chart.html", []byte("<p>hi</p>")); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		path string
		code int
	}{
		{"/x/canvas/file?a=a1&n=chart.html", 200},
		{"/x/canvas/file?a=a1&n=../web.json", 400},
		{"/x/canvas/file?a=a1&n=none.html", 404},
		{"/x/canvas/", 200},
	}
	for _, c := range cases {
		if code, _ := canvasGet(t, srv, c.path); code != c.code {
			t.Errorf("%s: %d, want %d", c.path, code, c.code)
		}
	}
	_, h := canvasGet(t, srv, cases[0].path)
	if csp := h.Get("Content-Security-Policy"); !strings.Contains(csp, "sandbox allow-scripts") || !strings.Contains(csp, "default-src 'none'") {
		t.Errorf("CSP = %q", csp)
	}
}

func TestCanvasTokenURL(t *testing.T) {
	_, srv := canvasServer(t)
	c := srv.Client()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+CanvasPath+"?token="+tok, nil)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != CanvasPath || len(resp.Cookies()) == 0 {
		t.Errorf("token URL: %d %q %v", resp.StatusCode, resp.Header.Get("Location"), resp.Cookies())
	}
}

// A page put while the canvas is open arrives on its event stream.
func TestCanvasEventsLive(t *testing.T) {
	home, srv := canvasServer(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/x/canvas/events", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(resp.Body)
	next := func() string {
		for sc.Scan() {
			if d, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
				return d
			}
		}
		t.Fatal("stream ended")
		return ""
	}
	if first := next(); first != "null" {
		t.Fatalf("first event = %s", first)
	}
	if _, err := canvas.Put(home, "a1", "chart.html", []byte("x")); err != nil {
		t.Fatal(err)
	}
	if got := next(); !strings.Contains(got, `"name":"chart.html"`) || !strings.Contains(got, `"kind":"html"`) {
		t.Errorf("event = %s", got)
	}
}
