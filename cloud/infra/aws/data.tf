# ------------------------------------------------------------------- key
resource "aws_kms_key" "cell" {
  description         = "Nice Day Cloud cell key (${var.name})"
  enable_key_rotation = true
  # Keep the key if the stack is destroyed: the audit bucket and the final DB
  # snapshot are encrypted with it.
  deletion_window_in_days = 30
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Sid       = "AccountAdminThroughIAM"
        Effect    = "Allow"
        Principal = { AWS = "arn:${data.aws_partition.current.partition}:iam::${data.aws_caller_identity.current.account_id}:root" }
        Action    = "kms:*"
        Resource  = "*"
      },
      {
        Sid       = "CloudWatchLogs"
        Effect    = "Allow"
        Principal = { Service = "logs.${data.aws_region.current.name}.amazonaws.com" }
        Action    = ["kms:Encrypt*", "kms:Decrypt*", "kms:ReEncrypt*", "kms:GenerateDataKey*", "kms:Describe*"]
        Resource  = "*"
        Condition = { ArnLike = { "kms:EncryptionContext:aws:logs:arn" = "arn:${data.aws_partition.current.partition}:logs:${data.aws_region.current.name}:${data.aws_caller_identity.current.account_id}:log-group:/niceday/${var.name}/*" } }
      },
      {
        Sid       = "CloudWatchAlarmsToSNS"
        Effect    = "Allow"
        Principal = { Service = "cloudwatch.amazonaws.com" }
        Action    = ["kms:Decrypt", "kms:GenerateDataKey*"]
        Resource  = "*"
        Condition = { StringEquals = { "aws:SourceAccount" = data.aws_caller_identity.current.account_id } }
      },
    ]
  })
  lifecycle { prevent_destroy = true }
}

resource "aws_kms_alias" "cell" {
  name          = "alias/niceday-${var.name}"
  target_key_id = aws_kms_key.cell.key_id
}

# --------------------------------------------------------------- secrets
# Passwords are generated here and live only in Secrets Manager and in
# Terraform state (use an encrypted backend). Processes get secret ARNs, never
# values (NICEDAY_DB_SECRET names the secret).
resource "random_password" "db" {
  for_each = toset(["owner", "api", "worker", "retention"])
  length   = 40
  special  = false
}

resource "random_password" "setup" {
  length  = 48
  special = false
}

# Cell key for hashed report paths (NICEDAY_PATH_KEY_SECRET). Never rotate it:
# stored path hashes would change.
resource "random_password" "path_key" {
  length  = 64
  special = false
}

locals {
  logins = {
    owner     = "niceday_owner"
    api       = "niceday_api_login"
    worker    = "niceday_worker_login"
    retention = "niceday_retention_login"
  }
}

resource "aws_secretsmanager_secret" "db_url" {
  for_each                = local.logins
  name_prefix             = "${var.name}/db/${each.key}-"
  description             = "Postgres URL for ${each.value}"
  kms_key_id              = aws_kms_key.cell.arn
  recovery_window_in_days = 7
}

resource "aws_secretsmanager_secret_version" "db_url" {
  for_each      = local.logins
  secret_id     = aws_secretsmanager_secret.db_url[each.key].id
  secret_string = "postgres://${each.value}:${random_password.db[each.key].result}@${aws_db_instance.this.address}:${local.pg_tail}"
}

resource "aws_secretsmanager_secret" "setup_token" {
  name_prefix             = "${var.name}/setup-token-"
  description             = "First-run setup token for the console. Rotate to re-open /setup."
  kms_key_id              = aws_kms_key.cell.arn
  recovery_window_in_days = 7
}

resource "aws_secretsmanager_secret_version" "setup_token" {
  secret_id     = aws_secretsmanager_secret.setup_token.id
  secret_string = random_password.setup.result
}

resource "aws_secretsmanager_secret" "path_key" {
  name_prefix             = "${var.name}/path-key-"
  description             = "Cell key for hashed report paths. Never rotate it (stored hashes would change)."
  kms_key_id              = aws_kms_key.cell.arn
  recovery_window_in_days = 30
}

resource "aws_secretsmanager_secret_version" "path_key" {
  secret_id     = aws_secretsmanager_secret.path_key.id
  secret_string = random_password.path_key.result
}

# -------------------------------------------------------------- database
resource "aws_db_subnet_group" "this" {
  name_prefix = "${var.name}-"
  subnet_ids  = aws_subnet.db[*].id
}

resource "aws_db_parameter_group" "this" {
  name_prefix = "${var.name}-pg16-"
  family      = "postgres16"
  parameter {
    name  = "rds.force_ssl"
    value = "1"
  }
  parameter {
    name  = "password_encryption"
    value = "scram-sha-256"
  }
  parameter {
    name  = "log_connections"
    value = "1"
  }
  lifecycle { create_before_destroy = true }
}

resource "aws_db_instance" "this" {
  identifier_prefix                     = "${var.name}-"
  engine                                = "postgres"
  engine_version                        = "16"
  auto_minor_version_upgrade            = true
  instance_class                        = local.s.db_class
  multi_az                              = local.s.multi_az
  allocated_storage                     = local.s.storage
  max_allocated_storage                 = 1000
  storage_type                          = "gp3"
  storage_encrypted                     = true
  kms_key_id                            = aws_kms_key.cell.arn
  db_name                               = "niceday"
  username                              = local.logins.owner
  password                              = random_password.db["owner"].result
  db_subnet_group_name                  = aws_db_subnet_group.this.name
  parameter_group_name                  = aws_db_parameter_group.this.name
  vpc_security_group_ids                = [aws_security_group.db.id]
  publicly_accessible                   = false
  backup_retention_period               = local.s.backups
  copy_tags_to_snapshot                 = true
  deletion_protection                   = var.deletion_protection
  skip_final_snapshot                   = false
  final_snapshot_identifier             = "${var.name}-final"
  performance_insights_enabled          = !local.small
  performance_insights_kms_key_id       = local.small ? null : aws_kms_key.cell.arn
  enabled_cloudwatch_logs_exports       = ["postgresql"]
  apply_immediately                     = false
  iam_database_authentication_enabled   = false
  performance_insights_retention_period = local.small ? null : 7
}

# --------------------------------------------------------------- queues
resource "aws_sqs_queue" "dlq" {
  name                      = "${var.name}-dlq"
  kms_master_key_id         = aws_kms_key.cell.arn
  message_retention_seconds = 1209600
}

resource "aws_sqs_queue" "topic" {
  for_each                          = toset(local.topics)
  name                              = "${var.name}-${each.key}"
  kms_master_key_id                 = aws_kms_key.cell.arn
  kms_data_key_reuse_period_seconds = 300
  visibility_timeout_seconds        = 120
  redrive_policy                    = jsonencode({ deadLetterTargetArn = aws_sqs_queue.dlq.arn, maxReceiveCount = 5 })
}

# ---------------------------------------------------------- audit archive
resource "aws_s3_bucket" "audit" {
  bucket_prefix       = "${var.name}-audit-"
  object_lock_enabled = true
  lifecycle { prevent_destroy = true }
}

resource "aws_s3_bucket_versioning" "audit" {
  bucket = aws_s3_bucket.audit.id
  versioning_configuration { status = "Enabled" }
}

resource "aws_s3_bucket_object_lock_configuration" "audit" {
  bucket = aws_s3_bucket.audit.id
  rule {
    default_retention {
      mode = "GOVERNANCE"
      days = 365
    }
  }
  depends_on = [aws_s3_bucket_versioning.audit]
}

resource "aws_s3_bucket_ownership_controls" "audit" {
  bucket = aws_s3_bucket.audit.id
  rule { object_ownership = "BucketOwnerEnforced" }
}

resource "aws_s3_bucket_public_access_block" "audit" {
  bucket                  = aws_s3_bucket.audit.id
  block_public_acls       = true
  block_public_policy     = true
  ignore_public_acls      = true
  restrict_public_buckets = true
}

resource "aws_s3_bucket_server_side_encryption_configuration" "audit" {
  bucket = aws_s3_bucket.audit.id
  rule {
    apply_server_side_encryption_by_default {
      sse_algorithm     = "aws:kms"
      kms_master_key_id = aws_kms_key.cell.arn
    }
    bucket_key_enabled = true
  }
}

resource "aws_s3_bucket_policy" "audit" {
  bucket = aws_s3_bucket.audit.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid       = "DenyInsecureTransport"
      Effect    = "Deny"
      Principal = "*"
      Action    = "s3:*"
      Resource  = [aws_s3_bucket.audit.arn, "${aws_s3_bucket.audit.arn}/*"]
      Condition = { Bool = { "aws:SecureTransport" = "false" } }
    }]
  })
  depends_on = [aws_s3_bucket_public_access_block.audit]
}
