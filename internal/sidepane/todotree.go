package sidepane

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/sturlabragason/fleet/internal/taskcli"
)

// TreeTarget prefixes the todo tree's fold targets (ADR-356): tree:<op>:<path>
// with op open, close or up (close the parent and select it). The pane
// runs them itself, at once, so they never reach the activator.
const TreeTarget = "tree:"

// treeNodeID is a project node's row ID, so the selection follows it.
func treeNodeID(path string) string { return TreeTarget + "p:" + path }

// todoTree is the user's fold state, by project path, for the life of the
// pane, so a refresh keeps what the user opened and closed. A path not in
// it is open while it holds an open task.
var todoTree = struct {
	sync.Mutex
	open map[string]bool
}{open: map[string]bool{}}

// treeNode is a project in the tree: its tasks and its sub-projects.
type treeNode struct {
	name, path string
	tasks      []taskcli.Task // open by urgency, then done today, newest first
	kids       []*treeNode
	open, done int // tasks in the whole subtree
	urgency    float64
}

// buildTree nests ts by project path (work.d5 under work), tasks before
// sub-projects, both most urgent first, done-only projects last.
func buildTree(ts []taskcli.Task) *treeNode {
	root := &treeNode{}
	for _, t := range ts {
		n := root
		for i, seg := range strings.Split(cmp.Or(t.Project, "(no project)"), ".") {
			k := slices.IndexFunc(n.kids, func(c *treeNode) bool { return c.name == seg })
			if k < 0 {
				path := seg
				if i > 0 {
					path = n.path + "." + seg
				}
				n.kids, k = append(n.kids, &treeNode{name: seg, path: path}), len(n.kids)
			}
			n = n.kids[k]
		}
		n.tasks = append(n.tasks, t)
	}
	root.sort()
	return root
}

// sort orders n's tasks and kids and counts its subtree.
func (n *treeNode) sort() {
	n.urgency = -1 << 30
	for _, t := range n.tasks {
		if t.Status == "completed" {
			n.done++
		} else {
			n.open++
			n.urgency = max(n.urgency, t.Urgency)
		}
	}
	slices.SortFunc(n.tasks, func(a, b taskcli.Task) int {
		ad, bd := a.Status == "completed", b.Status == "completed"
		switch {
		case ad && bd:
			return cmp.Compare(b.End, a.End)
		case ad != bd:
			if ad {
				return 1
			}
			return -1
		}
		return cmp.Or(cmp.Compare(b.Urgency, a.Urgency), cmp.Compare(a.UUID, b.UUID))
	})
	for _, k := range n.kids {
		k.sort()
		n.open, n.done = n.open+k.open, n.done+k.done
		if k.open > 0 {
			n.urgency = max(n.urgency, k.urgency)
		}
	}
	slices.SortFunc(n.kids, func(a, b *treeNode) int {
		switch {
		case a.open == 0 && b.open == 0:
			return cmp.Compare(a.name, b.name)
		case a.open == 0:
			return 1
		case b.open == 0:
			return -1
		}
		return cmp.Or(cmp.Compare(b.urgency, a.urgency), cmp.Compare(a.name, b.name))
	})
}

// isOpen is whether the user sees path's children: their pick, else open
// while it holds an open task.
func (n *treeNode) isOpen() bool {
	todoTree.Lock()
	defer todoTree.Unlock()
	if o, ok := todoTree.open[n.path]; ok {
		return o
	}
	return n.open > 0
}

// todoTreeRows draws the tasks as tree(1) does (ADR-356): a project per
// node, its tasks and sub-projects under it with ├── └── │ connectors. Enter
// on a project folds or unfolds it, Backspace folds it or, on a folded
// project or a task, folds its parent and moves there. A task keeps its
// link and keys (ADR-295).
func todoTreeRows(ts []taskcli.Task, now time.Time, live func(string) bool) []Row {
	root := buildTree(ts)
	meta := fmt.Sprintf(" · task · %d open", root.open)
	if root.done > 0 {
		meta += fmt.Sprintf(" · %d done today", root.done)
	}
	rows := []Row{{Text: st.head.Render("▸ Todos") + st.dim.Render(meta)}}
	for i, k := range root.kids {
		rows = append(rows, k.rows("", i == len(root.kids)-1, "", now, live)...)
	}
	return append(rows, Row{},
		Row{Text: st.dim.Render(" ★ high  ◆ medium  ◇ low  ▶ started  ▸ folded (tasks)")},
		Row{Text: st.dim.Render(" " + TodoTreeKeysHint)})
}

// TodoTreeKeysHint is the tree's key line (ADR-356).
const TodoTreeKeysHint = "j/k PgUp/PgDn move · ⏎ fold/unfold or open work · ⌫ fold up · d s o a on a todo"

// rows is n's line and, while open, its children's. indent is the
// connectors of n's ancestors, parent n's parent's path ("" at the top).
func (n *treeNode) rows(indent string, last bool, parent string, now time.Time, live func(string) bool) []Row {
	branch, under := "├── ", "│   "
	if last {
		branch, under = "└── ", "    "
	}
	open := n.isOpen()
	label := st.head.Render(n.name)
	if open {
		label = st.dim.Render("▾ ") + label
	} else {
		label = st.dim.Render("▸ ") + label + st.dim.Render(fmt.Sprintf(" (%d)", n.open+n.done))
	}
	if parent == "" {
		label += " " + bar(float64(n.done), float64(n.open+n.done), 5)
	}
	back := TreeTarget + "close:" + n.path
	if !open && parent != "" {
		back = TreeTarget + "up:" + parent
	}
	enter := TreeTarget + "open:" + n.path
	if open {
		enter = TreeTarget + "close:" + n.path
	}
	rows := []Row{{Text: " " + st.dim.Render(indent+branch) + label, Target: enter,
		ID: treeNodeID(n.path), Keys: map[byte]string{DelKey: back}, Plain: true}}
	if !open {
		return rows
	}
	indent += under
	count := len(n.tasks) + len(n.kids)
	for i, t := range n.tasks {
		br := "├── "
		if i == count-1 {
			br = "└── "
		}
		text := todoGlyph(t) + " " + oneLine(t.Description) + todoDue(t, now)
		if t.Status == "completed" {
			text = st.ok.Render("✓") + " " + st.dim.Render(oneLine(t.Description))
		}
		r := todoRow(" "+st.dim.Render(indent+br)+text, t, live)
		if r.Keys == nil {
			r.Keys = map[byte]string{}
		}
		r.Keys[DelKey] = TreeTarget + "up:" + n.path
		rows = append(rows, r)
	}
	for i, k := range n.kids {
		rows = append(rows, k.rows(indent, len(n.tasks)+i == count-1, n.path, now, live)...)
	}
	return rows
}

// foldTree runs a TreeTarget and returns the row ID to select, "" to keep
// the selection; ok is false for any other target.
func foldTree(target string) (sel string, ok bool) {
	rest, ok := strings.CutPrefix(target, TreeTarget)
	if !ok {
		return "", false
	}
	op, path, _ := strings.Cut(rest, ":")
	todoTree.Lock()
	defer todoTree.Unlock()
	switch op {
	case "open":
		todoTree.open[path] = true
	case "close":
		todoTree.open[path] = false
	case "up":
		todoTree.open[path] = false
		return treeNodeID(path), true
	}
	return "", true
}
