package deliver

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// MaxCopy is the most fleet deliver puts on the clipboard.
const MaxCopy = 1 << 20

// ErrNoRich is what Env.Copy returns when the clipboard tool cannot offer
// text/html (pbcopy, xsel); the delivery then copies plain text.
var ErrNoRich = errors.New("this clipboard tool has no rich text")

// Env is the machine side of a delivery; tests swap Copy and Open.
type Env struct {
	Home    string // fleet home: deliveries.jsonl and deliveries/
	HTMLDir string // where a local .html is copied before it is opened
	CopyAs  Format // --as default for markdown input
	Who     string
	Now     func() time.Time
	Copy    func(data []byte, mime string) error
	Open    func(target string) error
}

// Request is one fleet deliver call.
type Request struct {
	Src        string // file, URL or "-" for stdin
	Stdin      io.Reader
	Copy, Open bool // neither: by kind
	As         string
	Title      string
}

// source is what gets delivered, from a request or a logged record.
type source struct {
	src, name string
	path, url string
	text      []byte // set for stdin and for copies
	size      int
	md        bool
}

func isURL(s string) bool {
	l := strings.ToLower(s)
	return strings.HasPrefix(l, "https://") || strings.HasPrefix(l, "http://")
}

func isMarkdown(p string) bool {
	e := strings.ToLower(filepath.Ext(p))
	return e == ".md" || e == ".markdown"
}

// Deliver copies and/or opens q.Src, logs it and returns the record and the
// one line to print.
func Deliver(e Env, q Request) (Record, string, error) {
	s := source{src: q.Src, name: q.Title}
	switch {
	case q.Src == "":
		return Record{}, "", errors.New("nothing to deliver: give a file, a URL or - for stdin")
	case q.Src == "-":
		s.src, s.md = "stdin", true
		if s.name == "" {
			s.name = "stdin"
		}
		b, err := io.ReadAll(io.LimitReader(q.Stdin, MaxCopy+1))
		if err != nil {
			return Record{}, "", err
		}
		if len(b) > MaxCopy {
			return Record{}, "", errors.New("stdin is over 1 MB: refusing to copy it")
		}
		s.text = b
	case strings.HasPrefix(q.Src, "-"):
		return Record{}, "", fmt.Errorf("refusing %q: it looks like a flag, not a file", q.Src)
	case isURL(q.Src):
		s.url, s.text = q.Src, []byte(q.Src)
		if s.name == "" {
			s.name = q.Src
		}
	default:
		abs, err := filepath.Abs(q.Src)
		if err != nil {
			return Record{}, "", err
		}
		s.src, s.path, s.md = abs, abs, isMarkdown(abs)
		if s.name == "" {
			s.name = filepath.Base(abs)
		}
	}
	cp, op := q.Copy, q.Open
	if !cp && !op {
		e := strings.ToLower(filepath.Ext(s.path))
		cp = s.src == "stdin" || e == ".md" || e == ".markdown" || e == ".txt"
		op = !cp
	}
	if cp && s.path != "" {
		if err := s.load(); err != nil {
			return Record{}, "", err
		}
	}
	as := Plain
	if s.md {
		as = e.CopyAs
	}
	if q.As != "" {
		f, err := ParseFormat(q.As)
		if err != nil {
			return Record{}, "", err
		}
		as = f
	}
	if s.url != "" {
		as = MD // a URL is copied as it is
	}
	return e.do(s, cp, op, as)
}

// load reads a local file for a copy: it must exist, not be empty and be at
// most MaxCopy.
func (s *source) load() error {
	fi, err := os.Stat(s.path)
	switch {
	case err != nil:
		return err
	case fi.IsDir():
		return fmt.Errorf("%s is a directory", s.path)
	case fi.Size() > MaxCopy:
		return fmt.Errorf("%s is %s bytes, over 1 MB: refusing to copy it", s.name, comma(int(fi.Size())))
	}
	b, err := os.ReadFile(s.path)
	s.text = b
	return err
}

func (e Env) do(s source, cp, op bool, as Format) (Record, string, error) {
	if s.path != "" && s.text == nil {
		fi, err := os.Stat(s.path)
		if err != nil {
			return Record{}, "", err
		}
		if fi.IsDir() {
			return Record{}, "", fmt.Errorf("%s is a directory", s.path)
		}
		s.size = int(fi.Size())
	} else {
		s.size = len(s.text)
	}
	if s.size == 0 || (s.text != nil && strings.TrimSpace(string(s.text)) == "") {
		return Record{}, "", fmt.Errorf("%s is empty: nothing to deliver", s.name)
	}
	now := time.Now
	if e.Now != nil {
		now = e.Now
	}
	r := Record{T: now(), Who: e.Who, Src: s.src, Name: s.name, Bytes: s.size}
	var said []string
	if cp {
		note, err := e.copy(s, &as)
		if err != nil {
			return Record{}, "", fmt.Errorf("copy: %w", err)
		}
		r.Action, r.As = "copy", string(as)
		said = append(said, fmt.Sprintf("copied %s to the clipboard as %s (%s chars)%s", s.name, as, comma(utf8.RuneCount(s.text)), note))
	}
	if op {
		target, err := e.target(s)
		if err != nil {
			return Record{}, "", err
		}
		if err := e.Open(target); err != nil {
			return Record{}, "", fmt.Errorf("open %s: %w", target, err)
		}
		r.Opened = target
		r.Action = strings.TrimPrefix(r.Action+"+open", "+")
		msg := "opened " + s.name
		if s.path != "" && target != s.path {
			msg += " from " + target
		}
		said = append(said, msg)
	}
	var keep []byte
	if cp || s.src == "stdin" {
		keep = s.text
	}
	r, err := Append(e.Home, r, keep)
	if err != nil {
		return r, "", fmt.Errorf("delivered, but the log failed: %w", err)
	}
	return r, "delivered: " + strings.Join(said, " and "), nil
}

// copy puts s on the clipboard as *as; a tool without rich text gets plain.
func (e Env) copy(s source, as *Format) (string, error) {
	text := string(s.text)
	if as.Rich() {
		err := e.Copy([]byte(ToHTML(text, *as)), "text/html")
		if !errors.Is(err, ErrNoRich) {
			return "", err
		}
		*as = Plain
		if err := e.Copy([]byte(ToPlain(text)), "text/plain"); err != nil {
			return "", err
		}
		return " (" + ErrNoRich.Error() + ")", nil
	}
	if *as == Plain && s.md {
		text = ToPlain(text)
	}
	return "", e.Copy([]byte(text), "text/plain")
}

// target is what the opener gets: a URL as is, a local .html copied into
// HTMLDir (the sandboxed browser can read it there) unless it is there
// already, any other file in place.
func (e Env) target(s source) (string, error) {
	if s.url != "" {
		return s.url, nil
	}
	if s.path == "" {
		return "", errors.New("--open needs a file or a URL, not stdin")
	}
	ext := strings.ToLower(filepath.Ext(s.path))
	if (ext != ".html" && ext != ".htm") || filepath.Dir(s.path) == filepath.Clean(e.HTMLDir) {
		return s.path, nil
	}
	b, err := os.ReadFile(s.path)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(e.HTMLDir, 0o755); err != nil {
		return "", err
	}
	base := strings.TrimSuffix(filepath.Base(s.path), filepath.Ext(s.path))
	for i := range 1000 {
		name := base + ext
		if i > 0 {
			name = base + "-" + strconv.Itoa(i) + ext
		}
		p := filepath.Join(e.HTMLDir, name)
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		_, err = f.Write(b)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		return p, err
	}
	return "", fmt.Errorf("no free name for %s in %s", base+ext, e.HTMLDir)
}

// Redo delivers the nth-last record again (1 = the newest): a copy from its
// kept text (or the file, if the text is gone), an open of what was opened.
func Redo(e Env, n int) (Record, string, error) {
	rs, err := List(e.Home)
	if err != nil {
		return Record{}, "", err
	}
	if n < 1 || n > len(rs) {
		return Record{}, "", fmt.Errorf("no delivery %d: %d logged (fleet deliver --ls)", n, len(rs))
	}
	r := rs[len(rs)-n]
	s := source{src: r.Src, name: r.Name, md: r.Src == "stdin" || isMarkdown(r.Src)}
	if r.Has("copy") {
		if s.text, err = Text(e.Home, r); err != nil {
			if r.Src == "stdin" || isURL(r.Src) {
				return Record{}, "", fmt.Errorf("the text of delivery %d is gone", n)
			}
			s.path = r.Src
			if err := s.load(); err != nil {
				return Record{}, "", err
			}
		}
	}
	if r.Has("open") {
		if isURL(r.Opened) {
			s.url = r.Opened
			if s.text == nil {
				s.text = []byte(r.Opened)
			}
		} else {
			s.path = r.Opened
		}
	}
	as := Format(r.As)
	if as == "" {
		as = Plain
	}
	return e.do(s, r.Has("copy"), r.Has("open"), as)
}

// comma formats n with thousands separators: 1204 -> 1,204.
func comma(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}
