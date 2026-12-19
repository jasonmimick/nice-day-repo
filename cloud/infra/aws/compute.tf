locals {
  arn_prefix = "arn:${data.aws_partition.current.partition}"
  acct       = data.aws_caller_identity.current.account_id
  region     = data.aws_region.current.name
  queue_arns = "${local.arn_prefix}:sqs:${local.region}:${local.acct}:${var.name}-*"
  secret_via = { StringEquals = { "kms:ViaService" = "secretsmanager.${local.region}.amazonaws.com" } }

  ecs_trust = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "ecs-tasks.amazonaws.com" }
      Action    = "sts:AssumeRole"
      Condition = { StringEquals = { "aws:SourceAccount" = local.acct } }
    }]
  })

  # One least-privilege policy per role (docs/ARCHITECTURE.md, IAM).
  role_policies = {
    api = jsonencode([
      { Effect = "Allow", Action = "secretsmanager:GetSecretValue", Resource = [aws_secretsmanager_secret.db_url["api"].arn, aws_secretsmanager_secret.setup_token.arn, aws_secretsmanager_secret.path_key.arn] },
      { Effect = "Allow", Action = ["kms:GenerateDataKey", "kms:Decrypt"], Resource = aws_kms_key.cell.arn },
      { Effect = "Allow", Action = ["sqs:GetQueueUrl", "sqs:SendMessage"], Resource = local.queue_arns },
    ])
    ingest = jsonencode([
      { Effect = "Allow", Action = "secretsmanager:GetSecretValue", Resource = [aws_secretsmanager_secret.db_url["api"].arn, aws_secretsmanager_secret.path_key.arn] },
      { Effect = "Allow", Action = "kms:Decrypt", Resource = aws_kms_key.cell.arn, Condition = local.secret_via },
    ])
    worker = jsonencode([
      { Effect = "Allow", Action = "secretsmanager:GetSecretValue", Resource = aws_secretsmanager_secret.db_url["worker"].arn },
      { Effect = "Allow", Action = ["kms:GenerateDataKey", "kms:Decrypt"], Resource = aws_kms_key.cell.arn },
      { Effect = "Allow", Action = ["s3:PutObject", "s3:PutObjectRetention", "s3:GetObject"], Resource = "${aws_s3_bucket.audit.arn}/*" },
      { Effect = "Allow", Action = "s3:ListBucket", Resource = aws_s3_bucket.audit.arn },
      { Effect = "Allow", Action = ["sqs:GetQueueUrl", "sqs:SendMessage", "sqs:ReceiveMessage", "sqs:DeleteMessage", "sqs:ChangeMessageVisibility"], Resource = local.queue_arns },
      { Sid = "CustomerExportRoles", Effect = "Allow", Action = "sts:AssumeRole", Resource = "${local.arn_prefix}:iam::*:role/*" },
      { Sid = "NeverOwnAccountRoles", Effect = "Deny", Action = "sts:AssumeRole", Resource = "${local.arn_prefix}:iam::${local.acct}:role/*" },
    ])
    migrate = jsonencode([
      { Effect = "Allow", Action = "secretsmanager:GetSecretValue", Resource = [for k, s in aws_secretsmanager_secret.db_url : s.arn] },
      { Effect = "Allow", Action = "kms:Decrypt", Resource = aws_kms_key.cell.arn, Condition = local.secret_via },
    ])
    retention = jsonencode([
      { Effect = "Allow", Action = "secretsmanager:GetSecretValue", Resource = aws_secretsmanager_secret.db_url["retention"].arn },
      { Effect = "Allow", Action = "kms:Decrypt", Resource = aws_kms_key.cell.arn, Condition = local.secret_via },
    ])
  }

  base_env = [
    { name = "NICEDAY_CLOUD", value = "aws" },
    { name = "NICEDAY_CELL", value = "self" },
    { name = "AWS_REGION", value = local.region },
  ]
  role_env = {
    api = [
      { name = "NICEDAY_ADDR", value = ":8080" },
      { name = "NICEDAY_DB_SECRET", value = aws_secretsmanager_secret.db_url["api"].arn },
      { name = "NICEDAY_SETUP_TOKEN_SECRET", value = aws_secretsmanager_secret.setup_token.arn },
      { name = "NICEDAY_PATH_KEY_SECRET", value = aws_secretsmanager_secret.path_key.arn },
      { name = "NICEDAY_KMS_KEY", value = aws_kms_key.cell.arn },
      { name = "NICEDAY_QUEUE_PREFIX", value = "${var.name}-" },
      { name = "NICEDAY_ADMIN_EMAIL", value = var.admin_email },
      { name = "NICEDAY_CLIENT_IP_HEADER", value = local.ip_header },
      { name = "NICEDAY_PUBLIC_URL", value = local.public_url },
      { name = "NICEDAY_INGEST_URL", value = local.ingest_url },
    ]
    ingest = [
      { name = "NICEDAY_ADDR", value = ":8080" },
      { name = "NICEDAY_DB_SECRET", value = aws_secretsmanager_secret.db_url["api"].arn },
      { name = "NICEDAY_PATH_KEY_SECRET", value = aws_secretsmanager_secret.path_key.arn },
      { name = "NICEDAY_CLIENT_IP_HEADER", value = local.ip_header },
    ]
    worker = [
      { name = "NICEDAY_DB_SECRET", value = aws_secretsmanager_secret.db_url["worker"].arn },
      { name = "NICEDAY_KMS_KEY", value = aws_kms_key.cell.arn },
      { name = "NICEDAY_AUDIT_BUCKET", value = aws_s3_bucket.audit.id },
      { name = "NICEDAY_QUEUE_PREFIX", value = "${var.name}-" },
    ]
    migrate = [
      { name = "NICEDAY_DB_SECRET", value = aws_secretsmanager_secret.db_url["owner"].arn },
      { name = "NICEDAY_API_DB_SECRET", value = aws_secretsmanager_secret.db_url["api"].arn },
      { name = "NICEDAY_WORKER_DB_SECRET", value = aws_secretsmanager_secret.db_url["worker"].arn },
      { name = "NICEDAY_RETENTION_DB_SECRET", value = aws_secretsmanager_secret.db_url["retention"].arn },
    ]
    retention = [
      { name = "NICEDAY_DB_SECRET", value = aws_secretsmanager_secret.db_url["retention"].arn },
    ]
  }
  role_cmd    = { api = ["api"], ingest = ["ingest"], worker = ["worker"], migrate = ["migrate", "up"], retention = ["retention"] }
  role_cpu    = { api = local.s.cpu, ingest = local.s.cpu, worker = local.s.cpu, migrate = 256, retention = 256 }
  role_memory = { api = local.s.memory, ingest = local.s.memory, worker = local.s.memory, migrate = 512, retention = 512 }
}

resource "aws_iam_role" "execution" {
  name_prefix        = "${var.name}-exec-"
  description        = "ECS agent: write logs only"
  assume_role_policy = local.ecs_trust
}

resource "aws_iam_role_policy" "execution" {
  role = aws_iam_role.execution.id
  policy = jsonencode({
    Version   = "2012-10-17"
    Statement = [{ Effect = "Allow", Action = ["logs:CreateLogStream", "logs:PutLogEvents"], Resource = "${aws_cloudwatch_log_group.app.arn}:*" }]
  })
}

resource "aws_iam_role" "task" {
  for_each           = local.role_policies
  name_prefix        = "${var.name}-${each.key}-"
  description        = "cloud ${each.key}"
  assume_role_policy = local.ecs_trust
}

resource "aws_iam_role_policy" "task" {
  for_each = local.role_policies
  role     = aws_iam_role.task[each.key].id
  policy   = "{\"Version\":\"2012-10-17\",\"Statement\":${each.value}}"
}

resource "aws_cloudwatch_log_group" "app" {
  name              = "/niceday/${var.name}/app"
  retention_in_days = 30
  kms_key_id        = aws_kms_key.cell.arn
}

resource "aws_ecs_cluster" "this" {
  name = var.name
  setting {
    name  = "containerInsights"
    value = local.small ? "disabled" : "enabled"
  }
}

resource "aws_ecs_task_definition" "role" {
  for_each                 = local.role_policies
  family                   = "${var.name}-${each.key}"
  requires_compatibilities = ["FARGATE"]
  network_mode             = "awsvpc"
  cpu                      = local.role_cpu[each.key]
  memory                   = local.role_memory[each.key]
  execution_role_arn       = aws_iam_role.execution.arn
  task_role_arn            = aws_iam_role.task[each.key].arn
  runtime_platform {
    cpu_architecture        = "ARM64"
    operating_system_family = "LINUX"
  }
  container_definitions = jsonencode([{
    name                   = "app"
    image                  = local.image
    command                = local.role_cmd[each.key]
    essential              = true
    readonlyRootFilesystem = true
    linuxParameters        = { capabilities = { drop = ["ALL"] }, initProcessEnabled = true }
    portMappings           = contains(["api", "ingest"], each.key) ? [{ containerPort = 8080, protocol = "tcp" }] : []
    environment            = concat(local.base_env, local.role_env[each.key])
    logConfiguration = {
      logDriver = "awslogs"
      options = {
        awslogs-group         = aws_cloudwatch_log_group.app.name
        awslogs-region        = local.region
        awslogs-stream-prefix = each.key
      }
    }
  }])
}

# `cloud migrate up` as a one-off task before services start, re-run when the
# image or migrate task changes. Needs the AWS CLI v2 where Terraform runs.
resource "terraform_data" "migrate" {
  triggers_replace = [aws_ecs_task_definition.role["migrate"].arn, aws_db_instance.this.id]
  provisioner "local-exec" {
    interpreter = ["/bin/sh", "-c"]
    command     = <<-SH
      set -eu
      net='awsvpcConfiguration={subnets=[${join(",", local.task_subnets)}],securityGroups=[${aws_security_group.app.id}],assignPublicIp=${local.task_public_ip ? "ENABLED" : "DISABLED"}}'
      arn=$(aws ecs run-task --region ${local.region} --cluster ${aws_ecs_cluster.this.name} --launch-type FARGATE \
        --task-definition ${aws_ecs_task_definition.role["migrate"].arn} --network-configuration "$net" \
        --query 'tasks[0].taskArn' --output text)
      aws ecs wait tasks-stopped --region ${local.region} --cluster ${aws_ecs_cluster.this.name} --tasks "$arn"
      code=$(aws ecs describe-tasks --region ${local.region} --cluster ${aws_ecs_cluster.this.name} --tasks "$arn" \
        --query 'tasks[0].containers[0].exitCode' --output text)
      [ "$code" = 0 ] || { echo "cloud migrate up exited $code; see log group ${aws_cloudwatch_log_group.app.name}, prefix migrate" >&2; exit 1; }
    SH
  }
  depends_on = [aws_secretsmanager_secret_version.db_url, aws_iam_role_policy.task, aws_iam_role_policy.execution]
}

resource "aws_ecs_service" "role" {
  for_each                          = { api = local.s.api, ingest = local.s.ingest, worker = local.s.worker }
  name                              = each.key
  cluster                           = aws_ecs_cluster.this.id
  launch_type                       = "FARGATE"
  task_definition                   = aws_ecs_task_definition.role[each.key].arn
  desired_count                     = each.value
  health_check_grace_period_seconds = contains(["api", "ingest"], each.key) ? 60 : null
  deployment_circuit_breaker {
    enable   = true
    rollback = true
  }
  network_configuration {
    subnets          = local.task_subnets
    security_groups  = [aws_security_group.app.id]
    assign_public_ip = local.task_public_ip
  }
  dynamic "load_balancer" {
    for_each = contains(["api", "ingest"], each.key) ? [each.key] : []
    content {
      container_name   = "app"
      container_port   = 8080
      target_group_arn = aws_lb_target_group.role[load_balancer.value].arn
    }
  }
  depends_on = [terraform_data.migrate]
}

resource "aws_iam_role" "scheduler" {
  name_prefix = "${var.name}-sched-"
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "scheduler.amazonaws.com" }
      Action    = "sts:AssumeRole"
      Condition = { StringEquals = { "aws:SourceAccount" = local.acct } }
    }]
  })
}

resource "aws_iam_role_policy" "scheduler" {
  role = aws_iam_role.scheduler.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      { Effect = "Allow", Action = "ecs:RunTask", Resource = "${local.arn_prefix}:ecs:${local.region}:${local.acct}:task-definition/${var.name}-retention:*", Condition = { ArnEquals = { "ecs:cluster" = aws_ecs_cluster.this.arn } } },
      { Effect = "Allow", Action = "iam:PassRole", Resource = [aws_iam_role.execution.arn, aws_iam_role.task["retention"].arn], Condition = { StringEquals = { "iam:PassedToService" = "ecs-tasks.amazonaws.com" } } },
    ]
  })
}

resource "aws_scheduler_schedule" "retention" {
  name_prefix         = "${var.name}-retention-"
  description         = "Nice Day Cloud daily audit retention"
  schedule_expression = "cron(17 3 * * ? *)"
  flexible_time_window {
    mode                      = "FLEXIBLE"
    maximum_window_in_minutes = 30
  }
  target {
    arn      = aws_ecs_cluster.this.arn
    role_arn = aws_iam_role.scheduler.arn
    ecs_parameters {
      task_definition_arn = aws_ecs_task_definition.role["retention"].arn
      launch_type         = "FARGATE"
      network_configuration {
        subnets          = local.task_subnets
        security_groups  = [aws_security_group.app.id]
        assign_public_ip = local.task_public_ip
      }
    }
  }
  depends_on = [terraform_data.migrate]
}
