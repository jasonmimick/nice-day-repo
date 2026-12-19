# Build plan: 4 parallel builders

All paths are relative to `cloud/` (the Go module
`github.com/jasonmimick/nice-day-repo/cloud`), except `.github/` at the repo root.

## File ownership

A builder edits only files it owns. Anything else is a request to its owner.

| Builder | Owns | Does not touch |
|---|---|---|
| **A: control plane (Go)** | `cmd/cloud/**`; `internal/{store,fleet,api,audit,metrics,billing,ratelimit}/**` except the frozen files below; `internal/store/migrations/*_a_*.sql`; `mk/a.mk` | `internal/identity/**`, `internal/cloud/<provider>/**`, `web/**`, `infra/**`, `deploy/**` |
| **B: platform (infra + deploy + cloud adapters)** | `infra/{aws,gcp,azure,modules}/**`; `deploy/aws/cloudformation.yaml`; `deploy/gcp/{deploy.sh,TUTORIAL.md}`; `deploy/azure/{main.bicep,azuredeploy.json}`; `deploy/compose/compose.yaml`; `deploy/docker/Dockerfile`; `internal/cloud/{aws,gcp,azure,local}/**`; `../.github/workflows/cloud-*.yml`; `mk/b.mk` | Go outside `internal/cloud/<provider>`, `web/**` |
| **C: web console** | `web/**` (React + TypeScript + Vite, D-18); `mk/c.mk` | Go code, `api/openapi.yaml` (request changes) |
| **D: enterprise identity** | `internal/identity/**` except the frozen files below; `internal/store/migrations/*_d_*.sql`; `mk/d.mk` | Fleet, policy, report, audit internals |

### Frozen contracts (this commit)

Change only by a PR that touches nothing else, approved by every builder it affects.

| File | Defines | Implemented by |
|---|---|---|
| `api/openapi.yaml` | Every HTTP route, schema and error | A (fleet, policy, nodes, reports, metrics, audit, sinks, org, billing), D (setup, auth, `/api/v1/me`, SCIM, members, invitations, API keys, SSO, domains, SCIM tokens), C (client) |
| `internal/store/migrations/0001_init.sql` | Schema, RLS, roles, lookup functions | A, D (new migrations only, never edit 0001) |
| `internal/tenant/tenant.go` | `OrgID`, `FleetID`, `NodeID`, `WithOrg`, `Org` | all Go |
| `internal/store/store.go` | `DB`, `Tx`, `Row`, `Rows`, `Migrations` | A implements; D uses |
| `internal/policy/policy.go` | `Policy` (six OSS fields), `Override`, `Clamp`, `Effective` | done; A uses |
| `internal/fleet/wire.go` | OSS wire types, `NodeIdentity`, `fleet.Store` | A |
| `internal/tokens/tokens.go` | `ndt_`/`ndk_`/`nds_` generate, parse, hash, compare | done; A and D use |
| `internal/redact/redact.go` | `redact.Secret` | done; all |
| `internal/cloud/cloud.go` | `ObjectStore`, `Secrets`, `KMS`, `Queue`, `Provider` | B implements; A and D use |
| `internal/identity/identity.go` | `Principal`, `Principal.Can`, `Authenticator`, `Middleware`, `WithPrincipal`, `From` | D implements; A uses |
| `internal/identity/rbac/rbac.go` | Role/permission table, `Allowed`, `CanGrant`, `KeyRole` | done; D owns the tests |
| `internal/audit/audit.go` | `Event`, `Actor`, `Appender`, `Verifier`, `Sink`, `Stored` | A implements; D calls `Appender` |
| `internal/billing/billing.go` | `Provider`, `Usage` | A |
| `internal/metrics/metrics.go` | `Reader`, `Query`, `Summary`, `Point` | A |
| `docs/*.md`, `README.md`, `AGENTS.md`, `INSTALL.md`, `Makefile` | Design, rules, targets | architect; builders add targets in `mk/<letter>.mk` |

### Shared-file rules

| File | Rule |
|---|---|
| `go.mod`, `go.sum` | Any Go builder may add a require for a dependency already allowed in DECISIONS.md D-11. On conflict: rebase, `go mod tidy`, re-run `make test` |
| Migrations | New files only: `<YYYYMMDDHHMM UTC>_<a|d>_<what>.sql`. Every new tenant table gets `org_id`, an RLS policy and a case in `internal/store/testdata/rls_check.sql` (owner: A; D sends cases by PR) |
| `Makefile` | Includes `mk/*.mk`; each builder edits only its own `.mk` |

## Interfaces between builders

| From | To | Interface | Notes |
|---|---|---|---|
| D | A | `/api/v1/orgs/{org}` PATCH is A's; `sso_enforced` is not in it and is set only through D's `PUT .../sso`. Route patterns must not overlap: Go's mux panics on a duplicate, which the wiring test catches | |
| D | A | `identity.New(Config, store.DB, cloud.KMS, cloud.Secrets, audit.Appender) (*identity.Service, error)` with `Middleware() identity.Middleware` and `Routes(*http.ServeMux)` | D adds `internal/identity/service.go` (D-owned). A's `cmd/cloud` wires it: `svc.Routes(mux)`, then `api.Routes(mux, svc.Middleware())` |
| A | D | `store.DB`, `audit.Appender`, and `store.Bootstrap(ctx, tx, store.OrgInput) error` (A adds by M1: inserts `orgs`, `org_policies` defaults, `audit_heads`) | D's `/setup` and signup call `Bootstrap` |
| B | A, D | `cloud.Provider` from `internal/cloud/<name>.New(ctx) (cloud.Provider, error)` selected by `NICEDAY_CLOUD` | `local` first (M1) so A and D can test without a cloud |
| A, D | C | `api/openapi.yaml` | C generates a typed client (`openapi-typescript`) and runs against a mock server until the real API lands |
| A | B | Container contract: one image, `cloud <role>` (`api`, `ingest`, `worker`, `retention`, `migrate up`, `all`), listens on `NICEDAY_ADDR` (default `:8080`), `GET /healthz`, env names listed in CLOUD.md "Container contract", `cloud migrate up` is idempotent and creates the three DB logins, processes refuse superuser or `BYPASSRLS` logins | B's templates depend only on this |
| B | all | `deploy/compose/compose.yaml`: `cloud all` + Postgres 16 for local runs, app on a non-superuser login | `make db-check` only needs any Postgres 16 superuser URL |

Until a dependency lands, each builder codes against the interface with an in-memory
fake in its own `_test.go` files.

## Milestones

| | A: control plane | B: platform | C: console | D: identity |
|---|---|---|---|---|
| **M1** | pgx `store.DB` + migrator; `Bootstrap`; ingest `/v1/policy`, `/v1/report` passing the OSS compatibility test (below); `audit.Appender` with hash chain | `Dockerfile` (distroless, non-root, multi-arch); `compose.yaml`; `internal/cloud/local`; CI: build, test, vet, `make db-check`, image to ghcr | App shell, routing, login screens, fleets and nodes lists against mock | `session` (cookies, CSRF, magic links), middleware, `/setup`, API keys, `rbac` tests through HTTP |
| **M2** | Console API: fleets, policy (org + override + kill switch), nodes (enroll/rotate/revoke), reports, review items, metrics; compat `PUT /v1/policy`, `GET /v1/nodes`; rate limits | `deploy/aws/cloudformation.yaml` (quick-create, sizes, CloudFront when no domain); `infra/aws` Terraform; `internal/cloud/aws` | Node enroll flow (token shown once + command), policy editor showing override vs effective, review backlog by agent, metrics | `oidc` (customer IdPs + Google/GitHub), domain verification, SSO routing |
| **M3** | Audit list/verify/CSV, sinks (S3/GCS/Blob via `cloud.ObjectStore`), SIEM webhook, outbox worker, partitions, retention job; billing `noop`, `stripe` stub, `awsmarketplace` stub | `deploy/azure/main.bicep` + `azuredeploy.json`, `deploy/gcp/deploy.sh` + tutorial; `infra/gcp`, `infra/azure`; `internal/cloud/gcp`, `azure`; release job publishing the CFN template to S3 | Audit log + verify, sinks, members, API keys, SSO settings, billing page | `saml`, `scim` (Users, Groups, group -> role), enforced SSO, JIT, fleet role bindings |
| **M4** | Load test: 10,000 nodes every 15 min against one medium stack; path_mode redaction | Multi-region DR runbook, WAF tuning, alarms, Marketplace listing assets | Accessibility, empty states, error states | Fuzz SAML ACS, session fixation tests, SCIM conformance (Okta, Entra ID) |

## Acceptance tests (definition of done)

| Test | Owner | Pass when |
|---|---|---|
| OSS compatibility | A | The unmodified OSS binary (`go build ../cmd/niceday`) runs `niceday node --once --server <ingest> ...` with a cloud-issued `ndt_` token: policy fetched, report stored, a towed item appears in `node_actions` and the audit log. A token from another org, a revoked token and an expired token get 401; a body naming another node gets 403 |
| Policy fields | A | `GET /v1/policy` JSON has exactly the six OSS keys (`TestPolicyWireFields` + HTTP test) |
| Tenant isolation | A, D | `make db-check` passes; every `/api/v1` route has the must-fail set from `internal/api/doc.go` |
| Identity | D | Every must-fail case listed in `internal/identity/*/doc.go` has a test |
| One-click AWS | B | Fresh account: quick-create link with only `AdminEmail` reaches a working `/setup` over HTTPS; delete stack leaves only the audit bucket and final snapshot |
| Azure / GCP / compose | B | Each documented path in INSTALL.md works from a clean account / machine |
| Validation | B | `make validate-deploy` (cfn-lint, `az bicep build` + diff with `azuredeploy.json`, shellcheck, `docker compose config`) and `make tf-validate` pass in CI |
| Console | C | All screens work against the real API in compose; no secrets in local storage; CSP has no `unsafe-inline` for scripts |
