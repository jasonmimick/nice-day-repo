# Design: Nice Day Repo

## Problem

Coding agents create git worktrees, branches, temp folders and scratch files, and
often exit without removing them. One developer loses some disk space. A software
factory running 100-1,000 agents fills disks, slows down git, and leaves nobody sure
which leftovers still matter.

The difficult part is not deleting files. It is knowing that a file is abandoned, and
recovering when that judgement is wrong.

## Options

1. **Cron job with `rm -rf` and `git worktree prune`.** Simple. It cannot tell
   abandoned work from unfinished work, and there is no undo.
2. **Central service that inspects and deletes over SSH or an API.** One place to
   manage, but it needs broad credentials on every host, and a compromise of the
   service is a compromise of every host.
3. **A small program on each host that decides locally, plus a central service for
   policy and reporting.** Each host does its own work, so the service stays light.

**Chosen: 3.** The tradeoff is a binary to install on every host.

## Lifecycle

| Step | Effect | Reversible |
|---|---|---|
| scan | Read-only classification | - |
| tow | Moves the item into the impound lot | yes, `release` |
| crush | Deletes lot entries past the holding period | no |

Disk space is freed at crush, not at tow.

## Verdicts

- **tow**: idle, and nothing would be lost that is not in git or easily regenerated
- **review**: idle, but a person should look. Never towed automatically.
- **keep**: in use or recent

| Kind | Towed when | Sent to review when |
|---|---|---|
| worktree | idle and clean; its branch stays in the repo | uncommitted changes, files marked assume-unchanged or skip-worktree, rebase or merge in progress, commits on no branch, ignored files that are not known build output (such as `.env`) |
| ghost (registered worktree whose folder is gone) | past the idle time, the folder is missing, and `git worktree prune --dry-run` agrees | its commits are on no branch; the folder still exists without `.git`; any `.git` file under the scan folders, the repo or the agent homes points to the registration (a moved worktree); or that search could not read everything |
| branch | matches an agent pattern, merged into the default branch, idle | never; unmerged branches are kept |
| temp | matches an agent temp pattern, idle, owned by this user | contains a git checkout or a socket |
| junk | untracked, not ignored, matches a junk pattern, idle; no `.niceday-keep` in its folder, above it, or at the repo root; no process working in its folder | a folder on the way to the repo root can't be checked for `.niceday-keep` |

A registered worktree folder whose `.git` file does not point back to its registration
(or that was replaced by a clone) is sent to review.

Always kept: main checkouts, locked worktrees, anything containing a `.niceday-keep`
file, and anything that is the working directory of a running process. Each item is
checked again immediately before it is moved.

Every local tow, release and crush (CLI, MCP or node) appends one JSON line to
`~/.niceday/audit.jsonl` with a single `O_APPEND` write; a failed write prints a
warning and never fails the action.

## Where items come from

- **Roots**: repos found under the scan folders, with their linked worktrees (wherever
  those live, including Claude Code's `<repo>/.claude/worktrees/<name>`), branches and
  junk.
- **Temp globs**: agent temp folders such as `/tmp/claude-<uid>/...`.
- **Agent homes** (`agent_homes`; only with `scan --agents` or `scan_agent_homes: true`):
  folders where agents keep worktrees outside the roots: `~/.claude/worktrees`,
  `~/.claude-worktrees`, `~/.cursor/worktrees`, `$CODEX_HOME/worktrees` (default
  `~/.codex/worktrees`). A folder there whose `.git` is a file is resolved to its owning
  repo and judged by the worktree rules above. A `.git` folder (a main checkout) and the
  home itself are never items. If the `.git` file points to a missing repo, is unreadable,
  or the repo registers the worktree at another path (a copy, or a folder moved without
  `git worktree repair`), the verdict is review, and so is the registered worktree or
  ghost that the folder points to: towing that registration would cut the folder off
  from git.
  Off by default because these worktrees belong to repos the user did not name as roots.

A worktree found both ways is listed once. Each item has an `agent` field
(`claude-code`, `cursor`, `codex` or empty) inferred from its path or branch name; it
is informational and never changes a verdict.

## Fleet

Each node fetches policy, scans, optionally tows, and posts a summary.

- The server can set only the mode, idle times and holding period. Scan roots and
  file patterns are local to the node, so a compromised server cannot point nodes at
  other paths.
- A node tows on the server's instruction only if it was started with `--allow-tow`.
- Nodes enforce a minimum idle time of 1 hour and a minimum holding period of 1 day.
- If the server is unreachable, the node only observes.
- Nodes add random delay to their interval so they do not all report at once.

### Credentials

- The admin token is `NICEDAY_TOKEN` on the server. It can do everything: read and
  change policy, read all reports, view the dashboard, and report for any node. A
  fleet that gives every node the admin token, as before per-node tokens existed,
  still works.
- `niceday token add <node> [--dir data]` creates a node token and prints it once.
  `token list` shows which nodes have one; `token revoke <node>` removes it. Running
  `add` again for a node replaces its token. The file is `tokens.json` in the server's
  data folder and holds only SHA-256 hashes. The server checks its content on each
  node request and reloads it when it changes, so revocation needs no restart. If the
  file cannot be read or parsed, every node token is rejected until it is fixed.
- A node token can only read policy, read its own node's directives (pause flag and
  decisions) and post a report. The server takes the node name
  from the token; a report that names another node is rejected. A stolen node token
  can therefore misreport one node, but cannot change policy, read other nodes'
  reports, or speak for other nodes.
- Tokens are compared as SHA-256 hashes in constant time. A node token has the form
  `ndt_<id>_<secret>`; the id selects the record, the secret is what is checked.
- `audit.jsonl` records who acted (`"by"`: the node name, `"admin"` or
  `"approver:<name>"`) for every tow and crush, policy change, token added or revoked,
  and approve, deny, pause and resume.
- `serve --tls-cert --tls-key` serves HTTPS (TLS 1.2 or later). `node --ca-cert`
  trusts only the CAs in the given file, for a private CA. Serving plain HTTP on a
  non-loopback address prints a warning but is allowed, because a proxy may
  terminate TLS. A node pointed at a non-loopback `http://` URL also warns.
- A report may only carry `tow` and `crush` actions; anything else is rejected with
  400, so report input cannot pose as a policy or token line in the audit log.
- Report bodies are limited to 4 MiB (larger ones get 413) and at most 500 items are
  kept. The HTTP server has header, read, write and idle timeouts.

## Headless mode and remote control

`niceday daemon [folders...] [--agents] [--every 1h] [--server URL]` runs unattended
on a dev machine, CI runner or agent box. It works with no server. Unlike `scan`, it
does not default to the current folder: with no folder named and no `roots` in the
config, it prints its usage and exits 2.

### What it may do on its own

| Setting | Tows | Crushes |
|---|---|---|
| default | only approved proposals | never; with `--crush`, entries past `lot_days` (not while paused) |
| `--auto-tow` (no server) | every tow verdict, like `tow --yes` | entries past `lot_days` |
| `--server` with policy `tow` and `--allow-tow` | every tow verdict, like `node` | entries past `lot_days` |
| paused (locally or by the server) | nothing | nothing |

### Proposals and approvals

Options considered for remote control:

1. **Server sends tow commands with paths.** Simple, but breaks the rule that the
   server cannot point a node at paths.
2. **Server sends "tow everything now".** No paths, but it is auto-tow by another
   name and lets a server holder decide for every item at once.
3. **The node proposes; the server answers with IDs.** Chosen. The node stays the
   only place that knows what an ID means.

Each cycle the daemon scans and, for each tow item without one, creates a proposal:
a random ID (`p_` and 32 hex characters), the item, and an expiry (default 24 h,
`--proposal-ttl`, 10 min to 7 days). Proposals are kept in
`~/.niceday/proposals.json`; a pending proposal whose item is no longer a tow
candidate is withdrawn. A denied item is not proposed again until the denial would
have expired.

An approval can come from `niceday ctl approve <id>` or, in fleet mode, from the
dashboard. In both cases `daemon.decide` is the only code that turns it into a tow,
and it tows only if:

1. the ID names a proposal in the local store (the server's message is used for
   nothing but the ID and the word approve or deny);
2. the proposal is still pending, so each ID works once (replays do nothing);
3. it has not expired by the node's clock;
4. a fresh scan of the node's own folders has the same item (kind, path, repo,
   registration, branch and commit) with verdict tow;
5. `Lot.Tow`'s recheck agrees.

Every decision on a known pending proposal is written to the local audit log
(`approve` or `deny`, with `proposal` and `by`), and the server writes its own line
when a person decides. An approval that does not tow is recorded with the reason.

### Fleet protocol

- `POST /v1/report` gains `proposals` (ID, kind, display path, size, last use,
  reason, expiry), `paused`, `paused_by` and `daemon`. Malformed IDs are dropped;
  at most 200 proposals are kept per node.
- `POST /v1/nodes/{node}/proposals/{id}` with `{"decision":"approve"|"deny"}`
  (admin or approver token, JSON only). The server accepts it only for a proposal
  the node reported as pending and not yet decided.
- `POST /v1/nodes/{node}/pause` with `{"paused":true|false}` (admin only).
- `GET /v1/directives` (node token; admin token with `?node=`) returns
  `{"paused":bool,"decisions":[{"id","decision","by","time"}]}` for that node only.
  A decision is dropped once the node stops reporting the proposal as pending.
- State is in `control.json` in the server's data folder.
- If the server can't be reached the node observes and keeps the last pause flag it
  saw. A local pause (`ctl pause`) and a server pause are separate; either stops
  tows, and each is cleared only by its own side.

### Approver tokens

`niceday token add <name> --role approver` creates a token for a person. It can view
the dashboard and `/v1/nodes` and approve or deny proposals. It cannot read policy,
change policy, pause, report or fetch directives. Approver and node tokens share one
namespace of names. Adding a token rotates one of the same role with that name; a
name held by a token of the other role is refused unless `--replace` is given.

### Local control

The daemon serves HTTP with JSON on the unix socket `~/.niceday/niceday.sock`:
`GET /v1/status`, `GET /v1/proposals[?all=1]`, `POST /v1/approve|deny|release` with
`{"id"}`, `POST /v1/pause|resume|scan`. Requests may add `"by"` (an agent name) for
the audit log. `niceday ctl` is the client. Access control is the file system: the
socket's folder must belong to the user with mode 0700 (the daemon refuses to start
otherwise) and the socket is 0600. A symlink or other file at the socket path is
refused; a stale socket is removed with `remove(2)`, which does not follow links.
On Linux the listener also drops connections whose peer user ID (`SO_PEERCRED`) is
neither the user's nor root's. One daemon per user: it holds an flock on
`~/.niceday/daemon.lock` (opened with `O_NOFOLLOW`) for its lifetime, including
`--once`. Log lines have control characters escaped, so a file name or a
server-sent string can't forge a line.

### Service install

`niceday daemon install [folders...] [flags]` writes a launchd agent
(`~/Library/LaunchAgents/io.github.jasonmimick.niceday.plist`) or a systemd user unit
(`~/.config/systemd/user/niceday.service`) that runs the same command with absolute
paths, and prints the commands to start and stop it. It never runs them and never
needs root. With `--server`, the token from `NICEDAY_TOKEN` goes to
`~/.niceday/token` (0600) and the unit gets `--token-file`. `daemon uninstall`
removes the file. The daemon logs to `~/.niceday/daemon.log`, rotated to
`daemon.log.1` at 10 MB; pause state is in `~/.niceday/daemon.json` and survives a
restart (an unreadable state file starts the daemon paused).

### Dashboard

"Waiting for approval" lists proposals as cards that fit a 375 px phone screen, with
Approve and Deny buttons for admin and approver tokens; the nodes table has Pause and
Resume for daemon nodes (admin only). The buttons use `/dashboard.js`, which sends
JSON with `fetch`. The page's CSP allows scripts only from the server itself, and
JSON bodies cannot be sent by a cross-site form.

## Testing

Tests use real git repositories in temp folders: one for each verdict, a tow and
release round trip, and 1,000 nodes reporting to one server. The daemon's schedule
runs on a fake clock; a hostile test server sends forged, replayed, late and
denied-then-approved decisions and decisions for items that now need review, and
none of them tows.

## Production limits

- One server process, with state in JSON files. High availability needs Postgres.
- One admin token, shared by everyone who administers the fleet. Approver tokens
  give people read and approve rights; SSO and multiple admin identities are not
  built.
- Node tokens never expire; they last until revoked or replaced.
- Node tokens are managed with the CLI on the server's host, not over the API.
  Two `token` commands run at the same moment can lose one of the changes.
- No client certificates (mutual TLS) and no automatic certificate renewal; restart
  the server after replacing the certificate.
- No rate limiting. A holder of a valid token can send reports as fast as it likes.
- Squash-merged branches are not detected as merged, so they are kept.
- Remote branches and pull requests are not cleaned up.
- A worktree moved outside the scan folders, the repo and the agent homes is not
  found, so its ghost registration can be towed (the folder itself is untouched).
- A copy of a live worktree outside the agent homes is not detected; towing the
  original cuts the copy off from git.
- "In use" means a process's working directory; open files are not checked.
- On macOS the control socket relies on file permissions; it does not check the
  peer's credentials (no `LOCAL_PEERCRED` in the standard library). Root can always
  connect.
- Proposal expiry uses the node's wall clock; setting it back extends proposals.
- A daemon in approval mode crushes only with `--crush` (entries past the holding
  period, never while paused). Without it, run `niceday crush --yes` to free the
  space.
- macOS and Linux only.

## Open questions

- Should remote branch cleanup be a GitHub App?
- Claims (`claim`, `done`) let agents register ownership, so abandonment can be known
  instead of inferred. How many harnesses adopt them decides whether idle time can
  matter less.
