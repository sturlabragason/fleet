# Working this board

People and their coding agents share this Clara board through git. The board is `.clara/` on
the default branch of the shared remote, and a change to it counts once it is pushed there.
Change it only with the `clara` CLI (`npm install -g clara-ipm`, or `npx -y clara-ipm`) or its
MCP tools, never by editing the files.

## States

- `backlog`: an idea, not ready to work.
- `todo`: ready. Anyone may claim it once its dependencies are done.
- `in_progress`: claimed. The assignee holds it.
- `blocked`: waits on one question to a person.
- `in_review`: handed in, waiting for a person.
- `done`: a person approved it. An agent never moves a card to done.

## Claim a card before you work on it

Run these in the repo's main checkout, the one on the default branch. An agent in a worktree
adds `-C <main checkout>` to each `clara` command and `git -C <main checkout>` to each git one.

1. Check that the checkout is on the default branch (`git branch --show-current`) with no
   rebase or merge in progress; if not, stop and tell the person whose checkout it is. Then
   `git pull --rebase --autostash`. If that rebase stops on a file outside `.clara/`, run
   `git rebase --abort` and stop: that is the person's own work to settle.
2. `clara claim <ID> --as <you>`. A person uses their board name, an agent `agent:<name>`.
   Refused (exit 3) means someone holds it or it is not ready: pick another card.
3. `git add .clara && git commit -m "clara: claim <ID>" -- .clara`, then `git push`. Push
   only when your board commit is the only one ahead of the remote (`git log @{u}..` lists
   just it); otherwise leave it unpushed and tell the person whose checkout it is.
4. If the push is refused, run `git pull --rebase --autostash`. If the rebase stops on the
   card's file, someone else claimed it first: `git rebase --abort`, then
   `git reset --keep HEAD~1` to drop your claim, `git pull --rebase --autostash`, and pick
   another card.

A repo with no remote skips the pushes; the commit on the default branch is the claim.

## While you work

- Code goes on a branch of its own named after the card (`<id>-<short-slug>`), with the card
  id in each commit message.
- Each board move (claim, checkpoint, block, complete, release) is its own commit that touches
  only `.clara/`, pushed straight away. Board commits never carry code, so they rebase cleanly.
- Stuck on a decision: `clara block <ID> "<reason>" --question "<one question>"`, commit,
  push, and stop work on that card until it is answered.
- Giving a card back: `clara release <ID> "<where you got to>"`, commit, push.
- Finished: `clara complete <ID> "<what changed and how it was tested>"`, commit, push. A
  person approves it with `clara approve <ID>` or sends it back.
- Found more work: `clara add "<title>"` instead of doing it on the side.

## Conflicts

- Each card is its own file and the activity log merges by keeping both sides, so most
  merges need nothing.
- After a pull or merge that touched `.clara/`, run `clara doctor --fix` and commit what it
  changes. It renumbers a card id two branches both used and settles a card both changed.
- An agent's claim with nothing logged for `stale_after_minutes` (120 by default) is stale;
  `clara doctor --fix` gives it back. A person's claim stays until they release it.
