output "console_url" {
  description = "Open console_url/setup and paste the setup token."
  value       = local.public_url
}

output "ingest_url" {
  description = "Nodes use this as --server."
  value       = local.ingest_url
}

output "setup_token_command" {
  description = "Prints the first-run setup token."
  value       = "az keyvault secret show --vault-name ${azurerm_key_vault.this.name} --name setup-token --query value -o tsv"
}

output "audit_storage_account" {
  description = "Audit archive storage account (prevent_destroy)."
  value       = azurerm_storage_account.audit.name
}
