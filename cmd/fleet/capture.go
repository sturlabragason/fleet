package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/companion"
	"github.com/sturlabragason/fleet/internal/desktop"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/supervisor"
)

// Capture from anywhere (ADR-250): a desktop hotkey runs `fleet capture`,
// a small prompt takes one line, and the line goes to the admiral.

// capturePromptSpec is the one-line prompt, first found on PATH.
var capturePromptSpec = companion.Register(companion.Spec{
	Name:    "capture-prompt",
	Bins:    []string{"fuzzel", "rofi", "wofi", "zenity", "kdialog"},
	Env:     []string{"FLEET_CAPTURE_PROMPT"},
	Feature: "fleet capture's prompt (desktop hotkey to the admiral)",
	Hint:    "install fuzzel, rofi, wofi, zenity or kdialog; or pass the text: fleet capture \"text\"",
})

// notifySpec shows the result of a capture started from a hotkey, where
// no terminal shows fleet's output.
var notifySpec = companion.Register(companion.Spec{
	Name:    "notify",
	Bins:    []string{"notify-send"},
	Feature: "fleet capture's sent/not sent notice",
	Hint:    "install libnotify (notify-send)",
})

const (
	captureTitle = "Tell the admiral"
	captureFrom  = "capture" // the sender the admiral sees
	// captureWait is how long the prompt may stay open.
	captureWait = 10 * time.Minute
)

// promptArgs are the arguments that make each known prompt read one line
// and print it; an unknown override gets only its own arguments.
var promptArgs = map[string][]string{
	"fuzzel":  {"--dmenu", "--prompt-only", "admiral › "},
	"rofi":    {"-dmenu", "-p", "admiral", "-l", "0"},
	"wofi":    {"--dmenu", "--prompt", captureTitle, "--lines", "1"},
	"zenity":  {"--entry", "--title", "fleet", "--text", captureTitle},
	"kdialog": {"--title", "fleet", "--inputbox", captureTitle},
}

func cmdCapture(f *fleet.Fleet, args []string) error {
	fs := flag.NewFlagSet("capture", flag.ContinueOnError)
	admiral := fs.String("admiral", board.Main, "the admiral that gets the text")
	words, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	ctx := context.Background()
	text, prompted := strings.Join(words, " "), false
	if text == "" {
		if text, err = capturePrompt(ctx); err != nil {
			notify(ctx, "fleet capture", err.Error())
			return err
		}
		prompted = true
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return nil // the prompt was closed: nothing to send
	}
	msg, err := captureSend(f, *admiral, text)
	if prompted {
		if err != nil {
			msg = err.Error()
		}
		notify(ctx, "fleet capture", msg)
	}
	if err != nil {
		return err
	}
	fmt.Println(msg)
	return nil
}

// captureSend logs text first, so a failed send loses nothing, then files
// it as a report from "capture" in the admiral's inbox. Fleet types the
// wake line only when the admiral is idle with an empty input box, so the
// capture never stops its turn or mixes into what the user is typing.
func captureSend(f *fleet.Fleet, admiral, text string) (string, error) {
	if err := captureLog(f.Home, text); err != nil {
		return "", err
	}
	if !supervisor.Exists(f.Home, admiral) {
		return "", fmt.Errorf("no admiral %q (kept in %s)", admiral, capturePath(f.Home))
	}
	if err := f.ReportToAdmiral(mail.BoxOf(admiral), captureFrom, "progress", text); err != nil {
		return "", fmt.Errorf("not sent to %s (kept in %s): %w", admiral, capturePath(f.Home), err)
	}
	return "sent to " + admiral + ": it reads it when its turn ends", nil
}

func capturePath(home string) string { return filepath.Join(home, "capture.log") }

func captureLog(home, text string) error {
	fh, err := os.OpenFile(capturePath(home), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("capture log: %w", err)
	}
	line := time.Now().Format(time.RFC3339) + " " + strings.ReplaceAll(text, "\n", " ") + "\n"
	if _, err := fh.WriteString(line); err != nil {
		fh.Close()
		return fmt.Errorf("capture log: %w", err)
	}
	if err := fh.Close(); err != nil {
		return fmt.Errorf("capture log: %w", err)
	}
	return nil
}

// capturePrompt opens the prompt and returns the line typed; "" when the
// user closed it.
func capturePrompt(ctx context.Context) (string, error) {
	t, err := companion.Find(capturePromptSpec)
	if err != nil {
		return "", fmt.Errorf("%w: %s", err, capturePromptSpec.Hint)
	}
	args := promptArgs[filepath.Base(t.Path)]
	if len(t.Args) > 0 { // an override brings its own arguments
		args = nil
	}
	out, err := t.Run(ctx, companion.Opts{Timeout: captureWait}, args...)
	if err != nil && strings.TrimSpace(string(out)) == "" {
		if ee, ok := errors.AsType[*exec.ExitError](err); ok && ee.ExitCode() == 1 {
			return "", nil // Esc or Cancel
		}
		return "", err // no display, a flag it rejects, the timeout
	}
	return companion.FirstLine(string(out)), nil
}

// notify shows a desktop notice; without notify-send it says nothing.
// flags go before the text, such as "--urgency=critical". It installs fleet's
// icon and desktop entry first and names both, so the desktop shows the
// fleet mark (ADR-337).
func notify(ctx context.Context, title, body string, flags ...string) {
	t, err := companion.Find(notifySpec)
	if err != nil {
		return
	}
	desktop.Ensure()
	args := append([]string{"--app-name=fleet", "--icon=" + desktop.ID, "--hint=string:desktop-entry:" + desktop.ID}, flags...)
	_, _ = t.Run(ctx, companion.Opts{Timeout: 5 * time.Second}, append(args, title, body)...)
}
