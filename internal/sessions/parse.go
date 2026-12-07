package sessions

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// maxRead bounds how much of one transcript is read.
const maxRead = 256 << 10

func parse(c cand) Session {
	s := Session{ID: c.id, Store: c.src.pattern, Path: c.path, Updated: c.mtime}
	var prompt string
	if st, err := os.Stat(c.path); err == nil && st.IsDir() {
		prompt = parseCopilot(&s)
	} else {
		prompt = parseClaude(&s)
	}
	s.HasPrompt = prompt != ""
	s.Worker = WorkerPrompt(prompt)
	if s.Title == "" {
		s.Title = prompt
	}
	s.Title = OneLine(s.Title, 200)
	s.Profile = suggest(c.src.profiles, s.Model)
	return s
}

// lines calls fn for each line in the first maxRead bytes of path until fn returns false.
func lines(path string, fn func(string) bool) {
	fh, err := os.Open(path)
	if err != nil {
		return
	}
	defer fh.Close()
	sc := bufio.NewScanner(io.LimitReader(fh, maxRead))
	sc.Buffer(make([]byte, 64<<10), maxRead+1)
	for sc.Scan() {
		if !fn(sc.Text()) {
			return
		}
	}
}

// parseCopilot reads workspace.yaml and the start of events.jsonl; returns the first prompt.
func parseCopilot(s *Session) string {
	var name, summary string
	lines(filepath.Join(s.Path, "workspace.yaml"), func(l string) bool {
		k, v, ok := strings.Cut(l, ":")
		if !ok || strings.HasPrefix(l, " ") {
			return true
		}
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		if v == "|" || v == ">" {
			v = ""
		}
		switch k {
		case "cwd":
			s.Dir = v
		case "branch":
			s.Branch = v
		case "name":
			name = v
		case "summary":
			summary = v
		}
		return true
	})
	s.Title = name
	if s.Title == "" {
		s.Title = summary
	}
	var prompt string
	lines(filepath.Join(s.Path, "events.jsonl"), func(l string) bool {
		start := strings.Contains(l, `"session.start"`)
		if !start && !strings.Contains(l, `"user.message"`) {
			return true
		}
		var e struct {
			Type string
			Data struct {
				SelectedModel string
				Content       any
				Context       struct{ Cwd, Branch string }
			}
		}
		if json.Unmarshal([]byte(l), &e) != nil {
			return true
		}
		switch e.Type {
		case "session.start":
			s.Model = e.Data.SelectedModel
			if s.Dir == "" {
				s.Dir = e.Data.Context.Cwd
			}
			if s.Branch == "" {
				s.Branch = e.Data.Context.Branch
			}
		case "user.message":
			if c, ok := e.Data.Content.(string); ok && strings.TrimSpace(c) != "" {
				prompt = c
			}
		}
		return prompt == "" || s.Model == ""
	})
	return prompt
}

// parseClaude reads the start of a Claude transcript; returns the first prompt.
func parseClaude(s *Session) string {
	var custom, summary, prompt string
	lines(s.Path, func(l string) bool {
		var e struct {
			Type, CustomTitle, Summary, Cwd, GitBranch string
			IsMeta                                     bool
			Message                                    struct {
				Model   string
				Content json.RawMessage
			}
		}
		if json.Unmarshal([]byte(l), &e) != nil {
			return true
		}
		switch e.Type {
		case "custom-title":
			if e.CustomTitle != "" {
				custom = e.CustomTitle
			}
		case "summary":
			if summary == "" {
				summary = e.Summary
			}
		case "assistant":
			if s.Model == "" && e.Message.Model != "" && !strings.HasPrefix(e.Message.Model, "<") {
				s.Model = e.Message.Model
			}
		case "user":
			if s.Dir == "" {
				s.Dir = e.Cwd
			}
			if s.Branch == "" {
				s.Branch = e.GitBranch
			}
			if prompt == "" && !e.IsMeta {
				prompt = UserText(e.Message.Content)
			}
		}
		return true
	})
	switch {
	case custom != "":
		s.Title = custom
	case summary != "":
		s.Title = summary
	}
	return prompt
}

// UserText is the text of a user message (string or [{type:text}]); empty for
// tool results and wrapped command/caveat messages.
func UserText(raw json.RawMessage) string {
	var str string
	if json.Unmarshal(raw, &str) != nil {
		var parts []struct{ Type, Text string }
		if json.Unmarshal(raw, &parts) != nil {
			return ""
		}
		for _, p := range parts {
			if p.Type == "text" && strings.TrimSpace(p.Text) != "" {
				str = p.Text
				break
			}
		}
	}
	str = strings.TrimSpace(str)
	if strings.HasPrefix(str, "<") {
		return ""
	}
	return str
}

// CopilotCwd is the cwd line of a Copilot session folder's workspace.yaml,
// or "" when it has none. It is the one reader of that file's cwd (adopt,
// recall and session discovery share it).
func CopilotCwd(sessionDir string) string {
	var cwd string
	lines(filepath.Join(sessionDir, "workspace.yaml"), func(l string) bool {
		if v, ok := strings.CutPrefix(l, "cwd:"); ok {
			cwd = strings.Trim(strings.TrimSpace(v), `"'`)
			return false
		}
		return true
	})
	return cwd
}
