package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/logx"
)

// Latest is the newest release's tag, from the redirect of /releases/latest
// (no API call, no rate limit), as install.sh finds it.
func (u *Updater) Latest(ctx context.Context) (string, error) {
	c := *u.client()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, u.base()+"/latest", nil)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(u.BuildCommand) == "" || u.hasCustomBase() {
		if err := authorize(req); err != nil {
			return "", err
		}
	}
	resp, err := c.Do(req)
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	loc := resp.Header.Get("Location")
	if loc == "" {
		return "", fmt.Errorf("latest release: %s with no redirect", resp.Status)
	}
	tag := loc[strings.LastIndex(loc, "/")+1:]
	if !tagRE.MatchString(tag) {
		return "", fmt.Errorf("latest release: %q is not a release tag", tag)
	}
	return tag, nil
}

func (u *Updater) stagedPath(version string) string {
	return filepath.Join(Dir(u.Home), "fleet-"+version+exeExt())
}

// Stage downloads release version, checks it against SHA256SUMS and its
// attestation, runs it, and leaves it at <home>/update/fleet-<version>. When
// BuildCommand is set, it runs that command instead of downloading assets. It
// returns the checked sum. Nothing is staged on any failure.
func (u *Updater) Stage(ctx context.Context, version string) (string, error) {
	if strings.TrimSpace(u.BuildCommand) != "" {
		path := u.stagedPath(version)
		tmp := strings.TrimSuffix(path, exeExt()) + ".part" + exeExt()
		return u.stageBuild(ctx, version, path, tmp)
	}
	asset := Asset(u.target())
	url := u.base() + "/download/" + version + "/"
	sums, err := u.get(ctx, url+"SHA256SUMS", maxSums)
	if err != nil {
		return "", err
	}
	if VerifySums != nil {
		sig, err := u.get(ctx, url+"SHA256SUMS.sig", maxSums)
		if err != nil {
			return "", err
		}
		if err := VerifySums(sums, sig); err != nil {
			return "", fmt.Errorf("SHA256SUMS signature: %w", err)
		}
	}
	want, err := sumFor(sums, asset)
	if err != nil {
		return "", err
	}
	bin, err := u.get(ctx, url+asset, maxBinary)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(bin)
	got := hex.EncodeToString(h[:])
	if got != want {
		return "", fmt.Errorf("checksum mismatch for %s: SHA256SUMS says %s, the download is %s", asset, want, got)
	}
	if err := os.MkdirAll(Dir(u.Home), 0o700); err != nil {
		return "", err
	}
	path := u.stagedPath(version)
	tmp := strings.TrimSuffix(path, exeExt()) + ".part" + exeExt()
	if err := os.WriteFile(tmp, bin, 0o755); err != nil {
		os.Remove(tmp)
		return "", err
	}
	verify, probe := u.Verify, u.Probe
	if verify == nil && VerifySums != nil {
		verify = func(string) error { return nil } // the signed sums cover it
	}
	if verify == nil {
		verify = Attest
	}
	if probe == nil {
		probe = Probe
	}
	if err := verify(tmp); err != nil {
		os.Remove(tmp)
		return "", err
	}
	if err := probe(tmp, version); err != nil {
		os.Remove(tmp)
		return "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return "", err
	}
	return got, nil
}

func (u *Updater) get(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if err := authorize(req); err != nil {
		return nil, err
	}
	resp, err := u.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s: %s", url, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", url, err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("download %s: larger than %d bytes", url, limit)
	}
	return data, nil
}

// sumFor finds asset's line in a SHA256SUMS file.
func sumFor(sums []byte, asset string) (string, error) {
	for line := range strings.SplitSeq(string(sums), "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == asset && len(f[0]) == 64 {
			return strings.ToLower(f[0]), nil
		}
	}
	return "", fmt.Errorf("SHA256SUMS has no line for %s", asset)
}

// apply copies the staged release beside Exe and renames it over Exe, so
// the swap is one step even while fleet runs from it. The old binary stays
// hard-linked at <home>/update/fleet-<current>.prev when the filesystem
// allows, for a manual rollback.
func (u *Updater) apply(s *State, now time.Time) error {
	staged := u.stagedPath(s.Staged)
	data, err := os.ReadFile(staged)
	if err != nil {
		return err
	}
	h := sha256.Sum256(data)
	if hex.EncodeToString(h[:]) != s.StagedSum {
		return errors.New("staged binary changed since it was verified")
	}
	fi, err := os.Stat(u.Exe)
	if err != nil {
		return err
	}
	tmp := filepath.Join(filepath.Dir(u.Exe), fmt.Sprintf(".fleet.new.%d%s", os.Getpid(), exeExt()))
	if err := os.WriteFile(tmp, data, fi.Mode().Perm()|0o500); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("cannot write beside %s: %w", u.Exe, err)
	}
	prev := filepath.Join(Dir(u.Home), "fleet-"+u.Current+".prev")
	os.Remove(prev)
	_ = os.Link(u.Exe, prev) // best effort: another filesystem has no hard link
	// Recorded before the rename: the watcher re-execs as soon as it sees
	// the new file, and nothing after the rename may be needed to keep it.
	before := s.Applied
	s.Applied = &Applied{From: u.Current, To: s.Staged, At: now, Exe: u.Exe}
	if err := save(u.Home, *s); err != nil {
		os.Remove(tmp)
		s.Applied = before
		return err
	}
	// Windows renames a running exe but never replaces it: move it aside
	// first. The .old copy goes once nothing runs it, on a later apply.
	old := ""
	if runtime.GOOS == "windows" {
		old = u.Exe + ".old"
		os.Remove(old)
		if err := os.Rename(u.Exe, old); err != nil {
			os.Remove(tmp)
			s.Applied = before
			return err
		}
	}
	if err := os.Rename(tmp, u.Exe); err != nil {
		if old != "" {
			if rerr := os.Rename(old, u.Exe); rerr != nil {
				logx.For("update").Error("old binary not put back", "old", old, "exe", u.Exe, "err", rerr)
			}
		}
		os.Remove(tmp)
		s.Applied = before
		return err
	}
	os.Remove(staged)
	logx.For("update").Info("upgraded", "from", u.Current, "to", s.Staged, "exe", u.Exe)
	s.Staged, s.StagedSum, s.Failed, s.FailedAt, s.Err = "", "", "", time.Time{}, ""
	return save(u.Home, *s)
}
