# Cloud deployment

One container image, three roles, one Postgres. AWS is the reference platform; GCP
and Azure run the same image against the same schema through the cloud interfaces
in `internal/cloud`.

## Runtime shape

| Role | Command | Exposed | Scales on |
|---|---|---|---|
| api | `cloud api` | `app.<cell>.niceday.cloud`: console static files, `/api/v1`, `/auth/*`, `/scim/v2/*`, `/webhooks/*` | CPU, request count |
| ingest | `cloud ingest` | `ingest.<cell>.niceday.cloud`: `/v1/*`, `/healthz` | request count (nodes report every ~15 min; 10,000 nodes is ~11 req/s) |
| worker | `cloud worker` | nothing | outbox depth |
| migrate | `cloud migrate up` | one-off task before each deploy | - |

Config is environment variables naming resources (DB secret name, KMS key id, bucket
name), never secret values. Terraform outputs and the one-click templates feed them.

### Container contract (builder A provides, builder B's templates consume)

| Env | Used by | Value |
|---|---|---|
| `NICEDAY_CLOUD` | all | `aws`, `gcp`, `azure`, `local` |
| `NICEDAY_CELL` | all | `us`, `eu`, or `self` for self-managed |
| `NICEDAY_ADDR` | api, ingest, all | listen address, default `:8080`; `GET /healthz` on it |
| `NICEDAY_DB_SECRET` | every role | name of the secret holding this role's Postgres URL (`postgres://<login>:<pw>@host:5432/niceday?sslmode=verify-full`). Each service gets its own: api/ingest the api login, worker the worker login, retention the retention login, migrate the owner |
| `NICEDAY_API_DB_SECRET`, `NICEDAY_WORKER_DB_SECRET`, `NICEDAY_RETENTION_DB_SECRET` | migrate | secrets whose URLs carry the login names and passwords migrate creates or updates (B creates these secrets with random passwords) |
| `NICEDAY_KMS_KEY` | api, worker | key id / ARN / Key Vault key URL |
| `NICEDAY_AUDIT_BUCKET` | worker | our Object Lock archive bucket |
| `NICEDAY_SETUP_TOKEN_SECRET` | api | secret holding the first-run setup token |
| `NICEDAY_PUBLIC_URL`, `NICEDAY_INGEST_URL` | api | URLs shown in the console and the enroll command |
| `NICEDAY_WEB_DIR` | api, all | console static files (in the image); also `--web-dir`. Any GET that is not an API route gets the file or `index.html` (SPA); a missing `/assets/*` is 404 |
| `NICEDAY_PATH_KEY_SECRET` | api, ingest | secret holding the cell path key (32 random bytes, hex) for `path_mode: hashed`; per-org key = HMAC-SHA256(secret, "niceday-path-key:" + org). Created once by every template; never rotate it (stored hashes would change) |
| `NICEDAY_ADMIN_EMAIL` | api | self-managed: the only `admin_email` that `POST /setup` accepts (filled in when omitted) |
| `NICEDAY_CLIENT_IP_HEADER` | api, ingest | header whose right-most entry is the client address (the hop the platform's load balancer appended): `X-Forwarded-For` behind ALB, Cloud Run, Container Apps; `X-Niceday-Viewer-Ip` behind the CloudFront function. Unset: the TCP peer |
| `NICEDAY_QUEUE_PREFIX`, `NICEDAY_GCP_PROJECT`, `NICEDAY_AZURE_KEY_VAULT_URL`, `NICEDAY_AZURE_STORAGE_ACCOUNT`, `NICEDAY_AZURE_SERVICEBUS_NAMESPACE` | per provider | read by `internal/cloud/<provider>` (see each package's doc) |
| `NICEDAY_LOCAL_DIR`, `NICEDAY_SECRETS_DIR` | local | state dir (objects, `kms.key`; default `/var/lib/niceday`) and secret files dir (default `/run/secrets`, then `NICEDAY_SECRET_<NAME>` env vars) |
| `NICEDAY_SMTP_ADDR`, `NICEDAY_SMTP_FROM`, `NICEDAY_SMTP_USER`, `NICEDAY_SMTP_PASSWORD_SECRET` | api, all | sign-in mail over SMTP (`host:port`; 465 is implicit TLS, other ports need STARTTLS unless loopback); the password is a secret name |
| `NICEDAY_MAIL_FILE` | api, all | dev mailer (compose, tests): append sign-in mail to this file (0600) instead of sending; never logged. Without SMTP or this, mail is dropped with a warning |
| `NICEDAY_SSO_ALLOW_PRIVATE_NETWORKS` | api | `true` lets OIDC discovery / SAML metadata reach private addresses (self-managed with an internal IdP) |
| `NICEDAY_BILLING` | api, worker | `none` (default), `fake`, `stripe`, `aws_marketplace` |

`NICEDAY_CELL` `us` or `eu` is a hosted cell (`/auth/signup` on, `/setup` off);
`self` is self-managed (the opposite). `NICEDAY_PUBLIC_URL` must be https, except
`http://localhost` / loopback, which also drops the Secure cookie flag. Every role
answers `GET /healthz` on `NICEDAY_ADDR`, the worker included.

`cloud migrate up` is idempotent and safe to run on every deploy. `cloud retention`
runs daily as a scheduled task (EventBridge schedule, Cloud Scheduler + Cloud Run job,
Container Apps scheduled job, or inside `cloud all` for compose). With
`NICEDAY_CLOUD=local` the queue is in memory, so compose runs `cloud all` in one
container; Postgres in compose still uses separate owner and app logins, because an
app connected as the `postgres` superuser would bypass RLS.

## Easy install (self-managed)

Rule: a first install needs a browser or one command, never Terraform. Terraform is
the alternative for teams that want it, and what we use for the hosted SaaS. User
steps are in [INSTALL.md](../INSTALL.md).

| Target | Primary path (no local tools) | Artifact | Alternative |
|---|---|---|---|
| Laptop / any VM | `docker compose up` (app + Postgres) | `deploy/compose/compose.yaml` | - |
| AWS | "Launch Stack" CloudFormation quick-create link | `deploy/aws/cloudformation.yaml` | `infra/aws` Terraform |
| GCP | "Open in Cloud Shell" button running `deploy/gcp/deploy.sh` (`gcloud` is preinstalled there) | `deploy/gcp/deploy.sh`, `deploy/gcp/TUTORIAL.md` | `infra/gcp` Terraform |
| Azure | "Deploy to Azure" button | `deploy/azure/main.bicep` compiled to `deploy/azure/azuredeploy.json` | `infra/azure` Terraform |
| Image | everything above pulls one image | `ghcr.io/jasonmimick/niceday-cloud:<version>` (multi-arch), mirrored to `public.ecr.aws` | - |

### Quick-create facts that constrain the artifacts

| Fact | Consequence |
|---|---|
| CloudFormation quick-create (`.../cloudformation/home#/stacks/quickcreate?templateURL=...&stackName=...&param_X=...`) only accepts a `templateURL` in Amazon S3; a raw GitHub URL is rejected | Release CI uploads the template to a public-read S3 bucket per version (`https://<release-bucket>.s3.amazonaws.com/niceday-cloud/<version>/cloudformation.yaml`) and the README button points there. Bucket name is a CI variable, not in the repo |
| Templates over 51,200 bytes must come from S3 anyway; nested stacks need S3 too | One self-contained template; no nested stacks |
| "Deploy to Azure" (`https://portal.azure.com/#create/Microsoft.Template/uri/<url-encoded URL>`) needs ARM JSON at a public URL; raw GitHub URLs work | Commit compiled `azuredeploy.json` next to `main.bicep`; CI fails if they differ |
| Cloud Run pulls from Artifact Registry (and Docker Hub), not from ghcr.io directly | `deploy.sh` creates an Artifact Registry remote repository with ghcr.io as upstream (verify in build; fallback: mirror to Docker Hub) |
| Nodes send bearer tokens; TLS is mandatory | AWS without a domain: CloudFront gives `https://<id>.cloudfront.net` and reaches an **internal** ALB through a CloudFront VPC origin, so tokens never cross the internet in plain HTTP between CloudFront and the ALB (D-25; a public HTTP ALB origin is not acceptable). Cloud Run and Container Apps give HTTPS hostnames by default. Compose binds to localhost unless `NICEDAY_TLS_CERT`/`KEY` are set |
| CloudFront must pass `Authorization` and must not cache | Behaviors use the managed `CachingDisabled` cache policy and `AllViewerExceptHostHeader` origin request policy, all methods allowed; the M2 test checks that `GET /v1/policy` with a node token returns 200 through CloudFront |
| A WAF web ACL for CloudFront can only be created in us-east-1 | The quick-create stack can run in any region, so the template attaches a regional WAF web ACL to the ALB. Without a domain its rate-based rules key on `X-Niceday-Viewer-Ip` (forwarded IP config), which a CloudFront viewer-request function sets from the viewer address, overwriting any client value; the source IP would be CloudFront's. With a domain (no CloudFront) they key on the source IP |
| ACM DNS validation without `HostedZoneId` blocks the stack until the user adds the CNAME | INSTALL.md says so; the stack shows the record in its events |
| One-off migrate before services start | A Lambda-backed custom resource with inline code (`ZipFile`, no S3 asset) runs the ECS migrate task and waits for it |
| Cloud Run worker polls the outbox | Worker service: min instances 1 and CPU always allocated (instance-based billing), or it is throttled between requests. Migrate and retention are Cloud Run jobs. Cloud SQL through the Cloud SQL connector (unix socket) |
| Deploy to Azure cannot run scripts by default | Key Vault uses RBAC; the template grants the deploying user (`deployer().objectId`) "Key Vault Secrets User" so the setup token can be read. The owner password comes from a `newGuid()` parameter default written straight to Key Vault (rotates on redeploy; only migrate uses it); the login URLs and setup token are created once, only if absent, by a deployment script, so redeploys keep them. `az bicep build` output embeds the Bicep version, so CI pins it for the `azuredeploy.json` diff |

### AWS CloudFormation template parameters

Minimal on purpose; everything else has a default.

| Parameter | Default | Meaning |
|---|---|---|
| `AdminEmail` | required | Owner account created at first setup |
| `DomainName` | empty | Empty: CloudFront hostname. Set: ACM certificate (DNS validation) on the ALB; if `HostedZoneId` is also set, records are created |
| `HostedZoneId` | empty | Optional Route 53 zone for `DomainName` |
| `Size` | `small` | `small` / `medium` / `large`, see below |
| `ImageTag` | the template's release version | Pin or upgrade the image |
| `SmtpHost`, `SmtpPort`, `SmtpFrom`, `SmtpUser`, `SmtpPassword` | empty, 587 | Optional sign-in mail (e.g. Amazon SES SMTP). The password goes to Secrets Manager; the tasks get an egress rule for the port (443 is refused). The api reads the password at start: after changing only `SmtpPassword`, force a new deployment of the api service. Without them no magic link is sent, so set up SSO right after `/setup` |

The release bucket holding templates must allow public `GetObject` on the template
path only (no listing); quick-create works from any region with one bucket.

| Size | Nodes (guide) | ECS tasks (api / ingest / worker) | RDS | NAT | Rough cost / month (us-east-1, verify with the AWS calculator) |
|---|---|---|---|---|---|
| small | up to 200 | 1 / 1 / 1, 0.25 vCPU, 0.5 GB, public subnets with SG-only access (no NAT) | `db.t4g.micro`, single-AZ, 20 GB | none | ~$75-95 |
| medium | up to 2,000 | 2 / 2 / 1, 0.5 vCPU, 1 GB | `db.t4g.medium`, Multi-AZ, 50 GB | 1 | ~$250-320 |
| large | up to 20,000 | 3 / 3 / 2, 1 vCPU, 2 GB | `db.r7g.large`, Multi-AZ, 100 GB (no RDS Proxy yet) | 1 per AZ | ~$750-950 |

Costs are the itemized estimates in [INSTALL.md](../INSTALL.md#costs).

The template creates: VPC (2 AZs), ALB (internal behind a
CloudFront VPC origin when `DomainName` is empty; internet-facing with ACM when set),
optional CloudFront, regional WAF on the ALB (managed core rules + rate limit), ECS cluster and 3 services, a one-off migrate
task run by a custom resource before services start, RDS (encrypted with a new KMS
key), Secrets Manager secrets (DB credentials, setup token), S3 audit bucket
(Object Lock), CloudWatch log groups and basic alarms, least-privilege task roles.

Outputs: `ConsoleURL`, `IngestURL` (same host as the console, path `/v1/*`, when `DomainName` is empty; otherwise `ingest.<DomainName>`; nodes use it as
`--server`), `SetupTokenSecret` (a console link to the secret, never the value).

### First-run setup (all paths)

1. Open `ConsoleURL/setup`; paste the setup token from the secret manager (compose:
   `docker compose run --rm --entrypoint cat secrets /app/niceday-setup-token`).
2. The owner account is created for `AdminEmail` (`NICEDAY_ADMIN_EMAIL`) and signed
   in. Setup runs once (`409` afterwards). Then set up sign-in for everyone else:
   an OIDC or SAML provider (Settings > SSO), or SMTP for magic links
   (`NICEDAY_SMTP_*`; the AWS template's `Smtp*` parameters). There is no password
   to forget, and no other way back in: with neither SSO nor mail, the owner is
   locked out when the setup session ends (12 h idle, 7 days absolute), and
   `/setup` does not run again.
3. Break glass: owners can always get a magic link, even when SSO is enforced
   (session `via=break_glass`, audited `auth.break_glass`); this needs working mail.

## AWS (hosted SaaS reference)

This section is the target design for our hosted cells. The self-managed
CloudFormation template above is deliberately smaller (2 AZs, no RDS Proxy, no
interface VPC endpoints, public image instead of ECR); see its own tables.

### Compute: ECS on Fargate

| Option | For | Against |
|---|---|---|
| **ECS Fargate (chosen)** | No nodes to patch, per-task IAM roles, native ALB/CloudWatch/Secrets Manager integration, small Terraform, cheap at our size (3 small services per cell) | Less portable config than Kubernetes; no Helm chart for customers |
| EKS | Kubernetes portability, Helm for self-hosting customers | Control plane cost per cluster per cell, node/add-on upgrades, IRSA and ingress controllers to run, more for a small team to get wrong |
| Lambda | Zero idle cost | 4 MiB reports and long DB transactions fit badly; cold starts on auth paths; diverges from GCP/Azure container path |

Revisit EKS when a customer needs a self-managed (BYOC) deployment; the image does not
change.

### Services per cell

| Need | Service | Settings |
|---|---|---|
| Network | VPC, 3 AZs, public subnets (ALB only), private subnets (tasks), isolated subnets (RDS) | NAT gateway per AZ; VPC endpoints for S3, Secrets Manager, KMS, ECR, CloudWatch Logs, SQS, STS |
| Edge | ALB (one per cell, host-based rules for app and ingest), ACM certificates, AWS WAF | WAF: AWS managed core + known-bad-inputs + IP reputation; rate-based rule 2,000 req/5 min per IP on app, 600 on ingest; body-size rule |
| Compute | ECS cluster, 3 services, Fargate, ARM64 | api 2-10 tasks, ingest 2-10, worker 1-4; min 2 across AZs for api/ingest |
| Images | ECR, scan on push, immutable tags | Deployed by digest |
| Database | RDS for PostgreSQL 16, Multi-AZ DB instance | `db.r7g.large` to start, gp3, KMS CMK, PITR 35 days, Performance Insights, `rds.force_ssl=1`, IAM auth for humans (break-glass only), deletion protection |
| Pooling | RDS Proxy | Fargate task churn; IAM auth from tasks |
| Keys | KMS CMK per cell (`alias/niceday-<cell>`), rotation on | DB, S3, SQS, logs, secret-column envelope keys |
| Secrets | Secrets Manager | DB master (RDS-managed rotation), Stripe, email provider, our own OIDC apps, webhook signing key |
| Queue | SQS standard + DLQ | outbox fan-out: `audit-export`, `siem`, `billing`, `email` |
| Audit archive | S3 bucket, Object Lock compliance mode, SSE-KMS, versioning, no public access | Retention = longest plan retention (7 years) on objects |
| Customer exports | Cross-account `sts:AssumeRole` into a customer role with an external ID per org | Worker role only |
| Observability | CloudWatch Logs (30 days, KMS), metrics, alarms; OpenTelemetry to X-Ray | Alarms: 5xx rate, p99 latency, outbox age, DLQ depth, RDS CPU/storage/replica lag, WAF blocks |
| Account security | CloudTrail org trail, GuardDuty, Security Hub, AWS Config | Separate accounts: `prod-us`, `prod-eu`, `staging`, `shared` (ECR, DNS) via AWS Organizations |
| DNS | Route 53 | `*.us.niceday.cloud`, `*.eu.niceday.cloud` |

### Multi-region

| Topic | Design |
|---|---|
| Model | One independent cell per jurisdiction. No cross-cell DB replication |
| DR inside a jurisdiction | Cross-region read replica (us-east-1 -> us-west-2, eu-central-1 -> eu-west-1), automated backup copy; Terraform can stand up the full cell in the DR region |
| Targets | RPO <= 5 min (replica lag), RTO <= 1 h (promote replica, apply cell module, flip DNS) |
| Tested | Quarterly restore + annual regional failover game day |
| Adding a region | New cell from the same module; new hostnames; no code change |

### AWS Marketplace path

| Step | Work |
|---|---|
| 1 | Register as seller; tax and bank details (company task) |
| 2 | SaaS listing, pricing model "SaaS subscription" (metered, dimension `active_node`) and later "SaaS contract" for annual Enterprise |
| 3 | Fulfillment URL `https://niceday.cloud/marketplace/aws` -> `ResolveCustomer` -> region picker -> org created in the chosen cell, linked to the Marketplace customer id |
| 4 | Subscribe to the listing's SNS topic for `subscribe-success`, `unsubscribe-pending`, `unsubscribe-success`, `entitlement-updated` |
| 5 | `billing/awsmarketplace` provider calls `BatchMeterUsage` hourly with the change in active nodes (idempotent per hour) |
| 6 | AWS review: listing, architecture questionnaire, test buyer flow |
| Later | GCP Marketplace (SaaS, Pub/Sub entitlement + Service Control usage), Azure Marketplace (SaaS fulfillment API v2 + metering API) as more `billing.Provider` implementations |

## Portability: GCP and Azure

Same image, same migrations, same env variable names.

| Need | AWS | GCP | Azure |
|---|---|---|---|
| Containers | ECS Fargate | Cloud Run (api, ingest), Cloud Run with min instances or Cloud Run jobs (worker) | Container Apps (api, ingest, worker) |
| Postgres 16 | RDS Multi-AZ | Cloud SQL for PostgreSQL, HA (regional) | Azure Database for PostgreSQL Flexible Server, zone-redundant HA |
| Edge + TLS | ALB + ACM + WAF | External HTTPS LB + Google-managed certs + Cloud Armor | Front Door + managed certs + WAF policy |
| Keys | KMS | Cloud KMS | Key Vault keys |
| Secrets | Secrets Manager | Secret Manager | Key Vault secrets |
| Queue | SQS | Pub/Sub | Service Bus queues |
| Objects + WORM | S3 + Object Lock | GCS + bucket retention policy (locked) | Blob Storage + immutability policy |
| Identity for tasks | ECS task role | Service account per Cloud Run service | User-assigned managed identity |
| Customer export auth | AssumeRole + external ID | Customer grants our service account `roles/storage.objectCreator` | Customer grants our managed identity "Storage Blob Data Contributor" |
| Logs/metrics | CloudWatch | Cloud Logging/Monitoring | Azure Monitor / Log Analytics |
| Terraform | `infra/aws` | `infra/gcp` | `infra/azure` |

## Cloud abstraction boundary

Only `internal/cloud/{aws,gcp,azure,local}` import cloud SDKs. Everything else
depends on the interfaces in `internal/cloud`:

| Interface | Methods | AWS | GCP | Azure | local (dev/tests) |
|---|---|---|---|---|---|
| `ObjectStore` | `Put(ctx, key, body, PutOptions)`, `Get`, `List(prefix)` | S3 (optionally via assumed role) | GCS | Blob | filesystem dir |
| `Secrets` | `Get(ctx, name) ([]byte, error)` | Secrets Manager | Secret Manager | Key Vault secrets | env/files |
| `KMS` | `Encrypt(ctx, plaintext, aad)`, `Decrypt(ctx, ciphertext, aad)` (envelope: data key wrapped by the cell key) | KMS `GenerateDataKey` | Cloud KMS | Key Vault keys wrap/unwrap | AES-GCM with a fixed dev key |
| `Queue` | `Send(ctx, topic, msg)`, `Receive(ctx, topic, max) ([]Message)`, `Ack` | SQS | Pub/Sub | Service Bus | Postgres table |

`cloud.Provider` bundles the four and is chosen by `NICEDAY_CLOUD=aws|gcp|azure|local`
at start. Postgres is not abstracted: it is the same engine everywhere.
