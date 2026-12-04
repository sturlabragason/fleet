package taskcli

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/sturlabragason/fleet/internal/companion"
)

// Add creates a task with description desc and attrs ("key:value" or
// "+tag", each one word) and returns its uuid. Unlike Upsert it needs no
// thread: it is for the admiral's open items and agent queues (ADR-164).
func (c *Client) Add(ctx context.Context, desc string, attrs ...string) (string, error) {
	desc = strings.TrimSpace(clean(desc))
	if desc == "" || strings.ContainsAny(desc, "\n\r") {
		return "", errors.New("task add: need a one-line description")
	}
	for _, a := range attrs {
		if !safeMod(a) {
			return "", fmt.Errorf("task add: bad attribute %q", a)
		}
	}
	return c.add(ctx, desc, attrs)
}

var newUUID = regexp.MustCompile(`Created task ([0-9a-f-]{36})`)

// add runs task add with attrs, already checked, and returns the new uuid.
func (c *Client) add(ctx context.Context, desc string, attrs []string) (string, error) {
	args := append(append([]string{"rc.verbose=new-uuid", "add"}, attrs...), "--", desc)
	out, err := c.run(ctx, args...)
	if err != nil {
		return "", err
	}
	if m := newUUID.FindStringSubmatch(string(out)); m != nil {
		return m[1], nil
	}
	return "", fmt.Errorf("task add: unreadable output: %q", companion.FirstLine(string(out)))
}
