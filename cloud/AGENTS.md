# Nice Day Cloud: guide for agents

Nice Day Cloud is the multi-tenant fleet server for `niceday` nodes. Go module
`github.com/jasonmimick/nice-day-repo/cloud`, standard library first. One binary,
`cmd/cloud`, runs as `api`, `ingest`, `worker`, `retention`, `migrate`, or `all` (compose only).

Read [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) before changing auth, tenancy,
policy or audit. Check [docs/PLAN.md](docs/PLAN.md) for which files you own; do not
edit files owned by another builder or the frozen contracts.

## Layout

- `cmd/cloud`: entry point and wiring
- `internal/tenant`: org/fleet/node ids, org in context
- `internal/store`: Postgres, tenant transactions, migrations (`migrations/*.sql`)
- `internal/fleet`: OSS node protocol (`/v1/policy`, `/v1/report`)
- `internal/policy`: the six OSS policy fields, override, clamp
- `internal/tokens`, `internal/redact`: bearer tokens, secrets that never print
- `internal/api`: console API (`api/openapi.yaml`)
- `internal/audit`, `internal/metrics`, `internal/billing`, `internal/ratelimit`
- `internal/identity`: sessions, OIDC, SAML, SCIM, RBAC (`rbac/`)
- `internal/cloud`: `ObjectStore`, `Secrets`, `KMS`, `Queue`; `aws`, `gcp`, `azure`, `local`
- `web/`: console; `infra/`: Terraform; `deploy/`: one-click templates, compose, Dockerfile

## Commands

- `make test` (`go test -race ./...`), `make lint`, `make build`
- `make db-check` with `NICEDAY_TEST_PG` set to a throwaway Postgres 16 superuser URL
- `make tf-validate`, `make validate-deploy`

## Rules

- **The server never sends paths or patterns to a node, and never commands a node.**
  `policy.Policy` has the six OSS fields and nothing else. No endpoint tells a node to
  tow, release or crush. Do not add one, under any name.
- **Tenant in every query.** Every query on a tenant table runs in
  `store.DB.InTenant` and still has `org_id = $1` in its SQL. RLS is the second wall,
  not the first. Take the org from the credential (`tenant.Org(ctx)`), never from a
  body or URL. A `{org}` path value that does not match the credential is 404.
- **New tenant table = `org_id` + RLS policy + a case in
  `internal/store/testdata/rls_check.sql`.** New migrations only; never edit an
  applied one. Name them `<YYYYMMDDHHMM>_<builder letter>_<what>.sql`.
- **Cross-tenant lookups only through the `SECURITY DEFINER` functions** in
  `0001_init.sql`. App logins never own tables, are never superuser or `BYPASSRLS`
  (the binary refuses to start), and are never members of `niceday_retention`.
  Only the worker login is in `niceday_worker`.
- **Never log or return secrets.** Tokens, API keys, cookies, `Authorization`
  headers, OIDC client secrets, SAML assertions, webhook secrets and DB credentials go
  in `redact.Secret`. Error messages never echo them. Tokens are shown once, then only
  their SHA-256 is kept.
- **Every auth path has must-fail tests**: no credential, malformed, unknown,
  expired, revoked, another org's credential, lower role, wrong token type (node
  token on an admin route, API key on ingest-only routes), fleet-scoped key outside
  its fleet. A new endpoint without them is not done.
- **Audit every change** in the same transaction as the change (`audit.Appender`).
  The app never updates or deletes `audit_events`.
- **Disk is reclaimed at crush, not tow.** Metrics and copy must say so.
- **When unsure about a node, report it as it is.** If a node reports `observe`
  while policy says `tow`, show both; never claim it towed.
- Cloud SDKs only under `internal/cloud/<provider>`. Other dependencies only from
  the list in `docs/DECISIONS.md` (D-11); add a decision first.
- Nothing secret or account-specific in the repo: no account IDs, emails, keys,
  bucket names or hostnames of real customers. Use parameters and placeholders.
- Every Go file starts with `// SPDX-License-Identifier: Apache-2.0`.

## Gotchas

- The tenant is set with `SELECT set_config('app.org_id', $1, true)`: `SET LOCAL`
  takes no bind parameters, and string-building it is an injection. It only lasts
  for the transaction. Outside `InTenant`, queries
  see no rows, which looks like "not found", not an error.
- Postgres applies a policy granted `TO role` to every member of that role.
- `FORCE ROW LEVEL SECURITY` is off on purpose (D-05): the lookup functions run as
  the owner.
- The OSS node decodes `/v1/policy` into its own config and ignores unknown keys, so
  an extra key would not break nodes, which is why `TestPolicyWireFields` must stop
  it instead.
- CloudFormation quick-create needs the template in S3; Deploy to Azure needs the
  compiled `azuredeploy.json` committed next to `main.bicep`.
