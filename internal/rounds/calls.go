package rounds

import (
	"bufio"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/page"
	"github.com/sturlabragason/fleet/internal/supervisor"
)

// Call is one decision an agent made on its own, for the Monday list.
type Call struct {
	At   time.Time
	Ctx  string // the user's context; "" is general
	Who  string // agent, or "admiral"
	Text string
	Undo string // "" when none was given
}

// undoRe finds the undo in a decision line: "(undo: …)", "Undo: …".
var undoRe = regexp.MustCompile(`(?i)[(;,.]?\s*\bundo\b\s*[:=-]\s*`)

// LogCalls reads the decision: lines of decisions.log from from up to to,
// without the user's own calls (UserCall). ctxOf places a line: by its
// agent tag, else by an agent it names; "" leaves it general.
func LogCalls(home string, from, to time.Time, user string, ctxOf func(agent string) string) ([]Call, error) {
	f, err := os.Open(filepath.Join(home, "decisions.log"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read decisions log: %w", err)
	}
	defer f.Close()
	mine := UserCall(user)
	var out []Call
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		c, ok := parseLogCall(sc.Text())
		if !ok || c.At.Before(from) || !c.At.Before(to) || mine.MatchString(c.Text) {
			continue
		}
		if ctxOf != nil {
			c.Ctx = placeCall(c, ctxOf)
		}
		out = append(out, c)
	}
	return out, sc.Err()
}

// UserCall matches a decision the user made that the log records: it
// starts with the user, names the user with a time ("Sturla 12:07",
// "Sturla 27.11 11:07") or says the user said, approved, picked and so
// on. A line that only mentions the user ("because the user is away") is
// the agent's call. PROPOSED by us.
func UserCall(user string) *regexp.Regexp {
	who := `the user|user`
	if user != "" {
		who = regexp.QuoteMeta(user) + `|` + who
	}
	return regexp.MustCompile(`(?i)^(` + who + `)\b|\b(` + who + `)('s)?\s+(\d{1,2}\.\d{1,2}\s+)?\d{1,2}[.:]\d{2}\b|\b(` + who +
		`)\s+(said|says|approved|picked|chose|decided|wants|wanted|asked|allowed|paused|confirmed|agreed|accepted|rejected|answered)\b`)
}

// placeCall is a call's context: its agent's, else that of the first
// agent its text names.
func placeCall(c Call, ctxOf func(string) string) string {
	if c.Who != "admiral" {
		if x := ctxOf(c.Who); x != "" {
			return x
		}
	}
	for _, w := range strings.FieldsFunc(strings.ToLower(c.Text), func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-'
	}) {
		if x := ctxOf(strings.Trim(w, "-")); x != "" {
			return x
		}
	}
	return ""
}

// parseLogCall reads "2006-01-02T15:04 [@adm ][agent ]decision: text".
func parseLogCall(l string) (Call, bool) {
	ts, rest, ok := strings.Cut(l, " ")
	t, err := time.ParseInLocation("2006-01-02T15:04", ts, time.Local)
	if !ok || err != nil {
		return Call{}, false
	}
	if strings.HasPrefix(rest, "@") {
		_, rest, _ = strings.Cut(rest, " ")
	}
	rest = supervisor.CutScope(rest)
	c := Call{At: t, Who: "admiral"}
	if strings.HasPrefix(rest, "[") {
		if i := strings.Index(rest, "] "); i > 0 {
			c.Who, rest = rest[1:i], rest[i+2:]
		}
	}
	text, ok := strings.CutPrefix(rest, "decision:")
	if !ok {
		return Call{}, false
	}
	c.Text, c.Undo = splitUndo(strings.TrimSpace(text))
	return c, c.Text != ""
}

// splitUndo cuts the undo off a decision text.
func splitUndo(s string) (text, undo string) {
	loc := undoRe.FindStringIndex(s)
	if loc == nil {
		return s, ""
	}
	undo = strings.TrimRight(strings.TrimSpace(s[loc[1]:]), ").")
	return strings.TrimSpace(s[:loc[0]]), undo
}

// logEntry is the part of a per-context decision log line (agent-hub
// decision-page `brief log`) the list needs.
type logEntry struct {
	At        time.Time `json:"at"`
	Ctx       string    `json:"ctx"`
	Project   string    `json:"project"`
	Title     string    `json:"title"`
	Pick      string    `json:"pick"`
	DecidedBy string    `json:"decided_by"`
	Undo      string    `json:"undo"`
}

// BriefCalls reads home/decisions/<ctx>/<project>.jsonl: the entries an
// agent decided (decided_by agent:<name>) from from up to to.
func BriefCalls(home string, from, to time.Time) ([]Call, error) {
	files, _ := filepath.Glob(filepath.Join(home, "decisions", "*", "*.jsonl")) // the pattern is valid
	var out []Call
	for _, p := range files {
		data, err := os.ReadFile(p)
		if err != nil {
			return out, fmt.Errorf("read %s: %w", p, err)
		}
		for l := range strings.SplitSeq(string(data), "\n") {
			var e logEntry
			if json.Unmarshal([]byte(l), &e) != nil || e.At.Before(from) || !e.At.Before(to) {
				continue
			}
			who, ok := strings.CutPrefix(e.DecidedBy, "agent:")
			if !ok {
				continue
			}
			text := e.Title + ": " + e.Pick
			if e.Project != "" {
				text = e.Project + ": " + text
			}
			out = append(out, Call{At: e.At.Local(), Ctx: cmp.Or(e.Ctx, filepath.Base(filepath.Dir(p))), Who: who, Text: text, Undo: e.Undo})
		}
	}
	return out, nil
}

// General is the context of calls fleet can't place.
const General = "general"

// ByCtx groups calls by context, each newest first, contexts by name.
func ByCtx(calls []Call) (ctxs []string, by map[string][]Call) {
	by = map[string][]Call{}
	for _, c := range calls {
		k := cmp.Or(c.Ctx, General)
		by[k] = append(by[k], c)
	}
	for k, cs := range by {
		slices.SortFunc(cs, func(a, b Call) int { return b.At.Compare(a.At) })
		ctxs = append(ctxs, k)
	}
	slices.Sort(ctxs)
	return ctxs, by
}

// CallsPage is the artifact name of ctx's list.
func CallsPage(ctx string) string {
	s := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' {
			return r
		}
		return '-'
	}, strings.ToLower(ctx))
	return "calls-" + strings.Trim(s, "-")
}

// maxCallWords cuts a long decision line in the table; the log has it whole.
const maxCallWords = 60

// CallsBrief is ctx's Monday page: every call in a table with its undo.
func CallsBrief(ctx string, calls []Call, from, to time.Time) page.Brief {
	noUndo := 0
	rows := make([][]string, 0, len(calls))
	for _, c := range calls {
		undo := c.Undo
		if undo == "" {
			undo, noUndo = "none given: ask the admiral", noUndo+1
		}
		rows = append(rows, []string{c.At.Format("Mon 02 Jan 15:04"), c.Who, plain(words(c.Text, maxCallWords)), plain(words(undo, maxCallWords))})
	}
	b := page.Brief{
		Page:  CallsPage(ctx),
		Kind:  "report",
		Title: fmt.Sprintf("%s: %d calls agents made on their own, %s to %s", ctx, len(calls), from.Format("2 Jan"), to.AddDate(0, 0, -1).Format("2 Jan")),
		Date:  to.Format(time.DateOnly),
		Summary: page.Summary{
			Answer: "Each row is a call an agent made without asking you, and how to undo it [1]. Nothing to do unless one is wrong: tell the admiral which one to undo.",
		},
		Sections: []page.Section{{
			Heading: "Calls, newest first",
			Table:   &page.Table{Columns: []string{"When", "Who", "Call", "Undo"}, Rows: rows},
		}},
		Sources: []page.Source{{ID: 1, Title: "fleet decisions log", Quote: "decision: lines agents and the admiral wrote with fleet_note, and agent calls in the per-context decision logs"}},
	}
	if noUndo > 0 {
		b.Summary.Points = []string{fmt.Sprintf("%d of them name no undo.", noUndo)}
	}
	return b
}

// plain keeps a line's own brackets from reading as a [n] cite.
func plain(s string) string { return strings.NewReplacer("[", "(", "]", ")").Replace(s) }

func words(s string, n int) string {
	w := strings.Fields(s)
	if len(w) <= n {
		return strings.Join(w, " ")
	}
	return strings.Join(w[:n], " ") + " …"
}
