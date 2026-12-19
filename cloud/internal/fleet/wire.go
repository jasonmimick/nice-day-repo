// SPDX-License-Identifier: Apache-2.0

// Package fleet serves the OSS node protocol on the ingest host:
// GET /v1/policy, POST /v1/report, and the admin-compatible PUT /v1/policy and
// GET /v1/nodes (fleet-scoped API keys). Owner: builder A.
//
// Rules carried over from the OSS server (cmd/niceday/server.go):
//   - The node name comes from the token. A body naming another node is 403.
//   - Only "tow" and "crush" actions are accepted; anything else is 400.
//   - Bodies over MaxReportBytes are 413; items beyond MaxItems are dropped.
//   - Policy responses are policy.Policy and nothing else (invariant I1).
//   - There is no endpoint that tells a node to act (invariant I2).
//   - Accept requests exactly as the OSS node sends them: no Content-Type on
//     POST /v1/report, "items": null when there is nothing to tow or review, and
//     unknown item kinds from newer nodes. Any 2xx is success to a node.
//   - A node keeps actions until a report is acknowledged and resends them, so a
//     lost response means duplicates: dedupe by (node, lot id, action, action
//     time) before writing node_actions and audit rows.
//   - PUT /v1/policy clamps like the OSS: any mode other than "tow" is observe,
//     so an off switch never fails validation.
//
// The types below mirror the OSS wire format. Field names must not change.
package fleet

import (
	"context"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/policy"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

const (
	MaxReportBytes = 4 << 20
	MaxItems       = 500
)

type Action struct {
	Time   time.Time `json:"time"`
	Action string    `json:"action"` // tow or crush
	ID     string    `json:"id"`
	Kind   string    `json:"kind"`
	Path   string    `json:"path"`
	Repo   string    `json:"repo,omitempty"`
	Bytes  int64     `json:"bytes"`
}

type Tally struct {
	Count int   `json:"count"`
	Bytes int64 `json:"bytes"`
}

type Item struct {
	Kind    string    `json:"kind"`
	Path    string    `json:"path"`
	Repo    string    `json:"repo,omitempty"`
	Branch  string    `json:"branch,omitempty"`
	SHA     string    `json:"sha,omitempty"`
	Admin   string    `json:"admin,omitempty"`
	Agent   string    `json:"agent,omitempty"`
	Bytes   int64     `json:"bytes"`
	Last    time.Time `json:"last_used"`
	Verdict string    `json:"verdict"`
	Reason  string    `json:"reason"`
}

type Report struct {
	Node    string           `json:"node"`
	Mode    string           `json:"mode"`
	Time    time.Time        `json:"time"`
	Totals  map[string]Tally `json:"totals"`
	Items   []Item           `json:"items"`
	Actions []Action         `json:"actions,omitempty"`
	Auth    string           `json:"auth,omitempty"`
}

// NodeIdentity is what a valid node token resolves to.
type NodeIdentity struct {
	Org   tenant.OrgID
	Fleet tenant.FleetID
	Node  tenant.NodeID
	Name  string
}

// Store is what ingest needs from the database. Every method except
// AuthenticateNode runs inside the token's tenant.
type Store interface {
	// AuthenticateNode checks an ndt_ token (constant-time hash compare, expiry,
	// rotation grace, revocation) via the auth_node_token SQL function.
	AuthenticateNode(ctx context.Context, token string) (NodeIdentity, bool, error)
	EffectivePolicy(ctx context.Context, fleet tenant.FleetID) (policy.Policy, error)
	// SaveReport writes the latest report, summary, actions, review items,
	// node_activity and audit rows in one transaction.
	SaveReport(ctx context.Context, id NodeIdentity, r Report) error
}
