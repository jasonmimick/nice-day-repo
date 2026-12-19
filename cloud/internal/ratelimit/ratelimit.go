// SPDX-License-Identifier: Apache-2.0

// Package ratelimit is an in-process token bucket keyed by credential id
// (D-19). Owner: builder A.
//
// Defaults: node token 1 report / 10 s, burst 5; API key 10/s, burst 50;
// login per IP 10/min. A denied request gets 429 with Retry-After.
package ratelimit

import "time"

// Limiter decides whether key may proceed now.
type Limiter interface {
	Allow(key string) (ok bool, retryAfter time.Duration)
}
