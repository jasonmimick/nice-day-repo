# The reverse of curl: a cleanup tool agents call themselves

Watch a coding agent work for ten minutes and count the tools it calls. git.
grep. A test runner. And curl, again and again. curl is the quiet standard. It
is free, it is on every machine, and every agent harness assumes it is there.
It brings things in.

Nothing plays that role in the other direction.

Agents create a lot: git worktrees, branches, temp folders, scratch files.
When the task ends, most of it stays. Each harness has its own cleanup, with
its own rules, and they don't know about each other. A worktree made by one
tool is invisible to the cleanup in another. And the person at the keyboard is
left with a disk that fills up and a `git worktree list` they are afraid to
touch.

Nice Day Repo (`niceday`) is an attempt at the reverse of curl. A small, free,
boring CLI that takes out what agents bring in, and that agents call
themselves.

## What "boring" means here

A utility that every agent calls has to be safe to call without thinking. So
`niceday` has a short list of promises:

- **Nothing is deleted on the spot.** Items are towed to an impound lot.
  `niceday release <id>` puts one back.
- **Unsaved work is never towed.** Uncommitted changes, commits on no branch,
  `.env` files, locked worktrees and recent work are kept or sent to `review`.
- **When unsure, the answer is review.** A person decides.
- **Only crush deletes,** and only items held past 7 days.

It also looks across agents. `niceday scan --agents` checks the folders where
Claude Code, Cursor and Codex keep their worktrees, and labels each item by the
agent that made it. One set of rules for all of them.

One binary, standard library only. No network unless you turn on fleet mode.

## How agents call it

Two commands carry most of the weight:

```sh
niceday claim ~/code/app-agent-12 --by claude
# ... the agent works ...
niceday done ~/code/app-agent-12
```

A claimed item is always kept. A done item waits 1 hour instead of the usual
idle time, and it still goes through every safety check. So cleanup can follow the
work, not a clock. Both are small local writes, fast enough for session hooks.

For agents that speak MCP, `niceday mcp` runs a local server with scan, lot,
claim, done, tow and release. There is no crush tool. An agent cannot
permanently delete anything through it, and it cannot tow an item a person
should review. It only works inside the folders it was started with:

```sh
claude mcp add niceday -- niceday mcp ~/code
```

The Claude Code plugin wires this up: claim at session start, done at session
end.

If you maintain an agent harness or a worktree manager, the ask is small. When
a task ends, call `niceday done` instead of `rm -rf`. Your users get an undo,
and you don't have to write one.

## Ship a prompt, not a script

There is one more reversal, in how you install it.

The usual install is `curl | sh`: you pipe a script you haven't read into a
shell. We have one of those, and it is short. But the suggested install is a
prompt you paste into your agent:

```text
Help me clean up what my AI coding agents left behind,
using Nice Day Repo: https://github.com/jasonmimick/nice-day-repo
...
4. Ask me before towing.
Never run niceday crush, and never delete anything yourself.
```

(Shortened. The full prompt is in the README.)

The agent reads the README first. It installs, runs a read-only scan, explains
what it found, and asks before it moves anything. You can watch each step and
stop it at any one.

That isn't a security boundary. An agent can misread a page, and a README could
be changed. But it puts a reader between you and the shell, and it makes the
install show the tool's rules before you trust them.

"Don't curl it. Tell your agent."

## Try it

https://github.com/jasonmimick/nice-day-repo

Free, Apache-2.0. If your agent leaves things somewhere we don't look yet,
that list lives in one file, and a PR is welcome.
