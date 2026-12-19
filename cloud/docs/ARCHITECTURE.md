# Architecture: Nice Day Cloud

Nice Day Cloud is the hosted, multi-tenant fleet server for `niceday`. It speaks the
same node protocol as `niceday serve`, so any OSS node joins it by changing
`--server` and `NICEDAY_TOKEN`. Nothing on the node changes.

Decisions and their alternatives are in [DECISIONS.md](DECISIONS.md). Hosting is in
[CLOUD.md](CLOUD.md). Who builds what is in [PLAN.md](PLAN.md).

## Invariants (inherited from the OSS CLI, never relaxed)

| # | Invariant | Where enforced |
|---|---|---|
| I1 | The server can never send paths, globs or patterns to a node. `GET /v1/policy` returns exactly the six OSS `Policy` fields. | `internal/policy.Policy` has only those fields; `TestPolicyWireFields` |
| I2 | Nodes decide locally. The cloud has no command channel, no remote exec, no "tow this item" call. | No such endpoint exists in `api/openapi.yaml` |
| I3 | A node tows only if policy says `tow` **and** the node runs with `--allow-tow`. The cloud shows both and never claims a node tows when it reports `observe`. | Node side (OSS). Console shows `policy mode` and `reported mode` separately |
| I4 | A node token can only read its fleet's effective policy and report for its own node. The node name comes from the token, never the body. | `internal/fleet` ingest; must-fail tests |
| I5 | Reports may carry only `tow` and `crush` actions. Anything else is 400. | `internal/fleet` |
| I6 | Disk is reclaimed at **crush**, not tow. Metrics say so. | `internal/metrics` |
| I7 | Every tow, crush, policy change, token change, role change and SSO change is in the audit log. | `internal/audit` |

New invariants for multi-tenancy:

| # | Invariant | Where enforced |
|---|---|---|
| T1 | Every tenant-owned row has `org_id`, and every query on it is filtered by `org_id`. | Code review + Postgres row-level security (RLS) as a second wall |
| T2 | No request can name a tenant it does not belong to. The tenant comes from the credential (session, API key, node token), and the `{org}` in a URL must match it. | `internal/identity` middleware |
| T3 | Secrets are stored only as SHA-256 hashes (tokens, keys) or KMS-encrypted ciphertext (SSO client secrets, webhook secrets). Never logged. | `internal/store`, `AGENTS.md` |
| T4 | Audit rows cannot be updated or deleted by the application role. | DB trigger + grants |

## Product scope

| Buyer | Pain | What they get |
|---|---|---|
| Platform / DevEx team, 50-5,000 developers running coding agents | Disks fill, nobody knows which leftovers matter, no record of what was removed | One console for every laptop and dev box, policy rollout, audit trail |
| CI / build infra team | Self-hosted runners accumulate worktrees and temp dirs from agent jobs | Fleets per runner pool, ephemeral node tokens, per-pool policy |
| Agent factories (100-1,000 concurrent agents) | Cleanup at scale, proof that cleanup never lost work | Review backlog per agent type, reclaimed-disk metrics, SIEM feed |
| Security / compliance | "What did the agents and the cleanup tool touch?" | Immutable, exportable, hash-chained audit log; SSO; SCIM |

Out of scope: running agents, remote command execution on nodes, cleaning remote
branches or PRs (a later GitHub App, see DESIGN.md open questions in the OSS repo).

## Free vs paid

| Capability | OSS CLI + `niceday serve` (free, Apache-2.0) | Cloud Free | Cloud Team | Cloud Enterprise |
|---|---|---|---|---|
| scan / tow / release / crush / MCP / claims | yes | yes (on node) | yes | yes |
| Fleet server | self-hosted, one process, JSON state | hosted | hosted | hosted, SLA 99.9% |
| Nodes | unlimited | up to 10 | per node | per node, annual |
| Fleets per org | 1 | 1 | unlimited | unlimited |
| Policy | one global policy | org default | org default + per-fleet override | same |
| Admin identities | one shared admin token | email login, 3 users | email + Google/GitHub OIDC | SAML + OIDC SSO, enforced SSO, SCIM |
| Roles | admin only | owner | owner, admin, viewer | + auditor, fleet-scoped bindings |
| API keys | admin token | - | yes | yes, with expiry policy |
| Node tokens | never expire | rotate/revoke | + expiry, rotation grace | + ephemeral (CI) enrollment |
| History | latest report | 7 days | 90 days | 13 months (metrics), audit retention configurable 1-7 years |
| Audit | `audit.jsonl` on disk | console view | console + CSV | + hash-chain verify, S3/GCS/Blob export, SIEM webhook |
| Data residency | wherever you run it | US | US or EU | US or EU, more on request |
| Billing | - | - | card (Stripe), monthly | invoice or AWS/GCP/Azure Marketplace |

Pricing is a GTM decision; the system meters **active nodes per org per calendar
month** and nothing else (see Billing).

## Tenancy model

```
cell (one region: us, eu)
 └── org            billing, SSO, members, audit chain, data region
      └── fleet     policy override, node namespace, API-key scope
           └── node one OSS `niceday node`; name unique within its fleet
```

| Entity | Key | Notes |
|---|---|---|
| Cell | region code | Independent stack: own DB, keys, buckets. No cross-cell data. |
| Org | UUID, `slug` unique per cell | Region fixed at creation. Moving region = export + re-create. |
| Fleet | UUID, `slug` unique per org | e.g. `laptops`, `ci-linux`, `factory-a` |
| Node | UUID, `name` unique per fleet | Name matches OSS rules: `^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$` |
| User | UUID, email | Global within a cell; joins orgs through `memberships` |

## Node protocol (compatibility)

Nodes call `<server>/v1/policy` and `<server>/v1/report` with `Authorization: Bearer
<token>`. The cloud serves these on a separate ingest host per cell:

```sh
export NICEDAY_TOKEN=ndt_<id>_<secret>        # issued by the console, shown once
niceday node --server https://ingest.us.niceday.cloud --name build-07 --allow-tow ~/code
```

| Endpoint | Credential | Behavior | Same as OSS? |
|---|---|---|---|
| `GET /v1/policy` | node token (or fleet-scoped API key, for scripts) | Effective policy of the node's fleet: exactly `mode, worktree_idle_hours, temp_idle_hours, branch_idle_hours, junk_idle_hours, lot_days`, clamped like the OSS | yes |
| `POST /v1/report` | node token | 4 MiB cap (413), body `node` must be empty or equal the token's node (403), actions only `tow`/`crush` (400), first 500 items kept, 204 on success | yes |
| `PUT /v1/policy` | API key scoped to one fleet, role admin | Sets that fleet's override. Keeps the README's `curl -X PUT` off switch working | yes, different credential |
| `GET /v1/nodes` | API key scoped to one fleet, role viewer+ | Latest report per node, same JSON shape | yes, different credential |
| `GET /healthz` | none | `ok` | yes |

Compatibility details the ingest handlers must honor (checked against
`cmd/niceday/node.go` and `server.go`): the node sends `POST /v1/report` with no
`Content-Type`; `items` is `null` when there is nothing to tow or review; the node
treats any 2xx as success and ignores error bodies; it decodes `/v1/policy` over its
local policy, so all six keys must always be present; it resends unacknowledged
actions with the next report, so actions are deduplicated by (node, lot id, action,
action time); the body's `node` defaults to the host name, so the enrollment command
always passes `--name`.

The tenant is found from the token, not the URL: the 16-hex-char token id is unique
per cell and points to `(org, fleet, node)`. The OSS token format is reused as is,
so OSS nodes need no change. An admin token (non-`ndt_`) is never accepted on the
ingest host.

### Enrollment and token lifecycle

| Operation | How | Effect |
|---|---|---|
| Enroll | Console or `POST .../fleets/{fleet}/nodes {name}` | Creates node + token, returns token once with a copy-paste command |
| Bulk / CI enroll | API key with role `enroller` (fleet-scoped, may only create nodes and tokens) called from runner bootstrap | `expires_in` required (max 7 days) for ephemeral runners |
| Rotate | `POST .../nodes/{node}/rotate {grace_seconds: 0..86400}` | New token; old one valid until grace ends |
| Revoke | `POST .../nodes/{node}/revoke` | All tokens for the node rejected on the next request (no cache) |
| Expire | `expires_at` on token | Rejected after; node shows as `token expired` |
| Delete node | `DELETE .../nodes/{node}` | Revokes tokens, keeps audit and history |

Every token lookup is one primary-key read with no cache, so revocation is immediate,
matching the OSS. Ephemeral runners should reuse a stable name per runner slot
(`ci-linux-03`), since billing counts distinct nodes.

Token formats (all `<prefix><16 hex id>_<base64url 32 random bytes>`, stored as
SHA-256, compared in constant time; high-entropy secrets need no slow hash):

| Prefix | What | Scope |
|---|---|---|
| `ndt_` | node token | one node |
| `ndk_` | API key | org, optionally one fleet; a role; mandatory expiry (max 1 year) |
| `nds_` | SCIM bearer token | org SCIM endpoint only |
| session | opaque cookie, 32 random bytes | user + org, 12 h idle / 7 d absolute |

## Identity and access

| Concern | Design |
|---|---|
| Console login | Email magic link (Free/Team), Google/GitHub OIDC (Team), customer OIDC or SAML 2.0 (Enterprise) |
| SSO routing | Verified email domain -> org SSO connection. Domain verified by DNS TXT record |
| Enforced SSO | Org setting; when on, members can only sign in through the org's connection (owners keep a break-glass magic link, audited) |
| JIT provisioning | Optional on first SSO login, default role `viewer` |
| SCIM 2.0 | `/scim/v2/Users`, `/scim/v2/Groups`; deactivation removes membership and kills sessions within one request; group -> role mapping configured in console |
| Sessions | HttpOnly, Secure, SameSite=Lax cookie; mutations require `Content-Type: application/json` (as the OSS server does) plus an `X-Niceday-CSRF` header echoing a per-session value |
| Machine access | API keys (`ndk_`), role-bound, optional fleet scope, expiry required |
| One org per session | A session belongs to one org. Switching org starts a login for the target org (`POST /auth/login {email, org}`) and meets that org's rules (enforced SSO); it never reuses a session from another org |
| Shared users | `users` is global within a cell and login is by email, so no org can change a user's email (the app role can update only `name`). An IdP or SCIM email change re-links that org's membership to `ensure_user(new email)` |
| IdP trust | An org's OIDC/SAML connection logs users into that org only. JIT provisioning is limited to emails in the org's verified domains; other emails need an existing membership (invite) |

### RBAC

Roles are per org; Enterprise adds fleet-scoped bindings for `admin` and `viewer`. A user whose access is only through fleet bindings has the org role `member`, which grants nothing by itself.

| Permission | owner | admin | viewer | auditor | enroller (key only) |
|---|---|---|---|---|---|
| View fleets, nodes, reports, metrics, review items | yes | yes | yes | yes | - |
| Create/edit/delete fleets | yes | yes | - | - | - |
| Edit org default and fleet policy | yes | yes | - | - | - |
| Enroll, rotate, revoke nodes | yes | yes | - | - | create only |
| View audit log, verify chain | yes | yes | - | yes | - |
| Configure audit sinks / SIEM | yes | yes | - | read | - |
| Manage members, roles, invites | yes | yes (not owners) | - | - | - |
| Manage API keys | yes | yes (role <= admin) | - | - | - |
| Configure SSO, domains, SCIM | yes | - | - | - | - |
| Billing, delete org, transfer ownership | yes | - | - | - | - |

API keys can hold `admin`, `viewer`, `auditor` or `enroller`, never `owner`. A key
cannot create a key with a higher role than its own. Every allow/deny decision goes
through one function, `rbac.Allowed(role, permission)`.

## Policy model

```
effective(fleet) = clamp( org_default  ⊕  fleet_override )
```

| Layer | Fields | Rules |
|---|---|---|
| OSS default | as `defaultPolicy()` in the OSS | Seed for a new org; mode `observe` |
| Org default | all six fields, non-null | |
| Fleet override | each of the six nullable | null = inherit |
| Org kill switch | `force_observe` bool (not a policy field) | When on, every fleet's effective `mode` is `observe`. Audited. |
| Clamp | idle hours 1..87600, lot_days 1..3650, mode in {observe, tow} | Same as OSS `clamp()`; nodes clamp again |

Only these fields exist. There is no field, at any layer, for roots, temp globs,
branch patterns, junk patterns, regenerable lists or agent homes (I1). A new OSS
policy field would need a new cloud release; the cloud never forwards unknown keys.

## Data model (Postgres 16)

Full DDL: [`internal/store/migrations/0001_init.sql`](../internal/store/migrations/0001_init.sql).
It has been applied and checked against Postgres 16 as a non-superuser owner, with
the app role isolated by RLS.

| Table | Key | Purpose |
|---|---|---|
| `orgs` | `id` | Tenant: slug, region, plan, `force_observe`, `path_mode`, `sso_enforced`, `audit_retention_days` |
| `users` | `id`, unique `email` | Person; visible only through memberships of the current org |
| `memberships` | `(org_id, user_id)` | Role (`member` = fleet bindings only), source (invite/scim/sso_jit/signup), SCIM external id, active |
| `fleet_role_bindings` | `(org_id, user_id, fleet_id)` | Enterprise fleet-scoped admin/viewer |
| `org_domains` | `(org_id, domain)` | DNS-verified domains for SSO routing |
| `sso_connections` | `id`, unique `(org_id, kind)` | OIDC/SAML config; client secret as KMS ciphertext |
| `scim_tokens`, `scim_group_roles` | `id` / `(org_id, group_id)` | SCIM bearer tokens (hashed), group -> role |
| `sessions` | `sha256` | Console sessions (hashed cookie), CSRF value, login method |
| `fleets` | `id`, unique `(org_id, slug)` | Fleet |
| `org_policies` | `org_id` | Org default policy: the six OSS fields |
| `fleet_policy_overrides` | `(org_id, fleet_id)` | Nullable six fields |
| `nodes` | `id`, unique `(org_id, fleet_id, name)` | Node, last report time and reported mode |
| `node_tokens` | `id` (16 hex) | `ndt_` hashes, expiry, rotation grace, revocation |
| `api_keys` | `id` (16 hex) | `ndk_` hashes, role, optional fleet, mandatory expiry |
| `node_latest_reports` | `(org_id, node_id)` | Latest totals + items (after path redaction) |
| `report_summaries` | partitioned by month | One row per report: counts and bytes per verdict + lot |
| `node_actions` | partitioned by month | Every tow/crush, with inferred agent |
| `review_items` | `(org_id, node_id, item_key)` | Current review backlog with `first_seen_at` |
| `node_activity` | `(org_id, day, node_id)` | Billing: active nodes |
| `audit_heads`, `audit_events` | `org_id` / `(org_id, seq)` | Hash-chained, append-only audit log |
| `audit_sinks` | `id` | Export targets and progress (`exported_seq`) |
| `outbox` | identity | Transactional outbox for the worker |
| `billing_accounts`, `usage_periods` | `org_id` / `(org_id, period)` | Provider refs, monthly usage |

Database roles:

| Role | Who | Can |
|---|---|---|
| owner (`niceday_owner` or the managed DB's admin) | `cloud migrate` only | DDL; owns tables and the `SECURITY DEFINER` lookup functions |
| `niceday_app` | api, ingest and worker logins | DML under RLS; INSERT/SELECT only on `audit_events`; only `name` on `users`; EXECUTE on the auth and billing lookups |
| `niceday_worker` | worker login only (also in `niceday_app`) | EXECUTE on the cross-org worker functions: `live_org_ids`, `outbox_claim`, `outbox_done`, `ensure_month_partitions`, `drop_month_partitions_before` |
| `niceday_retention` | retention job's own login (`cloud retention`, never granted to the app or worker login) | SELECT/DELETE on `audit_events` rows older than the org's retention; a trigger enforces the age on every delete |

Login roles are created and their passwords set by `cloud migrate up` (running as
the owner) from secrets named in `NICEDAY_API_DB_SECRET`, `NICEDAY_WORKER_DB_SECRET`
and `NICEDAY_RETENTION_DB_SECRET`: logins `niceday_api_login`,
`niceday_worker_login`, `niceday_retention_login`. Every process refuses to start if
its login is a superuser or has `BYPASSRLS`, since either would turn RLS off. The
tenant is set with `SELECT set_config('app.org_id', $1, true)`, not `SET LOCAL`,
because `SET` takes no bind parameters.

## Deployment modes

| Mode | Who runs it | Billing provider | Install |
|---|---|---|---|
| Hosted SaaS | us, multi-cell | stripe / aws_marketplace / invoice | Terraform, multi-account (`infra/aws`) |
| Self-managed | customer, one region | none | CloudFormation quick-create, Deploy to Azure, `gcloud run deploy`, `docker compose up` ([INSTALL.md](../INSTALL.md)) |

Same image and schema in both; see D-23.

## Reporting and metrics

Inputs are the OSS `Report` (totals by verdict plus `lot`, up to 500 tow/review
items, tow/crush actions).

| Metric | Source | Notes |
|---|---|---|
| Disk reclaimed | sum of `bytes` of `crush` actions | Only crush frees disk (I6) |
| Disk impounded | `totals.lot.bytes` latest per node | Reversible |
| Ready to tow | `totals.tow` latest per node | |
| Items towed / crushed | count of actions by type, per day/fleet/node | |
| Review backlog | `review_items` (latest report), count, bytes, age since first seen | Never auto-towed |
| Review backlog by agent | `review_items.agent` (`claude-code`, `cursor`, `codex`, empty = unknown) | From `Item.agent` |
| Towed by agent | `Action` has no agent field; the cloud joins the action's `path` to the node's previous report items | Best effort; `unknown` otherwise |
| Nodes observing vs towing | `report.mode` vs effective policy mode | Shows nodes without `--allow-tow` |
| Stale nodes | no report for 2x expected interval (default 30 min); dropped from active list after 7 days like the OSS | |

Storage: latest report per node (`node_latest_reports`), a summary row per report
(`report_summaries`, partitioned by month), every action (`node_actions`, partitioned
by month) and the current review items (`review_items`, replaced per report but
keeping `first_seen_at`).

**Path privacy.** Reports contain absolute paths, branch names and repo paths from
developer machines. Org setting `path_mode`: `full` (default), `hashed` (store
basename + HMAC-SHA256 of the full path with a per-org key), `none` (store kind,
agent, bytes, reason only). The redaction happens at ingest before any write. Paths
still transit TLS to the cloud; full node-side redaction needs an OSS flag (a
node-local `--redact-paths`, proposed in DECISIONS.md D-17), which keeps I1 intact
because the node decides.

## Audit log

| Property | Design |
|---|---|
| Events | node tow/crush (from reports), policy changes, kill switch, fleet CRUD, node enroll/rotate/revoke/delete, API key create/revoke, member/role changes, SSO/SCIM config, SCIM provisioning, login success/failure, break-glass login, audit sink changes, export failures, billing plan changes |
| Shape | `{org_id, seq, id, time, actor:{type,id,label}, action, target:{type,id}, fleet_id, data, ip, user_agent, prev_hash, hash}` |
| Immutability | Append-only table. App role has INSERT/SELECT only; a trigger rejects UPDATE/DELETE for every role except `niceday_retention` |
| Tamper evidence | Per-org hash chain: `hash = SHA-256(prev_hash ‖ canonical JSON of event)`, where canonical JSON is `encoding/json` of a frozen struct (fixed field order, map keys sorted, times in UTC RFC 3339 with nanoseconds); after retention deletes old rows, verification starts at the oldest kept row's `prev_hash`; `GET .../audit/verify` recomputes a range; chain head included in every export manifest |
| Ordering | Per-org `seq` from `audit_heads` row locked `FOR UPDATE` in the same transaction as the change it records |
| Retention | Default 1 year (Team: 90 days); Enterprise 1-7 years; deletion only by `cloud retention` under its own login, only rows older than retention (enforced by trigger) **and** already exported if a sink exists (enforced by the job) |
| Export to object storage | Worker writes `org=<id>/date=YYYY-MM-DD/<first>-<last>.jsonl.gz` + `manifest.json` (count, first/last seq, chain head, SHA-256 of file) every 5 minutes or 10,000 events, to the customer's bucket: S3 (cross-account role with external ID), GCS (customer grants our service account), Azure Blob (customer-granted managed identity / federated credential). We also keep our own copy in an Object Lock (compliance mode) bucket |
| Customer sink safety | S3 sinks use our role + a per-org external ID. GCS and Azure Blob have no external ID: one org could name a bucket that another org granted us, so a sink stays unverified until the customer writes the sink's `verify_token` to `<prefix>/niceday-verify.txt`; the worker checks it before each export and never writes that name. Webhook URLs must be `https`, and the worker resolves the host and refuses loopback, private, link-local (including `169.254.169.254`) and cloud metadata addresses at every delivery, not only at creation |
| SIEM webhook | JSON lines POSTed in batches, `X-Niceday-Signature: t=<unix>,v1=<HMAC-SHA256(secret, t.body)>`, at-least-once with `id` for dedupe, exponential backoff for 24 h, then the sink is marked failing and an audit event is written. Splunk HEC and Datadog formats as presets |
| Delivery | Transactional outbox: the audit row and an outbox row commit together; workers drain the outbox via the `Queue` interface |

## Billing hooks

| Item | Design |
|---|---|
| Unit | Active node: a node that posted at least one accepted report in the calendar month (UTC) |
| Recording | `node_activity(org_id, node_id, day)` upserted on each report |
| Metering | Worker computes `count(distinct node_id)` per org: daily (for console and Marketplace hourly metering of increments) and at month close |
| Interface | `billing.Provider`: `EnsureCustomer`, `ReportUsage(org, period, activeNodes, idempotencyKey)`, `Portal`, `HandleWebhook`. Implementations: `stripe` (stub, metered price), `awsmarketplace` (stub, `BatchMeterUsage` + SNS entitlement), `invoice` (no-op, for contracts), `noop` (dev) |
| Keys | Read from Secrets Manager at runtime by name; none in code or config |
| Enforcement | At enrollment only: on Free, creating an 11th node returns 402. Reports are never rejected for billing reasons, because they carry audit records of tows and crushes that already happened. Paid plans fail open and alert sales |
| Idempotency | `usage_periods(org_id, period)` unique; idempotency key `org:period:version` |

## Security

| Area | Control |
|---|---|
| Tenant isolation | `org_id` in every query (T1) and RLS on every tenant table using `current_setting('app.org_id')`; the app sets it with `set_config('app.org_id', $1, true)` inside each transaction; unset = no rows. Cross-tenant lookups (token id -> tenant) only through narrow `SECURITY DEFINER` SQL functions (auth: `auth_node_token`, `auth_api_key`, `auth_scim_token`, `auth_session`, `sso_for_domain`, `org_id_for_slug`, `orgs_for_user`, `ensure_user`; billing: `org_for_billing_ref`; worker: `live_org_ids`, `outbox_claim`, `outbox_done`, `ensure_month_partitions`, `drop_month_partitions_before`). Each returns the minimum needed, and the caller then works inside one org's tenant transaction. Worker functions are granted only to `niceday_worker`, never to the internet-facing api/ingest logins. Policies granted to a role also apply to its members, so no app login is a member of `niceday_retention` |
| Tests | For every endpoint: a must-fail test with a credential from another org, a revoked credential, an expired credential, a lower role, and a node token used on an admin endpoint |
| Encryption in transit | TLS 1.2+ at the load balancer, TLS to the DB (`sslmode=verify-full`) |
| Encryption at rest | DB storage, backups, buckets, queues encrypted with a per-cell KMS key; secret columns envelope-encrypted with a KMS data key (`internal/cloud.KMS`) |
| Secrets | DB credentials, Stripe keys, OIDC client secrets for our own Google/GitHub login, webhook signing keys in the cloud secret manager; fetched at start and on rotation; never in env files committed or in images |
| Logging | Structured JSON; a `redact` type for secrets; tokens, cookies, `Authorization` headers and SSO assertions are never logged; tests assert this for the auth paths |
| IAM | One role per service (api, ingest, worker), each with only the actions it uses (worker: S3 put on export prefix, sts:AssumeRole for customer roles with external ID; ingest: no S3 at all) |
| Edge | WAF managed rule sets + rate-based rules per IP; ingest host accepts only `/v1/*` and `/healthz` |
| Rate limits | Per node token: 1 report per 10 s, burst 5. Per API key: 10 req/s, burst 50. Per IP on login: 10/min. Per org: node count cap by plan. 429 with `Retry-After` |
| Input | Body caps (report 4 MiB, others 64 KiB), `DisallowUnknownFields` on admin JSON, OSS node-name regex |
| Headers | Console: strict CSP, `frame-ancestors 'none'`, HSTS |
| Supply chain | `govulncheck` and `npm audit` in CI, image scanning, pinned base image digest, SBOM per release, signed images |

## SOC 2 readiness

| Trust criterion | What exists by design | Still to do (company, not code) |
|---|---|---|
| CC6 logical access | SSO for staff to cloud consoles, MFA, least-privilege IAM, no standing prod DB access (break-glass role, audited) | Access reviews quarterly |
| CC7 operations | CloudWatch alarms, audit log, CloudTrail org trail, GuardDuty | On-call rota, incident runbooks |
| CC8 change management | PR review required, CI tests, Terraform plans reviewed, no manual prod changes | Written change policy |
| CC9 risk / vendors | Vendors: AWS (and GCP/Azure if used), Stripe, email provider | Vendor reviews, DPAs |
| A1 availability | Multi-AZ DB, PITR 35 days, cross-region backup copy in the same jurisdiction, quarterly restore test | DR tabletop |
| C1 confidentiality | Encryption at rest/in transit, path privacy modes, data deletion on org delete within 30 days | Data classification policy |
| Evidence | Terraform + CI history + audit exports are the evidence trail | Compliance automation tool, auditor |

## Data residency

| Rule | Design |
|---|---|
| Region choice | Picked at org creation: `us` (AWS us-east-1, DR us-west-2) or `eu` (eu-central-1, DR eu-west-1) |
| What stays in region | DB, backups, audit exports we keep, logs with customer data, queues |
| URLs | Per-cell hosts: `app.us.niceday.cloud`, `ingest.us.niceday.cloud`, `app.eu...`, `ingest.eu...` (like Datadog sites). No global customer database |
| Global components | DNS, the marketing site, the region picker page, Marketplace fulfillment landing page (forwards to the chosen cell). None stores customer data |
| Cross-region calls | Only billing usage counts (org id + number) to Stripe / Marketplace metering |
| Customer export targets | Customer chooses bucket and region; warned if outside the org's region |
