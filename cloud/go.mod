module github.com/jasonmimick/nice-day-repo/cloud

go 1.25.0

// Allowed dependencies are listed in docs/DECISIONS.md (D-11). Add a decision
// entry before adding a require line.

require (
	github.com/aws/aws-sdk-go-v2 v1.51.0
	github.com/aws/aws-sdk-go-v2/config v1.34.1
	github.com/aws/aws-sdk-go-v2/credentials v1.22.1
	github.com/aws/aws-sdk-go-v2/service/kms v1.65.1
	github.com/aws/aws-sdk-go-v2/service/s3 v1.119.1
	github.com/aws/aws-sdk-go-v2/service/secretsmanager v1.53.1
	github.com/aws/aws-sdk-go-v2/service/sqs v1.55.1
	github.com/aws/aws-sdk-go-v2/service/sts v1.57.1
	github.com/aws/smithy-go v1.31.0
	github.com/beevik/etree v1.8.1
	github.com/coreos/go-oidc/v3 v3.22.0
	github.com/crewjam/saml v0.6.3
	github.com/jackc/pgx/v5 v5.8.0
	github.com/russellhaering/goxmldsig v1.6.1
	golang.org/x/oauth2 v0.36.0
)

require (
	github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream v1.8.0 // indirect
	github.com/aws/aws-sdk-go-v2/feature/ec2/imds v1.20.15 // indirect
	github.com/aws/aws-sdk-go-v2/internal/configsources v1.5.18 // indirect
	github.com/aws/aws-sdk-go-v2/internal/endpoints/v2 v2.8.18 // indirect
	github.com/aws/aws-sdk-go-v2/internal/v4a v1.5.18 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/accept-encoding v1.13.30 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/checksum v1.11.19 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/presigned-url v1.14.18 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/s3shared v1.21.0 // indirect
	github.com/aws/aws-sdk-go-v2/service/signin v1.16.1 // indirect
	github.com/aws/aws-sdk-go-v2/service/sso v1.41.1 // indirect
	github.com/aws/aws-sdk-go-v2/service/ssooidc v1.46.1 // indirect
	github.com/go-jose/go-jose/v4 v4.1.8 // indirect
	github.com/golang-jwt/jwt/v5 v5.3.1 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.2 // indirect
	github.com/jonboulle/clockwork v0.5.0 // indirect
	golang.org/x/crypto v0.55.0 // indirect
	golang.org/x/sync v0.22.0 // indirect
	golang.org/x/text v0.41.0 // indirect
)
