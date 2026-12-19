# Handoff: overnight build, 2026-12-18 to 19

Two branches hold all the work. Nothing is on `main`, nothing is tagged,
nothing was posted, submitted, paid for or deployed.

| Branch | What | Head |
|---|---|---|
| `market-positioning` | Free CLI v0.2.0, plugin, integrations, docs, launch and marketplace kits | the commit that adds this file |
| `cloud` | Nice Day Cloud (open-core enterprise edition) in `cloud/` | `ba9b9ee` |

Every piece was built by one agent and reviewed by a second; final passes were
done by reviewers who had not seen the work.

## Free CLI (`market-positioning`)

Built since v0.1.0 (details: [RELEASE-v0.2.0.md](RELEASE-v0.2.0.md)):

- Agent coverage: `--agents` finds Claude Code, Cursor and Codex worktree homes; items labelled by agent.
- Claims: `claim`, `done`, `claims`; atomic `--if-free` / `--if-owner` (exit 3 on refusal).
- MCP server: `niceday mcp` (scan, lot, claim, done, tow, release; no crush; folder-confined).
- Claude Code plugin: `plugins/niceday` + `.claude-plugin/marketplace.json` (skill, MCP, SessionStart/CwdChanged/SessionEnd hooks).
- Headless: `niceday daemon` (launchd/systemd user service), `niceday ctl` over a 0600 socket, remote approve/deny/pause from the dashboard by proposal ID only.
- Fleet: per-node and approver tokens, built-in TLS, request limits, server and local audit logs.
- Safety: hidden git changes, moved/copied worktrees, stricter ghosts, scratch keep/in-use, unreadable claims stop tows. See [SAFETY.md](SAFETY.md).
- Integrations: `integrations/` (generic hooks, Herdr, Rex, tmux, zellij).
- Docs: README rewrite ("curl brings it in. niceday takes it out."), SAFETY, COMPARISON, DESIGN updates.
- Launch: `docs/launch/` (GTM, two blog posts, posts, MARKETPLACES, PAID, list-submissions), `site/` + Pages workflow, `server.json` (draft), `packaging/homebrew/`.

Verified: gofmt, go vet (linux + darwin), `go test -race -p 1 ./...`, `integrations/test/run.sh` (dash, bash), `claude plugin validate --strict`, install.sh against local release-layout assets, every command run on throwaway fixtures.

Not verified: CI on `main`, launchd on a real Mac, a real Claude Code plugin session, Herdr/Rex/Zellij inside the real products, actionlint (couldn't install), every marketplace step and price (marked "unverified").

## Cloud edition (`cloud` branch, `cloud/`)

Start with [cloud/docs/STATUS.md](https://github.com/jasonmimick/nice-day-repo/blob/cloud/cloud/docs/STATUS.md) (built vs unverified, AWS first-deploy runbook, top risks).

- Control plane (Go, Postgres with RLS), identity (magic link, OIDC, SAML, SCIM, RBAC, API keys), web console (React, phone-first), providers (local, AWS, GCP, Azure).
- Installers: CloudFormation quick-create, Deploy to Azure (Bicep), GCP `deploy.sh`, Terraform (aws/gcp/azure), Docker Compose.
- `make e2e` passes: signup, fleet, enroll, unmodified OSS `niceday node`, policy, kill switch, audit verify, console in headless Chrome at 375px.
- Verdict: ready for a private AWS test deploy, not for customers. Never deployed; container image never built; go.sum not yet checked against the checksum DB (CI will).
- Open contract issues: `cloud/docs/CONTRACT-ISSUES.md` (none blocking). GCP/Azure/Terraform still lack SMTP inputs.

## Only Jason can do these

1. Release v0.2.0: merge `market-positioning` to `main`, CI green (Ubuntu + macOS), one real plugin session, `daemon install` on a Mac, then tag `v0.2.0`. Checklist in [RELEASE-v0.2.0.md](RELEASE-v0.2.0.md). Upgrade fleet servers before nodes.
2. GitHub Pages: Settings > Pages > Source: GitHub Actions, then run the workflow.
3. Marketplaces and lists: [launch/MARKETPLACES.md](launch/MARKETPLACES.md); the MCP Registry needs a `.mcpb` build step first and `server.json` must not be published as is.
4. Launch posts: [launch/GTM.md](launch/GTM.md), [launch/posts.md](launch/posts.md). Paid: [launch/PAID.md](launch/PAID.md) (recommendation: organic first, then a $500 test).
5. Cloud first deploy: release workflow prerequisites (S3 bucket, OIDC role), tag `cloud-v*`, make the GHCR package public, then AWS quick-create per STATUS.md.
6. Network allowlist (optional): proxy.golang.org, sum.golang.org, releases.hashicorp.com and aka.ms were blocked in the build sandbox; allow them in Settings > Capabilities if future runs need them.

## Notes for the next agent

- Read `AGENTS.md` first; rules there are binding (when unsure, review; never `tow --yes` on real folders).
- The cloud module needs Go 1.25 (`go 1.25.0` in `cloud/go.mod`); the CLI is Go stdlib only.
- Avoid repeated permission prompts: prefer repo knowledge and WebSearch; batch any WebFetch work.
- Leftover worktree branches `ws/*`, `cloudws-*`, `cloud/*` are merged; they were never pushed and can be ignored.
