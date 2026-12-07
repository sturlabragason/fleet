package fleet

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/acphost"
	"github.com/sturlabragason/fleet/internal/status"
)

// transcriptTail is how much of a transcript Refresh reads each poll.
const transcriptTail = 64 << 10

// transcript is what Refresh takes from an acp agent's transcript.
type transcript struct {
	Size      int64
	SessionID string    // the latest session entry
	Line      string    // the last line worth a tile
	Error     string    // the last error entry
	Lines     []string  // the tail, rendered as plain lines
	UserAt    time.Time // the newest entry the user typed in the pane (ADR-82)
	// SessionLimit: the agent's last words are its tool's session-limit
	// notice (ADR-314).
	SessionLimit bool
}

// readTranscript reads the transcript's tail. full reads the whole file,
// so a session id written long ago is still found.
func readTranscript(path string, full bool) transcript {
	var t transcript
	fh, err := os.Open(path)
	if err != nil {
		return t
	}
	defer fh.Close()
	st, err := fh.Stat()
	if err != nil {
		return t
	}
	t.Size = st.Size()
	off := int64(0)
	if !full && t.Size > transcriptTail {
		off = t.Size - transcriptTail
	}
	b, err := io.ReadAll(io.NewSectionReader(fh, off, t.Size-off))
	if err != nil {
		return t
	}
	if off > 0 {
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:]
		}
	}
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		var e acphost.Entry
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		switch e.Kind {
		case acphost.KindSession:
			if e.SessionID != "" {
				t.SessionID = e.SessionID
			}
		case acphost.KindError:
			t.Error = e.Text
		case acphost.KindAgent, acphost.KindTool:
			t.SessionLimit = sessionLimitEntry(e, t.SessionLimit)
		}
		if e.By == acphost.ByPane && e.At.After(t.UserAt) {
			t.UserAt = e.At
		}
		t.Lines = append(t.Lines, renderEntry(e)...)
	}
	for _, v := range slices.Backward(t.Lines) {
		if l := strings.TrimSpace(v); l != "" {
			t.Line = status.Cut(l, 200)
			break
		}
	}
	if len(t.Lines) > 200 {
		t.Lines = t.Lines[len(t.Lines)-200:]
	}
	return t
}

// renderEntry is an entry as the plain lines a tile or a crash report
// shows. Status changes, thoughts and session starts show nothing.
func renderEntry(e acphost.Entry) []string {
	switch e.Kind {
	case acphost.KindUser:
		return []string{"> " + firstLine(e.Text)}
	case acphost.KindAgent:
		return strings.Split(strings.TrimRight(e.Text, "\n"), "\n")
	case acphost.KindTool:
		if e.Status != "" {
			return []string{"• " + e.Title + " [" + e.Status + "]"}
		}
		return []string{"• " + e.Title}
	case acphost.KindPermission:
		var opts []string
		for _, o := range e.Options {
			opts = append(opts, o.Name)
		}
		return []string{"? " + e.Title + ": " + strings.Join(opts, " / ")}
	case acphost.KindAnswer:
		return []string{"→ " + e.Text}
	case acphost.KindError:
		return []string{"error: " + e.Text}
	}
	return nil
}

func firstLine(s string) string {
	l, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return l
}

// acpScreen is the transcript's last n lines (n <= 0: its tail), in place
// of a pane capture.
func (f *Fleet) acpScreen(name string, n int) string {
	ls := readTranscript(acphost.TranscriptPath(f.Home, name), false).Lines
	if n > 0 && len(ls) > n {
		ls = ls[len(ls)-n:]
	}
	return strings.Join(ls, "\n")
}
