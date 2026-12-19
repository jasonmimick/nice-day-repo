locals {
  sizes = {
    small  = { api = 1, ingest = 1, worker = 1, cpu = 256, memory = 512, db_class = "db.t4g.micro", multi_az = false, storage = 20, backups = 7, nat = 0 }
    medium = { api = 2, ingest = 2, worker = 1, cpu = 512, memory = 1024, db_class = "db.t4g.medium", multi_az = true, storage = 50, backups = 14, nat = 1 }
    large  = { api = 3, ingest = 3, worker = 2, cpu = 1024, memory = 2048, db_class = "db.r7g.large", multi_az = true, storage = 100, backups = 35, nat = 2 }
  }
  s          = local.sizes[var.size]
  has_domain = var.domain_name != ""
  has_zone   = local.has_domain && var.hosted_zone_id != ""
  small      = var.size == "small"
  topics     = ["audit-export", "siem", "billing", "email"]
  image      = "${var.image_repository}:${var.image_tag}"

  # Small runs tasks in public subnets (public IP, inbound only from the ALB)
  # to avoid a NAT gateway; larger sizes use private subnets behind NAT.
  task_subnets   = local.small ? aws_subnet.public[*].id : aws_subnet.private[*].id
  task_public_ip = local.small

  public_url = local.has_domain ? "https://${var.domain_name}" : "https://${aws_cloudfront_distribution.this[0].domain_name}"
  ingest_url = local.has_domain ? "https://ingest.${var.domain_name}" : local.public_url
  ip_header  = local.has_domain ? "X-Forwarded-For" : "X-Niceday-Viewer-Ip"
  pg_tail    = "5432/niceday?sslmode=verify-full&sslrootcert=/etc/ssl/certs/rds-global-bundle.pem"
}

data "aws_region" "current" {}
data "aws_caller_identity" "current" {}
data "aws_partition" "current" {}
data "aws_availability_zones" "up" { state = "available" }
