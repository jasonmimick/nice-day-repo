module github.com/jasonmimick/nice-day-repo/cloud

go 1.25.0

// Allowed dependencies are listed in docs/DECISIONS.md (D-11). Add a decision
// entry before adding a require line.

require (
	github.com/beevik/etree v1.8.1
	github.com/coreos/go-oidc/v3 v3.22.0
	github.com/crewjam/saml v0.6.3
	github.com/russellhaering/goxmldsig v1.6.1
	golang.org/x/oauth2 v0.36.0
)

require (
	github.com/go-jose/go-jose/v4 v4.1.8 // indirect
	github.com/golang-jwt/jwt/v5 v5.3.1 // indirect
	github.com/jonboulle/clockwork v0.5.0 // indirect
	golang.org/x/crypto v0.55.0 // indirect
)
