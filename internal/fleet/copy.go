package fleet

import (
	"fmt"

	"github.com/sturlabragason/fleet/internal/acphost"
	"github.com/sturlabragason/fleet/internal/deliver"
	"github.com/sturlabragason/fleet/internal/status"
)

// copyScreenLines is how much of the screen LastCommand reads when the
// agent's tool keeps no log fleet can read.
const copyScreenLines = 200

// LastCommand is the newest command agent or admiral name handed the user
// (deliver.LastCommand, ADR-329), from its last QuoteMax replies, newest
// first. A tool whose log fleet cannot read is read from the screen, where
// code fences are gone and only "! " lines and inline spans are found.
func (f *Fleet) LastCommand(name string) (string, error) {
	texts, err := f.recentReplies(name)
	if err != nil {
		return "", err
	}
	for _, t := range texts {
		if c := deliver.LastCommand(t); c != "" {
			return c, nil
		}
	}
	return "", fmt.Errorf("no command in %s's recent replies", name)
}

// recentReplies is name's replies, newest first.
func (f *Fleet) recentReplies(name string) ([]string, error) {
	var out []string
	if f.isAdmiral(name) {
		qs, _, err := f.AdmiralReplies(name)
		for _, q := range qs {
			out = append(out, q.Text)
		}
		return out, err
	}
	a, ok := f.Store.Load().Agents[name]
	if !ok {
		return nil, fmt.Errorf("no agent %q", name)
	}
	if a.ACP() {
		if t := acphost.LastAgentText(acphost.TranscriptPath(f.Home, name)); t != "" {
			return []string{t}, nil
		}
	}
	if rs, ok := LogReplies(f.Profiles[a.Profile], a.SessionID); ok && len(rs) > 0 {
		for i := len(rs) - 1; i >= 0 && len(out) < QuoteMax; i-- {
			out = append(out, rs[i].Text)
		}
		return out, nil
	}
	screen, err := f.Peek(name, copyScreenLines)
	if err != nil {
		return nil, err
	}
	return []string{status.CleanScreen(screen)}, nil
}
