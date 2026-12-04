package web

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/theme"
	"github.com/sturlabragason/fleet/internal/threads"
)

// The threads project tree (docs/design/threads-peer-deliver.md "Threads"): area ->
// thread, children under their parent. The tree model and the mermaid text
// live here so `fleet tree` and the /x/threads/ page draw the same thing.

// ThreadNode is one thread in the tree with the threads parented on it.
type ThreadNode struct {
	T    threads.Thread
	Kids []*ThreadNode
}

// ThreadArea is one area (a repo) and its root threads.
type ThreadArea struct {
	Area  string
	Roots []*ThreadNode
}

// ThreadTree groups v's threads by area, open ones only unless all. A
// thread whose parent is shown sits under it; a parent chain that loops
// makes the thread a root. Areas sort by name, threads keep v's order
// (open first, most recently touched first).
func ThreadTree(v threads.View, all bool) []ThreadArea {
	nodes := map[string]*ThreadNode{}
	var order []*ThreadNode
	for _, t := range v.Threads {
		if !all && !t.State.Open() {
			continue
		}
		if _, dup := nodes[t.ID]; dup {
			continue
		}
		n := &ThreadNode{T: t}
		nodes[t.ID] = n
		order = append(order, n)
	}
	loops := func(n *ThreadNode) bool {
		seen := map[string]bool{n.T.ID: true}
		for p := n.T.Parent; p != ""; {
			if seen[p] {
				return true
			}
			seen[p] = true
			pn := nodes[p]
			if pn == nil {
				return false
			}
			p = pn.T.Parent
		}
		return false
	}
	byArea := map[string][]*ThreadNode{}
	for _, n := range order {
		if p := nodes[n.T.Parent]; p != nil && !loops(n) {
			p.Kids = append(p.Kids, n)
			continue
		}
		a := n.T.Area
		if a == "" {
			a = "other"
		}
		byArea[a] = append(byArea[a], n)
	}
	out := make([]ThreadArea, 0, len(byArea))
	for a, roots := range byArea {
		out = append(out, ThreadArea{Area: a, Roots: roots})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Area < out[j].Area })
	return out
}

// ThreadIdle is how long t has been untouched, short: "now", "40m", "5h", "3d".
func ThreadIdle(t threads.Thread, now time.Time) string {
	if t.Touched.IsZero() || now.IsZero() {
		return ""
	}
	d := now.Sub(t.Touched)
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// ThreadsHead is the one-line count every tree surface opens with.
func ThreadsHead(v threads.View) string {
	return fmt.Sprintf("threads: %d active · %d quiet · %d paused · %d parked", v.Active, v.Quiet, v.Paused, v.Parked)
}

var mermaidID = regexp.MustCompile(`[^A-Za-z0-9_]`)

func mermaidNode(id string) string { return "t_" + mermaidID.ReplaceAllString(id, "_") }

func mermaidLabel(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		s = string(r[:n-1]) + "…"
	}
	return strings.NewReplacer(`"`, "#quot;", "<", "#lt;", ">", "#gt;").Replace(s)
}

func stateClass(s threads.State) string { return strings.ReplaceAll(string(s), " ", "") }

// ThreadsMermaid is the tree as a mermaid flowchart: one subgraph per area,
// parent --> child edges, related -.- edges, one class per state.
func ThreadsMermaid(v threads.View, all bool) string {
	var b strings.Builder
	b.WriteString("graph LR\n")
	shown := map[string]bool{}
	var edges []string
	var walk func(n *ThreadNode)
	walk = func(n *ThreadNode) {
		t := n.T
		label := mermaidLabel(t.Title, 60) + "<br/>" + string(t.State)
		if t.Live != "" {
			label += " · " + mermaidLabel(t.Live, 30)
		}
		if t.Next != "" {
			label += "<br/>next: " + mermaidLabel(t.Next, 60)
		}
		fmt.Fprintf(&b, "    %s[\"%s\"]:::%s\n", mermaidNode(t.ID), label, stateClass(t.State))
		shown[t.ID] = true
		for _, k := range n.Kids {
			edges = append(edges, mermaidNode(t.ID)+" --> "+mermaidNode(k.T.ID))
			walk(k)
		}
	}
	for i, a := range ThreadTree(v, all) {
		fmt.Fprintf(&b, "  subgraph a%d[\"%s\"]\n", i, mermaidLabel(a.Area, 60))
		for _, n := range a.Roots {
			walk(n)
		}
		b.WriteString("  end\n")
	}
	pair := map[string]bool{}
	for _, t := range v.Threads {
		for _, r := range t.Related {
			if !shown[t.ID] || !shown[r] || r == t.ID {
				continue
			}
			k := min(t.ID, r) + "\x00" + max(t.ID, r)
			if pair[k] {
				continue
			}
			pair[k] = true
			edges = append(edges, mermaidNode(t.ID)+" -.- "+mermaidNode(r))
		}
	}
	for _, e := range edges {
		b.WriteString("  " + e + "\n")
	}
	// Neutral colours (docs/style.md): no red, one accent for active.
	fmt.Fprintf(&b, "  classDef active stroke:%s,stroke-width:2px\n", theme.Select)
	fmt.Fprintf(&b, "  classDef quiet stroke:%s\n", theme.Overlay1)
	fmt.Fprintf(&b, "  classDef paused stroke:%s,stroke-dasharray:4 3\n", theme.Overlay1)
	fmt.Fprintf(&b, "  classDef done stroke:%s,color:%s\n", theme.Overlay0, theme.Overlay0)
	fmt.Fprintf(&b, "  classDef letgo stroke:%s,color:%s\n", theme.Overlay0, theme.Overlay0)
	return b.String()
}

// threadsSnapshot is threads.Snapshot; tests replace it.
var threadsSnapshot = threads.Snapshot

var threadsTmpl = template.Must(template.New("threads").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>fleet · threads</title>
<style>
:root{ {{.CSS}} }
body{margin:2rem;background:var(--bg);color:var(--fg);font:14px/1.5 ui-monospace,SFMono-Regular,Menlo,monospace}
h1{font-size:1.1rem;font-weight:600;margin:0 0 .25rem}
h2{font-size:1rem;font-weight:600;margin:1.5rem 0 .25rem}
.sub,.next,.meta{color:var(--sub)}
.dim{color:var(--dim)}
ul{list-style:none;margin:0;padding-left:1.25rem;border-left:1px solid var(--surface)}
li{margin:.35rem 0}
.state{display:inline-block;min-width:4.5rem;color:var(--sub)}
.active>.state{color:var(--select)}
.done,.letgo{color:var(--dim)}
pre{background:var(--mantle);border:1px solid var(--surface);padding:1rem;overflow:auto;white-space:pre}
</style></head><body>
<h1>Threads</h1>
<div class="sub">{{.Head}}</div>
{{range .Notes}}<div class="dim">{{.}}</div>{{end}}
{{if not .Areas}}<p class="sub">No open threads.</p>{{end}}
{{define "node"}}<li class="{{.Class}}"><span class="state">{{.State}}</span> {{.Title}}{{if .Live}} <span class="meta">· {{.Live}}</span>{{end}}{{if .Idle}} <span class="meta">· {{.Idle}}</span>{{end}}
{{if .Next}}<div class="next">next: {{.Next}}</div>{{end}}{{if .Kids}}<ul>{{range .Kids}}{{template "node" .}}{{end}}</ul>{{end}}</li>
{{end}}
{{range .Areas}}<h2>{{.Area}}</h2><ul>{{range .Nodes}}{{template "node" .}}{{end}}</ul>
{{end}}
<h2>Mermaid</h2>
<pre>{{.Mermaid}}</pre>
</body></html>
`))

type pageNode struct {
	Class, State, Title, Live, Idle, Next string
	Kids                                  []pageNode
}

type pageArea struct {
	Area  string
	Nodes []pageNode
}

func threadsHTML(v threads.View, all bool) (string, error) {
	var conv func(n *ThreadNode) pageNode
	conv = func(n *ThreadNode) pageNode {
		t := n.T
		live := t.Live
		if live != "" && t.Parked {
			live += " (parked)"
		}
		p := pageNode{Class: stateClass(t.State), State: string(t.State), Title: t.Title,
			Live: live, Idle: ThreadIdle(t, v.Now), Next: t.Next}
		for _, k := range n.Kids {
			p.Kids = append(p.Kids, conv(k))
		}
		return p
	}
	var areas []pageArea
	for _, a := range ThreadTree(v, all) {
		pa := pageArea{Area: a.Area}
		for _, n := range a.Roots {
			pa.Nodes = append(pa.Nodes, conv(n))
		}
		areas = append(areas, pa)
	}
	p := theme.Active()
	css := fmt.Sprintf("--bg:%s;--mantle:%s;--surface:%s;--fg:%s;--sub:%s;--dim:%s;--select:%s;",
		p.Base, p.Mantle, p.Surface0, p.Text, p.Subtext0, p.Overlay0, p.Select)
	var b strings.Builder
	err := threadsTmpl.Execute(&b, map[string]any{
		"CSS": template.CSS(css), "Head": ThreadsHead(v), "Notes": v.Notes, "Areas": areas,
		"Mermaid": ThreadsMermaid(v, all),
	})
	return b.String(), err
}

// threadsPage serves /x/threads/: the tree as one self-contained page (no
// scripts, no external assets) and its mermaid text to copy. ?all=1 shows
// closed threads too.
func threadsPage(f *fleet.Fleet, w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	v, err := threadsSnapshot(ctx, f.Home, time.Now())
	if err != nil {
		http.Error(w, "threads: "+err.Error(), http.StatusServiceUnavailable)
		return
	}
	out, err := threadsHTML(v, r.URL.Query().Get("all") != "")
	if err != nil {
		logx.For("web").Error("threads render", "err", err)
		http.Error(w, "render failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'")
	_, _ = w.Write([]byte(out))
}

func init() {
	Register(Extension{Name: "threads", Pages: map[string]Page{"": threadsPage}})
}
