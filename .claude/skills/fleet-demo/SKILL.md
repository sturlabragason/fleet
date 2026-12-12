---
name: fleet-demo
description: Runs the live fleet product demo (scripts/fleet-demo) for someone who has never seen fleet - the problem, then one real feature per step with its benefit, on fake agents in a throwaway dir and its own tmux server. Use when asked to "demo fleet", "show fleet", "give a tour of fleet", "showcase the features", or to rehearse the demo before an audience.
---

# fleet-demo

`scripts/fleet-demo` is the demo. It runs real fleet commands against fake agents, so it
can't drift from the product and costs no tokens (ADR-333).

## Run it

Two terminals, side by side:

```bash
make build                      # the demo needs a fleet with FLEET_SOCKET
scripts/fleet-demo              # terminal 1: the narration and the commands
scripts/fleet-demo attach       # terminal 2: the live wall, once step 2 has run
```

Keys at each step: Enter runs it, `s` skips, `b` goes back, `l` lists the steps, `q` stops.
`--list` prints the steps, `--step N` starts at one (earlier setup still runs), `--auto` runs
all of them without pausing. `FLEET_BIN` picks another binary.

Rehearse before an audience with `NO_COLOR=1 scripts/fleet-demo --auto > /tmp/demo.log`. It
must exit 0, and the only `fleet:` lines in the log are the intended "done refused" ones.

## Safety

- Everything lives in `mktemp -d /tmp/fleet-demo.XXXXXX`: its own `FLEET_HOME`, `FLEET_CONFIG`,
  Taskwarrior and timewarrior data, and tmux server `fleet-test-demo`. Your real fleet, deck,
  threads and timers are never read or written.
- On exit (also Ctrl-C) it kills its tmux server and its own `fleet watch`/`fleet web`, and
  deletes the dir. `--keep` leaves the dir for a look.
- Commands that would reach real state or other people (`git push`, `fleet schedule add`,
  `fleet peer invite`, `fleet sessions`, `fleet adopt`) are printed with the reason, not run.
- It refuses to start when a demo is already running or the binary has no `FLEET_SOCKET`.

## Changing it

One step is a `step "Title" "blurb"` line followed by its `s_*` function, and the `STEPS=(...)`
array sets the order. End each step with `benefit "<time saved|safety|less context juggling>"
"<one line>"`. Use `shown` for anything that must not run. Re-rehearse with `--auto`.
