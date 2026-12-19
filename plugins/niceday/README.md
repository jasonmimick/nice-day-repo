# niceday plugin for Claude Code

Finds what coding agents leave behind (worktrees, branches, temp folders, scratch
files), tows it to a reversible impound lot when you say yes, and keeps the worktree
Claude is working in claimed so it is never towed mid-session.

## Install

1. Install the `niceday` binary (macOS or Linux, no sudo, goes to `~/.local/bin`):

   ```sh
   curl -fsSL https://raw.githubusercontent.com/jasonmimick/nice-day-repo/main/install.sh | sh
   ```

2. In Claude Code:

   ```text
   /plugin marketplace add jasonmimick/nice-day-repo
   /plugin install niceday@nice-day-repo
   ```

   Or from your shell: `claude plugin marketplace add jasonmimick/nice-day-repo`
   then `claude plugin install niceday@nice-day-repo`.

The plugin does not download or install the binary. Without it, the hooks do
nothing, the MCP server shows as failed in `/mcp`, and the skill tells you the
install line above.

## What it does

- **Skill `/niceday`** (also `/niceday:niceday`). Claude also uses it on its own when
  you mention disk space, leftover worktrees, stale branches or cleanup. It runs
  `niceday scan` (read-only), explains each item, flags `review` items as possible
  unsaved work, asks before towing, tows with `--yes` only after your yes, and shows
  `niceday lot` and `niceday release <id>` to undo.
- **MCP server** `plugin:niceday:niceday`: runs `niceday mcp` on the project folder
  (`${CLAUDE_PROJECT_DIR}`). Tools: scan, lot, claim, done, tow, release. Paths
  outside the project folder are refused.
- **SessionStart hook**: if the session's working directory is inside a linked git
  worktree (made with `git worktree add`, not your main checkout), it runs
  `niceday claim <worktree> --by claude-code --ttl 24h`. Runs again on resume,
  `/clear` and compaction, which renews the claim.
- **SessionEnd hook**: runs `niceday done <worktree>` for the worktree that session
  claimed, unless another Claude Code session still has it claimed. Done means the
  worktree may be towed after 1 hour idle instead of the usual idle time, and only
  if every other check passes (clean, pushed, nothing running in it).

The hooks look for `niceday` on `PATH`, then in `$NICEDAY_BIN` and
`~/.local/bin`. They always exit 0, print nothing, and never block a session.
They remember which path each session claimed in the plugin's data folder
(`~/.claude/plugins/data/niceday-nice-day-repo/sessions`).

## What it never does

- Never runs `niceday crush`, and the MCP server has no crush tool. Nothing is
  deleted for good by this plugin.
- Never deletes files, worktrees or branches directly: no `rm -rf`, no
  `git worktree remove --force`, no `git branch -D`.
- Never tows without your explicit yes, and never tows `review` items.
- Never claims your main checkout or the whole project; only a linked worktree.
- Never installs or updates software, and never sends data anywhere. niceday runs
  locally.

## Uninstall

`/plugin uninstall niceday@nice-day-repo`. Claims it made expire on their own
(24 hours for claims, 7 days for done records); `niceday claims` lists them.
