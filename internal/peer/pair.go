package peer

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/peer/proto"
)

var aliasRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$`)

// ValidAlias checks a peer alias: letters, digits, - and _, up to 32.
func ValidAlias(a string) error {
	if !aliasRe.MatchString(a) {
		return fmt.Errorf("bad peer alias %q: letters, digits, - and _, up to 32", a)
	}
	return nil
}

func defAdmiral(a string) (string, error) {
	if a == "" {
		return "main", nil
	}
	if !aliasRe.MatchString(a) {
		return "", fmt.Errorf("bad admiral name %q", a)
	}
	return a, nil
}

func cleanScope(scope []string) []string {
	var out []string
	for _, s := range scope {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// notRegisteredHint turns the relay's 403 on an invite into the step that
// fixes it (ADR-116 e).
func notRegisteredHint(err error, relayURL, id string) error {
	var re *relayError
	if !errors.As(err, &re) || re.Status != http.StatusForbidden {
		return err
	}
	if strings.Contains(re.Msg, "joined by invite") {
		return fmt.Errorf("%w\nonly fleets the relay's operator allowed invite others. Ask the fleet that invited you to invite them,\n"+
			"or the operator to allow fleet %s on the relay", err, id)
	}
	return fmt.Errorf("%w\nthis fleet is not registered on %s yet. Either:\n"+
		"  - the relay's operator allows it: FLEET_RELAY_ALLOW=%s at the relay's start, or its allow command\n"+
		"  - or join with an invite from a fleet already on that relay (fleet peer join <token>), then invite",
		err, relayURL, id)
}

// Invite creates an invite on relayURL (or the configured relay) and returns
// the token to send out of band. scope is what this side lets files come
// from when sending to the peer; admiral owns the pairing.
func (s *Store) Invite(ctx context.Context, relayURL string, scope []string, label, admiral string) (string, error) {
	adm, err := defAdmiral(admiral)
	if err != nil {
		return "", err
	}
	k, err := s.Keys()
	if err != nil {
		return "", err
	}
	if relayURL == "" {
		c, err := s.Config()
		if err != nil {
			return "", err
		}
		if relayURL = c.Relay; relayURL == "" {
			return "", errors.New("no relay: pass --relay URL once, it is remembered")
		}
	}
	inv, err := proto.NewInvite(k, relayURL, cleanScope(scope), label)
	if err != nil {
		return "", err
	}
	tok := inv.Encode()
	if _, err := proto.ParseInvite(tok); err != nil {
		return "", err
	}
	ticket := proto.RelayTicket(inv.Secret)
	if err := newRelay(inv.Relay, k).postJSON(ctx, proto.PathInvite, proto.InviteReq{TicketHash: proto.TicketHash(ticket), Exp: inv.Exp}); err != nil {
		return "", notRegisteredHint(err, inv.Relay, k.ID())
	}
	err = s.update(func(t *tx) error {
		if t.cfg.Relay == "" {
			t.cfg.Relay = inv.Relay
			t.mark(fileConfig)
		}
		now := proto.Now().Unix()
		live := t.invites[:0]
		for _, i := range t.invites {
			if i.Exp >= now {
				live = append(live, i)
			}
		}
		t.invites = append(live, invite{Secret: inv.Secret, Exp: inv.Exp, Relay: inv.Relay, Scope: inv.Scope, Admiral: adm, Label: label, Created: now})
		t.mark(fileInvites)
		return nil
	})
	if err != nil {
		return "", err
	}
	s.audit(auditRec{Direction: "local", Kind: "invite", Decision: "created"})
	return tok, nil
}

// JoinOpts are the joiner's choices for Join.
type JoinOpts struct {
	Alias   string   // what this side calls the inviter
	Label   string   // sent to the inviter, e.g. a GitHub user
	Scope   []string // where files sent to the inviter may come from
	Admiral string   // owning admiral, default main
}

// Join redeems an invite token: it registers with the relay, stores the
// inviter as pending and queues the pairing envelope. Run Sync to send it.
func (s *Store) Join(ctx context.Context, token string, o JoinOpts) (*Peer, error) {
	if err := ValidAlias(o.Alias); err != nil {
		return nil, err
	}
	adm, err := defAdmiral(o.Admiral)
	if err != nil {
		return nil, err
	}
	inv, err := proto.ParseInvite(token)
	if err != nil {
		return nil, err
	}
	k, err := s.Keys()
	if err != nil {
		return nil, err
	}
	if inv.ID == k.ID() {
		return nil, errors.New("that invite is from this fleet")
	}
	att, err := s.Attestation()
	if err != nil {
		return nil, err
	}
	if err := s.update(func(t *tx) error { return checkNew(t, o.Alias, inv.ID) }); err != nil {
		return nil, err
	}
	if err := newRelay(inv.Relay, k).postJSON(ctx, proto.PathRegister, proto.RegisterReq{Ticket: proto.RelayTicket(inv.Secret)}); err != nil {
		return nil, err
	}
	var out Peer
	err = s.update(func(t *tx) error {
		if err := checkNew(t, o.Alias, inv.ID); err != nil {
			return err
		}
		if t.cfg.Relay == "" {
			t.cfg.Relay = inv.Relay
			t.mark(fileConfig)
		}
		p := Peer{Alias: o.Alias, ID: inv.ID, Box: inv.Box, Relay: inv.Relay, Label: inv.Label,
			Fingerprint: proto.Fingerprint(inv.ID, inv.Box), Scope: cleanScope(o.Scope), Admiral: adm,
			State: StatePending, Created: time.Now().UTC()}
		t.peers = append(t.peers, p)
		t.mark(filePeers)
		pair := &proto.Pair{Box: k.BoxPub(), Label: o.Label, Proof: proto.PairProof(inv.Secret, k.ID(), k.BoxPub())}
		if _, err := s.queue(t, k, &p, proto.Header{Kind: proto.KindPair}, proto.Body{Pair: pair, Attest: att}, nil); err != nil {
			return err
		}
		out = p
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.audit(auditRec{Direction: "out", Peer: out.Alias, PeerID: out.ID, Kind: proto.KindPair, Decision: "joined"})
	return &out, nil
}

func checkNew(t *tx, alias, id string) error {
	if p := t.peerByAlias(alias); p != nil {
		return fmt.Errorf("peer alias %q is taken", alias)
	}
	if p := t.peerByID(id); p != nil {
		return fmt.Errorf("already paired with that fleet as %q (%s)", p.Alias, p.State)
	}
	if p := t.retiredOf(id); p != nil {
		return fmt.Errorf("that is a key %q rotated away from", p.Alias)
	}
	return nil
}

// Accept confirms a pending join on the inviter's side, optionally renaming
// the peer, and queues the accept envelope.
func (s *Store) Accept(alias, newName string) (*Peer, error) {
	k, err := s.Keys()
	if err != nil {
		return nil, err
	}
	att, err := s.Attestation()
	if err != nil {
		return nil, err
	}
	var out Peer
	err = s.update(func(t *tx) error {
		p := t.peerByAlias(alias)
		if p == nil {
			return fmt.Errorf("no peer %q", alias)
		}
		if p.State != StatePending || !t.st(p.ID).Inviter {
			return fmt.Errorf("peer %q is %s, not a join waiting for accept", alias, p.State)
		}
		if newName != "" && newName != alias {
			if err := ValidAlias(newName); err != nil {
				return err
			}
			if t.peerByAlias(newName) != nil {
				return fmt.Errorf("peer alias %q is taken", newName)
			}
			p.Alias = newName
		}
		p.State = StateActive
		t.mark(filePeers)
		if _, err := s.queue(t, k, p, proto.Header{Kind: proto.KindAccept}, proto.Body{Pair: &proto.Pair{Box: k.BoxPub(), Scope: p.Scope}, Attest: att}, nil); err != nil {
			return err
		}
		out = *p
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.audit(auditRec{Direction: "out", Peer: out.Alias, PeerID: out.ID, Kind: proto.KindAccept, Decision: "accepted"})
	return &out, nil
}

// Revoke ends a pairing: it tells the peer (best effort) and stops all
// traffic with it at once.
func (s *Store) Revoke(alias string) error {
	k, err := s.Keys()
	if err != nil {
		return err
	}
	var id string
	err = s.update(func(t *tx) error {
		p := t.peerByAlias(alias)
		if p == nil {
			return fmt.Errorf("no peer %q", alias)
		}
		if p.State == StateRevoked {
			return nil
		}
		was := p.State
		p.State = StateRevoked
		t.mark(filePeers)
		id = p.ID
		dropOutbox(s, p.ID)
		if was == StateActive {
			_, err := s.queue(t, k, p, proto.Header{Kind: proto.KindRevoke}, proto.Body{}, nil)
			return err
		}
		return nil
	})
	if err == nil {
		s.audit(auditRec{Direction: "local", Peer: alias, PeerID: id, Kind: proto.KindRevoke, Decision: "revoked"})
	}
	return err
}
