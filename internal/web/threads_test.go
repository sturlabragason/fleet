package web

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/threads"
)

var webT0 = time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)

func webTreeView() threads.View {
	return threads.View{Now: webT0, Active: 2, Quiet: 1, Paused: 1, Threads: []threads.Thread{
		{ID: "epic", Title: "Threads", Area: "fleet-web", State: threads.Active, Touched: webT0.Add(-time.Hour), Live: "tm-cli"},
		{ID: "cli", Title: `The "cli" surface`, Area: "fleet-web", State: threads.Paused, Parent: "epic", Next: "write the recipes", Related: []string{"seams"}},
		{ID: "seams", Title: "Public seams", Area: "fleet", State: threads.Active, Related: []string{"cli"}},
		{ID: "a", Title: "Loop a", Area: "fleet", State: threads.Quiet, Parent: "b"},
		{ID: "b", Title: "Loop b", Area: "fleet", State: threads.Quiet, Parent: "a"},
		{ID: "gone", Title: "Gone one", Area: "fleet", State: threads.LetGo, Parent: "epic"},
	}}
}

func TestThreadTree(t *testing.T) {
	areas := ThreadTree(webTreeView(), false)
	if len(areas) != 2 || areas[0].Area != "fleet" || areas[1].Area != "fleet-web" {
		t.Fatalf("areas %+v", areas)
	}
	pro := areas[1].Roots
	if len(pro) != 1 || pro[0].T.ID != "epic" || len(pro[0].Kids) != 1 || pro[0].Kids[0].T.ID != "cli" {
		t.Fatalf("fleet-web tree %+v", pro)
	}
	// A parent loop doesn't drop threads; the let-go one is hidden.
	n := 0
	var count func([]*ThreadNode)
	count = func(ns []*ThreadNode) {
		for _, x := range ns {
			n++
			count(x.Kids)
		}
	}
	count(areas[0].Roots)
	if n != 3 {
		t.Fatalf("fleet area has %d threads, want 3", n)
	}
	if all := ThreadTree(webTreeView(), true); len(all[1].Roots[0].Kids) != 2 {
		t.Fatalf("all=true hides the let-go child: %+v", all[1].Roots[0].Kids)
	}
}

func TestThreadsMermaid(t *testing.T) {
	m := ThreadsMermaid(webTreeView(), false)
	for _, w := range []string{
		"graph LR\n",
		`t_epic["Threads<br/>active · tm-cli"]:::active`,
		`t_cli["The #quot;cli#quot; surface<br/>paused<br/>next: write the recipes"]:::paused`,
		"t_epic --> t_cli", "t_cli -.- t_seams", "classDef active",
	} {
		if !strings.Contains(m, w) {
			t.Errorf("mermaid lacks %q:\n%s", w, m)
		}
	}
	if strings.Count(m, "-.-") != 1 || strings.Contains(m, "t_gone") || strings.Contains(m, "#f38ba8") {
		t.Errorf("mermaid: one related edge, no let-go node, no red:\n%s", m)
	}
}

func TestThreadsPage(t *testing.T) {
	old := threadsSnapshot
	t.Cleanup(func() { threadsSnapshot = old })
	threadsSnapshot = func(context.Context, string, time.Time) (threads.View, error) { return webTreeView(), nil }
	w := httptest.NewRecorder()
	threadsPage(&fleet.Fleet{Home: t.TempDir()}, w, httptest.NewRequest("GET", "/x/threads/", nil))
	body := w.Body.String()
	if w.Code != 200 || !strings.Contains(body, "<h2>fleet-web</h2>") || !strings.Contains(body, "next: write the recipes") ||
		!strings.Contains(body, "t_epic --&gt; t_cli") || !strings.Contains(body, "threads: 2 active · 1 quiet · 1 paused") {
		t.Fatalf("page %d:\n%s", w.Code, body)
	}
	if strings.Contains(body, "<script") || strings.Contains(body, "http://") || strings.Contains(body, "https://") {
		t.Fatal("the page is not self-contained")
	}
	if exts["threads"].Pages[""] == nil {
		t.Fatal("/x/threads/ is not registered")
	}
}
