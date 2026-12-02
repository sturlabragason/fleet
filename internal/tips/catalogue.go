// Package tips is fleet's feature discovery (ADR-259): a catalogue of
// fleet's own features as one-line tips, a picker that shows at most one at a
// time when what fleet sees makes it useful (else a slow rotation), and the
// state that remembers what was shown, hidden or is already in use.
package tips

import "strings"

// Tip is one feature as a one-line suggestion.
type Tip struct {
	ID    string `json:"id"`    // stable key: `fleet tips hide <id>`
	Group string `json:"group"` // heading in `fleet tips`
	Line  string `json:"line"`  // what it does for you, one short sentence
	Use   string `json:"use"`   // the exact command, key or phrase; {agent} is filled in
	// Trigger names the signal that makes the tip timely (triggers in
	// pick.go); "" = rotation only.
	Trigger string `json:"trigger,omitempty"`
	// Feature is the CLI verb, web path or ledger mark whose use means the
	// user knows the feature already; "" = the tip is never skipped as used.
	Feature string `json:"feature,omitempty"`
}

// Groups is the heading order of `fleet tips`.
var Groups = []string{"Waiting on you", "Undo", "Focus and catching up", "Agents", "Memory"}

// Catalogue is every tip, in rotation order within its group.
var Catalogue = []Tip{
	{ID: "deck", Group: "Waiting on you", Line: "Several questions open? Answer them one card at a time", Use: "fleet deck", Trigger: "asks", Feature: "deck"},
	{ID: "day", Group: "Waiting on you", Line: "Everything that waits on you, oldest first", Use: "fleet day", Trigger: "oldask", Feature: "day"},
	{ID: "phone", Group: "Waiting on you", Line: "Approve and answer waiting agents from your phone", Use: "fleet web, then open /phone", Trigger: "phone", Feature: "/phone"},
	{ID: "capture", Group: "Waiting on you", Line: "Tell the admiral something from any window", Use: "fleet capture (bind it to a desktop hotkey)", Feature: "capture"},
	{ID: "rollback", Group: "Undo", Line: "{agent}'s last turn went wrong? Put its worktree back, undoably", Use: "fleet rollback {agent}", Trigger: "broken", Feature: "rollback"},
	{ID: "checkpoints", Group: "Undo", Line: "Fleet saves each agent's worktree when its turn ends", Use: "fleet checkpoints <agent>", Feature: "checkpoints"},
	{ID: "takeover", Group: "Undo", Line: "Carry on an agent's session in the tool's own UI", Use: "fleet takeover <agent>", Feature: "takeover"},
	{ID: "pause", Group: "Focus and catching up", Line: "Many threads at once? Pause the ones you are not on", Use: "w in the overview, then p", Trigger: "busy"},
	{ID: "hideall", Group: "Focus and catching up", Line: "Clear the wall in one key; again brings the panes back", Use: "Alt-X", Trigger: "busy"},
	{ID: "away", Group: "Focus and catching up", Line: "What an agent did since you last looked", Use: "fleet away", Feature: "away"},
	{ID: "burst", Group: "Focus and catching up", Line: "Time a focus stretch and get what landed in it", Use: "fleet burst", Feature: "burst"},
	{ID: "radar", Group: "Focus and catching up", Line: "The radar under the overview header shows which repo is busy", Use: "v in the overview"},
	{ID: "changes", Group: "Focus and catching up", Line: "See fleet's newest features", Use: "Alt-g or fleet changes", Feature: "changes"},
	{ID: "handoff", Group: "Agents", Line: "A recycled agent's fresh copy starts from a size-budgeted handoff", Use: "FLEET_HANDOFF_BUDGET=8192 (default 4096 bytes)", Trigger: "recycle"},
	{ID: "squad", Group: "Agents", Line: "Big job? A squad lead runs its own workers", Use: "ask the admiral: run this as a squad", Feature: "squad"},
	{ID: "park", Group: "Agents", Line: "Free an idle agent's memory and keep its session", Use: "fleet park <agent>, later fleet wake <agent>", Feature: "park"},
	{ID: "present", Group: "Agents", Line: "Keep agents from opening pages on your screen", Use: "fleet present on", Feature: "present"},
	{ID: "harness", Group: "Agents", Line: "Update every agent CLI the way it was installed", Use: "fleet harness update", Feature: "harness"},
	{ID: "registry", Group: "Agents", Line: "Add Cursor, Codex, OpenCode and 40 more agents as profiles", Use: "fleet profiles registry", Feature: "profiles"},
	{ID: "web", Group: "Agents", Line: "Watch and steer the fleet from a browser", Use: "fleet web", Feature: "web"},
	{ID: "schedule", Group: "Agents", Line: "Run a route on a calendar", Use: `fleet schedule add <route> "Mon 08:00"`, Feature: "schedule"},
	{ID: "recall", Group: "Memory", Line: "Find past work on a topic, no model call", Use: "fleet recall <words>", Feature: "recall"},
	{ID: "trix", Group: "Memory", Line: "The 3 best tricks already proved for a task", Use: "fleet trix <task words>", Feature: "trix"},
}

// ByID returns the tip with that id.
func ByID(id string) (Tip, bool) {
	for _, t := range Catalogue {
		if t.ID == id {
			return t, true
		}
	}
	return Tip{}, false
}

// IsFeature reports whether a CLI verb or web path is some tip's feature,
// so only those uses are recorded.
func IsFeature(name string) bool {
	for _, t := range Catalogue {
		if t.Feature != "" && t.Feature == name {
			return true
		}
	}
	return false
}

// Fill puts an agent name into the {agent} placeholders.
func (t Tip) Fill(agent string) Tip {
	if agent == "" {
		agent = "<agent>"
	}
	r := strings.NewReplacer("{agent}", agent)
	t.Line, t.Use = r.Replace(t.Line), r.Replace(t.Use)
	return t
}

// Text is the tip as one line: "line: use".
func (t Tip) Text() string { return t.Line + ": " + t.Use }
