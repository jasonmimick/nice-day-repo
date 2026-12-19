# Awesome-list and directory submissions

Ready-to-paste text. Open each PR only after `v0.2.0` is tagged and the README
install line works. One list per day; do not batch them.

Every list's rules (category names, entry format, whether they take PRs at all)
are from memory: **unverified, check each list's CONTRIBUTING before
submitting**. Adjust the line to match the entries around it.

## Shared text

**One line (under 100 characters):**

> Finds what coding agents leave behind and tows it to a reversible lot. No delete tool in MCP.

**50 words (directories, newsletters, PulseMCP, mcp.so):**

> niceday is a free, open-source CLI and MCP server that cleans up after coding
> agents. It finds abandoned git worktrees, merged agent branches and temp
> folders from Claude Code, Codex and Cursor, and tows them to an impound lot
> you can release from. It refuses to tow unsaved work. Go, Apache-2.0.

Repo: https://github.com/jasonmimick/nice-day-repo

## awesome-claude-code (hesreallyhim/awesome-claude-code)

They may take new entries only through an issue form ("recommend a resource"),
not PRs. Check first. Category: Tooling (or Hooks, if there is a hooks section
for plugins that use them).

Entry:

```markdown
- [Nice Day Repo](https://github.com/jasonmimick/nice-day-repo) - Claude Code plugin and CLI that finds leftover agent worktrees, branches and temp folders and tows them to a reversible impound lot. Claims the session's worktree on SessionStart and marks it done on SessionEnd; the plugin never deletes (no crush tool) and never tows unsaved work.
```

Issue or PR body:

```markdown
**Name:** Nice Day Repo (`niceday`)
**Link:** https://github.com/jasonmimick/nice-day-repo
**License:** Apache-2.0

Claude Code subagents and worktree sessions leave worktrees behind. This plugin
adds an MCP server (scan, lot, claim, done, tow, release; no delete tool), a
`/niceday` skill, and SessionStart/CwdChanged/SessionEnd hooks that claim the
linked worktree while a session uses it. Towed items go to a lot and
`niceday release <id>` puts them back.

Install:
    /plugin marketplace add jasonmimick/nice-day-repo
    /plugin install niceday@nice-day-repo

The hooks never block a session (they exit 0 and print nothing) and never
replace another owner's claim. I'm the author.
```

## awesome-mcp-servers (punkpeye/awesome-mcp-servers)

Category: Developer Tools (check for a closer one, such as version control).
Their format adds tags after the link: language (Go), scope (local), and OS
(macOS, Linux). Copy the exact tag characters from neighbouring entries. They
may also ask that the server be listed on Glama first.

Entry (tags shown as text; replace with the list's symbols):

```markdown
- [jasonmimick/nice-day-repo](https://github.com/jasonmimick/nice-day-repo) [Go] [local] [macOS] [Linux] - Finds abandoned git worktrees, agent branches and temp folders and tows them to a reversible impound lot. No delete tool; refuses to tow unsaved work or anything outside its folders.
```

PR title: `Add Nice Day Repo (niceday): reversible cleanup of agent worktrees`

PR body:

```markdown
Adds niceday, a local stdio MCP server (`niceday mcp [folder...]`) with tools
scan, lot, claim, done, tow and release. It has no crush/delete tool, refuses to
tow items marked review (uncommitted changes, commits on no branch, .env files),
and refuses any path outside the folders it was started with.

One Go binary, standard library only, Apache-2.0. Install:
https://github.com/jasonmimick/nice-day-repo#get-started

I'm the author.
```

## appcypher/awesome-mcp-servers

Category: Development Tools (check). Same entry without the tags:

```markdown
- [Nice Day Repo](https://github.com/jasonmimick/nice-day-repo) - Reversible cleanup of what coding agents leave behind: worktrees, branches, temp folders. Tows to an impound lot; no delete tool.
```

PR body: reuse the punkpeye body.

## jqueryscript/awesome-claude-code

Category: Plugins or Tools (check).

```markdown
- [Nice Day Repo](https://github.com/jasonmimick/nice-day-repo) - Plugin and CLI that tows leftover agent worktrees to a reversible lot and claims the worktree Claude is working in.
```

## agarrharr/awesome-cli-apps

Category: Development > Git (check). They tend to want some traction first;
submit after the launch week.

```markdown
- [niceday](https://github.com/jasonmimick/nice-day-repo) - Tow abandoned git worktrees, branches and temp folders to a reversible impound lot.
```

## awesome-go (avelino/awesome-go): later

Their bar is high (from memory, unverified): a Go Report Card grade, test
coverage badge, pkg.go.dev page and some months of history. niceday is a
`package main` CLI, which they may not accept. Revisit after v0.3.

## Directory forms (no PR)

- **PulseMCP** (https://pulsemcp.com/submit): repo URL plus the 50-word text.
- **mcp.so**: Submit button; repo URL, name "Nice Day Repo", the 50-word text.
- **Glama**: add the repo, then claim it. Optional `glama.json` in the repo
  root (format unverified):
  `{"$schema": "https://glama.ai/mcp/schemas/server.json", "maintainers": ["jasonmimick"]}`
- **Smithery**: sign in with GitHub and add the repo; check whether a local
  binary server needs a `smithery.yaml`.
- **cursor.directory**: the MCP config from the README:
  `{"mcpServers": {"niceday": {"command": "niceday", "args": ["mcp", "/home/me/code"]}}}`

## Tracking

Add a row per submission to the metrics discussion in GTM.md: list, date, link
to PR or form, status (open, merged, rejected, live).
