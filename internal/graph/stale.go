package graph

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/worktree"
)

// staleTime caps the staleness check, which runs after the answer is printed.
const staleTime = 5 * time.Second

// behind is how many commits the main checkout's HEAD is past the graph's
// commit; an error means the graph's age is unknown.
func (st Stamp) behind(ctx context.Context) (int, error) {
	if st.Commit == "" {
		return 0, errors.New("no commit in its stamp")
	}
	b, err := exec.CommandContext(ctx, "git", "-C", st.Root, "rev-list", "--count", st.Commit+"..HEAD").Output()
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	if err != nil {
		return 0, fmt.Errorf("commit %.8s unknown", st.Commit)
	}
	return strconv.Atoi(strings.TrimSpace(string(b)))
}

// StaleNote is what `fleet graph find|show` says on stderr about reply, a
// query.mjs answer from the graph st stamps: how far the graph is behind the
// main checkout, and which files in reply differ since then in the worktree
// holding dir, uncommitted edits included. Empty when the graph is current.
// The idea is SpannerCG's (MIT, cloudspannerecosystem/spannercg
// src/mcp/source-provider.ts @ e647ecc); no code copied.
func StaleNote(ctx context.Context, st Stamp, dir string, reply []byte) string {
	ctx, cancel := context.WithTimeout(ctx, staleTime)
	defer cancel()
	n, err := st.behind(ctx)
	if err != nil {
		return fmt.Sprintf("graph age unknown (%v); run fleet graph\n", err)
	}
	if n == 0 {
		return ""
	}
	note := fmt.Sprintf("graph is %d commits behind; run fleet graph\n", n)
	changed, err := worktree.ChangedSince(ctx, dir, st.Commit, replyFiles(reply))
	if err != nil {
		logx.For("graphify").Warn("files changed since the graph not listed", "dir", dir, "err", err)
		note += "changed files unknown: git diff failed (see fleet.log)\n"
	}
	if len(changed) > 0 {
		note += "changed since then: " + strings.Join(changed, ", ") + "\n"
	}
	return note
}

// replyFiles are the repo paths a query.mjs reply names, from its item ids:
// f:<path> is a file, s:<path>#<n> a symbol in one. A path may repeat.
func replyFiles(reply []byte) []string {
	var v any
	if json.Unmarshal(reply, &v) != nil {
		return nil
	}
	var files []string
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case []any:
			for _, x := range v {
				walk(x)
			}
		case map[string]any:
			id, _ := v["id"].(string)
			if f, ok := strings.CutPrefix(id, "f:"); ok && f != "" {
				files = append(files, f)
			} else if s, ok := strings.CutPrefix(id, "s:"); ok {
				if i := strings.LastIndex(s, "#"); i > 0 {
					files = append(files, s[:i])
				}
			}
			for _, x := range v {
				walk(x)
			}
		}
	}
	walk(v)
	return files
}
