# Contract issues

Requests and decisions raised while building against the frozen contracts. Each
needs its owner to act (PLAN.md: a contract change is a PR that touches only the
contract, approved by every builder it affects). Newest first per builder.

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
| D-10 | CLOUD.md "First-run setup" | Says setup "cannot finish without" an SSO or SMTP choice and that rotating the setup token and re-opening `/setup` is break glass. The contract (`409 setup already done`) and the implementation do not support a re-run. Break glass for self-managed is the owner magic link (audited `auth.break_glass`). | Align CLOUD.md with the contract, or add a contract route for a setup re-run. | Architect |

### Decisions taken (document, no change needed unless you disagree)

| # | Decision | Why |
|---|---|---|
| D-11 | All `/auth/*`, `/setup` and identity `/api/v1` JSON endpoints require `Content-Type: application/json` (422 otherwise), not only cookie mutations. | Stops cross-site form posts to unauthenticated routes (login-link spam, login CSRF via signup). |
| D-12 | Console cookie mutations need `application/json` **and** `X-Niceday-CSRF` for every non-GET method, including `DELETE` and `POST /auth/logout` with an empty body. | Literal reading of ARCHITECTURE.md. Builder C must send both on DELETE. |
| D-13 | Members are listed to `ManageMembers` (owner, admin) **and** `ReadAudit` (auditor) holders. | Access reviews. Both checks go through `rbac.Allowed`. |
| D-14 | API keys are org credentials: they survive the removal or SCIM deactivation of the member who created them (`created_by` is kept and audited). | Breaking automation on staff changes is a worse default; owners revoke keys. Revisit if customers ask for user-bound keys. |
| D-15 | SSO enforced: members are routed to the IdP; owners always get a break-glass magic link instead (session `via=break_glass`, audit `auth.break_glass`). A link mailed before enforcement is re-checked when used. | ARCHITECTURE.md "owners keep a break-glass magic link". |
| D-16 | `/auth/login` without `org`: a verified domain with SSO wins; otherwise a link is sent for the first org (by slug) where the user may use a magic link. Responses never reveal whether a user, membership or org exists; a link is mailed only to an active member. | Enumeration resistance. |
| D-17 | JIT: only when the connection has `jit_role` (viewer or auditor) **and** the email's domain is DNS-verified by that org. Otherwise an IdP login needs an existing active membership. An org's IdP logs into that org only. | ARCHITECTURE.md IdP trust. |
| D-18 | SAML: the **assertion** must be signed (a response-only signature is refused), on top of crewjam's checks (issuer, Destination, Recipient, AudienceRestriction required and matching, NotBefore/NotOnOrAfter, InResponseTo, XSW). SHA-1 signatures refused. IdP-initiated off by default (`allow_idp_initiated` in the stored config; no API field yet). Encrypted assertions unsupported (no SP key). Replay cache: `saml_replay` per org. | Signed-assertion requirement from the identity brief. |
| D-19 | OIDC: code flow + PKCE S256 + state (DB, single use, 10 min, bound to the browser by an `nd_sso_state` cookie) + nonce; `email_verified` must be true; `azp` checked when `aud` has several values. IdP traffic (discovery, JWKS, token, SAML metadata URL) uses an SSRF-safe client: https only, no private/loopback/link-local/metadata addresses unless `SSOAllowPrivateNetworks` (self-managed with an internal IdP). | |
| D-20 | SCIM: resource id is `memberships.scim_id` (new column), stable across an IdP email change. Email change re-links the membership to `ensure_user(new email)`; `users.email` never changes, so no org can take over a user in another org. Role = highest mapped group role (admin > auditor > viewer), viewer if none; owners are never recomputed and cannot be deactivated or deleted by SCIM when they are the last owner (409). Unknown PATCH attributes (name, title, ...) are accepted and ignored; identity never writes `users.name` after creation (it is shared across orgs). | |
| D-21 | Magic links: 15 minutes, single use, SHA-256 stored, at most 5 per email per 15 minutes (`magic_link_create`). | |

### Known gaps (not built in this pass)

- Per-IP rate limiting of `/auth/login`, `/auth/signup` and the anonymous SSO `start` routes (each start writes a pending-login row, cleaned when expired) is left to `internal/ratelimit` (A) and the WAF.
- Magic links are consumed on `GET` (contract). Mail scanners that prefetch links can burn them; a confirm page that POSTs would fix it (contract change).
- No periodic re-verification of verified domains; no IdP-email-change re-link on OIDC/SAML logins (only SCIM re-links).
- Google/GitHub "our own" OIDC login (Team plan) is not wired: it is a cell-wide connection, which needs config outside `sso_connections`.
- SCIM `/ServiceProviderConfig`, `/Schemas`, `/ResourceTypes`, filters other than `eq` on userName/externalId/displayName, and bulk are not implemented.
- `event()` takes the client IP from `RemoteAddr`; behind the load balancer A's request middleware should set the real client address.
- Session cookie is `nd_session` (contract); `__Host-nd_session` would be stronger.
