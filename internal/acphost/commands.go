package acphost

import (
	"slices"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"

	"github.com/sturlabragason/fleet/internal/acp"
)

// The slash-command menu (ADR-230): the agent lists its commands in an
// available_commands_update, and while the box holds "/" and the start of a
// name the pane lists the commands that match above the box. Up and Down
// choose, Tab completes, Enter completes and sends a command that takes no
// input, Esc closes the menu. The prompt goes out as typed: ACP runs a
// command when a prompt's text starts with "/name".

// maxMenu is the most commands the menu shows at once.
const maxMenu = 6

// cmdMenu is the menu's state; the view holds it under its lock.
type cmdMenu struct {
	cmds  []acp.Command // the latest list the agent sent
	q     string        // the query sel and shut are for
	sel   int           // the chosen match
	shut  bool          // Esc closed the menu for q
	shown bool          // the last frame drew the menu
}

// slashWord is the command word the box starts with, without its "/", and
// the index just past it. ok is false unless the box starts with "/", the
// cursor is in that word, and the line being typed is not one from history.
func (e *editor) slashWord() (q string, end int, ok bool) {
	if len(e.buf) == 0 || e.buf[0] != '/' || e.hidx < len(e.hist) {
		return "", 0, false
	}
	end = 1
	for end < len(e.buf) && !unicode.IsSpace(e.buf[end]) {
		if isPasteRune(e.buf[end]) {
			return "", 0, false
		}
		end++
	}
	if e.pos < 1 || e.pos > end {
		return "", 0, false
	}
	return string(e.buf[1:end]), end, true
}

// completeWord replaces buf[:end] with word and a space and puts the
// cursor after them.
func (e *editor) completeWord(end int, word string) {
	w := []rune(word)
	rest := e.buf[end:]
	if len(rest) == 0 || rest[0] != ' ' {
		rest = append([]rune{' '}, rest...)
	}
	e.buf = append(w, rest...)
	e.pos = len(w) + 1
}

// matchCommands is the command named q, then those whose name starts with
// q, then those that contain it, ignoring case, each in the agent's order:
// "/task" Enter runs task, not a task-notes listed before it.
func matchCommands(cmds []acp.Command, q string) []acp.Command {
	q = strings.ToLower(q)
	var exact, pre, mid []acp.Command
	for _, c := range cmds {
		n := strings.ToLower(c.Name)
		switch {
		case n == q:
			exact = append(exact, c)
		case strings.HasPrefix(n, q):
			pre = append(pre, c)
		case strings.Contains(n, q):
			mid = append(mid, c)
		}
	}
	return slices.Concat(exact, pre, mid)
}

// matches is what the menu lists for the box now, and the end of the
// command word; nil when it is closed.
func (m *cmdMenu) matches(e *editor) ([]acp.Command, int) {
	q, end, ok := e.slashWord()
	if !ok || len(m.cmds) == 0 {
		m.q, m.sel, m.shut = "", 0, false
		return nil, 0
	}
	if q != m.q {
		m.q, m.sel, m.shut = q, 0, false
	}
	if m.shut {
		return nil, 0
	}
	ms := matchCommands(m.cmds, q)
	m.sel = min(max(m.sel, 0), max(len(ms)-1, 0))
	return ms, end
}

// move changes the chosen match by d, wrapping; false when closed.
func (m *cmdMenu) move(e *editor, d int) bool {
	ms, _ := m.matches(e)
	if len(ms) == 0 {
		return false
	}
	m.sel = ((m.sel+d)%len(ms) + len(ms)) % len(ms)
	return true
}

// close is Esc: false when the menu was not open.
func (m *cmdMenu) close(e *editor) bool {
	ms, _ := m.matches(e)
	if len(ms) == 0 {
		return false
	}
	m.shut = true
	return true
}

// complete puts the chosen command into the box. It reports whether the
// key is used up: Tab always is; Enter is not for a command that takes no
// input, so the box is then sent as completed.
func (m *cmdMenu) complete(e *editor, enter bool) bool {
	ms, end := m.matches(e)
	if len(ms) == 0 {
		return false
	}
	c := ms[m.sel]
	e.completeWord(end, "/"+c.Name)
	return !enter || c.Input != nil
}

// setCommands keeps the agent's latest command list, names without a
// leading "/" and text safe to draw.
func (v *view) setCommands(cs []acp.Command) {
	out := make([]acp.Command, 0, len(cs))
	for _, c := range cs {
		c.Name = clean(strings.TrimPrefix(strings.TrimSpace(c.Name), "/"))
		if c.Name == "" || strings.ContainsFunc(c.Name, unicode.IsSpace) {
			continue
		}
		c.Description = clean(firstLine(c.Description))
		if c.Input != nil {
			c.Input = &acp.CommandInput{Hint: clean(firstLine(c.Input.Hint))}
		}
		out = append(out, c)
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.menu.cmds = out
	v.draw()
}

// menuKey runs fn on the menu when it lists something and marks the box
// for drawing. A menu the last frame did not draw (a pane too small, keys
// that came in one read) takes no keys: they do what they do without it.
func (v *view) menuKey(fn func(*cmdMenu, *editor) bool) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	if ms, _ := v.menu.matches(&v.ed); !v.menu.shown || len(ms) == 0 {
		return false
	}
	v.dirty = true // the box changes even when Enter goes on to send it
	return fn(&v.menu, &v.ed)
}

func (v *view) menuMove(d int) bool {
	return v.menuKey(func(m *cmdMenu, e *editor) bool { return m.move(e, d) })
}

func (v *view) menuClose() bool { return v.menuKey((*cmdMenu).close) }

// menuComplete is Tab (enter false) or Enter on the menu; see complete.
func (v *view) menuComplete(enter bool) bool {
	return v.menuKey(func(m *cmdMenu, e *editor) bool { return m.complete(e, enter) })
}

// menuRows draws the menu for a pane w wide and h high: one row per match
// around the chosen one, "/name hint" in a column, then the description.
// Caller holds mu.
func (v *view) menuRows(w, h int) []string {
	v.menu.shown = false
	if h < 8 {
		return nil
	}
	ms, _ := v.menu.matches(&v.ed)
	if len(ms) == 0 {
		return nil
	}
	v.menu.shown = true
	pl := v.pal
	n := min(len(ms), maxMenu, max(h/4, 2))
	top := min(max(v.menu.sel-n+1, 0), len(ms)-n)
	col := 0
	for _, c := range ms[top : top+n] {
		col = max(col, ansi.StringWidth("/"+c.Name+cmdHint(c)))
	}
	col = min(col, w/2)
	out := make([]string, 0, n)
	for i, c := range ms[top : top+n] {
		mark, name, band := "  ", sty{fg: pl.text}, ""
		if top+i == v.menu.sel {
			mark, name, band = glyphYou+" ", sty{fg: pl.you, bold: true}, pl.band
		}
		segs := []seg{{" " + mark, sty{fg: pl.you, bold: true}}, {"/" + c.Name, name}}
		hint := cmdHint(c)
		if hint != "" {
			segs = append(segs, seg{hint, sty{fg: pl.faint}})
		}
		pad := max(col-ansi.StringWidth("/"+c.Name+hint), 0)
		segs = append(segs, seg{strings.Repeat(" ", pad+2) + c.Description, sty{fg: pl.dim}})
		out = append(out, v.paintLine(segLine{segs: clipSegs(segs, w), band: band}, w))
	}
	return out
}

// cmdHint is " " and the command's input hint, or "" when it has none.
func cmdHint(c acp.Command) string {
	if c.Input == nil || c.Input.Hint == "" {
		return ""
	}
	return " " + c.Input.Hint
}
