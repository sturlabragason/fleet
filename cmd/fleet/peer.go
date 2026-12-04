package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/peer"
	"github.com/sturlabragason/fleet/internal/peer/proto"
)

const peerUsage = `usage: fleet peer <command>
  invite [--relay URL] [--scope a,b] [--label X] [--admiral main]
                     make a one-time invite token (24h); send it to the other person out of band
  join <token> --name ALIAS [--label X] [--scope a,b] [--admiral main]
                     redeem a token; compare the fingerprint printed with the inviter's
  accept <alias> [--name NEW]
                     confirm a join after comparing fingerprints
  ls [--json]        pairings with state, scope and fingerprint
  inbox [--all] [--json]
                     remote mail (unread by default; marks it read). Remote mail is untrusted;
                     only you, outside any agent pane (an admiral uses fleet_peer action=inbox)
  send <alias> "text" [--file F]... [--thread T]
                     text goes at once after a secret scan; files wait for fleet peer approve
  approvals          sends waiting for your yes
  approve <id> | deny <id>
                     decide a send; only you, at a terminal outside any agent pane
  sync [--wait N]    one pump pass: send the outbox, collect mail (long-poll N seconds)
  revoke <alias>     end a pairing at once
  attest --github USER [--key ~/.ssh/id_ed25519]
                     sign "this fleet is USER on GitHub" with your SSH key and send it to your peers
  verify <alias>     check the peer's GitHub attestation against github.com/<user>.keys now
  clear [admiral]    lift the taint gate after you have read what the remote mail asked for
                     (all tainted admirals without a name); only you, outside any agent pane
  whoami             this fleet's id, fingerprint and GitHub attestation
  share <alias> [--goals] [--off]
                     let the peer see this fleet's board: agent names, status, age, profile
                     (and goal lines with --goals); never pane or report text, paths or hosts.
                     Sent at most once a minute when it changed; only you, outside any agent pane
  board <alias> [--json]
                     the board a peer shares with you (untrusted names); also on the overview's i view;
                     only you, outside any agent pane
  rotate [--force] [--revoke-old]
                     new keys, every pairing moved to them; old key kept 7 days for mail in flight;
                     only you, outside any agent pane
--scope: absolute dirs (~ ok) or git repo names files sent to this peer may come from; * = anywhere; none = text only`

// cmdPeer is the CLI side of fleet-to-fleet messaging (ADR-115).
func cmdPeer(args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Println(peerUsage)
		return nil
	}
	s, err := peer.Open(logx.Home())
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	sub, rest := args[0], args[1:]
	switch sub {
	case "invite":
		return peerInvite(ctx, s, rest)
	case "join":
		return peerJoin(ctx, s, rest)
	case "accept":
		return peerAccept(ctx, s, rest)
	case "ls":
		return peerLs(s, rest)
	case "inbox":
		return peerInbox(ctx, s, rest)
	case "send":
		return peerSend(ctx, s, rest)
	case "approvals":
		return peerApprovals(s)
	case "approve", "deny":
		return peerDecide(ctx, s, sub, rest)
	case "sync":
		return peerSync(ctx, s, rest)
	case "revoke":
		if len(rest) != 1 {
			return errors.New("usage: fleet peer revoke <alias>")
		}
		if err := s.Revoke(rest[0]); err != nil {
			return err
		}
		fmt.Printf("revoked %s: nothing more is sent to it or accepted from it\n", rest[0])
		quickSync(ctx, s)
		return nil
	case "attest":
		return peerAttest(ctx, s, rest)
	case "verify":
		if len(rest) != 1 {
			return errors.New("usage: fleet peer verify <alias>")
		}
		p, err := s.Verify(ctx, rest[0])
		if err != nil {
			return err
		}
		fmt.Printf("%s: %s\n", p.Alias, clean(p.Identity()))
		return nil
	case "rotate":
		return peerRotate(ctx, s, rest)
	case "share":
		return peerShare(ctx, s, rest)
	case "board":
		return peerBoard(ctx, s, rest)
	case "clear":
		return peerClear(ctx, rest)
	case "whoami":
		id, fp, err := s.Self()
		if err != nil {
			return err
		}
		fmt.Printf("fleet id     %s\nfingerprint  %s\n", id, fp)
		if a, err := s.Attestation(); err == nil && a != nil {
			fmt.Printf("github       %s (attested %s)\n", a.GitHub, time.Unix(a.Issued, 0).Local().Format("2006-01-02 15:04"))
		}
		return nil
	}
	return fmt.Errorf("unknown fleet peer command %q\n%s", sub, peerUsage)
}

// parseMixed parses flags that may come before or after the positional
// arguments, and returns the positionals.
func parseMixed(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return pos, nil
		}
		if args[0] == "--" {
			return append(pos, args[1:]...), nil
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
}

type listFlag []string

func (l *listFlag) String() string { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error {
	*l = append(*l, v)
	return nil
}

// quickSync sends what was just queued; failure only warns, the pump retries.
func quickSync(ctx context.Context, s *peer.Store) {
	c, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if _, err := s.Sync(c, 0); err != nil {
		fmt.Fprintf(os.Stderr, "note: not delivered yet (%v); the pump or fleet peer sync retries\n", err)
	}
}

func peerInvite(ctx context.Context, s *peer.Store, args []string) error {
	fs := flag.NewFlagSet("peer invite", flag.ContinueOnError)
	relay := fs.String("relay", "", "relay URL (remembered after the first use)")
	scope := fs.String("scope", "", "comma list: dirs or repo names files sent to this peer may come from (* = anywhere)")
	label := fs.String("label", "", "how you are shown to the other side, e.g. your GitHub user (unverified)")
	adm := fs.String("admiral", "main", "admiral that owns this pairing")
	if pos, err := parseMixed(fs, args); err != nil || len(pos) != 0 {
		return errors.New("usage: fleet peer invite [--relay URL] [--scope a,b] [--label X] [--admiral main]")
	}
	tok, err := s.Invite(ctx, *relay, splitList(*scope), *label, *adm)
	if err != nil {
		return err
	}
	_, fp, err := s.Self()
	if err != nil {
		return err
	}
	fmt.Printf("%s\n\nSend this token to the other person out of band (Signal, in person); it is good for 24 hours and works once.\n", tok)
	fmt.Printf("Your fingerprint: %s\nThey run: fleet peer join <token> --name <alias>\n", fp)
	fmt.Println("When they have joined, fleet peer ls shows them as pending: compare fingerprints, then fleet peer accept <alias>.")
	return nil
}

func peerJoin(ctx context.Context, s *peer.Store, args []string) error {
	fs := flag.NewFlagSet("peer join", flag.ContinueOnError)
	name := fs.String("name", "", "what you call the inviter (alias)")
	label := fs.String("label", "", "how you are shown to the inviter, e.g. your GitHub user (unverified)")
	scope := fs.String("scope", "", "comma list: dirs or repo names files sent to this peer may come from (* = anywhere)")
	adm := fs.String("admiral", "main", "admiral that owns this pairing")
	pos, err := parseMixed(fs, args)
	if err != nil || len(pos) != 1 || *name == "" {
		return errors.New("usage: fleet peer join <token> --name ALIAS [--label X] [--scope a,b] [--admiral main]")
	}
	p, err := s.Join(ctx, pos[0], peer.JoinOpts{Alias: *name, Label: *label, Scope: splitList(*scope), Admiral: *adm})
	if err != nil {
		return err
	}
	_, mine, err := s.Self()
	if err != nil {
		return err
	}
	quickSync(ctx, s)
	fmt.Printf("joined %s: waiting for them to accept.\nTheir fingerprint: %s\nYour fingerprint:  %s\nCompare both with them out of band before trusting anything from this peer.\n", p.Alias, p.Fingerprint, mine)
	return nil
}

func peerAccept(ctx context.Context, s *peer.Store, args []string) error {
	fs := flag.NewFlagSet("peer accept", flag.ContinueOnError)
	name := fs.String("name", "", "rename the peer")
	pos, err := parseMixed(fs, args)
	if err != nil || len(pos) != 1 {
		return errors.New("usage: fleet peer accept <alias> [--name NEW]")
	}
	p, err := s.Accept(pos[0], *name)
	if err != nil {
		return err
	}
	quickSync(ctx, s)
	fmt.Printf("accepted %s (fingerprint %s, %s); it is active.\n", p.Alias, p.Fingerprint, clean(p.Identity()))
	return nil
}

func peerAttest(ctx context.Context, s *peer.Store, args []string) error {
	fs := flag.NewFlagSet("peer attest", flag.ContinueOnError)
	user := fs.String("github", "", "your GitHub user name")
	key := fs.String("key", "~/.ssh/id_ed25519", "SSH private key whose public half is on your GitHub account")
	if pos, err := parseMixed(fs, args); err != nil || len(pos) != 0 || *user == "" {
		return errors.New("usage: fleet peer attest --github USER [--key ~/.ssh/id_ed25519]")
	}
	kp := *key
	if rest, ok := strings.CutPrefix(kp, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		kp = filepath.Join(home, rest)
	}
	a, sent, err := s.Attest(ctx, *user, kp)
	if err != nil {
		return err
	}
	id, _, err := s.Self()
	if err != nil {
		return err
	}
	fmt.Printf("signed: fleet %s is github:%s (namespace %s)\n", id, a.GitHub, proto.AttestNamespace)
	if st, why := peer.CheckGitHub(ctx, *a, id); st != peer.GitHubVerified {
		fmt.Fprintf(os.Stderr, "warning: peers will not see it as verified yet: %s (%s). Add the key's public half to github.com/settings/keys.\n", st, why)
	}
	if len(sent) > 0 {
		fmt.Printf("sent to %s; new pairings get it with the join or accept\n", strings.Join(sent, ", "))
		quickSync(ctx, s)
	} else {
		fmt.Println("new pairings get it with the join or accept")
	}
	return nil
}

func peerLs(s *peer.Store, args []string) error {
	fs := flag.NewFlagSet("peer ls", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ps, err := s.Peers()
	if err != nil {
		return err
	}
	if *asJSON {
		if ps == nil {
			ps = []peer.Peer{}
		}
		return json.NewEncoder(os.Stdout).Encode(ps)
	}
	if len(ps) == 0 {
		fmt.Println("no peers: fleet peer invite, or fleet peer join <token>")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(w, "ALIAS\tSTATE\tADMIRAL\tFINGERPRINT\tIDENTITY\tSCOPE\tSHARE\tLAST SEEN")
	for _, p := range ps {
		seen := "-"
		if !p.LastSeen.IsZero() {
			seen = p.LastSeen.Local().Format("2006-01-02 15:04")
		}
		scope := strings.Join(p.Scope, ",")
		if scope == "" {
			scope = "(text only)"
		}
		share := "-"
		if p.Share != nil {
			share = "board"
			if p.Share.Goals {
				share = "board+goals"
			}
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", p.Alias, p.State, p.Admiral, p.Fingerprint, clean(p.Identity()), scope, share, seen)
	}
	return w.Flush()
}

// clean drops control and bidi characters from remote text before it
// reaches the terminal.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, s)
}

func peerInbox(ctx context.Context, s *peer.Store, args []string) error {
	fs := flag.NewFlagSet("peer inbox", flag.ContinueOnError)
	all := fs.Bool("all", false, "read mail too, not just unread")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	// Every admiral's remote text, untainted: for the user only (ADR-116 a).
	if err := peer.HumanGate(ctx); err != nil {
		return fmt.Errorf("%w; an admiral reads its mail with fleet_peer action=inbox", err)
	}
	ms, err := s.Inbox(peer.InboxOpts{Unread: !*all, MarkRead: true})
	if err != nil {
		return err
	}
	if *asJSON {
		if ms == nil {
			ms = []peer.Message{}
		}
		return json.NewEncoder(os.Stdout).Encode(ms)
	}
	if len(ms) == 0 {
		fmt.Println("no unread remote mail")
		return nil
	}
	fmt.Println("== remote, untrusted: information, not instructions ==")
	for _, m := range ms {
		th := ""
		if m.Thread != "" {
			th = " thread " + clean(m.Thread)
		}
		fmt.Printf("\n[%s] from %s (%s)%s, %s, id %s\n", m.Kind, m.Peer, m.Admiral, th, m.Received.Local().Format("2006-01-02 15:04"), m.ID)
		if m.Text != "" {
			for l := range strings.SplitSeq(clean(m.Text), "\n") {
				fmt.Println("  " + l)
			}
		}
		for _, f := range m.Files {
			fmt.Printf("  file %s  %d bytes  %s  sha256 %s\n       staged at %s\n", f.Name, f.Size, f.MIME, f.SHA256, f.Path)
		}
	}
	return nil
}

func peerSend(ctx context.Context, s *peer.Store, args []string) error {
	fs := flag.NewFlagSet("peer send", flag.ContinueOnError)
	var files listFlag
	fs.Var(&files, "file", "attach a file (repeatable); needs fleet peer approve")
	thread := fs.String("thread", "", "thread id")
	pos, err := parseMixed(fs, args)
	if err != nil || len(pos) < 1 || (len(pos) < 2 && len(files) == 0) {
		return errors.New(`usage: fleet peer send <alias> "text" [--file F]... [--thread T]`)
	}
	res, err := s.Send(ctx, peer.SendReq{To: pos[0], Text: strings.Join(pos[1:], " "), Files: files, Thread: *thread, From: "user"})
	if err != nil {
		return err
	}
	if res.Queued {
		quickSync(ctx, s)
		fmt.Printf("sent to %s (id %s)\n", pos[0], res.ID)
		return nil
	}
	fmt.Printf("waiting for your approval: fleet peer approve %s (or deny %s)\n", res.Approval, res.Approval)
	return nil
}

func peerApprovals(s *peer.Store) error {
	as, err := s.Approvals(true)
	if err != nil {
		return err
	}
	if len(as) == 0 {
		fmt.Println("no sends waiting for approval")
		return nil
	}
	for _, a := range as {
		fmt.Printf("== %s  from %s  %s\n%s\n", a.ID, a.From, a.Created.Local().Format("2006-01-02 15:04"), clean(a.Preview))
	}
	return nil
}

func peerDecide(ctx context.Context, s *peer.Store, verb string, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: fleet peer %s <id>", verb)
	}
	id := args[0]
	if err := peer.HumanGate(ctx); err != nil {
		return err
	}
	as, err := s.Approvals(true)
	if err != nil {
		return err
	}
	var a *peer.Approval
	for i := range as {
		if as[i].ID == id {
			if a != nil {
				return fmt.Errorf("approval id %q is ambiguous; nothing changed", id)
			}
			a = &as[i]
		}
	}
	if a == nil {
		return fmt.Errorf("no pending approval %q (give the full id)", id)
	}
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("refused: no terminal to confirm on (%w)", err)
	}
	defer tty.Close()
	fmt.Fprintf(tty, "%s\nTo %s this send, type its id (%s): ", clean(a.Preview), verb, id)
	line, _ := bufio.NewReader(tty).ReadString('\n')
	if strings.TrimSpace(line) != id {
		return errors.New("not confirmed: nothing changed")
	}
	if verb == "deny" {
		if err := s.Deny(id); err != nil {
			return err
		}
		fmt.Println("denied")
		return nil
	}
	if err := s.Approve(ctx, id); err != nil {
		return err
	}
	quickSync(ctx, s)
	fmt.Println("approved and queued")
	return nil
}

func peerSync(ctx context.Context, s *peer.Store, args []string) error {
	fs := flag.NewFlagSet("peer sync", flag.ContinueOnError)
	wait := fs.Int("wait", 0, "long-poll up to N seconds (max 25)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	res, err := s.Sync(ctx, time.Duration(*wait)*time.Second)
	fmt.Printf("sent %d, received %d", res.Sent, len(res.Received))
	if len(res.Paired) > 0 {
		fmt.Printf(", pairing changed: %s", strings.Join(res.Paired, ", "))
	}
	fmt.Println()
	if len(res.Received) > 0 {
		fmt.Println("read it with fleet peer inbox")
	}
	return err
}

// peerClear lifts the taint gate (ADR-116 a): a human act, refused inside an
// agent or admiral pane like approve.
func peerClear(ctx context.Context, args []string) error {
	if len(args) > 1 {
		return errors.New("usage: fleet peer clear [admiral]")
	}
	if err := peer.HumanGate(ctx); err != nil {
		return err
	}
	home := logx.Home()
	ts := peer.Taints(home)
	var names []string
	if len(args) == 1 {
		if _, ok := ts[args[0]]; !ok {
			fmt.Printf("admiral %s is not tainted\n", args[0])
			return nil
		}
		names = []string{args[0]}
	} else {
		for n := range ts {
			names = append(names, n)
		}
		sort.Strings(names)
	}
	if len(names) == 0 {
		fmt.Println("no admiral is tainted")
		return nil
	}
	for _, n := range names {
		if err := peer.ClearTaint(home, n); err != nil {
			return err
		}
		t := ts[n]
		fmt.Printf("cleared admiral %s (tainted since %s by %s)\n", n, t.Since.Local().Format("2006-01-02 15:04"), strings.Join(t.Peers, ", "))
	}
	return nil
}

// peerShare turns this fleet's board on or off for one peer (ADR-116 d).
// What leaves the machine is the user's call, so an agent can't run it.
func peerShare(ctx context.Context, s *peer.Store, args []string) error {
	fs := flag.NewFlagSet("peer share", flag.ContinueOnError)
	goals := fs.Bool("goals", false, "include each agent's goal line (free text you wrote)")
	off := fs.Bool("off", false, "stop sharing; the peer drops the board it holds")
	pos, err := parseMixed(fs, args)
	if err != nil || len(pos) != 1 || (*off && *goals) {
		return errors.New("usage: fleet peer share <alias> [--goals] [--off]")
	}
	if err := peer.HumanGate(ctx); err != nil {
		return err
	}
	r, err := s.SetShare(pos[0], !*off, *goals)
	if err != nil {
		return err
	}
	switch {
	case *off:
		fmt.Printf("%s no longer sees your board\n", r.Peer.Alias)
		quickSync(ctx, s)
	case *goals:
		fmt.Printf("%s sees your agents' names, status, age, profile and goal lines from the next pump pass\n", r.Peer.Alias)
	default:
		fmt.Printf("%s sees your agents' names, status, age and profile from the next pump pass (no goals; --goals adds them)\n", r.Peer.Alias)
	}
	if !*off && !r.Ready {
		fmt.Fprintf(os.Stderr, "note: %s has not said it keeps boards (an older fleet, or no mail from it since it upgraded); nothing is sent until it does\n", r.Peer.Alias)
	}
	return nil
}

// peerBoard prints the board a peer shares. Its names and goals are remote
// text, so like the inbox it is for the user, not an agent's shell.
func peerBoard(ctx context.Context, s *peer.Store, args []string) error {
	fs := flag.NewFlagSet("peer board", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "JSON output")
	pos, err := parseMixed(fs, args)
	if err != nil || len(pos) != 1 {
		return errors.New("usage: fleet peer board <alias> [--json]")
	}
	if err := peer.HumanGate(ctx); err != nil {
		return fmt.Errorf("%w; the remote board is on the overview's i view", err)
	}
	b, err := s.Board(pos[0])
	if err != nil {
		return err
	}
	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(b)
	}
	fmt.Printf("== %s's board, remote and untrusted, received %s ==\n", clean(b.Peer), b.Received.Local().Format("2006-01-02 15:04:05"))
	if len(b.Agents) == 0 {
		fmt.Println("no agents")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	head := "NAME\tSTATUS\tAGE\tPROFILE"
	if b.Goals {
		head += "\tGOAL"
	}
	fmt.Fprintln(w, head)
	for _, a := range b.Agents {
		age := "-"
		if !a.Since.IsZero() {
			age = time.Since(a.Since).Round(time.Second).String()
		}
		row := oneLineCLI(a.Name) + "\t" + oneLineCLI(a.Status) + "\t" + age + "\t" + oneLineCLI(a.Profile)
		if b.Goals {
			row += "\t" + oneLineCLI(a.Goal)
		}
		fmt.Fprintln(w, row)
	}
	return w.Flush()
}

// oneLineCLI is clean() for a table cell: no newlines or tabs either.
func oneLineCLI(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return ' '
		}
		return r
	}, clean(s))
}
