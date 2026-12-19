output "console_url" {
  description = "Open console_url/setup and paste the setup token."
  value       = local.public_url
}

output "ingest_url" {
  description = "Nodes use this as --server."
  value       = local.ingest_url
}

output "setup_token_secret" {
  description = "Secret holding the first-run setup token (read with: aws secretsmanager get-secret-value --secret-id <arn>)."
  value       = aws_secretsmanager_secret.setup_token.arn
}

output "audit_bucket" {
  description = "Object Lock audit archive bucket (prevent_destroy)."
  value       = aws_s3_bucket.audit.id
}

output "dns_target" {
  description = "With a domain but no hosted_zone_id: point domain_name and ingest.domain_name here, and add the certificate validation records."
  value       = local.has_domain ? aws_lb.this.dns_name : null
}

output "certificate_validation_records" {
  description = "With a domain but no hosted_zone_id: add these CNAMEs at your DNS provider."
  value       = local.has_domain && !local.has_zone ? [for o in aws_acm_certificate.this[0].domain_validation_options : { name = o.resource_record_name, type = o.resource_record_type, value = o.resource_record_value }] : []
}
