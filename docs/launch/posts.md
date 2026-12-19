# Launch posts

Ready to paste. Check the ship gate in [GTM.md](GTM.md) first: `v0.2.0` must
be tagged, so the installer delivers claims, MCP, `--agents` and the daemon.

Repo: https://github.com/jasonmimick/nice-day-repo

## One-line pitch

curl brings it in; niceday takes it out: a free CLI that agents and people
call to clean up agent worktrees, with an undo.

## 50 words

Nice Day Repo is a free, open-source CLI that cleans up what AI coding agents
leave behind: worktrees, merged branches, temp folders. Nothing is deleted on
the spot. Items are towed to an impound lot, can be released, and are crushed
after 7 days. Agents can call it through hooks or MCP.

## 150 words

curl is the free, universal CLI every agent uses to bring things in. Nice Day
Repo (`niceday`) is the reverse: a free CLI that takes out what agents leave
behind, and that agents call themselves.

It scans for abandoned git worktrees, merged agent branches and temp folders
from Claude Code, Codex, Cursor and others. Nothing is deleted on the spot.
Items are towed to an impound lot. `niceday release` puts one back. Items are
crushed after 7 days.

It refuses to tow unsaved work: uncommitted changes, commits on no branch,
`.env` files, locked or recent worktrees. When unsure, it asks a person.

Agents call it with `niceday claim` and `niceday done`, or through a local MCP
server that has no crush tool. A Claude Code plugin wires this up. For many
machines, fleet mode keeps policy on one server and decisions on each node.

One Go binary. Apache-2.0. macOS and Linux.

## Show HN

**Title** (80 characters max):

```
Show HN: Nice Day Repo – the reverse of curl, cleanup that AI agents call
```

**URL:** https://github.com/jasonmimick/nice-day-repo

**Text:**

```
curl is the boring CLI every coding agent calls to bring things in. I
wanted the reverse: a boring CLI that takes out what agents leave
behind, that agents can call themselves.

The problem: parallel agents each get a git worktree, and the
worktrees stay. People report 80 GB across 27 Claude Code worktrees
and 100 GB across 61 Codex worktrees. The fix is worse when it is
rm -rf: one team's agent removed 29 worktrees, uncommitted work
included.

niceday never deletes on the spot. scan is read-only and sorts items
into tow, review and keep. tow moves items to an impound lot (a
worktree moves with its .git/worktrees entry, so release can put it
back). crush deletes lot items older than 7 days.

It won't tow uncommitted changes, commits on no branch, ignored files
it doesn't recognize as build output (like .env), locked or recent
worktrees, or a running process's working directory. Each item is
checked again right before it moves. When unsure, the verdict is
review.

Agents call it: niceday claim / niceday done from session hooks, or
niceday mcp, a local MCP server with no crush tool. There is a Claude
Code plugin. Fleet mode runs one policy server with per-node tokens
and TLS; each node decides locally and only observes until you turn
towing on.

The suggested install is a prompt you paste into your agent: it reads
the README, installs, scans read-only, and asks before towing. There
is also a plain install.sh with a checksum check.

One Go binary, stdlib only, Apache-2.0, macOS and Linux. Known gaps:
squash merges aren't detected as merged (so those branches are kept),
and remote branches aren't touched.

I'd like to hear where your agents leave things that it doesn't find
yet, and from anyone building a harness who'd call `niceday done`.

Sources:
https://techbytes.app/posts/how-to-clean-up-the-worktrees-claude-code-cursor-and/
https://mergify.com/blog/the-day-my-ai-agent-deleted-29-git-worktrees
```

## Reddit

### r/ClaudeAI

**Title:** I built a free cleanup tool for the worktrees Claude Code leaves
behind. It tows them instead of deleting them.

```
If you use subagents or parallel sessions, check `git worktree list`.
One report found 615 orphaned subagent worktrees, about 21 GB:
https://claudeissues.com/issue/58914-detached-worktrees-from-subagent-isolation-accumulate-silently-with-no-lifecycle

Nice Day Repo (niceday) is a free, open-source CLI for that. It
never deletes on the spot:

- scan is read-only: tow / review / keep
- tow moves items to an impound lot
- release puts one back
- crush deletes lot items after 7 days

It won't tow uncommitted changes, commits on no branch, .env files,
locked or recent worktrees.

There is a Claude Code plugin: it claims a worktree on session start
and marks it done on session end, so cleanup follows the work instead
of a timer. Its MCP server has no crush tool.

Easiest install: paste the prompt from the README into Claude Code.
It reads the README, installs, scans read-only, and asks before
towing.

https://github.com/jasonmimick/nice-day-repo

Feedback on the safety rules is the most useful thing you could send.
```

### r/ChatGPTCoding

**Title:** Codex and Cursor worktrees eating your disk? A free CLI that
cleans up after any agent, with an undo

```
Each agent tool has its own worktree cleanup, and none of them sees
the others' folders. One report: 100 GB across 61 Codex worktrees.
https://techbytes.app/posts/how-to-clean-up-the-worktrees-claude-code-cursor-and/

Nice Day Repo is a free CLI that scans Codex, Cursor and Claude Code
worktrees (`niceday scan --agents` looks in each tool's own folder),
merged agent branches and temp folders, and labels each by the agent
that made it.

Nothing is deleted on the spot. Items are towed to an impound lot,
`niceday release <id>` puts one back, and crush happens after 7 days.
It won't tow uncommitted changes, commits on no branch, or .env files.

Install by pasting a prompt into your agent (it's in the README). The
agent reads the README, installs, runs a read-only scan, and asks
before towing. Or use the plain install.sh.

Agents can call it too: `niceday claim` / `niceday done`, or the
local MCP server (no crush tool).

https://github.com/jasonmimick/nice-day-repo
```

### r/programming

Post the design, not the pitch. Link the launch blog post, not the repo.

**Title:** Designing a cleanup tool you can undo: tow, release, crush for
AI agent worktrees

```
Coding agents create git worktrees and leave them. Cleaning them up is
easy. Knowing which ones are abandoned is not, and recovering from a
wrong guess is the part most cleanup skips.

This post walks through the design of a small Go CLI:

- three verdicts (tow / review / keep), where "unsure" always means
  review
- moving a worktree together with its .git/worktrees/<name> entry so
  it can be released later
- why plain `git status` makes a worktree look recently used
- a fleet mode where the server sets policy but can't send paths to
  nodes, so a compromised server can't point nodes at other folders

[link to launch post]
```

## X thread

Each post is under 280 characters.

```
1/
"They took my worktree!?"
Yes. You weren't using it. Have a nice day. 🚚

curl brings it in. niceday takes it out.

A free CLI that cleans up what AI coding agents leave behind, and
that agents call themselves.
github.com/jasonmimick/nice-day-repo
```

```
2/
Parallel agents each get a git worktree. The worktrees stay.

Reports: 80 GB across 27 Claude Code worktrees. 100 GB across 61
Codex worktrees.
techbytes.app/posts/how-to-clean-up-the-worktrees-claude-code-cursor-and/
```

```
3/
The fix can be worse. An agent asked to remove one worktree removed
29, uncommitted work included.

So niceday never deletes on the spot.
mergify.com/blog/the-day-my-ai-agent-deleted-29-git-worktrees
```

```
4/
scan: read-only. tow / review / keep
tow: move to an impound lot
release: put it back
crush: delete lot items after 7 days

Disk comes back at crush. That's the price of an undo.
```

```
5/
It won't tow:
- uncommitted changes
- commits on no branch
- .env and other unknown ignored files
- locked or recent worktrees
- a running process's working directory
- your main checkout

When unsure: review.
```

```
6/
Agents call it:
niceday claim <path> at start
niceday done <path> at the end

Or niceday mcp: a local MCP server with no crush tool.

Claude Code plugin included. Harness authors: call `niceday done`
instead of rm -rf.
```

```
7/
Don't curl it. Tell your agent.

Paste the prompt from the README. Your agent reads it, installs,
scans read-only, and asks before towing.

Free, Apache-2.0, one Go binary.
github.com/jasonmimick/nice-day-repo
```

## LinkedIn

```
If your team runs coding agents at scale, look at a build machine's
disk. Each agent task gets a git worktree, and many are never
removed. One user reported 80 GB across 27 Claude Code worktrees;
another, 100 GB across 61 Codex worktrees.

I built Nice Day Repo, a free, open-source CLI for this. curl is the
universal tool agents use to bring things in. niceday is meant to be
the reverse: the tool they call to take their leftovers out.

What matters for a team:

- Nothing is deleted on the spot. Items go to an impound lot and can
  be released for 7 days.
- It refuses to tow unsaved work: uncommitted changes, commits on no
  branch, .env files.
- Agents can call it from session hooks or a local MCP server that
  has no crush tool.
- Fleet mode: one server holds policy, each node decides locally.
  Nodes only observe until you turn towing on. Each node has its
  own revocable token, the server speaks TLS, and every tow is
  written to an audit log.
- Unattended machines can run a daemon that only proposes tows; a
  person approves each one from a phone-sized dashboard.

It is early software. Start in observe mode.

Apache-2.0: https://github.com/jasonmimick/nice-day-repo

Source for the disk numbers:
https://techbytes.app/posts/how-to-clean-up-the-worktrees-claude-code-cursor-and/
```
