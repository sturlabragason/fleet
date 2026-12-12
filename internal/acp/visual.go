package acp

import (
	"cmp"
	"encoding/json"
	"path"
)

// blocks returns the update's content blocks: its one block, or the
// "content" entries of a tool call's list (diffs and terminals are read
// elsewhere).
func (u SessionUpdate) blocks() []ContentBlock {
	if len(u.Content) == 0 {
		return nil
	}
	var one ContentBlock
	if err := json.Unmarshal(u.Content, &one); err == nil && one.Type != "" {
		return []ContentBlock{one}
	}
	var many []struct {
		Type    string       `json:"type"`
		Content ContentBlock `json:"content"`
		Text    string       `json:"text"`
	}
	if err := json.Unmarshal(u.Content, &many); err != nil {
		return nil
	}
	var out []ContentBlock
	for _, m := range many {
		switch {
		case m.Text != "":
			out = append(out, TextBlock(m.Text))
		case m.Type == "content" && m.Content.Type != "":
			out = append(out, m.Content)
		}
	}
	return out
}

// Placeholder is the line drawn for a block: its text, or a short
// placeholder for content fleet can't draw in a pane.
func Placeholder(b ContentBlock) string {
	switch b.Type {
	case "text":
		return b.Text
	case "image", "audio":
		return "[" + b.Type + "]"
	case "resource_link":
		return "[file: " + cmp.Or(b.Name, path.Base(b.URI)) + "]"
	case "resource":
		if b.Resource != nil {
			return "[file: " + path.Base(b.Resource.URI) + "]"
		}
	}
	return "[" + b.Type + "]"
}

// Visuals are the update's blocks the canvas shows (ADR-332): images and
// embedded files with content.
func (u SessionUpdate) Visuals() []ContentBlock {
	var out []ContentBlock
	for _, b := range u.blocks() {
		switch {
		case b.Type == "image" && b.Data != "",
			b.Type == "resource" && b.Resource != nil && (b.Resource.Text != "" || b.Resource.Blob != ""):
			out = append(out, b)
		}
	}
	return out
}
