package mcp

import "strings"

// addRow puts row on the line after the first one naming anchor (a tool
// in the Tools table) and rule after the end of that table; text without
// anchor is returned as it is.
func addRow(text, anchor, row, rule string) string {
	i := strings.Index(text, anchor)
	if i < 0 {
		return text
	}
	j := strings.Index(text[i:], "\n")
	if j < 0 {
		return text
	}
	at := i + j + 1
	text = text[:at] + row + text[at:]
	if k := strings.Index(text[at:], "\n\n"); k >= 0 {
		at += k + 2
		return text[:at] + rule + "\n" + text[at:]
	}
	return text + "\n" + rule
}
