#!/bin/sh
# Apply migrations to a throwaway database as a non-superuser owner, then run
# internal/store/testdata/rls_check.sql as the app role.
# NICEDAY_TEST_PG: a superuser URL to a disposable Postgres 16 server, e.g.
#   postgres://postgres@localhost:5432/postgres?sslmode=disable
set -eu
: "${NICEDAY_TEST_PG:?set NICEDAY_TEST_PG to a superuser URL on a throwaway Postgres}"
cd "$(dirname "$0")/.."
db="nd_check_$$"
q() { psql "$NICEDAY_TEST_PG" -X -q -v ON_ERROR_STOP=1 "$@"; }
cleanup() { q -c "DROP DATABASE IF EXISTS $db" >/dev/null 2>&1 || true; }
trap cleanup EXIT
q -c "DO \$\$ BEGIN
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname='niceday_owner') THEN CREATE ROLE niceday_owner NOLOGIN CREATEROLE; END IF;
END \$\$" -c "CREATE DATABASE $db OWNER niceday_owner"
url=$(printf '%s' "$NICEDAY_TEST_PG" | sed "s#/[^/?]*\(?\|\$\)#/$db\1#")
for f in internal/store/migrations/*.sql; do
  PGOPTIONS='-c role=niceday_owner' psql "$url" -X -q -v ON_ERROR_STOP=1 -f "$f"
done
# Stand-ins for the login roles: api/ingest, worker, retention job.
psql "$url" -X -q -v ON_ERROR_STOP=1 -c "DO \$\$ BEGIN
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname='nd_check_app') THEN CREATE ROLE nd_check_app NOLOGIN; END IF;
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname='nd_check_worker') THEN CREATE ROLE nd_check_worker NOLOGIN; END IF;
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname='nd_check_ret') THEN CREATE ROLE nd_check_ret NOLOGIN; END IF;
END \$\$; GRANT niceday_app TO nd_check_app; GRANT niceday_app, niceday_worker TO nd_check_worker;
GRANT niceday_retention TO nd_check_ret;"
psql "$url" -X -q -v ON_ERROR_STOP=1 -f internal/store/testdata/rls_check.sql
