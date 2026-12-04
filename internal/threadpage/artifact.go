package threadpage

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/companion"
)

// Spec is the artifact CLI as a companion: $FLEET_ARTIFACT, then
// [integrations.artifact] path, then artifact on PATH. It publishes a
// directory as a private page, lists pages and hands over the answer a
// page's Send stored. fleet never installs it.
var Spec = companion.Register(companion.Spec{
	Name:    "artifact",
	Env:     []string{"FLEET_ARTIFACT"},
	Feature: "the threads page",
	Hint:    "an artifact CLI with publish, list and answer; see docs/design/threads-peer-deliver.md \"Threads page\"",
})

const artifactTimeout = 60 * time.Second

// runArtifact runs the companion; tests replace it.
var runArtifact = func(ctx context.Context, args ...string) ([]byte, error) {
	t, err := companion.Find(Spec)
	if err != nil {
		return nil, err
	}
	out, err := t.Run(ctx, companion.Opts{Timeout: artifactTimeout}, args...)
	if err != nil {
		return out, fmt.Errorf("artifact: %w", err)
	}
	return out, nil
}

// publish puts dir up as the private page Name and returns its URL.
func publish(ctx context.Context, dir string) (string, error) {
	out, err := runArtifact(ctx, "publish", Name, dir)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(companion.FirstLine(string(out))), nil
}

// noAnswer is the CLI's exit code when nothing was sent.
const noAnswer = 3

// take takes the answer sent since the last publish; ok is false when
// there is none.
func take(ctx context.Context) (raw []byte, ok bool, err error) {
	out, err := runArtifact(ctx, "answer", Name)
	if ee := (*exec.ExitError)(nil); errors.As(err, &ee) && ee.ExitCode() == noAnswer {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return out, true, nil
}

// pages maps each thread id to the URLs of published pages whose name
// starts with it. A failing list is no pages: links are a nicety.
func pages(ctx context.Context, ids []string) map[string][]string {
	out, err := runArtifact(ctx, "list")
	if err != nil {
		return nil
	}
	m := map[string][]string{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		f := strings.Split(sc.Text(), "\t")
		if len(f) < 4 || f[0] == Name {
			continue
		}
		for _, id := range ids {
			if f[0] == id || strings.HasPrefix(f[0], id+"-") {
				m[id] = append(m[id], f[3])
			}
		}
	}
	return m
}
