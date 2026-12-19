# Comparison

As of 2026-12-18. Facts only, each with a source. Other tools change often; if
something here is out of date, please open an issue or a PR.

Nice Day Repo facts below match its current code: agent-home scanning,
claims, the MCP server and per-node fleet tokens are built. The Claude Code plugin is still being added;
the README says how to install it once it lands. The safety rules are listed in
full in [SAFETY.md](SAFETY.md).

## Summary

| | Scope | Deletes at once? | Undo | Refuses dirty work | Across agents | Fleet |
|---|---|---|---|---|---|---|
| Nice Day Repo | Worktrees (incl. Claude Code, Cursor, Codex folders with `--agents`), agent branches, agent temp folders, junk files | No: tow to a lot, crush after 7 days | `release` | Yes, sends to review | Yes | Yes |
| Claude Code built-in | Its own worktrees | Yes, after a period [1] | Not described | Reported not to [2] | No | No |
| Codex app built-in | Codex-managed worktrees | Yes, past a limit or on archive | Snapshot and restore [3] | Keeps pinned and active chats [3] | No | No |
| Cursor built-in | Its own worktrees | Yes, past a limit or on archive [1] | Not described | Not described | No | No |
| VS Code Agents | Its agent worktrees, manual by default | Scheduled removal after you confirm | Restore session re-creates worktree [4] | Commits changes to branch first; ignored files deleted [4] | No | No |
| GitKraken Desktop 12.4 | Worktree, branch and upstream on PR merge | Yes | Not described [5] | Not described | Any worktree it manages | No |
| lysosome | Worktrees, build folders, dev caches | No: Trash by default | OS Trash | Has a review tier that is never cleaned [6] | Yes | No [7] |
| Worktrunk `wt remove` | One worktree and its merged branch | Yes, background `rm -rf` | No [8] | Yes, unless `--force` [8] | Any git worktree | No |
| gtr `git gtr clean` | Merged/closed PR worktrees, empty dirs | Yes | No; keeps branches [9] | Yes, unless `--force` [9] | Any git worktree | No |
| Branch cleaners (e.g. `git branch --merged` scripts) | Local branches | Yes | Reflog only | n/a | n/a | No |

"Not described" means the source does not mention it, not that it is absent.

## Built-in cleanup

**Claude Code.** Removes unnamed clean sessions on exit and sweeps subagent
worktrees after 30 days; `cleanupPeriodDays` sets the period [1]. An open
issue reports that this native cleanup deletes dirty and unpushed agent
worktrees [2]. Worktrees live under `.claude/worktrees/` [1].

**Codex app.** Keeps the 15 most recent Codex-managed worktrees by default.
Deletes a worktree when its chat is archived or when it needs room under the
limit. Saves a snapshot first and offers to restore it when you reopen the
chat. Pinned and in-progress chats are protected. The limit can be changed or
automatic deletion turned off [3].

**Cursor.** Keeps the newest 25 worktrees (`cursor.worktreeMaxCount`) and
removes a worktree shortly after its agent is archived [1].

**VS Code.** Does not delete agent worktrees automatically by default. A
cleanup command lists worktrees by inactivity with estimated sizes, and you
confirm. Changes are committed to the branch first; ignored files are deleted.
Restoring a session re-creates its worktree from the kept branch [4].

**GitKraken Desktop 12.4.** Can remove a worktree, its branch and its upstream
when the linked pull request merges [5].

Built-in cleanup is a good default for each tool's own worktrees. Where Nice
Day Repo differs: one set of rules across every agent, an impound lot instead
of immediate deletion, `claim`/`done` so agents can say when work ends, an MCP
server with no delete tool, and a fleet mode.

## Other tools

**lysosome.** A Rust disk cleaner for developer machines, MIT-licensed. Cleans
worktrees, build folders and dev caches (package managers, local models,
Docker, Xcode). Uses the OS Trash by default; `--permanent --yes` deletes. Has
a Claude Code plugin and a local MCP server whose `clean` tool needs
`confirm: true` and exact item IDs [6][7]. No fleet mode is described [7].
It covers more kinds of disk use than Nice Day Repo. Nice Day Repo is narrower:
agent leftovers only, with git-aware verdicts, release back into the repo, and
fleet mode.

**Worktrunk.** A worktree manager. `wt remove` deletes the branch only if it is
merged (with squash-merge detection), refuses dirty worktrees without
`--force`, and removes in the background through a staging folder swept after
24 hours. No undo command is described [8].

**gtr (git-worktree-runner).** A worktree manager, Apache-2.0. `git gtr clean
--merged` removes worktrees whose pull requests merged; it keeps local
branches and reflogs, and refuses dirty worktrees without `--force` [9].

Worktree managers create and remove worktrees you asked for. Nice Day Repo
finds what nobody removed. The two fit together: a manager could hand removal
to `niceday tow`.

**Branch cleaners.** Scripts around `git branch --merged` and similar tools
delete merged local branches. Nice Day Repo also handles branches, but only
ones whose names match agent patterns (`agent/*`, `claude/*`, `codex/*`,
`cursor/*` and others), and only once merged and idle. It does not detect
squash merges yet, so those branches are kept.

## Nice Day Repo limits

- macOS and Linux only.
- Disk space is freed at crush, 7 days after tow by default, not at once.
- Squash-merged branches are not detected as merged.
- Remote branches and pull requests are not cleaned up.
- The fleet server is one process with JSON state and one admin token. Nodes
  have their own revocable tokens; there is no SSO or mutual TLS.

## Sources

1. https://techbytes.app/posts/how-to-clean-up-the-worktrees-claude-code-cursor-and/
2. https://claudeissues.com/issue/74719-native-worktree-gc-worktree-cleanupperioddays-deletes-dirty-and-unpushed-agent-w
3. https://learn.chatgpt.com/docs/environments/git-worktrees
4. https://code.visualstudio.com/docs/agents/run/worktrees
5. https://www.gitkraken.com/blog/every-ai-agent-you-add-leaves-something-behind-to-clean-up
6. https://dev.to/scotthavird/lysosome-disk-cleaner-3fgf
7. https://github.com/lysosome-dev/cli
8. https://docs.rs/crate/worktrunk/0.61.0/source/docs/content/remove.md
9. https://github.com/coderabbitai/git-worktree-runner
