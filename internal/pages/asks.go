package pages

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/companion"
	"github.com/sturlabragason/fleet/internal/logx"
)

// Ask is one question typed into a private page's Ask box (ADR-209).
type Ask struct {
	Page     string   `json:"page"`
	URL      string   `json:"url"`
	ID       string   `json:"id"`
	T        float64  `json:"t"`
	Question string   `json:"question"`
	Ctx      string   `json:"ctx"`
	Taken    *float64 `json:"taken"`
}

// artifactCmd runs `artifact <args>`.
func artifactCmd(ctx context.Context, args ...string) ([]byte, error) {
	t, err := companion.Find(Spec)
	if err != nil {
		return nil, fmt.Errorf("find artifact: %w", err)
	}
	return t.Run(ctx, companion.Opts{}, args...)
}

// askCmd runs `artifact ask <args>`.
func askCmd(ctx context.Context, args ...string) ([]byte, error) {
	return artifactCmd(ctx, append([]string{"ask"}, args...)...)
}

// PageHTML is the published index.html of page: `artifact cat <page>`.
// contentOnly asks for the page without its inlined assets, `artifact cat
// <page> --content` (ADR-328), and falls back to the whole page when that
// fails, as it does on an artifact CLI without the flag.
func PageHTML(ctx context.Context, page string, contentOnly bool) ([]byte, error) {
	if contentOnly {
		out, err := artifactCmd(ctx, "cat", page, "--content")
		if err == nil {
			return out, nil
		}
		logx.For("asks").Info("artifact cat --content failed, reading the whole page", "page", page, "err", err)
	}
	return artifactCmd(ctx, "cat", page)
}

// OpenAsks is every question no agent took yet: `artifact ask list`, one
// JSON object a line.
func OpenAsks(ctx context.Context) ([]Ask, error) {
	out, err := askCmd(ctx, "list")
	if err != nil {
		return nil, err
	}
	var open []Ask
	for l := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		if l == "" {
			continue
		}
		var a Ask
		if err := json.Unmarshal([]byte(l), &a); err != nil {
			return nil, fmt.Errorf("artifact ask list: unreadable line: %w", err)
		}
		if a.Taken == nil {
			open = append(open, a)
		}
	}
	return open, nil
}

// TakeAsk claims a question for answering; false when another caller has
// it (exit 3), so each question starts one agent.
func TakeAsk(ctx context.Context, page, id string) (bool, error) {
	_, err := askCmd(ctx, "take", page, id)
	if ee := (*exec.ExitError)(nil); errors.As(err, &ee) && ee.ExitCode() == 3 {
		return false, nil
	}
	return err == nil, err
}

// ReplyAsk posts text as the answer; the page shows it.
func ReplyAsk(ctx context.Context, page, id, text string) error {
	_, err := askCmd(ctx, "reply", page, id, text)
	return err
}

// AnsweredSince reports whether anyone sent page an answer at or after
// since, taken or not: `artifact answer <page> --peek --all`, exit 3 none.
func AnsweredSince(ctx context.Context, page string, since time.Time) (bool, error) {
	out, err := artifactCmd(ctx, "answer", page, "--peek", "--all")
	if ee := (*exec.ExitError)(nil); errors.As(err, &ee) && ee.ExitCode() == 3 {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("answers of %s: %w", page, err)
	}
	for l := range strings.SplitSeq(string(out), "\n") {
		at, _, _ := strings.Cut(l, "\t")
		t, err := time.ParseInLocation(time.DateTime, at, time.UTC)
		if err == nil && !t.Before(since.Truncate(time.Second)) {
			return true, nil
		}
	}
	return false, nil
}

// Taken is a whole answer taken from a page: each card's pick and text.
type Taken struct {
	Page     string            `json:"page"`
	Decision string            `json:"decision"`
	Choices  map[string]string `json:"choices"`
	Text     map[string]string `json:"text"`
	Line     string            `json:"line"`
}

// Take takes page's newest answer, so no one acts on it twice; false when
// there is none (exit 3).
func Take(ctx context.Context, page string) (Taken, bool, error) {
	out, err := artifactCmd(ctx, "answer", page)
	if ee := (*exec.ExitError)(nil); errors.As(err, &ee) && ee.ExitCode() == 3 {
		return Taken{}, false, nil
	}
	if err != nil {
		return Taken{}, false, fmt.Errorf("take answer of %s: %w", page, err)
	}
	var a Taken
	if err := json.Unmarshal(out, &a); err != nil {
		return Taken{}, false, fmt.Errorf("take answer of %s: unreadable: %w", page, err)
	}
	return a, true, nil
}

// List is `artifact list`: name, visibility, updated and URL, a line each.
func List(ctx context.Context) (string, error) {
	out, err := artifactCmd(ctx, "list")
	return string(out), err
}

// Delete removes page from the host: `artifact delete <page>`.
func Delete(ctx context.Context, page string) error {
	if _, err := artifactCmd(ctx, "delete", page); err != nil {
		return fmt.Errorf("delete %s: %w", page, err)
	}
	return nil
}

// AccessLog is `artifact access-log --since <since>` over every page.
func AccessLog(ctx context.Context, since string) (string, error) {
	out, err := artifactCmd(ctx, "access-log", "--since", since)
	if err != nil {
		return "", fmt.Errorf("artifact access-log: %w", err)
	}
	return string(out), nil
}
