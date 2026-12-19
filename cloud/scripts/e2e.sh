#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# End-to-end test of one Nice Day Cloud: a throwaway Postgres 16, `cloud migrate
# up`, `cloud all` with the local provider and the dev mailer, then:
#
#   signup by magic link (GET confirm, POST consume) -> fleet -> enroll a node ->
#   the unmodified OSS `niceday node --once` reports -> report via the API ->
#   observe tows nothing -> policy tow -> the node tows -> kill switch ->
#   API key on ingest -> audit chain verifies -> console (production build,
#   served by `cloud all`) at 375px in headless Chrome.
#
# Run from cloud/ (or `make e2e`). Needs: initdb/pg_ctl/psql 16 (PATH or
# /usr/lib/postgresql/16/bin), go, git, curl, jq; for the console step a built
# web/dist, web/node_modules and Chrome (CHROME_PATH or /usr/bin/google-chrome).
# E2E_SKIP_BROWSER=1 skips that step. Everything lives in one temp dir that is
# removed at exit, and Postgres is stopped.
#
#   E2E_PGPORT (55462)  E2E_PORT (18462)  E2E_KEEP=1 keeps the temp dir
set -eu

cd "$(dirname "$0")/.."
CLOUD_DIR=$(pwd)
PGPORT=${E2E_PGPORT:-55462}
PORT=${E2E_PORT:-18462}
BASE="http://127.0.0.1:$PORT"
WORK=$(mktemp -d /tmp/niceday-e2e.XXXXXX)
chmod 755 "$WORK"
APP_PID=""
PGBIN=""

say() { printf '\n== %s\n' "$*"; }
fail() { printf 'E2E FAIL: %s\n' "$*" >&2; [ -f "$WORK/app.log" ] && tail -n 40 "$WORK/app.log" >&2; exit 1; }

for d in "$(dirname "$(command -v pg_ctl 2>/dev/null || echo /x/x)")" /usr/lib/postgresql/16/bin /usr/lib/postgresql/*/bin; do
  if [ -x "$d/pg_ctl" ] && [ -x "$d/initdb" ]; then PGBIN=$d; break; fi
done
[ -n "$PGBIN" ] || fail "no initdb/pg_ctl found (install PostgreSQL 16)"
for t in go git curl jq; do command -v $t >/dev/null || fail "missing $t"; done

# Postgres refuses to run as root: use the postgres OS user then.
asdb() {
  if [ "$(id -u)" = 0 ]; then su postgres -s /bin/sh -c "$*"; else sh -c "$*"; fi
}

cleanup() {
  st=$?
  if [ -n "$APP_PID" ]; then kill "$APP_PID" 2>/dev/null; wait "$APP_PID" 2>/dev/null || true; fi
  if [ -d "$WORK/pg" ]; then asdb "'$PGBIN/pg_ctl' -D '$WORK/pg' -m fast -w stop" >/dev/null 2>&1 || true; fi
  if [ "${E2E_KEEP:-}" = 1 ]; then echo "kept $WORK"; else rm -rf "$WORK"; fi
  exit $st
}
trap cleanup EXIT INT TERM

say "Postgres 16 on 127.0.0.1:$PGPORT ($WORK/pg)"
mkdir -p "$WORK/pg" "$WORK/sock"
[ "$(id -u)" = 0 ] && chown postgres "$WORK/pg" "$WORK/sock"
asdb "'$PGBIN/initdb' -D '$WORK/pg' -U postgres --auth=trust -E UTF8 >/dev/null"
asdb "'$PGBIN/pg_ctl' -D '$WORK/pg' -l '$WORK/pg/log' -w -o \"-p $PGPORT -k $WORK/sock -c listen_addresses=127.0.0.1\" start >/dev/null"
pw() { od -An -N16 -tx1 /dev/urandom | tr -d ' \n'; }
OWNER_PW=$(pw)
"$PGBIN/psql" -q -v ON_ERROR_STOP=1 -h 127.0.0.1 -p "$PGPORT" -U postgres -d postgres <<SQL
CREATE ROLE niceday_owner LOGIN CREATEROLE PASSWORD '$OWNER_PW';
CREATE DATABASE niceday OWNER niceday_owner;
REVOKE ALL ON DATABASE niceday FROM PUBLIC;
SQL

say "secrets, build"
SEC="$WORK/secrets"
mkdir -p "$SEC" "$WORK/local"
url() { printf 'postgres://%s:%s@127.0.0.1:%s/niceday?sslmode=disable' "$1" "$2" "$PGPORT"; }
umask 077
url niceday_owner "$OWNER_PW" > "$SEC/niceday-db-owner"
for r in api worker retention; do url "niceday_${r}_login" "$(pw)" > "$SEC/niceday-db-$r"; done
od -An -N32 -tx1 /dev/urandom | tr -d ' \n' > "$SEC/niceday-path-key"
umask 022
CGO_ENABLED=0 go build -o "$WORK/cloud" ./cmd/cloud
(cd .. && CGO_ENABLED=0 go build -o "$WORK/niceday" ./cmd/niceday)

export NICEDAY_CLOUD=local NICEDAY_SECRETS_DIR="$SEC" NICEDAY_LOCAL_DIR="$WORK/local"
export NICEDAY_API_DB_SECRET=niceday-db-api NICEDAY_WORKER_DB_SECRET=niceday-db-worker NICEDAY_RETENTION_DB_SECRET=niceday-db-retention

say "cloud migrate up"
NICEDAY_DB_SECRET=niceday-db-owner "$WORK/cloud" migrate up 2>>"$WORK/migrate.log" || { cat "$WORK/migrate.log"; fail "migrate"; }
NICEDAY_DB_SECRET=niceday-db-owner "$WORK/cloud" migrate status | grep -q pending && fail "migrations pending after up"

say "cloud all on $BASE (hosted cell, dev mailer)"
WEB_ARGS=""
[ -f web/dist/index.html ] && WEB_ARGS="--web-dir $CLOUD_DIR/web/dist"
MAIL="$WORK/mail/outbox.txt"
# shellcheck disable=SC2086
NICEDAY_CELL=us NICEDAY_ADDR="127.0.0.1:$PORT" NICEDAY_PUBLIC_URL="$BASE" NICEDAY_DB_SECRET=niceday-db-api \
  NICEDAY_PATH_KEY_SECRET=niceday-path-key NICEDAY_MAIL_FILE="$MAIL" NICEDAY_BILLING=fake \
  "$WORK/cloud" all $WEB_ARGS >"$WORK/app.log" 2>&1 &
APP_PID=$!
i=0
until curl -fsS "$BASE/healthz" >/dev/null 2>&1; do
  i=$((i + 1)); [ $i -lt 100 ] || fail "cloud all did not start"; sleep 0.1
done

JAR="$WORK/cookies"
J='Content-Type: application/json'
CSRF=""
# api METHOD PATH [BODY]: console call with the session; prints the body, fails on >= 400.
api() {
  out="$WORK/resp"
  code=$(curl -sS -o "$out" -w '%{http_code}' -b "$JAR" -c "$JAR" -X "$1" -H "$J" -H "X-Niceday-CSRF: $CSRF" \
    ${3:+--data-binary "$3"} "$BASE$2")
  [ "$code" -lt 400 ] || fail "$1 $2: $code $(cat "$out")"
  cat "$out"
}
# wait_link N: the Nth sign-in link in the dev outbox.
wait_link() {
  i=0
  while [ "$(grep -c '/auth/magic/' "$MAIL" 2>/dev/null || echo 0)" -lt "$1" ]; do
    i=$((i + 1)); [ $i -lt 100 ] || fail "no sign-in mail #$1"; sleep 0.1
  done
  grep -o "$BASE/auth/magic/[A-Za-z0-9_-]*" "$MAIL" | sed -n "${1}p"
}

say "signup by magic link"
code=$(curl -sS -o /dev/null -w '%{http_code}' -X POST -H "$J" \
  --data '{"email":"owner@acme.example","org_name":"Acme","org_slug":"acme"}' "$BASE/auth/signup")
[ "$code" = 202 ] || fail "signup: $code"
LINK=$(wait_link 1)
grep -q "$LINK" "$WORK/app.log" && fail "sign-in link written to the log"
# GET never signs in (mail scanners): HTML confirm page, or JSON for scripts.
curl -sS "$LINK" | grep -q '<form method="post"' || fail "magic GET is not a confirm page"
CONFIRM=$(curl -sS -c "$JAR" -H 'Accept: application/json' "$LINK" | jq -r .confirm)
if [ -z "$CONFIRM" ] || [ "$CONFIRM" = null ]; then fail "no confirm value"; fi
# A POST without the confirm cookie is refused (login CSRF).
code=$(curl -sS -o /dev/null -w '%{http_code}' -X POST -H "$J" --data "{\"confirm\":\"$CONFIRM\"}" "$LINK")
[ "$code" = 403 ] || fail "POST without confirm cookie: $code"
code=$(curl -sS -o /dev/null -w '%{http_code}' -b "$JAR" -c "$JAR" -X POST -H "$J" -H "Origin: $BASE" \
  --data "{\"confirm\":\"$CONFIRM\"}" "$LINK")
[ "$code" = 302 ] || fail "magic POST: $code"
code=$(curl -sS -o /dev/null -w '%{http_code}' -b "$JAR" -X POST -H "$J" -H "Origin: $BASE" \
  --data "{\"confirm\":\"$CONFIRM\"}" "$LINK")
[ "$code" = 401 ] || [ "$code" = 403 ] || fail "link used twice: $code"
ME=$(api GET /api/v1/me)
CSRF=$(echo "$ME" | jq -r .csrf)
ORG=$(echo "$ME" | jq -r .org.slug)
if [ "$ORG" != acme ] || [ "$(echo "$ME" | jq -r .role)" != owner ]; then fail "me: $ME"; fi
echo "signed in as owner of $ORG"

say "fleet, enroll"
api POST "/api/v1/orgs/$ORG/fleets" '{"slug":"ci","name":"CI runners"}' >/dev/null
code=$(curl -sS -o /dev/null -w '%{http_code}' -b "$JAR" -X POST -H "$J" -H "X-Niceday-CSRF: $CSRF" \
  --data '{"slug":"two","name":"Two"}' "$BASE/api/v1/orgs/$ORG/fleets")
[ "$code" = 402 ] || fail "second fleet on Free: $code (want 402)"
ENROLL=$(api POST "/api/v1/orgs/$ORG/fleets/ci/nodes" '{"name":"build-07"}')
TOKEN=$(echo "$ENROLL" | jq -r .token)
SERVER=$(echo "$ENROLL" | jq -r .server_url)
case "$TOKEN" in ndt_*) ;; *) fail "enroll: $ENROLL" ;; esac
[ "$SERVER" = "$BASE" ] || fail "server_url $SERVER"

say "OSS node (unmodified ../cmd/niceday) reports, policy observe"
FX="$WORK/fx"
mkdir -p "$FX/src/app" "$FX/home"
git -C "$FX/src/app" init -q -b main
echo x > "$FX/src/app/README"
git -C "$FX/src/app" add . && git -C "$FX/src/app" -c user.name=t -c user.email=t@example.test commit -qm init
echo leftover > "$FX/src/app/scratch.bak"
find "$FX" -exec touch -d '2000-01-01T00:00:00' {} +
printf '{"roots":["%s"],"lot":"%s","temp_globs":[],"agent_homes":[]}' "$FX/src" "$FX/lot" > "$FX/config.json"
node_once() {
  NICEDAY_TOKEN="$TOKEN" HOME="$FX/home" "$WORK/niceday" node --once --server "$BASE" --name build-07 \
    --config "$FX/config.json" "$@" "$FX/src" >"$WORK/node.log" 2>&1 || { cat "$WORK/node.log"; fail "niceday node"; }
}
node_once --allow-tow
[ -f "$FX/src/app/scratch.bak" ] || fail "towed while the policy is observe"
REPORT=$(api GET "/api/v1/orgs/$ORG/fleets/ci/nodes/build-07/report")
echo "$REPORT" | jq -e '.mode == "observe" and ([.items[]? | select(.verdict == "tow")] | length) >= 1' >/dev/null ||
  fail "report: $REPORT"
NODE=$(api GET "/api/v1/orgs/$ORG/fleets/ci/nodes/build-07")
echo "$NODE" | jq -e '.status == "active" and .policy_mode == "observe" and .reported_mode == "observe" and .towing == false' >/dev/null ||
  fail "node: $NODE"
echo "report stored: $(echo "$REPORT" | jq -c '.totals')"
echo "observe: nothing towed"

say "policy tow for the fleet; the node tows"
api PUT "/api/v1/orgs/$ORG/fleets/ci/policy" '{"mode":"tow"}' | jq -e '.effective.mode == "tow"' >/dev/null || fail "policy put"
node_once
[ -f "$FX/src/app/scratch.bak" ] || fail "towed without --allow-tow"
node_once --allow-tow
[ -f "$FX/src/app/scratch.bak" ] && fail "not towed with policy tow and --allow-tow"
NODE=$(api GET "/api/v1/orgs/$ORG/fleets/ci/nodes/build-07")
echo "$NODE" | jq -e '.policy_mode == "tow" and .reported_mode == "tow" and .towing == true' >/dev/null || fail "node after tow: $NODE"
echo "towed into the lot: $(find "$FX/lot" -mindepth 1 -maxdepth 1 | wc -l) entry"

say "kill switch: force_observe wins over the fleet policy"
api PATCH "/api/v1/orgs/$ORG" '{"force_observe":true}' >/dev/null
curl -fsS -H "Authorization: Bearer $TOKEN" "$BASE/v1/policy" | jq -e '.mode == "observe"' >/dev/null || fail "kill switch"
api PATCH "/api/v1/orgs/$ORG" '{"force_observe":false}' >/dev/null

say "API key on ingest (A-6) and must-fail cases"
KEY=$(api POST "/api/v1/orgs/$ORG/api-keys" '{"name":"ci","role":"admin","fleet":"ci","expires_in_seconds":3600}' | jq -r .secret)
curl -fsS -H "Authorization: Bearer $KEY" "$BASE/v1/nodes" | grep -q build-07 || fail "fleet API key on /v1/nodes"
ORGKEY=$(api POST "/api/v1/orgs/$ORG/api-keys" '{"name":"org","role":"admin","expires_in_seconds":3600}' | jq -r .secret)
code=$(curl -sS -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $ORGKEY" "$BASE/v1/nodes")
[ "$code" = 403 ] || fail "org-wide key on /v1/nodes: $code (ingest keys name one fleet)"
api GET "/api/v1/orgs/$ORG/fleets" >/dev/null
code=$(curl -sS -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $ORGKEY" "$BASE/api/v1/orgs/$ORG/fleets")
[ "$code" = 200 ] || fail "API key on the console API: $code"
code=$(curl -sS -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $TOKEN" "$BASE/api/v1/orgs/$ORG")
[ "$code" = 401 ] || fail "node token on the console API: $code"
code=$(curl -sS -o /dev/null -w '%{http_code}' -b "$JAR" -X POST -H "$J" --data '{}' "$BASE/api/v1/orgs/$ORG/fleets")
[ "$code" = 403 ] || fail "cookie mutation without CSRF: $code"
code=$(curl -sS -o /dev/null -w '%{http_code}' -b "$JAR" "$BASE/api/v1/orgs/other-org")
[ "$code" = 404 ] || fail "other org slug: $code"

say "audit"
api GET "/api/v1/orgs/$ORG/audit?limit=200" | jq -r '[.items[].action] | unique | join(" ")'
for a in org.create auth.login fleet.create node.enroll policy.update node.tow api_key.create; do
  api GET "/api/v1/orgs/$ORG/audit?action=$a" | jq -e '.items | length >= 1' >/dev/null || fail "no $a in audit"
done
api GET "/api/v1/orgs/$ORG/audit/verify" | jq -e '.ok == true' >/dev/null || fail "audit chain does not verify"
echo "audit chain verifies"

if [ -n "$WEB_ARGS" ]; then
  say "console served by cloud all"
  H="$WORK/h"
  for p in / /setup /login /fleets/ci/nodes/build-07; do
    code=$(curl -sS -D "$H" -o "$WORK/page" -w '%{http_code}' "$BASE$p")
    if [ "$code" != 200 ] || ! grep -q '<div id="root">' "$WORK/page"; then fail "GET $p: $code"; fi
    grep -qi "^content-security-policy: default-src 'self'; script-src 'self'; style-src 'self'" "$H" || fail "CSP on $p"
  done
  asset=$(grep -o '/assets/[^"]*\.js' "$WORK/page" | head -n1)
  curl -sS -D "$H" -o /dev/null "$BASE$asset"
  grep -qi '^cache-control: public, max-age=31536000, immutable' "$H" || fail "asset caching"
  code=$(curl -sS -o /dev/null -w '%{http_code}' "$BASE/assets/stale-000.js")
  [ "$code" = 404 ] || fail "missing asset: $code"
  if [ "${E2E_SKIP_BROWSER:-}" = 1 ]; then
    echo "browser step skipped (E2E_SKIP_BROWSER=1)"
  elif [ ! -d web/node_modules/playwright-core ]; then
    fail "web/node_modules missing: run npm ci in web/ or set E2E_SKIP_BROWSER=1"
  else
    say "console at 375px in headless Chrome (sign in by magic link)"
    code=$(curl -sS -o /dev/null -w '%{http_code}' -X POST -H "$J" --data '{"email":"owner@acme.example"}' "$BASE/auth/login")
    [ "$code" = 200 ] || fail "login: $code"
    LINK2=$(wait_link 2)
    (cd web && NICEDAY_BASE="$BASE" NICEDAY_LINK="$LINK2" NICEDAY_FLEET=ci NICEDAY_NODE=build-07 node scripts/smoke-live.mjs) ||
      fail "console smoke"
  fi
else
  echo "web/dist not built: console steps skipped (make web-build)"
fi

say "graceful stop"
kill "$APP_PID"
wait "$APP_PID" || fail "cloud all exited non-zero on SIGTERM"
APP_PID=""
grep -q '"level":"ERROR"' "$WORK/app.log" && { grep '"level":"ERROR"' "$WORK/app.log" | head; fail "errors in the log"; }
grep -q 'ndt_\|ndk_\|/auth/magic/' "$WORK/app.log" && fail "a secret is in the log"
printf '\nE2E OK\n'
