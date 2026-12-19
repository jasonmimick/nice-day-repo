# Deploy Nice Day Cloud on Google Cloud

## Before you start

This deploys the Nice Day Cloud fleet console into a Google Cloud project you
own: Cloud Run, Cloud SQL for PostgreSQL 16, Secret Manager, Cloud KMS, Pub/Sub
and a Cloud Storage audit bucket. It takes about 15-20 minutes, most of it
creating the database.

You need a project with billing enabled, and the Owner role on it (or Editor
plus Security Admin).

<walkthrough-project-setup billing="true"></walkthrough-project-setup>

## Choose the project and region

Set the project you selected above:

```sh
gcloud config set project <walkthrough-project-id/>
```

Pick a region close to your nodes, for example `us-central1`,
`europe-west1` or `asia-northeast1`. Your data stays in that region.

## Deploy

Run the script with your email (the console's first owner) and a size:
`small` (up to ~200 nodes), `medium` (~2,000, highly available database) or
`large` (~20,000).

```sh
./deploy.sh --project <walkthrough-project-id/> --region us-central1 --admin-email you@example.com --size small
```

The script is safe to run again: it creates what is missing and keeps what
exists, including generated passwords. Run it again with `--image-tag` to
upgrade.

## Sign in

When the script finishes it prints the console URL. Get the one-time setup
token:

```sh
gcloud secrets versions access latest --secret niceday-setup-token
```

Open the console URL, go to `/setup`, paste the token and create the owner
account. Then create a fleet and copy the enroll command for your first node.

## Clean up

To remove everything, delete the Cloud Run services and jobs, the Cloud SQL
instance (turn off deletion protection first), the Pub/Sub topics, the secrets
and the audit bucket, or delete the project. The audit bucket keeps objects
under retention until their retention date.

<walkthrough-conclusion-trophy></walkthrough-conclusion-trophy>
