# Nice Day Repo v0.2.0

v0.1.0 was a CLI you ran yourself. v0.2.0 is the version agents call: claims, an
MCP server, a Claude Code plugin, hooks for other harnesses, and a daemon that
waits for a person's approval. The safety rules are stricter too.

## New

### Agents call it

- **Claims.** `niceday claim <path> --by <agent> [--ttl 24h]` keeps a path (and
  everything under it) while the claim lasts. `niceday done <path>` lets it be towed
  after 1 hour idle instead of the usual idle time, with every safety check.
  `niceday claims [--json]` lists them. Claims live in `~/.niceday/claims`.
- **Owner checks.** `claim --if-free` and `done --by X --if-owner` check the owner
  and write in one step under a lock. A refusal changes nothing and exits 3.
- **MCP server.** `niceday mcp [folder...]`: tools `scan`, `lot`, `claim`, `done`,
  `tow`, `release` over stdio. No crush tool, no towing of `review` items, and
  nothing outside the folders it was started with.
- **Claude Code plugin** (marketplace `nice-day-repo`, plugin `niceday`): the MCP
  server, a `/niceday` skill, and hooks that claim the linked worktree on
  `SessionStart` and `CwdChanged` and mark it done on `SessionEnd`.
- **Integrations** (`integrations/`): `niceday-hook` for any harness, a Herdr
  plugin, Rex Lua actions and watcher, tmux and Zellij key bindings.

### Finds more

- `--agents` (or `scan_agent_homes: true`) also looks where Claude Code, Cursor and
  Codex keep worktrees: `~/.claude/worktrees`, `~/.claude-worktrees`,
  `~/.cursor/worktrees`, `$CODEX_HOME/worktrees`. Every item names the agent behind
  it (the `AGENT` column, `agent` in JSON).

### Runs unattended

- `niceday daemon [folder...]` scans on a schedule (`--every 1h`) and proposes
  tows. It tows only what is approved, unless started with `--auto-tow`. With
  `--crush` it also crushes expired lot entries. `--once` runs one cycle. It needs
  folders (named, or `roots` in the config); it never falls back to the current
  folder.
- `niceday ctl status|proposals|approve|deny|release|pause|resume|scan` controls it
  over `~/.niceday/niceday.sock` (owner-only; peer user checked on Linux).
- `niceday daemon install [folder...]` writes a launchd agent or systemd user
  unit and prints how to start it. It never starts it. `daemon uninstall` removes
  it.

### Fleet

- Per-node tokens: `niceday token add|list|revoke <name>`. A node token can only
  read policy and its own directives and report for its own node. Revocation needs
  no restart.
- Approver tokens (`token add <name> --role approver`) for people who approve or
  deny proposals on the dashboard. The dashboard works on a phone.
- `serve --tls-cert --tls-key` serves HTTPS. `node --ca-cert` trusts a private CA.
  Plain HTTP on a non-loopback address prints a warning.
- A daemon with `--server` reports proposals. The server sends back only proposal
  IDs, approve or deny, and a pause flag, never paths.
- Request size limits and timeouts. The audit log records who acted.

### Safety

- Worktrees with files marked assume-unchanged or skip-worktree (and so every
  sparse checkout) go to review.
- Ghosts are towed only if the folder is gone, git agrees, and no `.git` file
  anywhere niceday looks points to the registration (a moved worktree).
- Scratch files respect `.niceday-keep` up to the repo root and processes working
  in their folder.
- Every tow, release and crush on a machine goes to `~/.niceday/audit.jsonl`.
- git runs with `LANGUAGE` cleared as well as `LC_ALL=C`, so translated output
  can't change verdicts.

### Docs

The README has been rewritten around "curl brings it in. niceday takes it out." and a
paste-in prompt for agents. New docs: [SAFETY.md](SAFETY.md),
[DESIGN-integrations.md](DESIGN-integrations.md), [COMPARISON.md](COMPARISON.md), a
launch kit in `docs/launch/`, and a landing page in `site/`.

## Upgrade notes

- Reinstall with the same line: `curl -fsSL .../install.sh | sh`. It replaces
  `~/.local/bin/niceday`. The lot format is unchanged; v0.1.0 lot entries can still
  be released and crushed.
- Some items that v0.1.0 towed now go to **review**: worktrees with hidden
  (skip-worktree or assume-unchanged) files, sparse worktrees, and ghosts whose
  folder still exists or that might belong to a moved worktree. This is on purpose.
- New files under `~/.niceday`: `claims/`, `audit.jsonl`, and for the daemon
  `proposals.json`, `daemon.json`, `daemon.log`, `daemon.lock`, `niceday.sock`
  and, with `daemon install --server`, `token`.
- Fleet: nodes that use the admin token keep working. To move a node to its own
  token, run `niceday token add <node>` on the server (in its data folder, or with
  `--dir`), set the printed token as `NICEDAY_TOKEN` on the node, and run it with
  `--name <node>`. The server data folder gains `tokens.json` and `control.json`.
- Update the server before the nodes. A v0.1.0 server rejects report fields it
  does not know, so it may refuse reports from v0.2.0 nodes. A v0.2.0 server
  accepts reports from v0.1.0 nodes.
- The plugin's hooks need v0.2.0 (`claim --if-free`, `done --if-owner`). With an
  older binary they do nothing.

## Known limits

- Squash-merged branches are not detected as merged, so they are kept. Remote
  branches and pull requests are not touched.
- "In use" means a process's working directory, not open files.
- A worktree moved outside the folders niceday searches, without
  `git worktree repair`, isn't found, so its ghost can be towed. The folder itself
  is not touched.
- `scan` and `tow` include agent temp folders such as `/tmp/claude-<uid>/...`
  whichever folder you name. MCP does not.
- The Herdr, Rex and Zellij adapters follow those products' docs and are tested
  with stand-ins, but have not run inside the real products. Some event fields are
  guessed (see each README).
- macOS: the control socket relies on folder permissions; peer credentials are not
  checked. The launchd plist has not been loaded on a real Mac in this release
  cycle.
- Fleet: one process with JSON state, one admin token, no SSO, no mutual TLS, no
  rate limiting, node tokens never expire.
- Proposal expiry uses the machine's clock.
- macOS and Linux only.

## Pre-tag checklist (Jason)

Done on `ws/final` in review (2026-12-19), Linux amd64, Go 1.24:

- [x] `gofmt -l .` is empty; `go vet ./...` and `GOOS=darwin go vet ./...` pass
- [x] `go test -race -count=1 -p 1 ./...` passes
- [x] `integrations/test/run.sh` passes under dash and bash
- [x] `claude plugin validate --strict .` and `plugins/niceday` pass; `sh -n` on
      every hook script
- [x] Every command run against throwaway fixtures with a temp HOME: scan
      (with and without `--agents`), tow, lot, release, crush, claim/done with
      `--if-free`/`--if-owner`, claims, mcp, serve with TLS, token add/list/revoke,
      node `--once`, daemon `--once`, daemon with ctl, daemon install/uninstall
- [x] install.sh tested against locally built release assets named as in
      `release.yml` (install, and refusal on a bad checksum)
- [x] Site checked at 375 px in headless Chrome: no horizontal overflow
- [x] systemd unit passes `systemd-analyze verify`

Still to do:

- [ ] Merge `ws/final` into `main` (install line, marketplace and Pages read `main`).
- [ ] Check that CI (`test` workflow, ubuntu and macOS) is green on `main`.
- [ ] Run `actionlint` on `.github/workflows/` (it was not available in review).
- [ ] On a Mac: `niceday daemon install ~/some-test-folder`, then
      `plutil -lint ~/Library/LaunchAgents/io.github.jasonmimick.niceday.plist`,
      load it, `niceday ctl status`, then `niceday daemon uninstall`.
- [ ] Install the plugin in a real Claude Code session from the merged `main`:
      `/plugin marketplace add jasonmimick/nice-day-repo`,
      `/plugin install niceday@nice-day-repo`; check `/mcp` shows the server and
      that a session in a linked worktree shows up in `niceday claims`.
- [ ] Tag: `git tag -a v0.2.0 -m "v0.2.0" && git push origin v0.2.0`.
- [ ] After the release workflow finishes: confirm the release has the four
      binaries and `checksums.txt`, then on a clean machine run the install line
      and check that `niceday version` prints `niceday v0.2.0`.
- [ ] Replace the generated release notes:
      `gh release edit v0.2.0 --notes-file docs/RELEASE-v0.2.0.md`.
- [ ] Then the launch steps in [launch/GTM.md](launch/GTM.md).
