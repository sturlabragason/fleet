package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/companion"
	"github.com/sturlabragason/fleet/internal/deck"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/page"
	"github.com/sturlabragason/fleet/internal/pages"
	"github.com/sturlabragason/fleet/internal/sysx"
)

const pageUsage = "usage: fleet page check <brief.json> | fleet page render <brief.json> <dir> | fleet page publish [--replace] <brief.json> | fleet page register <decision-brief.json>"

// cmdPage runs "fleet page check|render|publish" (ADR-197): the executive
// page format, from a brief an agent writes to a published page. "fleet
// page register" adds a one-screen decision brief its agent published
// itself to the deck (ADR-245 (f)).
func cmdPage(args []string) error {
	if len(args) == 0 {
		return errors.New(pageUsage)
	}
	sub := args[0]
	fs := flag.NewFlagSet("page "+sub, flag.ContinueOnError)
	replace := fs.Bool("replace", false, "publish over an existing artifact of the same name")
	pos, err := parseInterleaved(fs, args[1:])
	if err != nil {
		return err
	}
	want := map[string]int{"check": 1, "render": 2, "publish": 1, "register": 1}[sub]
	if want == 0 || len(pos) != want {
		return errors.New(pageUsage)
	}
	if sub == "register" {
		return registerPage(pos[0])
	}
	b, err := page.Load(pos[0])
	if err != nil {
		return err
	}
	if p := page.Check(b); len(p) > 0 {
		return fmt.Errorf("%s does not meet the page format (ADR-197):\n  %s", pos[0], strings.Join(p, "\n  "))
	}
	switch sub {
	case "check":
		fmt.Println("ok")
		return nil
	case "render":
		return page.Write(b, pos[1])
	}
	out, err := publishPage(context.Background(), b, *replace)
	fmt.Print(out)
	return err
}

// publishPage renders b into a temp dir and publishes it with the artifact
// companion, refusing to overwrite another page unless replace is set. It
// warns when the replaced version is open unanswered, since the publish
// voids that tab's Submit, and says how long Submit stays open (ADR-199).
// It returns what the artifact CLI printed, the page's URL among it.
func publishPage(ctx context.Context, b page.Brief, replace bool) (string, error) {
	t, err := companion.Find(pages.Spec)
	if err != nil {
		return "", fmt.Errorf("find artifact: %w", err)
	}
	list, err := t.Run(ctx, companion.Opts{}, "list")
	switch {
	case err != nil && !replace:
		return "", fmt.Errorf("list artifacts: %w", err)
	case err != nil:
		fmt.Fprintf(os.Stderr, "warning: could not list artifacts (%v); not checking who has %s open\n", err, b.Page)
	}
	if published, ok := pages.Published(string(list), b.Page); ok {
		if !replace {
			return "", fmt.Errorf("artifact %s exists: pass --replace to publish over it, or bump round to ask again", b.Page)
		}
		warnOpenTab(ctx, t, b.Page, published)
	}
	dir, err := os.MkdirTemp("", "fleet-page-")
	if err != nil {
		return "", fmt.Errorf("make temp dir: %w", err)
	}
	defer os.RemoveAll(dir)
	if err := page.Write(b, dir); err != nil {
		return "", err
	}
	out, err := t.Run(ctx, companion.Opts{Timeout: 2 * time.Minute}, "publish", b.Page, dir)
	if err != nil {
		return "", fmt.Errorf("publish %s: %w", b.Page, err)
	}
	res := string(out)
	if _, err := savePage(b, nil); err != nil {
		fmt.Fprintf(os.Stderr, "warning: the page's cards are not in fleet deck: %v\n", err)
	}
	if page.Asks(b) {
		res += "Submit stays open until this page is republished or deleted; there is no timer. An answer no agent takes within a minute goes to this agent's next prompt (or a resumed or fresh agent once it closed) and stays open in fleet until that agent reports done.\n"
	}
	return res, nil
}

// registerPage is "fleet page register": the decision-brief/1 at path, whose
// page decide-<id> its agent published with `artifact publish`, joins the
// deck as a page from `fleet page publish` does, so its cards show in
// `fleet deck` and an answer no one takes goes to that agent.
func registerPage(path string) error {
	b, src, err := deck.LoadDecisionBrief(path)
	if err != nil {
		return err
	}
	author, err := savePage(b, src)
	if err != nil {
		return err
	}
	if author == "" {
		author = "the admiral"
	}
	fmt.Printf("registered %s: %d card(s) in fleet deck; an answer no one takes within a minute goes to %s and stays open until it is done\n",
		b.Page, len(b.Decisions), author)
	return nil
}

// savePage keeps b for the deck under the publishing agent, with where and
// how that agent runs so an answer can start a fresh one once it closed
// (ADR-268), and src, the file a registered brief came from. It returns
// the agent, "" outside one.
func savePage(b page.Brief, src json.RawMessage) (string, error) {
	name, home := pageAuthor()
	saved := deck.Saved{Brief: b, Author: name, Published: time.Now(), Source: src}
	if a, ok := board.NewStore(home).Load().Agents[name]; ok && name != "" {
		saved.Dir, saved.Profile, saved.Card = a.Dir, a.Profile, a.Card
	}
	return name, deck.SavePage(home, saved)
}

// pageAuthor is the agent publishing, from its FLEET_OWNER tag
// (NAME@HOME, ADR-122), and the fleet home whose deck gets its cards. Run
// outside an agent it is no one, and the answer goes to the admiral.
func pageAuthor() (name, home string) {
	name, home, ok := strings.Cut(os.Getenv(sysx.OwnerEnv), "@")
	if !ok || home == "" {
		return "", logx.Home()
	}
	return name, home
}

// warnOpenTab tells the publisher when someone opened the live version of
// name and sent no answer: they may be filling it in.
func warnOpenTab(ctx context.Context, t companion.Tool, name string, published time.Time) {
	log, err := t.Run(ctx, companion.Opts{}, "access-log", name, "--since", "7d")
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not read who has %s open (%v); a republish voids the Submit of an open tab\n", name, err)
		return
	}
	if who, at, ok := pages.Unanswered(string(log), name, published); ok {
		fmt.Fprintf(os.Stderr, "warning: %s opened %s at %s UTC and has sent no answer. This publish voids the Submit of that open tab: within 30 seconds the page says so, and what they typed comes back when they reload.\n",
			who, name, at.Format("15:04"))
	}
}
