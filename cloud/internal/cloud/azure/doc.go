// SPDX-License-Identifier: Apache-2.0

// Package azure implements cloud.Provider on Azure with the REST APIs and the
// standard library (no SDK; azure-sdk-for-go needs golang.org/x modules and a
// large tree for four small calls):
//
//   - ObjectStore: Blob Storage. bucket is a container in
//     NICEDAY_AZURE_STORAGE_ACCOUNT, or "account/container" for a customer's
//     account. PutOptions.RetainUntil sets a Locked version-level immutability
//     policy (the container needs version-level immutability).
//     PutOptions.AssumeRole is the client id of a user-assigned managed
//     identity the customer granted "Storage Blob Data Contributor".
//   - Secrets: Key Vault secrets in NICEDAY_AZURE_KEY_VAULT_URL, cached for at
//     most 5 minutes. Key Vault secret names allow only letters, digits, '-'.
//   - KMS: envelope encryption (internal/envelope); data keys wrapped with
//     RSA-OAEP-256 by the Key Vault key NICEDAY_KMS_KEY
//     (https://<vault>.vault.azure.net/keys/<name>). Unwrap only ever calls
//     that vault and key, whatever the ciphertext says.
//   - Queue: Service Bus queues named NICEDAY_QUEUE_PREFIX+topic in
//     NICEDAY_AZURE_SERVICEBUS_NAMESPACE (<ns>.servicebus.windows.net),
//     peek-lock receive, delete on Ack.
//
// Credentials: managed identity (Container Apps IDENTITY_ENDPOINT, else IMDS),
// user-assigned when AZURE_CLIENT_ID is set.
//
// Owner: builder B. Passes internal/cloud/cloudtest against an httptest fake
// of the Azure APIs (azure_test.go).
package azure
