# Go-to-market plan: Nice Day Repo

Status: draft, 2026-12-18. Owner: Jason.

Nice Day Repo is free and open source (Apache-2.0). There is nothing to sell.
The goal is adoption: people run it, agents call it, and agent tools ship it.

## The one idea

**curl brings it in. niceday takes it out.**

curl is the free, boring, universal CLI that downloads things. Every agent tool
calls it, and nobody thinks about it. niceday aims to be the reverse: the free,
universal CLI that takes away what agents leave behind, and that agents call
themselves.

Short form: *the curl of cleanup.*

Everything else in this plan supports that idea. A human running `niceday scan`
is the way in. An agent harness calling `niceday done` at the end of every
session is the win.

## Ship gate: check before any public post

Status on `ws/final`, 2026-12-19. Built and merged into this branch: claims (`claim`,
`done`, `claims`, with `--if-free` and `--if-owner`), `niceday mcp` (no crush tool),
agent homes (`--agents`: Claude Code, Cursor and Codex worktree folders, labeled by
agent), the Claude Code plugin and marketplace, the headless daemon with approvals
(`daemon`, `ctl`, approver tokens), integrations (generic hook, Herdr, Rex, tmux,
Zellij), per-node fleet tokens and TLS. The README and [SAFETY.md](../SAFETY.md)
describe them. Release notes and the pre-tag checklist are in
[RELEASE-v0.2.0.md](../RELEASE-v0.2.0.md).

Still open:

- [ ] **Merge `ws/final` to `main`.** The install line, the plugin marketplace and
      the Pages site all read `main`.
- [ ] **Release v0.2.0.** The latest tag is `v0.1.0`, which has none of the
      features above. `install.sh` downloads the latest release, so until
      `v0.2.0` is tagged, the paste-in prompt installs a binary without
      `--agents`, `claim`, `done`, `mcp` or `daemon`, and the plugin's hooks do
      nothing. **JASON** tags it from `main`.

## Audience

1. **Developers who run coding agents every day.** Claude Code, Codex, Cursor.
   They have a disk that keeps filling up and a `git worktree list` they are
   afraid of. They find us through Reddit, HN and X.
2. **People who build agent harnesses and orchestrators.** Plugin authors,
   Conductor, Sculptor, worktree managers. They create worktrees and need a safe
   way to retire them. They find us through plugin directories, MCP registries
   and direct asks.
3. **Teams running many agents on many machines.** Platform and dev-infra
   engineers. They care about fleet mode, observe-only by default, and an audit
   log. They find us through LinkedIn, newsletters and word of mouth.

Group 2 is the multiplier. One harness that calls `niceday done` brings every one
of its users.

## Positioning

**For** developers and teams running AI coding agents, **who** lose disk space
and unfinished work to leftover worktrees, branches and temp folders,
**Nice Day Repo is** a free CLI that agents and people call to clean up after
agents. **Unlike** built-in cleanup, which has different rules in every tool and
only sees that tool's own worktrees, **it** tows items to an impound lot you
can release from, applies one set of safety rules across every agent, and runs
across a fleet.

Line to repeat: **Cleanup you can undo, across every agent.**

## Message hierarchy

1. **curl brings it in. niceday takes it out.** A small, free, standard
   utility. Agents call it; people can too.
2. **Nothing is deleted on the spot.** Items are towed to a lot. `release` puts
   one back. Crush happens after 7 days.
3. **It refuses to tow unsaved work.** Uncommitted changes, commits on no
   branch, `.env` files, locked worktrees and recent work go to `review` or are
   kept.
4. **Every agent, one tool.** Claude Code, Codex, Cursor and others, labeled by
   agent.
5. **Agents call it.** `claim` and `done` hooks, an MCP server with no crush
   tool, a Claude Code plugin.
6. **Install by telling your agent.** Paste a prompt; the agent reads the
   README, installs, scans read-only, and asks before towing. "Don't curl it.
   Tell your agent."
7. **Fleet mode.** One server holds policy; each node decides for itself.
   Observe-only until you turn towing on.

The joke (*"They took my worktree!?" Yes. You weren't using it. Have a nice
day.*) opens the door. The safety rules keep people in the room. Lead with the
joke in headlines, follow with the rules in the first paragraph.

## Proof points (with sources)

Use these numbers as written. Link the source every time.

- 80 GB across 27 Claude Code worktrees; 100 GB across 61 Codex worktrees.
  https://techbytes.app/posts/how-to-clean-up-the-worktrees-claude-code-cursor-and/
- 615 orphaned Claude subagent worktrees, about 21 GB.
  https://claudeissues.com/issue/58914-detached-worktrees-from-subagent-isolation-accumulate-silently-with-no-lifecycle
- An agent asked to remove one worktree removed 29, with uncommitted work.
  https://mergify.com/blog/the-day-my-ai-agent-deleted-29-git-worktrees
- An open Claude Code issue reports that native worktree cleanup deletes dirty
  and unpushed agent worktrees.
  https://claudeissues.com/issue/74719-native-worktree-gc-worktree-cleanupperioddays-deletes-dirty-and-unpushed-agent-w

Rules for public copy: tell these as stories about a problem everyone has. Do
not mock the people involved. Do not name or criticize other cleanup tools.
Facts about other tools live only in [docs/COMPARISON.md](../COMPARISON.md).

## Two hooks

**Main hook: the reverse of curl.** curl is the tool every agent uses to bring
things in. niceday is the tool agents use to take their leftovers out. This is
the frame for the title of the launch post, the site header and the HN title.

**Second hook: the reverse-curl install.** Instead of `curl | sh`, you paste a
short prompt into your agent. The agent reads the README, installs, scans
read-only and asks before towing. It shows the product's safety stance in the
install itself. Use it as the call to action, not the headline.

## Channel: agent harnesses and orchestrators

This is the most important channel. Each ask is small and specific. Open an
issue or discussion, or send a short note to a maintainer. Lead with what
their users get, and offer to write the integration.

| Target | Integration ask | Status |
|---|---|---|
| Claude Code | List the niceday plugin in the plugin directory. Plugin calls `claim` on `SessionStart` and `done` on `SessionEnd`. | Plugin built; submit |
| Codex (CLI and app) | Call `niceday done <worktree>` when a chat is archived, before the app's own deletion; or document niceday as an MCP server in Codex config. | Ask |
| Cursor | Call `niceday done` when an agent is archived, instead of deleting the worktree at once; or list `niceday mcp` in Cursor's MCP directory. | Ask |
| Conductor | Call `niceday claim` when a workspace is created and `niceday done` when it is archived. | Ask |
| Sculptor | Same claim/done pair around each agent container's worktree. | Ask |
| Worktrunk (`wt`) | Offer niceday as an optional `pre-remove` hook or a `--tow` mode, so removal can be undone. | Ask |
| gtr (git-worktree-runner) | Offer `git gtr clean --tow` that hands items to `niceday tow` instead of removing them. | Ask |
| Herdr | Plugin with a scan pane and tow action; add the `herdr-plugin` GitHub topic. | Built (`integrations/herdr`); run in a real Herdr |
| Other MCP clients | Publish `niceday mcp` to MCP registries (see below). | Ask |

What we offer every harness: one binary, standard library only, Apache-2.0,
fast enough for hooks, no network unless fleet mode is on, and an MCP server
that cannot permanently delete anything.

Success here is one harness shipping a call to `niceday`. Track each ask as a
GitHub issue on our repo, labeled `integration`.

## Channels: people

| Channel | Angle | Asset |
|---|---|---|
| Show HN | Reverse of curl; tow, release, crush; safety rules | `posts.md` |
| r/ClaudeAI | Subagent worktrees piling up; plugin | `posts.md` |
| r/ChatGPTCoding | Codex and Cursor worktrees; prompt install | `posts.md` |
| r/programming | Design: reversible cleanup, verdicts, fleet | `posts.md`, launch blog |
| X | Thread with the joke, the scan output, the prompt | `posts.md` |
| LinkedIn | Teams running many agents; fleet; observe mode | `posts.md` |
| Lobsters | Design post; needs an invite from a member | launch blog |
| DEV | Cross-post both blog posts | blog posts |
| TLDR, Console, Changelog | Submit the repo and the launch post | 50-word description |
| Claude Code plugin directory | The plugin | plugin README |
| MCP registries | `niceday mcp` | `server.json`, [MARKETPLACES.md](MARKETPLACES.md) |
| awesome-claude-code and other awesome lists | One-line entry under tooling | [list-submissions.md](list-submissions.md) |
| Herdr marketplace | `herdr-plugin` topic on the repo, once a plugin exists | - |

Every listing, registry and directory, with what each needs, the files prepared
and their status, is in [MARKETPLACES.md](MARKETPLACES.md). Ready-to-paste
awesome-list entries and PR text are in [list-submissions.md](list-submissions.md).
Paid promotion (after the organic launch) is in [PAID.md](PAID.md).

r/programming and Lobsters dislike product posts. Post the design story there,
not the pitch. Link the repo once.

## Launch-day sequence

Pick a Tuesday or Wednesday. Times are US Eastern.

1. **Day before.** Pass the ship gate. Tag `v0.2.0`. Run the paste-in prompt
   in Claude Code, Codex and Cursor on a fixture folder and check each one
   asks before towing. Turn on GitHub Pages. Set the repo description, topics
   and social preview (`site/og.png`).
2. **8:00.** Publish the launch blog post (repo `docs/` or DEV).
3. **8:30.** Show HN. Stay in the thread for the first three hours. Answer every
   safety question with the specific rule and a link to `docs/SAFETY.md`.
4. **9:30.** X thread. LinkedIn post.
5. **11:00.** r/ClaudeAI.
6. **14:00.** r/ChatGPTCoding.
7. **Evening.** Note every question asked twice. Fix the README or site for
   each one the next morning.

Do not post to all subreddits at once. Do not ask friends to upvote; HN and
Reddit penalize it.

## Week 1

- **Day 2.** r/programming with the design angle. Lobsters if an invite exists.
- **Day 2.** Submit to TLDR, Console and Changelog.
- **Day 3.** Publish "The reverse of curl" post. Cross-post to DEV.
- **Day 3.** PRs to awesome-claude-code and one or two other awesome lists.
- **Day 3-5.** Send the harness asks from the table above, two per day, each
  as a specific issue or PR.
- **Day 4.** Submit the plugin to the Claude Code plugin directory. Submit
  `niceday mcp` to MCP registries.
- **Day 5.** Triage issues. Label agent-support requests `good first issue`;
  teaching it about a new agent is a small, useful first PR.
- **Day 7.** Write down what worked. Post a short follow-up only if there is
  something new to show (a harness integration, a new agent).

## Metrics

Count weekly. Keep them in one table in a GitHub discussion.

| Metric | Source | Week-1 target |
|---|---|---|
| GitHub stars | repo page | 300 |
| Installs | release asset download counts (below) | 200 |
| Issues opened by people outside the project | issues tab | 15 |
| Agent-support PRs | pull requests | 3 |
| Harness integration asks answered | `integration` label | 3 |
| Harnesses that ship a call to niceday | `integration` label | 1 (by week 4) |
| Listings live | plugin directory, MCP registries, awesome lists | 3 |

Release download counts, one line:

```sh
gh api repos/jasonmimick/nice-day-repo/releases \
  --jq '[.[].assets[] | select(.name|startswith("niceday-"))
        | .download_count] | add'
```

`install.sh` downloads one binary per install, so this is a fair proxy. It
misses `go install` users, and CI runs inflate it.

The targets are guesses. The real signal is whether a harness ships a call.

## GitHub Pages

The landing page is `site/index.html`, one self-contained file, with
`site/og.png` (a 1200x630 render of `site/og.svg`) as the social card.

`.github/workflows/pages.yml` deploys `site/` with GitHub's Pages actions. It
runs on a push to `main` that changes `site/**`, or by hand
(`workflow_dispatch`). It needs Pages turned on first: **JASON** goes to
Settings > Pages > Source and picks **GitHub Actions**, then runs the workflow
once from the Actions tab.

The site is served at `https://jasonmimick.github.io/nice-day-repo/`. The
page's `og:image` is `https://jasonmimick.github.io/nice-day-repo/og.png`;
change it if Pages is served from another URL.

GitHub's repo social preview accepts PNG or JPG, not SVG. Upload
`site/og.png` under Settings > Social preview.

## Only Jason can do these

These need Jason's accounts or decisions. Nothing in this branch does them.

- [ ] **JASON:** Confirm the ship gate above.
- [ ] **JASON:** Tag `v0.2.0` from `main` before any post, and check that
      `install.sh` installs it (`niceday version` prints `niceday v0.2.0`).
- [ ] **JASON:** Turn on GitHub Pages: Settings > Pages > Source: GitHub
      Actions. Then run the `pages` workflow once.
- [ ] **JASON:** Set repo description, website URL
      (`https://jasonmimick.github.io/nice-day-repo/`), topics (`ai-agents`,
      `git-worktree`, `claude-code`, `codex`, `cursor`, `cli`, `mcp`) and the
      social preview image.
- [ ] **JASON:** Post Show HN, Reddit, X, LinkedIn, Lobsters, DEV.
- [ ] **JASON:** Submit to TLDR, Console, Changelog.
- [ ] **JASON:** Submit the Claude Code plugin and MCP registry entries
      (details in the items below).
- [ ] **JASON:** Open the awesome-list PRs.
- [ ] **JASON:** Send the harness integration asks.
- [ ] **JASON:** Add the `herdr-plugin` topic once the Herdr plugin has run in a
      real Herdr.
- [ ] **JASON:** Submit the plugin to Anthropic's plugin directory (see
      [MARKETPLACES.md](MARKETPLACES.md), row 2).
- [ ] **JASON:** Decide on the MCP Registry: add a `niceday.mcpb` build to the
      release, fill `fileSha256` in `server.json`, then `mcp-publisher login
      github` and `mcp-publisher publish`. Or skip it for now.
- [ ] **JASON:** Create `jasonmimick/homebrew-tap`, run
      `sh packaging/homebrew/update.sh 0.2.0`, copy `niceday.rb` there as
      `Formula/niceday.rb`, and run `brew install jasonmimick/tap/niceday` on a
      Mac.
- [ ] **JASON:** Sign in and submit to Glama, Smithery, PulseMCP, mcp.so and
      cursor.directory with the text in [list-submissions.md](list-submissions.md).
- [ ] **JASON:** Open the awesome-list PRs or issues from
      [list-submissions.md](list-submissions.md), one per day, after checking
      each list's CONTRIBUTING.
- [ ] **JASON:** After week 2, decide whether to run the $500 paid test in
      [PAID.md](PAID.md). Nothing is booked.
- [ ] **JASON:** Cloud marketplaces (AWS, Azure, Google Cloud): no action until
      there is a hosted product; prerequisites are in MARKETPLACES.md.
