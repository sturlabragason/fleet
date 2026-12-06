package main

import (
	"context"
	"fmt"
	"time"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/timew"
)

// `fleet timer` starts, stops or shows the user's timewarrior timer
// (ADR-301), the same as the admiral's fleet_wall action=timer.

func init() { fleetCmds["timer"] = cmdTimer }

func cmdTimer(_ *fleet.Fleet, args []string) error {
	op, err := timew.ParseTimer(args, time.Now())
	if err != nil {
		return err
	}
	msg, err := timew.RunTimer(context.Background(), op)
	if err != nil {
		return err
	}
	fmt.Println(msg)
	return nil
}
