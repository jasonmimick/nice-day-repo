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

## From builder D (identity)

### Needs a contract change

| # | Contract | Issue | Proposed change | Owner |
|---|---|---|---|---|
| D-1 | `go.mod` `go` directive | `crewjam/saml` v0.6.x (needed: SP freshness/request-binding and pre-auth work limits, fixed after v0.5.1) and `go-oidc` v3.22 require Go 1.25. `go.mod` now says `go 1.25.0`. The image, CI (`setup-go`) and every builder's toolchain must be Go >= 1.25 (Go 1.24 is out of support). | Accept `go 1.25.0`; B pins Go 1.25+ in the Dockerfile and workflows. | B, A |
| D-2 | `docs/DECISIONS.md` D-11 | Direct requires not yet listed: `github.com/beevik/etree` (parse the SAML response to read InResponseTo and to check the assertion signature; already a crewjam dependency), `github.com/russellhaering/goxmldsig` (test IdP signing only; crewjam dependency), `github.com/jackc/pgx/v5` used in an identity `_test.go` harness (see D-6). | Add etree and goxmldsig to D-11 as "transitive deps of crewjam/saml, identity only". | Architect |
| D-3 | `api/openapi.yaml` | No SP-initiated SAML start route. `/auth/login` returns `redirect_url`, which for SAML must be a URL that creates an AuthnRequest. Implemented as `GET /auth/saml/{connection}/start` (302 to the IdP; the request ID is stored and must come back as InResponseTo). | Add `GET /auth/saml/{connection}/start` (security: [], 302, 404). | Architect, C |
| D-4 | `api/openapi.yaml` `/api/v1/me` | `Me` requires `user`; an API key has none, and `enroller` is not in `Role`. **Decision:** `/api/v1/me` answers 403 for API keys (`forbidden`, message says it is for console sessions). Scripts know their org slug from key creation. | Optionally add `GET /api/v1/key` returning `{id, name, role, fleet, org}` for keys. | Architect |
| D-5 | `internal/store/store.go` | No exported "no rows" error, so identity matches `no rows in result set` text (works for pgx and database/sql). Also no SQLSTATE accessor; identity uses `interface{ SQLState() string }` (pgconn.PgError has it). | Export `store.ErrNoRows` (wrapped by the pgx implementation) and keep driver errors exposing `SQLState()`. | A |
| D-6 | `internal/store` | `store.Open` does not exist yet, so identity tests run against a real Postgres 16 through a pgx-based `store.DB` in `internal/identity/pg_test.go` (app login in `niceday_app` only, so RLS applies). | When A lands `store.Open`, switch the harness to it. | A, D |
| D-7 | PLAN.md `store.Bootstrap(ctx, tx, store.OrgInput)` | Not present. identity takes `Config.Bootstrap func(ctx, store.Tx, identity.OrgInput) error` (fields ID, Slug, Name, Region, Plan); `cmd/cloud` adapts `store.Bootstrap`. Bootstrap must return the driver's unique-violation error unwrapped enough for `SQLState()` (taken slug -> 409). | A wires the adapter. | A |
| D-8 | `internal/store/testdata/rls_check.sql` (A) | New tenant tables `sso_login_states`, `saml_replay`, `scim_groups`, `scim_group_members` need cases; `magic_links` has RLS on, no policy and no grant (app reaches it only via `magic_link_create` / `magic_link_consume`). identity's `TestRLSOnIdentityTables` covers this in Go meanwhile. | Add: org B sees 0 rows of each new table; `SELECT FROM magic_links` as app is `permission denied`. | A |
| D-9 | Email delivery | No mailer exists in any contract. identity takes `Config.Mailer` (`Send(ctx, Message{To, Subject, Body redact.Secret})`). The body holds a sign-in link: the implementation must not log it. The outbox `email` topic is not used, because the outbox would store live sign-in links in plaintext. | A/B provide SMTP/SES mailers; log-only mailer for compose must still not print the link at info level. | A, B |
| D-22 | `api/openapi.yaml` `/auth/magic/{token}` | The contract has `GET` -> 302 (consumes the link). Mail scanners and link previewers prefetch links and burned them. **Implemented (review fix):** `GET` answers 200 with a confirm page (or, for `Accept: application/json`, `{next: "confirm", method: "POST", action, confirm}`) and never touches the database; `POST /auth/magic/{token}` (form `confirm=...` or JSON `{"confirm": "..."}`) consumes the link and answers 302 with the session cookie (401 used/expired/unknown, 403 when the confirm check fails). The confirm value is double-submitted: a `__Host-nd_magic` cookie (SameSite=Strict, HttpOnly, Secure) set by the GET must equal the posted value, and a cross-site `Origin` / `Sec-Fetch-Site` is refused, so a foreign page cannot consume a link (login CSRF). | Change `GET` to `200` (text/html, application/json confirm) and add `POST /auth/magic/{token}` (security: [], 302, 401, 403). C: the console's link landing page must POST, not expect the GET to sign in. | Architect, C |
| D-23 | `cmd/cloud` (A) | Login and signup links are mailed in the background (response time must not depend on whether the email is a member). | Call `identity.Service.Wait()` on graceful shutdown after the HTTP server stops, so queued mails are sent. | A |
| D-10 | CLOUD.md "First-run setup" | Says setup "cannot finish without" an SSO or SMTP choice and that rotating the setup token and re-opening `/setup` is break glass. The contract (`409 setup already done`) and the implementation do not support a re-run. Break glass for self-managed is the owner magic link (audited `auth.break_glass`). | Align CLOUD.md with the contract, or add a contract route for a setup re-run. | Architect |

### Decisions taken (document, no change needed unless you disagree)

| # | Decision | Why |
|---|---|---|
| D-11 | All `/auth/*`, `/setup` and identity `/api/v1` JSON endpoints require `Content-Type: application/json` (422 otherwise), not only cookie mutations. | Stops cross-site form posts to unauthenticated routes (login-link spam, login CSRF via signup). |
| D-12 | Console cookie mutations need `application/json` **and** `X-Niceday-CSRF` for every non-GET method, including `DELETE` and `POST /auth/logout` with an empty body. | Literal reading of ARCHITECTURE.md. Builder C must send both on DELETE. |
| D-13 | Members are listed to `ManageMembers` (owner, admin) **and** `ReadAudit` (auditor) holders. | Access reviews. Both checks go through `rbac.Allowed`. |
| D-14 | API keys are org credentials: they survive the removal or SCIM deactivation of the member who created them (`created_by` is kept and audited). | Breaking automation on staff changes is a worse default; owners revoke keys. Revisit if customers ask for user-bound keys. |
| D-15 | SSO enforced: everyone who names the org is routed to the IdP (`next: redirect`, whether member, stranger or owner); owners are **also** mailed a break-glass magic link (session `via=break_glass`, audit `auth.break_glass`). A link mailed before enforcement is re-checked when used. | ARCHITECTURE.md "owners keep a break-glass magic link". Review fix: answering owners `check_email` and members `redirect` revealed both membership and who the owners are. |
| D-16 | `/auth/login` without `org`: a verified domain with SSO wins; otherwise a link is sent for the first org (by slug) where the user may use a magic link. Responses never reveal whether a user, membership or org exists; a link is mailed only to an active member. The redirect decision never depends on membership, and link creation and mailing run after the answer (background), so timing does not reveal membership either. | Enumeration resistance. |
| D-17 | JIT: only when the connection has `jit_role` (viewer or auditor) **and** the email's domain is DNS-verified by that org. Otherwise an IdP login needs an existing active membership. An org's IdP logs into that org only. | ARCHITECTURE.md IdP trust. |
| D-18 | SAML: the **assertion** must be signed (a response-only signature is refused), on top of crewjam's checks (issuer, Destination, Recipient, AudienceRestriction required and matching, NotBefore/NotOnOrAfter, InResponseTo, XSW). SHA-1 signatures refused. IdP-initiated off by default (`allow_idp_initiated` in the stored config; no API field yet). Encrypted assertions unsupported (no SP key). Replay cache: `saml_replay` per org. SP-initiated logins are bound to the browser: `start` sets an `nd_saml_req` cookie (SameSite=None, Secure, HttpOnly, path of the connection) whose SHA-256 is stored with the request ID; the ACS refuses a response whose InResponseTo was started in another browser (login CSRF). IdP-initiated logins, when turned on, cannot be bound this way. | Signed-assertion requirement from the identity brief. |
| D-19 | OIDC: code flow + PKCE S256 + state (DB, single use, 10 min, bound to the browser by an `nd_sso_state` cookie) + nonce; `email_verified` must be true; `azp` checked when `aud` has several values; ID token algorithms limited to RS/ES/PS/EdDSA whatever discovery says (never `none` or HMAC); `iat` at most 5 minutes in the future. IdP traffic (discovery, JWKS, token, SAML metadata URL) uses an SSRF-safe client: https only on every request (not only redirects), bodies capped at 1 MiB, no private/loopback/link-local/metadata/6to4/Teredo/NAT64 addresses (checked on the address actually dialed) unless `SSOAllowPrivateNetworks` (self-managed with an internal IdP). | |
| D-20 | SCIM: resource id is `memberships.scim_id` (new column), stable across an IdP email change. Email change re-links the membership to `ensure_user(new email)`; `users.email` never changes, so no org can take over a user in another org. Role = highest mapped group role (admin > auditor > viewer), viewer if none, recomputed on every membership change, group rename and `group_roles` change; owners are never recomputed, cannot be deactivated or deleted by SCIM when they are the last owner (409, owner rows locked so concurrent removals cannot race), and their email cannot be changed by SCIM (409: a re-link would hand the org to the new address). Unknown PATCH attributes (name, title, ...) are accepted and ignored; identity never writes `users.name` after creation (it is shared across orgs). | |
| D-21 | Magic links: 15 minutes, single use, SHA-256 stored, at most 5 per email per 15 minutes (`magic_link_create`), consumed only by the confirm POST (D-22). | |
| D-24 | An API key that creates an API key cannot give it a later expiry than its own (422). | No lifetime escalation through a short-lived admin key. |

### Known gaps (not built in this pass)

- Per-IP rate limiting of `/auth/login`, `/auth/signup` and the anonymous SSO `start` routes (each start writes a pending-login row, cleaned when expired) is left to `internal/ratelimit` (A) and the WAF.
- The per-email link cap (5 per 15 minutes) lets anyone who knows an address use up that address's links for 15 minutes; per-IP limits (above) are the mitigation.
- No periodic re-verification of verified domains; no IdP-email-change re-link on OIDC/SAML logins (only SCIM re-links).
- Google/GitHub "our own" OIDC login (Team plan) is not wired: it is a cell-wide connection, which needs config outside `sso_connections`.
- SCIM `/ServiceProviderConfig`, `/Schemas`, `/ResourceTypes`, filters other than `eq` on userName/externalId/displayName, and bulk are not implemented.
- `event()` takes the client IP from `RemoteAddr`; behind the load balancer A's request middleware should set the real client address.
- Session cookie is `nd_session` (contract); `__Host-nd_session` would be stronger.
