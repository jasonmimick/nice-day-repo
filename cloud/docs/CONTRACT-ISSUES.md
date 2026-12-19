# Contract issues

Problems found while building against the frozen contracts (docs/PLAN.md). Each
entry says what is wrong, what the builder did meanwhile, and what change is
proposed. Resolve by a contract PR; then delete the entry.

| # | From | Contract | Issue | Workaround now | Proposal |
|---|---|---|---|---|---|
| A-1 | A | `api/openapi.yaml` `/api/v1/me` | Not listed for A or D in PLAN.md. It needs `orgs_for_user`, the user row and the session CSRF value, which are identity's | A does not register it | D owns `/api/v1/me` (add to PLAN.md) |
| A-2 | A | Container contract (CLOUD.md), ARCHITECTURE "Path privacy" | `path_mode: hashed` needs "a per-org key", but no column, secret or env var exists for it | New env `NICEDAY_PATH_KEY_SECRET` names one cell secret; per-org key = HMAC-SHA256(secret, "niceday-path-key:" + org). Without it, `PATCH org {path_mode: hashed or none}` is 422 | Add `NICEDAY_PATH_KEY_SECRET` (api, ingest) to the container contract; B creates it with 32 random bytes in every template. Never rotate it without re-keying (hashes change) |
| A-3 | A | ARCHITECTURE "Retention" | Retention must delete only rows "already exported if a sink exists", but the retention login had no access to `audit_sinks` | Migration `202612190500_a_retention_reenroll.sql`: column-only SELECT on `audit_sinks (org_id, exported_seq, enabled)` and `audit_heads (org_id, archived_seq)` for `niceday_retention`, read-only policies; checks 11 in `rls_check.sql` | Accept (already in A's migration) |
| A-4 | A | `internal/cloud/cloud.go` `ObjectStore` | Azure Blob needs an account and a container; `Put(bucket, ...)` has one name | Exporter passes `bucket = "<account>/<container>"` for azblob sinks | B's azure `ObjectStore` splits on the first `/`; or add `Account` to `PutOptions` |
| A-5 | A, B | PLAN.md "A <- B" `internal/cloud/<name>.New(ctx)` | cmd/cloud cannot import packages that do not exist yet | `cmd/cloud/config.go` has a `providers` registry with a stand-in `local` (secrets from `NICEDAY_SECRET_<NAME>` env vars or `file:` paths; no KMS, objects or queue) | When B's packages land, A adds one line per provider to `providers` |
| A-6 | A, D | PLAN.md `identity.New(...)` | Same as A-5 for identity; also ingest needs an API-key `identity.Authenticator` for `PUT /v1/policy`, `GET /v1/nodes` and key reads of `GET /v1/policy`, which `Service` does not expose | `cmd/cloud/serve.go` has a `newIdentity` hook; until D lands the console API answers 401 and ingest refuses `ndk_` keys (node tokens work) | D adds `(*Service).APIKeys() identity.Authenticator` (ndk_ only); A wires `newIdentity` in `cmd/cloud/identity_wire.go` |
| A-7 | A | `api/openapi.yaml` `POST .../fleets` | ARCHITECTURE "Free vs paid" caps Free at 1 fleet, but the route lists no 402 | A returns 402 `plan_limit` on the second fleet of a Free org | Add `"402"` to `POST /api/v1/orgs/{org}/fleets` |
| A-8 | A | `api/openapi.yaml` `PATCH /api/v1/orgs/{org}` | rbac has no permission named for org settings | name, force_observe, path_mode need `policy.write` (owner, admin); `audit_retention_days` needs `org.admin` (owner) | Document in the route description |
| A-9 | A | `api/openapi.yaml` audit `format=csv` | No way to page a CSV export | CSV returns at most 1,000 rows and sets `X-Next-Cursor` | Document the header |
| A-10 | A | `metrics.Query` | One `Fleet`; a user with fleet bindings on several fleets but no org-wide role has no single query | 422 asking for `?fleet=` in that case | Add `Fleets []FleetID` to `Query` |
| A-11 | A | `api/openapi.yaml` `Item` | Stored report items in hashed mode carry `path_hash` (served by `GET .../report`) | Extra key in the item | Add optional `path_hash` to `Item` |
| A-12 | A | `api/openapi.yaml` `POST .../billing/portal` | No error listed for orgs without a billing provider | 409 `conflict` | Add `"409"` |
| A-13 | A | `0001_init.sql` uniqueness | `UNIQUE (org_id, fleet_id, name)` and `UNIQUE (org_id, slug)` include deleted rows, so a deleted node or fleet name could never be used again | Migration `202612190500_a_retention_reenroll.sql` replaces both with partial unique indexes on live rows | Accept |
| A-14 | A, D | `api_keys` (D's table) | `DELETE .../fleets/{fleet}` must revoke fleet-scoped keys (openapi) | A's handler runs `UPDATE api_keys SET revoked_at` in the same transaction | D: keep `revoked_at` the revocation signal in `auth_api_key` checks |
| A-15 | A | `go.sum` | proxy.golang.org and sum.golang.org were unreachable from the build sandbox | pgx v5.8.0 and its dependencies were fetched from their GitHub sources; well-known hashes (go-spew, go-difflib, yaml.v3, testify) match the public checksum DB | CI downloads modules with the default GOPROXY/GOSUMDB and checks them against go.sum; any mismatch fails the build (`SECURITY ERROR`), so a wrong hash cannot pass silently |
| A-16 | A (review) | `api/openapi.yaml` `AuditSinkCreate.secret` | Says "webhook HMAC secret or HEC token"; the `datadog` format needs an API key, and users would otherwise put it in the URL query (`?dd-api-key=`), which is shown in sink lists and written to the audit log | Webhook URLs with a query string are refused (422); for `datadog` the secret is also sent as `DD-API-KEY` (as it is sent as `Authorization: Splunk` for `splunk_hec`) | Description: "webhook HMAC secret; also the Splunk HEC token or Datadog API key for those formats. URLs must not carry credentials or a query string" |
| A-17 | A (review) | `go.sum` (follow-up to A-15) | sum.golang.org and proxy.golang.org are still unreachable from the sandbox | Review re-derived every `h1:` line in go.sum independently from upstream sources: the github.com modules with `GOPROXY=direct` (git), and golang.org/x/sync, golang.org/x/text, gopkg.in/yaml.v3 and gopkg.in/check.v1 from their GitHub mirrors at the tagged commits with the dirhash algorithm. All 26 lines match. This proves the hashes match upstream source, not that they match the checksum DB | Keep the CI check from A-15 (default GOPROXY/GOSUMDB) |

## From builder C (web console)

### C-1. Console static files: where they are and how `cloud api` serves them (A, B)

D-18 says the console is served from a directory (`--web-dir`, env
`NICEDAY_WEB_DIR`), not `go:embed`. The console side of that contract:

| What | Value |
|---|---|
| Build | `cd cloud/web && npm ci && npm run build` |
| Output | `cloud/web/dist/` (`index.html`, `favicon.svg`, `assets/*` with content hashes) |
| In the image (B) | copy `cloud/web/dist/` to `/srv/web` and set `NICEDAY_WEB_DIR=/srv/web`; a Node build stage, nothing Node at runtime |
| Dev without a backend | `npm run dev:mock` (in-memory mock of the API, `cloud/web/mock/`) |
| Dev against a local `cloud all` | `npm run dev` proxies `/api`, `/auth` and `POST /setup` to `localhost:8080` |

What `cloud api` (A) needs to do for the console:

1. Serve files from the web dir for `GET`/`HEAD` on any path that is not
   `/api/`, `/auth/`, `/scim/`, `/webhooks/`, `/marketplace/`, `/v1/` or `/healthz`.
2. **SPA fallback**: a path with no file (for example `/fleets/ci/nodes/x`,
   `/login`, `/setup`) returns `index.html` with 200. Exception: a missing
   `/assets/*` file is 404 (so a stale hashed bundle fails loudly).
3. `GET /setup` must return `index.html` (the setup page, CLOUD.md step 1);
   only `POST /setup` is the API. Same pattern for `/login`.
4. Caching: `/assets/*` `Cache-Control: public, max-age=31536000, immutable`;
   `index.html` `no-cache`.
5. Headers on every console response (ARCHITECTURE.md "Headers"; PLAN.md console
   acceptance: no `unsafe-inline` for scripts). The build needs no inline script
   and no inline style, so this works as is:

   ```
   Content-Security-Policy: default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; font-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'
   X-Content-Type-Options: nosniff
   Referrer-Policy: same-origin
   Strict-Transport-Security: max-age=63072000; includeSubDomains
   ```

   `form-action 'self'` is fine: SSO starts are `window.location` navigations,
   not form posts. `cloud/web/scripts/serve-dist.mjs` is a reference server with
   exactly these rules; `npm run smoke:dist` runs every screen in headless Chromium
   under that CSP and fails on any violation.

### C-2. CSRF value comes from `GET /api/v1/me` (D)

The console reads `Me.csrf` after load, keeps it in memory only (no web storage),
and sends it as `X-Niceday-CSRF` with `Content-Type: application/json` on every
non-GET. Please make `csrf` always present for session credentials (it is optional
in the schema). Mutations with no body (`POST .../revoke`, `DELETE ...`,
`POST /auth/logout`) are sent with the JSON content type and no body; handlers
should not require a body there.

### C-3. 401 means "show the sign-in screen" (A, D)

Any 401 from `/api/v1/*` sends the console to `/login`. Please do not use 401
for "role too low" (that is 403, as the contract says) or the user is bounced out.

### C-4. `PUT /api/v1/orgs/{org}/sso` is a replace, but the console also uses it to flip `sso_enforced` (D)

`sso_enforced` can only be set through this PUT. To turn enforcement on or off
the console sends `{kind, enabled, sso_enforced}` without `oidc`/`saml`. If PUT
is a full replace, that would wipe the issuer/metadata. Proposal: fields left out
keep their value (PATCH semantics on this one route), and an empty
`oidc.client_secret` keeps the stored secret. The console already assumes both.

### C-5. `SsoSettings` does not return `group_roles` (D, contract)

`SsoConnectionInput.group_roles` can be written but `SsoSettings` has no field
to read it back, so the console cannot show or edit existing mappings (it starts
empty and a save would drop them if PUT replaces). Proposal: add
`connection.group_roles` to `SsoSettings`.

### C-6. No org-wide node list (A, contract)

The Nodes screen lists every node in the org, but the API only lists nodes per
fleet, so the console makes one request per fleet. Fine for tens of fleets.
Proposal for later: `GET /api/v1/orgs/{org}/nodes?status=&fleet=` with cursor.

### C-7. Audit CSV export (A)

The console links to `GET .../audit?format=csv&<filters>` (cookie auth, no
`limit`). Please return the whole filtered range as CSV with
`Content-Disposition: attachment`, streamed, rather than one page.

### C-8. `Node.towing`, `policy_mode`, `reported_mode` (A)

The console shows policy and reported mode side by side and labels a node
"not towing" when policy is tow and the node did not report tow (I3). It relies on
`policy_mode` being the *effective* mode for the node's fleet (after the kill
switch) and `reported_mode` absent when the node never reported.

### C-9. Metrics date range (A)

Overview calls `metrics?from=<today-30d>&to=<today>` with dates in UTC
(`YYYY-MM-DD`), inclusive on both ends.
