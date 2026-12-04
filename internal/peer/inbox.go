package peer

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"sync"

	"github.com/sturlabragason/fleet/internal/logx"
)

// unreadCache is unread.json: the counts and the inbox size they were taken
// at, so a crash between the inbox append and the cache write is noticed.
type unreadCache struct {
	Size   int64          `json:"size"`
	Counts map[string]int `json:"counts"`
}

// inboxIndex caches what receive needs from inbox.jsonl (which ids each
// peer has delivered, how many messages, unread per admiral) so a message
// costs one append, not a re-read of the whole inbox. It is keyed by the
// file's size, mtime and inode: a write by another process rebuilds it.
type inboxIndex struct {
	mu     sync.Mutex
	key    [3]int64
	ok     bool
	ids    map[string]bool // peer id + "/" + envelope id
	n      map[string]int  // messages per peer id
	unread map[string]int  // unread per admiral
}

var inboxIndexes sync.Map // inbox path -> *inboxIndex

func statKey(fi os.FileInfo) [3]int64 {
	k := [3]int64{fi.Size(), fi.ModTime().UnixNano()}
	k[2] = inode(fi)
	return k
}

func (ix *inboxIndex) add(m Message) {
	ix.ids[m.PeerID+"/"+m.ID] = true
	ix.n[m.PeerID]++
	if !m.Read {
		ix.unread[m.Admiral]++
	}
}

// withIndex runs fn with the index brought up to date with inbox.jsonl.
func (s *Store) withIndex(fn func(*inboxIndex) error) error {
	v, _ := inboxIndexes.LoadOrStore(s.path(fileInbox), &inboxIndex{})
	ix := v.(*inboxIndex)
	ix.mu.Lock()
	defer ix.mu.Unlock()
	var key [3]int64
	fi, err := os.Stat(s.path(fileInbox))
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return err
	default:
		key = statKey(fi)
	}
	if !ix.ok || ix.key != key {
		all, err := s.readInbox()
		if err != nil {
			ix.ok = false
			return err
		}
		ix.ids, ix.n, ix.unread = map[string]bool{}, map[string]int{}, map[string]int{}
		for _, m := range all {
			ix.add(m)
		}
		ix.key, ix.ok = key, true
	}
	return fn(ix)
}

// inboxHas reports whether peerID already delivered envelope id, and how
// many messages from peerID the inbox holds.
func (s *Store) inboxHas(peerID, id string) (has bool, n int, err error) {
	err = s.withIndex(func(ix *inboxIndex) error {
		has, n = ix.ids[peerID+"/"+id], ix.n[peerID]
		return nil
	})
	return has, n, err
}

// appendInbox adds m to inbox.jsonl unless that peer already delivered its
// id, then refreshes the unread cache. It runs under the store lock.
func (s *Store) appendInbox(m Message) error {
	return s.withIndex(func(ix *inboxIndex) error {
		if ix.ids[m.PeerID+"/"+m.ID] {
			return nil
		}
		if err := appendLine(s.path(fileInbox), m); err != nil {
			ix.ok = false
			return err
		}
		ix.add(m)
		fi, err := os.Stat(s.path(fileInbox))
		if err != nil {
			ix.ok = false
			return nil //nolint:nilerr // filed; the index rebuilds on next use
		}
		ix.key = statKey(fi)
		if err := writeJSON(s.path(fileUnread), unreadCache{Size: fi.Size(), Counts: ix.unread}); err != nil {
			// The line is filed; Unread recounts when the cache size is stale.
			logx.For("peer").Warn("could not update unread cache", "err", err)
		}
		return nil
	})
}

func (s *Store) writeUnread(all []Message) error {
	fi, err := os.Stat(s.path(fileInbox))
	if err != nil {
		return err
	}
	return writeJSON(s.path(fileUnread), unreadCache{Size: fi.Size(), Counts: countUnread(all)})
}

func (s *Store) readInbox() ([]Message, error) {
	f, err := os.Open(s.path(fileInbox))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Message
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	n := 0
	for sc.Scan() {
		n++
		if len(sc.Bytes()) == 0 {
			continue
		}
		var m Message
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			return nil, fmt.Errorf("%s line %d does not parse (%w): fix or move it aside", s.path(fileInbox), n, err)
		}
		out = append(out, m)
	}
	return out, sc.Err()
}

// Inbox returns received mail, newest last.
func (s *Store) Inbox(o InboxOpts) ([]Message, error) {
	var out []Message
	read := func(all []Message) []int {
		var idx []int
		for i, m := range all {
			if o.admiralOK(m.Admiral) && (o.Peer == "" || m.Peer == o.Peer) && (!o.Unread || !m.Read) {
				idx = append(idx, i)
			}
		}
		if o.Limit > 0 && len(idx) > o.Limit {
			idx = idx[len(idx)-o.Limit:]
		}
		return idx
	}
	if !o.MarkRead {
		all, err := s.readInbox()
		if err != nil {
			return nil, err
		}
		for _, i := range read(all) {
			out = append(out, all[i])
		}
		return out, nil
	}
	err := s.update(func(*tx) error {
		all, err := s.readInbox()
		if err != nil {
			return err
		}
		changed := false
		for _, i := range read(all) {
			out = append(out, all[i])
			if !all[i].Read {
				all[i].Read = true
				changed = true
			}
		}
		if !changed {
			return nil
		}
		var buf []byte
		for _, m := range all {
			b, _ := json.Marshal(m)
			buf = append(append(buf, b...), '\n')
		}
		if err := writeAtomic(s.path(fileInbox), buf); err != nil {
			return err
		}
		return s.writeUnread(all)
	})
	return out, err
}

func (o InboxOpts) admiralOK(a string) bool {
	if o.Admiral == "" && len(o.Admirals) == 0 {
		return true
	}
	return (o.Admiral != "" && a == o.Admiral) || slices.Contains(o.Admirals, a)
}

func countUnread(all []Message) map[string]int {
	c := map[string]int{}
	for _, m := range all {
		if !m.Read {
			c[m.Admiral]++
		}
	}
	return c
}

// Unread counts unread mail per owning admiral from a small cache file kept
// beside the inbox; it counts the inbox itself when the cache is missing,
// broken or was taken at another inbox size.
func (s *Store) Unread() (map[string]int, error) {
	fi, err := os.Stat(s.path(fileInbox))
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]int{}, nil
	}
	if err != nil {
		return nil, err
	}
	var c unreadCache
	if b, err := os.ReadFile(s.path(fileUnread)); err == nil && json.Unmarshal(b, &c) == nil && c.Size == fi.Size() && c.Counts != nil {
		return c.Counts, nil
	}
	all, err := s.readInbox()
	if err != nil {
		return nil, err
	}
	return countUnread(all), nil
}
