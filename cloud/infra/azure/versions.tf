# Nice Day Cloud on Azure (Terraform / OpenTofu): Container Apps, PostgreSQL
# Flexible Server 16 (private), Key Vault, Service Bus, Blob with version-level
# immutability. Same shape as deploy/azure/main.bicep. Configure your own
# backend (azurerm state): state holds the generated database passwords.
# Running it needs the az CLI (to run the migrate job).
terraform {
  required_version = ">= 1.6"
  required_providers {
    azurerm = { source = "hashicorp/azurerm", version = ">= 4.10, < 5.0" }
    random  = { source = "hashicorp/random", version = "~> 3.6" }
  }
}

provider "azurerm" {
  features {
    key_vault {
      purge_soft_delete_on_destroy = false
    }
  }
  # The audit storage account disables shared keys; manage it with Entra ID.
  storage_use_azuread = true
}
