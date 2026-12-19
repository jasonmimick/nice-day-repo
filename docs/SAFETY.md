# Safety model

Nice Day Repo exists to remove things, so its rules matter more than its features.
This page describes what the code does, in plain words. The design reasons are in
[DESIGN.md](DESIGN.md).

The rule behind every other rule: **when unsure, the verdict is review.** Losing work
is worse than leaving clutter.

## Steps

| Step | What it does | Undo |
|---|---|---|
| `scan` | Reads and classifies. Changes nothing. | - |
| `tow --yes` | Moves items into the impound lot (`~/.niceday/lot`) | `release <id>` |
| `release <id>` | Puts an item back where it was | tow it again |
| `crush --yes` | Deletes lot items held longer than `lot_days` (default 7) | none |

Without `--yes`, `tow` and `crush` only print what they would do. Disk space comes
back at crush, not at tow.

## Verdicts

- **tow**: idle, and nothing would be lost that is not in git or easy to rebuild.
- **review**: a person should look. Never towed, by the CLI, a fleet node or MCP.
- **keep**: in use, recent, claimed or pinned.

## What is checked

Checks run in this order; the first one that matches decides the verdict.

### Worktrees

Only linked worktrees are items. The main checkout is never one.

1. The folder can't be read: **review**.
2. Locked with `git worktree lock`: **keep**.
3. A live claim covers it (see [Claims](#claims-and-done)): **keep**.
4. Its `.git` file can't be read, or points somewhere other than this worktree's
   registration in the repo (a clone or a copy replaced it): **review**.
5. Any file under it can't be read: **review**.
6. Contains a `.niceday-keep` file: **keep**.
7. A running process has its working directory inside it: **keep**.
8. Used within `worktree_idle_hours` (default 72; 1 if marked done): **keep**. "Used"
   is the newest modification time of any file in it, and of its `HEAD`, `index` and
   reflog in the repo.
9. A rebase, merge, cherry-pick, revert or bisect is in progress: **review**.
10. Any file is marked `--assume-unchanged` or `--skip-worktree` (a lowercase tag or
    `S` in `git ls-files -v`): **review**, "has files git is told to ignore changes
    in". `git status` does not look at those files, so their edits are invisible. A
    marked file is enough; niceday does not try to tell whether it was edited. A
    sparse checkout marks every file outside its cone skip-worktree, so a sparse
    worktree is always review.
11. `git status` shows any uncommitted change or untracked file: **review**.
12. Its commit is not on any local or remote branch: **review**.
13. It has ignored files that are not known build output (`node_modules`, `target`,
    `dist`, `.venv` and others in `regenerable`), such as `.env`: **review**.
14. Otherwise: **tow**. Its branch stays in the repo.

### Ghosts (registered worktrees whose folder is gone)

A registration in `.git/worktrees/<name>` whose worktree has no `.git` file. Locked
or claimed: **keep**. Used recently: **keep**. Commit on no branch: **review**. Then
it is towed only if all of these hold; otherwise **review**:

1. The folder the registration names is missing, not only its `.git` file. A folder
   that is still there (its `.git` file deleted) may hold work.
2. The registration's `gitdir` file, read again, still names `<that folder>/.git`.
3. git agrees: `git worktree prune --dry-run -v` reports this registration's gitdir
   as pointing to a non-existent location. Nothing is pruned.
4. No folder points to the registration from elsewhere (a worktree moved by hand
   without `git worktree repair`). niceday walks the scan folders, the repo and, with
   `--agents`, the agent homes, with no depth limit and without following symlinks,
   and reads every `.git` file (a folder inside another searched folder is walked
   once; a `.git` that is not a regular file, such as a FIFO or a symlink to a
   device, names nothing and is skipped). A `.git` file that points to this registration, or
   that names a missing `.../worktrees/<name>` folder with the same name (a moved
   worktree with a relative gitdir), means review. If any folder or `.git` file in
   that walk can't be read, the search is incomplete and the verdict is review.

The walk is repeated right before the move. The tow moves only the leftover
registration.

### Agent homes (`--agents` or `scan_agent_homes`)

Folders where Claude Code, Cursor and Codex keep worktrees (`~/.claude/worktrees`,
`~/.claude-worktrees`, `~/.cursor/worktrees`, `$CODEX_HOME/worktrees`). A folder
there whose `.git` is a file is matched to its repo and judged by the worktree rules.
It goes to **review** if its `.git` file can't be read, points to a missing repo, or
points to a registration that the repo records at another path (the folder was moved
or copied without `git worktree repair`). In that last case the registered worktree or
ghost it points to also goes to review: towing it would cut the folder off from git.
A folder with a `.git` folder (a main checkout) is never an item.

### Branches

Towed only if all of these hold: the name matches an agent pattern (`agent/*`,
`claude/*`, `codex/*`, `cursor/*` and others in `branch_patterns`), it is merged into
the default branch, it is not the default branch, no worktree has it checked out, and
it has not changed within `branch_idle_hours` (default 168). A matching branch that
changed recently is **keep**; any other branch is not listed at all. The tow deletes the ref with git's old-value check, so it fails if the
branch moved. Release re-creates it at the same commit.

### Temp folders

Folders matching `temp_globs` (such as `/tmp/claude-<uid>/<project>/<session>`).
A symlink, or owned by another user: **keep**. Claimed: **keep**. Unreadable files:
**review**. `.niceday-keep` file or a running process inside: **keep**. Used within
`temp_idle_hours` (default 24): **keep**. Contains a git checkout or a socket:
**review**. Otherwise **tow**.

### Scratch files

Untracked, not ignored, regular files matching `junk_patterns` (`*.orig`, `*.rej`,
`*.bak`, `*.tmp`, `nohup.out`, `scratch_*`, `scratch-*`), in a repo's main checkout.

1. Claimed: **keep**.
2. A `.niceday-keep` file in the file's folder, any folder above it, or the repo
   root: **keep**. If one of those folders can't be checked: **review**.
3. A running process has its working directory in the file's folder or below it:
   **keep**. A process in a folder above it (such as the repo root) does not count.
4. Modified within `junk_idle_hours` (default 72): **keep**.
5. Otherwise **tow**.

## Right before each move

A scan can be minutes old. Before moving each item, `tow`:

1. Refuses everything if running processes could not be listed.
2. Reads the claims again, so a claim made after the scan still stops the tow.
3. Classifies the item again from scratch with the rules above.
4. Refuses everything if the claims could not be read.
5. Moves the item only if the fresh verdict is still tow. An item that changed or
   disappeared becomes keep.

Only one niceday process may use the lot at a time (a file lock). The lot record is
written before anything moves, so an interrupted tow can still be released. A
worktree is moved together with its `.git/worktrees/<name>` registration; if the
second move fails, the first is undone.

## Claims and done

- `niceday claim <path> --by <agent> [--ttl 24h]`: the path and everything under it
  are **keep** until the claim expires. A claim on something inside an item also keeps
  the item, since towing would move the claimed part. The TTL is at most 30 days;
  claim again to renew. Use a `.niceday-keep` file to keep something for good.
- `niceday done <path>`: the idle time for that path and everything under it drops
  to 1 hour. It never skips
  any other check: uncommitted work still goes to review. If the item is used after
  the done record, the record no longer applies. Done records lapse after 7 days.
- `claim` after `done` makes the path claimed again.
- Plain `claim` replaces any claim and plain `done` marks any claim done. Tools that
  share paths use the conditional forms, where the owner check and the write happen
  together under the claims lock, so a claim made in between can never be replaced:
  - `niceday claim <path> --by X --if-free` claims only if no other owner holds a
    live claim (an expired claim, a done record or X's own claim are fine).
  - `niceday done <path> --by X --if-owner` marks done only if X holds the live
    claim.

  A refusal changes nothing, prints `held by <owner>` (or `no live claim by X`) on
  stderr and exits 3; other errors exit 1. An unreadable claim record, or one that does not name
  the path, is an error, never "free". The claims lock (`~/.niceday/claims/.lock`) is
  opened without following symlinks and must be a regular file. The MCP `claim` and `done` tools take the same checks as `if_free`
  and `if_owner`. The Claude Code plugin hooks and `niceday-hook` always use them.
- Claims cover worktrees, ghosts, temp folders and scratch files. Branches are not
  paths and are not covered.
- Claims are files in `~/.niceday/claims`. **If any claim can't be read, nothing is
  towed**: the unreadable one might be the claim that protects an item. Unreadable
  files are never cleaned up automatically, so the error stays visible.

## Impound lot and release

Each lot entry is a folder under `~/.niceday/lot` named `MMDD-HHMM-<random>`, with an
`entry.json` record. `niceday lot` lists them. `niceday release <id>` puts the item
back, and refuses if something now exists at the original path or registration name.
If the lot is on another filesystem, a move is a copy followed by deleting the
original; this is the only place outside crush that deletes, and only after the copy
succeeded.

## Crush

Crush deletes only lot entries older than the holding period (`lot_days`, default 7,
minimum 1). On your machine it runs only when you type `niceday crush --yes`. A fleet
node crushes only in tow mode, and only if started with `--allow-tow`. A daemon
crushes in auto-tow mode, or in approve mode only if started with `--crush`, and
never while paused.

## MCP

`niceday mcp [folder...]`:

- has no crush tool, so an agent can never delete permanently through it;
- fixes its folders at start; every path argument must be absolute and inside them;
- only returns, tows and releases items from those folders (temp folders elsewhere,
  such as `/tmp/claude-*`, are left to the CLI);
- refuses to tow an item whose verdict is review, and rescans and rechecks every item
  it tows.

## Daemon and approvals

`niceday daemon` runs on a schedule with no person watching. Unless it was started
with `--auto-tow` (no server) or, with a server, the policy says tow and it was
started with `--allow-tow`, it **tows only what someone approved**, and it crushes
nothing unless it was also started with `--crush` (then only lot entries past the
holding period, and never while paused).

- It proposes only items whose verdict is tow. **Review items are never proposed,
  so they can't be approved.**
- A proposal is a random ID (`p_` plus 128 random bits) for an item the daemon found
  itself. The item is stored on the machine, in `~/.niceday/proposals.json`; only the
  ID, a display path, the size and the reason are reported.
- An approval (`niceday ctl approve <id>`, or the dashboard) tows only if **all** of
  these hold, checked by the daemon:
  1. the ID is one this daemon created (a made-up, path-shaped or other node's ID
     does nothing);
  2. the proposal is still pending (an ID works once; approving it again, after a
     deny, or after it was withdrawn does nothing);
  3. it has not expired (24 h by default) by the machine's clock;
  4. a fresh scan finds the same item (kind, path, repo, registration, branch,
     commit) with verdict tow;
  5. the check right before the move (above) still says tow.
- The server's reply holds only proposal IDs, the words approve or deny, who
  decided, and a pause flag. Nothing else in it is used. **The server still can
  never send a path or pattern.**
- **Paused** (by `niceday ctl pause` or by the server) means observe only: scan,
  propose and report, but no tow, no approval and no crush. If the server can't be
  reached, the last pause flag it sent stays in force. A local pause can only be
  lifted locally.
- `ctl` talks to `~/.niceday/niceday.sock`. The daemon refuses to start unless that
  folder belongs to you and is closed to others (0700); the socket is 0600. It
  refuses a symlink or any other non-socket file at the socket path, and removes a
  stale socket without following links. On Linux each connection's peer user ID is
  checked (`SO_PEERCRED`); only you and root get in. Only one daemon runs per user
  (`~/.niceday/daemon.lock`).
- Every decision on a pending proposal, and every pause and resume, goes in the
  local audit log with `proposal` and `by`. The server logs each approve, deny,
  pause and resume with who did it, and each approved tow with its proposal ID.
- `daemon install` writes a user-level launchd or systemd file and prints how to
  start it. It never runs anything as root and never starts the service itself.

## Fleet

- The server can set only the mode, idle times and holding period. Roots and patterns
  are local to each node, so **the server can never send paths or patterns**, and a
  compromised server can't point nodes at other folders.
- Nodes clamp policy to a minimum idle time of 1 hour and a minimum holding period of
  1 day, and only observe if the server is unreachable.
- A node tows only if the policy says tow **and** it was started with `--allow-tow`.
- The admin token (`NICEDAY_TOKEN` on the server) can do everything. A node token
  (`niceday token add <node>`) can only read policy, read its own node's directives
  and report for its own node. Node and approver tokens share one set of names;
  `token add` refuses a name held by a token of the other role unless given
  `--replace`. An approver token (`--role approver`) can only view
  the dashboard and approve or deny proposals.
  Tokens are stored as SHA-256 hashes; revocation needs no restart.
- `serve --tls-cert --tls-key` serves HTTPS; `node --ca-cert` trusts a private CA.
  Plain HTTP on a non-loopback address prints a warning.

## Audit log

The fleet server appends to `audit.jsonl` in its data folder: every tow and crush
reported by a node, every policy change, every token added or revoked, and every
approve, deny, pause and resume, each with who acted (`"by"`: the node name,
`"admin"` or `"approver:<name>"`).

Every machine also keeps a local log, `~/.niceday/audit.jsonl`: one JSON line for
each successful tow, release and crush done there, whether by the CLI, MCP or a fleet
node. Each line has `time`, `action`, `kind`, `path` (the branch name for a branch),
`repo`, `lot_id` and `reason`. A tow or crush that failed part way, leaving
something moved, is recorded with a reason starting `incomplete:`. Each line is
written with one `O_APPEND` write, so lines from two processes never mix. If the log
can't be written, the action still happens and niceday prints a warning on stderr.

## Other protections

- git runs with optional locks off (so a scan doesn't touch the index), hooks and
  fsmonitor off (so a repo's config can't start programs), inherited `GIT_*`
  variables removed, and `LC_ALL=C` with `LANGUAGE` cleared, so a translated git
  can't change the output niceday parses.
- Policy values are clamped to safe ranges whatever their source, including the local
  config file.

## Known limits

- **Squash-merged branches are not detected as merged,** so they are kept.
- **Only working directories are checked for "in use".** A process with an open file
  in a worktree but its working directory elsewhere is not seen, though recent writes
  still count as use. Without root, usually only your own processes are visible.
- **Moved worktrees are found only where niceday looks.** A worktree folder moved
  outside the scan folders, the repo and the agent homes (or reached only through a
  symlink) without `git worktree repair` is not found, so its ghost can be towed.
  The tow moves only the registration; the folder is untouched, and releasing the
  ghost and running `git worktree repair` reconnects it.
- **Copies of live worktrees are found only in agent homes.** A copy of a worktree
  folder elsewhere under the scan folders shares the original's registration; towing
  the original cuts the copy off from git (its files are untouched).
- **An unreadable folder anywhere under the scan folders stops every ghost from
  being towed**, since a moved worktree could be inside it. Ghosts then stay review.
- **Ghost towing depends on git's wording.** If a git version changes the
  `git worktree prune -v` message, ghosts go to review instead of tow.
- **The moved-worktree search can be slow.** It walks the scan folders with no depth
  limit, crosses mount points, and is repeated right before each ghost is towed. A
  scan of a large home folder with many ghosts pays for one walk per ghost at tow.
- Remote branches and pull requests are not cleaned up.
- Branches are not covered by claims.
- A shell whose working directory is a scratch file's folder keeps that file, even
  the shell running niceday.
- Fleet: one server process with JSON state; one shared admin token (no SSO); node tokens never expire; no mutual TLS or certificate renewal;
  no rate limiting; two `token` commands run at the same moment can lose a change.
- **On macOS the control socket trusts file permissions** (its private folder), not
  the peer's credentials: reading them needs `LOCAL_PEERCRED`, which the Go standard
  library does not expose. Root can always connect, on every system.
- **Proposal expiry uses the machine's clock.** Setting the clock back makes
  proposals last longer.
- macOS and Linux only.
