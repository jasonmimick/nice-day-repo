# Nice Day Repo: guide for agents

`niceday` finds what coding agents leave behind (worktrees, branches, temp folders,
scratch files), moves it to a reversible impound lot, and deletes it after a holding
period. One Go binary, standard library only. The same binary is the local CLI, the
fleet node and the fleet server.

Read [docs/DESIGN.md](docs/DESIGN.md) before changing a verdict rule.
[docs/DESIGN-integrations.md](docs/DESIGN-integrations.md) is the draft plan for MCP and
product integrations; none of it is built.

## Scope

The product is for machines that run agents unattended: build servers and CI runners.
The free tool on `main` is what we ship. The `market-positioning` and `cloud` branches
(MCP server, approvals daemon, terminal integrations, hosted console) are parked. Don't
merge from them or build on them unless Jason asks.

## Layout (`cmd/niceday/`)

- `policy.go`: config, defaults, safety minimums
- `git.go`: git calls
- `scan.go`: classification (tow, review, keep)
- `lot.go`: tow, release, crush
- `disk.go`: disk limit (early crush when the disk is nearly full)
- `node.go`, `server.go`, `dashboard.html`: fleet
- `niceday_test.go`: tests against real git repos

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
- The server must never be able to send paths or patterns to a node.
- Never run `tow --yes` on real folders to test. Use the test fixtures.

## Gotchas

- Plain `git status` rewrites the index and makes a worktree look recently used. Use
  the `git()` helper, which disables that.
- macOS `/tmp` is a symlink to `/private/tmp`; resolve paths before comparing.
- Deleting a worktree's folder leaves `.git/worktrees/<name>` behind. A tow moves both,
  which is what makes release work.
