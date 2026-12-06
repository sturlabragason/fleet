package update

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/companion"
	"github.com/sturlabragason/fleet/internal/logx"
)

// Probe runs the binary at path: `version` must name want and `mcp --probe`
// must answer ok, the check every re-exec makes (ADR-25).
func Probe(path, want string) error {
	run := func(args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, path, args...).Output()
		return strings.TrimSpace(string(out)), err
	}
	out, err := run("version")
	if err != nil {
		return fmt.Errorf("%s version: %w", filepath.Base(path), err)
	}
	if !versionMatches(out, want) {
		return fmt.Errorf("downloaded binary says %q, want fleet %s", out, want)
	}
	if out, err := run("mcp", "--probe"); err != nil || out != "ok" {
		return fmt.Errorf("downloaded binary failed its probe: %q %w", out, err)
	}
	return nil
}

// GH is the gh companion (ADR-126): without it, or logged out, a
// self-update is checked by SHA-256 only.
var GH = companion.Register(companion.Spec{
	Name:    "gh",
	Version: []string{"--version"},
	Feature: "release provenance on self-update (gh attestation verify); without it only the checksum is checked",
	Hint:    "install the GitHub CLI (https://cli.github.com) and run `gh auth login`",
})

// Provenance says how a self-update is checked beyond its checksum: ""
// when Attest will run gh, else why it won't.
func Provenance(ctx context.Context) string {
	if os.Getenv("FLEET_SKIP_ATTEST") == "1" {
		return "FLEET_SKIP_ATTEST=1"
	}
	t, err := companion.Find(GH)
	if err != nil {
		return err.Error()
	}
	if exec.CommandContext(ctx, t.Path, "auth", "token").Run() != nil {
		return "gh is not logged in"
	}
	return ""
}

// Attest checks that the release workflow built the file, with
// `gh attestation verify`, when gh is installed and logged in (ADR-103);
// otherwise the checksum is all there is, as with install.sh, and the log
// says so. FLEET_SKIP_ATTEST=1 skips it.
func Attest(path string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if why := Provenance(ctx); why != "" {
		logx.For("update").Warn("provenance not checked, checksum only", "why", why)
		return nil
	}
	t, _ := companion.Find(GH)
	out, err := exec.CommandContext(ctx, t.Path, "attestation", "verify", path, "-R", Repo,
		"--signer-workflow", Repo+"/.github/workflows/release.yml").CombinedOutput()
	if err != nil {
		return fmt.Errorf("gh attestation verify failed: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
