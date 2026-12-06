package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/sturlabragason/fleet/internal/deck"
	"github.com/sturlabragason/fleet/internal/sysx"
)

// A registered decision brief joins the deck under the agent that ran it,
// which is who pageAuthorOf hands the page's answer to.
func TestRegisterPageSavesAuthorAndSource(t *testing.T) {
	home := t.TempDir()
	t.Setenv(sysx.OwnerEnv, "a1@"+home)
	src := `{"schema":"decision-brief/1","id":"pick-db","title":"T","question":"Which?","recommendation":"A","recommend":"A",
		"options":[{"id":"A","label":"Pg","line":"a"},{"id":"B","label":"My","line":"b"}]}`
	path := filepath.Join(t.TempDir(), "brief.json")
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cmdPage([]string{"register", path}); err != nil {
		t.Fatal(err)
	}
	s, file, ok := deck.FindPage(home, "decide-pick-db")
	if !ok || !deck.OnDeck(home, file) {
		t.Fatalf("decide-pick-db not on the deck (%q)", file)
	}
	var want bytes.Buffer
	if err := json.Compact(&want, []byte(src)); err != nil {
		t.Fatal(err)
	}
	if s.Author != "a1" || string(s.Source) != want.String() || len(deck.PageCards(s)) != 1 {
		t.Errorf("saved = author %q, source %d bytes, %d cards", s.Author, len(s.Source), len(deck.PageCards(s)))
	}
}
