package todo

import "testing"

func TestCond(t *testing.T) {
	for _, c := range []struct {
		it   Item
		want string
	}{
		{Item{Kind: Ask, Close: "push:~/git/x"}, "push:~/git/x"},
		{Item{Kind: Ask, Description: "answer decide-todo-coupling please"}, "page:decide-todo-coupling"},
		{Item{Kind: Ask, Description: "stop your timer when back"}, "timer:stopped"},
		{Item{Kind: Ask, Description: "push agent-hub main?"}, ""},
		{Item{Kind: Followup, Description: "see decide-x"}, ""},
		{Item{Kind: Ask, Close: "push:"}, ""},
		{Item{Kind: Ask, Close: "vibes:yes"}, ""},
		{Item{Kind: Ask, Close: "push@/r@abc123"}, "push:/r@abc123"},
		{Item{Kind: Ask, Close: "task:status:completed"}, ""},
		{Item{Kind: Ask, Close: "task:0123abcd"}, "task:0123abcd"},
	} {
		k, a, ok := Cond(c.it)
		got := ""
		if ok {
			got = k + ":" + a
		}
		if got != c.want {
			t.Errorf("Cond(%+v) = %q, want %q", c.it, got, c.want)
		}
	}
}
