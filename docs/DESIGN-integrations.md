# Design: agent integrations

Status: Core 1 (claims), Core 2 (MCP server), the Claude Code plugin, and the
Herdr, Rex, tmux, Zellij and generic hook adapters (`integrations/`) are built. The
other adapters are a draft for review.

## Problem

Today `niceday` guesses that something is abandoned from how long it has been idle.
Agents and the tools that run them already know when work starts and ends. Integrating
with them replaces the guess with a fact, and puts the tool where people run agents.

## Options

1. **A separate integration for each product.** Best fit each time, but every product
   is another codebase to maintain.
2. **MCP server only.** One build that works in many clients, but an agent has to
   decide to call it, so cleanup is never automatic.
3. **One core with thin adapters.** Claims and an MCP server go in the `niceday`
   binary. Each product gets a small package that calls it.

**Recommended: 3.** The tradeoff is that the core must settle before the adapters do.

## Core 1: claims (built)

- `niceday claim <path> --by <agent>` records that something is in use.
- `niceday done <path>` records that its owner has finished.

| State | Effect on the verdict |
|---|---|
| claimed | always `keep`, until the claim expires (default 24 hours, renewable) |
| done | the idle time drops to 1 hour |
| no claim | today's idle rules |

`done` never skips a safety check. Uncommitted work still goes to review. Claims are
small local files, so both commands are fast enough for hooks with short time limits.

As built:

- `niceday claim <path> --by <agent> [--ttl 24h] [--if-free]`,
  `niceday done <path> [--by <agent>] [--if-owner]`, `niceday claims [--json]`.
  Neither command scans; each writes one file.
- `--if-free` and `--if-owner` are a compare-and-set: under the claims lock,
  `claim --if-free` writes only if no other owner holds a live claim on the path
  (expired, done or the caller's own claim are fine), and `done --if-owner` only if
  `--by` holds the live claim. Otherwise nothing is written, stderr says
  `held by <owner>`, and the exit status is 3. Without the flags both commands
  behave as before. The MCP tools take `if_free` and `if_owner`.
- One JSON file per path in `~/.niceday/claims`, named by a hash of the resolved
  absolute path, written to a temp file and renamed. Claiming again renews and
  replaces; `claim` after `done` makes the path claimed again.
- A claim covers the path and everything under it. A live claim on something inside
  an item also keeps the item, since towing would move the claimed part.
- The TTL is at most 30 days; use a `.niceday-keep` file to keep something for good.
  A `done` record lapses after 7 days. Expired records are deleted when a claim is
  written or the claims are listed, under a lock that writers also take.
- A `done` record is ignored once the item is used after it, since someone went back
  to work.
- If the claims cannot be read (an unreadable folder or file), nothing is towed.
- The check before each tow reads the claims again, so a claim made after the scan
  still stops the tow.
- Claims apply to worktrees, ghosts, temp folders and scratch files. Branches are not
  paths and are not covered.

## Core 2: MCP server (built)

`niceday mcp` runs a local stdio server from the same binary.

| Tool | Kind | Purpose |
|---|---|---|
| `scan` | read-only | What was left behind, and why |
| `lot` | read-only | What is impounded |
| `claim`, `done` | write | Record ownership |
| `tow` | destructive hint | Impound items from a scan; each is checked again |
| `release` | write | Put an item back |

- There is no `crush` tool. An agent can never permanently delete through MCP.
- Folders are fixed when the server starts. An agent cannot widen them.
- An agent cannot tow an item whose verdict is `review`.

As built: `niceday mcp [folder...] [--config file]` speaks JSON-RPC 2.0 as
newline-delimited JSON on stdin and stdout (`initialize`, `notifications/initialized`,
`tools/list`, `tools/call`, `ping`). Logs go to stderr. Every path argument must be
absolute and inside the folders; anything else is refused. `scan` only returns items
inside the folders, so temp folders matched elsewhere (such as `/tmp/claude-*`) are
left to the CLI. `tow` takes `paths` (and `branches` as repo and name), scans again,
and checks each item once more before moving it; `release` only restores items that
came from the folders.

Client config:

```sh
claude mcp add niceday -- niceday mcp ~/code
```

Other clients use the same command in their JSON config:

```json
{"mcpServers": {"niceday": {"command": "niceday", "args": ["mcp", "/home/me/code"]}}}
```

## Adapters

Status: **built** (made and tested here), **unverified** (built to the product's
docs, but some API details the docs do not show are guessed, and it has not run
inside the product), **sketch** (design only).

| Product | What its docs offer | Our package | Confidence | Status |
|---|---|---|---|---|
| Any harness | - | `integrations/hooks/niceday-hook`: claim on create, done instead of `rm -rf`, with owner checks | High | built |
| Claude Code | Plugins with MCP servers, skills and hooks | Plugin: MCP server, `/niceday` skill, `SessionStart` and `CwdChanged` claim the linked worktree, `SessionEnd` marks done | High | built |
| Claude app view | MCP Apps: interactive HTML shown in the chat | Scan results with checkboxes, and a shareable receipt | Medium | sketch |
| Herdr | `herdr-plugin.toml` with actions, panes and events; can run programs | `integrations/herdr`: scan and tow popups, claim on `worktree.created`/`worktree.opened`, done on `workspace.closed` | High | built, unverified (event field names) |
| Kiro and Kiro Crew | MCP servers, skills and hooks; Crew also has apps and scheduling | MCP server and skill first; a Crew app later | Medium | sketch |
| Rex (Superlogical) | `rex` CLI, Lua actions and events, server API | `integrations/rex`: scan and tow actions; a `rex do` watcher that claims on `working` program status and marks done on `block_closed` | Medium | built, unverified (`pwd` return, status `record` shape) |
| tmux | `display-popup` key bindings | `integrations/tmux`: scan and tow popups in the pane's folder; no claims | High | built |
| Zellij | `Run` key bindings with floating panes | `integrations/zellij`: scan and tow floating panes; no claims | Medium | built, unverified (default folder of `Run`) |
| Datadog Studio | Early access, with no public extension docs | None yet | Low | none |

Notes:

- **Claude Code:** `SessionEnd` hooks have about 1.5 seconds by default. Do not use
  the `WorktreeCreate` hook: it takes over creating the worktree, and a failure there
  would block the user. A local server is listed in the directory as part of a plugin.
- **Herdr:** use a plugin, not a mod, because mods cannot run programs. Adding the
  `herdr-plugin` GitHub topic lists it in the marketplace (the index finds
  manifests in subfolders, so `integrations/herdr` is enough). Hookable events
  include `worktree.created`, `worktree.opened`, `worktree.removed` and
  `workspace.closed`; the docs do not list the fields of their `worktree`
  records, so the hook tries several names and checks the result with git.
  Herdr's own "Delete worktree checkout" runs `git worktree remove` with no undo.
- **Rex:** its docs name no plugin system or marketplace, so this is a config
  snippet people copy. `rex.on` only works in a script started with `rex do`, not
  in `init.lua`, so claims need a watcher left running.
- **tmux, Zellij:** they do not know when agents start or finish, so they only get
  scan and tow key bindings. Scripts that start agents use `niceday-hook`.
- **Owner checks:** plain `niceday claim` replaces and `niceday done` marks any
  claim, whoever made it. Adapters go through `niceday-hook`, and the Claude Code
  plugin through its `lib.sh`; both call `claim --if-free` and `done --if-owner`, so
  the owner check and the write are one step under the claims lock and another
  owner's claim is never replaced or marked done, even one made a moment before.
  Exit 3 (held by someone else) is not an error for them. `niceday-hook` with
  `--worktree` only claims linked worktrees (a claim covers everything under its
  path), and always refuses `/`, `$HOME` and above, and main checkouts.
- **Datadog:** Studio says it works with Claude Code and Codex, so our plugin may work
  inside it. That is untested. Sending fleet metrics to Datadog is a separate and more
  certain way to reach its customers.

## Order

1. Claims and the MCP server (built)
2. Claude Code plugin (built)
3. Herdr plugin (built; run it in a real Herdr and confirm event fields)
4. Claude app view with the receipt
5. Kiro; Rex (built; confirm in a real Rex)
6. Datadog metrics, once a team asks for them

## Testing

- Claims: expiry, renewal, and `done` on a worktree with uncommitted work
- MCP: a scripted client that tries to tow a `review` item and a path outside the
  configured folders, both of which must be refused
- Adapters: run against fixture repos only. `integrations/test/run.sh` does this
  for the shell and Lua glue, with stand-ins for `herdr` and the rex API

## To verify before building

- Does `SessionEnd` fire for `claude -p` runs? Factories depend on it.
- Can a local stdio server supply an MCP App view in Claude Code or Claude Desktop?
- Which Herdr events exist besides `worktree.created`? (Answered: see the Herdr
  note. Still open: the field names in their `worktree` records.)
- What does Rex's terminal `pwd` method return, and what is in a
  `terminal.program_status_changed` `record`?
- Can one plugin package serve both Claude Code and Kiro?

## Sources

- https://code.claude.com/docs/en/hooks
- https://claude.com/docs/connectors/building/submission.md
- https://modelcontextprotocol.io/extensions/apps/overview.md
- https://herdr.dev/llms.txt
- https://kiro.dev/docs/crew/ and https://kiro.dev/docs/powers/create/
- https://www.superlogical.com/rex/docs/ (customize/actions, automate/lua-events,
  build/program-status, reference/lua, reference/events)
- Herdr v0.9.5 docs: https://github.com/herdrdev/herdr/tree/v0.9.5/docs/next/website/src/content/docs
- https://zellij.dev/documentation/keybindings-possible-actions.html
- https://studio.datadoghq.com/download
