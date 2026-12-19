# Nice Day Cloud console

React + TypeScript + Vite single-page app (DECISIONS.md D-18). Served as static
files by `cloud api --web-dir` (see `../docs/CONTRACT-ISSUES.md` C-1).

```sh
npm ci
npm run dev:mock      # console on :5173 with an in-memory API, no backend
npm run dev           # against a local `cloud all` on :8080
npm run lint && npm run typecheck && npm test && npm run build
npm run smoke         # headless Chromium, every screen at 375px and 1280px
npm run smoke:dist    # same, production build under the strict CSP
npm run screenshots   # writes screenshots/*-375.png and *-1280.png
```

- `src/api/schema.d.ts` is generated from `../api/openapi.yaml` by `npm run gen:api`
  and committed; `npm run gen:check` fails if it is stale. `src/api/client.ts` is a
  typed fetch wrapper over it (paths, params, bodies and responses checked).
- `mock/` is an in-memory implementation of the API used by `dev:mock`, the tests
  and the smoke run. Mock sign-in: any email gets "check your email"; an
  `@sso.example` email goes through a fake IdP and signs you in. Start signed out
  with `MOCK_SIGNED_OUT=1 npm run dev:mock`.
- Session: HttpOnly cookie set by the server. The CSRF value from `GET /api/v1/me`
  lives in memory only. Nothing goes to localStorage or sessionStorage (lint bans
  both, and `innerHTML`).
- Secrets (node tokens, API keys, SCIM tokens) are shown once in a component and
  forgotten on "Done" or navigation.
- Policy editor has only the six OSS fields; turning tow on asks for confirmation;
  "Switch to observe now" and the org emergency brake never ask.
