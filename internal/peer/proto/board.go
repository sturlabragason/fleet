package proto

// Remote board (ADR-116 d). A fleet whose user ran `fleet peer share` sends
// a KindBoard envelope with a metadata snapshot of its board: names,
// statuses, ages, profiles, and goals only when the user asked for them.
// Each snapshot replaces the last; Off withdraws it. v1 fleets drop and ack
// the unknown kind, and the sender sends only to peers with CapBoard.
const (
	KindBoard = "board"
	CapBoard  = "board" // in Body.Caps: this fleet keeps and shows a peer's board
)

// Board is one snapshot.
type Board struct {
	Off    bool         `json:"off,omitempty"`   // sharing stopped: forget the last snapshot
	Goals  bool         `json:"goals,omitempty"` // the sender shares goal one-liners
	Agents []BoardAgent `json:"agents,omitempty"`
}

// BoardAgent is one agent's metadata. Since is when its status last
// changed (unix seconds), so an unchanged board hashes the same.
type BoardAgent struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	Profile string `json:"profile,omitempty"`
	Since   int64  `json:"since,omitempty"`
	Goal    string `json:"goal,omitempty"`
}
