package prefs

import "testing"

// [admiral] remote_control is true for every admiral or a list of names (ADR-309).
func TestRemoteControl(t *testing.T) {
	for _, tc := range []struct {
		body       string
		main, prnt bool
	}{
		{"", false, false},
		{"[admiral]\nremote_control = true\n", true, true},
		{"[admiral]\nremote_control = false\n", false, false},
		{"[admiral]\nremote_control = [\"print\"]\n", false, true},
	} {
		write(t, tc.body)
		p, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		if got := p.RemoteControl("main"); got != tc.main {
			t.Errorf("%q: main %v, want %v", tc.body, got, tc.main)
		}
		if got := p.RemoteControl("print"); got != tc.prnt {
			t.Errorf("%q: print %v, want %v", tc.body, got, tc.prnt)
		}
	}
}
