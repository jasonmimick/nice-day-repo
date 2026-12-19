locals {
  sizes = {
    small  = { tier = "db-g1-small", availability = "ZONAL", disk = 20, min_web = 0, max_web = 3, cpu = "1", memory = "512Mi", backups = 7 }
    medium = { tier = "db-custom-1-3840", availability = "REGIONAL", disk = 50, min_web = 1, max_web = 10, cpu = "1", memory = "1Gi", backups = 14 }
    large  = { tier = "db-custom-4-16384", availability = "REGIONAL", disk = 100, min_web = 2, max_web = 20, cpu = "2", memory = "2Gi", backups = 30 }
  }
  s       = local.sizes[var.size]
  topics  = ["audit-export", "siem", "billing", "email"]
  roles   = toset(["api", "ingest", "worker", "migrate", "retention"])
  image   = "${var.region}-docker.pkg.dev/${var.project}/${google_artifact_registry_repository.ghcr.repository_id}/${var.upstream_image}:${var.image_tag}"
  run_url = "https://%s-${data.google_project.this.number}.${var.region}.run.app"
  public  = format(local.run_url, "${var.name}-api")
  ingest  = format(local.run_url, "${var.name}-ingest")
  logins = {
    owner     = "niceday_owner"
    api       = "niceday_api_login"
    worker    = "niceday_worker_login"
    retention = "niceday_retention_login"
  }
  # Cloud Run reaches Cloud SQL through the built-in connector (unix socket),
  # which is mutually authenticated and encrypted; no IP allow-list is opened.
  socket = "/cloudsql/${google_sql_database_instance.this.connection_name}"
}

data "google_project" "this" {}

resource "google_project_service" "api" {
  for_each = toset([
    "run.googleapis.com", "sqladmin.googleapis.com", "secretmanager.googleapis.com",
    "cloudkms.googleapis.com", "pubsub.googleapis.com", "artifactregistry.googleapis.com",
    "iam.googleapis.com", "cloudscheduler.googleapis.com", "storage.googleapis.com",
  ])
  service            = each.key
  disable_on_destroy = false
}

# ghcr.io through Artifact Registry: Cloud Run cannot pull from ghcr.io directly.
resource "google_artifact_registry_repository" "ghcr" {
  location      = var.region
  repository_id = "${var.name}-ghcr"
  description   = "Pull-through cache of ghcr.io for Nice Day Cloud"
  format        = "DOCKER"
  mode          = "REMOTE_REPOSITORY"
  remote_repository_config {
    description = "ghcr.io"
    docker_repository {
      custom_repository { uri = "https://ghcr.io" }
    }
  }
  depends_on = [google_project_service.api]
}

# ------------------------------------------------------------------- KMS
resource "google_kms_key_ring" "this" {
  name       = "${var.name}-cell"
  location   = var.region
  depends_on = [google_project_service.api]
}

resource "google_kms_crypto_key" "cell" {
  name            = "cell"
  key_ring        = google_kms_key_ring.this.id
  purpose         = "ENCRYPT_DECRYPT"
  rotation_period = "7776000s"
  lifecycle { prevent_destroy = true }
}

# --------------------------------------------------------- service accounts
resource "google_service_account" "role" {
  for_each     = local.roles
  account_id   = "${var.name}-${each.key}"
  display_name = "Nice Day Cloud ${each.key}"
}

resource "google_project_iam_member" "sql_client" {
  for_each = local.roles
  project  = var.project
  role     = "roles/cloudsql.client"
  member   = google_service_account.role[each.key].member
}

resource "google_kms_crypto_key_iam_member" "envelope" {
  for_each      = toset(["api", "worker"])
  crypto_key_id = google_kms_crypto_key.cell.id
  role          = "roles/cloudkms.cryptoKeyEncrypterDecrypter"
  member        = google_service_account.role[each.key].member
}

# ------------------------------------------------------------- database
resource "random_password" "db" {
  for_each = local.logins
  length   = 40
  special  = false
}

resource "google_sql_database_instance" "this" {
  name                = "${var.name}-pg"
  database_version    = "POSTGRES_16"
  region              = var.region
  deletion_protection = var.deletion_protection
  settings {
    edition           = "ENTERPRISE"
    tier              = local.s.tier
    availability_type = local.s.availability
    disk_type         = "PD_SSD"
    disk_size         = local.s.disk
    disk_autoresize   = true
    backup_configuration {
      enabled                        = true
      point_in_time_recovery_enabled = true
      backup_retention_settings { retained_backups = local.s.backups }
    }
    ip_configuration {
      ipv4_enabled = true # reachable only through the Cloud SQL connector: no authorized networks
      ssl_mode     = "ENCRYPTED_ONLY"
    }
    database_flags {
      name  = "log_connections"
      value = "on"
    }
    insights_config { query_insights_enabled = var.size != "small" }
    deletion_protection_enabled = var.deletion_protection
  }
  depends_on = [google_project_service.api]
}

resource "google_sql_database" "niceday" {
  name     = "niceday"
  instance = google_sql_database_instance.this.name
}

# Cloud SQL built-in user: member of cloudsqlsuperuser (CREATEROLE), not a
# superuser. `cloud migrate up` creates the three login roles.
resource "google_sql_user" "owner" {
  name     = local.logins.owner
  instance = google_sql_database_instance.this.name
  password = random_password.db["owner"].result
}

# -------------------------------------------------------------- secrets
resource "google_secret_manager_secret" "db_url" {
  for_each  = local.logins
  secret_id = "${var.name}-db-${each.key}"
  replication {
    user_managed {
      replicas { location = var.region }
    }
  }
  depends_on = [google_project_service.api]
}

resource "google_secret_manager_secret_version" "db_url" {
  for_each    = local.logins
  secret      = google_secret_manager_secret.db_url[each.key].id
  secret_data = "postgres://${each.value}:${random_password.db[each.key].result}@/niceday?host=${local.socket}&sslmode=disable"
}

resource "random_password" "setup" {
  length  = 48
  special = false
}

resource "google_secret_manager_secret" "setup_token" {
  secret_id = "${var.name}-setup-token"
  replication {
    user_managed {
      replicas { location = var.region }
    }
  }
  depends_on = [google_project_service.api]
}

resource "google_secret_manager_secret_version" "setup_token" {
  secret      = google_secret_manager_secret.setup_token.id
  secret_data = random_password.setup.result
}

locals {
  secret_access = merge(
    { for r in ["api", "ingest"] : "${r}-db" => { role = r, secret = "api" } },
    { "worker-db" = { role = "worker", secret = "worker" } },
    { "retention-db" = { role = "retention", secret = "retention" } },
    { for s in keys(local.logins) : "migrate-${s}" => { role = "migrate", secret = s } },
  )
}

resource "google_secret_manager_secret_iam_member" "db" {
  for_each  = local.secret_access
  secret_id = google_secret_manager_secret.db_url[each.value.secret].id
  role      = "roles/secretmanager.secretAccessor"
  member    = google_service_account.role[each.value.role].member
}

resource "google_secret_manager_secret_iam_member" "setup" {
  secret_id = google_secret_manager_secret.setup_token.id
  role      = "roles/secretmanager.secretAccessor"
  member    = google_service_account.role["api"].member
}

# Cell key for hashed report paths (NICEDAY_PATH_KEY_SECRET). Never rotate it:
# stored path hashes would change.
resource "random_password" "path_key" {
  length  = 64
  special = false
}

resource "google_secret_manager_secret" "path_key" {
  secret_id = "${var.name}-path-key"
  replication {
    user_managed {
      replicas { location = var.region }
    }
  }
  depends_on = [google_project_service.api]
}

resource "google_secret_manager_secret_version" "path_key" {
  secret      = google_secret_manager_secret.path_key.id
  secret_data = random_password.path_key.result
}

resource "google_secret_manager_secret_iam_member" "path_key" {
  for_each  = toset(["api", "ingest"])
  secret_id = google_secret_manager_secret.path_key.id
  role      = "roles/secretmanager.secretAccessor"
  member    = google_service_account.role[each.key].member
}

# -------------------------------------------------------------- Pub/Sub
resource "google_pubsub_topic" "topic" {
  for_each                   = toset(local.topics)
  name                       = "${var.name}-${each.key}"
  message_retention_duration = "604800s"
  depends_on                 = [google_project_service.api]
}

resource "google_pubsub_topic" "dead" {
  name       = "${var.name}-dead-letter"
  depends_on = [google_project_service.api]
}

resource "google_pubsub_subscription" "topic" {
  for_each                   = toset(local.topics)
  name                       = "${var.name}-${each.key}"
  topic                      = google_pubsub_topic.topic[each.key].id
  ack_deadline_seconds       = 120
  message_retention_duration = "604800s"
  expiration_policy { ttl = "" }
  dead_letter_policy {
    dead_letter_topic     = google_pubsub_topic.dead.id
    max_delivery_attempts = 5
  }
}

resource "google_pubsub_subscription" "dead" {
  name                       = "${var.name}-dead-letter"
  topic                      = google_pubsub_topic.dead.id
  message_retention_duration = "604800s"
  expiration_policy { ttl = "" }
}

resource "google_pubsub_topic_iam_member" "publish" {
  for_each = { for p in setproduct(["api", "worker"], local.topics) : "${p[0]}-${p[1]}" => { role = p[0], topic = p[1] } }
  topic    = google_pubsub_topic.topic[each.value.topic].id
  role     = "roles/pubsub.publisher"
  member   = google_service_account.role[each.value.role].member
}

resource "google_pubsub_subscription_iam_member" "consume" {
  for_each     = toset(local.topics)
  subscription = google_pubsub_subscription.topic[each.key].id
  role         = "roles/pubsub.subscriber"
  member       = google_service_account.role["worker"].member
}

# Pub/Sub's service agent must be able to forward to the dead-letter topic.
resource "google_pubsub_topic_iam_member" "dead_publish" {
  topic  = google_pubsub_topic.dead.id
  role   = "roles/pubsub.publisher"
  member = "serviceAccount:service-${data.google_project.this.number}@gcp-sa-pubsub.iam.gserviceaccount.com"
}

resource "google_pubsub_subscription_iam_member" "dead_ack" {
  for_each     = toset(local.topics)
  subscription = google_pubsub_subscription.topic[each.key].id
  role         = "roles/pubsub.subscriber"
  member       = "serviceAccount:service-${data.google_project.this.number}@gcp-sa-pubsub.iam.gserviceaccount.com"
}

# ------------------------------------------------------------ audit bucket
data "google_storage_project_service_account" "gcs" {}

resource "google_kms_crypto_key_iam_member" "gcs" {
  crypto_key_id = google_kms_crypto_key.cell.id
  role          = "roles/cloudkms.cryptoKeyEncrypterDecrypter"
  member        = "serviceAccount:${data.google_storage_project_service_account.gcs.email_address}"
}

resource "google_storage_bucket" "audit" {
  name                        = "${var.project}-${var.name}-audit"
  location                    = var.region
  uniform_bucket_level_access = true
  public_access_prevention    = "enforced"
  enable_object_retention     = true # per-object retention (PutOptions.RetainUntil)
  force_destroy               = false
  versioning { enabled = true }
  encryption { default_kms_key_name = google_kms_crypto_key.cell.id }
  depends_on = [google_kms_crypto_key_iam_member.gcs]
  lifecycle { prevent_destroy = true }
}

# Write, read, list and set retention; never delete or overwrite-with-delete.
resource "google_project_iam_custom_role" "audit_writer" {
  role_id     = replace("${var.name}_audit_writer", "-", "_")
  title       = "Nice Day Cloud audit writer"
  permissions = ["storage.objects.create", "storage.objects.get", "storage.objects.list", "storage.objects.setRetention"]
}

resource "google_storage_bucket_iam_member" "worker" {
  bucket = google_storage_bucket.audit.name
  role   = google_project_iam_custom_role.audit_writer.id
  member = google_service_account.role["worker"].member
}
