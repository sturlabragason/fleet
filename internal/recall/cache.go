package recall

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// cacheTTL is how long a session search's answer is reused: agents retry
// the same recall within minutes, and each call would rerun cass.
const cacheTTL = 10 * time.Minute

type cachedSessions struct {
	At       time.Time     `json:"at"`
	Hits     []Hit         `json:"hits"`
	IndexAge time.Duration `json:"index_age_ns"`
}

func cacheDir(home string) string { return filepath.Join(home, "cache", "recall") }

// DropCache forgets every cached session search, after `cass index` has
// changed what a search would find.
func DropCache(home string) {
	if home != "" {
		_ = os.RemoveAll(cacheDir(home)) // a cache left behind only expires later
	}
}

// sessionsCached is cassSearch plus IndexAge, answered from
// <home>/cache/recall for cacheTTL. Errors are not cached; with no home
// there is no cache.
func sessionsCached(ctx context.Context, home, query string, days, limit int, now time.Time) ([]Hit, time.Duration, error) {
	p := ""
	if home != "" {
		sum := sha256.Sum256(fmt.Appendf(nil, "%s\x00%d\x00%d", query, days, limit))
		p = filepath.Join(cacheDir(home), hex.EncodeToString(sum[:12])+".json")
		var c cachedSessions
		if b, err := os.ReadFile(p); err == nil && json.Unmarshal(b, &c) == nil && now.Sub(c.At) < cacheTTL && !c.At.After(now) {
			if c.IndexAge > 0 {
				c.IndexAge += now.Sub(c.At)
			}
			return c.Hits, c.IndexAge, nil
		}
	}
	hits, err := cassSearch(ctx, query, days, limit)
	if err != nil {
		return nil, 0, err
	}
	age, _ := IndexAge(ctx)
	if p != "" {
		// A failed cache write only costs the next call a fresh search.
		if b, err := json.Marshal(cachedSessions{At: now, Hits: hits, IndexAge: age}); err == nil && os.MkdirAll(filepath.Dir(p), 0o700) == nil {
			_ = os.WriteFile(p, b, 0o600)
		}
	}
	return hits, age, nil
}
