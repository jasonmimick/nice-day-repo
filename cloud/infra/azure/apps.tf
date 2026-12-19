resource "azurerm_container_app_environment" "this" {
  name                       = "${var.name}-env"
  location                   = var.location
  resource_group_name        = azurerm_resource_group.this.name
  log_analytics_workspace_id = azurerm_log_analytics_workspace.this.id
  infrastructure_subnet_id   = azurerm_subnet.apps.id
  zone_redundancy_enabled    = var.size != "small"
  workload_profile {
    name                  = "Consumption"
    workload_profile_type = "Consumption"
  }
}

locals {
  domain     = azurerm_container_app_environment.this.default_domain
  public_url = "https://${var.name}-api.${local.domain}"
  ingest_url = "https://${var.name}-ingest.${local.domain}"
  kms_key    = azurerm_key_vault_key.cell.versionless_id
  sb_ns      = "${azurerm_servicebus_namespace.this.name}.servicebus.windows.net"
  base_env = {
    NICEDAY_CLOUD               = "azure"
    NICEDAY_CELL                = "self"
    NICEDAY_ADDR                = ":8080"
    NICEDAY_AZURE_KEY_VAULT_URL = azurerm_key_vault.this.vault_uri
  }
  role_env = {
    api = {
      NICEDAY_DB_SECRET                  = azurerm_key_vault_secret.db["api"].name
      NICEDAY_SETUP_TOKEN_SECRET         = azurerm_key_vault_secret.setup.name
      NICEDAY_PATH_KEY_SECRET            = azurerm_key_vault_secret.path_key.name
      NICEDAY_KMS_KEY                    = local.kms_key
      NICEDAY_AZURE_SERVICEBUS_NAMESPACE = local.sb_ns
      NICEDAY_QUEUE_PREFIX               = "${var.name}-"
      NICEDAY_ADMIN_EMAIL                = var.admin_email
      NICEDAY_PUBLIC_URL                 = local.public_url
      NICEDAY_INGEST_URL                 = local.ingest_url
      NICEDAY_CLIENT_IP_HEADER           = "X-Forwarded-For"
    }
    ingest = {
      NICEDAY_DB_SECRET        = azurerm_key_vault_secret.db["api"].name
      NICEDAY_PATH_KEY_SECRET  = azurerm_key_vault_secret.path_key.name
      NICEDAY_CLIENT_IP_HEADER = "X-Forwarded-For"
    }
    worker = {
      NICEDAY_DB_SECRET                  = azurerm_key_vault_secret.db["worker"].name
      NICEDAY_KMS_KEY                    = local.kms_key
      NICEDAY_AZURE_STORAGE_ACCOUNT      = azurerm_storage_account.audit.name
      NICEDAY_AUDIT_BUCKET               = azurerm_storage_container.audit.name
      NICEDAY_AZURE_SERVICEBUS_NAMESPACE = local.sb_ns
      NICEDAY_QUEUE_PREFIX               = "${var.name}-"
    }
    migrate = {
      NICEDAY_DB_SECRET           = azurerm_key_vault_secret.db["owner"].name
      NICEDAY_API_DB_SECRET       = azurerm_key_vault_secret.db["api"].name
      NICEDAY_WORKER_DB_SECRET    = azurerm_key_vault_secret.db["worker"].name
      NICEDAY_RETENTION_DB_SECRET = azurerm_key_vault_secret.db["retention"].name
    }
    retention = {
      NICEDAY_DB_SECRET = azurerm_key_vault_secret.db["retention"].name
    }
  }
}

resource "azurerm_container_app_job" "job" {
  for_each                     = { migrate = ["migrate", "up"], retention = ["retention"] }
  name                         = "${var.name}-${each.key}"
  location                     = var.location
  resource_group_name          = azurerm_resource_group.this.name
  container_app_environment_id = azurerm_container_app_environment.this.id
  workload_profile_name        = "Consumption"
  replica_timeout_in_seconds   = 900
  replica_retry_limit          = 1
  identity {
    type         = "UserAssigned"
    identity_ids = [azurerm_user_assigned_identity.role[each.key].id]
  }
  dynamic "manual_trigger_config" {
    for_each = each.key == "migrate" ? [1] : []
    content {
      parallelism              = 1
      replica_completion_count = 1
    }
  }
  dynamic "schedule_trigger_config" {
    for_each = each.key == "retention" ? [1] : []
    content {
      cron_expression          = "17 3 * * *"
      parallelism              = 1
      replica_completion_count = 1
    }
  }
  template {
    container {
      name   = "app"
      image  = local.image
      args   = each.value
      cpu    = 0.25
      memory = "0.5Gi"
      dynamic "env" {
        for_each = merge(local.base_env, local.role_env[each.key], { AZURE_CLIENT_ID = azurerm_user_assigned_identity.role[each.key].client_id })
        content {
          name  = env.key
          value = env.value
        }
      }
    }
  }
  depends_on = [azurerm_role_assignment.secret, azurerm_postgresql_flexible_server_database.niceday]
}

# Run `cloud migrate up` and wait, whenever the image or job changes.
resource "terraform_data" "migrate" {
  triggers_replace = [local.image, azurerm_container_app_job.job["migrate"].id, azurerm_key_vault_secret.db["owner"].version]
  provisioner "local-exec" {
    interpreter = ["/bin/sh", "-c"]
    command     = <<-SH
      set -eu
      job=${azurerm_container_app_job.job["migrate"].name}
      rg=${azurerm_resource_group.this.name}
      exe=$(az containerapp job start -n "$job" -g "$rg" --query name -o tsv)
      i=0
      while [ $i -lt 90 ]; do
        st=$(az containerapp job execution show -n "$job" -g "$rg" --job-execution-name "$exe" --query properties.status -o tsv)
        case "$st" in
          Succeeded) exit 0 ;;
          Failed|Stopped|Degraded) echo "cloud migrate up: $st (see Log Analytics)" >&2; exit 1 ;;
        esac
        i=$((i + 1)); sleep 10
      done
      echo "cloud migrate up did not finish in 15 minutes" >&2; exit 1
    SH
  }
}

resource "azurerm_container_app" "role" {
  for_each                     = toset(["api", "ingest", "worker"])
  name                         = "${var.name}-${each.key}"
  resource_group_name          = azurerm_resource_group.this.name
  container_app_environment_id = azurerm_container_app_environment.this.id
  workload_profile_name        = "Consumption"
  revision_mode                = "Single"
  identity {
    type         = "UserAssigned"
    identity_ids = [azurerm_user_assigned_identity.role[each.key].id]
  }
  dynamic "ingress" {
    for_each = each.key == "worker" ? [] : [1]
    content {
      external_enabled           = true
      target_port                = 8080
      transport                  = "http"
      allow_insecure_connections = false
      traffic_weight {
        latest_revision = true
        percentage      = 100
      }
    }
  }
  template {
    min_replicas = each.key == "worker" ? 1 : local.s.min_web
    max_replicas = each.key == "worker" ? 1 : local.s.max_web
    container {
      name   = "app"
      image  = local.image
      args   = [each.key]
      cpu    = local.s.cpu
      memory = local.s.memory
      dynamic "env" {
        for_each = merge(local.base_env, local.role_env[each.key], { AZURE_CLIENT_ID = azurerm_user_assigned_identity.role[each.key].client_id })
        content {
          name  = env.key
          value = env.value
        }
      }
      startup_probe {
        transport               = "HTTP"
        path                    = "/healthz"
        port                    = 8080
        interval_seconds        = 5
        failure_count_threshold = 24
      }
      liveness_probe {
        transport        = "HTTP"
        path             = "/healthz"
        port             = 8080
        interval_seconds = 30
      }
    }
  }
  depends_on = [terraform_data.migrate, azurerm_role_assignment.secret, azurerm_role_assignment.key, azurerm_role_assignment.sb, azurerm_role_assignment.audit_worker]
}
