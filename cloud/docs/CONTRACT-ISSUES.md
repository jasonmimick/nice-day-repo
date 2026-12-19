# Contract issues

Problems found while building against the frozen contracts (docs/PLAN.md). Each
entry says what is wrong, what is done meanwhile, and what change is proposed.
Resolve by a contract PR; then delete the entry.

Resolved at integration (branch `cloudws-int`) and deleted: A-1..A-9, A-11..A-14,
A-16, C-1..C-5, C-8, C-9, D-1..D-3, D-5, D-7..D-10, D-22, D-23. The contract
changes are in `api/openapi.yaml`; the wiring is in `cmd/cloud`; `make e2e`
exercises it end to end.

## Open

| # | From | Contract | Issue | Now | Proposal | Owner |
|---|---|---|---|---|---|---|
| A-10 | A | `metrics.Query` | One `Fleet`; a user with fleet bindings on several fleets but no org-wide role has no single query | 422 asking for `?fleet=` (documented in openapi) | Add `Fleets []FleetID` to `Query`, then drop the 422 | A |
| A-15 | A | `go.sum` | proxy.golang.org and sum.golang.org are unreachable from the build sandbox; every `h1:` line was re-derived from upstream sources (A-17) but not checked against the checksum DB | CI downloads with the default GOPROXY/GOSUMDB and fails on any mismatch | Keep the CI check; close after the first green CI run | A |
| C-6 | C | `api/openapi.yaml` | No org-wide node list; the Nodes screen makes one request per fleet | Fine for tens of fleets | `GET /api/v1/orgs/{org}/nodes?status=&fleet=&cursor=` (per-fleet effective mode, per-fleet RBAC filter, cursor across fleets) | A, then C |
| C-7 | C | audit `format=csv` | The console's CSV link gets one page (1,000 rows, `X-Next-Cursor`, A-9); it wants the whole filtered range | First page only | Either stream the whole range with `Content-Disposition` (A), or have the console follow `X-Next-Cursor` and join pages (C) | A, C |
| D-4 | D | `api/openapi.yaml` | `/api/v1/me` is for sessions (403 for API keys, documented); scripts with a key cannot ask who they are | Scripts know their org from key creation | Optional `GET /api/v1/key` returning `{id, name, role, fleet, org}` | Architect |
| D-6 | D | `internal/store` | identity's tests run on their own pgx harness (`internal/identity/pg_test.go`), not `store.Open`; so integration gaps between the two (no-rows errors, SQLSTATE) surfaced only at integration | `store` now keeps SQLSTATE and exports `ErrNoRows`; identity accepts it | Switch the identity harness to `store.Open` / `pgtest` | D |

## Identity decisions taken (builder D; document, no change needed unless you disagree)

| # | Decision | Why |
|---|---|---|
| D-11 | All `/auth/*`, `/setup` and identity `/api/v1` JSON endpoints require `Content-Type: application/json` (422 otherwise), not only cookie mutations; the one exception is the confirm form POST to `/auth/magic/{token}` (D-22), which is guarded by its double-submit cookie and same-origin check. | Stops cross-site form posts to unauthenticated routes (login-link spam, login CSRF via signup). |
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

## Known gaps (identity, not built in this pass)

- Per-IP rate limiting of `/auth/login`, `/auth/signup` and the anonymous SSO `start` routes (each start writes a pending-login row, cleaned when expired) is left to `internal/ratelimit` (A) and the WAF.
- The per-email link cap (5 per 15 minutes) lets anyone who knows an address use up that address's links for 15 minutes; per-IP limits (above) are the mitigation.
- No periodic re-verification of verified domains; no IdP-email-change re-link on OIDC/SAML logins (only SCIM re-links).
- Google/GitHub "our own" OIDC login (Team plan) is not wired: it is a cell-wide connection, which needs config outside `sso_connections`.
- SCIM `/ServiceProviderConfig`, `/Schemas`, `/ResourceTypes`, filters other than `eq` on userName/externalId/displayName, and bulk are not implemented.
- Session cookie is `nd_session` (contract); `__Host-nd_session` would be stronger.
