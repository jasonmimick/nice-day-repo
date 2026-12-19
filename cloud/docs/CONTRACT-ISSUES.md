# Contract issues and hand-offs

Open questions found while building against the frozen contracts. Each one names
who has to act. Nothing here changes `api/openapi.yaml`; changes to it still need
the single-file PR described in PLAN.md.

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
