<p align="center"><img src="docs/they-took-my-car.png" alt="A Nice Day Repo sign with the subtitle: They took my car!?" width="388"></p>
<h1 align="center">Nice Day Repo</h1>
<p align="center"><em>"They took my worktree!?"</em><br>Yes. You weren't using it. Have a nice day.<br><sub>Where the name comes from: a frame from the Netflix film <em>Ray Gunn</em>.</sub></p>

Coding agents leave things behind: git worktrees, merged branches, temp folders,
scratch files. Nice Day Repo repossesses them.

It doesn't delete anything on the spot. Abandoned items are **towed** to an impound
lot, where you can **release** them. After 7 days they can be **crushed**.

```console
$ niceday scan ~/code
VERDICT  KIND      SIZE    LAST USED    ITEM                   REASON
tow      worktree  1.4 GB  16 days ago  ~/code/app-agent-12    idle and clean; branch agent/12 stays in the repo
tow      ghost     0 B     31 days ago  /tmp/agent/pr-296      folder is gone; only the git registration is left
review   worktree  1.4 GB  15 days ago  ~/code/app-agent-7     commits are on no branch
review   worktree  11 MB   22 days ago  ~/code/app-agent-9     5 uncommitted changes

2 to tow (1.4 GB), 2 to review (1.4 GB), 9 kept.
```

(Example output.)

## Get started

Paste this into Claude Code, Codex, Cursor, or any AI tool that can run commands:

```text
Help me clean up what my AI coding agents left behind, using Nice Day Repo:
https://github.com/jasonmimick/nice-day-repo

1. Read its README. If niceday isn't installed, install it with:
   curl -fsSL https://raw.githubusercontent.com/jasonmimick/nice-day-repo/main/install.sh | sh
   If it says the folder is not on my PATH, use the full path it prints.
2. Ask me which folder my code is in, then run: niceday scan <folder>
   This is read-only.
3. Tell me in plain words what you found, how much space it uses, and anything
   marked "review" that might be unsaved work.
4. Ask me before towing. If I say yes, run: niceday tow <folder> --yes
   Then show me how to undo it with: niceday release <id>

Never run niceday crush, and never delete anything yourself.
```

Nothing moves until you say yes, and anything towed can be put back.

## Install it yourself

On macOS or Linux, with git:

```sh
curl -fsSL https://raw.githubusercontent.com/jasonmimick/nice-day-repo/main/install.sh | sh
```

It installs one file, to `~/.local/bin`, after checking its checksum. There is nothing
else to install. To remove it, delete that file and, once your lot is empty, `~/.niceday`.
With Go, you can build it yourself:
`go install github.com/jasonmimick/nice-day-repo/cmd/niceday@latest`

## Use

```sh
niceday scan ~/code          # read-only
niceday tow ~/code --yes     # move abandoned items to the lot
niceday lot                  # see what is there
niceday release <id>         # put one back
niceday crush --yes          # permanently delete items held past 7 days
```

Disk space is freed when items are crushed, not when they are towed.

## Keep an agent machine from filling up

On a build server or CI runner, run it from cron. Towing happens every hour. Items are
held for 7 days, unless the disk passes the limit:

```sh
0 * * * *  niceday tow --yes /srv/agents && niceday crush --yes --disk-limit 75
```

While the disk is more than 75% full, `crush` also deletes held items early, oldest
first, and stops as soon as the disk is back under the limit. It never deletes an item
held for less than 1 day, so a release is always possible for at least that long.
Without `--yes` it shows what it would delete.

## What it won't tow

- Anything with uncommitted changes
- Commits that are on no branch
- Worktrees with ignored files it doesn't recognise as build output, such as `.env`
- Anything used recently, or that a running process has as its working directory
- Locked worktrees, and anything containing a `.niceday-keep` file
- Branches that aren't merged, or whose names don't look like an agent made them
- Your main checkout

Every item is checked again just before it moves. The full rules are in
[docs/DESIGN.md](docs/DESIGN.md).

## Run it across a fleet

For many machines running agents, one server holds the policy and shows what every
node has found. Each node makes its own decisions.

```sh
export NICEDAY_TOKEN=$(openssl rand -hex 24)   # same value on the server and nodes

niceday serve --addr 127.0.0.1:8484
niceday node --server http://127.0.0.1:8484 --allow-tow --disk-limit 75 ~/code
```

Open the server URL and sign in with any username and the token as the password.

Nodes only observe until you turn towing on. This is also the off switch:

```sh
curl -X PUT http://127.0.0.1:8484/v1/policy -H "Authorization: Bearer $NICEDAY_TOKEN" \
  -H 'Content-Type: application/json' -d '{"mode":"tow"}'
```

- A node tows only if the policy says so **and** it was started with `--allow-tow`.
- The server can't choose which folders or patterns a node looks at.
- In tow mode, nodes also crush items held past the holding period.
- `--disk-limit` is set on each node. The server can't change it. The dashboard shows
  how full each node's disk is.
- Every tow and crush is written to `audit.jsonl` on the server.

The test suite has 1,000 simulated nodes reporting at once. The server is a single
process with one shared token, and needs a TLS proxy in front of it. It is early
software: start in observe mode.

## Configure

Optional, in `~/.niceday/config.json`. Anything left out keeps its default.

```json
{
  "roots": ["/home/me/code"],
  "policy": { "worktree_idle_hours": 72, "temp_idle_hours": 24, "lot_days": 7 },
  "branch_patterns": ["agent/*", "claude/*", "codex/*"]
}
```

## Contribute

The most useful contribution is teaching it about another agent: where it puts temp
files and how it names branches. Those lists are in `cmd/niceday/policy.go`.

Apache-2.0
