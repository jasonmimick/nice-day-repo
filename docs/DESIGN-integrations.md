# Design: agent integrations

Status: draft for review. Nothing here is built.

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

## Core 1: claims

- `niceday claim <path> --by <agent>` records that something is in use.
- `niceday done <path>` records that its owner has finished.

| State | Effect on the verdict |
|---|---|
| claimed | always `keep`, until the claim expires (default 24 hours, renewable) |
| done | the idle time drops to 1 hour |
| no claim | today's idle rules |

`done` never skips a safety check. Uncommitted work still goes to review. Claims are
small local files, so both commands are fast enough for hooks with short time limits.

## Core 2: MCP server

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

## Adapters

| Product | What its docs offer | Our package | Confidence |
|---|---|---|---|
| Claude Code | Plugins with MCP servers, skills and hooks | Plugin: MCP server, `/niceday` skill, `SessionStart` claims, `SessionEnd` marks done | High |
| Claude app view | MCP Apps: interactive HTML shown in the chat | Scan results with checkboxes, and a shareable receipt | Medium |
| Herdr | `herdr-plugin.toml` with actions, panes and events; can run programs | Plugin: scan pane, tow action, claim on `worktree.created` | High |
| Kiro and Kiro Crew | MCP servers, skills and hooks; Crew also has apps and scheduling | MCP server and skill first; a Crew app later | Medium |
| Rex (Superlogical) | `rex` CLI, Lua actions and events, server API | Lua action that opens a scan; claims from program status events | Medium |
| Datadog Studio | Early access, with no public extension docs | None yet | Low |

Notes:

- **Claude Code:** `SessionEnd` hooks have about 1.5 seconds by default. Do not use
  the `WorktreeCreate` hook: it takes over creating the worktree, and a failure there
  would block the user. A local server is listed in the directory as part of a plugin.
- **Herdr:** use a plugin, not a mod, because mods cannot run programs. Adding the
  `herdr-plugin` GitHub topic lists it in the marketplace.
- **Rex:** its docs name no plugin system or marketplace, so this would be a config
  snippet people copy.
- **Datadog:** Studio says it works with Claude Code and Codex, so our plugin may work
  inside it. That is untested. Sending fleet metrics to Datadog is a separate and more
  certain way to reach its customers.

## Order

1. Claims and the MCP server
2. Claude Code plugin
3. Herdr plugin
4. Claude app view with the receipt
5. Kiro, then Rex
6. Datadog metrics, once a team asks for them

## Testing

- Claims: expiry, renewal, and `done` on a worktree with uncommitted work
- MCP: a scripted client that tries to tow a `review` item and a path outside the
  configured folders, both of which must be refused
- Adapters: run against fixture repos only

## To verify before building

- Does `SessionEnd` fire for `claude -p` runs? Factories depend on it.
- Can a local stdio server supply an MCP App view in Claude Code or Claude Desktop?
- Which Herdr events exist besides `worktree.created`?
- Can one plugin package serve both Claude Code and Kiro?

## Sources

- https://code.claude.com/docs/en/hooks
- https://claude.com/docs/connectors/building/submission.md
- https://modelcontextprotocol.io/extensions/apps/overview.md
- https://herdr.dev/llms.txt
- https://kiro.dev/docs/crew/ and https://kiro.dev/docs/powers/create/
- https://www.superlogical.com/rex/docs/
- https://studio.datadoghq.com/download
