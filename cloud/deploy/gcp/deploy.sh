#!/usr/bin/env bash
# Nice Day Cloud on Google Cloud, one command, safe to re-run (each step
# creates what is missing and leaves what exists; passwords are generated once
# and kept in Secret Manager).
#
#   ./deploy.sh --project my-project --region us-central1 --admin-email you@example.com [--size small|medium|large]
#
# Creates: Artifact Registry remote repo (ghcr.io pull-through), Cloud KMS key,
# one service account per role, Cloud SQL for PostgreSQL 16, Secret Manager
# secrets, Pub/Sub topics, an audit bucket with object retention, Cloud Run
# jobs (migrate, retention) and services (api, ingest, worker), and a daily
# Cloud Scheduler trigger for retention. Needs gcloud (preinstalled in Cloud
# Shell) and openssl. The same shape in Terraform: cloud/infra/gcp.
set -euo pipefail

usage() {
  cat <<'EOF'
usage: deploy.sh --project ID --region REGION --admin-email EMAIL [options]
  --size small|medium|large   default small (~200 / ~2,000 / ~20,000 nodes)
  --name NAME                 resource prefix, default niceday
  --image-tag TAG             default latest
  --no-deletion-protection    allow deleting the database and services
EOF
}

project="" region="" admin_email="" size="small" name="niceday" image_tag="latest" protect=1
while [ $# -gt 0 ]; do
  case "$1" in
    --project) project="${2:?}"; shift 2 ;;
    --region) region="${2:?}"; shift 2 ;;
    --admin-email) admin_email="${2:?}"; shift 2 ;;
    --size) size="${2:?}"; shift 2 ;;
    --name) name="${2:?}"; shift 2 ;;
    --image-tag) image_tag="${2:?}"; shift 2 ;;
    --no-deletion-protection) protect=0; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "unknown argument: $1" >&2; usage >&2; exit 2 ;;
  esac
done
project="${project:-$(gcloud config get-value project 2>/dev/null || true)}"
[ -n "$project" ] || { echo "--project is required" >&2; exit 2; }
[ -n "$region" ] || { echo "--region is required (e.g. us-central1, europe-west1)" >&2; exit 2; }
[[ "$admin_email" =~ ^[^@[:space:]]+@[^@[:space:]]+\.[^@[:space:]]+$ ]] || { echo "--admin-email must be an email address" >&2; exit 2; }
[[ "$name" =~ ^[a-z][a-z0-9-]{1,20}$ ]] || { echo "--name: 2-21 lowercase letters, digits, hyphens" >&2; exit 2; }
case "$size" in
  small)  tier=db-g1-small;       avail=zonal;    disk=20;  min_web=0; max_web=3;  cpu=1; mem=512Mi; backups=7 ;;
  medium) tier=db-custom-1-3840;  avail=regional; disk=50;  min_web=1; max_web=10; cpu=1; mem=1Gi;   backups=14 ;;
  large)  tier=db-custom-4-16384; avail=regional; disk=100; min_web=2; max_web=20; cpu=2; mem=2Gi;   backups=30 ;;
  *) echo "--size must be small, medium or large" >&2; exit 2 ;;
esac

g() { gcloud --project "$project" --quiet "$@"; }
step() { printf '\n== %s\n' "$*"; }
exists() { "$@" >/dev/null 2>&1; }
rand() { openssl rand -hex 24; }

step "APIs"
g services enable run.googleapis.com sqladmin.googleapis.com secretmanager.googleapis.com \
  cloudkms.googleapis.com pubsub.googleapis.com artifactregistry.googleapis.com iam.googleapis.com \
  cloudscheduler.googleapis.com storage.googleapis.com
number=$(g projects describe "$project" --format='value(projectNumber)')

step "Artifact Registry remote repository for ghcr.io"
repo="$name-ghcr"
exists g artifacts repositories describe "$repo" --location "$region" ||
  g artifacts repositories create "$repo" --location "$region" --repository-format docker \
    --mode remote-repository --remote-repo-config-desc "ghcr.io" --remote-docker-repo "https://ghcr.io"
image="$region-docker.pkg.dev/$project/$repo/jasonmimick/niceday-cloud:$image_tag"

step "Cloud KMS key"
exists g kms keyrings describe "$name-cell" --location "$region" || g kms keyrings create "$name-cell" --location "$region"
exists g kms keys describe cell --keyring "$name-cell" --location "$region" ||
  g kms keys create cell --keyring "$name-cell" --location "$region" --purpose encryption \
    --rotation-period 90d --next-rotation-time "$(date -u -d '+90 days' +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -v+90d +%Y-%m-%dT%H:%M:%SZ)"
key="projects/$project/locations/$region/keyRings/$name-cell/cryptoKeys/cell"

step "Service accounts"
sa() { echo "$name-$1@$project.iam.gserviceaccount.com"; }
for r in api ingest worker migrate retention scheduler; do
  exists g iam service-accounts describe "$(sa "$r")" ||
    g iam service-accounts create "$name-$r" --display-name "Nice Day Cloud $r"
done
for r in api ingest worker migrate retention; do
  g projects add-iam-policy-binding "$project" --member "serviceAccount:$(sa "$r")" \
    --role roles/cloudsql.client --condition None >/dev/null
done
for r in api worker; do
  g kms keys add-iam-policy-binding cell --keyring "$name-cell" --location "$region" \
    --member "serviceAccount:$(sa "$r")" --role roles/cloudkms.cryptoKeyEncrypterDecrypter >/dev/null
done

step "Cloud SQL for PostgreSQL 16 ($tier, $avail) - first run takes 5-10 minutes"
inst="$name-pg"
if ! exists g sql instances describe "$inst"; then
  prot=--deletion-protection; [ "$protect" = 1 ] || prot=--no-deletion-protection
  g sql instances create "$inst" --region "$region" --database-version POSTGRES_16 --edition enterprise \
    --tier "$tier" --availability-type "$avail" --storage-type SSD --storage-size "$disk" --storage-auto-increase \
    --backup --enable-point-in-time-recovery --retained-backups-count "$backups" \
    --ssl-mode ENCRYPTED_ONLY --database-flags log_connections=on "$prot"
fi
conn=$(g sql instances describe "$inst" --format='value(connectionName)')
exists g sql databases describe niceday --instance "$inst" || g sql databases create niceday --instance "$inst"

step "Secrets (generated once)"
secret_put() { # name value: create the secret with value if it does not exist
  if exists g secrets describe "$1"; then return 1; fi
  g secrets create "$1" --replication-policy user-managed --locations "$region" >/dev/null
  printf '%s' "$2" | g secrets versions add "$1" --data-file=- >/dev/null
}
socket="/cloudsql/$conn"
for pair in owner:niceday_owner api:niceday_api_login worker:niceday_worker_login retention:niceday_retention_login; do
  role="${pair%%:*}" login="${pair#*:}"
  pw=$(rand)
  if secret_put "$name-db-$role" "postgres://$login:$pw@/niceday?host=$socket&sslmode=disable"; then
    if [ "$role" = owner ]; then
      # Built-in Cloud SQL user: cloudsqlsuperuser member (CREATEROLE), not a superuser.
      if exists g sql users describe niceday_owner --instance "$inst"; then
        g sql users set-password niceday_owner --instance "$inst" --password "$pw"
      else
        g sql users create niceday_owner --instance "$inst" --password "$pw"
      fi
    fi
    echo "created $name-db-$role"
  fi
done
if secret_put "$name-setup-token" "$(rand)"; then echo "created $name-setup-token"; fi
grant_secret() { g secrets add-iam-policy-binding "$1" --member "serviceAccount:$(sa "$2")" --role roles/secretmanager.secretAccessor >/dev/null; }
grant_secret "$name-db-api" api
grant_secret "$name-db-api" ingest
grant_secret "$name-db-worker" worker
grant_secret "$name-db-retention" retention
grant_secret "$name-setup-token" api
for s in owner api worker retention; do grant_secret "$name-db-$s" migrate; done

step "Pub/Sub"
exists g pubsub topics describe "$name-dead-letter" || g pubsub topics create "$name-dead-letter"
exists g pubsub subscriptions describe "$name-dead-letter" ||
  g pubsub subscriptions create "$name-dead-letter" --topic "$name-dead-letter" --expiration-period never
pubsub_agent="serviceAccount:service-$number@gcp-sa-pubsub.iam.gserviceaccount.com"
g pubsub topics add-iam-policy-binding "$name-dead-letter" --member "$pubsub_agent" --role roles/pubsub.publisher >/dev/null
for t in audit-export siem billing email; do
  exists g pubsub topics describe "$name-$t" || g pubsub topics create "$name-$t"
  exists g pubsub subscriptions describe "$name-$t" ||
    g pubsub subscriptions create "$name-$t" --topic "$name-$t" --ack-deadline 120 --expiration-period never \
      --dead-letter-topic "$name-dead-letter" --max-delivery-attempts 5
  for r in api worker; do
    g pubsub topics add-iam-policy-binding "$name-$t" --member "serviceAccount:$(sa "$r")" --role roles/pubsub.publisher >/dev/null
  done
  g pubsub subscriptions add-iam-policy-binding "$name-$t" --member "serviceAccount:$(sa worker)" --role roles/pubsub.subscriber >/dev/null
  g pubsub subscriptions add-iam-policy-binding "$name-$t" --member "$pubsub_agent" --role roles/pubsub.subscriber >/dev/null
done

step "Audit bucket (per-object retention, CMEK, no public access)"
bucket="$project-$name-audit"
g storage service-agent --authorize-cmek "$key" >/dev/null
if ! exists g storage buckets describe "gs://$bucket"; then
  g storage buckets create "gs://$bucket" --location "$region" --uniform-bucket-level-access \
    --public-access-prevention --enable-per-object-retention --default-encryption-key "$key"
  g storage buckets update "gs://$bucket" --versioning
fi
role_id="${name//-/_}_audit_writer"
exists g iam roles describe "$role_id" ||
  g iam roles create "$role_id" --title "Nice Day Cloud audit writer" \
    --permissions storage.objects.create,storage.objects.get,storage.objects.list,storage.objects.setRetention
g storage buckets add-iam-policy-binding "gs://$bucket" --member "serviceAccount:$(sa worker)" \
  --role "projects/$project/roles/$role_id" >/dev/null

step "Cloud Run jobs and migration"
run_url() { echo "https://$name-$1-$number.$region.run.app"; }
base="NICEDAY_CLOUD=gcp,NICEDAY_CELL=self,NICEDAY_GCP_PROJECT=$project"
job() { # name args env sa
  g run jobs deploy "$name-$1" --region "$region" --image "$image" --args "$2" --set-env-vars "$base,$3" \
    --service-account "$(sa "$4")" --set-cloudsql-instances "$conn" --max-retries 1 --task-timeout 900s
}
job migrate "migrate,up" "NICEDAY_DB_SECRET=$name-db-owner,NICEDAY_API_DB_SECRET=$name-db-api,NICEDAY_WORKER_DB_SECRET=$name-db-worker,NICEDAY_RETENTION_DB_SECRET=$name-db-retention" migrate
job retention "retention" "NICEDAY_DB_SECRET=$name-db-retention" retention
g run jobs execute "$name-migrate" --region "$region" --wait

step "Cloud Run services"
svc() { # role env extra-flags...
  local role="$1" env="$2"; shift 2
  g run deploy "$name-$role" --region "$region" --image "$image" --args "$role" --port 8080 \
    --service-account "$(sa "$role")" --set-cloudsql-instances "$conn" --cpu "$cpu" --memory "$mem" \
    --set-env-vars "$base,NICEDAY_ADDR=:8080,$env" "$@"
}
svc ingest "NICEDAY_DB_SECRET=$name-db-api,NICEDAY_CLIENT_IP_HEADER=X-Forwarded-For" \
  --allow-unauthenticated --ingress all --min-instances "$min_web" --max-instances "$max_web"
svc api "NICEDAY_DB_SECRET=$name-db-api,NICEDAY_SETUP_TOKEN_SECRET=$name-setup-token,NICEDAY_KMS_KEY=$key,NICEDAY_QUEUE_PREFIX=$name-,NICEDAY_ADMIN_EMAIL=$admin_email,NICEDAY_PUBLIC_URL=$(run_url api),NICEDAY_INGEST_URL=$(run_url ingest),NICEDAY_CLIENT_IP_HEADER=X-Forwarded-For" \
  --allow-unauthenticated --ingress all --min-instances "$min_web" --max-instances "$max_web"
svc worker "NICEDAY_DB_SECRET=$name-db-worker,NICEDAY_KMS_KEY=$key,NICEDAY_AUDIT_BUCKET=$bucket,NICEDAY_QUEUE_PREFIX=$name-" \
  --no-allow-unauthenticated --ingress internal --min-instances 1 --max-instances 1 --no-cpu-throttling

step "Daily retention trigger"
g run jobs add-iam-policy-binding "$name-retention" --region "$region" \
  --member "serviceAccount:$(sa scheduler)" --role roles/run.invoker >/dev/null
exists g scheduler jobs describe "$name-retention" --location "$region" ||
  g scheduler jobs create http "$name-retention" --location "$region" --schedule "17 3 * * *" --time-zone Etc/UTC \
    --http-method POST --uri "https://run.googleapis.com/v2/projects/$project/locations/$region/jobs/$name-retention:run" \
    --oauth-service-account-email "$(sa scheduler)"

console=$(g run services describe "$name-api" --region "$region" --format='value(status.url)')
ingest=$(g run services describe "$name-ingest" --region "$region" --format='value(status.url)')
cat <<EOF

Nice Day Cloud is running.
  Console:      $console/setup
  Setup token:  gcloud secrets versions access latest --secret $name-setup-token --project $project
  Nodes:        niceday node --server $ingest ...
EOF
