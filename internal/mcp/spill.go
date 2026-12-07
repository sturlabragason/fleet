package mcp

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/sturlabragason/fleet/internal/rules"
	"github.com/sturlabragason/fleet/internal/supervisor"
)

// pageBytes is one page of fleet_brief file=…, well under the size at which
// an MCP client saves a reply to a file again.
const pageBytes = 8 << 10

// spillMark is in the name of every file Copilot CLI saves a long tool reply
// to; fleet_brief file=… reads only those under the temp dir (readRoots).
const spillMark = "copilot-tool-output"

// pinnedFile is the file= name for every pinned note.
const pinnedFile = "pinned"

// listFiles are the file= names fleet_brief reads from fleet's own state
// rather than a saved tool reply: every pinned note, every open item ranked
// as the brief ranks them, and the standing rules every worker gets
// (ADR-188: the admiral got none of them).
var listFiles = map[string]struct {
	name  string
	lines func(s *Server) []string
}{
	pinnedFile: {"pinned notes", func(s *Server) []string { return supervisor.Pinned(s.F.Home) }},
	"todo":     {"open items", (*Server).todoLines},
	"archived": {"archived items", (*Server).archivedLines},
	"rules":    {"standing user rules", func(s *Server) []string { r, _ := rules.List(rules.UserFile(s.F.Home)); return r }},
}

// readFile is fleet_brief file=…: a page of a saved tool reply or of a
// listFiles list from byte offset, or the lines matching query.
func (s *Server) readFile(a args) (string, error) {
	r, size, closeFn, err := s.openFile(a.File)
	if err != nil {
		return "", err
	}
	defer closeFn()
	name := a.File
	if l, ok := listFiles[name]; ok {
		name = l.name
	}
	if a.Query != "" {
		return grepPage(name, io.NewSectionReader(r, 0, size), a.Query)
	}
	return page(name, r, size, a.Offset)
}

func (s *Server) openFile(file string) (io.ReaderAt, int64, func(), error) {
	if l, ok := listFiles[file]; ok {
		text := ""
		if ls := l.lines(s); len(ls) > 0 {
			text = strings.Join(ls, "\n") + "\n"
		}
		return strings.NewReader(text), int64(len(text)), func() {}, nil
	}
	dir, rel, err := spillPath(file, s.readRoots())
	if err != nil {
		return nil, 0, nil, err
	}
	f, size, err := openSpill(dir, rel, file)
	if err != nil {
		return nil, 0, nil, err
	}
	return f, size, func() { _ = f.Close() }, nil
}

// readRoot is a dir fleet_brief file=… reads from, and the mark every file
// it reads there has in its name.
type readRoot struct{ dir, mark string }

// readRoots are the saved tool replies under the temp dir (the MCP server
// inherits the client's TMPDIR, so this is where it saves) and the old
// admiral's carry-over a reset saves under ~/.fleet/drafts (ADR-312).
func (s *Server) readRoots() []readRoot {
	return []readRoot{{os.TempDir(), spillMark}, {supervisor.DraftsDir(s.F.Home), supervisor.UnansweredMark}}
}

func refuseFile() error {
	return fmt.Errorf("file must be pinned, todo, rules, the path of a saved tool reply (a *%s* file in %s) or an admiral carry-over (a *%s* file in ~/.fleet/drafts)", spillMark, os.TempDir(), supervisor.UnansweredMark)
}

// spillPath is file as a path relative to the resolved dir of one of roots,
// when its name has that root's mark; anything else is refused, so the
// admiral can't read other files.
func spillPath(file string, roots []readRoot) (dir, rel string, err error) {
	if !filepath.IsAbs(file) {
		return "", "", refuseFile()
	}
	resolved, err := filepath.EvalSymlinks(file)
	if err != nil {
		return "", "", fmt.Errorf("read %s: %w", file, err)
	}
	for _, r := range roots {
		if !strings.Contains(filepath.Base(resolved), r.mark) {
			continue
		}
		if dir, err = filepath.EvalSymlinks(r.dir); err != nil {
			continue
		}
		if rel, err = filepath.Rel(dir, resolved); err == nil && filepath.IsLocal(rel) {
			return dir, rel, nil
		}
	}
	return "", "", refuseFile()
}

// openSpill opens rel inside dir through an os.Root, so a path component
// swapped for a symlink after spillPath checked it can't lead out of dir.
// The temp dir is shared: a FIFO or device there would block the server,
// so it opens without blocking and keeps only a regular file.
func openSpill(dir, rel, file string) (*os.File, int64, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, 0, fmt.Errorf("temp dir: %w", err)
	}
	defer func() { _ = root.Close() }()
	f, err := root.OpenFile(rel, os.O_RDONLY|openNonblock, 0)
	if err != nil {
		return nil, 0, fmt.Errorf("read %s: %w", file, err)
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		_ = f.Close()
		return nil, 0, refuseFile()
	}
	return f, st.Size(), nil
}

// page is up to pageBytes of r from byte offset off, ending on a line
// break when the page has one, with the offset of the next page.
func page(name string, r io.ReaderAt, size int64, off int) (string, error) {
	if off < 0 || int64(off) > size {
		return fmt.Sprintf("%s is %d bytes; offset %d is outside it\n", name, size, off), nil
	}
	// A few bytes before off and after the page let both ends land on a
	// rune start.
	from := max(int64(off)-utf8.UTFMax, 0)
	buf := make([]byte, min(int64(off)+pageBytes+utf8.UTFMax, size)-from)
	if _, err := r.ReadAt(buf, from); err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read %s: %w", name, err)
	}
	start := int(int64(off) - from)
	for start > 0 && start < len(buf) && !utf8.RuneStart(buf[start]) {
		start--
	}
	end := min(start+pageBytes, len(buf))
	if from+int64(end) < size {
		if nl := bytes.LastIndexByte(buf[start:end], '\n'); nl > 0 {
			end = start + nl + 1
		} else {
			for end > start && !utf8.RuneStart(buf[end]) {
				end--
			}
		}
	}
	at, next := from+int64(start), from+int64(end)
	head := fmt.Sprintf("%s, bytes %d-%d of %d", name, at, next, size)
	if next < size {
		head += fmt.Sprintf("; next page: offset=%d", next)
	} else {
		head += "; end"
	}
	return head + "\n" + string(buf[start:end]), nil
}

// grepPage is the lines of r that contain query (case-insensitive), each
// with its line number and byte offset, up to pageBytes.
func grepPage(name string, r io.Reader, query string) (string, error) {
	q := strings.ToLower(query)
	br := bufio.NewReader(r)
	var b strings.Builder
	n, shown, off := 0, 0, 0
	for i := 1; ; i++ {
		line, err := br.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", fmt.Errorf("read %s: %w", name, err)
		}
		at := off
		off += len(line)
		if strings.Contains(strings.ToLower(line), q) {
			n++
			line = strings.TrimRight(line, "\n")
			if rs := []rune(line); len(rs) > 400 {
				line = string(rs[:400]) + "…"
			}
			if entry := fmt.Sprintf("%d (offset=%d): %s\n", i, at, line); b.Len()+len(entry) <= pageBytes {
				b.WriteString(entry)
				shown++
			}
		}
		if err != nil {
			break
		}
	}
	head := fmt.Sprintf("%s: %d lines match %q", name, n, query)
	if shown < n {
		head += fmt.Sprintf(", first %d shown; narrow the query or page with offset", shown)
	}
	return head + "\n" + b.String(), nil
}
