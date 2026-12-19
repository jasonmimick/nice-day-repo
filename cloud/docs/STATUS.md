# Status

As of 2026-12-19, branch `cloudws-int`. One page: what is proven, what is not, and
how to run the first AWS deploy.

## Built and verified (and how)

| What | How it was verified |
|---|---|
| One product end to end | `make e2e`: throwaway Postgres 16, `cloud migrate up` (creates the three logins), `cloud all` with the local provider and the file mailer; signup by magic link (GET confirm, POST consume), fleet, enroll, the **unmodified OSS** `niceday node --once` reports, observe tows nothing, fleet policy tow makes the node tow, kill switch wins, API key on ingest plus must-fail cases, audit chain verifies, then the production console build served by `cloud all` at 375 px in headless Chrome under the production CSP. Prints `E2E OK` |
| Go code | `go test -race -p 1 ./...` (store, api, identity, fleet, cmd tests start their own Postgres 16; none skip), `go vet`, `gofmt` |
| Console | `npm run gen:check` (types match `api/openapi.yaml`), `lint`, `typecheck`, `test` (38), `build` (no inline script or style) |
| AWS template | `cfn-lint deploy/aws/cloudformation.yaml` |
| Azure template | `bicep lint` and `bicep build` with v0.38.33; output identical to the committed `azuredeploy.json` |
| Terraform | `tofu init -backend=false && tofu validate` and `tofu fmt -check` for `infra/aws`, `infra/gcp`, `infra/azure` (providers from a local mirror) |
| GCP script, CI, compose | `shellcheck`, `actionlint` on every workflow, `docker compose config` |
| Integration layer (`cmd/cloud`) | Unit tests: client IP takes only the right-most hop and ignores a malformed one; console server refuses traversal and dotfiles, never shadows `/api`, `/v1`, `/auth`, `/scim` (wrong method on a route is 405 with `Allow`, unknown path 404 JSON), exact CSP; `/setup` only for `NICEDAY_ADMIN_EMAIL`; SMTP refuses a server without STARTTLS (except loopback); file mailer is 0600 and no mailer logs a link; `NICEDAY_PUBLIC_URL` must be https except loopback; serving roles refuse the owner login |

## Not verified yet

| What | Why it matters | Closes when |
|---|---|---|
| Container image build | `deploy/docker/Dockerfile` has never been built here (no registry or Docker daemon access). The RDS CA bundle is fetched at build time without a pinned checksum | `cloud-release` (or a manual `docker buildx build`) succeeds for amd64 and arm64 |
| Image pull from ghcr.io | A first push creates a **private** GHCR package; ECS, Cloud Run (through the remote repo) and Container Apps pull anonymously | The package is made public once, by hand, after the first push |
| First real deploy, per cloud | No template has run in a real AWS, Google Cloud or Azure account. Linters do not catch IAM, quota, region-availability, KMS key-policy or ordering errors | One clean deploy and delete per cloud (PLAN.md acceptance "One-click AWS", "Azure / GCP / compose") |
| CI first run | `cloud-ci.yml` and `cloud-release.yml` pass `actionlint` but have never run on GitHub | First green run on a PR and on a `cloud-v*` tag |
| `go.sum` against the checksum DB | The sandbox cannot reach proxy.golang.org or sum.golang.org; every `h1:` line was derived from upstream sources but never checked (contract issue A-15) | First CI run with default `GOPROXY`/`GOSUMDB` |
| Client IP behind Cloud Run and Container Apps | Both are configured to trust the right-most `X-Forwarded-For` hop; whether that hop is the client on those platforms is from documentation, not observation | Check `auth.login` audit IPs after the first deploy on each |
| WAF managed rules vs real node reports | `AWSManagedRulesCommonRuleSet` body rules (two are already set to count) may still block some reports with unusual paths | Watch WAF sampled requests on the first deploy |
| Load | M4 (10,000 nodes per 15 min on one medium stack) not run | Load test |

## Open contract issues

From [CONTRACT-ISSUES.md](CONTRACT-ISSUES.md): A-10 (metrics for users with
bindings on several fleets), A-15 (`go.sum` checksum DB, above), C-6 (no org-wide
node list), C-7 (audit CSV is one page), D-4 (no "who am I" for API keys). None
blocks a first deploy.

Known product gaps: only the AWS template has SMTP inputs (`Smtp*`). On GCP, Azure
and Terraform, set up SSO right after `/setup` or add `NICEDAY_SMTP_*` by hand;
otherwise the owner is locked out when the setup session ends (12 h idle, 7 d
absolute), because `/setup` runs once.

## First AWS deploy runbook (CloudFormation quick-create)

Use a sandbox account, not production. Budget ~1 hour and ~$3 for a day of `small`.

1. **Image.** Push a pre-release tag (`cloud-v0.1.0-rc.1`). Check the workflow built
   both architectures, then make the GHCR package `niceday-cloud` public. Check:
   `docker pull ghcr.io/jasonmimick/niceday-cloud:0.1.0-rc.1` without logging in.
2. **Template.** The same workflow uploads the template (with `ImageTag` pinned) to
   the release bucket and prints the Launch Stack URL in its summary.
3. **SMTP (recommended).** In SES (same region): verify a sender identity, create SMTP
   credentials. New SES accounts are in the sandbox: also verify `AdminEmail` as a
   recipient.
4. **Launch.** Open the URL, pick a region, `AdminEmail`, `Size=small`, no domain,
   the `Smtp*` values. Acknowledge IAM, create. Expect 25-35 min.
5. **Watch while it runs.** Stack **Events**; the `MigrateRun` custom resource
   reports failures with the migrate task's exit code (logs: `/niceday/<stack>/app`,
   prefix `migrate`). ECS service events for task start or health-check failures.
6. **Setup.** Confirm the SNS email. From **Outputs**, read `SetupTokenSecret`, open
   `ConsoleURL/setup`, paste it. Then sign out and sign in again by magic link to
   prove mail works before the session matters.
7. **A node.** Create a fleet, enroll a node, run
   `niceday node --once --server <IngestURL>` with the token. Check: report in the
   console, `node.enroll` in the audit log, audit verify OK.
8. **Edge checks.** `curl -sI ConsoleURL` shows the app CSP; `auth.login` audit
   entries show your real IP (not a CloudFront address); WAF sampled requests show
   no blocked node reports.
9. **Teardown.** Update stack with `DeletionProtection=false`, delete. Expect the
   audit bucket, KMS key and final snapshot to remain; delete them by hand.

### Top risks to watch

| Risk | Sign | Response |
|---|---|---|
| Image not pullable (private package, missing arch) | ECS `CannotPullContainerError`; `MigrateRun` fails first | Make the package public; check the manifest list has `linux/arm64` |
| CloudFront VPC origin or its security group rule | Stack waits long on `VpcOrigin`/`Distribution`; 502/504 from CloudFront | ALB SG allows port 80 from the VPC CIDR only; confirm the VPC origin ENIs are in it |
| RDS TLS (`sslmode=verify-full` with the bundled CA) | migrate exits non-zero with a certificate error | Image must contain `/etc/ssl/certs/rds-global-bundle.pem` |
| No mail | Sign-in says "check your email" and nothing arrives; log line `no mailer configured` or `smtp:` errors | Set `Smtp*`, check SES sandbox and sender verification, port 587 egress |
| WAF false positives | 403 on `/v1/report` | Switch the matching rule to count, record it |
| Cost surprise | Public IPv4 per task, WAF, KMS | Delete the stack after the test |

Verdict for this branch: ready for a first **private** AWS test deploy once step 1
(image built, package public) is done. Not ready for customers before that deploy,
the first green CI run and the Azure and GCP deploys.
