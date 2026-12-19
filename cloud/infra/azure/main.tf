locals {
  sizes = {
    small  = { pg_sku = "B_Standard_B1ms", ha = false, storage_mb = 32768, cpu = 0.25, memory = "0.5Gi", min_web = 0, max_web = 3, backups = 7 }
    medium = { pg_sku = "GP_Standard_D2ds_v5", ha = true, storage_mb = 65536, cpu = 0.5, memory = "1Gi", min_web = 1, max_web = 10, backups = 14 }
    large  = { pg_sku = "GP_Standard_D4ds_v5", ha = true, storage_mb = 131072, cpu = 1.0, memory = "2Gi", min_web = 2, max_web = 20, backups = 35 }
  }
  s      = local.sizes[var.size]
  suffix = substr(sha1("${data.azurerm_client_config.me.subscription_id}/${var.resource_group_name}/${var.name}"), 0, 8)
  image  = "${var.image_repository}:${var.image_tag}"
  roles  = toset(["api", "ingest", "worker", "migrate", "retention"])
  topics = toset(["audit-export", "siem", "billing", "email"])
  logins = {
    owner     = "niceday_owner"
    api       = "niceday_api_login"
    worker    = "niceday_worker_login"
    retention = "niceday_retention_login"
  }
}

data "azurerm_client_config" "me" {}

resource "azurerm_resource_group" "this" {
  name     = var.resource_group_name
  location = var.location
}

resource "azurerm_log_analytics_workspace" "this" {
  name                = "${var.name}-logs-${local.suffix}"
  location            = var.location
  resource_group_name = azurerm_resource_group.this.name
  sku                 = "PerGB2018"
  retention_in_days   = 30
}

resource "azurerm_user_assigned_identity" "role" {
  for_each            = local.roles
  name                = "${var.name}-${each.key}"
  location            = var.location
  resource_group_name = azurerm_resource_group.this.name
}

# --------------------------------------------------------------- network
resource "azurerm_virtual_network" "this" {
  name                = "${var.name}-vnet"
  location            = var.location
  resource_group_name = azurerm_resource_group.this.name
  address_space       = ["10.41.0.0/16"]
}

resource "azurerm_subnet" "apps" {
  name                 = "apps"
  resource_group_name  = azurerm_resource_group.this.name
  virtual_network_name = azurerm_virtual_network.this.name
  address_prefixes     = ["10.41.0.0/23"]
  delegation {
    name = "apps"
    service_delegation {
      name    = "Microsoft.App/environments"
      actions = ["Microsoft.Network/virtualNetworks/subnets/join/action"]
    }
  }
}

resource "azurerm_subnet" "db" {
  name                 = "db"
  resource_group_name  = azurerm_resource_group.this.name
  virtual_network_name = azurerm_virtual_network.this.name
  address_prefixes     = ["10.41.4.0/24"]
  delegation {
    name = "db"
    service_delegation {
      name    = "Microsoft.DBforPostgreSQL/flexibleServers"
      actions = ["Microsoft.Network/virtualNetworks/subnets/join/action"]
    }
  }
}

resource "azurerm_private_dns_zone" "pg" {
  name                = "${var.name}-${local.suffix}.private.postgres.database.azure.com"
  resource_group_name = azurerm_resource_group.this.name
}

resource "azurerm_private_dns_zone_virtual_network_link" "pg" {
  name                  = "vnet"
  resource_group_name   = azurerm_resource_group.this.name
  private_dns_zone_name = azurerm_private_dns_zone.pg.name
  virtual_network_id    = azurerm_virtual_network.this.id
}

# -------------------------------------------------------------- database
resource "random_password" "db" {
  for_each         = local.logins
  length           = 40
  special          = true
  override_special = "-_"
  min_upper        = 2
  min_lower        = 2
  min_numeric      = 2
  min_special      = 1
}

# Private access only. The admin is in azure_pg_admin (CREATEROLE), not a superuser.
resource "azurerm_postgresql_flexible_server" "this" {
  name                          = "${var.name}-pg-${local.suffix}"
  location                      = var.location
  resource_group_name           = azurerm_resource_group.this.name
  version                       = "16"
  sku_name                      = local.s.pg_sku
  storage_mb                    = local.s.storage_mb
  auto_grow_enabled             = true
  backup_retention_days         = local.s.backups
  administrator_login           = local.logins.owner
  administrator_password        = random_password.db["owner"].result
  delegated_subnet_id           = azurerm_subnet.db.id
  private_dns_zone_id           = azurerm_private_dns_zone.pg.id
  public_network_access_enabled = false
  dynamic "high_availability" {
    for_each = local.s.ha ? [1] : []
    content { mode = "ZoneRedundant" }
  }
  lifecycle {
    prevent_destroy = true
    ignore_changes  = [zone, high_availability[0].standby_availability_zone]
  }
  depends_on = [azurerm_private_dns_zone_virtual_network_link.pg]
}

resource "azurerm_postgresql_flexible_server_database" "niceday" {
  name      = "niceday"
  server_id = azurerm_postgresql_flexible_server.this.id
}

resource "azurerm_postgresql_flexible_server_configuration" "log_connections" {
  name      = "log_connections"
  server_id = azurerm_postgresql_flexible_server.this.id
  value     = "on"
}

# ------------------------------------------------------------- Key Vault
resource "azurerm_key_vault" "this" {
  name                          = "${var.name}kv${local.suffix}"
  location                      = var.location
  resource_group_name           = azurerm_resource_group.this.name
  tenant_id                     = data.azurerm_client_config.me.tenant_id
  sku_name                      = "standard"
  enable_rbac_authorization     = true
  purge_protection_enabled      = true
  soft_delete_retention_days    = 90
  public_network_access_enabled = true
}

# Terraform itself writes the secrets and key.
resource "azurerm_role_assignment" "me_kv" {
  scope                = azurerm_key_vault.this.id
  role_definition_name = "Key Vault Administrator"
  principal_id         = data.azurerm_client_config.me.object_id
}

resource "azurerm_key_vault_key" "cell" {
  name         = "cell"
  key_vault_id = azurerm_key_vault.this.id
  key_type     = "RSA"
  key_size     = 3072
  key_opts     = ["wrapKey", "unwrapKey"]
  rotation_policy {
    expire_after         = "P2Y"
    notify_before_expiry = "P30D"
    automatic { time_after_creation = "P1Y" }
  }
  depends_on = [azurerm_role_assignment.me_kv]
}

resource "azurerm_key_vault_secret" "db" {
  for_each     = local.logins
  name         = "db-${each.key}"
  key_vault_id = azurerm_key_vault.this.id
  value        = "postgres://${each.value}:${random_password.db[each.key].result}@${azurerm_postgresql_flexible_server.this.fqdn}:5432/niceday?sslmode=verify-full"
  depends_on   = [azurerm_role_assignment.me_kv]
}

resource "random_password" "setup" {
  length  = 48
  special = false
}

resource "azurerm_key_vault_secret" "setup" {
  name         = "setup-token"
  key_vault_id = azurerm_key_vault.this.id
  value        = random_password.setup.result
  depends_on   = [azurerm_role_assignment.me_kv]
}

# Cell key for hashed report paths (NICEDAY_PATH_KEY_SECRET). Never rotate it:
# stored path hashes would change.
resource "random_password" "path_key" {
  length  = 64
  special = false
}

resource "azurerm_key_vault_secret" "path_key" {
  name         = "path-key"
  key_vault_id = azurerm_key_vault.this.id
  value        = random_password.path_key.result
  depends_on   = [azurerm_role_assignment.me_kv]
}

locals {
  secret_readers = {
    "api-db"         = { role = "api", secret = azurerm_key_vault_secret.db["api"].resource_versionless_id }
    "api-setup"      = { role = "api", secret = azurerm_key_vault_secret.setup.resource_versionless_id }
    "api-path-key"   = { role = "api", secret = azurerm_key_vault_secret.path_key.resource_versionless_id }
    "ingest-db"      = { role = "ingest", secret = azurerm_key_vault_secret.db["api"].resource_versionless_id }
    "ingest-path"    = { role = "ingest", secret = azurerm_key_vault_secret.path_key.resource_versionless_id }
    "worker-db"      = { role = "worker", secret = azurerm_key_vault_secret.db["worker"].resource_versionless_id }
    "retention-db"   = { role = "retention", secret = azurerm_key_vault_secret.db["retention"].resource_versionless_id }
    "migrate-owner"  = { role = "migrate", secret = azurerm_key_vault_secret.db["owner"].resource_versionless_id }
    "migrate-api"    = { role = "migrate", secret = azurerm_key_vault_secret.db["api"].resource_versionless_id }
    "migrate-worker" = { role = "migrate", secret = azurerm_key_vault_secret.db["worker"].resource_versionless_id }
    "migrate-retain" = { role = "migrate", secret = azurerm_key_vault_secret.db["retention"].resource_versionless_id }
  }
}

resource "azurerm_role_assignment" "secret" {
  for_each             = local.secret_readers
  scope                = each.value.secret
  role_definition_name = "Key Vault Secrets User"
  principal_id         = azurerm_user_assigned_identity.role[each.value.role].principal_id
  principal_type       = "ServicePrincipal"
}

resource "azurerm_role_assignment" "key" {
  for_each             = toset(["api", "worker"])
  scope                = azurerm_key_vault_key.cell.resource_versionless_id
  role_definition_name = "Key Vault Crypto User"
  principal_id         = azurerm_user_assigned_identity.role[each.key].principal_id
  principal_type       = "ServicePrincipal"
}

# ----------------------------------------------------------- Service Bus
resource "azurerm_servicebus_namespace" "this" {
  name                = "${var.name}-sb-${local.suffix}"
  location            = var.location
  resource_group_name = azurerm_resource_group.this.name
  sku                 = "Basic"
  local_auth_enabled  = false
  minimum_tls_version = "1.2"
}

resource "azurerm_servicebus_queue" "topic" {
  for_each                             = local.topics
  name                                 = "${var.name}-${each.key}"
  namespace_id                         = azurerm_servicebus_namespace.this.id
  lock_duration                        = "PT2M"
  max_delivery_count                   = 5
  dead_lettering_on_message_expiration = true
  default_message_ttl                  = "P14D"
}

resource "azurerm_role_assignment" "sb" {
  for_each = {
    "api-send"       = { role = "api", def = "Azure Service Bus Data Sender" }
    "worker-send"    = { role = "worker", def = "Azure Service Bus Data Sender" }
    "worker-receive" = { role = "worker", def = "Azure Service Bus Data Receiver" }
  }
  scope                = azurerm_servicebus_namespace.this.id
  role_definition_name = each.value.def
  principal_id         = azurerm_user_assigned_identity.role[each.value.role].principal_id
  principal_type       = "ServicePrincipal"
}

# ---------------------------------------------------------- audit archive
resource "azurerm_storage_account" "audit" {
  name                            = "${var.name}aud${local.suffix}"
  location                        = var.location
  resource_group_name             = azurerm_resource_group.this.name
  account_tier                    = "Standard"
  account_replication_type        = "ZRS"
  account_kind                    = "StorageV2"
  min_tls_version                 = "TLS1_2"
  https_traffic_only_enabled      = true
  allow_nested_items_to_be_public = false
  shared_access_key_enabled       = false
  default_to_oauth_authentication = true
  # Enables version-level immutability; the app sets a Locked policy per blob.
  immutability_policy {
    allow_protected_append_writes = false
    state                         = "Disabled"
    period_since_creation_in_days = 1
  }
  blob_properties {
    versioning_enabled = true
    delete_retention_policy { days = 30 }
    container_delete_retention_policy { days = 30 }
  }
  lifecycle { prevent_destroy = true }
}

resource "azurerm_role_assignment" "me_blob" {
  scope                = azurerm_storage_account.audit.id
  role_definition_name = "Storage Blob Data Contributor"
  principal_id         = data.azurerm_client_config.me.object_id
}

resource "azurerm_storage_container" "audit" {
  name                  = "audit"
  storage_account_id    = azurerm_storage_account.audit.id
  container_access_type = "private"
  depends_on            = [azurerm_role_assignment.me_blob]
}

resource "azurerm_role_assignment" "audit_worker" {
  scope                = azurerm_storage_container.audit.id
  role_definition_name = "Storage Blob Data Contributor"
  principal_id         = azurerm_user_assigned_identity.role["worker"].principal_id
  principal_type       = "ServicePrincipal"
}
