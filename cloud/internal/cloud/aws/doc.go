// SPDX-License-Identifier: Apache-2.0

// Package aws implements cloud.Provider with aws-sdk-go-v2:
//
//   - ObjectStore: S3. PutOptions.RetainUntil sets Object Lock COMPLIANCE
//     retention. PutOptions.AssumeRole writes as a customer role through STS
//     AssumeRole and requires PutOptions.ExternalID.
//   - Secrets: Secrets Manager (SecretString, else SecretBinary), cached for
//     at most 5 minutes so rotation takes effect.
//   - KMS: envelope encryption (internal/envelope) with data keys from
//     GenerateDataKey under NICEDAY_KMS_KEY. The encryption context carries
//     the SHA-256 of aad, so a wrapped key only unwraps for the same aad, and
//     CloudTrail never sees the aad itself.
//   - Queue: SQS. Topic t is the queue named NICEDAY_QUEUE_PREFIX + t. Bodies
//     are base64 so any bytes survive SQS's text-only message bodies.
//
// Credentials come from the default chain (ECS task role in production).
//
// Owner: builder B. Passes internal/cloud/cloudtest against fakes of the AWS
// APIs (aws_test.go).
package aws
