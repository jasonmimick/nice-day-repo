# Decisions

ADR-style. Status is `accepted` unless noted. Change a decision by adding a new
entry that supersedes it; do not edit history.

| ID | Decision | Options considered | Why | Cost we accept |
|---|---|---|---|---|
| D-01 | **No command channel to nodes.** The cloud only serves policy and receives reports | Remote tow/release API; agent-style push | OSS invariant I1/I2: a compromised server must not be able to point nodes at paths or delete things | "Release this item" must be done on the node (or a future node-local MCP flow) |
| D-02 | **Reuse the OSS node protocol and token format unchanged** (`/v1/policy`, `/v1/report`, `ndt_<16hex>_<secret>`); tenant found from token id | Tenant in URL path (`/t/<org>/v1/...`); new cloud-only protocol; new node binary | Every existing OSS node joins by changing two settings; no fork of the CLI | Token ids must be unique per cell; the one pre-tenant lookup goes through a `SECURITY DEFINER` function |
| D-03 | **Cells per jurisdiction** (`us`, `eu`), independent stacks, separate hostnames, no global customer DB | One global deployment; global directory routing to regions | Data residency by construction, blast radius per cell, simple to reason about for SOC 2 | Users pick a region URL; an org cannot span regions; moving region is export + re-create |
| D-04 | **Shared schema, `org_id` on every row, Postgres RLS as second wall** | Schema per tenant; database per tenant | Thousands of small orgs; one migration path; RLS catches a forgotten `WHERE org_id` | A bug in RLS policy is cross-tenant; mitigated by tests in `internal/store` that run as the app role. DB-per-tenant can be offered later for very large Enterprise customers |
| D-05 | **No `FORCE ROW LEVEL SECURITY`; app role never owns tables; pre-tenant lookups are owner-run `SECURITY DEFINER` functions** | FORCE RLS + BYPASSRLS role for lookups | Managed Postgres (RDS, Cloud SQL, Azure) does not let us grant BYPASSRLS; verified: with FORCE the lookups would return nothing as a non-superuser owner | The owner role is powerful; it is used only by `cloud migrate` |
| D-06 | **Tokens and keys hashed with SHA-256, compared in constant time** | bcrypt/argon2 | Secrets are 32 random bytes, so brute force is infeasible regardless of hash speed; same as OSS; one PK lookup per node request | None for random tokens. Passwords are never stored (no password login) |
| D-07 | **ECS on Fargate** for AWS | EKS; Lambda; EC2 | See CLOUD.md: least ops for 3 stateless services per cell, per-task IAM, native ALB/WAF/Secrets | No Helm chart yet; add when a customer needs Kubernetes |
| D-08 | **RDS for PostgreSQL 16 Multi-AZ** (+ RDS Proxy) | Aurora PostgreSQL; DynamoDB | Same engine on GCP/Azure/self-hosted (portability), RLS, cheaper at small scale | Aurora's faster failover and storage scaling; revisit above ~5 TB or if failover time matters |
| D-09 | **One image, three roles** (`api`, `ingest`, `worker`) + `migrate` | Microservices | Small team, one build, one version skew to manage; ingest separated at the edge for WAF and scaling | A bad deploy hits all roles; mitigated by rolling deploys and health checks |
| D-10 | **Identity built on libraries**: `github.com/coreos/go-oidc/v3`, `golang.org/x/oauth2`, `github.com/crewjam/saml`; SCIM 2.0 written in-house on stdlib | Buy a broker (WorkOS, Auth0, Cognito) | Customer identity data stays in the cell (residency), no per-connection fees, works self-hosted and air-gapped. SAML signature handling is exactly where not to roll our own XML-DSig | crewjam/saml has had CVEs: pin, watch advisories, fuzz the ACS handler. The `identity.Provider` interface allows a broker adapter later |
| D-11 | **Allowed dependencies** (everything else is stdlib; adding one needs a new entry here) | Frameworks (gin, echo, gorm) | Fewer moving parts, like the OSS CLI; Go 1.22+ `net/http` routing is enough | Some boilerplate |
| | - `github.com/jackc/pgx/v5`: Postgres driver/pool | `database/sql` + lib/pq (maintenance mode) | Maintained, fast, native types | |
| | - `github.com/coreos/go-oidc/v3`, `golang.org/x/oauth2`: OIDC | | Standard, small | |
| | - `github.com/crewjam/saml`: SAML SP | | Only maintained Go SAML SP | See D-10 |
| | - `github.com/beevik/etree`, `github.com/russellhaering/goxmldsig`: transitive deps of crewjam/saml, imported directly by `internal/identity` only (read InResponseTo and check the assertion signature; test IdP signing) | | Already in the build through crewjam | |
| | - Cloud SDKs (`aws-sdk-go-v2`, `cloud.google.com/go/...`, `azure-sdk-for-go`): only under `internal/cloud/<provider>` | | Keeps the rest portable and the import graph honest | |
| | - `github.com/stripe/stripe-go`: only under `internal/billing/stripe` | raw HTTP | Webhook signature + idempotency helpers | |
| D-12 | **Migrations: embedded SQL files + a small in-house migrator** (`internal/store`) | golang-migrate; Atlas | One table of applied versions, `embed.FS`, a lock via `pg_advisory_lock`; no extra dep | We write ~100 lines |
| D-13 | **Audit: append-only Postgres table + per-org hash chain + WORM export** | Amazon QLDB (end of support); S3 only; external SaaS | Queryable in the console, tamper-evident, exportable; Object Lock gives the legal-grade copy | Hash chain serializes audit writes per org (fine at our rates) |
| D-14 | **Async via transactional outbox + `Queue` interface** | Publish directly to SQS in the request | No lost or phantom events when a transaction rolls back | Worker must poll the outbox; small latency |
| D-15 | **Bill per active node per month** | Per seat; per GB reclaimed; per fleet | Matches value (machines kept clean), predictable, easy to meter from reports, maps to Marketplace dimensions | Ephemeral CI runners need stable names per slot (documented) |
| D-16 | **Policy is only the six OSS fields**; org kill switch (`force_observe`) lives outside the policy and only ever lowers `mode` | Richer cloud policy (per-path rules, schedules) | I1. Anything that names paths belongs on the node | Fewer knobs than competitors may show |
| D-17 | **Path privacy at ingest** (`path_mode`: full, hashed, none). Proposed OSS change: node-local `--redact-paths` | Trust TLS only | Paths reveal repo and customer names; some orgs will require it | With `hashed`/`none`, the console cannot show where a review item is; operators look it up on the node |
| D-18 | **Web console: TypeScript + React + Vite SPA**, typed client generated from `api/openapi.yaml`; served from a directory by `cloud api` (`--web-dir`), not `go:embed` | Go `html/template` like the OSS dashboard; htmx | Builder C works in parallel against the contract with a mock server; console grows to many screens | npm toolchain in CI; supply-chain scanning required |
| D-19 | **Rate limits in-process per task + WAF per IP** | Redis/ElastiCache token buckets | No extra datastore per cell/cloud; node traffic is low and steady | Limits are per task, so effective limit is N x tasks; acceptable |
| D-20 | **Roles per org; Enterprise adds fleet-scoped admin/viewer bindings** | Full custom roles | Covers the "CI team manages CI fleet only" ask; one `rbac.Allowed` function | Custom roles later if asked |
| D-21 | **License: keep `cloud/` Apache-2.0, like the CLI** (recommended, see below) | Elastic License 2.0 (ELv2) for `cloud/`; BSL 1.1 with a 4-year Apache change date; proprietary | See "License" below | Anyone may host it; our moat is operating it |
| D-22 | **Easy install first**: AWS CloudFormation quick-create, Azure Bicep "Deploy to Azure", GCP `gcloud run deploy`, `docker compose up`; Terraform as the alternative everywhere | Terraform only | Most buyers' first try is "click and see"; requiring Terraform loses evaluators | Two IaC paths per cloud to keep in step; `make validate-deploy` checks both in CI |
| D-23 | **Same artifacts for hosted SaaS and self-managed**: one image (`ghcr.io/jasonmimick/niceday-cloud`), deploy templates parameterized, `billing` provider `none` when self-managed | Separate SaaS-only code | One product; self-managed is the trust path for regulated buyers | Hosted-only features (Marketplace billing, multi-cell) are config, not forks |
| D-24 | **TLS without a custom domain on the AWS quick-create**: CloudFront in front of the ALB using the `*.cloudfront.net` certificate | HTTP-only ALB; require a domain | Node tokens must never cross plain HTTP; a domain + ACM validation is the biggest install blocker | CloudFront adds a hop and cost; with a domain, the template uses ACM on the ALB and skips CloudFront |

| D-25 | **Supersedes D-24's origin path: CloudFront reaches an internal ALB through a CloudFront VPC origin; WAF is regional on the ALB** | Public ALB as an HTTP custom origin; public ALB with a self-signed cert; CloudFront-scoped WAF | A public HTTP origin sends node tokens in clear text between CloudFront and the ALB; `*.elb.amazonaws.com` cannot get an ACM cert. CloudFront-scoped WAF exists only in us-east-1, but the stack may run anywhere | VPC origins need a recent CloudFront API (cfn-lint must know `AWS::CloudFront::VpcOrigin`); WAF rate rules must use the forwarded IP |
| D-26 | **Separate DB login for the worker (`niceday_worker`) and for retention; api/ingest get only auth lookups** | One app login for every role | The worker functions read every org's outbox payloads and drop partitions; keeping them off the internet-facing logins limits what an injection can reach | Three logins to create and rotate; `cloud migrate` creates them from secrets |

## License (D-21)

| Option | Effect | For | Against |
|---|---|---|---|
| **Apache-2.0 (recommended now)** | Anyone can run, modify, host | Same as the CLI; no confusion in one repo; easiest for enterprise legal and Marketplace review; contributions flow; trust for a tool that deletes files | A cloud provider or competitor could host it |
| ELv2 | Free to self-host; may not offer it as a managed service | Blocks hosted clones; used by Elastic, Airbyte | Not OSI open source; some companies ban non-OSI code; splits the repo's license story |
| BSL 1.1 (change to Apache after 4 years) | Same as ELv2 with a time limit | Converts to open source later | Same objections as ELv2; more legal reading for buyers |

Recommendation: Apache-2.0 for all of `cloud/` today. The value is operating it
(SLA, SOC 2, residency, Marketplace billing, support), not hiding code. If a hosted
clone appears, relicense *future* versions of `cloud/` to ELv2; past releases stay
Apache. Keep the CLI Apache-2.0 forever. Every source file carries the SPDX header
`// SPDX-License-Identifier: Apache-2.0`.

## Open

| ID | Question | Owner |
|---|---|---|
| O-1 | Accept the OSS `--redact-paths` proposal (D-17)? Needs an OSS PR, node-local only | OSS maintainers |
| O-2 | Should `PUT /v1/policy` on the ingest host accept fleet-scoped API keys (compat) or be console-only? Default: accept, audited | Architect |
| O-3 | Self-managed licensing for paid features: support contract only, or a signed license key? Default: support contract only (Apache) | GTM |
| O-4 | `niceday.cloud` and its subdomains are placeholders; the hosted domain is not chosen or registered yet | GTM |
| O-5 | Confirm Cloud Run can pull `ghcr.io` through an Artifact Registry remote repository; otherwise also publish to Docker Hub | Builder B |
