package main

// Links the task CLI adapter (ADR-126) so fleet doctor lists it, and
// keeps the admiral's open items and agent queues beside the threads (ADR-164).
import (
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/threads"
)

func init() {
	fleet.Register(fleet.Extension{Name: "todo", Todo: threads.OpenTodo})
}
