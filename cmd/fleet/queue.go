package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/sturlabragason/fleet/internal/fleet"
)

// cmdQueue lists the spawn queue or moves one queued agent in it (ADR-269).
func cmdQueue(f *fleet.Fleet, args []string) error {
	asJSON := len(args) == 1 && args[0] == "--json"
	var q []string
	switch {
	case len(args) == 0 || asJSON:
		q = f.QueueNames()
	case len(args) >= 2:
		var err error
		if q, err = f.QueueMove(args[0], strings.Join(args[1:], " ")); err != nil {
			return err
		}
	default:
		return fmt.Errorf("usage: fleet queue [--json] | fleet queue <name> <%s>", fleet.QueuePlaces)
	}
	if asJSON {
		if q == nil {
			q = []string{}
		}
		return json.NewEncoder(os.Stdout).Encode(q)
	}
	if len(q) == 0 {
		fmt.Println("spawn queue empty")
		return nil
	}
	for i, n := range q {
		fmt.Printf("%d  %s\n", i+1, n)
	}
	return nil
}
