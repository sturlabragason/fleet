package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sturlabragason/fleet/internal/mail"
)

func TestCaptureSendFilesReportAndLog(t *testing.T) {
	f := testFleet(t)
	msg, err := captureSend(f, "main", "ship the burst badge")
	if err != nil || !strings.Contains(msg, "sent to main") {
		t.Fatalf("captureSend = %q, %v", msg, err)
	}
	got := f.Mail().Peek(mail.Admiral)
	if len(got) != 1 || got[0].From != captureFrom || !strings.Contains(got[0].Text, "ship the burst badge") {
		t.Fatalf("admiral inbox: %+v", got)
	}
	if _, err := captureSend(f, "nosuch", "lost?"); err == nil || !strings.Contains(err.Error(), `no admiral "nosuch"`) {
		t.Fatalf("unknown admiral: %v", err)
	}
	b, _ := os.ReadFile(capturePath(f.Home))
	if !strings.Contains(string(b), " ship the burst badge\n") || !strings.Contains(string(b), " lost?\n") {
		t.Fatalf("capture.log: %q", b)
	}
}

func TestCapturePrompt(t *testing.T) {
	for _, tc := range []struct {
		name, script, want string
		fails              bool
	}{
		{"typed", "echo 'look at the radar'", "look at the radar", false},
		{"cancelled", "exit 1", "", false},
		{"launcher broken", "echo 'no display' >&2; exit 2", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "prompt")
			if err := os.WriteFile(p, []byte("#!/bin/sh\n"+tc.script+"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("FLEET_CAPTURE_PROMPT", p)
			got, err := capturePrompt(t.Context())
			if (err != nil) != tc.fails || got != tc.want {
				t.Fatalf("capturePrompt = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}
