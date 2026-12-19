# Integrations

`niceday` is the reverse of curl: curl brings things onto your machine, niceday
takes away what agents left behind. Like curl, it is a free, standard command that
other tools call instead of reinventing it. Agent harnesses and terminal
multiplexers should not `rm -rf` worktrees themselves; they tell niceday when work
starts and ends, and niceday moves what is abandoned to a reversible impound lot.

Each folder here is a thin adapter. They all call the same small script,
[`hooks/niceday-hook`](hooks/niceday-hook), which calls the `niceday` binary.

| Folder | For | Status |
|---|---|---|
| [hooks/](hooks/) | Any harness: claim on create, done instead of `rm -rf` | Built, tested |
| [herdr/](herdr/) | Herdr plugin: scan and tow popups, claims from worktree events | Built to the v0.9.5 docs; event field names unverified |
| [rex/](rex/) | Rex (Superlogical) Lua actions and an event watcher | Built to the docs; two API details unverified |
| [tmux/](tmux/) | Key bindings that open a scan or tow popup | Built, config load tested |
| [zellij/](zellij/) | Key bindings that open a floating scan or tow pane | Built to the docs; not run in Zellij |
| [test/](test/) | `run.sh`: syntax checks and tests against a temp repo | - |

The Claude Code plugin is in [`plugins/niceday`](../plugins/niceday).

## What every adapter promises

- **Never deletes.** The adapters only run `scan`, `claim`, `done` and, after you
  type `y`, `tow --yes`. Towed items go to `~/.niceday/lot`; `niceday release <id>`
  puts one back. None of them runs `niceday crush`.
- **Never takes over a claim.** A claim made by a person or another tool is never
  replaced or marked done. `niceday-hook` uses `niceday claim --if-free` and
  `niceday done --if-owner`, which check the owner and write in one step under
  niceday's claims lock, so not even a claim made a moment before is lost.
- **Never claims too much.** `/`, `$HOME`, folders above it and main checkouts are
  never claimed or marked done.
- **Never blocks the host.** Claim and done hooks exit 0 and print nothing.
- `done` is not "delete". It lets niceday tow the folder after 1 hour idle, and
  only if every safety check in [docs/SAFETY.md](../docs/SAFETY.md) still passes.
  Uncommitted work still goes to review.

## Install niceday-hook

Every adapter expects `niceday` and `niceday-hook` in `~/.local/bin`:

```sh
curl -fsSL https://raw.githubusercontent.com/jasonmimick/nice-day-repo/main/install.sh | sh
curl -fsSL https://raw.githubusercontent.com/jasonmimick/nice-day-repo/main/integrations/hooks/niceday-hook \
  -o ~/.local/bin/niceday-hook && chmod +x ~/.local/bin/niceday-hook
```

The Herdr plugin carries its own copy and does not need the second step.

## Test

```sh
go build -o /tmp/niceday ./cmd/niceday
NICEDAY=/tmp/niceday sh integrations/test/run.sh
```
