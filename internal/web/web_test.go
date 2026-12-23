package web

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/theme"
	"github.com/sturlabragason/fleet/internal/tmux"
)

var update = flag.Bool("update", false, "rewrite golden files")

const tok = "0123456789abcdef0123456789abcdef"

// testServer is a fleet on a fleet-test-* socket with a "cat" agent and a
// "menu" agent, served over httptest.
func testServer(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("FLEET_CONFIG", filepath.Join(home, "no-config.toml"))
	t.Setenv("FLEET_WEB_TOKEN", "")
	tc := &tmux.Client{Socket: fmt.Sprintf("fleet-test-%d", rand.Int63()), Config: "/dev/null"}
	t.Cleanup(func() { tc.KillServer() })
	os.WriteFile(filepath.Join(home, "tools.toml"), []byte(`[cat]
command = "sh"
args = ["-c", "cat"]
patterns = "fake"
[menu]
command = "sh"
args = ["-c", "stty -echo; printf 'Do you want to?\n❯ 1. Yes\n  2. No\n'; cat -v"]
patterns = "fake"
[cmd]
command = "sh"
args = ["-c", "stty -echo; printf '────────────\n Bash command\n   rm -rf build\n Do you want to proceed?\n❯ 1. Yes\n  2. No\n'; cat -v"]
patterns = "fake"
[cutcmd]
command = "sh"
args = ["-c", "stty -echo; printf '────────────\n Bash command\n   make clean; make rele…\n Do you want to proceed?\n❯ 1. Yes\n  2. No\n'; cat -v"]
patterns = "fake"
`), 0o644)
	f, err := fleet.New(tc, home, "/nonexistent")
	if err != nil {
		t.Fatal(err)
	}
	for n, p := range map[string]string{"c1": "cat", "m1": "menu"} {
		if _, err := f.Spawn(n, p, home, ""); err != nil {
			t.Fatal(err)
		}
	}
	s := New(f, tok, "127.0.0.1:0", []string{"fleet.example.org"})
	s.Poll = 20 * time.Millisecond
	hs := httptest.NewServer(s)
	t.Cleanup(hs.Close)
	return s, hs
}

// reply is a finished response: req reads and closes the body.
type reply struct {
	StatusCode int
	Body       string
	Cookies    []*http.Cookie
	Location   string
}

func req(t *testing.T, hs *httptest.Server, method, path, body string, hdr map[string]string) reply {
	t.Helper()
	r, _ := http.NewRequest(method, hs.URL+path, strings.NewReader(body))
	for k, v := range hdr {
		if k == "Host" {
			r.Host = v
			continue
		}
		r.Header.Set(k, v)
	}
	c := *hs.Client()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := c.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return reply{resp.StatusCode, string(b), resp.Cookies(), resp.Header.Get("Location")}
}

func waitScreen(t *testing.T, f *fleet.Fleet, name, want string) string {
	t.Helper()
	var out string
	for range 60 {
		if out, _ = f.Peek(name, 0); strings.Contains(out, want) {
			return out
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("%s never showed %q: %q", name, want, out)
	return ""
}

func TestAuth(t *testing.T) {
	_, hs := testServer(t)
	bearer := map[string]string{"Authorization": "Bearer " + tok}
	// Caddy passes the browser's Host through, so Origin and Host agree.
	gw := map[string]string{"Authorization": "Bearer " + tok, "Content-Type": "application/json", "Origin": "https://fleet.example.org", "Host": "fleet.example.org"}
	post := func(origin string) map[string]string {
		return map[string]string{"Authorization": "Bearer " + tok, "Content-Type": "application/json", "Origin": origin}
	}
	for _, c := range []struct {
		name, method, path, body string
		hdr                      map[string]string
		want                     int
	}{
		{"no token", "GET", "/", "", nil, 401},
		{"wrong token in URL", "GET", "/?token=nope", "", nil, 401},
		{"wrong bearer", "GET", "/", "", map[string]string{"Authorization": "Bearer nope"}, 401},
		{"wrong cookie", "GET", "/", "", map[string]string{"Cookie": cookieName + "=nope"}, 401},
		{"bearer", "GET", "/", "", bearer, 200},
		{"cookie", "GET", "/", "", map[string]string{"Cookie": cookieName + "=" + tok}, 200},
		{"rebinding host", "GET", "/", "", map[string]string{"Authorization": "Bearer " + tok, "Host": "evil.example:80"}, 403},
		{"gateway host", "GET", "/", "", map[string]string{"Authorization": "Bearer " + tok, "Host": "fleet.example.org"}, 200},
		{"post without origin", "POST", "/api/keys", `{"name":"c1","keys":["y"]}`, map[string]string{"Authorization": "Bearer " + tok, "Content-Type": "application/json"}, 403},
		{"post cross origin", "POST", "/api/keys", `{"name":"c1","keys":["y"]}`, post("https://evil.example"), 403},
		{"post from another localhost port", "POST", "/api/keys", `{"name":"c1","keys":["y"]}`, post("http://localhost:1"), 403},
		{"post not json", "POST", "/api/keys", `{"name":"c1","keys":["y"]}`, map[string]string{"Authorization": "Bearer " + tok, "Origin": hs.URL}, 415},
		{"key not allowed", "POST", "/api/keys", `{"name":"c1","keys":["C-c"]}`, post(hs.URL), 409},
		{"own origin", "POST", "/api/keys", `{"name":"c1","keys":["y"]}`, post(hs.URL), 200},
		{"gateway origin", "POST", "/api/keys", `{"name":"c1","keys":["y"]}`, gw, 200},
	} {
		if got := req(t, hs, c.method, c.path, c.body, c.hdr).StatusCode; got != c.want {
			t.Errorf("%s: status %d, want %d", c.name, got, c.want)
		}
	}
	// The token URL trades the token for an HttpOnly cookie.
	resp := req(t, hs, "GET", "/?token="+tok, "", nil)
	ck := resp.Cookies
	if resp.StatusCode != http.StatusSeeOther || len(ck) != 1 || ck[0].Value != tok || !ck[0].HttpOnly || ck[0].SameSite != http.SameSiteStrictMode {
		t.Errorf("token exchange: %d %+v", resp.StatusCode, ck)
	}
	// The phone link `fleet web` prints logs in and lands on /phone.
	if r := req(t, hs, "GET", "/phone?token="+tok, "", nil); r.StatusCode != http.StatusSeeOther || r.Location != "/phone" || len(r.Cookies) != 1 {
		t.Errorf("phone token: %d %q %+v", r.StatusCode, r.Location, r.Cookies)
	}
	if r := req(t, hs, "GET", "/phone?token=nope", "", nil); r.StatusCode != http.StatusUnauthorized {
		t.Errorf("phone wrong token: %d", r.StatusCode)
	}
}

func TestSendLandsAndRespectsTheUser(t *testing.T) {
	s, hs := testServer(t)
	hdr := map[string]string{"Authorization": "Bearer " + tok, "Content-Type": "application/json", "Origin": hs.URL}
	if r := req(t, hs, "POST", "/api/send", `{"name":"c1","text":"hello from web"}`, hdr); r.StatusCode != 200 {
		t.Fatalf("send: %d", r.StatusCode)
	}
	waitScreen(t, s.F, "c1", "hello from web")

	// The user just typed in c1's pane: the web must not type over them.
	s.F.Store.Update(func(b *board.Board) error { b.Agents["c1"].UserAt = time.Now(); return nil })
	for _, path := range []string{"/api/send", "/api/keys", "/api/choose"} {
		r := req(t, hs, "POST", path, `{"name":"c1","text":"x","keys":["Enter"],"option":1,"expect":"q"}`, hdr)
		if r.StatusCode != 409 || !strings.Contains(r.Body, "user typed") {
			t.Errorf("%s while the user types: %d %s", path, r.StatusCode, r.Body)
		}
	}
}

func TestChooseRefusesAStalePrompt(t *testing.T) {
	s, hs := testServer(t)
	hdr := map[string]string{"Authorization": "Bearer " + tok, "Content-Type": "application/json", "Origin": hs.URL}
	waitScreen(t, s.F, "m1", "2. No")
	r := req(t, hs, "GET", "/api/peek?name=m1", "", hdr)
	if !strings.Contains(r.Body, `"Question":"Do you want to?"`) {
		t.Fatalf("peek has no menu: %s", r.Body)
	}
	if r := req(t, hs, "POST", "/api/choose", `{"name":"m1","option":2,"expect":"Delete everything?"}`, hdr); r.StatusCode != 409 {
		t.Errorf("stale choose: %d", r.StatusCode)
	}
	if r := req(t, hs, "POST", "/api/choose", `{"name":"m1","option":2,"expect":"Do you want to?"}`, hdr); r.StatusCode != 200 {
		t.Errorf("choose: %d", r.StatusCode)
	}
	waitScreen(t, s.F, "m1", "^[")
}

func TestEventsPushTheBoard(t *testing.T) {
	_, hs := testServer(t)
	r, _ := http.NewRequest("GET", hs.URL+"/events", nil)
	r.Header.Set("Authorization", "Bearer "+tok)
	resp, err := hs.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	line, _ := bufio.NewReader(resp.Body).ReadString('\n')
	if !strings.HasPrefix(line, `data: {"schema":1,`) || !strings.Contains(line, `"name":"c1"`) || !strings.Contains(line, `"stale":true`) {
		t.Errorf("first event: %q", line)
	}
}

func TestLoadTokenIsStableAndPrivate(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLEET_WEB_TOKEN", "")
	a, err := LoadToken(home)
	if err != nil || len(a) != 64 {
		t.Fatalf("token %q %v", a, err)
	}
	if b, _ := LoadToken(home); b != a {
		t.Error("token changed across loads")
	}
	if st, _ := os.Stat(filepath.Join(home, "web.json")); st.Mode().Perm() != 0o600 {
		t.Errorf("web.json mode %v", st.Mode())
	}
	t.Setenv("FLEET_WEB_TOKEN", "short")
	if _, err := LoadToken(home); err == nil {
		t.Error("a short FLEET_WEB_TOKEN must be refused")
	}
}

func TestANSIToHTMLEdges(t *testing.T) {
	for in, want := range map[string]string{
		"a\x1b":                    "a",
		"a\x1b]8;;http://x":        "a",
		"\x1b[31m<x>\x1b[0m":       `<span style="color:#cd0000;">&lt;x&gt;</span>`,
		"\x1b[38;5;999mx":          "x",
		"\x1b[38;2;1;2mx":          "x",
		"\x1b[2Jcleared\x1b[1;1H!": "cleared!",
	} {
		if got := ANSIToHTML(in); got != want {
			t.Errorf("ANSIToHTML(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestANSIToHTMLGolden(t *testing.T) {
	in, err := os.ReadFile("testdata/capture.ansi")
	if err != nil {
		t.Fatal(err)
	}
	got := ANSIToHTML(string(in))
	if *update {
		os.WriteFile("testdata/capture.html", []byte(got), 0o644)
	}
	want, _ := os.ReadFile("testdata/capture.html")
	if got != string(want) {
		t.Errorf("ANSIToHTML differs from testdata/capture.html (go test -update rewrites it):\n%s", got)
	}
}

// The board draws every status from the shared state table (ADR-201): a
// queued tile gets the gone border, not the idle default.
func TestIndexStateRules(t *testing.T) {
	rec := httptest.NewRecorder()
	(&Server{}).index(rec)
	for _, want := range []string{".st-queued{border-left-color:var(--gone)}", ".st-starting{border-left-color:var(--working)}", ".st-waiting{border-left-color:var(--waiting)}"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("index lacks %s", want)
		}
	}
}

func TestPhoneListsAndAnswersPrompts(t *testing.T) {
	s, hs := testServer(t)
	hdr := map[string]string{"Authorization": "Bearer " + tok, "Content-Type": "application/json", "Origin": hs.URL}
	waitScreen(t, s.F, "m1", "2. No")
	if err := s.F.Store.Update(func(b *board.Board) error {
		b.Agents["m1"].Status = "waiting"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	do := func(method, path, in string) (int, string) {
		t.Helper()
		r := req(t, hs, method, path, in, hdr)
		return r.StatusCode, r.Body
	}
	if code, page := do("GET", "/phone", ""); code != 200 || !strings.Contains(page, "Waiting on you") {
		t.Fatalf("phone page: %d", code)
	}
	_, got := do("GET", "/api/pending", "")
	// Only m1 waits; c1 is not listed.
	if !strings.Contains(got, `"name":"m1"`) || strings.Contains(got, `"name":"c1"`) || !strings.Contains(got, `"expect":"Do you want to? | 1. Yes | 2. No"`) {
		t.Fatalf("pending: %s", got)
	}
	for _, c := range []struct {
		name, body string
		want       int
	}{
		{"stale prompt", `{"name":"m1","yn":"n","expect":"Delete everything?"}`, 409},
		{"bad yn", `{"name":"m1","yn":"maybe","expect":"Do you want to? | 1. Yes | 2. No"}`, 409},
		{"deny", `{"name":"m1","yn":"n","expect":"Do you want to? | 1. Yes | 2. No"}`, 200},
	} {
		if code, out := do("POST", "/api/reply", c.body); code != c.want {
			t.Errorf("%s: %d %s", c.name, code, out)
		}
	}
	waitScreen(t, s.F, "m1", "^[")
}

// A prompt is bound to the command it approves (ADR-357): the phone lists
// it, an answer with only the question is refused, and a cut-off command
// can be denied but not approved.
func TestPhoneBindsTheCommand(t *testing.T) {
	s, hs := testServer(t)
	hdr := map[string]string{"Authorization": "Bearer " + tok, "Content-Type": "application/json", "Origin": hs.URL}
	for n, p := range map[string]string{"k1": "cmd", "k2": "cutcmd"} {
		if _, err := s.F.Spawn(n, p, t.TempDir(), ""); err != nil {
			t.Fatal(err)
		}
		waitScreen(t, s.F, n, "2. No")
	}
	if err := s.F.Store.Update(func(b *board.Board) error {
		b.Agents["k1"].Status, b.Agents["k2"].Status = "waiting", "waiting"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	got := req(t, hs, "GET", "/api/pending", "", hdr).Body
	full := "Do you want to proceed? | Bash command\\nrm -rf build | 1. Yes | 2. No"
	if !strings.Contains(got, `"target":"Bash command\nrm -rf build"`) || !strings.Contains(got, `"cut":true`) {
		t.Fatalf("pending lacks the command: %s", got)
	}
	for _, c := range []struct {
		name, path, body string
		want             int
	}{
		{"question only", "/api/choose", `{"name":"k1","option":1,"expect":"Do you want to proceed?"}`, 409},
		{"another command", "/api/reply", `{"name":"k1","option":1,"expect":"Do you want to proceed? | ls -la | 1. Yes | 2. No"}`, 409},
		{"cut-off approve", "/api/reply", `{"name":"k2","yn":"y","expect":"Do you want to proceed? | Bash command\nmake clean; make rele… | 1. Yes | 2. No"}`, 409},
		{"cut-off deny", "/api/reply", `{"name":"k2","yn":"n","expect":"Do you want to proceed? | Bash command\nmake clean; make rele… | 1. Yes | 2. No"}`, 200},
		{"the command as shown", "/api/reply", `{"name":"k1","option":1,"expect":"` + full + `"}`, 200},
	} {
		if r := req(t, hs, "POST", c.path, c.body, hdr); r.StatusCode != c.want {
			t.Errorf("%s: %d %s", c.name, r.StatusCode, r.Body)
		}
	}
}

// A report line carries its state's colour and glyph from the same table,
// not one flat grey with "done: " in front of it (ADR-219).
func TestViewReportColours(t *testing.T) {
	s, _ := testServer(t)
	if err := s.F.Store.Update(func(b *board.Board) error {
		b.Agents["c1"].Report = &board.Report{State: "blocked", Summary: "tests red: 2 failures\nmore"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var tile Tile
	for _, a := range s.view(false).Agents {
		if a.Name == "c1" {
			tile = a
		}
	}
	if tile.Report != "tests red: 2 failures" {
		t.Errorf("report line %q", tile.Report)
	}
	wantGlyph, wantHex := theme.Report("blocked")
	if tile.ReportGlyph != wantGlyph || tile.ReportColour != wantHex || wantHex == "" {
		t.Errorf("report draw %q %q, want %q %q", tile.ReportGlyph, tile.ReportColour, wantGlyph, wantHex)
	}
}
