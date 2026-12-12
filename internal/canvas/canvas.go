// Package canvas keeps the visuals agents publish for the live canvas
// (ADR-332): HTML pages, images and files under <home>/canvas/<agent>/,
// which `fleet web` shows at /x/canvas/ and reloads when they change.
package canvas

import (
	"cmp"
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/acp"
	"github.com/sturlabragason/fleet/internal/fsx"
)

// Item is one published file.
type Item struct {
	Agent string    `json:"agent"`
	Name  string    `json:"name"`
	Mod   time.Time `json:"mod"`
	Size  int64     `json:"size"`
}

// Kind is how the canvas shows the item: "html", "image" or "file".
func (it Item) Kind() string { return KindOf(it.Name) }

// KindOf is the kind of a file name, by its extension.
func KindOf(name string) string {
	t := mime.TypeByExtension(path.Ext(name))
	switch {
	case strings.HasPrefix(t, "text/html"):
		return "html"
	case strings.HasPrefix(t, "image/"):
		return "image"
	}
	return "file"
}

// Dir is the canvas root under a fleet home.
func Dir(home string) string { return filepath.Join(home, "canvas") }

// ErrBadName is a name that is empty, hidden or not one path element.
var ErrBadName = errors.New("canvas: name must be one plain file or agent name")

// Clean checks one agent or file name.
func Clean(name string) (string, error) {
	if name == "" || strings.HasPrefix(name, ".") || strings.ContainsAny(name, `/\`) || name != filepath.Base(name) {
		return "", fmt.Errorf("%w: %q", ErrBadName, name)
	}
	return name, nil
}

// Path is where an agent's file lives; it fails on a bad name.
func Path(home, agent, name string) (string, error) {
	a, err := Clean(agent)
	if err != nil {
		return "", err
	}
	n, err := Clean(name)
	if err != nil {
		return "", err
	}
	return filepath.Join(Dir(home), a, n), nil
}

// Put writes data as an agent's file, replacing one of the same name, and
// returns its path. The write is atomic, so the canvas never shows half a page.
func Put(home, agent, name string, data []byte) (string, error) {
	p, err := Path(home, agent, name)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return "", fmt.Errorf("canvas dir: %w", err)
	}
	if err := fsx.WriteFile(p, data, 0o600); err != nil {
		return "", fmt.Errorf("canvas write: %w", err)
	}
	return p, nil
}

// PutBlock saves an image or embedded-file block an ACP agent sent
// (acp.SessionUpdate.Visuals). Its name comes from the block's URI, else
// from now and its MIME type.
func PutBlock(home, agent string, b acp.ContentBlock, now time.Time) (string, error) {
	uri, typ := b.URI, b.MimeType
	var data []byte
	switch {
	case b.Type == "image":
		d, err := base64.StdEncoding.DecodeString(b.Data)
		if err != nil {
			return "", fmt.Errorf("canvas image: %w", err)
		}
		data = d
	case b.Type == "resource" && b.Resource != nil:
		uri, typ, data = b.Resource.URI, b.Resource.MimeType, []byte(b.Resource.Text)
		if b.Resource.Blob != "" {
			d, err := base64.StdEncoding.DecodeString(b.Resource.Blob)
			if err != nil {
				return "", fmt.Errorf("canvas file: %w", err)
			}
			data = d
		}
	default:
		return "", fmt.Errorf("canvas: %s block has nothing to show", b.Type)
	}
	return Put(home, agent, blockName(uri, typ, b.Type, now), data)
}

// blockName is the last element of uri's path, given typ's extension when
// it has none, else <kind>-<unix ms><ext>.
func blockName(uri, typ, kind string, now time.Time) string {
	if u, err := url.Parse(uri); err == nil && u.Path != "" {
		name := path.Base(u.Path)
		if path.Ext(name) == "" {
			name += ext(typ)
		}
		if _, err := Clean(name); err == nil {
			return name
		}
	}
	return kind + "-" + strconv.FormatInt(now.UnixMilli(), 10) + ext(typ)
}

// ext is a file extension for mimeType, the usual one when the system's
// MIME table lists several.
func ext(mimeType string) string {
	exts, _ := mime.ExtensionsByType(mimeType)
	for _, e := range []string{".html", ".png", ".jpg", ".gif", ".webp", ".svg"} {
		if slices.Contains(exts, e) {
			return e
		}
	}
	if len(exts) > 0 {
		slices.Sort(exts)
		return exts[0]
	}
	return ""
}

// List is every published file, newest first.
func List(home string) ([]Item, error) {
	agents, err := os.ReadDir(Dir(home))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("canvas: %w", err)
	}
	var out []Item
	for _, a := range agents {
		if !a.IsDir() || strings.HasPrefix(a.Name(), ".") {
			continue
		}
		files, err := os.ReadDir(filepath.Join(Dir(home), a.Name()))
		if err != nil {
			continue // an agent dir removed while listing
		}
		for _, f := range files {
			info, err := f.Info()
			// fsx.WriteFile's temp files end in .tmp until their rename.
			if err != nil || !info.Mode().IsRegular() || strings.HasPrefix(f.Name(), ".") || strings.HasSuffix(f.Name(), ".tmp") {
				continue
			}
			out = append(out, Item{Agent: a.Name(), Name: f.Name(), Mod: info.ModTime(), Size: info.Size()})
		}
	}
	slices.SortFunc(out, func(x, y Item) int {
		return cmp.Or(y.Mod.Compare(x.Mod), cmp.Compare(x.Agent, y.Agent), cmp.Compare(x.Name, y.Name))
	})
	return out, nil
}

// Newest is the newest file of each agent, newest first.
func Newest(items []Item) []Item {
	seen := map[string]bool{}
	var out []Item
	for _, it := range items {
		if !seen[it.Agent] {
			seen[it.Agent] = true
			out = append(out, it)
		}
	}
	return out
}
