# Hooks for any harness

If your tool creates worktrees, temp folders or scratch checkouts for agents, do
not delete them yourself. Make two calls instead:

| When | Call | Instead of |
|---|---|---|
| You create or reopen a worktree | `niceday claim "$WORKTREE" --by <tool> --if-free` | nothing |
| The agent or session is finished | `niceday done "$WORKTREE" --by <tool> --if-owner` | `rm -rf "$WORKTREE"`, `git worktree remove --force` |

That is the whole integration. niceday keeps a claimed path (for 24 hours by
default; claim again to renew), and once it is done tows it after 1 hour idle, only
if nothing would be lost: uncommitted changes, commits on no branch, ignored files such
as `.env`, a running process inside, or a lock all keep it or send it to review.
A tow is a move to `~/.niceday/lot`, and `niceday release <id>` undoes it.

The core commands are documented in [docs/DESIGN-integrations.md](../../docs/DESIGN-integrations.md#core-1-claims-built).
Both write one small file and do not scan, so they are fast enough for hooks
with short time limits.

## niceday-hook

Plain `niceday claim` replaces any claim and `niceday done` marks any claim done.
To respect other owners, add `--if-free` to `claim` and `--if-owner` to `done`:
niceday then checks the owner and writes in one step under its claims lock, and
exits 3 with `held by <owner>` on stderr if the path is someone else's. In hooks,
use `niceday-hook`, which does that and adds the other checks a hook needs:

```sh
niceday-hook claim "$WORKTREE" --by mytool            # skips if someone else holds a live claim
niceday-hook done  "$WORKTREE" --by mytool            # only if mytool holds the live claim
niceday-hook claim "$PWD" --worktree --by mytool      # claim the linked worktree $PWD is in, if any
niceday-hook scan  [folder]                           # read-only; waits for Enter
niceday-hook tow   [folder]                           # dry run, y/N, then tow --yes
```

- `claim` and `done` always exit 0 and print nothing. Set
  `NICEDAY_HOOK_VERBOSE=1` to see why something was skipped.
- `--worktree` resolves a path to the top of the linked git worktree it is in and
  does nothing for a main checkout or a folder outside git. Use it when the path
  is "where the terminal is": a claim covers everything under its path.
- With or without `--worktree`, `claim` and `done` refuse `/`, `$HOME`, any
  folder above `$HOME`, and the top of a main checkout (a folder whose `.git` is a
  folder): a claim there would keep everything under it, and `done` would let
  everything under it be towed after 1 hour idle.
- Pass a path that comes from untrusted input (event JSON, a terminal title) after
  `--`, as the last argument: `niceday-hook claim --by mytool -- "$path"`. A path
  with a control character (such as a newline) is refused.
- `scan` and `tow` are for popups and panes. The folder defaults to
  `$NICEDAY_FOLDER`, then the current folder; `-` means the `roots` in
  `~/.niceday/config.json`. `tow` reads the answer from the terminal and moves
  nothing unless it is `y`.
- It finds `niceday` through `$NICEDAY`, `$NICEDAY_BIN`, `PATH`, then
  `~/.local/bin`, `/usr/local/bin` and `/opt/homebrew/bin`, since GUI apps and
  plugins often get a short `PATH`.
- It needs only POSIX sh and a niceday with `claim --if-free` and
  `done --if-owner`. With an older niceday, `claim` and `done` change nothing
  (silently, as always); update niceday.

## Examples

A shell function that starts an agent in its own worktree:

```sh
agent() {
  wt="$HOME/worktrees/$(basename "$PWD")-$1"
  git worktree add "$wt" -b "agent/$1" || return
  niceday-hook claim "$wt" --by my-agent-wrapper
  (cd "$wt" && claude)
  niceday-hook done "$wt" --by my-agent-wrapper    # not: git worktree remove --force
}
```

A long-running factory or CI runner: claim with a TTL a little longer than the
longest job, renew while it runs, and call `done` at the end.

```sh
niceday-hook claim "$WT" --by factory --ttl 2h
# ... job runs; renew with the same call if it can take longer ...
niceday-hook done "$WT" --by factory
```

Agents that talk MCP can use `niceday mcp` instead, which has `claim` and `done`
tools and no way to delete anything.

## What it never does

- Delete anything, or run `niceday crush`.
- Run `tow --yes` without a typed `y` (or `yes`); anything else, or no answer,
  moves nothing.
- Replace, shorten or mark done a claim by another owner.
- Claim or mark done `/`, `$HOME`, a folder above it, or a main checkout.
- Fail or print in `claim` or `done`, so it cannot break the tool that calls it.
