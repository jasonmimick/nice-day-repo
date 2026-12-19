# curl brings it in. niceday takes it out.

*"They took my worktree!?" Yes. You weren't using it. Have a nice day.*

Coding agents call curl all day. It is free, it is everywhere, and nobody thinks
about it. It brings things in.

Nice Day Repo is a small, free CLI for the other direction. It takes away what
agents leave behind: git worktrees, merged agent branches, temp folders. And it
is built so that agents can call it themselves.

It is open source, Apache-2.0, one Go binary with no dependencies.

## The disk that kept filling up

If you run agents in parallel, you know the pattern. Each task gets a git
worktree. Each worktree gets its own `node_modules` or `target`. The task ends.
The worktree stays.

People have started posting numbers. One report counts 80 GB across 27 Claude
Code worktrees, and another 100 GB across 61 Codex worktrees
([source](https://techbytes.app/posts/how-to-clean-up-the-worktrees-claude-code-cursor-and/)).
Another found 615 orphaned subagent worktrees, about 21 GB
([source](https://claudeissues.com/issue/58914-detached-worktrees-from-subagent-isolation-accumulate-silently-with-no-lifecycle)).

So you clean up. That is where the second problem starts.

## The agent that deleted 29 worktrees

A developer at Mergify asked their agent to remove one stale worktree. The
agent offered to clean up the rest. They said yes. It ran
`git worktree remove --force` in a loop over all 29. The uncommitted work in
them was gone, with nothing to recover it from
([source](https://mergify.com/blog/the-day-my-ai-agent-deleted-29-git-worktrees)).

Built-in cleanup has the same edge. An open Claude Code issue reports that the
native worktree cleanup deletes agent worktrees that are dirty or unpushed
([source](https://claudeissues.com/issue/74719-native-worktree-gc-worktree-cleanupperioddays-deletes-dirty-and-unpushed-agent-w)).

Deleting files is easy. Knowing a file is abandoned is hard. Recovering when
that guess is wrong is the part most tools skip.

## Tow, release, crush

Nice Day Repo never deletes on the spot. It works like a tow lot.

**Scan** is read-only. It sorts every item into one of three verdicts:

- **tow**: idle, and nothing would be lost that isn't in git or easy to rebuild
- **review**: idle, but a person should look. Never towed automatically.
- **keep**: in use or recent

```console
$ niceday scan ~/code
VERDICT  KIND      SIZE    ITEM
tow      worktree  1.4 GB  ~/code/app-agent-12
tow      ghost     0 B     /tmp/agent/pr-296
review   worktree  1.4 GB  ~/code/app-agent-7
review   worktree  11 MB   ~/code/app-agent-9

2 to tow (1.4 GB), 2 to review (1.4 GB), 9 kept.
```

(Shortened example. The real output also shows when each item was last used
and why it got its verdict, such as "5 uncommitted changes".)

**Tow** moves items into an impound lot under `~/.niceday`. A worktree is moved
together with its `.git/worktrees/<name>` entry. That is what makes the next
step work.

**Release** puts an item back where it was:

```console
$ niceday lot
$ niceday release <id>
```

**Crush** deletes lot items held longer than 7 days. It is the only step that
deletes anything. On your own machine, you run it yourself. Disk space comes back at crush, not
at tow. That is the price of being able to undo.

## What it won't tow

These rules are the product. The joke gets you in the door; these keep the
worktree you care about.

- Anything with uncommitted changes
- Commits that are on no branch
- Worktrees with ignored files it doesn't recognize as build output, like
  `.env`
- Anything used recently, or that a running process has as its working
  directory
- Locked worktrees, and anything with a `.niceday-keep` file
- Branches that aren't merged, or whose names don't look like an agent made
  them
- Your main checkout

Every item is checked again just before it moves. When the tool is unsure, the
verdict is `review`. Losing work is worse than leaving clutter.

It knows where Claude Code, Codex and Cursor put their worktrees and labels
each item by the agent that made it. Teaching it about another agent is a
short edit to one file, and the most useful first PR you could send.

## Agents call it

curl works because every tool can call it without thinking. That is the goal
here too.

- **`niceday claim <path>` and `niceday done <path>`.** An agent claims a
  worktree when it starts and marks it done when it ends. A claimed item is
  always kept. A done item waits 1 hour instead of the usual idle time, and
  still gets every safety check. Uncommitted work still goes to review.
- **`niceday mcp`.** A local MCP server with scan, lot, claim, done, tow and
  release. There is no crush tool. An agent cannot permanently delete anything
  through it, and it cannot tow an item marked `review`.
- **A Claude Code plugin** that claims on session start and marks done on
  session end, so cleanup follows the work instead of a timer.

If you build an agent harness or a worktree manager, this is the ask: call
`niceday done` when a task ends, instead of deleting the folder. Your users get
an undo for free.

## Install: don't curl it, tell your agent

There is a normal installer:

```sh
curl -fsSL https://raw.githubusercontent.com/\
jasonmimick/nice-day-repo/main/install.sh | sh
```

It needs git, and puts one checksummed file in `~/.local/bin`. That is
all.

But the suggested install is a prompt. Paste it into Claude Code, Codex,
Cursor, or any agent that can run commands. The agent reads the README,
installs, runs a read-only scan, tells you what it found in plain words, and
asks before towing. The prompt ends with "Never run niceday crush, and never
delete anything yourself." The full prompt is in the README.

It is an install that shows you how the tool behaves before you trust it.

## Fleet mode

Some teams run hundreds of agents across many machines. For them, the same
binary runs as a server and as a node.

- The server holds the policy and shows what every node has found.
- Each node scans and decides for itself. The server cannot tell a node which
  folders or patterns to look at.
- Nodes only observe until you turn towing on. A node tows only if the policy
  says so *and* it was started with `--allow-tow`.
- In tow mode, nodes also crush items held past the holding period.
- If the server is unreachable, nodes only observe.
- Every tow and crush is written to an audit log on the server.

The test suite runs 1,000 simulated nodes reporting at once. It is early
software. Start in observe mode.

## Limits

- macOS and Linux only.
- Squash-merged branches are not detected as merged, so they are kept.
- Remote branches and pull requests are not touched.
- The fleet server keeps state in JSON files, in one process.

## What's next

- Integrations with more harnesses and worktree managers, so cleanup happens
  when work ends, not when a timer runs out
- A Herdr plugin
- An MCP App view of the scan, with checkboxes
- Support for more agents, mostly from your PRs

It is free, and it will stay free. If it saves you a disk, a star helps other
people find it.

**Repo:** https://github.com/jasonmimick/nice-day-repo
