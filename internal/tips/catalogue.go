// Package tips is fleet's feature discovery (ADR-259): a catalogue of
// fleet's own features as one-line tips, a picker that shows at most one at a
// time when what fleet sees makes it useful (else a slow rotation), and the
// state that remembers what was shown, hidden or is already in use.
package tips

import "strings"

// Tip is one feature as a one-line suggestion. Tips address the user who
// chats with the admiral, not the CLI: Say is what to ask the admiral for in
// plain words, and only `fleet tips` shows Use.
type Tip struct {
	ID    string `json:"id"`    // stable key: `fleet tips hide <id>`
	Group string `json:"group"` // heading in `fleet tips`
	// Say is the request to the admiral, one a fleet tool carries out;
	// "" for a tip about the page it shows on (phone).
	Say  string `json:"say,omitempty"`
	Line string `json:"line"` // what it gets you; follows Say ("to …")
	Use  string `json:"use"`  // the CLI command or key behind it, a secondary hint
	// Trigger names the signal that makes the tip timely (triggers in
	// pick.go); "" = rotation only.
	Trigger string `json:"trigger,omitempty"`
	// Feature is the CLI verb, web path or ledger mark whose use means the
	// user knows the feature already; "" = the tip is never skipped as used.
	Feature string `json:"feature,omitempty"`
}

// Groups is the heading order of `fleet tips`.
var Groups = []string{"Waiting on you", "Undo", "Focus and catching up", "Agents", "Memory"}

// Catalogue is every tip, in rotation order within its group. Each Say maps
// to an admiral tool (named in the comment); {agent} is a name off the board.
var Catalogue = []Tip{
	{ID: "deck", Group: "Waiting on you", Say: "go through the open questions with me one by one", Line: "to answer waiting agents one question at a time", Use: "fleet sidepane open deck", Trigger: "asks", Feature: "deck"}, // fleet_reports, fleet_send
	{ID: "panels", Group: "Waiting on you", Say: "open the panels beside you", Line: "for the For-you feed and your todos on the right edge", Use: "fleet sidepane open panels", Trigger: "nopanels", Feature: "panels"},       // fleet_wall sidepane_open name=panels
	{ID: "day", Group: "Waiting on you", Say: "what's waiting on me?", Line: "for everything that waits on you, oldest first", Use: "fleet day", Trigger: "oldask", Feature: "day"},                                            // fleet_recall
	{ID: "phone", Group: "Waiting on you", Line: "Open /phone to approve and answer waiting agents from your phone", Use: "fleet web, then /phone", Trigger: "phone", Feature: "/phone"},
	{ID: "rollback", Group: "Undo", Say: "roll {agent} back to before its last turn", Line: "to undo a turn that went wrong, undoably", Use: "fleet rollback {agent}", Trigger: "broken", Feature: "rollback"}, // fleet_repo rollback
	{ID: "checkpoints", Group: "Undo", Say: "show {agent}'s checkpoints", Line: "to see its worktree as saved at the end of each turn", Use: "fleet checkpoints {agent}", Feature: "checkpoints"},              // fleet_repo checkpoints
	{ID: "takeover", Group: "Undo", Say: "let me take over {agent}", Line: "to continue the agent in its own tool's screen", Use: "fleet takeover {agent}", Feature: "takeover"},                               // fleet_takeover
	{ID: "hideall", Group: "Focus and catching up", Say: "clear the wall", Line: `to take every agent pane off the screen; "bring them back" restores them`, Use: "Alt-X", Trigger: "busy"},                    // fleet_wall hide_all, restore
	{ID: "away", Group: "Focus and catching up", Say: "what did {agent} do while I was away?", Line: "to catch up without reading its pane", Use: "fleet away", Feature: "away"},                               // fleet_reports, fleet_recall
	{ID: "sidepane", Group: "Focus and catching up", Say: "open the board beside you", Line: "to keep a live view of the agents on the right edge", Use: "fleet sidepane open board", Feature: "sidepane"},     // fleet_wall sidepane_open
	{ID: "changes", Group: "Focus and catching up", Say: "what's new in fleet?", Line: "for the newest features", Use: "Alt-g or fleet changes", Feature: "changes"},                                           // fleet_changes
	{ID: "squad", Group: "Agents", Say: "run this as a squad", Line: "on a big job: a lead agent plans it and runs its own workers", Use: "fleet_spawn leader=true (admiral tool)", Feature: "squad"},          // fleet_spawn leader
	{ID: "park", Group: "Agents", Say: "park the idle agents", Line: `to free their memory; "wake {agent}" resumes the same session`, Use: "fleet park <agent>, later fleet wake <agent>", Feature: "park"},    // fleet_park
	{ID: "present", Group: "Agents", Say: "I'm presenting", Line: "so no agent opens a page on your screen until you say you're done", Use: "fleet present on", Feature: "present"},                            // fleet_wall present_on
	{ID: "recall", Group: "Memory", Say: "where was I on <topic>?", Line: "to find past reports, notes and sessions on it", Use: "fleet recall <words>", Feature: "recall"},                                    // fleet_recall
	{ID: "trix", Group: "Memory", Say: "what tricks are proven for <task>?", Line: "for the techniques agents already got to work on it", Use: "fleet trix <task words>", Feature: "trix"},                     // fleet_query tricks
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
	t.Say, t.Line, t.Use = r.Replace(t.Say), r.Replace(t.Line), r.Replace(t.Use)
	return t
}

// Text is the tip as one chat line, `say "<Say>" <Line>`, without the CLI
// hint; a tip without Say is its Line.
func (t Tip) Text() string {
	if t.Say == "" {
		return t.Line
	}
	return `say "` + t.Say + `" ` + t.Line
}
