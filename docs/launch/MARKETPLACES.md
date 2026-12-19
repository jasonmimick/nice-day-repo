# Marketplaces, registries and lists: Nice Day Repo

Status: prepared 2026-12-19. Nothing here has been submitted and no account has
been made. Owner: Jason.

What gets listed:

- **The CLI** `niceday` (release binaries for macOS and Linux, arm64 and amd64).
- **The MCP server** `niceday mcp [folder...]`, stdio, same binary.
- **The Claude Code plugin** `niceday` in the marketplace `nice-day-repo`
  (`.claude-plugin/marketplace.json`, `plugins/niceday`).
- **The Herdr plugin** in `integrations/herdr`.

## How sure we are

Web searches for this page returned links only, with no page text. So every
"how to submit" detail and every price below comes from memory and is marked
**unverified: check before submitting**. The source links are real search
results: open the link and check the step there before doing it. Facts about
this repo (files, commands, release assets) were checked against the code.

Status values: **ready** (can be submitted once the ship gate in
[GTM.md](GTM.md) passes), **needs v0.2.0 tag** (points at release assets or
`main` content that only exist after the tag), **needs account** (Jason signs up
first), **needs work** (a build step or file we do not have yet).

## Before any listing

1. Merge `ws/final` to `main` and tag `v0.2.0` (see GTM.md ship gate). Every
   install path below reads `main` or the latest release.
2. Check that the release has `niceday-darwin-arm64`, `niceday-darwin-amd64`,
   `niceday-linux-arm64`, `niceday-linux-amd64` and `checksums.txt` (that is
   what `.github/workflows/release.yml` publishes).
3. Set repo description, website and topics (below).

## The table

| # | Channel | What it is | What's needed | File prepared | Submit steps | Cost | Status | Verified? | Source |
|---|---|---|---|---|---|---|---|---|---|
| 1 | Claude Code plugin marketplace (our own) | Users add our repo as a marketplace and install the plugin | `.claude-plugin/marketplace.json` on `main` | Already in repo | None. Users run `/plugin marketplace add jasonmimick/nice-day-repo` then `/plugin install niceday@nice-day-repo` | Free | needs v0.2.0 tag (hooks need a binary with `claim --if-free`) | Repo facts verified | - |
| 2 | Anthropic official plugin directory (`anthropics/claude-plugins-official`) | Anthropic's curated plugin marketplace, shown in `/plugin` | Plugin in a public repo; Anthropic review | `plugins/niceday` (manifest, README, skill, hooks, `.mcp.json`) | Use the submission form or process on the submit page. Point it at `plugins/niceday` in this repo | Free | needs v0.2.0 tag | Process unverified: check before submitting | [submit](https://claude.com/docs/plugins/submit), [repo](https://github.com/anthropics/claude-plugins-official) |
| 3 | Official MCP Registry | The upstream registry many directories and clients read from (GitHub, VS Code and others mirror it) | `server.json`; a package type the registry accepts; `mcp-publisher` CLI; GitHub login for the `io.github.jasonmimick/*` namespace | `server.json` (repo root), `registryType: mcpb` | 1. Build and attach `niceday.mcpb` to the release (see "MCP Registry and binaries"). 2. Put its sha256 in `server.json`. 3. `mcp-publisher login github`. 4. `mcp-publisher publish` | Free | needs work (no `.mcpb` asset yet) | Package types and fields unverified: check before submitting | [package types](https://modelcontextprotocol.io/registry/package-types), [quickstart](https://modelcontextprotocol.io/registry/quickstart.md), [requirements](https://raw.githubusercontent.com/modelcontextprotocol/registry/main/docs/reference/server-json/official-registry-requirements.md) |
| 4 | GitHub MCP Registry (github.com/mcp) and VS Code | GitHub's MCP directory; VS Code's MCP gallery reads from it | Listing in the official MCP Registry (row 3) | `server.json` | Publish to the official registry; GitHub picks it up from there | Free | needs work (row 3) | Unverified: check before submitting | [GitHub blog](https://github.blog/ai-and-ml/github-copilot/meet-the-github-mcp-registry-the-fastest-way-to-discover-mcp-servers/), [how to](https://github.blog/ai-and-ml/generative-ai/how-to-find-install-and-manage-mcp-servers-with-the-github-mcp-registry/) |
| 5 | Smithery | MCP directory and installer | Public GitHub repo; for a local stdio server, a `smithery.yaml` or their newer publish flow | None (format unclear for a non-npm binary) | Sign in with GitHub, add the repo, follow the publish page | Free listing | needs account | Unverified: check before submitting | [publish](https://www.smithery.ai/docs/build/publish.md), [smithery.yaml](https://smithery.ai/docs/config/smithery.yaml) |
| 6 | Glama | MCP directory; awesome-mcp-servers links to it | Public repo; it indexes repos and may ask for a `glama.json` with maintainers to claim the server | None. Optional `glama.json`: `{"$schema": "https://glama.ai/mcp/schemas/server.json", "maintainers": ["jasonmimick"]}` | Add the server on glama.ai, then claim it | Free | needs account | Unverified: check before submitting | [glama.json](https://glama.ai/blog/2025-07-08-what-is-glamajson), [FAQ](https://glama.ai/mcp/faq) |
| 7 | mcp.so | Community MCP directory | Repo URL and short description | Text: use the 50-word description in `list-submissions.md` | Use the Submit button on the site (it opens a GitHub issue or form) | Free | ready | Unverified: check before submitting | [mcp.so](https://mcp.so/?tab=featured) |
| 8 | PulseMCP | MCP directory and newsletter | Repo URL; it also ingests the official registry | Text in `list-submissions.md` | Fill the submit form | Free | ready | Submit page exists (search result); fields unverified | [submit](https://pulsemcp.com/submit) |
| 9 | Cursor MCP directory | Cursor's MCP list, and community lists such as cursor.directory | MCP install config; an "Add to Cursor" link | Config line from README: `{"mcpServers": {"niceday": {"command": "niceday", "args": ["mcp", "/home/me/code"]}}}` | Check Cursor's docs for how its own list takes entries; submit to cursor.directory with the config | Free | ready (after tag) | Unverified: check before submitting | none found |
| 10 | Docker MCP Catalog | Docker's catalog of containerized MCP servers | A Dockerfile and a PR to `docker/mcp-registry` | None | Not a good fit: niceday moves folders on the host, and a container sees only mounted paths. Skip unless someone asks | Free | skip for now | Unverified | [contributing](https://raw.githubusercontent.com/docker/mcp-registry/main/CONTRIBUTING.md), [docs](https://docs.docker.com/ai/mcp-catalog-and-toolkit/catalog/) |
| 11 | Homebrew tap `jasonmimick/homebrew-tap` | `brew install jasonmimick/tap/niceday` | A public repo named `homebrew-tap` with `Formula/niceday.rb` | `packaging/homebrew/niceday.rb`, `packaging/homebrew/update.sh` | 1. Create repo `jasonmimick/homebrew-tap`. 2. `sh packaging/homebrew/update.sh 0.2.0`. 3. Copy `niceday.rb` to `Formula/niceday.rb` there, commit, push. 4. On a Mac: `brew install jasonmimick/tap/niceday && brew test niceday` | Free | needs v0.2.0 tag | Formula syntax checked (`ruby -c`); `update.sh` tested on a fake checksums file; not run in brew | Homebrew tap naming from memory |
| 12 | awesome-claude-code (hesreallyhim) | The main curated Claude Code list | Entry text; they may take submissions by issue form only, not PR | `list-submissions.md` | Follow their CONTRIBUTING; use the issue form if it says so | Free | ready | Unverified: check before submitting | [contributing](https://www.mintlify.com/hesreallyhim/awesome-claude-code/contributing) |
| 13 | awesome-mcp-servers (punkpeye) | Largest MCP server list | PR with one line in the right category, in their format | `list-submissions.md` | Fork, add the line, open PR with the prepared text | Free | ready | Unverified: check before submitting | [repo](https://github.com/punkpeye/awesome-mcp-servers) |
| 14 | Other lists (appcypher/awesome-mcp-servers, jqueryscript/awesome-claude-code, awesome-cli-apps, awesome-go later) | Smaller or broader curated lists | PR per list | `list-submissions.md` | One PR each, a day apart | Free | ready (awesome-go: needs work, see file) | Unverified | [appcypher](https://github.com/appcypher/awesome-mcp-servers), [jqueryscript](https://github.com/jqueryscript/awesome-claude-code) |
| 15 | Herdr marketplace | Herdr lists repos with the `herdr-plugin` GitHub topic | Topic on the repo; `integrations/herdr/herdr-plugin.toml` (index finds manifests in subfolders, per DESIGN-integrations.md) | `integrations/herdr/` | Run the plugin in a real Herdr first, then add the `herdr-plugin` topic. Consider bumping the manifest `version` from `0.1.0` to `0.2.0` | Free | needs work (not yet run in Herdr) | From Herdr docs read earlier (DESIGN-integrations.md); not rechecked | [llms.txt](https://herdr.dev/llms.txt) |
| 16 | GitHub topics | Topic pages and GitHub search | Repo settings | List below | Settings > About > Topics | Free | ready | Verified (standard GitHub feature) | - |
| 17 | AWS Marketplace (cloud edition) | Sell or list software to AWS customers | Prerequisites only; see "Cloud marketplaces" | None | Not now | Free to list; AWS takes a fee on paid sales | needs account, needs a product | Unverified | [seller guide](https://docs.aws.amazon.com/marketplace/latest/userguide/user-guide-for-sellers.html), [eligibility](https://docs.aws.amazon.com/marketplace/latest/userguide/seller-eligibility.html) |
| 18 | Azure Marketplace (cloud edition) | Microsoft's commercial marketplace | Partner Center account, Microsoft AI Cloud Partner Program | None | Not now | Free to list; fee on paid sales | needs account, needs a product | Unverified | none found |
| 19 | Google Cloud Marketplace (cloud edition) | Google's marketplace | Producer Portal access, a Google Cloud partner account | None | Not now | Free to list; fee on paid sales | needs account, needs a product | Unverified | none found |

## Top 5, in order

1. **Our own plugin marketplace** (row 1). Already built; costs nothing; it is
   the install line in the README.
2. **Anthropic plugin directory** (row 2). Biggest reach for group 1 and 2 in
   GTM.md, and the plugin is the most complete integration we have.
3. **awesome-mcp-servers and awesome-claude-code** (rows 12, 13). Cheap, read by
   exactly the people who run agents, and other directories scrape them.
4. **Official MCP Registry** (row 3). Feeds GitHub, VS Code and several
   directories at once. Needs the `.mcpb` build step first.
5. **Homebrew tap** (row 11). A familiar install line for people who will not
   pipe `curl` to `sh`.

PulseMCP, mcp.so and Glama are quick form fills; do them on the same day as the
awesome-list PRs.

## MCP Registry and binaries

`server.json` is in the repo root. **It is a draft: `fileSha256` is 64 zeros and
`niceday.mcpb` does not exist yet. Do not run `mcp-publisher publish` until both
are real.** Fields to check against the live schema
(unverified: check before submitting):

- `name` is `io.github.jasonmimick/nice-day-repo`. The `io.github.<user>/`
  namespace is proved by `mcp-publisher login github`.
- `$schema` uses the `2025-09-29` schema URL. Run `mcp-publisher init` in a temp
  folder and copy its `$schema` if it is newer.
- `description` is 84 characters (the registry limit is about 100).
- The registry does not take bare binaries from GitHub releases as far as we
  know. Its package types are npm, PyPI, NuGet, OCI (Docker) and MCPB. The
  `mcpb` type points at a `.mcpb` bundle on a GitHub release with a
  `fileSha256`. So `server.json` lists
  `https://github.com/jasonmimick/nice-day-repo/releases/download/v0.2.0/niceday.mcpb`
  with a placeholder sha256 of 64 zeros.

To make it real (not done here, because it changes the release and was not
tested):

1. Add a step to `.github/workflows/release.yml` that runs the MCPB tool
   (`npx @anthropic-ai/mcpb pack`) on a folder with a `manifest.json` of server
   type `binary` and the four binaries, and uploads `niceday.mcpb` with the
   release. One bundle can carry per-platform binaries (unverified).
2. Put that file's sha256 in `server.json` `fileSha256`, and set `version` and
   the URL to the tag.
3. `mcp-publisher publish`.

Simpler alternatives: skip the registry and rely on the plugin directory and
the awesome lists, or publish an npm wrapper package (more to maintain; not
recommended).

The `packageArguments` in `server.json` (`mcp`, then optional folders) match
`niceday mcp [folder...]`. With no folder, niceday uses `roots` from
`~/.niceday/config.json`, else the current folder.

## GitHub topics

Up to 20. Suggested: `ai-agents`, `git-worktree`, `claude-code`,
`claude-code-plugin`, `codex`, `cursor`, `cli`, `mcp`, `mcp-server`, `git`,
`cleanup`, `disk-space`, `developer-tools`, `golang`. Add `herdr-plugin` only
after the Herdr plugin has run in a real Herdr.

## Plugin icon

Not added. We could not confirm from the manifest reference that
`plugin.json` or `marketplace.json` takes an icon field, and an unknown field
could fail validation. Check the
[manifest reference](https://code.claude.com/docs/en/plugins/manifest-reference)
and add one later if it is supported. `docs/logo.svg` is the image to use.

## Cloud marketplaces (prerequisites only)

There is no hosted "cloud edition" today. The fleet server (`niceday serve`) is
self-hosted, free and Apache-2.0. Listing on a cloud marketplace only makes
sense once there is something to deploy or sell (for example a fleet server
image or a managed service). What each would need (unverified: check before
starting):

- **All three:** a legal entity, a support email and URL, a privacy policy and
  terms (EULA), tax and bank details for paid listings, and a deployable
  artifact (container image, VM image, or a SaaS endpoint with their billing
  integration).
- **AWS Marketplace:** an AWS account registered as a seller in the AWS
  Marketplace Management Portal; free and BYOL listings have lighter
  requirements than paid ones.
- **Azure Marketplace:** a Partner Center account enrolled in the Microsoft AI
  Cloud Partner Program; a commercial marketplace offer (container, VM or SaaS).
- **Google Cloud Marketplace:** Google Cloud partner enrollment and access to
  the Producer Portal; a GCP project to host the listing.
