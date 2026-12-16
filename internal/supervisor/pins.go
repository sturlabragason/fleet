package supervisor

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/fsx"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/routes"
	"github.com/sturlabragason/fleet/internal/sysx"
)

// Scoped pins (ADR-241): a pin may name a topic (a route) and an end date,
// written as `[topic:NAME until:YYYY-MM-DD]` after the timestamp and the
// `@admiral`. Lines without it are global pins with no end, as before.

func archivePath(home string) string { return filepath.Join(home, "pinned.archive.log") }

// Pin is one line of pinned.log with its scope.
type Pin struct {
	Line  string
	Topic string // route name; "" for a global pin
	Until string // YYYY-MM-DD, last day shown; "" for no end
}

// PinScope is the optional topic and end date of a new pin.
type PinScope struct{ Topic, Until string }

// Check rejects a topic or end date fleet cannot use (ADR-241).
func (sc PinScope) Check() error {
	if sc.Topic != "" && !routes.ValidName(sc.Topic) {
		return fmt.Errorf("topic %q: want a route name (lowercase letters, digits, - and _)", sc.Topic)
	}
	if sc.Until != "" {
		if _, err := time.Parse("2006-01-02", sc.Until); err != nil {
			return fmt.Errorf("until %q: want a date YYYY-MM-DD", sc.Until)
		}
	}
	return nil
}

func (sc PinScope) marker() string {
	var p []string
	if sc.Topic != "" {
		p = append(p, "topic:"+sc.Topic)
	}
	if sc.Until != "" {
		p = append(p, "until:"+sc.Until)
	}
	if len(p) == 0 {
		return ""
	}
	return "[" + strings.Join(p, " ") + "] "
}

// ParsePin reads a pinned.log line's scope marker, if any.
func ParsePin(line string) Pin {
	p := Pin{Line: line}
	_, rest, _ := strings.Cut(line, " ")
	if strings.HasPrefix(rest, "@") {
		_, rest, _ = strings.Cut(rest, " ")
	}
	after := CutScope(rest)
	if after == rest {
		return p
	}
	m, _, _ := strings.Cut(rest[1:], "]")
	for f := range strings.FieldsSeq(m) {
		k, v, _ := strings.Cut(f, ":")
		switch k {
		case "topic":
			p.Topic = v
		case "until":
			p.Until = v
		}
	}
	return p
}

// Pins returns pinned.log's live pins, oldest first. Pins past their end
// date move to pinned.archive.log first.
func Pins(home string) []Pin {
	lines := readLines(pinnedPath(home))
	if hasExpired(lines) {
		if err := archiveExpired(home); err != nil {
			logx.For("notes").Warn("archive expired pins", "err", err)
		}
		lines = readLines(pinnedPath(home))
	}
	out := make([]Pin, 0, len(lines))
	for _, l := range lines {
		if p := ParsePin(l); !p.expired() {
			out = append(out, p)
		}
	}
	return out
}

// TopicPins returns the live pins of one topic.
func TopicPins(home, topic string) []string {
	var out []string
	for _, p := range Pins(home) {
		if p.Topic == topic {
			out = append(out, p.Line)
		}
	}
	return out
}

func (p Pin) expired() bool { return p.Until != "" && p.Until < now().Format("2006-01-02") }

func hasExpired(lines []string) bool {
	for _, l := range lines {
		if ParsePin(l).expired() {
			return true
		}
	}
	return false
}

// archiveExpired moves expired pins to pinned.archive.log under the pins
// lock: archive first, then rewrite pinned.log atomically, so a crash in
// between leaves a line in both files, never in neither.
func archiveExpired(home string) error {
	_, err := retirePins(home, func(lines []string) ([]int, error) {
		var out []int
		for i, l := range lines {
			if ParsePin(l).expired() {
				out = append(out, i)
			}
		}
		return out, nil
	})
	return err
}

// withPinsLock runs fn holding pinned.log.lock, which appends and the
// archive rewrite share so no append lands in a file being replaced.
func withPinsLock(home string, fn func() error) error {
	if err := os.MkdirAll(home, 0o755); err != nil {
		return err
	}
	lf, err := os.OpenFile(pinnedPath(home)+".lock", os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer lf.Close()
	if err := sysx.Flock(lf, sysx.LockEx); err != nil {
		return err
	}
	defer sysx.Unlock(lf)
	return fn()
}

// CutScope removes a leading scope marker from the rest of a note line
// (after the timestamp and @admiral), so readers find `[agent]` next.
func CutScope(rest string) string {
	if !strings.HasPrefix(rest, "[topic:") && !strings.HasPrefix(rest, "[until:") {
		return rest
	}
	if _, after, ok := strings.Cut(rest, "] "); ok {
		return after
	}
	return rest
}

// RetirePin moves the one live pin matching match to pinned.archive.log
// and returns its line (ADR-344). match is a pin's timestamp
// ("2026-12-04T16:20") or a piece of its text, case-insensitive; no match,
// or more than one, retires nothing and says which pins it saw. The
// archived line is the undo.
func RetirePin(home, match string) (string, error) {
	match = strings.TrimSpace(match)
	if match == "" {
		return "", fmt.Errorf("retire: empty match")
	}
	gone, err := retirePins(home, func(lines []string) ([]int, error) {
		hits := matchPins(lines, match)
		switch {
		case len(hits) == 0:
			return nil, fmt.Errorf("no pin matches %q (fleet_brief file=pinned lists them)", match)
		case len(hits) > 1:
			show := make([]string, 0, 5)
			for _, i := range hits[:min(5, len(hits))] {
				show = append(show, lines[i])
			}
			return nil, fmt.Errorf("%d pins match %q, retire one at a time by its timestamp:\n- %s", len(hits), match, strings.Join(show, "\n- "))
		}
		return hits, nil
	})
	if err != nil {
		return "", err
	}
	return gone[0], nil
}

// DuplicatePins is the pins whose text a newer pin repeats word for word
// (after the timestamp), oldest first: what `fleet prune` retires. With
// apply they move to pinned.archive.log, with one decision note each.
func DuplicatePins(home, admiral string, apply bool) ([]string, error) {
	if !apply {
		lines := readLines(pinnedPath(home))
		var out []string
		for _, i := range dupPins(lines) {
			out = append(out, lines[i])
		}
		return out, nil
	}
	gone, err := retirePins(home, func(lines []string) ([]int, error) { return dupPins(lines), nil })
	for _, l := range gone {
		if nerr := AppendNoteBy(home, admiral, "", "decision: retired duplicate pin; undo: pin it again from pinned.archive.log: "+l); nerr != nil {
			return gone, fmt.Errorf("pin retired, but the decision note failed: %w", nerr)
		}
	}
	return gone, err
}

// dupPins is the indexes of the lines whose text a later line repeats.
func dupPins(lines []string) []int {
	seen := map[string]bool{}
	var out []int
	for i, l := range slices.Backward(lines) {
		_, text, _ := strings.Cut(l, " ")
		if seen[text] {
			out = append(out, i)
		}
		seen[text] = true
	}
	slices.Reverse(out)
	return out
}

// retirePins moves the lines pick chooses from pinned.log to
// pinned.archive.log under the pins lock, archive first, and returns them.
func retirePins(home string, pick func(lines []string) ([]int, error)) ([]string, error) {
	var gone []string
	err := withPinsLock(home, func() error {
		lines := readLines(pinnedPath(home))
		hits, err := pick(lines)
		if err != nil || len(hits) == 0 {
			return err
		}
		drop := map[int]bool{}
		for _, i := range hits {
			if err := appendLine(home, archivePath(home), lines[i]); err != nil {
				return fmt.Errorf("archive pin: %w", err)
			}
			drop[i], gone = true, append(gone, lines[i])
		}
		var keep []string
		for i, l := range lines {
			if !drop[i] {
				keep = append(keep, l)
			}
		}
		body := ""
		if len(keep) > 0 {
			body = strings.Join(keep, "\n") + "\n"
		}
		return fsx.WriteFile(pinnedPath(home), []byte(body), 0o644)
	})
	return gone, err
}

// RetirePinBy is RetirePin with a decision note from admiral in
// decisions.log that keeps the retired line as the undo; by is the text of
// the pin that replaces it, "" when none does.
func RetirePinBy(home, admiral, match, by string) (string, error) {
	line, err := RetirePin(home, match)
	if err != nil {
		return "", err
	}
	why := "decision: retired pin"
	if by = strings.TrimSpace(by); by != "" {
		why += `, replaced by "` + by + `"`
	}
	if err := AppendNoteBy(home, admiral, "", why+"; undo: pin it again from pinned.archive.log: "+line); err != nil {
		return line, fmt.Errorf("pin retired, but the decision note failed: %w", err)
	}
	return line, nil
}

// matchPins is the indexes of the lines whose timestamp starts with match
// or whose text contains it.
func matchPins(lines []string, match string) []int {
	low := strings.ToLower(match)
	var hits []int
	for i, l := range lines {
		ts, _, _ := strings.Cut(l, " ")
		if strings.HasPrefix(ts, match) || strings.Contains(strings.ToLower(l), low) {
			hits = append(hits, i)
		}
	}
	return hits
}
