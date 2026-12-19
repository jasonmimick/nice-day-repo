// SPDX-License-Identifier: Apache-2.0

// Package aws implements cloud.Provider: S3 (+ STS AssumeRole with external id), Secrets Manager, KMS GenerateDataKey/Decrypt, SQS. Uses aws-sdk-go-v2.
//
// Owner: builder B. Must pass the shared conformance tests in
// internal/cloud (to be added by B as cloud_conformance_test.go helpers).
package aws
