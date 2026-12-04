package deliver

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/sysx"
)

// Keep is how many deliveries the log holds; older ones and their text go.
const Keep = 200

// Record is one line of <fleet home>/deliveries.jsonl.
type Record struct {
	ID     string    `json:"id"`
	T      time.Time `json:"t"`
	Who    string    `json:"who"`
	Src    string    `json:"src"`  // absolute path, URL or "stdin"
	Name   string    `json:"name"` // --title, else the file's base name
	Action string    `json:"action"`
	As     string    `json:"as,omitempty"`
	Bytes  int       `json:"bytes"`
	Opened string    `json:"opened,omitempty"` // what the opener was given
	Text   bool      `json:"text,omitempty"`   // deliveries/<id>.txt holds the text
}

func logPath(home string) string        { return filepath.Join(home, "deliveries.jsonl") }
func textPath(home, id string) string   { return filepath.Join(home, "deliveries", id+".txt") }
func (r Record) Has(action string) bool { return strings.Contains(r.Action, action) }
func newID(t time.Time) string {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	return t.UTC().Format("20060102-150405") + "-" + hex.EncodeToString(b)
}

// Append logs r, keeping text (stdin or a copy) beside it so --last can redo
// it after the source is gone. Under an exclusive lock the log is rewritten
// through a temp file and a rename, so readers never see half a line.
func Append(home string, r Record, text []byte) (Record, error) {
	if err := os.MkdirAll(filepath.Join(home, "deliveries"), 0o700); err != nil {
		return r, err
	}
	lf, err := os.OpenFile(filepath.Join(home, "deliveries.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return r, err
	}
	defer lf.Close()
	if err := sysx.Flock(lf, sysx.LockEx); err != nil {
		return r, err
	}
	defer func() { _ = sysx.Flock(lf, sysx.LockUn) }()

	if r.ID == "" {
		r.ID = newID(r.T)
	}
	if text != nil {
		if err := os.WriteFile(textPath(home, r.ID), text, 0o600); err != nil {
			return r, err
		}
		r.Text = true
	}
	line, err := json.Marshal(r)
	if err != nil {
		return r, err
	}
	lines := append(readLines(home), string(line))
	if drop := len(lines) - Keep; drop > 0 {
		for _, l := range lines[:drop] {
			var old Record
			if json.Unmarshal([]byte(l), &old) == nil && old.ID != "" && !strings.ContainsAny(old.ID, `/\.`) {
				_ = os.Remove(textPath(home, old.ID))
			}
		}
		lines = lines[drop:]
	}
	tmp := logPath(home) + ".tmp"
	if err := os.WriteFile(tmp, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		return r, err
	}
	return r, os.Rename(tmp, logPath(home))
}

func readLines(home string) []string {
	b, err := os.ReadFile(logPath(home))
	if err != nil {
		return nil
	}
	var out []string
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		if l := strings.TrimSpace(sc.Text()); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// List is every logged delivery, oldest first; a broken line is skipped.
func List(home string) ([]Record, error) {
	if _, err := os.Stat(logPath(home)); os.IsNotExist(err) {
		return nil, nil
	}
	var out []Record
	for _, l := range readLines(home) {
		var r Record
		if json.Unmarshal([]byte(l), &r) == nil {
			out = append(out, r)
		}
	}
	return out, nil
}

// Text is the kept text of r.
func Text(home string, r Record) ([]byte, error) {
	if !r.Text || strings.ContainsAny(r.ID, `/\.`) {
		return nil, os.ErrNotExist
	}
	return os.ReadFile(textPath(home, r.ID))
}
