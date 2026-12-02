package tools

import "strings"

// ShellCommandAfter is ShellCommand with commands run first in the same
// shell, each allowed to fail, before exec hands the pane to argv. The
// admiral's pane uses it to draw fleet's mark while its tool starts (ADR-274).
func ShellCommandAfter(pre [][]string, argv []string) string {
	var b strings.Builder
	for _, c := range pre {
		b.WriteString(quoteAll(c) + " 2>/dev/null; ")
	}
	return "bash -lc " + Quote(b.String()+"exec "+quoteAll(argv))
}

func quoteAll(argv []string) string {
	q := make([]string, len(argv))
	for i, a := range argv {
		q[i] = Quote(a)
	}
	return strings.Join(q, " ")
}
