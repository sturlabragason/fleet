package peer

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// secretRes are the outbound secret patterns. A hit refuses the send; v1 has
// no override.
var secretRes = []struct {
	name string
	re   *regexp.Regexp
}{
	{"private key block", regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY( BLOCK)?-----`)},
	{"AWS access key", regexp.MustCompile(`\b(AKIA|ASIA)[0-9A-Z]{16}\b`)},
	{"GitHub token", regexp.MustCompile(`\b(gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{40,})`)},
	{"Slack token", regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9-]{10,}`)},
	{"Google API key", regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}`)},
	{"JWT", regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`)},
	{"credential assignment", regexp.MustCompile(`(?i)(api[_-]?key|secret|token|passw(or)?d)["']?\s*[:=]\s*["']?\S{12,}`)},
}

// ScanSecrets returns why b looks like it carries a secret, or "".
func ScanSecrets(b []byte) string {
	for _, r := range secretRes {
		if r.re.Match(b) {
			return "looks like it contains a secret (" + r.name + ")"
		}
	}
	return ""
}

// secretName reports whether a file name is one that holds credentials.
func secretName(path string) bool {
	n := strings.ToLower(filepath.Base(path))
	switch {
	case strings.HasPrefix(n, ".env"), strings.HasPrefix(n, "id_rsa"), strings.HasPrefix(n, "id_ed25519"), strings.HasPrefix(n, "id_ecdsa"),
		strings.HasSuffix(n, ".pem"), strings.HasSuffix(n, ".key"), strings.HasSuffix(n, ".p12"), strings.HasSuffix(n, ".pfx"),
		n == ".netrc", n == "credentials", n == ".git-credentials", n == ".npmrc", n == ".pypirc":
		return true
	}
	return false
}

// inScope reports whether the resolved file path is allowed by scope.
// Entries are absolute dirs (~ expanded), git repo names (matched against
// the basename of the file's repo top level) or "*".
func inScope(path string, scope []string) bool {
	var top string
	topDone := false
	for _, e := range scope {
		switch {
		case e == "*":
			return true
		case strings.HasPrefix(e, "~/") || e == "~" || filepath.IsAbs(e):
			if strings.HasPrefix(e, "~") {
				h, err := os.UserHomeDir()
				if err != nil {
					continue
				}
				e = filepath.Join(h, strings.TrimPrefix(e, "~"))
			}
			d, err := filepath.EvalSymlinks(e)
			if err != nil {
				continue
			}
			if rel, err := filepath.Rel(d, path); err == nil && rel != ".." && !strings.HasPrefix(rel, "../") && !filepath.IsAbs(rel) {
				return true
			}
		default:
			if !topDone {
				topDone = true
				top = repoTop(filepath.Dir(path))
			}
			if top != "" && filepath.Base(top) == e {
				return true
			}
		}
	}
	return false
}

func repoTop(dir string) string {
	cmd := exec.Command("git", "-C", dir, "rev-parse", "--show-toplevel") //nolint:noctx // moved unchanged from the private build; ctx plumbing is a follow-up
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	top, err := filepath.EvalSymlinks(strings.TrimSpace(string(out)))
	if err != nil {
		return ""
	}
	return top
}

// textHead is the first few lines of b when it is text, for the preview.
func textHead(b []byte, lines int) string {
	if bytes.IndexByte(b, 0) >= 0 {
		return ""
	}
	var out []string
	for i, l := range strings.SplitN(string(b), "\n", lines+1) {
		if i == lines {
			out = append(out, "...")
			break
		}
		out = append(out, "  | "+strings.Map(func(r rune) rune {
			if r < 0x20 && r != '\t' || r == 0x7f {
				return '?'
			}
			return r
		}, l))
	}
	return strings.Join(out, "\n")
}

func head(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + fmt.Sprintf("... (%d bytes)", len(s))
}
