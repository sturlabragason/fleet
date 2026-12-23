package sidepane

import (
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"slices"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/sturlabragason/fleet/internal/browser"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/theme"
)

type style = lipgloss.Style

// st is the views' palette; plain until loadStyles reads the active theme
// (main sets the theme after package init).
var st struct{ ok, err, warn, dim, head, title, link, button, pressed style }

func loadStyles() {
	st.ok, st.err, st.warn = fg(theme.Working), fg(theme.Error).Bold(true), fg(theme.Waiting)
	st.dim, st.head, st.title = fg(theme.Muted), fg(theme.Text).Bold(true), fg(theme.Supervisor).Bold(true)
	st.link, st.button = fg(theme.Select), fg(theme.Select).Bold(true)
	st.pressed = st.button.Reverse(true)
}

func fg(c string) style { return lipgloss.NewStyle().Foreground(lipgloss.Color(c)) }

func clip(s string, n int) string { return ansi.Truncate(s, n, "…") }

// Size reports the pane's width and height.
type Size func() (w, h int)

// CloseTarget closes the side pane it is activated in: q, or a click on
// the [x] at the end of the title (ADR-336). The pane's activator runs it.
const CloseTarget = "sidepane:close"

// closeKey closes a side pane unless its view takes q itself.
const closeKey = 'q'

func withClose(keys map[byte]string) map[byte]string {
	out := map[byte]string{closeKey: CloseTarget}
	maps.Copy(out, keys)
	return out
}

// Run draws v every cfg.Every and on resize until ctx ends. home is the
// fleet home, for the present-mode check (ADR-200). With in and act set,
// q or a click on the title's [x] closes the pane, and in a view with rows
// the user can activate a row's target (ADR-287): a click, or j/k (or the
// arrows) to select and Enter; a click on a button or one of the view's
// Keys activates its target.
func Run(ctx context.Context, out io.Writer, in io.Reader, act Activate, v View, cfg Config, home string, size Size) error {
	tick := time.NewTicker(cfg.Every)
	defer tick.Stop()
	winch := make(chan os.Signal, 1)
	if len(resize) > 0 { // Notify with none would relay every signal
		signal.Notify(winch, resize...)
	}
	defer signal.Stop(winch)
	loadStyles()
	fmt.Fprint(out, "\x1b[?25l") // no cursor in a view
	defer fmt.Fprint(out, "\x1b[?25h")
	var keys <-chan []event
	if in != nil && act != nil {
		fmt.Fprint(out, mouseOn)
		defer fmt.Fprint(out, mouseOff)
		keys = readEvents(in)
	}
	s := session{ui: UI{Sel: -1}, act: act, keys: withClose(v.Keys), done: make(chan string, 1)}
	for {
		w, h := size()
		s.draw(ctx, out, v, cfg, home, w, h)
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		case <-winch:
		case evs, ok := <-keys:
			if !ok {
				keys = nil
			}
			for i, e := range evs {
				if e.kind == evQuit {
					return nil
				}
				if s.stale { // keys after a fold in one read act on the folded rows
					s.draw(ctx, out, v, cfg, home, w, h)
				}
				s.handle(ctx, inBatch(s.typing != nil, e, i < len(evs)-1))
			}
		case msg := <-s.done:
			s.busy, s.ui.Pressed = false, ""
			s.note(msg)
		}
	}
}

// Frame is one screen of v: a title line, then the body cut to h rows, or
// only the title while the user shares the screen or turned present on; a
// call alone keeps the body. ui marks the selected row and
// puts its hint on the last line.
func Frame(ctx context.Context, v View, cfg Config, home string, now time.Time, w, h int, ui UI) Screen {
	if w < stripBelow {
		return Screen{Text: strip(v.Name, h)}
	}
	title, closeHit := titleLine(v, cfg, now, w)
	if why := browser.Presenting(ctx, home, detect); why != "" && !strings.HasPrefix(why, browser.CallPrefix) {
		return Screen{Text: title + "\n\n" + st.dim.Render("hidden while presenting ("+why+")"), Hits: [][]Hit{closeHit}}
	}
	rows, err := v.rows(ctx, Req{Config: cfg, Home: home, Now: now, Width: w, Sel: ui.SelID, Pressed: ui.Pressed})
	if err != nil {
		logx.For("sidepane").Warn("render", "view", v.Name, "err", err)
		rows = []Row{{Text: st.err.Render(err.Error())}}
	}
	bodyH := h - 1
	if ui.Hint != "" {
		bodyH--
	}
	fr := drawRows(rows, ui, w)
	hits := fr.hits
	lines, idx, top := fit(fr.lines, fr.idx, fr.sel, w, bodyH)
	hits = hits[top : top+len(lines)]
	if top+len(lines) < len(rows) {
		hits[len(hits)-1] = nil // the "… more lines" line
	}
	sc := Screen{Text: strings.Join(append([]string{title}, lines...), "\n"), Line: append([]int{-1}, idx...),
		Hits: append([][]Hit{closeHit}, hits...), Targets: fr.targets, Keys: fr.keys, IDs: fr.ids, Sel: fr.sel}
	if ui.Hint != "" {
		sc.Text += "\n" + clip(st.warn.Render(strings.ReplaceAll(ui.Hint, "\n", " ")), w)
		sc.Line = append(sc.Line, -1)
	}
	return sc
}

// closeMark is the title's close button, at its right end.
const closeMark = "[x]"

// titleLine is the view's title, its refresh and, at the right end, the
// [x] that closes the pane.
func titleLine(v View, cfg Config, now time.Time, w int) (string, []Hit) {
	title := st.title.Render("▤ "+v.Title) + st.dim.Render(" · "+now.Format("Mon 2 Jan 15:04")+" · every "+every(cfg.Every))
	cw := ansi.StringWidth(closeMark)
	title = clip(title, w-cw-1)
	x := w - cw
	title += strings.Repeat(" ", max(x-ansi.StringWidth(title), 1)) + st.dim.Render(closeMark)
	return title, []Hit{{X0: x, X1: w, Target: CloseTarget, Label: "close"}}
}

// detect finds a screen share; tests stub it.
var detect browser.Detector = browser.Detect

// stripBelow is the width under which a view draws as a folded strip.
const stripBelow = 8

// strip is the folded column (ADR-261): the view's name down the pane.
func strip(name string, h int) string {
	rows := []string{st.title.Render("▤")}
	for _, r := range name {
		if len(rows) >= h {
			break
		}
		rows = append(rows, st.dim.Render(string(r)))
	}
	return strings.Join(rows, "\n")
}

// every is a refresh interval as 30s or 5m.
func every(d time.Duration) string {
	if d >= time.Minute && d%time.Minute == 0 {
		return fmt.Sprintf("%dm", d/time.Minute)
	}
	return fmt.Sprintf("%ds", d/time.Second)
}

// fit cuts lines to rows lines of at most w columns, saying how many it left
// out, and scrolls so the selected target's line stays in view. idx runs
// alongside lines; top is how many lines the scroll dropped.
func fit(lines []string, idx []int, sel, w, rows int) (_ []string, _ []int, top int) {
	if i := slices.Index(idx, sel); sel >= 0 && rows > 1 && i >= rows-1 {
		top = i - (rows - 2)
		lines, idx = lines[top:], idx[top:]
	}
	for i, l := range lines {
		lines[i] = clip(l, w)
	}
	if rows > 0 && len(lines) > rows {
		more := len(lines) - rows + 1
		lines = append(lines[:rows-1:rows-1], st.dim.Render(fmt.Sprintf("… %d more lines", more)))
		idx = append(idx[:rows-1:rows-1], -1)
	}
	return lines, idx, top
}
