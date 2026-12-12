package web

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"mime"
	"net/http"
	"os"
	"path"
	"time"

	"github.com/sturlabragason/fleet/internal/canvas"
	"github.com/sturlabragason/fleet/internal/fleet"
)

// CanvasPath is the live canvas page (ADR-332); its token URL sets the
// cookie like / does.
const CanvasPath = "/x/canvas/"

// canvasCSP holds an agent's page in a sandbox with no network, as MCP Apps
// requires: scripts run in an opaque origin and can fetch nothing, so a
// page can't reach fleet web's API or the internet.
const canvasCSP = "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; " +
	"img-src data: blob:; font-src data:; media-src data: blob:; sandbox allow-scripts"

//go:embed canvas.html
var canvasHTML []byte

// canvasPoll is how often the canvas events stream re-reads the store.
var canvasPoll = 500 * time.Millisecond

func init() {
	Register(Extension{Name: "canvas", Pages: map[string]Page{
		"":       canvasIndex,
		"events": canvasEvents,
		"file":   canvasFile,
	}})
}

func canvasIndex(_ *fleet.Fleet, w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(canvasHTML)
}

// canvasCard is one agent's newest visual as the page draws it.
type canvasCard struct {
	canvas.Item
	Kind string `json:"kind"`
}

func canvasCards(home string) []canvasCard {
	items, err := canvas.List(home)
	if err != nil {
		return nil
	}
	var out []canvasCard
	for _, it := range canvas.Newest(items) {
		out = append(out, canvasCard{Item: it, Kind: it.Kind()})
	}
	return out
}

// canvasEvents pushes each agent's newest visual over SSE whenever one
// changes, so the page reloads only that frame.
func canvasEvents(f *fleet.Fleet, w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	tick := time.NewTicker(canvasPoll)
	defer tick.Stop()
	var last []byte
	for n := 0; ; n++ {
		data, _ := json.Marshal(canvasCards(f.Home))
		if string(data) != string(last) {
			fmt.Fprintf(w, "data: %s\n\n", data)
			last = data
			fl.Flush()
		} else if n%30 == 0 {
			fmt.Fprint(w, ": ping\n\n")
			fl.Flush()
		}
		select {
		case <-r.Context().Done():
			return
		case <-tick.C:
		}
	}
}

// canvasFile serves one published file (?a=agent&n=name) under the
// sandbox policy.
func canvasFile(f *fleet.Fleet, w http.ResponseWriter, r *http.Request) {
	p, err := canvas.Path(f.Home, r.URL.Query().Get("a"), r.URL.Query().Get("n"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	data, err := os.ReadFile(p) //nolint:gosec // p is one checked name under the canvas dir
	if err != nil {
		http.NotFound(w, r)
		return
	}
	typ := mime.TypeByExtension(path.Ext(p))
	if typ == "" {
		typ = "text/plain; charset=utf-8"
	}
	w.Header().Set("Content-Type", typ)
	w.Header().Set("Content-Security-Policy", canvasCSP)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}
