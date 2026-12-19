// SPDX-License-Identifier: Apache-2.0

// Package cloud is the boundary between the control plane and a hyperscaler.
// Only the subpackages aws, gcp, azure and local may import cloud SDKs (D-11).
//
// Frozen contract. Interfaces: architect. Implementations: builder B.
package cloud

import (
	"context"
	"io"
	"time"
)

// PutOptions control an object write.
type PutOptions struct {
	ContentType string
	// RetainUntil sets WORM retention (S3 Object Lock, GCS retention, Azure
	// immutability) when the bucket supports it. Zero means none.
	RetainUntil time.Time
	// AssumeRole is an optional customer-side identity to write as: an AWS role
	// ARN, a GCP service account, or an Azure client id. ExternalID is required
	// with an AWS role.
	AssumeRole string
	ExternalID string
}

// ObjectStore writes audit exports to our archive or a customer's bucket.
type ObjectStore interface {
	Put(ctx context.Context, bucket, key string, body io.Reader, o PutOptions) error
	Get(ctx context.Context, bucket, key string) (io.ReadCloser, error)
	List(ctx context.Context, bucket, prefix string) ([]string, error)
}

// Secrets reads named secrets (DB credentials, Stripe keys, setup token).
// Implementations may cache for at most 5 minutes so rotation takes effect.
type Secrets interface {
	Get(ctx context.Context, name string) ([]byte, error)
}

// KMS encrypts small values (SSO client secrets, webhook secrets) with envelope
// encryption under the cell key. aad binds ciphertext to its tenant and row, e.g.
// "sso_connections:<org id>:<id>", so it cannot be moved to another row or tenant.
type KMS interface {
	Encrypt(ctx context.Context, plaintext, aad []byte) ([]byte, error)
	Decrypt(ctx context.Context, ciphertext, aad []byte) ([]byte, error)
}

// Message is one queue message.
type Message struct {
	ID      string
	Body    []byte
	Receipt string // pass to Ack
}

// Queue carries outbox events to workers. Delivery is at least once; consumers
// are idempotent.
type Queue interface {
	Send(ctx context.Context, topic string, body []byte) error
	Receive(ctx context.Context, topic string, max int) ([]Message, error)
	Ack(ctx context.Context, topic string, m Message) error
}

// Provider bundles one cloud's implementations. Chosen by NICEDAY_CLOUD.
type Provider struct {
	Name    string // aws, gcp, azure, local
	Objects ObjectStore
	Secrets Secrets
	KMS     KMS
	Queue   Queue
}
