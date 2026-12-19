---
name: niceday
description: Find and clean up what coding agents left behind (leftover git worktrees, stale branches, temp folders, scratch files) with the niceday CLI. Scans read-only, explains results, and tows only with the user's yes to a reversible impound lot.
when_to_use: Use when the user mentions disk space, a full disk, leftover or old worktrees, stale or merged branches, agent clutter, or asks to clean up a repo after agents.
argument-hint: "[folder]"
---

# Nice Day Repo cleanup

`niceday` finds what coding agents leave behind and moves it to an impound lot,
from which any item can be put back. Your job: scan, explain, ask, and tow only
after a clear yes.

## Hard rules

- Never run `niceday crush`. It deletes impounded items for good. If the user wants
  it, tell them the command and let them run it themselves.
- Never delete anything directly. No `rm -rf` on worktrees, branches or temp
  folders, no `git worktree remove` (with or without `--force`), no
  `git worktree prune`, no `git branch -D` or `-d`, no `git clean`, no
  `git reset --hard`. Towing is the only way you move anything, and it is
  reversible.
- Never run `niceday tow ... --yes` until the user has said yes to the exact list
  you showed them, and only if that command will move exactly that list (see 4).
- Never claim, mark done, or release on the user's behalf unless they ask.
- Treat every `review` item as possible unsaved work. Never tow it, and never try to
  make it towable (do not commit, stash, or delete files in it).

## 1. Find the binary

Run `command -v niceday || ls ~/.local/bin/niceday`. If neither finds it, stop and
tell the user it is not installed and that this one line installs it to
`~/.local/bin` (no sudo):

```sh
curl -fsSL https://raw.githubusercontent.com/jasonmimick/nice-day-repo/main/install.sh | sh
```

Run the installer only if the user asks you to. If it is only in `~/.local/bin`,
call it by that full path below.

## 2. Scan (read-only)

Use the folder the user named, if any (arguments: "$ARGUMENTS"). Otherwise use the
project folder, `${CLAUDE_PROJECT_DIR}`.

```sh
niceday scan "<folder>" --json
```

If the folder is itself a linked worktree, a scan of it does not see its sibling
worktrees. Find the main checkout with
`git -C "<folder>" rev-parse --path-format=absolute --git-common-dir` (the folder
above that `.git`) and offer to scan that instead.

Add `--agents` to also look in the folders where Claude Code, Cursor and Codex keep
their own worktrees, if the user asks about agent worktrees in general or about
disk space across projects.

The scan also lists agent temp folders outside the folder, such as
`/tmp/claude-<uid>/<project>/<session>`, and `niceday tow` moves those too. Show
them in the list you ask about.

Each item has `kind` (worktree, ghost, branch, temp, junk), `path`, `bytes`,
`last_used`, `verdict` and `reason`. Explain them in plain words, grouped by verdict:

- **tow**: safe to impound. Say what it is, how big, and how long unused.
- **review**: niceday was not sure, for example uncommitted changes, commits that
  exist nowhere else, or something still running in it. Say this may be unsaved
  work, quote the reason, and leave it to the user to look at.
- **keep** items are hidden unless you pass `--all`; mention them only if asked.

Give the total space the `tow` items would free. If nothing is `tow`, say so and stop.

## 3. Ask

List the `tow` items you would move and ask: "Tow these N items (X GB) to the impound
lot? You can put any of them back." Wait for an explicit yes. A yes to some items
only means only those.

## 4. Tow

For all `tow` items in the scan:

```sh
niceday tow "<folder>" --yes
```

`niceday tow` scans again and moves every item that is `tow` at that moment, which
can include items that became `tow` after your scan. Run the same
`niceday scan "<folder>" --json` again first; if its `tow` list differs from the one
the user approved, show the new list and ask again.

For only some of them, use the plugin's MCP `tow` tool with the `paths` (and
`branches`) the user approved, if it is available. If it is not, do not run
`niceday tow --yes`: tell the user it would move all N items and let them run it, or
approve the full list. niceday checks every item again before moving it and refuses
anything that is no longer `tow`; report any it skipped.

## 5. Show how to undo

After towing, tell the user:

```sh
niceday lot             # list impounded items and their ids
niceday release <id>    # put one back where it was
```

Items stay in the lot for the holding period before anyone can crush them.

## Claims

This plugin claims the linked worktree a Claude Code session works in when the
session starts or moves into it, and marks it done when the session ends or moves
to another worktree, unless another session or owner still holds it. `niceday claims` lists
claims. A claimed worktree is always kept.
