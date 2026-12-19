<p align="center"><img src="docs/logo.svg" alt="" width="96"></p>
<h1 align="center">Nice Day Repo</h1>
<p align="center"><strong>curl brings it in. niceday takes it out.</strong><br>
<em>"They took my worktree!?"</em> Yes. You weren't using it. Have a nice day.</p>

Coding agents leave things behind: git worktrees, merged branches, temp folders,
scratch files. `niceday` is the free, standard cleanup tool that agents call
themselves (MCP, plugin, claim/done hooks) and that people run too.

Nothing is deleted on the spot. Abandoned items are **towed** to an impound lot,
where you can **release** them. After 7 days they can be **crushed**. Cleanup you
can undo, across every agent.

```console
$ niceday scan --agents ~/c
VERDICT  KIND      AGENT   SIZE    ITEM
tow      worktree  claude  1.4 GB  ~/c/app-ag-12
tow      ghost     codex   0 B     /tmp/ag/pr-296
review   worktree  -       1.4 GB  ~/c/app-ag-7
review   worktree  cursor  11 MB   ~/c/app-ag-9

2 to tow (1.4 GB), 2 to review (1.4 GB), 9 kept.
```

(Example output, trimmed to fit a phone. The real table also shows LAST USED and
a REASON for each item, such as "5 uncommitted changes".)

## Get started

Paste this into Claude Code, Codex, Cursor, or any AI tool that can run commands:

```text
Help me clean up what my AI coding agents left behind, using Nice Day Repo:
https://github.com/jasonmimick/nice-day-repo

1. Read its README. If niceday isn't installed, install it with:
   curl -fsSL https://raw.githubusercontent.com/jasonmimick/nice-day-repo/main/install.sh | sh
   If it says the folder is not on my PATH, use the full path it prints.
2. Ask me which folder my code is in, then run: niceday scan <folder> --agents
   This is read-only. --agents also looks where Claude Code, Cursor and Codex
   keep their own worktrees.
3. Tell me in plain words what you found, how much space it uses, and anything
   marked "review" that might be unsaved work.
4. Ask me before towing. If I say yes, run: niceday tow <folder> --agents --yes
   Then show me how to undo it with: niceday release <id>

Never run niceday crush, and never delete anything yourself.
```

Nothing moves until you say yes, and anything towed can be put back.

Or install it yourself. It runs on macOS or Linux and needs git:

```sh
curl -fsSL https://raw.githubusercontent.com/jasonmimick/nice-day-repo/main/install.sh | sh
```

It installs one file, to `~/.local/bin`, after checking its checksum. To remove it,
delete that file and, once your lot is empty, `~/.niceday`. With Go:
`go install github.com/jasonmimick/nice-day-repo/cmd/niceday@latest`

## Let your agent call it

**MCP.** `niceday mcp` is a local stdio server with `scan`, `lot`, `claim`, `done`,
`tow` and `release`. It has no crush tool, refuses to tow anything marked review,
and only touches the folders it was started with.

```sh
claude mcp add niceday -- niceday mcp ~/code
```

Other clients: `{"mcpServers": {"niceday": {"command": "niceday", "args": ["mcp", "/home/me/code"]}}}`

**Claude Code plugin.** Adds the MCP server and a `/niceday` skill, claims the
session's folder when it starts and marks it done when it ends:

```text
/plugin marketplace add jasonmimick/nice-day-repo
/plugin install niceday@nice-day-repo
```

**Hooks.** Any harness can tell niceday when work starts and ends:

```sh
niceday claim "$WT" --by my-harness  # start: kept while claimed
niceday done "$WT"                   # end: towable after 1h idle
```

A claim lasts 24 hours (`--ttl`; claim again to renew). `done` skips no safety
check. Both write one small file, so they fit in short hook time limits. When
other tools or people may claim the same paths, add `--if-free` to `claim` and
`--if-owner` (with `--by`) to `done`: niceday then never replaces or marks done
someone else's claim, and exits 3 instead.

## Use

```sh
niceday scan ~/code       # read-only
niceday tow ~/code --yes  # move abandoned items to the lot
niceday lot               # see what is there
niceday release <id>      # put one back
niceday crush --yes       # delete items held 7+ days
niceday claims            # list claims
```

Add `--agents` to `scan` and `tow` to also look where Claude Code, Cursor and Codex
keep worktrees. Both also check agent temp folders such as
`/tmp/claude-<uid>/<project>/<session>`, whichever folder you name.

Without `--yes`, `tow` and `crush` only show what they would do. Disk space is freed
when items are crushed, not when they are towed.

## What it won't tow

- Anything with uncommitted changes, or a rebase, merge or bisect in progress
- Commits that are on no branch
- Worktrees with files hidden from `git status` (assume-unchanged, skip-worktree)
- Worktrees with ignored files it doesn't recognise as build output, such as `.env`
- Anything used recently, or that a running process has as its working directory
- Anything claimed by an agent, including folders with a claimed path inside
- Locked worktrees, and anything containing a `.niceday-keep` file
- Moved or copied worktrees that `--agents` finds in agent folders (sent to review)
- Branches that aren't merged, or whose names don't look like an agent made them
- Your main checkout

If running processes or the claims can't be read, nothing is towed. Every item is
checked again just before it moves. The full model is in [docs/SAFETY.md](docs/SAFETY.md).

## Run it unattended

```sh
niceday daemon ~/code      # scans hourly, only proposes
niceday ctl proposals      # what it wants to tow
niceday ctl approve <id>   # tow one, checked again first
niceday ctl pause          # observe only
```

The daemon tows only what you approve, unless started with `--auto-tow` (or with
`--server`, `--allow-tow` and a fleet policy of tow). It crushes only in those
modes or with `--crush`, and never while paused. `niceday daemon install ~/code`
writes a launchd agent or systemd user unit and prints how to start it; it never
starts it. Logs go to `~/.niceday/daemon.log`.

## Fleet

For many machines running agents, one server holds the policy and shows what every
node found. Each node scans and decides for itself.

```sh
# server
export NICEDAY_TOKEN=$(openssl rand -hex 24)  # admin
niceday token add build-07   # prints a node token once
niceday serve --addr 0.0.0.0:8484 \
  --tls-cert cert.pem --tls-key key.pem

# node build-07
export NICEDAY_TOKEN=<node token>
niceday node --server https://fleet.example:8484 \
  --name build-07 --allow-tow ~/code
```

Nodes only observe until an admin turns towing on. This is also the off switch:

```sh
curl -X PUT https://fleet.example:8484/v1/policy \
  -H "Authorization: Bearer $NICEDAY_TOKEN" \
  -H 'Content-Type: application/json' -d '{"mode":"tow"}'
```

- A node tows only if the policy says so **and** it was started with `--allow-tow`.
- A node token can only read policy and report for its own node.
  `niceday token revoke <node>` takes effect without a restart.
- The server can't choose which folders or patterns a node looks at.
- In tow mode, nodes also crush items held past the holding period.
- Every tow, crush, policy change and token change is written to `audit.jsonl`.
- Open the server URL in a browser and sign in with any username and the admin
  token as the password. Use `node --ca-cert` for a private CA.
- A daemon started with `--server` reports its proposals; a person with an
  approver token (`niceday token add <name> --role approver`) approves or denies
  them on the dashboard. The server sends only proposal IDs, never paths.

It is early software: one server process with JSON state. Start in observe mode.

## Configure

Optional, in `~/.niceday/config.json`. Anything left out keeps its default.

```json
{
  "roots": ["/home/me/code"],
  "policy": { "worktree_idle_hours": 72, "temp_idle_hours": 24, "lot_days": 7 },
  "branch_patterns": ["agent/*", "claude/*", "codex/*"],
  "scan_agent_homes": true
}
```

## Docs

- [docs/SAFETY.md](docs/SAFETY.md): every check, in plain words, and the known limits
- [docs/DESIGN.md](docs/DESIGN.md): design, verdict rules, fleet credentials
- [docs/DESIGN-integrations.md](docs/DESIGN-integrations.md): claims, MCP, plugins
- [docs/COMPARISON.md](docs/COMPARISON.md): how it compares with other cleanup

## Contribute

The most useful contribution is teaching it about another agent: where it puts temp
files and worktrees, and how it names branches. Those lists are in
`cmd/niceday/policy.go` and `cmd/niceday/agents.go`. Start with [AGENTS.md](AGENTS.md).

Free and open source, Apache-2.0.
