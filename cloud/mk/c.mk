# Builder C targets (web console, cloud/web). See docs/PLAN.md.
WEB := web
NPM ?= npm

.PHONY: web web-install web-gen web-gen-check web-lint web-typecheck web-test web-build web-smoke web-smoke-dist web-screenshots web-dev-mock

# Everything CI should run for the console.
web: web-install web-gen-check web-lint web-typecheck web-test web-build

web-install:
	$(call need,$(NPM),install Node.js 22+)
	cd $(WEB) && $(NPM) ci

# Regenerate the typed client from api/openapi.yaml (commit the result).
web-gen:
	cd $(WEB) && $(NPM) run gen:api

# Fail if the committed types are stale against api/openapi.yaml.
web-gen-check:
	cd $(WEB) && $(NPM) run gen:check

web-lint:
	cd $(WEB) && $(NPM) run lint

web-typecheck:
	cd $(WEB) && $(NPM) run typecheck

web-test:
	cd $(WEB) && $(NPM) test

# Static files for `cloud api --web-dir web/dist` (docs/CONTRACT-ISSUES.md C-1).
web-build:
	cd $(WEB) && $(NPM) run build

# Headless Chromium through every screen at 375px and 1280px (needs Chrome or
# `npx playwright install chromium`; set CHROME_PATH to pick one).
web-smoke:
	cd $(WEB) && $(NPM) run smoke

# Same, against the production build under the strict CSP.
web-smoke-dist:
	cd $(WEB) && $(NPM) run smoke:dist

web-screenshots:
	cd $(WEB) && $(NPM) run screenshots

web-dev-mock:
	cd $(WEB) && $(NPM) run dev:mock
