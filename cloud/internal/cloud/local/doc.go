// SPDX-License-Identifier: Apache-2.0

// Package local implements cloud.Provider without a cloud, for docker compose,
// tests and self-hosted installs on one machine. No SDKs.
//
//   - ObjectStore: a directory tree, one subdirectory per bucket
//     (NICEDAY_LOCAL_DIR/objects, default /var/lib/niceday/objects). Objects put
//     with RetainUntil are write-once until that time (best effort: anyone with
//     filesystem access can still delete them; use a cloud bucket for WORM).
//   - Secrets: a file named after the secret in NICEDAY_SECRETS_DIR (default
//     /run/secrets, where compose mounts secrets), else the environment variable
//     NICEDAY_SECRET_<NAME> (upper case, every non-alphanumeric byte as '_').
//   - KMS: envelope encryption (internal/envelope) with data keys wrapped by a
//     256-bit key in the file NICEDAY_KMS_KEY (default
//     NICEDAY_LOCAL_DIR/kms.key), created with mode 0600 on first start.
//   - Queue: in memory, at-least-once with a visibility timeout. Messages are lost
//     on restart; the durable record is the Postgres outbox, which re-sends.
//
// Owner: builder B. Passes internal/cloud/cloudtest.
package local
