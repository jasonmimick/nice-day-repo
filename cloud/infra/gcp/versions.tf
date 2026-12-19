# Nice Day Cloud on Google Cloud (Terraform / OpenTofu): Cloud Run, Cloud SQL
# for PostgreSQL 16, Secret Manager, Cloud KMS, Pub/Sub, GCS. Same shape as
# deploy/gcp/deploy.sh. Configure your own backend (GCS state): state holds the
# generated database passwords. Running it needs gcloud (to run the migrate job).
terraform {
  required_version = ">= 1.6"
  required_providers {
    google = { source = "hashicorp/google", version = ">= 6.10, < 8.0" }
    random = { source = "hashicorp/random", version = "~> 3.6" }
  }
}

provider "google" {
  project = var.project
  region  = var.region
}
