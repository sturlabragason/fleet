package panels

import (
	"strings"
	"testing"
	"time"
)

func TestParseTarget(t *testing.T) {
	for _, tc := range []struct{ in, want, err string }{
		{"agent:fleet-pomodoro", "agent:fleet-pomodoro", ""},
		{"session:4bfba3bb-c1d3", "session:4bfba3bb-c1d3", ""},
		{"url:https://example.test/a?b=c", "url:https://example.test/a?b=c", ""},
		{"page:reply-page", "page:reply-page", ""},
		{"agent:", "", "not kind:value"},
		{"fleet-pomodoro", "", "not kind:value"},
		{"shell:rm -rf", "", "kind must be"},
		{"agent:../x", "", "bad agent name"},
		{"session:a b", "", "bad session id"},
		{"page:Bad_Name", "", "bad page name"},
		{"url:javascript:alert(1)", "", "not an http(s) URL"},
		{"url:file:///etc/passwd", "", "not an http(s) URL"},
		{"url:https://x.test/" + strings.Repeat("a", MaxTarget), "", "over 500"},
	} {
		got, err := ParseTarget(tc.in)
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("ParseTarget(%q) = %v, want error %q", tc.in, err, tc.err)
			}
			continue
		}
		if err != nil || got.String() != tc.want {
			t.Errorf("ParseTarget(%q) = %v, %v", tc.in, got, err)
		}
	}
}

func TestPutTargets(t *testing.T) {
	home := t.TempDir()
	now := time.Now()
	for _, tc := range []struct {
		p    Panel
		want string
	}{
		{Panel{Owner: "a", Name: "n", Kind: KindList, Items: []string{"x"}, Targets: []string{"agent:b", "agent:c"}}, "more targets than items"},
		{Panel{Owner: "a", Name: "n", Kind: KindList, Items: []string{"x"}, Targets: []string{"exec:ls"}}, "kind must be"},
		{Panel{Owner: "a", Name: "n", Target: "url:ftp://x"}, "not an http(s) URL"},
	} {
		if _, err := Put(home, tc.p, now); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("Put(%+v) = %v, want %q", tc.p, err, tc.want)
		}
	}
	p := Panel{Owner: "a", Name: "todos", Kind: KindList, Items: []string{"one", "two", "three"}, Targets: []string{"agent:b", ""}, Target: "page:todos"}
	if _, err := Put(home, p, now); err != nil {
		t.Fatal(err)
	}
	ps, err := List(home)
	if err != nil || len(ps) != 1 || ps[0].Target != "page:todos" || strings.Join(ps[0].Targets, ",") != "agent:b," {
		t.Errorf("List = %+v, %v", ps, err)
	}
}
