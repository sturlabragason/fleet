package keys

import (
	"strings"

	"github.com/sturlabragason/fleet/internal/logo"
)

// Viewer is the help list on screen, shared by the tmux Alt-? popup and the
// overview's ? overlay: it scrolls when the list is taller than the space,
// and / types a filter. Keys are Bubble Tea key strings ("up", "pgdown").
type Viewer struct {
	View   View
	Filter string
	Typing bool // the filter line has the keyboard
	off    int
	maxOff int // last offset at the last Render
	page   int // body rows at the last Render
}

// Key handles one key press and reports whether the viewer closed.
func (v *Viewer) Key(k string) (closed bool) {
	if k == "ctrl+c" {
		return true
	}
	if v.Typing {
		v.typeKey(k)
		return false
	}
	switch k {
	case "/":
		v.Typing = true
	case "esc":
		if v.Filter == "" {
			return true
		}
		v.Filter, v.off = "", 0
	case "q", "?":
		return true
	case "up", "k":
		v.Scroll(-1)
	case "down", "j":
		v.Scroll(1)
	case "pgup":
		v.Scroll(-max(v.page-1, 1))
	case "pgdown", "space":
		v.Scroll(max(v.page-1, 1))
	case "home", "g":
		v.off = 0
	case "end", "G":
		v.off = v.maxOff
	}
	return false
}

// typeKey edits the filter as it is typed; the list follows each key.
func (v *Viewer) typeKey(k string) {
	switch k {
	case "esc":
		v.Typing, v.Filter = false, ""
	case "enter", "down", "up":
		v.Typing = false
	case "backspace":
		r := []rune(v.Filter)
		v.Filter = string(r[:max(len(r)-1, 0)])
	case "space":
		v.Filter += " "
	default:
		if r := []rune(k); len(r) == 1 && len([]rune(v.Filter)) < 40 {
			v.Filter += k
		}
	}
	v.off = 0
}

// Scroll moves the list by d lines, clamped at the last Render's bounds.
func (v *Viewer) Scroll(d int) { v.off = min(max(v.off+d, 0), v.maxOff) }

// Offset is the first list line shown.
func (v *Viewer) Offset() int { return v.off }

// Render is the viewer at w×h: the list (two columns when w fits them, the
// fleet mark above it when there is room) and a status line at the bottom
// with the filter, which way more keys are, and how to close.
func (v *Viewer) Render(w, h int, st Styles) []string {
	h = max(h, 1)
	body := Lines(v.View, w, v.Filter, st)
	if len(body) == 0 {
		body = []string{st.Desc("no key matches “" + v.Filter + "”")}
	}
	v.page = max(h-1, 1)
	v.maxOff = max(len(body)-v.page, 0)
	v.off = min(v.off, v.maxOff)
	if v.Filter == "" && !v.Typing {
		body = logo.Head(body, w, v.page)
	}
	end := min(v.off+v.page, len(body))
	out := append([]string{}, body[v.off:end]...)
	return append(out, st.Dim(v.status(end < len(body))))
}

// status is the bottom line.
func (v *Viewer) status(more bool) string {
	var items []string
	switch {
	case v.Typing:
		items = append(items, "/"+v.Filter+"▏", "⏎ keep", "Esc clear")
	case v.Filter != "":
		items = append(items, "filter: "+v.Filter, "Esc clears", "/ edit")
	default:
		items = append(items, "/ filter")
	}
	if v.off > 0 {
		items = append(items, "↑ more")
	}
	if more {
		items = append(items, "↓ more")
	}
	if v.maxOff > 0 {
		items = append(items, "↑↓ PgUp/PgDn scroll")
	}
	if !v.Typing {
		items = append(items, "q close")
	}
	return strings.Join(items, sep)
}
