// SPDX-License-Identifier: Apache-2.0

// Package metrics answers the console's metrics and review-backlog queries.
// Owner: builder A.
//
// Reclaimed disk is the sum of crush action bytes only: towing moves data to the
// lot and frees nothing (I6).
package metrics

import (
	"context"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

// GroupBy values.
const (
	ByDay   = "day"
	ByFleet = "fleet"
	ByNode  = "node"
	ByAgent = "agent"
)

type Query struct {
	From, To time.Time
	Fleet    tenant.FleetID // empty: whole org
	GroupBy  string
}

type Tally struct {
	Count int64 `json:"count"`
	Bytes int64 `json:"bytes"`
}

type Summary struct {
	ReclaimedBytes int64 `json:"reclaimed_bytes"`
	ImpoundedBytes int64 `json:"impounded_bytes"`
	ReadyToTow     Tally `json:"ready_to_tow"`
	Towed          Tally `json:"towed"`
	Crushed        Tally `json:"crushed"`
	Review         Tally `json:"review"`
	ActiveNodes    int   `json:"active_nodes"`
	TowingNodes    int   `json:"towing_nodes"`
}

type Point struct {
	Key     string `json:"key"`
	Towed   Tally  `json:"towed"`
	Crushed Tally  `json:"crushed"`
	Review  Tally  `json:"review"`
}

// Reader runs in the tenant of ctx.
type Reader interface {
	Metrics(ctx context.Context, q Query) (Summary, []Point, error)
}
