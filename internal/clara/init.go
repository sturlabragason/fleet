package clara

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/companion"
	"github.com/sturlabragason/fleet/internal/worktree"
)

// Conventions is the board's multi-person rules (claim, states, conflicts),
// written to .clara/docs/conventions.md, which Clara puts in front of every
// chat on the board.
//
//go:embed conventions.md
var Conventions string

// agentsBlock goes into the repo's AGENTS.md so any person's agent, fleet or
// not, finds the board and its rules.
const agentsBlock = `
## Clara board

Work in this repo is tracked on its Clara board in ` + "`.clara/`" + `, which people and their agents
share through git. Read ` + "`.clara/docs/conventions.md`" + ` before you pick up, claim or move a card.
In short: ` + "`clara next`" + ` finds a ready card, ` + "`clara claim <ID> --as agent:<name>`" + ` takes it, the
` + "`.clara`" + ` change is committed and pushed on its own, the code goes on a branch named after the
card, and ` + "`clara complete`" + ` hands it in for a person to approve. Never edit ` + "`.clara/`" + ` by hand.
`

// InitOpts are fleet clara init's flags, passed on to clara init.
type InitOpts struct {
	Key, Name string
}

// Init sets a board up in dir: clara init when dir has none, then the
// conventions file and the AGENTS.md block when they are missing. It never
// commits; it returns one line per thing it did.
func Init(ctx context.Context, dir string, o InitOpts) ([]string, error) {
	if m, err := worktree.Main(dir); err == nil {
		dir = m // the board belongs in the main checkout, at the repo's root
	}
	var did []string
	if _, err := os.Stat(filepath.Join(dir, ".clara", "config.json")); errors.Is(err, os.ErrNotExist) {
		t, err := companion.Find(Spec)
		if err != nil {
			return nil, fmt.Errorf("%w; %s", err, Spec.Hint)
		}
		args := []string{"init", "--yes"}
		if o.Key != "" {
			args = append(args, "--key", o.Key)
		}
		if o.Name != "" {
			args = append(args, "--name", o.Name)
		}
		if _, err := t.Run(ctx, companion.Opts{Dir: dir, Timeout: 3 * time.Minute}, args...); err != nil {
			return nil, fmt.Errorf("make the board: %w", err)
		}
		did = append(did, "made the board in .clara/ (clara init)")
	} else {
		did = append(did, "board already in .clara/")
	}
	conv := filepath.Join(dir, ".clara", "docs", "conventions.md")
	if _, err := os.Stat(conv); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(conv), 0o755); err != nil {
			return did, fmt.Errorf("make docs dir: %w", err)
		}
		if err := os.WriteFile(conv, []byte(Conventions), 0o644); err != nil {
			return did, fmt.Errorf("write conventions: %w", err)
		}
		did = append(did, "wrote .clara/docs/conventions.md (claim, states, conflicts)")
	}
	added, err := ensureAgentsBlock(filepath.Join(dir, "AGENTS.md"))
	if err != nil {
		return did, err
	}
	if added {
		did = append(did, "added the Clara board section to AGENTS.md")
	}
	return did, nil
}

// ensureAgentsBlock appends agentsBlock to AGENTS.md (made when missing)
// unless the file already points at the conventions.
func ensureAgentsBlock(path string) (bool, error) {
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("read AGENTS.md: %w", err)
	}
	if strings.Contains(string(raw), ".clara/docs/conventions.md") {
		return false, nil
	}
	text := string(raw)
	if text == "" {
		text = "# Agent notes\n"
	} else if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	if err := os.WriteFile(path, []byte(text+agentsBlock), 0o644); err != nil {
		return false, fmt.Errorf("write AGENTS.md: %w", err)
	}
	return true, nil
}
