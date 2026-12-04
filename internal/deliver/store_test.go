package deliver

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStoreKeepsNewest200WithTheirText(t *testing.T) {
	home := t.TempDir()
	t0 := time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)
	var first Record
	for i := range Keep + 5 {
		r, err := Append(home, Record{T: t0.Add(time.Duration(i) * time.Minute), Who: "a1", Src: "stdin", Action: "copy", As: "teams"}, []byte(fmt.Sprint("text ", i)))
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = r
		}
	}
	rs, err := List(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != Keep {
		t.Fatalf("kept %d, want %d", len(rs), Keep)
	}
	if !rs[len(rs)-1].T.Equal(t0.Add((Keep + 4) * time.Minute)) {
		t.Errorf("newest last: got %v", rs[len(rs)-1].T)
	}
	if _, err := os.Stat(filepath.Join(home, "deliveries", first.ID+".txt")); !os.IsNotExist(err) {
		t.Errorf("text of a dropped record is still there: %v", err)
	}
	b, err := Text(home, rs[len(rs)-1])
	if err != nil || string(b) != fmt.Sprint("text ", Keep+4) {
		t.Errorf("Text = %q, %v", b, err)
	}
}
