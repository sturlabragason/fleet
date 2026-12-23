// Package web is `fleet web`: a browser front end beside the TUI and MCP
// (DESIGN.md §5f, ADR-66). It reads the board the watcher keeps fresh,
// captures panes read-only, and types only through internal/fleet's guarded
// paths (SendBlocker, the key allowlist, Choose with expect).
package web

import (
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/status"
	"github.com/sturlabragason/fleet/internal/theme"
	"github.com/sturlabragason/fleet/internal/tips"
	"github.com/sturlabragason/fleet/internal/waits"
	"github.com/sturlabragason/fleet/internal/watch"
)

//go:embed index.html
var indexHTML string

var page = template.Must(template.New("index").Parse(indexHTML))

const cookieName = "fleet_web"

// Server serves the web UI for one fleet.
type Server struct {
	F     *fleet.Fleet
	Token string
	// Hosts are the host names a request's Host and a POST's Origin may
	// carry (DNS rebinding and CSRF guard).
	Hosts map[string]bool
	// Poll is how often /events re-reads the board.
	Poll time.Duration

	themeMu sync.Mutex // the active palette, between a page and WatchTheme
}

// New builds a Server listening as listen, accepting the loopback names, the
// listen host and extra (e.g. the gateway's public name).
func New(f *fleet.Fleet, token, listen string, extra []string) *Server {
	hosts := map[string]bool{"localhost": true, "127.0.0.1": true, "::1": true}
	if h, _, err := net.SplitHostPort(listen); err == nil && h != "" {
		if ip := net.ParseIP(h); ip == nil || !ip.IsUnspecified() {
			hosts[strings.ToLower(h)] = true
		}
	}
	for _, h := range extra {
		if h = strings.ToLower(strings.TrimSpace(h)); h != "" {
			hosts[h] = true
		}
	}
	return &Server{F: f, Token: token, Hosts: hosts, Poll: 500 * time.Millisecond}
}

// LoadToken returns $FLEET_WEB_TOKEN, else the token kept in home/web.json,
// creating one (mode 0600) on first use. It stays the same across restarts
// so a proxy can be configured with it once.
func LoadToken(home string) (string, error) {
	if t := os.Getenv("FLEET_WEB_TOKEN"); t != "" {
		if len(t) < 16 {
			return "", fmt.Errorf("FLEET_WEB_TOKEN is too short (16 characters at least)")
		}
		return t, nil
	}
	path := filepath.Join(home, "web.json")
	var saved struct {
		Token string `json:"token"`
	}
	if data, err := os.ReadFile(path); err == nil && json.Unmarshal(data, &saved) == nil && len(saved.Token) >= 16 {
		return saved.Token, nil
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	saved.Token = hex.EncodeToString(buf)
	data, _ := json.Marshal(saved)
	if err := os.MkdirAll(home, 0o755); err != nil {
		return "", err
	}
	return saved.Token, os.WriteFile(path, data, 0o600)
}

func hostname(hostport string) string {
	h := hostport
	if hh, _, err := net.SplitHostPort(hostport); err == nil {
		h = hh
	}
	return strings.ToLower(strings.Trim(h, "[]"))
}

func (s *Server) tokenOK(t string) bool {
	return t != "" && subtle.ConstantTimeCompare([]byte(t), []byte(s.Token)) == 1
}

func (s *Server) authed(r *http.Request) bool {
	if c, err := r.Cookie(cookieName); err == nil && s.tokenOK(c.Value) {
		return true
	}
	t, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return ok && s.tokenOK(t)
}

// ServeHTTP checks Host, Origin and the token, then routes.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !s.Hosts[hostname(r.Host)] {
		http.Error(w, "fleet web: host not allowed (add it with --allow-host)", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		// Host is already allowed; the page's own origin carries the same
		// host:port, so another service on localhost:other is refused.
		o, err := url.Parse(r.Header.Get("Origin"))
		if err != nil || o.Host == "" || !strings.EqualFold(o.Host, r.Host) {
			http.Error(w, "fleet web: cross-origin request refused", http.StatusForbidden)
			return
		}
	}
	// The token URL works on /, /phone and the canvas, so `fleet web` can
	// print a phone link and `fleet canvas open` a canvas one; the redirect
	// keeps one of these paths, never one from the request.
	if (r.URL.Path == "/" || r.URL.Path == "/phone" || r.URL.Path == CanvasPath) && r.URL.Query().Has("token") {
		if !s.tokenOK(r.URL.Query().Get("token")) {
			http.Error(w, "fleet web: wrong token", http.StatusUnauthorized)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: cookieName, Value: s.Token, Path: "/", HttpOnly: true,
			SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"})
		http.Redirect(w, r, r.URL.Path, http.StatusSeeOther)
		return
	}
	if !s.authed(r) {
		http.Error(w, "fleet web: open the URL `fleet web` printed; it carries the token", http.StatusUnauthorized)
		return
	}
	if h, ok := s.routes()[r.Method+" "+r.URL.Path]; ok {
		h(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/x/") && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		s.extPage(w, r)
		return
	}
	http.NotFound(w, r)
}

// routes is the handler table, keyed "METHOD /path".
func (s *Server) routes() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		"GET /":            func(w http.ResponseWriter, _ *http.Request) { s.index(w) },
		"GET /phone":       func(w http.ResponseWriter, _ *http.Request) { s.notePhone(); s.phone(w) },
		"GET /events":      s.events,
		"GET /api/peek":    s.peek,
		"GET /api/pending": func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, http.StatusOK, s.pending()) },
		"GET /api/waits": func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, waits.Only(s.F.Waits(time.Now()), waits.Waiting))
		},
		"POST /api/send":   func(w http.ResponseWriter, r *http.Request) { s.act(w, r, s.send) },
		"POST /api/keys":   func(w http.ResponseWriter, r *http.Request) { s.act(w, r, s.keys) },
		"POST /api/choose": func(w http.ResponseWriter, r *http.Request) { s.act(w, r, s.choose) },
		"POST /api/reply":  func(w http.ResponseWriter, r *http.Request) { s.act(w, r, s.reply) },
		"POST /api/tip":    func(w http.ResponseWriter, r *http.Request) { s.act(w, r, s.hideTip) },
	}
}

// palette is the active theme as CSS variables and one border rule per
// status, for the page templates.
func (s *Server) palette() (vars, states template.CSS) {
	s.themeMu.Lock()
	p := theme.Active()
	s.themeMu.Unlock()
	css := map[string]string{
		"bg": p.Base, "mantle": p.Mantle, "crust": p.Crust, "surface": p.Surface0, "surface1": p.Surface1,
		"fg": p.Text, "sub": p.Subtext0, "dim": p.Overlay0, "select": p.Select,
		"working": p.Working, "waiting": p.Waiting, "error": p.Error, "stuck": p.Stuck, "idle": p.Idle, "gone": p.Gone,
	}
	var b, st strings.Builder
	for k, v := range css {
		b.WriteString("--" + k + ":" + v + ";")
	}
	// One border rule per status from the shared state table (ADR-201).
	for _, name := range slices.Sorted(maps.Keys(theme.States())) {
		st.WriteString(".st-" + name + "{border-left-color:var(--" + theme.StateOf(name).Role + ")}\n")
	}
	return template.CSS(b.String()), template.CSS(st.String())
}

func (s *Server) index(w http.ResponseWriter) { s.render(w, page) }

func (s *Server) render(w http.ResponseWriter, t *template.Template) {
	vars, states := s.palette()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; frame-ancestors 'none'")
	if err := t.Execute(w, struct{ Vars, States template.CSS }{vars, states}); err != nil {
		logx.For("web").Error("render", "err", err)
	}
}

// Tile is one agent as the page shows it.
type Tile struct {
	Name    string    `json:"name"`
	Status  string    `json:"status"`
	Since   time.Time `json:"since"`
	Line    string    `json:"line"`
	Profile string    `json:"profile"`
	Goal    string    `json:"goal,omitempty"`
	Admiral string    `json:"admiral,omitempty"`
	Report  string    `json:"report,omitempty"`
	// Where and Badge mark an agent that runs off this machine (ADR-150):
	// "cluster:admin@homelab" and "☁ homelab"; both empty for a local one.
	Where string `json:"where,omitempty"`
	Badge string `json:"badge,omitempty"`
	// ReportColour and ReportGlyph draw the last report line the way the
	// TUI does, from the shared state table (ADR-219): done green ✓,
	// blocked red ✗, question amber ?; empty when there is no report.
	ReportColour string `json:"reportColour,omitempty"`
	ReportGlyph  string `json:"reportGlyph,omitempty"`
}

// View is what /events pushes: every agent, and whether the watcher that
// keeps the board fresh is down. Schema is board.Schema (ADR-126).
type View struct {
	Schema int    `json:"schema"`
	Agents []Tile `json:"agents"`
	Stale  bool   `json:"stale"`
	// Tip is the tip on show, or /phone for a phone (ADR-259).
	Tip *tips.Tip `json:"tip,omitempty"`
}

func (s *Server) view(phone bool) View {
	v := View{Schema: board.Schema, Agents: []Tile{}}
	for _, a := range s.F.Store.Load().Sorted() {
		t := Tile{Name: a.Name, Status: a.Status, Since: a.StatusSince, Line: a.LastLine,
			Profile: a.Profile, Goal: a.Goal, Admiral: a.Admiral, Where: a.Where, Badge: board.WhereBadge(a.Where)}
		if a.Report != nil {
			first, _, _ := strings.Cut(a.Report.Summary, "\n")
			glyph, hex := theme.Report(a.Report.State)
			t.Report = first
			t.ReportGlyph, t.ReportColour = glyph, hex
		}
		v.Agents = append(v.Agents, t)
	}
	b, ok := watch.ReadBeat(s.F.Home)
	v.Stale = !ok || time.Since(b.OK) > watch.StaleAfter
	v.Tip = s.tip(phone)
	return v
}

// events pushes the board over SSE whenever it changes. It only reads the
// board: the watcher stays the one refresher (ADR-49).
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	tick := time.NewTicker(s.Poll)
	defer tick.Stop()
	var last []byte
	phone := isPhone(r.UserAgent())
	for n := 0; ; n++ {
		data, _ := json.Marshal(s.view(phone))
		if string(data) != string(last) {
			fmt.Fprintf(w, "data: %s\n\n", data)
			last = data
			fl.Flush()
		} else if n%30 == 0 { // keep proxies from timing the stream out
			fmt.Fprint(w, ": ping\n\n")
			fl.Flush()
		}
		select {
		case <-r.Context().Done():
			return
		case <-tick.C:
		}
	}
}

// Peek is one agent's screen and the menu on it, if any; Expect is the
// menu's whole text, which /api/choose takes back (ADR-357).
type Peek struct {
	HTML   string       `json:"html"`
	Menu   *status.Menu `json:"menu,omitempty"`
	Expect string       `json:"expect,omitempty"`
	Prompt string       `json:"prompt,omitempty"`
}

func (s *Server) peek(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	raw, err := s.F.PeekColor(name, 200)
	if err != nil {
		jsonErr(w, http.StatusNotFound, err)
		return
	}
	p := Peek{HTML: ANSIToHTML(strings.TrimRight(raw, "\n "))}
	if m, ok, _ := s.F.Menu(name); ok {
		p.Menu, p.Expect = &m, m.Text()
	} else if pr, _ := s.F.Prompting(name); pr != "" {
		p.Prompt = pr
	}
	writeJSON(w, http.StatusOK, p)
}

// Action is the body of every POST.
type Action struct {
	Name   string   `json:"name"`
	Text   string   `json:"text,omitempty"`
	Keys   []string `json:"keys,omitempty"`
	Option int      `json:"option,omitempty"`
	Expect string   `json:"expect,omitempty"`
	// YN is "y" or "n" for /api/reply (approve or deny).
	YN string `json:"yn,omitempty"`
}

func (s *Server) act(w http.ResponseWriter, r *http.Request, do func(Action) (string, error)) {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		jsonErr(w, http.StatusUnsupportedMediaType, fmt.Errorf("JSON only"))
		return
	}
	var a Action
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&a); err != nil || a.Name == "" {
		jsonErr(w, http.StatusBadRequest, fmt.Errorf("bad request"))
		return
	}
	msg, err := do(a)
	logx.For("web").Info("action", "path", r.URL.Path, "agent", a.Name, "keys", a.Keys, "option", a.Option, "bytes", len(a.Text), "err", err)
	if err != nil {
		jsonErr(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"ok": msg})
}

// send pastes text and presses Enter, unless the user is typing there.
func (s *Server) send(a Action) (string, error) {
	if strings.TrimSpace(a.Text) == "" {
		return "", fmt.Errorf("nothing to send")
	}
	if why := s.F.SendBlocker(a.Name, true); why != "" {
		return "", fmt.Errorf("not sent: %s", why)
	}
	return "sent", s.F.Send(a.Name, a.Text)
}

// keys presses allowlisted keys, under the same don't-type-over-the-user check.
func (s *Server) keys(a Action) (string, error) {
	if len(a.Keys) == 0 {
		return "", fmt.Errorf("no keys")
	}
	if err := fleet.CheckKeys(a.Keys); err != nil {
		return "", err
	}
	submit := false
	for _, k := range a.Keys {
		submit = submit || k == "Enter"
	}
	if why := s.F.SendBlocker(a.Name, submit); why != "" {
		return "", fmt.Errorf("not sent: %s", why)
	}
	return "pressed", s.F.SendKeys(a.Name, "", a.Keys)
}

// choose picks a menu option; expect is the prompt the user saw (with the
// command it approves, ADR-357), so a prompt that changed since is refused.
func (s *Server) choose(a Action) (string, error) {
	if a.Expect == "" {
		return "", fmt.Errorf("expect is required: the prompt's question as shown")
	}
	if why := s.F.SendBlocker(a.Name, false); why != "" {
		return "", fmt.Errorf("not sent: %s", why)
	}
	c, err := s.F.Choose(a.Name, a.Option, a.Expect)
	return "chose " + c.Label, err
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func jsonErr(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}
