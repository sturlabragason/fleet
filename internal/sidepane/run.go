package sidepane

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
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
var st struct{ ok, err, warn, dim, head, title style }

func loadStyles() {
	st.ok, st.err, st.warn = fg(theme.Working), fg(theme.Error).Bold(true), fg(theme.Waiting)
	st.dim, st.head, st.title = fg(theme.Muted), fg(theme.Text).Bold(true), fg(theme.Supervisor).Bold(true)
}

func fg(c string) style { return lipgloss.NewStyle().Foreground(lipgloss.Color(c)) }

func clip(s string, n int) string { return ansi.Truncate(s, n, "…") }

// Size reports the pane's width and height.
type Size func() (w, h int)

// Run draws v every cfg.Every and on resize until ctx ends. home is the
// fleet home, for the present-mode check (ADR-200).
func Run(ctx context.Context, out io.Writer, v View, cfg Config, home string, size Size) error {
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
	for {
		w, h := size()
		fmt.Fprint(out, "\x1b[H\x1b[2J"+Frame(ctx, v, cfg, home, time.Now(), w, h))
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		case <-winch:
		}
	}
}

// Frame is one screen of v: a title line, then the body cut to h rows, or
// only the title while the user presents.
func Frame(ctx context.Context, v View, cfg Config, home string, now time.Time, w, h int) string {
	if w < stripBelow {
		return strip(v.Name, h)
	}
	title := st.title.Render("▤ "+v.Title) + st.dim.Render(" · "+now.Format("Mon 2 Jan 15:04")+" · every "+every(cfg.Every))
	title = clip(title, w)
	if why := browser.Presenting(ctx, home, browser.Detect); why != "" {
		return title + "\n\n" + st.dim.Render("hidden while presenting ("+why+")")
	}
	body, err := v.Render(ctx, Req{Config: cfg, Home: home, Now: now, Width: w})
	if err != nil {
		logx.For("sidepane").Warn("render", "view", v.Name, "err", err)
		body = st.err.Render(err.Error())
	}
	return title + "\n" + fit(body, w, h-1)
}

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

// fit cuts body to rows lines of at most w columns, saying how many it left out.
func fit(body string, w, rows int) string {
	lines := strings.Split(strings.TrimRight(body, "\n"), "\n")
	for i, l := range lines {
		lines[i] = clip(l, w)
	}
	if rows > 0 && len(lines) > rows {
		more := len(lines) - rows + 1
		lines = append(lines[:rows-1], st.dim.Render(fmt.Sprintf("… %d more lines", more)))
	}
	return strings.Join(lines, "\n")
}
