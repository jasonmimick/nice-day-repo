# Builder A targets. See docs/PLAN.md.
.PHONY: test-a test-oss-compat

# Control-plane tests. DB tests start a private Postgres (initdb/pg_ctl on PATH
# or /usr/lib/postgresql/*/bin) or use NICEDAY_TEST_PG; without either they skip.
test-a:
	$(GO) test -p 1 ./cmd/... ./internal/store/... ./internal/fleet/... ./internal/api/... ./internal/audit/... ./internal/metrics/... ./internal/billing/... ./internal/ratelimit/...

# The OSS compatibility acceptance test: builds ../cmd/niceday unmodified and
# runs `niceday node --once` against ingest on a real Postgres.
test-oss-compat:
	$(GO) test -p 1 -run 'TestOSSCompatibility' -v ./internal/fleet/
