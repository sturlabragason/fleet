package supervisor

import (
	"fmt"
	"os"
	"path/filepath"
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

func (sc PinScope) check() error {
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
	return withPinsLock(home, func() error {
		var keep, gone []string
		for _, l := range readLines(pinnedPath(home)) {
			if ParsePin(l).expired() {
				gone = append(gone, l)
			} else {
				keep = append(keep, l)
			}
		}
		if len(gone) == 0 {
			return nil
		}
		for _, l := range gone {
			if err := appendLine(home, archivePath(home), l); err != nil {
				return fmt.Errorf("archive pin: %w", err)
			}
		}
		body := ""
		if len(keep) > 0 {
			body = strings.Join(keep, "\n") + "\n"
		}
		return fsx.WriteFile(pinnedPath(home), []byte(body), 0o644)
	})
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
