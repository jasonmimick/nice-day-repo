// SPDX-License-Identifier: Apache-2.0

// Package gcp implements cloud.Provider on Google Cloud with the REST APIs
// and the standard library (no SDK: cloud.google.com/go pulls in gRPC and
// dozens of modules for four small calls):
//
//   - ObjectStore: Cloud Storage JSON API. PutOptions.RetainUntil sets object
//     retention in Locked mode (the bucket needs object retention enabled).
//     PutOptions.AssumeRole is a service account email to impersonate
//     (IAM Credentials generateAccessToken); the customer grants our service
//     account roles/iam.serviceAccountTokenCreator on it.
//   - Secrets: Secret Manager, latest version, cached for at most 5 minutes.
//     A bare name is looked up in NICEDAY_GCP_PROJECT.
//   - KMS: envelope encryption (internal/envelope); data keys wrapped by Cloud
//     KMS encrypt/decrypt under NICEDAY_KMS_KEY with additional authenticated
//     data = SHA-256(aad).
//   - Queue: Pub/Sub. Topic t publishes to topic NICEDAY_QUEUE_PREFIX+t and
//     receives from the subscription with the same name (synchronous pull).
//
// Credentials: the metadata server (Cloud Run, GCE, GKE workload identity).
//
// Owner: builder B. Passes internal/cloud/cloudtest against an httptest fake
// of the Google APIs (gcp_test.go).
package gcp
