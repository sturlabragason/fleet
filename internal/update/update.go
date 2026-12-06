// Package update keeps a release install of fleet on the latest release
// (DESIGN §5d, ADR-114). The resident watcher runs it: every interval it
// asks GitHub which release is latest, downloads a newer binary with
// SHA256SUMS, checks the sum (and the build attestation when gh can), runs
// the download, stages it, and renames it over the running binary once no
// agent is working. Every fleet process already follows a replaced binary
// (ADR-25, ADR-62, ADR-111), so the swap is the whole upgrade.
package update

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/logx"
)

// Where releases come from. Both are variables so a build can point its
// updates elsewhere with -ldflags -X (DESIGN §15, "Extensions").
var (
	// Repo is the GitHub repo whose releases and attestations are checked.
	Repo = "sturlabragason/fleet"
	// DefaultBaseURL is the releases page; empty is Repo's GitHub releases.
	// FLEET_UPDATE_URL overrides it.
	DefaultBaseURL = ""
)

// Hooks for a build with its own release channel; nil in a default build.
var (
	// VerifySums checks SHA256SUMS against the SHA256SUMS.sig next to it
	// before any sum in it is trusted. When set, it replaces the
	// attestation check.
	VerifySums func(sums, sig []byte) error
	// Authorize adds credentials to every update request.
	Authorize func(r *http.Request) error
)

const (
	// DefaultEvery is how often a release install checks for a new release.
	DefaultEvery = 6 * time.Hour
	// RetryFailed is how long a release that failed to download, verify or
	// install is left alone before it is tried again.
	RetryFailed = 24 * time.Hour
	// AnnounceFor is how long after an upgrade an admiral is still told.
	AnnounceFor = 7 * 24 * time.Hour
	// Channel is what the release build links into main.channel.
	Channel = "release"

	maxBinary = 256 << 20
	maxSums   = 64 << 10
)

// Updater checks, stages and applies releases for one binary.
type Updater struct {
	Home    string // ~/.fleet
	Exe     string // the binary to replace (symlinks resolved)
	Current string // the running release tag
	BaseURL string // FLEET_UPDATE_URL, else DefaultBaseURL, else Repo's releases, when empty
	Target  string // Target() when empty
	Every   time.Duration
	Client  *http.Client
	// Quiet reports whether the swap may happen now: no agent mid-turn.
	// nil = always.
	Quiet func() bool
	// Verify checks provenance beyond the checksum; nil = Attest.
	Verify func(path string) error
	// Probe runs the downloaded or built binary; nil = Probe.
	Probe func(path, want string) error
	// BuildCommand, when set, stages a release by running this shell command
	// instead of downloading release assets.
	BuildCommand string
	// BuildTimeout caps BuildCommand (default DefaultBuildTimeout).
	BuildTimeout time.Duration
	Now          func() time.Time

	applied bool   // this process swapped the binary: nothing more to do
	waiting string // the staged release last logged as waiting
}

func (u *Updater) now() time.Time {
	if u.Now != nil {
		return u.Now()
	}
	return time.Now()
}

func (u *Updater) every() time.Duration {
	if u.Every > 0 {
		return u.Every
	}
	return DefaultEvery
}

func (u *Updater) base() string {
	if u.BaseURL != "" {
		return strings.TrimRight(u.BaseURL, "/")
	}
	if v := os.Getenv("FLEET_UPDATE_URL"); v != "" {
		return strings.TrimRight(v, "/")
	}
	if DefaultBaseURL != "" {
		return strings.TrimRight(DefaultBaseURL, "/")
	}
	return "https://github.com/" + Repo + "/releases"
}

// authorize applies Authorize to req, if set.
func authorize(req *http.Request) error {
	if Authorize == nil {
		return nil
	}
	return Authorize(req)
}

func (u *Updater) target() string {
	if u.Target != "" {
		return u.Target
	}
	return Target()
}

func (u *Updater) client() *http.Client {
	if u.Client != nil {
		return u.Client
	}
	return &http.Client{Timeout: 5 * time.Minute}
}

// Run passes every minute until ctx ends or the binary is replaced, the
// first pass after delay. A pass is a file read unless a check is due.
func (u *Updater) Run(ctx context.Context, delay time.Duration) {
	t := time.NewTimer(delay)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if u.Step(ctx) {
			return
		}
		t.Reset(time.Minute)
	}
}

// Step does one pass: check when a check is due and stage what it finds,
// then swap a staged release in when Quiet allows. It reports true once
// this process has swapped the binary. Errors are logged once per release,
// recorded in the state and never stop the loop.
func (u *Updater) Step(ctx context.Context) (done bool) {
	if u.applied {
		return true
	}
	log := logx.For("update")
	defer func() {
		if r := recover(); r != nil {
			log.Error("panic", "err", r)
			done = false
		}
	}()
	unlock, acquired, err := u.tryLock()
	if err != nil {
		log.Warn("update lock", "err", err)
		return false
	}
	if !acquired {
		return false
	}
	defer unlock()
	s := Load(u.Home)
	now := u.now()
	if s.Staged != "" && !Newer(s.Staged, u.Current) {
		os.Remove(u.stagedPath(s.Staged))
		s.Staged, s.StagedSum = "", ""
		saveLogged(u.Home, s)
	}
	if s.Staged == "" && now.Sub(s.CheckedAt) >= u.every() {
		s = u.check(ctx, s, now)
	}
	if s.Staged == "" {
		return false
	}
	if u.Quiet != nil && !u.Quiet() {
		if u.waiting != s.Staged {
			u.waiting = s.Staged
			log.Info("staged; waiting until no agent is working", "version", s.Staged)
		}
		return false
	}
	if err := u.apply(&s, now); err != nil {
		u.fail(&s, s.Staged, now, err)
		os.Remove(u.stagedPath(s.Staged))
		s.Staged, s.StagedSum = "", ""
		saveLogged(u.Home, s)
		return false
	}
	u.applied = true
	return true
}

// check asks for the latest release and stages it when it is newer.
func (u *Updater) check(ctx context.Context, s State, now time.Time) State {
	log := logx.For("update")
	s.CheckedAt = now
	latest, err := u.Latest(ctx)
	if err != nil {
		log.Info("check failed", "err", err) // offline is normal; try at the next interval
		saveLogged(u.Home, s)
		return s
	}
	s.Latest = latest
	if !Newer(latest, u.Current) || (s.Failed == latest && now.Sub(s.FailedAt) < RetryFailed) {
		saveLogged(u.Home, s)
		return s
	}
	sum, err := u.Stage(ctx, latest)
	if err != nil {
		u.fail(&s, latest, now, err)
		saveLogged(u.Home, s)
		return s
	}
	s.Staged, s.StagedSum = latest, sum
	s.Failed, s.FailedAt, s.Err = "", time.Time{}, ""
	log.Info("staged", "version", latest, "sha256", sum)
	saveLogged(u.Home, s)
	return s
}

// fail records a failed release and logs it once.
func (u *Updater) fail(s *State, version string, now time.Time, err error) {
	if s.Failed != version || s.Err != err.Error() {
		logx.For("update").Warn("upgrade failed; keeping the current binary", "version", version, "err", err)
	}
	s.Failed, s.FailedAt, s.Err = version, now, err.Error()
}

// Install checks, stages and applies the latest release now, without
// waiting for a quiet moment: `fleet update --now`. It returns the release
// installed, "" when the running one is the latest.
func (u *Updater) Install(ctx context.Context) (string, error) {
	unlock, acquired, err := u.tryLock()
	if err != nil {
		return "", err
	}
	if !acquired {
		return "", errors.New("another update is already in progress")
	}
	defer unlock()
	s := Load(u.Home)
	now := u.now()
	s.CheckedAt = now
	latest, err := u.Latest(ctx)
	if err != nil {
		saveLogged(u.Home, s)
		return "", err
	}
	s.Latest = latest
	if !Newer(latest, u.Current) {
		saveLogged(u.Home, s)
		return "", nil
	}
	sum, err := u.Stage(ctx, latest)
	if err == nil {
		s.Staged, s.StagedSum = latest, sum
		err = u.apply(&s, now)
	}
	if err != nil {
		u.fail(&s, latest, now, err)
		if s.Staged != "" {
			os.Remove(u.stagedPath(s.Staged))
		}
		s.Staged, s.StagedSum = "", ""
		saveLogged(u.Home, s)
		return "", err
	}
	u.applied = true
	return latest, nil
}
