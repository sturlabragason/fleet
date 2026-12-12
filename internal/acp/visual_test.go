package acp

import (
	"encoding/json"
	"testing"
)

func TestTextPlaceholdersAndVisuals(t *testing.T) {
	cases := []struct {
		name, content, text string
		visuals             int
	}{
		{"text", `{"type":"text","text":"hi"}`, "hi", 0},
		{"image", `{"type":"image","mimeType":"image/png","data":"aGk="}`, "[image]", 1},
		{"audio", `{"type":"audio","mimeType":"audio/wav","data":"aGk="}`, "[audio]", 0},
		{"link", `{"type":"resource_link","uri":"file:///x/a.html","name":""}`, "[file: a.html]", 0},
		{"tool list", `[{"type":"content","content":{"type":"text","text":"ran"}},
			{"type":"content","content":{"type":"resource","resource":{"uri":"file:///w/chart.html","mimeType":"text/html","text":"<p>x</p>"}}},
			{"type":"diff","path":"/a","newText":"b"}]`, "ran\n[file: chart.html]", 1},
		{"empty resource", `{"type":"resource","resource":{"uri":"file:///w/a.html"}}`, "[file: a.html]", 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			u := SessionUpdate{Content: json.RawMessage(c.content)}
			if got := u.Text(); got != c.text {
				t.Errorf("Text = %q, want %q", got, c.text)
			}
			if got := len(u.Visuals()); got != c.visuals {
				t.Errorf("Visuals = %d, want %d", got, c.visuals)
			}
		})
	}
}
