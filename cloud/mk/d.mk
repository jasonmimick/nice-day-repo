# Builder D targets (identity). See docs/PLAN.md.
# Needs Go 1.25+ (crewjam/saml v0.6.x and go-oidc v3.22 require it; see
# docs/CONTRACT-ISSUES.md). DB tests start a throwaway Postgres 16 from the
# local initdb/pg_ctl (or use NICEDAY_TEST_PG) and skip with a message if neither exists.
.PHONY: identity-test identity-fuzz

identity-test:
	$(GO) test -race -p 1 -count=1 ./internal/identity/...

# Fuzz the SAML ACS parser (signature, wrapping, malformed XML).
identity-fuzz:
	$(GO) test -run XXX -fuzz FuzzACSParse -fuzztime 60s ./internal/identity/saml/
