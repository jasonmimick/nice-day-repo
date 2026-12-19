output "console_url" {
  description = "Open console_url/setup and paste the setup token."
  value       = google_cloud_run_v2_service.role["api"].uri
}

output "ingest_url" {
  description = "Nodes use this as --server."
  value       = google_cloud_run_v2_service.role["ingest"].uri
}

output "setup_token_command" {
  description = "Prints the first-run setup token."
  value       = "gcloud secrets versions access latest --secret ${google_secret_manager_secret.setup_token.secret_id} --project ${var.project}"
}

output "audit_bucket" {
  description = "Audit archive bucket (prevent_destroy)."
  value       = google_storage_bucket.audit.name
}
