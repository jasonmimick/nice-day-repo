// SPDX-License-Identifier: Apache-2.0

// Package local implements cloud.Provider: filesystem object store, env/file secrets, AES-GCM with a dev key, Postgres-table queue. For docker compose, tests and self-hosted installs without a cloud. No SDKs.
//
// Owner: builder B. Must pass the shared conformance tests in
// internal/cloud (to be added by B as cloud_conformance_test.go helpers).
package local
