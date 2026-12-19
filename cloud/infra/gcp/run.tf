locals {
  base_env = {
    NICEDAY_CLOUD       = "gcp"
    NICEDAY_CELL        = "self"
    NICEDAY_GCP_PROJECT = var.project
  }
  role_env = {
    api = {
      NICEDAY_DB_SECRET          = google_secret_manager_secret.db_url["api"].secret_id
      NICEDAY_SETUP_TOKEN_SECRET = google_secret_manager_secret.setup_token.secret_id
      NICEDAY_PATH_KEY_SECRET    = google_secret_manager_secret.path_key.secret_id
      NICEDAY_KMS_KEY            = google_kms_crypto_key.cell.id
      NICEDAY_QUEUE_PREFIX       = "${var.name}-"
      NICEDAY_ADMIN_EMAIL        = var.admin_email
      NICEDAY_PUBLIC_URL         = local.public
      NICEDAY_INGEST_URL         = local.ingest
      NICEDAY_CLIENT_IP_HEADER   = "X-Forwarded-For"
    }
    ingest = {
      NICEDAY_DB_SECRET        = google_secret_manager_secret.db_url["api"].secret_id
      NICEDAY_PATH_KEY_SECRET  = google_secret_manager_secret.path_key.secret_id
      NICEDAY_CLIENT_IP_HEADER = "X-Forwarded-For"
    }
    worker = {
      NICEDAY_DB_SECRET    = google_secret_manager_secret.db_url["worker"].secret_id
      NICEDAY_KMS_KEY      = google_kms_crypto_key.cell.id
      NICEDAY_AUDIT_BUCKET = google_storage_bucket.audit.name
      NICEDAY_QUEUE_PREFIX = "${var.name}-"
    }
    migrate = {
      NICEDAY_DB_SECRET           = google_secret_manager_secret.db_url["owner"].secret_id
      NICEDAY_API_DB_SECRET       = google_secret_manager_secret.db_url["api"].secret_id
      NICEDAY_WORKER_DB_SECRET    = google_secret_manager_secret.db_url["worker"].secret_id
      NICEDAY_RETENTION_DB_SECRET = google_secret_manager_secret.db_url["retention"].secret_id
    }
    retention = {
      NICEDAY_DB_SECRET = google_secret_manager_secret.db_url["retention"].secret_id
    }
  }
}

# ---------------------------------------------------------------- jobs
resource "google_cloud_run_v2_job" "job" {
  for_each            = { migrate = ["migrate", "up"], retention = ["retention"] }
  name                = "${var.name}-${each.key}"
  location            = var.region
  deletion_protection = false
  template {
    task_count = 1
    template {
      service_account = google_service_account.role[each.key].email
      max_retries     = 1
      timeout         = "900s"
      containers {
        image = local.image
        args  = each.value
        dynamic "env" {
          for_each = merge(local.base_env, local.role_env[each.key])
          content {
            name  = env.key
            value = env.value
          }
        }
        volume_mounts {
          name       = "cloudsql"
          mount_path = "/cloudsql"
        }
      }
      volumes {
        name = "cloudsql"
        cloud_sql_instance { instances = [google_sql_database_instance.this.connection_name] }
      }
    }
  }
  depends_on = [google_secret_manager_secret_iam_member.db, google_project_iam_member.sql_client]
}

# Run `cloud migrate up` and wait, whenever the image or job changes.
resource "terraform_data" "migrate" {
  triggers_replace = [local.image, google_cloud_run_v2_job.job["migrate"].id, google_sql_user.owner.id]
  provisioner "local-exec" {
    command = "gcloud run jobs execute ${google_cloud_run_v2_job.job["migrate"].name} --project ${var.project} --region ${var.region} --wait"
  }
  depends_on = [google_secret_manager_secret_version.db_url, google_sql_database.niceday]
}

# -------------------------------------------------------------- services
resource "google_cloud_run_v2_service" "role" {
  for_each            = toset(["api", "ingest", "worker"])
  name                = "${var.name}-${each.key}"
  location            = var.region
  deletion_protection = var.deletion_protection
  # api and ingest are public HTTPS (*.run.app); worker takes no traffic.
  ingress = each.key == "worker" ? "INGRESS_TRAFFIC_INTERNAL_ONLY" : "INGRESS_TRAFFIC_ALL"
  template {
    service_account                  = google_service_account.role[each.key].email
    max_instance_request_concurrency = 80
    scaling {
      min_instance_count = each.key == "worker" ? 1 : local.s.min_web
      max_instance_count = each.key == "worker" ? 1 : local.s.max_web
    }
    containers {
      image = local.image
      args  = [each.key]
      ports { container_port = 8080 }
      resources {
        limits   = { cpu = local.s.cpu, memory = local.s.memory }
        cpu_idle = each.key != "worker" # the worker polls the outbox: CPU always allocated
      }
      # The worker serves /healthz on NICEDAY_ADDR so Cloud Run's startup probe passes.
      env {
        name  = "NICEDAY_ADDR"
        value = ":8080"
      }
      dynamic "env" {
        for_each = merge(local.base_env, local.role_env[each.key])
        content {
          name  = env.key
          value = env.value
        }
      }
      startup_probe {
        http_get { path = "/healthz" }
        period_seconds    = 5
        failure_threshold = 24
      }
      volume_mounts {
        name       = "cloudsql"
        mount_path = "/cloudsql"
      }
    }
    volumes {
      name = "cloudsql"
      cloud_sql_instance { instances = [google_sql_database_instance.this.connection_name] }
    }
  }
  depends_on = [terraform_data.migrate, google_secret_manager_secret_iam_member.setup]
}

# Nodes and browsers reach api and ingest without Google auth; the app
# authenticates every request itself (tokens, sessions).
resource "google_cloud_run_v2_service_iam_member" "public" {
  for_each = toset(["api", "ingest"])
  name     = google_cloud_run_v2_service.role[each.key].name
  location = var.region
  role     = "roles/run.invoker"
  member   = "allUsers"
}

# ------------------------------------------------------- daily retention
resource "google_service_account" "scheduler" {
  account_id   = "${var.name}-scheduler"
  display_name = "Nice Day Cloud scheduler (runs the retention job)"
}

resource "google_cloud_run_v2_job_iam_member" "scheduler" {
  name     = google_cloud_run_v2_job.job["retention"].name
  location = var.region
  role     = "roles/run.invoker"
  member   = google_service_account.scheduler.member
}

resource "google_cloud_scheduler_job" "retention" {
  name      = "${var.name}-retention"
  region    = var.region
  schedule  = "17 3 * * *"
  time_zone = "Etc/UTC"
  http_target {
    http_method = "POST"
    uri         = "https://run.googleapis.com/v2/projects/${var.project}/locations/${var.region}/jobs/${google_cloud_run_v2_job.job["retention"].name}:run"
    oauth_token { service_account_email = google_service_account.scheduler.email }
  }
  depends_on = [google_project_service.api]
}
