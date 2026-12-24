package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// In a synctest bubble the 1s timeouts pass on the fake clock.
func TestRunWait(t *testing.T) { synctest.Test(t, testRunWait) }

func testRunWait(t *testing.T) {
	f := reportsHome(t)
	var out bytes.Buffer
	go func() {
		time.Sleep(50 * time.Millisecond)
		f.Mail().Report("a", "done", "merged")
	}()
	if err := runWait(t.Context(), &out, f, "", "", []string{"a"}, 5*time.Second); err != nil || !strings.Contains(out.String(), "- a done: merged") {
		t.Fatalf("wait: %v %q", err, out.String())
	}
	out.Reset()
	var code exitCode
	if err := runWait(t.Context(), &out, f, "", "", nil, time.Second); !errors.As(err, &code) || code != 2 || !strings.HasPrefix(out.String(), "timeout after 1s") {
		t.Fatalf("timeout: %v %q", err, out.String())
	}
	if err := runWait(t.Context(), &out, f, "", "", []string{"zz"}, time.Second); err == nil {
		t.Fatal("unknown agent accepted")
	}
	// An agent waits on its own box; --admiral must not be dropped silently.
	if err := runWait(t.Context(), &out, f, "a", "main", nil, time.Second); err == nil || errors.As(err, &code) {
		t.Fatalf("--admiral as an agent: %v", err)
	}
}
