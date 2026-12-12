package deliver

import "strings"

// shellInfo are the fence info strings LastCommand takes as a command; an
// unlabelled fence counts too.
var shellInfo = map[string]bool{"sh": true, "bash": true, "shell": true, "console": true, "zsh": true,
	"fish": true, "shell-session": true, "shellsession": true, "pwsh": true, "powershell": true, "ps1": true, "cmd": true, "bat": true}

// LastCommand is the newest command a reply hands the user to run (ADR-329):
// the last fenced shell or unlabelled block, a line that starts with "! "
// (the agent prompt's shell escape) or an inline code span that starts with
// "! " or "sudo ", whichever comes last. A block whose lines carry a "$ "
// prompt keeps only those lines, without the prompt. "" when there is none.
func LastCommand(text string) string {
	var last string
	var block []string
	in, take := false, false
	fence := ""
	for l := range strings.SplitSeq(text, "\n") {
		t := strings.TrimSpace(l)
		if in {
			if strings.HasPrefix(t, fence) && strings.Trim(t, fence[:1]) == "" {
				if c := blockCommand(block); take && c != "" {
					last = c
				}
				in, block = false, nil
				continue
			}
			block = append(block, l)
			continue
		}
		if f := fenceOf(t); f != "" {
			info := strings.ToLower(strings.Fields(strings.TrimLeft(t, f[:1]) + " x")[0])
			in, fence, take = true, f, info == "x" || shellInfo[info]
			continue
		}
		if c := lineCommand(t); c != "" {
			last = c
		}
	}
	if c := blockCommand(block); in && take && c != "" {
		last = c // a reply cut off inside its block
	}
	return last
}

// fenceOf is the opening fence of t (``` or ~~~, or longer), else "".
func fenceOf(t string) string {
	for _, c := range []string{"`", "~"} {
		n := len(t) - len(strings.TrimLeft(t, c))
		if n >= 3 {
			return strings.Repeat(c, n)
		}
	}
	return ""
}

// lineCommand is the command on one prose line: the whole line after a
// list or quote marker when it starts with "! ", else the last inline code
// span that starts with "! " or "sudo ".
func lineCommand(t string) string {
	t = strings.TrimLeft(t, "-*>• ")
	if strings.HasPrefix(t, "! ") {
		return strings.TrimSpace(strings.Trim(t, "`"))
	}
	var last string
	for i, s := range strings.Split(t, "`") {
		s = strings.TrimSpace(s)
		if i%2 == 1 && (strings.HasPrefix(s, "! ") || strings.HasPrefix(s, "sudo ")) {
			last = s
		}
	}
	return last
}

// blockCommand is a code block's command text: the lines after a "$ "
// prompt when any line has one, else the block, dedented and trimmed.
func blockCommand(lines []string) string {
	var prompted []string
	for _, l := range lines {
		if t := strings.TrimSpace(l); strings.HasPrefix(t, "$ ") {
			prompted = append(prompted, strings.TrimPrefix(t, "$ "))
		}
	}
	if len(prompted) > 0 {
		return strings.Join(prompted, "\n")
	}
	indent := -1
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		if n := len(l) - len(strings.TrimLeft(l, " \t")); indent < 0 || n < indent {
			indent = n
		}
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		if len(l) >= indent && indent > 0 {
			l = l[indent:]
		}
		out[i] = strings.TrimRight(l, " \t")
	}
	return strings.Trim(strings.Join(out, "\n"), "\n")
}
