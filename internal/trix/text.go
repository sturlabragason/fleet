package trix

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	mdQuote  = regexp.MustCompile(`(?m)^>\s?`)
	mdLink   = regexp.MustCompile(`\[([^\]]+)\]\([^)]+\)`)
	mdMarks  = strings.NewReplacer("**", "", "`", "", "__", "")
	spaces   = regexp.MustCompile(`\s+`)
	sentEnd  = regexp.MustCompile(`[.!?]["')\]]?\s+`)
	whenWord = regexp.MustCompile(`(?i)\b(when|whenever)\b`)
)

// plain strips markdown emphasis, code ticks and links, and folds space.
func plain(s string) string {
	s = mdQuote.ReplaceAllString(s, "")
	s = mdLink.ReplaceAllString(s, "$1")
	s = mdMarks.Replace(s)
	return strings.TrimSpace(spaces.ReplaceAllString(s, " "))
}

// splitSentences cuts s after each . ! or ? that a space follows.
// Abbreviations split too; the catalog only needs a short lead.
func splitSentences(s string) []string {
	var out []string
	last := 0
	for _, m := range sentEnd.FindAllStringIndex(s, -1) {
		if p := strings.TrimSpace(s[last:m[1]]); p != "" {
			out = append(out, p)
		}
		last = m[1]
	}
	if p := strings.TrimSpace(s[last:]); p != "" {
		out = append(out, p)
	}
	return out
}

// sentences is the first n sentences of s.
func sentences(s string, n int) string {
	ss := splitSentences(s)
	return strings.Join(ss[:min(n, len(ss))], " ")
}

// lead is the first n sentences of markdown s, without a leading list
// marker.
func lead(s string, n int) string {
	return sentences(listLead.ReplaceAllString(plain(s), ""), n)
}

// whenSentence is the first sentence of s that says when something holds.
func whenSentence(s string) string {
	for _, x := range splitSentences(s) {
		if whenWord.MatchString(x) {
			return x
		}
	}
	return ""
}

// clip cuts s to at most n bytes at a word boundary and marks the cut.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := s[:n]
	for !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	if i := strings.LastIndexByte(cut, ' '); i > n/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,;:") + "…"
}

// slug is s lowercased with runs of other characters as one dash.
func slug(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.TrimSuffix(b.String(), "-")
}
