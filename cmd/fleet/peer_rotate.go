package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/sturlabragason/fleet/internal/peer"
)

// peerRotate is `fleet peer rotate` (ADR-116 c).
func peerRotate(ctx context.Context, s *peer.Store, args []string) error {
	fs := flag.NewFlagSet("peer rotate", flag.ContinueOnError)
	force := fs.Bool("force", false, "revoke pairings with fleets that cannot follow a rotation instead of refusing")
	revokeOld := fs.Bool("revoke-old", false, "the old key may be compromised: peers drop it now, mail still in flight to it is lost")
	if pos, err := parseMixed(fs, args); err != nil || len(pos) != 0 {
		return errors.New("usage: fleet peer rotate [--force] [--revoke-old]")
	}
	// It can revoke pairings and replaces the fleet's identity: a human act.
	if err := peer.HumanGate(ctx); err != nil {
		return err
	}
	res, err := s.Rotate(ctx, peer.RotateOpts{Force: *force, RevokeOld: *revokeOld})
	if err != nil {
		return err
	}
	fmt.Printf("rotated: fleet id %s\nfingerprint  %s\n", res.ID, res.Fingerprint)
	if len(res.Told) > 0 {
		fmt.Printf("moved without re-pairing: %s\n", strings.Join(res.Told, ", "))
	}
	if !*revokeOld {
		fmt.Println("the old key stays valid for mail already in flight for 7 days, then it is deleted")
	}
	if len(res.Dropped) > 0 {
		fmt.Printf("revoked (cannot follow a rotation, pair again): %s\n", strings.Join(res.Dropped, ", "))
	}
	if res.Invites > 0 {
		fmt.Printf("dropped %d open invite(s): they name the old key, invite again\n", res.Invites)
	}
	if res.Attested != "" {
		fmt.Printf("your GitHub attestation names the old id: run fleet peer attest --github %s again\n", res.Attested)
	}
	quickSync(ctx, s)
	return nil
}
