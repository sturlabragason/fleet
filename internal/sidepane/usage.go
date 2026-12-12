package sidepane

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/sturlabragason/fleet/internal/capacity"
	"github.com/sturlabragason/fleet/internal/theme"
)

// The usage view (ADR-330): one ribbon row per account or model group. The
// 5-hour window fills the row in the main colour, the weekly one in the
// secondary colour (Copilot's month, marked m, takes the weekly place),
// the shorter drawn on top so both ends show; a window
// at 80 % turns amber, at 95 % red. It reads capacity.json, which the
// resident poll writes; it never asks a vendor itself.
func init() {
	Register(View{Name: "usage", Title: "usage", Line: "5-hour and weekly limits per account, as ribbons",
		Defaults: Config{Every: 30 * time.Second}, Render: renderUsage})
}

// usageStale is when a meter is too old to colour: the poll stopped or
// the reader fails.
const usageStale = time.Hour

// meterRow is one ribbon: a label and its used percents, -1 for a window
// the source does not have.
type meterRow struct {
	label      string
	hour, week float64
	month      bool // week holds a monthly allowance (Copilot)
	stale      bool
}

func renderUsage(_ context.Context, r Req) (string, error) {
	rows := usageRows(capacity.Load(r.Home).Meters, r.Now)
	if len(rows) == 0 {
		return st.dim.Render("no usage read yet: set usagebar on an [account.*], or add [burn] profiles") + "\n", nil
	}
	var sb strings.Builder
	for _, m := range rows {
		sb.WriteString(ribbon(m, r.Width) + "\n")
	}
	return sb.String(), nil
}

// usageRows is a row per meter, one per model group when a tool has
// several, by name.
func usageRows(meters map[string]capacity.Meter, now time.Time) []meterRow {
	var rows []meterRow
	for _, name := range slices.Sorted(maps.Keys(meters)) {
		m := meters[name]
		byGroup := map[string]*meterRow{}
		var groups []string
		for _, w := range m.Windows {
			row, ok := byGroup[w.Group]
			if !ok {
				row = &meterRow{label: groupLabel(name, w.Group), hour: -1, week: -1, stale: now.Sub(m.At) > usageStale}
				byGroup[w.Group] = row
				groups = append(groups, w.Group)
			}
			switch w.Kind {
			case "5h":
				row.hour = max(row.hour, w.Used)
			case "weekly":
				row.week = max(row.week, w.Used)
			case "month":
				row.week, row.month = w.Used, true
			}
		}
		slices.Sort(groups)
		for _, g := range groups {
			rows = append(rows, *byGroup[g])
		}
	}
	return rows
}

// groupLabel is "agy gemini" for agy's "Gemini Models" group.
func groupLabel(name, group string) string {
	g := strings.ToLower(strings.TrimSpace(group))
	if g == "" {
		return name
	}
	g = strings.TrimSuffix(g, " models")
	g = strings.ReplaceAll(g, " and ", "+")
	return name + " " + strings.ReplaceAll(g, " ", "-")
}

// pctText is "25" or "—" for a window the source lacks.
func pctText(p float64) string {
	if p < 0 {
		return "—"
	}
	return fmt.Sprintf("%.0f", min(p, 100))
}

// ribbon draws m as width cells: the label left, "h·w" right, the
// background filled to each window. Under 8 columns (the folded strip)
// it is colour only.
func ribbon(m meterRow, width int) string {
	width = max(width, 1)
	nums := pctText(m.hour) + "·" + pctText(m.week)
	if m.month {
		nums += "m"
	}
	text := ""
	if width >= 8 {
		lw := max(width-lipgloss.Width(nums)-3, 1)
		text = " " + fmt.Sprintf("%-*s", lw, clip(m.label, lw)) + " " + nums + " "
	}
	cells := []rune(text)
	for len(cells) < width {
		cells = append(cells, ' ')
	}
	cells = cells[:width]
	if m.stale {
		return st.dim.Render(string(cells))
	}
	type layer struct {
		n  int
		bg string
	}
	fill := func(p float64) int { return int(float64(width)*min(max(p, 0), 100)/100 + 0.5) }
	ls := []layer{
		{fill(m.hour), cmp.Or(alarm(m.hour, theme.Waiting, theme.Error), theme.Overlay1)},
		{fill(m.week), cmp.Or(alarm(m.week, theme.WaitingAlt, theme.Stuck), theme.Surface2)},
	}
	slices.SortFunc(ls, func(a, b layer) int { return cmp.Compare(b.n, a.n) })
	bgAt := func(i int) string {
		bg := theme.Surface0
		for _, l := range ls {
			if i < l.n {
				bg = l.bg
			}
		}
		return bg
	}
	var sb strings.Builder
	for i := 0; i < width; {
		bg := bgAt(i)
		j := i + 1
		for j < width && bgAt(j) == bg {
			j++
		}
		fgc := theme.Text
		if bg != theme.Surface0 && bg != theme.Surface2 {
			fgc = theme.Base
		}
		sb.WriteString(lipgloss.NewStyle().Background(lipgloss.Color(bg)).Foreground(lipgloss.Color(fgc)).Render(string(cells[i:j])))
		i = j
	}
	return sb.String()
}

// alarm is warn or err for a window at its warning levels, "" when calm.
func alarm(used float64, warn, err string) string {
	switch capacity.Level(used) {
	case 2:
		return err
	case 1:
		return warn
	}
	return ""
}
