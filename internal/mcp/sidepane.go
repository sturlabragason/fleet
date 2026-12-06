package mcp

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/panels"
	"github.com/sturlabragason/fleet/internal/sidepane"
	"github.com/sturlabragason/fleet/internal/wall"
)

// panelProps are the arguments of fleet_sidepane, and of fleet_wall's
// panel_* actions for the admiral (its tool budget is full, ADR-126).
var panelProps = map[string]any{
	"name":    str("panel name, 1-32 of a-z 0-9 _ - (put, remove)"),
	"title":   str("put: heading shown above the panel (default: name), max 60 characters"),
	"kind":    map[string]any{"type": "string", "enum": []string{panels.KindText, panels.KindList, panels.KindKV, panels.KindProgress}, "description": "put: text (markdown: # headings, - bullets), list (items as bullets), kv (items as \"key: value\" rows) or progress (value of max, text is the label); default text"},
	"text":    str("put: the body for kind text (max 4000 bytes), the label for progress"),
	"items":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "put: list or kv rows, max 40 of 200 characters"},
	"value":   map[string]any{"type": "number", "description": "put, progress: how far"},
	"max":     map[string]any{"type": "number", "description": "put, progress: out of"},
	"pin":     map[string]any{"type": "boolean", "description": "put: keep the panel after you close (default: removed when you close)"},
	"targets": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "put, list or kv: targets[i] makes items[i] clickable (ADR-287): agent:<name> shows and focuses that agent (waking it if parked), session:<id> adopts that session, url:<http(s) URL> opens it (not while presenting), page:<artifact name> opens that page; \"\" leaves an item plain"},
	"target":  str("put: the same for the panel's heading, any kind"),
}

var sidepaneToolDef = tool{"fleet_sidepane", "Publish a small panel in the user's side column (ADR-281), labelled with your name: put adds or replaces your panel name (text, list, kv or progress; put again to refresh it, at most every 2 s), remove deletes it, list shows every panel. At most 4 panels of yours and 16 in all; escape sequences and control characters are stripped. Your panels go when you close unless pin=true. A first put opens the panels side pane if it is not open. Rows can be clickable: targets (per item) and target (the heading) take agent:<name>, session:<id>, url:<URL> or page:<name>, and the user clicks the row or selects it with j/k and Enter. Use it for a live status card the user glances at, not for reports (fleet_report) or long text.",
	obj([]string{"action"}, panelPropsWith(map[string]any{"action": map[string]any{"type": "string", "enum": []string{"put", "remove", "list"}}}))}

func panelPropsWith(extra map[string]any) map[string]any {
	m := maps.Clone(panelProps)
	maps.Copy(m, extra)
	return m
}

type panelArgs struct {
	Action, Name, Title, Kind, Text, Owner, Target string
	Items, Targets                                 []string
	Value, Max                                     float64
	Pin                                            bool
}

// panelCall serves fleet_sidepane for owner; admin (the admiral) may
// remove another owner's panel.
func (s *Server) panelCall(owner string, admin bool, raw json.RawMessage) (string, error) {
	var a panelArgs
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &a); err != nil {
			return "", fmt.Errorf("bad arguments: %w", err)
		}
	}
	switch strings.TrimPrefix(a.Action, "panel_") {
	case "put":
		p, err := panels.Put(s.F.Home, panels.Panel{Owner: owner, Name: a.Name, Title: a.Title, Kind: a.Kind,
			Text: a.Text, Items: a.Items, Done: a.Value, Total: a.Max, Pin: a.Pin, Target: a.Target, Targets: a.Targets}, time.Now())
		if err != nil {
			return "", err
		}
		return "panel " + p.Name + " is in the side column" + s.openPanels(), nil
	case "remove":
		if err := need(a.Name, "name"); err != nil {
			return "", err
		}
		of := owner
		if admin && a.Owner != "" {
			of = a.Owner
		}
		if err := panels.Remove(s.F.Home, of, a.Name); err != nil {
			return "", err
		}
		return "panel " + a.Name + " of " + of + " removed", nil
	case "list":
		return renderPanelList(s.F.Home)
	}
	return "", errors.New("action must be put, remove or list")
}

func renderPanelList(home string) (string, error) {
	ps, err := panels.List(home)
	if err != nil || len(ps) == 0 {
		return "no panels", err
	}
	var b strings.Builder
	b.WriteString("owner | name | kind | pinned | updated\n")
	for _, p := range ps {
		fmt.Fprintf(&b, "%s | %s | %s | %t | %s\n", p.Owner, p.Name, p.Kind, p.Pin, p.Updated.Local().Format("15:04:05"))
	}
	return b.String(), nil
}

// openPanels opens the panels side pane when it is not open at all; a pane
// the user took off the wall stays off. A failure only notes it.
func (s *Server) openPanels() string { return s.ensurePane(sidepane.PanelsView) }

// openDeck opens the deck side pane the same way, when a new card reaches
// the deck: an agent's question or block to the admiral, or an admiral's
// ask (ADR-305).
func (s *Server) openDeck() { s.ensurePane(sidepane.DeckView) }

// ensurePane opens side pane name when it is not open at all and says so;
// a failure is only logged.
func (s *Server) ensurePane(name string) string {
	msg, opened, err := sidepane.Ensure(s.F.T, s.wall(), fleet.Session, s.F.Exe, name)
	if err != nil {
		logx.For("mcp").Warn("open side pane", "view", name, "err", err)
		return ""
	}
	if opened {
		return " (" + msg + ")"
	}
	return ""
}

// wall is the server's wall, or the fleet session's.
func (s *Server) wall() *wall.Wall {
	if s.W != nil {
		return s.W
	}
	return wall.New(s.F.T, fleet.Session)
}

// wallOrPanel serves fleet_wall, whose panel_* actions are the admiral's
// fleet_sidepane, on panels it owns as admiral.<name>.
func (s *Server) wallOrPanel(_ string, a args, raw json.RawMessage) (string, error) {
	if strings.HasPrefix(a.Action, "panel_") {
		return s.panelCall(panels.AdmiralOwner(cmp.Or(s.Admiral, "main")), true, raw)
	}
	return s.wallCall(a)
}
