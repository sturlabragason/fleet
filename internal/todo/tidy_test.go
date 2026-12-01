package todo_test

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/todo"
	"github.com/sturlabragason/fleet/internal/todo/todotest"
)

// ADR-241: a sweep completes the superseded item in the store and keeps it
// in the archive log, a second sweep changes nothing, and a restore opens
// it again as a new item that is no longer listed as archived.
func TestSweepRestore(t *testing.T) {
	ctx := t.Context()
	st := todotest.New()
	path := filepath.Join(t.TempDir(), "todo-archive.jsonl")
	old, _ := st.Add(ctx, todo.Item{Admiral: "main", Kind: todo.Ask, Description: "which repo for the fix?"})
	re, _ := st.Add(ctx, todo.Item{Admiral: "main", Kind: todo.Ask, Description: "which repo? [" + old.ID() + "]"})

	sweep := func() []todo.Item {
		t.Helper()
		open, _ := st.Admiral(ctx, "main")
		kept, err := todo.Sweep(ctx, st, path, open, time.Now(), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		return kept
	}
	if kept := sweep(); len(kept) != 1 || kept[0].UUID != re.UUID {
		t.Fatalf("kept %+v", kept)
	}
	if kept := sweep(); len(kept) != 1 {
		t.Fatalf("second sweep kept %+v", kept)
	}
	recs, err := todo.ArchivedItems(path)
	if err != nil || len(recs) != 1 || recs[0].Item.UUID != old.UUID || !strings.Contains(recs[0].Line(), "superseded by "+re.ID()) {
		t.Fatalf("archived %+v, %v", recs, err)
	}
	if _, err := todo.Restore(ctx, st, path, "zzzz"); err == nil {
		t.Error("restore of an unknown id worked")
	}
	back, err := todo.Restore(ctx, st, path, "["+old.ID()+"]")
	if err != nil || back.Description != old.Description || back.UUID == old.UUID {
		t.Fatalf("restore: %+v, %v", back, err)
	}
	if recs, _ := todo.ArchivedItems(path); len(recs) != 0 {
		t.Errorf("still archived after restore: %+v", recs)
	}
}
