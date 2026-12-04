// Package deliver hands an agent's result to the user: text onto the
// clipboard (rich for Teams and Outlook), pages and files opened where the
// desktop can show them, each delivery logged (docs/design/threads-peer-deliver.md "Deliver").
package deliver

import (
	"fmt"
	"html"
	"regexp"
	"strings"
)

// Format is what --as names: how a copy reaches the clipboard.
type Format string

const (
	Teams   Format = "teams"   // text/html, minimal inline styles (Teams drops classes and most CSS)
	Outlook Format = "outlook" // text/html, bordered tables and shaded code
	HTML    Format = "html"    // text/html for web editors, styled as outlook
	Plain   Format = "plain"   // markdown stripped to readable text
	MD      Format = "md"      // the text as is
)

func ParseFormat(s string) (Format, error) {
	switch f := Format(strings.ToLower(strings.TrimSpace(s))); f {
	case Teams, Outlook, HTML, Plain, MD:
		return f, nil
	}
	return "", fmt.Errorf("unknown format %q: want teams, outlook, html, plain or md", s)
}

// Rich is true for the formats that go on the clipboard as text/html.
func (f Format) Rich() bool { return f == Teams || f == Outlook || f == HTML }

// styles are the only thing the HTML formats differ in.
type styles struct{ code, pre, table, cell string }

var (
	teamsStyle = styles{
		code: ` style="font-family: monospace"`,
		pre:  ` style="font-family: monospace; white-space: pre"`,
	}
	outlookStyle = styles{
		code:  ` style="font-family: Consolas, monospace; background: #f3f3f3; padding: 0 2px"`,
		pre:   ` style="font-family: Consolas, monospace; background: #f3f3f3; padding: 8px; white-space: pre"`,
		table: ` style="border-collapse: collapse; border: 1px solid #999"`,
		cell:  ` style="border: 1px solid #999; padding: 4px 8px"`,
	}
)

var (
	headingRe = regexp.MustCompile(`^(#{1,6})\s+(.*?)\s*#*\s*$`)
	bulletRe  = regexp.MustCompile(`^\s*[-*+]\s+(.*)$`)
	numberRe  = regexp.MustCompile(`^\s*\d+[.)]\s+(.*)$`)
	ruleRe    = regexp.MustCompile(`^\s*(-\s*){3,}$|^\s*(\*\s*){3,}$|^\s*(_\s*){3,}$`)
	sepRe     = regexp.MustCompile(`^\s*\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?\s*$`)
	linkRe    = regexp.MustCompile(`^\[([^\]]*)\]\(([^)\s]+)\)`)
	strongRe  = regexp.MustCompile(`\*\*([^*]+?)\*\*|__([^_]+?)__`)
	emStarRe  = regexp.MustCompile(`(^|[^\w*])\*([^*\s](?:[^*]*[^*\s])?)\*($|[^\w*])`)
	emUnderRe = regexp.MustCompile(`(^|[^\w])_([^_\s](?:[^_]*[^_\s])?)_($|[^\w])`)
)

// ToHTML converts markdown to an HTML fragment for f. Every byte of the
// input is escaped; no raw HTML passes through. Supported: headings, bold,
// italics, inline code, fenced code, links (http, https, mailto), bullet and
// numbered lists, pipe tables, quotes and rules. Lines inside a paragraph
// keep their breaks, as a chat message would.
// ponytail: lists are one level deep; nested items join their parent list.
func ToHTML(md string, f Format) string {
	st := teamsStyle
	if f != Teams {
		st = outlookStyle
	}
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	out := []string{`<meta charset="utf-8">`}
	var para, quote []string
	list := ""
	flush := func() {
		if len(para) > 0 {
			out = append(out, "<p>"+strings.Join(para, "<br>")+"</p>")
			para = nil
		}
		if len(quote) > 0 {
			out = append(out, "<blockquote>"+strings.Join(quote, "<br>")+"</blockquote>")
			quote = nil
		}
		if list != "" {
			out = append(out, "</"+list+">")
			list = ""
		}
	}
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		t := strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(t, "```"):
			flush()
			var code []string
			for i++; i < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[i]), "```"); i++ {
				code = append(code, html.EscapeString(lines[i]))
			}
			out = append(out, "<pre"+st.pre+">"+strings.Join(code, "\n")+"</pre>")
		case t == "":
			flush()
		case headingRe.MatchString(t):
			flush()
			m := headingRe.FindStringSubmatch(t)
			n := len(m[1])
			out = append(out, fmt.Sprintf("<h%d>%s</h%d>", n, inline(m[2], st), n))
		case strings.HasPrefix(t, "|") && i+1 < len(lines) && sepRe.MatchString(lines[i+1]):
			flush()
			rows := []string{"<table" + st.table + ">", row(t, "th", st)}
			for i += 2; i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), "|"); i++ {
				rows = append(rows, row(strings.TrimSpace(lines[i]), "td", st))
			}
			i--
			out = append(out, strings.Join(rows, "")+"</table>")
		case ruleRe.MatchString(t):
			flush()
			out = append(out, "<hr>")
		case strings.HasPrefix(t, ">"):
			if len(quote) == 0 {
				flush()
			}
			quote = append(quote, inline(strings.TrimSpace(strings.TrimPrefix(t, ">")), st))
		case bulletRe.MatchString(l), numberRe.MatchString(l):
			kind, m := "ul", bulletRe.FindStringSubmatch(l)
			if m == nil {
				kind, m = "ol", numberRe.FindStringSubmatch(l)
			}
			if list != kind {
				flush()
				out = append(out, "<"+kind+">")
				list = kind
			}
			out = append(out, "<li>"+inline(m[1], st)+"</li>")
		case list != "" && l != t:
			// an indented line continues the last item
			last := len(out) - 1
			out[last] = strings.TrimSuffix(out[last], "</li>") + "<br>" + inline(t, st) + "</li>"
		default:
			if list != "" || len(quote) > 0 {
				flush()
			}
			para = append(para, inline(t, st))
		}
	}
	flush()
	return strings.Join(out, "\n") + "\n"
}

func row(line, cell string, st styles) string {
	line = strings.TrimSuffix(strings.TrimPrefix(line, "|"), "|")
	var b strings.Builder
	b.WriteString("<tr>")
	for c := range strings.SplitSeq(line, "|") {
		fmt.Fprintf(&b, "<%s%s>%s</%s>", cell, st.cell, inline(strings.TrimSpace(c), st), cell)
	}
	b.WriteString("</tr>")
	return b.String()
}

// inline renders code spans, links and emphasis; everything else is escaped.
func inline(s string, st styles) string {
	var b strings.Builder
	text := func(t string) { b.WriteString(emphasis(html.EscapeString(t))) }
	for s != "" {
		i := strings.IndexAny(s, "`[")
		if i < 0 {
			text(s)
			break
		}
		text(s[:i])
		s = s[i:]
		if s[0] == '`' {
			if j := strings.IndexByte(s[1:], '`'); j >= 0 {
				b.WriteString("<code" + st.code + ">" + html.EscapeString(s[1:1+j]) + "</code>")
				s = s[j+2:]
				continue
			}
		} else if m := linkRe.FindStringSubmatch(s); m != nil {
			if safeURL(m[2]) {
				b.WriteString(`<a href="` + html.EscapeString(m[2]) + `">` + inline(m[1], st) + "</a>")
			} else {
				b.WriteString(inline(m[1], st))
			}
			s = s[len(m[0]):]
			continue
		}
		b.WriteString(html.EscapeString(s[:1]))
		s = s[1:]
	}
	return b.String()
}

// emphasis runs on text that is already escaped; * and _ survive escaping.
func emphasis(s string) string {
	s = strongRe.ReplaceAllString(s, "<strong>$1$2</strong>")
	s = emStarRe.ReplaceAllString(s, "$1<em>$2</em>$3")
	return emUnderRe.ReplaceAllString(s, "$1<em>$2</em>$3")
}

func safeURL(u string) bool {
	l := strings.ToLower(u)
	return strings.HasPrefix(l, "https://") || strings.HasPrefix(l, "http://") || strings.HasPrefix(l, "mailto:")
}

// ToPlain strips markdown to text a person can paste anywhere: no markers,
// links as "text (url)", fences dropped, list markers kept.
func ToPlain(md string) string {
	var out []string
	fence := false
	for l := range strings.SplitSeq(strings.ReplaceAll(md, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			fence = !fence
			continue
		}
		if fence {
			out = append(out, l)
			continue
		}
		if m := headingRe.FindStringSubmatch(strings.TrimSpace(l)); m != nil {
			l = m[2]
		}
		out = append(out, plainInline(l))
	}
	return strings.TrimRight(strings.Join(out, "\n"), "\n ")
}

func plainInline(s string) string {
	var b strings.Builder
	for s != "" {
		i := strings.IndexAny(s, "`[")
		if i < 0 {
			b.WriteString(plainEmphasis(s))
			break
		}
		b.WriteString(plainEmphasis(s[:i]))
		s = s[i:]
		if s[0] == '`' {
			if j := strings.IndexByte(s[1:], '`'); j >= 0 {
				b.WriteString(s[1 : 1+j])
				s = s[j+2:]
				continue
			}
		} else if m := linkRe.FindStringSubmatch(s); m != nil {
			t := plainInline(m[1])
			if t == m[2] || t == "" {
				b.WriteString(m[2])
			} else {
				b.WriteString(t + " (" + m[2] + ")")
			}
			s = s[len(m[0]):]
			continue
		}
		b.WriteString(s[:1])
		s = s[1:]
	}
	return b.String()
}

func plainEmphasis(s string) string {
	s = strongRe.ReplaceAllString(s, "$1$2")
	s = emStarRe.ReplaceAllString(s, "$1$2$3")
	return emUnderRe.ReplaceAllString(s, "$1$2$3")
}
