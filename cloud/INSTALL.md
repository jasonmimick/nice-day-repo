# Install Nice Day Cloud

Run your own fleet console for `niceday` nodes. Every path uses the same container
image (`ghcr.io/jasonmimick/niceday-cloud`) and needs no local tools beyond a browser,
except Docker for the first one.

> Status: design. These artifacts are being built; see [docs/PLAN.md](docs/PLAN.md).

| Path | You need | Time | Rough cost / month |
|---|---|---|---|
| [Try it locally](#try-it-locally-docker-compose) | Docker | 5 min | free |
| [AWS](#aws-launch-stack) | AWS account | 20-30 min (RDS and CloudFront take most of it) | ~$60-90 small, ~$250-350 medium, ~$800-1,100 large |
| [Google Cloud](#google-cloud-cloud-shell) | GCP project with billing | 15-20 min | ~$40-90 small |
| [Azure](#azure-deploy-to-azure) | Azure subscription | 15-20 min | ~$40-90 small |
| [Terraform](#terraform) | Terraform 1.6+ | 20-30 min | as above |

Costs are estimates for light use; check your cloud's pricing calculator. Data stays
in your account and region.

## Try it locally (docker compose)

```sh
curl -fsSLO https://raw.githubusercontent.com/jasonmimick/nice-day-repo/main/cloud/deploy/compose/compose.yaml
docker compose up -d
docker compose logs app | grep 'setup token'
```

Open http://localhost:8080/setup, paste the token, create the owner. For evaluation
only: one Postgres container, no backups, localhost only.

## AWS (Launch Stack)

1. Click **Launch Stack** in the README (opens CloudFormation quick-create in your
   account with the template for this release).
2. Fill in `AdminEmail`. Leave `DomainName` empty to get an HTTPS
   `*.cloudfront.net` address, or set your own domain. Pick `Size`. With a domain
   but no `HostedZoneId`, the stack waits until you add the certificate's
   validation CNAME (shown in the stack events) at your DNS provider.
3. Tick the IAM acknowledgement and create. When it finishes, open the stack's
   **Outputs**: `ConsoleURL`, `IngestURL`, and a link to the setup-token secret.

Upgrade: update the stack with the new template URL, or change `ImageTag`.
Remove: delete the stack (the audit bucket and a final DB snapshot are kept).

## Google Cloud (Cloud Shell)

1. Click **Open in Cloud Shell** in the README. It clones the repo and opens a
   short tutorial.
2. Run `./deploy.sh --project <id> --region <region> --admin-email <you>`.
   It enables APIs, creates Cloud SQL for PostgreSQL, Secret Manager secrets, and
   the Cloud Run services, then prints the console URL.

## Azure (Deploy to Azure)

1. Click **Deploy to Azure** in the README.
2. Pick a resource group and region, fill in `adminEmail` and `size`, create.
   It creates Container Apps, Azure Database for PostgreSQL Flexible Server, and
   Key Vault. The console URL is in the deployment outputs.

## Terraform

For teams that manage everything as code: `infra/aws`, `infra/gcp`, `infra/azure`.
Each has the same inputs as the one-click template (`admin_email`, `domain_name`,
`size`, `image_tag`).

## Connect nodes

In the console, create a fleet, add a node, and copy the command it shows:

```sh
export NICEDAY_TOKEN=ndt_...        # shown once
niceday node --server <IngestURL> --name build-07 ~/code
```

Nodes only observe until you set the fleet policy to tow **and** start the node with
`--allow-tow`.
