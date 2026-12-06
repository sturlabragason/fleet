package worktree

import "testing"

func TestKeepBoth(t *testing.T) {
	in := "head\n<<<<<<< HEAD\n- theirs line\n=======\n- ours line\n>>>>>>> abc (mine)\ntail\n"
	got, ok := KeepBoth(in, true)
	if !ok || got != "head\n- ours line\n- theirs line\ntail\n" {
		t.Fatalf("theirs first: %q ok=%v", got, ok)
	}
	got, _ = KeepBoth(in, false)
	if got != "head\n- theirs line\n- ours line\ntail\n" {
		t.Fatalf("ours first: %q", got)
	}
	// diff3 style: the base section is dropped, both sides kept.
	d3 := "<<<<<<< HEAD\na\n||||||| base\nb\n=======\nc\n>>>>>>> x\n"
	if got, ok := KeepBoth(d3, true); !ok || got != "c\na\n" {
		t.Fatalf("diff3: %q ok=%v", got, ok)
	}
	// A base line one side removed stays removed; one both kept appears once.
	d3 = "<<<<<<< HEAD\nold\nkeep\nmain\n||||||| base\nold\nkeep\n=======\nnew\nkeep\n>>>>>>> x\n"
	if got, _ := KeepBoth(d3, true); got != "new\nkeep\nmain\n" {
		t.Fatalf("diff3 removal: %q", got)
	}
	// diff3 does not trim a heading both sides added; it is kept once.
	d3 = "<<<<<<< HEAD\n## new\n- a\n\n||||||| base\n=======\n## new\n- b\n\n>>>>>>> x\n## old\n"
	if got, _ := KeepBoth(d3, true); got != "## new\n- b\n- a\n\n## old\n" {
		t.Fatalf("diff3 shared heading: %q", got)
	}
	if _, ok := KeepBoth("no markers\n", true); ok {
		t.Fatal("found a conflict in clean content")
	}
	// An unterminated region is left alone rather than half-resolved.
	if got, ok := KeepBoth("<<<<<<< HEAD\na\n", true); ok || got != "<<<<<<< HEAD\na\n" {
		t.Fatalf("truncated: %q ok=%v", got, ok)
	}
}
