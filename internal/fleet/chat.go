package fleet

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/todo"
)

// ChatLine is one prompt the user typed to an admiral (ADR-308 c): kept
// as a log next to its handoff, never as an item.
type ChatLine struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

func chatPath(home, admiral string) string {
	return filepath.Join(supervisor.DirOf(home, admiral), "chat.jsonl")
}

// chatKeep bounds the log: older prompts are never asked about again.
const chatKeep = 7 * 24 * time.Hour

// AdmiralPrompt logs a prompt the user typed to admiral.
func (f *Fleet) AdmiralPrompt(admiral, text string) {
	if text = strings.TrimSpace(text); text == "" {
		return
	}
	if err := appendChat(chatPath(f.Home, admiral), ChatLine{At: time.Now(), Text: todo.OneLine(text)}); err != nil {
		logx.For("todo").Warn("admiral prompt log", "admiral", admiral, "err", err)
	}
}

func appendChat(p string, l ChatLine) error {
	b, err := json.Marshal(l)
	if err != nil {
		return fmt.Errorf("encode prompt: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return fmt.Errorf("prompt log dir: %w", err)
	}
	fh, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open prompt log: %w", err)
	}
	_, err = fh.Write(append(b, '\n'))
	return errors.Join(err, fh.Close())
}

// ChatSince is admiral's logged prompts at or after since, oldest first.
func (f *Fleet) ChatSince(admiral string, since time.Time) []ChatLine {
	fh, err := os.Open(chatPath(f.Home, admiral))
	if err != nil {
		return nil
	}
	defer fh.Close()
	var out []ChatLine
	sc := bufio.NewScanner(fh)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var l ChatLine
		if json.Unmarshal(sc.Bytes(), &l) == nil && !l.At.Before(since) && time.Since(l.At) < chatKeep {
			out = append(out, l)
		}
	}
	return out
}

// isAdmiral reports whether name is a registered admiral, not an agent.
func (f *Fleet) isAdmiral(name string) bool {
	return slices.Contains(supervisor.Names(f.Home), name)
}

// AnsweredInChat lists admiral's open asks the user typed to admiral after
// (ADR-308 d), one line each with the first prompt after it, for the
// handoff to ask the next admiral "close or keep"; nothing is closed.
func (f *Fleet) AnsweredInChat(admiral string, open []todo.Item) []string {
	var out []string
	for _, it := range open {
		if it.Kind != todo.Ask {
			continue
		}
		if cs := f.ChatSince(admiral, it.Entry); len(cs) > 0 {
			c := cs[0]
			out = append(out, it.Line()+` <- the user said at `+c.At.Local().Format("Jan 2 15:04")+`: "`+clipRunes(c.Text, 120)+`"`)
		}
	}
	return out
}

func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
