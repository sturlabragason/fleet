package taskw

import (
	"context"
	"errors"
	"fmt"
	"strings"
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
		k, v, _ := strings.Cut(strings.TrimPrefix(a, "+"), ":")
		if !word.MatchString(k) || strings.HasPrefix(k, "rc.") || v != "" && !word.MatchString(v) {
			return "", fmt.Errorf("task add: bad attribute %q", a)
		}
	}
	args := append([]string{"rc.verbose=new-uuid", "add"}, attrs...)
	out, err := c.run(ctx, append(args, "--", desc)...)
	if err != nil {
		return "", err
	}
	m := newUUID.FindStringSubmatch(string(out))
	if m == nil {
		return "", fmt.Errorf("task add: unreadable output: %q", firstLine(string(out)))
	}
	return m[1], nil
}

func firstLine(s string) string {
	l, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return l
}
