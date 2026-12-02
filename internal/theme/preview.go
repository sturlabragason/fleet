package theme

import (
	"bytes"
	"fmt"
	"html/template"
)

// PreviewHTML is one self-contained page that draws each named theme as a
// small mock wall (status line, four tiles, team marks, tips line), numbered
// as `fleet theme` lists them so "pick 3" is `fleet theme 3`. current is
// marked as the theme in use.
func PreviewHTML(names []string, current string) string {
	type card struct {
		N       int
		P       Palette
		Current bool
		Ratio   string
	}
	var cards []card
	for i, n := range names {
		if p, ok := Get(n); ok {
			cards = append(cards, card{i + 1, p, n == current, fmt.Sprintf("%.1f", Contrast(p.Text, p.Base))})
		}
	}
	var b bytes.Buffer
	if err := previewTmpl.Execute(&b, cards); err != nil {
		return "<!doctype html><p>preview failed: " + template.HTMLEscapeString(err.Error())
	}
	return b.String()
}

var previewTmpl = template.Must(template.New("preview").Funcs(template.FuncMap{
	"css": func(s string) template.CSS { return template.CSS(s) },
}).Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>fleet themes</title>
<style>
body{margin:0;padding:32px;background:#f4f4f4;color:#161616;font:15px/1.45 "IBM Plex Sans",system-ui,sans-serif}
h1{margin:0 0 4px;font-size:24px}
.lead{margin:0 0 24px;color:#525252}
code{font-family:"IBM Plex Mono",ui-monospace,monospace}
.grid{display:grid;grid-template-columns:repeat(auto-fill,minmax(380px,1fr));gap:20px}
.card{background:#fff;border:1px solid #e0e0e0;padding:14px}
.card.cur{outline:3px solid #0f62fe}
.head{display:flex;align-items:baseline;gap:10px;margin-bottom:10px}
.num{font-size:26px;font-weight:700;min-width:2ch}
.lbl{font-weight:600}
.cmd{margin-left:auto;color:#525252;font-size:13px}
.wall{font:12px/1.35 "IBM Plex Mono",ui-monospace,monospace;padding:6px;border-radius:2px}
.bar{display:flex;gap:8px;padding:3px 6px;margin-bottom:6px}
.badge{padding:0 6px;font-weight:700}
.tiles{display:grid;grid-template-columns:1fr 1fr;gap:6px}
.tile{border:1px solid;padding:4px 6px;min-height:46px}
.tips{margin-top:6px;padding:2px 6px}
.sw{display:flex;gap:4px;margin-top:8px}
.sw span{flex:1;height:18px}
.meta{margin-top:6px;font-size:12px;color:#525252}
</style></head><body>
<h1>fleet themes</h1>
<p class="lead">Each card is a theme on a mock wall. Pick one by its number: <code>fleet theme 3</code>, or tell the admiral "use theme 3". The blue outline is the theme in use.</p>
<div class="grid">
{{range .}}{{$p := .P}}<div class="card{{if .Current}} cur{{end}}">
<div class="head"><span class="num">{{.N}}</span><span class="lbl">{{$p.Label}}</span><code class="cmd">fleet theme {{$p.Name}}</code></div>
<div class="wall" style="{{css (printf "background:%s;color:%s" $p.Base $p.Text)}}">
<div class="bar" style="{{css (printf "background:%s" $p.Mantle)}}"><span class="badge" style="{{css (printf "background:%s;color:%s" $p.Select $p.Crust)}}">▶ fleet</span><span style="{{css (printf "color:%s" $p.Supervisor)}}">admiral</span><span style="{{css (printf "color:%s" $p.Subtext0)}}">4 agents</span></div>
<div class="tiles">
<div class="tile" style="{{css (printf "border-color:%s;background:%s" $p.Working $p.Surface0)}}"><span style="{{css (printf "color:%s" (index $p.Team 0).Hex)}}">◆</span> api <span style="{{css (printf "color:%s" $p.Working)}}">● working</span><br><span style="{{css (printf "color:%s" $p.Subtext0)}}">go test ./...</span></div>
<div class="tile" style="{{css (printf "border-color:%s;background:%s" $p.Waiting $p.Surface0)}}"><span style="{{css (printf "color:%s" (index $p.Team 1).Hex)}}">◆</span> docs <span style="{{css (printf "color:%s" $p.Waiting)}}">● waiting</span><br><span style="{{css (printf "color:%s" $p.WaitingAlt)}}">allow edit? y/n</span></div>
<div class="tile" style="{{css (printf "border-color:%s;background:%s" $p.Error $p.Surface0)}}"><span style="{{css (printf "color:%s" (index $p.Team 2).Hex)}}">◆</span> web <span style="{{css (printf "color:%s" $p.Error)}}">✖ error</span><br><span style="{{css (printf "color:%s" $p.Stuck)}}">stuck 4m</span></div>
<div class="tile" style="{{css (printf "border-color:%s;background:%s" $p.Idle $p.Surface0)}}"><span style="{{css (printf "color:%s" (index $p.Team 3).Hex)}}">◆</span> ui <span style="{{css (printf "color:%s" $p.Idle)}}">○ idle</span><br><span style="{{css (printf "color:%s" $p.Gone)}}">· gone</span></div>
</div>
<div class="tips" style="{{css (printf "color:%s" $p.Overlay1)}}">tip: Alt-g shows what changed</div>
</div>
<div class="sw">{{range $p.Team}}<span title="{{.Name}} {{.Hex}}" style="{{css (printf "background:%s" .Hex)}}"></span>{{end}}</div>
<div class="meta"><code>{{$p.Name}}</code> · text {{.Ratio}}:1 on its ground · six team colours</div>
</div>
{{end}}</div>
</body></html>
`))
