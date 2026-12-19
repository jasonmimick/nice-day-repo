# Install Nice Day Cloud

Run your own fleet console for `niceday` nodes. Every path runs the same container
image (`ghcr.io/jasonmimick/niceday-cloud`, linux/amd64 and linux/arm64) in your
account and region. The one-click paths need only a browser.

> **Before the first release.** The image is published and the buttons appear in
> the README with the first `cloud-v*` tag. Until then only "Try it locally" from a
> clone (`--build`) works, and none of the cloud paths has been deployed to a real
> account yet; see [docs/STATUS.md](docs/STATUS.md).

| Path | You need | Time | Rough cost / month (small / medium / large) |
|---|---|---|---|
| [Try it locally](#try-it-locally-docker-compose) | Docker with Compose v2 | 5 min | free |
| [AWS](#aws-launch-stack) | AWS account, admin rights | 25-35 min | ~$75-95 / ~$250-320 / ~$750-950 |
| [Google Cloud](#google-cloud-cloud-shell) | project with billing, Owner | 15-20 min | ~$75-90 / ~$180-250 / ~$650-850 |
| [Azure](#azure-deploy-to-azure) | subscription, Owner on a resource group | 15-25 min | ~$35-50 / ~$300-350 / ~$650-800 |
| [Terraform](#terraform) | Terraform 1.6+ or OpenTofu, the cloud's CLI | 20-35 min | same as above |

Sizes: **small** up to ~200 nodes, **medium** up to ~2,000 (highly available
database), **large** up to ~20,000. Costs are list-price estimates for light use
with no free tier or discounts, before data transfer; see [Costs](#costs) for what
they include and check your cloud's calculator. Nothing is sent to us.

## Try it locally (docker compose)

```sh
curl -fsSLO https://raw.githubusercontent.com/jasonmimick/nice-day-repo/main/cloud/deploy/compose/compose.yaml
docker compose up -d
docker compose run --rm --entrypoint cat secrets /app/niceday-setup-token
```

Open http://localhost:8080/setup, paste the token, create the owner. Change the port
with `NICEDAY_PORT=9090 docker compose up -d`.

Sign-in links (magic links) are not mailed in compose unless you set
`NICEDAY_SMTP_ADDR` and `NICEDAY_SMTP_FROM`; they are written to a file in the app
volume instead (never to the logs). Read it with
`docker compose cp app:/var/lib/niceday/mail/outbox.txt -`.

What runs: Postgres 16, a one-off `migrate` container and the app (`cloud all`).
Passwords are generated on first start into Docker volumes. The app connects as a
non-superuser login, never as `postgres`. For evaluation only: one database
container, no backups, plain HTTP on localhost. Remove everything with
`docker compose down -v`.

From a clone, build the image yourself: `cd cloud && docker compose -f deploy/compose/compose.yaml up -d --build`.

## AWS (Launch Stack)

1. Click **Launch Stack** in the README. It opens CloudFormation quick-create with
   the template for that release:

   ```
   https://console.aws.amazon.com/cloudformation/home#/stacks/quickcreate?templateURL=<url-encoded template URL>&stackName=niceday-cloud
   ```

   The template URL is `https://<release-bucket>.s3.amazonaws.com/niceday-cloud/<version>/cloudformation.yaml`
   (quick-create accepts only S3 URLs; the `cloud-release` workflow uploads it on
   each `cloud-v*` tag and prints the button URL in its summary). Pick the region
   in the console's top bar first.
2. Fill in **AdminEmail** and pick **Size**. Fill in **Sign-in email** too
   (for Amazon SES: `email-smtp.<region>.amazonaws.com`, port 587, a verified
   sender, and SES SMTP credentials) unless you will set up SSO right after
   setup: without a mailer, nobody gets a sign-in link, so when the owner's first
   session ends (12 hours idle, 7 days at most) the console cannot be entered
   except through SSO. Leave **DomainName** empty to get an
   HTTPS `https://<id>.cloudfront.net` address, or enter your domain:
   - with **HostedZoneId** (Route 53), DNS and the certificate are done for you;
   - without it, the stack waits on the certificate: add the two validation CNAMEs
     shown in the stack's **Events** (and in ACM) at your DNS provider, then point
     `DomainName` and `ingest.DomainName` at the `DnsTarget` output.
3. Tick **I acknowledge that AWS CloudFormation might create IAM resources** and
   **Create stack**. It takes 25-35 minutes (the database, the CloudFront VPC
   origin and the distribution are most of it).
4. Confirm the "AWS Notification - Subscription Confirmation" email (alarms).
5. Open **Outputs**. Open `SetupTokenSecret`, click **Retrieve secret value**, copy
   it, then open `ConsoleURL/setup` and paste it.

What it creates: a VPC (2 AZs), ECS Fargate (ARM64) services `api`, `ingest`,
`worker`, RDS for PostgreSQL 16 (encrypted, `rds.force_ssl`, Multi-AZ for medium and
large), an internal ALB behind CloudFront through a VPC origin (no domain) or an
internet-facing ALB with an ACM certificate (your domain), a regional WAF on the ALB,
a KMS key, Secrets Manager secrets, SQS queues, an Object Lock audit bucket, a daily
retention task, alarms to `AdminEmail`. Database migrations run as a one-off task
before the services start, on create and on every image change.

Upgrade: **Update stack**, keep the template (or use a newer release URL), change
`ImageTag`. Migrations run before the new tasks start.

Remove: update the stack with `DeletionProtection` = `false`, then delete it. The
audit bucket, the KMS key (needed to read them) and a final database snapshot are
kept; delete those by hand when you no longer need them (objects stay locked until
their retention date).

## Google Cloud (Cloud Shell)

1. Click **Open in Cloud Shell** in the README:

   ```
   https://shell.cloud.google.com/cloudshell/editor?cloudshell_git_repo=https://github.com/jasonmimick/nice-day-repo&cloudshell_workspace=cloud/deploy/gcp&cloudshell_tutorial=TUTORIAL.md
   ```

   It clones the repo into Cloud Shell and opens a short tutorial.
2. Run:

   ```sh
   ./deploy.sh --project <id> --region us-central1 --admin-email you@example.com --size small
   ```

   It enables the APIs and creates an Artifact Registry remote repository (Cloud
   Run cannot pull from ghcr.io directly), a Cloud KMS key, one service account per
   role, Cloud SQL for PostgreSQL 16 (connector only, no authorized networks,
   encrypted connections only), Secret Manager secrets, Pub/Sub topics, an audit
   bucket with object retention, the `migrate` and `retention` Cloud Run jobs, runs
   `migrate`, deploys the `api`, `ingest` and `worker` services and a daily
   scheduler trigger. 15-20 minutes on first run, mostly Cloud SQL.
3. It prints the console URL. Get the token with
   `gcloud secrets versions access latest --secret niceday-setup-token`, open
   `<console URL>/setup` and paste it. This path has no SMTP input yet: set up
   SSO (Settings > SSO) before the first session ends, or add the `NICEDAY_SMTP_*`
   variables to the `api` service by hand ([docs/CLOUD.md](docs/CLOUD.md)).

Re-running is safe: it creates what is missing and keeps passwords. Upgrade with
`./deploy.sh ... --image-tag <version>`. Remove: delete the project, or the
resources named `niceday-*` (turn off Cloud SQL deletion protection first).

## Azure (Deploy to Azure)

1. Click **Deploy to Azure** in the README:

   ```
   https://portal.azure.com/#create/Microsoft.Template/uri/https%3A%2F%2Fraw.githubusercontent.com%2Fjasonmimick%2Fnice-day-repo%2Fmain%2Fcloud%2Fdeploy%2Fazure%2Fazuredeploy.json
   ```

2. Pick a subscription, a new resource group and region; fill in **Admin Email**
   and **Size**; **Review + create**, then **Create**. 15-25 minutes.
3. Open the deployment's **Outputs**. Run `setupTokenCommand` in Cloud Shell (or
   open `setupTokenSecret`; the deploying user is granted read access to that one
   secret), then open `consoleUrl/setup` and paste the token. As on Google Cloud,
   there is no SMTP input yet: set up SSO right after setup, or add the
   `NICEDAY_SMTP_*` variables to the `api` container app.

What it creates: a VNet, Container Apps (`api`, `ingest` with HTTPS ingress,
`worker`), Container Apps jobs (`migrate`, run once during the deployment by a
deployment script, and a daily `retention`), PostgreSQL Flexible Server 16 with
private access only (zone-redundant HA for medium and large; pick a region that
supports it), Key Vault (RBAC, purge protection) with the secrets and an RSA key,
Service Bus (Entra ID auth only), a storage account with version-level
immutability (no shared keys, no public access), Log Analytics, one managed
identity per role with access to only its own secrets.

Upgrade: redeploy with a new `imageTag`. The app logins' passwords and the setup
token are created once and kept; only the migration owner's password rotates on
each redeploy, and `migrate` runs on every deployment before the apps update. Remove: delete the resource group;
Key Vault stays soft-deleted for 90 days (purge protection), and locked audit blobs
block deleting the storage account until their retention ends.

## Terraform

For teams that manage infrastructure as code. Each folder creates the same
resources as its one-click template and has the same inputs (`admin_email`,
`size`, `image_tag`; AWS also `domain_name`, `hosted_zone_id`), except the
CloudFormation template's optional SMTP inputs, which Terraform does not have yet.

| Folder | Extra needs | Notes |
|---|---|---|
| `infra/aws` | AWS CLI v2 (runs the migrate task) | `prevent_destroy` on the KMS key and audit bucket |
| `infra/gcp` | `gcloud` (runs the migrate job); variable `project` | `prevent_destroy` on the key and bucket |
| `infra/azure` | `az` (runs the migrate job) | the caller gets Key Vault Administrator and Storage Blob Data Contributor to write secrets and the container |

```sh
cd cloud/infra/aws            # or gcp, azure
cp terraform.example.tfvars terraform.tfvars && $EDITOR terraform.tfvars
terraform init                # add your own backend first: state holds DB passwords
terraform apply
terraform output
```

Use an encrypted remote backend (S3 + KMS, GCS, Azure Storage): Terraform state
contains the generated database passwords.

## Connect nodes

In the console, create a fleet, add a node, and copy the command it shows:

```sh
export NICEDAY_TOKEN=ndt_...        # shown once
niceday node --server <IngestURL> --name build-07 ~/code
```

Nodes only observe until you set the fleet policy to tow **and** start the node with
`--allow-tow`.

## Costs

Rough monthly list prices for the default region of each path (AWS us-east-1, GCP
us-central1, Azure East US 2), always-on, light traffic, no free tier, no
reservations, before data transfer and log volume. Prices change; check the linked
pricing pages and each cloud's calculator before you commit.

| | small | medium | large |
|---|---|---|---|
| **AWS** | ~$75-95: 3 Fargate ARM tasks 0.25 vCPU/0.5 GB with public IPv4 (~$33), ALB (~$20), RDS db.t4g.micro single-AZ + 20 GB gp3 (~$14), WAF web ACL + 4 rule groups (~$10), Secrets Manager, KMS, CloudWatch (~$8); CloudFront within its free tier | ~$250-320: 5 tasks 0.5 vCPU/1 GB (~$72), NAT gateway (~$33), RDS db.t4g.medium Multi-AZ + 50 GB (~$107), ALB, WAF, Container Insights, rest (~$45) | ~$750-950: 8 tasks 1 vCPU/2 GB (~$230), 2 NAT gateways (~$66), RDS db.r7g.large Multi-AZ + 100 GB (~$370), CloudFront requests (~$50), ALB, WAF, logs (~$80) |
| **GCP** | ~$75-90: worker with always-allocated CPU, 1 vCPU (~$50), Cloud SQL db-g1-small + 20 GB SSD (~$29); api/ingest scale to zero and fit the free request tier | ~$180-250: Cloud SQL db-custom-1-3840 HA + 50 GB (~$115), worker (~$50), api/ingest min 1 instance each (~$20-60) | ~$650-850: Cloud SQL db-custom-4-16384 HA + 100 GB (~$440), worker 2 vCPU (~$95), api/ingest min 2 x 2 vCPU (~$150) |
| **Azure** | ~$35-50: PostgreSQL B1ms + 32 GB (~$16), Container Apps worker 0.25 vCPU always on after the monthly free grant (~$15), Log Analytics, Key Vault, Service Bus Basic, storage (~$5-15) | ~$300-350: PostgreSQL D2ds_v5 zone-redundant HA + 64 GB (~$265), Container Apps (~$35-60) | ~$650-800: PostgreSQL D4ds_v5 HA + 128 GB (~$530), Container Apps (~$120-200) |

Pricing pages: [AWS Fargate](https://aws.amazon.com/fargate/pricing/),
[Amazon RDS for PostgreSQL](https://aws.amazon.com/rds/postgresql/pricing/),
[Elastic Load Balancing](https://aws.amazon.com/elasticloadbalancing/pricing/),
[Amazon VPC (NAT gateway, public IPv4)](https://aws.amazon.com/vpc/pricing/),
[AWS WAF](https://aws.amazon.com/waf/pricing/),
[Amazon CloudFront](https://aws.amazon.com/cloudfront/pricing/),
[AWS Secrets Manager](https://aws.amazon.com/secrets-manager/pricing/),
[AWS Pricing Calculator](https://calculator.aws/);
[Cloud Run](https://cloud.google.com/run/pricing),
[Cloud SQL](https://cloud.google.com/sql/pricing),
[Secret Manager](https://cloud.google.com/secret-manager/pricing),
[Google Cloud Pricing Calculator](https://cloud.google.com/products/calculator);
[Azure Database for PostgreSQL Flexible Server](https://azure.microsoft.com/en-us/pricing/details/postgresql/flexible-server/),
[Azure Container Apps](https://azure.microsoft.com/en-us/pricing/details/container-apps/),
[Azure Pricing Calculator](https://azure.microsoft.com/en-us/pricing/calculator/).
