// SPDX-License-Identifier: Apache-2.0

// Package audit appends to the per-org hash-chained audit log, verifies it, and
// exports it (object storage, SIEM webhook). Owner: builder A.
//
// Append runs inside the caller's tenant transaction so the change and its audit
// row commit together (I7). It locks audit_heads FOR UPDATE, computes
// hash = SHA-256(prev_hash || canonical JSON of the event), inserts the row, and
// writes an outbox row for exporters.
package audit

import (
	"context"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/store"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

// Actor types.
const (
	ActorUser   = "user"
	ActorAPIKey = "api_key"
	ActorNode   = "node"
	ActorSCIM   = "scim"
	ActorSystem = "system"
	ActorStaff  = "staff"
)

// Event is one audit entry. Data must never contain secrets.
type Event struct {
	Actor      Actor
	Action     string // e.g. policy.update, node.enroll, node.tow, sso.update
	TargetType string
	TargetID   string
	Fleet      tenant.FleetID
	Data       map[string]any
	IP         string
	UserAgent  string
}

type Actor struct {
	Type  string
	ID    string
	Label string
}

// Appender writes events.
type Appender interface {
	Append(ctx context.Context, tx store.Tx, e Event) (seq int64, err error)
}

// VerifyResult is the outcome of recomputing a range of the chain.
type VerifyResult struct {
	OK          bool
	From, To    int64
	HeadHash    [32]byte
	FirstBadSeq int64
}

// Verifier recomputes the chain for the org in ctx.
type Verifier interface {
	Verify(ctx context.Context, from, to int64) (VerifyResult, error)
}

// Sink delivers a batch of events to one destination (s3, gcs, azblob, webhook).
type Sink interface {
	Deliver(ctx context.Context, org tenant.OrgID, batch []Stored) error
}

// Stored is an event as written, with its chain fields.
type Stored struct {
	Event
	Seq      int64
	ID       string
	Time     time.Time
	PrevHash [32]byte
	Hash     [32]byte
}
