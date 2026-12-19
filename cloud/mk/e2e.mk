# Integration targets (one product end to end). See scripts/e2e.sh.
#
#   make e2e        build the console, then Postgres 16 + migrate + `cloud all` +
#                   signup + OSS node + policy + audit + console at 375px
#   make e2e-api    the same without the browser step (no Node or Chrome needed
#                   if web/dist is absent; the console steps are skipped)
.PHONY: e2e e2e-api

e2e: web-install web-build
	./scripts/e2e.sh

e2e-api:
	E2E_SKIP_BROWSER=1 ./scripts/e2e.sh
