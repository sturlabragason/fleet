// Package keys is the single registry of fleet hotkeys. The tmux status hint,
// the overview header hint, the Alt-? popup, the overview ? overlay,
// `fleet keys` and the DESIGN.md table are all rendered from it.
package keys

import (
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// Group is the task a binding belongs to.
type Group string

// Groups, in display order (after the Essentials block).
const (
	Panes      Group = "Panes"
	Wall       Group = "Wall"
	Supervisor Group = "Admiral"
	Overview   Group = "Overview"
	Waits      Group = "Waits list (w)"
	SidePane   Group = "Side panes"
	Info       Group = "Help"
)

// Groups lists the groups in display order.
var Groups = []Group{Panes, Wall, Supervisor, Overview, Waits, SidePane, Info}

// overviewOnly reports whether g's keys work only inside the overview.
func overviewOnly(g Group) bool { return g == Overview || g == Waits }

// Scope is where a short hint line is shown.
type Scope int

// Hint scopes.
const (
	ScopeTmux     Scope = iota // tmux status-right
	ScopeOverview              // overview header
	ScopeTarget                // overview header while a wall pane is the ▶ target
	ScopeNoTarget              // overview header under fleet up with no ▶ target
)

// Binding is one row of the registry.
type Binding struct {
	Group Group
	Key   string   // display key, e.g. "Alt-s"
	Alias string   // the overview's own key for the same action, e.g. "g" for Alt-g
	Tmux  []string // tmux root-table keys it binds ("M-s"); none for overview-only keys
	Chord []string // keys it binds in the ChordTable tmux key table
	Desc  string   // one short line: what it does
	// Top is the row's place in the Essentials block at the top of the
	// help (1 first); 0 keeps it in its group.
	Top   int
	Hints map[Scope]string // optional short hint item per scope, e.g. "Alt-z zoom"
	Ext   bool             // added by a build-tagged extension, which documents it itself
}

// Bindings is the ordered registry. Hint items come out in this order, so
// rows sit where their hint belongs; the help orders rows by Groups.
var Bindings = []Binding{
	{Group: Panes, Key: "Alt-←↑↓→", Tmux: []string{"M-Left", "M-Right", "M-Up", "M-Down"}, Top: 1,
		Desc: "move to the pane in that direction", Hints: map[Scope]string{ScopeTmux: "Alt-←↑↓→ switch pane"}},
	{Group: Panes, Key: "Alt-n", Tmux: []string{"M-n"}, Top: 2,
		Desc: "next waiting agent into the ▶ pane", Hints: map[Scope]string{ScopeTmux: "Alt-n next waiting"}},
	{Group: Panes, Key: "Alt-z", Tmux: []string{"M-z"}, Top: 3,
		Desc: "zoom this pane; again: restore", Hints: map[Scope]string{ScopeTmux: "Alt-z zoom"}},
	{Group: Panes, Key: "Alt-x", Tmux: []string{"M-x"}, Top: 4,
		Desc: "hide this pane (the agent keeps running)", Hints: map[Scope]string{ScopeTmux: "Alt-x hide"}},
	{Group: Panes, Key: "Alt-X", Alias: "X", Tmux: []string{"M-X"}, Top: 5,
		Desc: "hide all agent panes; again: show them"},
	{Group: Panes, Key: "Alt-o", Tmux: []string{"M-o"},
		Desc: "jump to the marked pane (right-click → Mark)"},
	{Group: Panes, Key: "Alt-y", Tmux: []string{"M-y"},
		Desc: "copy the last command this pane's agent gave you"},
	{Group: Panes, Key: "drag / double-click",
		Desc: "copy the selection (stays in the pane; no Shift)"},
	{Group: Panes, Key: "click a pane",
		Desc: "make it the ▶ pane"},
	{Group: Wall, Key: "Alt-w 1/2/4/6/9/m", Tmux: []string{"M-w"}, Chord: []string{"1", "2", "4", "6", "9", "m"},
		Desc: "Alt-w, let go, then the key: as Alt-1…9/m"},
	{Group: Wall, Key: "Alt-1/2/4/6/9", Alias: "1/2/4/6/9", Tmux: []string{"M-1", "M-2", "M-4", "M-6", "M-9"},
		Desc: "show up to N panes"},
	{Group: Wall, Key: "Alt-m", Alias: "m", Tmux: []string{"M-m"},
		Desc: "one main pane and a stack"},
	{Group: Wall, Key: "Alt-c", Tmux: []string{"M-c"},
		Desc: "overview: tiles ↔ compact chips"},
	{Group: Wall, Key: "Alt-v", Tmux: []string{"M-v"},
		Desc: "fold or open the side pane column"},
	{Group: Supervisor, Key: "Alt-s", Tmux: []string{"M-s"}, Top: 6,
		Desc: "show or hide the admiral", Hints: map[Scope]string{ScopeTmux: "Alt-s admiral"}},
	{Group: Supervisor, Key: "Alt-S", Tmux: []string{"M-S"},
		Desc: "move the admiral left or right"},
	{Group: Supervisor, Key: "Alt-r", Tmux: []string{"M-r"},
		Desc: "quote an earlier admiral message into the input"},
	{Group: Supervisor, Key: "Alt-R", Alias: "R", Tmux: []string{"M-R"},
		Desc: "reset the admiral to a fresh chat (asks y/n)"},
	{Group: Supervisor, Key: "Alt-P", Alias: "P", Tmux: []string{"M-P"},
		Desc: "pick the admiral's profile (copilot, claude, …)"},
	// Overview rows are in hint order: ⏎, a, Space, Tab, x, ←↑↓→, g (ADR-31).
	{Group: Overview, Key: "⏎ / click", Top: 1,
		Desc:  "put the selected agent in the ▶ pane",
		Hints: map[Scope]string{ScopeOverview: "⏎ replace ▶", ScopeNoTarget: "⏎ add/evict"}},
	{Group: Overview, Key: "a / + / Shift-⏎", Top: 2,
		Desc:  "add the selected agent as a new pane",
		Hints: map[Scope]string{ScopeOverview: "a add", ScopeTarget: "a add"}},
	{Group: Overview, Key: "Space", Top: 3,
		Desc:  "preview the selected agent in a popup",
		Hints: map[Scope]string{ScopeOverview: "Space preview", ScopeTarget: "Space preview", ScopeNoTarget: "Space preview"}},
	{Group: Overview, Key: "Tab / Shift-Tab", Top: 4,
		Desc:  "next / previous waiting agent into ▶",
		Hints: map[Scope]string{ScopeOverview: "Tab next waiting", ScopeTarget: "Tab next waiting"}},
	{Group: Overview, Key: "r",
		Desc: "answer the selected agent's prompt"},
	{Group: Overview, Key: "w",
		Desc: "what waits on you (its keys: Waits list)"},
	{Group: Overview, Key: "Esc",
		Desc: "clear the ▶ target", Hints: map[Scope]string{ScopeTarget: "Esc clear"}},
	{Group: Overview, Key: "u",
		Desc: "undo the last replace; again: redo"},
	{Group: Overview, Key: "p",
		Desc: "pin or unpin: a pinned pane stays put"},
	{Group: Overview, Key: "right-click",
		Desc: "menu: put in ▶, add, preview, pin, hide all"},
	{Group: Overview, Key: "x",
		Desc: "take the selected agent off the wall", Hints: map[Scope]string{ScopeOverview: "x take off wall"}},
	{Group: Overview, Key: "< / >",
		Desc: "queued agent to top / bottom of the spawn queue"},
	{Group: Overview, Key: "←↑↓→ / hjkl",
		Desc: "select a tile", Hints: map[Scope]string{ScopeOverview: "←↑↓→ select"}},
	// After the Admiral rows, so its tmux hint comes after "Alt-s admiral"
	// (the first item dropped when the status line is narrow), and after
	// ←↑↓→, so its overview hint comes before the extensions'.
	{Group: Info, Key: "Alt-g", Alias: "g", Tmux: []string{ChangesTmuxKey},
		Desc:  "what's new in fleet, unseen items marked",
		Hints: map[Scope]string{ScopeTmux: ChangesHint, ScopeOverview: "g what's new"}},
	{Group: Overview, Key: "O",
		Desc: "hand the selected agent to another admiral"},
	{Group: Overview, Key: "T",
		Desc: "colour theme: ↑↓ previews, ⏎ saves, Esc undoes"},
	{Group: Overview, Key: "z",
		Desc: "pause or resume the moving mark"},
	{Group: Overview, Key: "v",
		Desc: "show or hide the workstream radar strip"},
	{Group: Overview, Key: "q", Top: 9,
		Desc: "press twice to quit; the wall restarts it"},
	{Group: Waits, Key: "↑↓ / jk",
		Desc: "move"},
	{Group: Waits, Key: "← / →",
		Desc: "fold / unfold a group"},
	{Group: Waits, Key: "PgUp / PgDn",
		Desc: "page"},
	{Group: Waits, Key: "Home / g",
		Desc: "top"},
	{Group: Waits, Key: "End",
		Desc: "bottom"},
	{Group: Waits, Key: "⏎ / click",
		Desc: "act on the row through its owner"},
	{Group: Waits, Key: "o",
		Desc: "put the row's agent in ▶"},
	{Group: Waits, Key: ">",
		Desc: "send the row to the agent in ▶"},
	{Group: Waits, Key: "Space",
		Desc: "peek"},
	{Group: Waits, Key: "r",
		Desc: "answer or resume"},
	{Group: Waits, Key: "d",
		Desc: "mark done"},
	{Group: Waits, Key: "D",
		Desc: "clear stale todos"},
	{Group: Waits, Key: "p",
		Desc: "pause the thread"},
	{Group: Waits, Key: "l",
		Desc: "let go (asks a reason)"},
	{Group: Waits, Key: "x / L",
		Desc: "mark a row / let go of the marked"},
	{Group: Waits, Key: "1/2/3/4",
		Desc: "jump to a section"},
	{Group: Waits, Key: "/",
		Desc: "filter"},
	{Group: Waits, Key: "c",
		Desc: "next context"},
	{Group: Waits, Key: "s",
		Desc: "sort: newest, oldest, context, source"},
	{Group: Waits, Key: "T",
		Desc: "flat list ↔ tree"},
	{Group: Waits, Key: "G",
		Desc: "group by context"},
	{Group: Waits, Key: "Esc",
		Desc: "clear the filter, then close"},
	{Group: Waits, Key: "q / w",
		Desc: "close"},
	// Side panes read their own keys (ADR-287, ADR-295, ADR-336): q closes
	// any of them; the rest are the panels' and the pomodoro tile's.
	{Group: SidePane, Key: "q / click [x]",
		Desc: "close this side pane"},
	{Group: SidePane, Key: "↑↓ / jk / click",
		Desc: "select a row; click opens it"},
	{Group: SidePane, Key: "⏎",
		Desc: "open the row; a todo: its agent, session or page"},
	{Group: SidePane, Key: "d",
		Desc: "todo: mark done"},
	{Group: SidePane, Key: "s",
		Desc: "todo: start / stop; pomodoro: skip the phase"},
	{Group: SidePane, Key: "o",
		Desc: "todo: open its page or URL"},
	{Group: SidePane, Key: "a",
		Desc: "todo: spawn an agent on it (prompt prefilled)"},
	{Group: SidePane, Key: "p / x",
		Desc: "pomodoro: start, pause or resume / stop"},
	{Group: SidePane, Key: "Esc",
		Desc: "unselect"},
	{Group: Info, Key: "Alt-?", Alias: "?", Tmux: []string{HelpTmuxKey}, Top: 10,
		Desc: "this list: / filters, q closes"},
}

// ChangesTmuxKey opens the what's new popup; ChangesHint is its status
// line item, which fleet up makes clickable.
const (
	ChangesTmuxKey = "M-g"
	ChangesHint    = "Alt-g what's new"
)

// ChordTable is the tmux key table Alt-w switches to for the wall chord.
const ChordTable = "fleetwall"

// HelpTmuxKey is the tmux key that opens the help popup.
const HelpTmuxKey = "M-?"

// allKeys is the final hint item per scope; Hint never drops it.
var allKeys = map[Scope]string{ScopeTmux: "Alt-? all keys", ScopeOverview: "? all keys",
	ScopeTarget: "? all keys", ScopeNoTarget: "? all keys"}

const sep = " · "

// Hint returns the short hint line for scope, at most width cells wide. Items
// are dropped from the end of the middle when it is too long; the final
// "all keys" item is always kept.
func Hint(scope Scope, width int) string { return HintWith(nil, scope, width) }

// HintWith is Hint with fixed leading items (e.g. "▶ orch-auth"), which are
// never dropped: only the scope's registry items are, from the right.
func HintWith(prefix []string, scope Scope, width int) string {
	var items []string
	for _, b := range Bindings {
		if h := b.Hints[scope]; h != "" {
			items = append(items, h)
		}
	}
	last := allKeys[scope]
	for {
		s := strings.Join(append(append(append([]string{}, prefix...), items...), last), sep)
		if ansi.StringWidth(s) <= width || len(items) == 0 {
			return s
		}
		items = items[:len(items)-1]
	}
}

// ChordKeys returns the set of keys the registry claims in ChordTable.
func ChordKeys() map[string]bool {
	m := map[string]bool{}
	for _, b := range Bindings {
		for _, k := range b.Chord {
			m[k] = true
		}
	}
	return m
}

// TmuxKeys returns the set of tmux root-table keys the registry claims.
func TmuxKeys() map[string]bool {
	m := map[string]bool{}
	for _, b := range Bindings {
		for _, k := range b.Tmux {
			m[k] = true
		}
	}
	return m
}

// ExtOverviewHint is what registered extensions add to the overview hint
// before "? all keys", e.g. " · i inbox"; empty in a default build. Tests
// use it to expect the exact hint either way.
var ExtOverviewHint string

// Extension is the keys a feature compiled in with a build tag adds (DESIGN
// §15 "Extensions", ADR-126). It calls Register from its own init().
type Extension struct {
	Name     string
	Bindings []Binding
}

var extNames = map[string]bool{}

// keyTokens splits a binding's Key into the keys it names: "a / +" is a and
// +, "1/2/4/6/9/m" each of its digits and m, "Alt-1/2" Alt-1 and Alt-2, and
// "Alt-w 1/2" the chords Alt-w 1 and Alt-w 2.
// shortcut: a run such as "hjkl" stays one token, so a clash with h alone is not caught; split those if one ever matters.
func keyTokens(k string) []string {
	var out []string
	for alt := range strings.SplitSeq(k, " / ") {
		chord, body := "", strings.TrimSpace(alt)
		if i := strings.LastIndex(body, " "); i >= 0 {
			chord, body = body[:i+1], body[i+1:]
		}
		items := strings.Split(body, "/")
		if body == "/" {
			items = []string{"/"}
		}
		mod := ""
		if i := strings.LastIndex(items[0], "-"); i > 0 && len(items) > 1 {
			mod = items[0][:i+1]
		}
		for j, it := range items {
			if j > 0 {
				it = mod + it
			}
			out = append(out, chord+it)
		}
	}
	return out
}

// tokensIn is the keys x names in group g: its own keys in its group, and
// its overview alias in the Overview group.
func tokensIn(x Binding, g Group) []string {
	if x.Group == g {
		return keyTokens(x.Key)
	}
	if g == Overview && x.Alias != "" {
		return keyTokens(x.Alias)
	}
	return nil
}

// Clash reports the Key of a binding that already names one of b's keys in
// b's group (an overview alias counts in the Overview group).
func Clash(b Binding) (string, bool) {
	mine := keyTokens(b.Key)
	if b.Alias != "" {
		mine = append(mine, keyTokens(b.Alias)...)
	}
	for _, x := range Bindings {
		for _, t := range tokensIn(x, b.Group) {
			if slices.Contains(mine, t) {
				return x.Key, true
			}
		}
	}
	return "", false
}

// Register adds an extension's bindings, marked Ext. Each goes before its
// group's "q" (quit stays last), or at the end of its group when the group
// has none. A name registered twice panics, and so does a key its group
// already binds: the overview looks extension keys up before its own, so a
// clash would silently shadow a built-in key (ADR-175).
func Register(e Extension) {
	if e.Name == "" || extNames[e.Name] {
		panic("keys.Register: extension name empty or registered twice: " + e.Name)
	}
	extNames[e.Name] = true
	for _, b := range e.Bindings {
		if k, ok := Clash(b); ok {
			panic("keys.Register: " + e.Name + " binds " + b.Key + " in " + string(b.Group) + ", already bound as " + k)
		}
		b.Ext = true
		at := len(Bindings)
		for i, x := range Bindings {
			if x.Group != b.Group {
				continue
			}
			if x.Key == "q" {
				at = i
				break
			}
			at = i + 1
		}
		Bindings = slices.Insert(Bindings, at, b)
		if h := b.Hints[ScopeOverview]; h != "" {
			ExtOverviewHint += sep + h
		}
	}
}
