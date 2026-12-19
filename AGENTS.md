# Nice Day Repo: guide for agents

`niceday` finds what coding agents leave behind (worktrees, branches, temp folders,
scratch files), moves it to a reversible impound lot, and deletes it after a holding
period. One Go binary, standard library only. The same binary is the local CLI, the
fleet node and the fleet server.

Read [docs/DESIGN.md](docs/DESIGN.md) before changing a verdict rule.
[docs/DESIGN-integrations.md](docs/DESIGN-integrations.md) is the plan for MCP and
product integrations; its Adapters table says which adapters are built.

## Layout (`cmd/niceday/`)

- `policy.go`: config, defaults, safety minimums
- `git.go`: git calls
- `scan.go`: classification (tow, review, keep)
- `agents.go`: agent homes (Claude Code, Cursor, Codex worktree folders), agent names
- `lot.go`: tow, release, crush
- `claims.go`: claim, done (files in `~/.niceday/claims`)
- `mcp.go`: MCP stdio server; no crush tool
- `node.go`, `server.go`, `tokens.go`, `dashboard.html`, `dashboard.js`: fleet
- `daemon.go`: headless daemon (schedule loop, auto-tow or approvals, pause, log rotation)
- `proposals.go`: tow proposals (`~/.niceday/proposals.json`); the only way an approval
  becomes a tow is `daemon.decide`
- `ctl.go`: control socket `~/.niceday/niceday.sock` and `niceday ctl`
- `install.go`: launchd agent and systemd user unit (written, never loaded)
- `approvals.go`: server side of remote control (decisions, pause, `/v1/directives`)
- `niceday_test.go`: tests against real git repos; `headless_test.go`: daemon,
  socket, approvals (including a hostile server), install files

Outside `cmd/niceday/`:

- `.claude-plugin/marketplace.json`: Claude Code marketplace `nice-day-repo`
- `plugins/niceday/`: Claude Code plugin (skill, MCP server config, SessionStart,
  CwdChanged and SessionEnd hooks in POSIX sh; shared logic in `scripts/lib.sh`).
  Check with `claude plugin validate --strict .` and `sh -n` on every script. Hooks
  must exit 0, print nothing, and never replace or mark done a claim by another owner
- `integrations/`: thin adapters (Herdr plugin, Rex Lua, tmux, Zellij) around
  `integrations/hooks/niceday-hook`; `herdr/bin/niceday-hook` must stay a copy of it.
  Test with `NICEDAY=<built binary> sh integrations/test/run.sh`

## Commands

- `go test -race ./...`
- `go run ./cmd/niceday scan <folder>` (read-only)

## Release

Push a tag such as `v0.1.0`. GitHub Actions builds the binaries that `install.sh`
downloads. Asset names in `release.yml` and `install.sh` must match.

## Rules

- When unsure, the verdict is `review`. Losing work is worse than leaving clutter.
- Every new tow rule needs a test for the case where it must not tow.
- Only `Crush` deletes user data. The one exception is `move`, which removes the
  original after a successful copy when the lot is on another filesystem.
- The server must never be able to send paths or patterns to a node. Remote control
  sends only proposal IDs, approve/deny and a pause flag; the node looks IDs up in
  its own store and rechecks before towing.
- Never run `daemon install` with your real HOME in tests; use a temp HOME. Install
  never loads the service.
- Never run `tow --yes` on real folders to test. Use the test fixtures.

## Gotchas

- Plain `git status` rewrites the index and makes a worktree look recently used. Use
  the `git()` helper, which disables that.
- macOS `/tmp` is a symlink to `/private/tmp`; resolve paths before comparing.
- Deleting a worktree's folder leaves `.git/worktrees/<name>` behind. A tow moves both,
  which is what makes release work.
