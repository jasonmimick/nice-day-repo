// SPDX-License-Identifier: Apache-2.0

package ratelimit

import (
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// Bucket is an in-process token bucket per key. The zero value is not usable;
// use New.
type Bucket struct {
	rate  float64 // tokens per second
	burst float64
	now   func() time.Time

	mu    sync.Mutex
	keys  map[string]*state
	sweep time.Time
}

type state struct {
	tokens float64
	last   time.Time
}

// New returns a limiter that allows burst requests at once and then one every
// every.
func New(every time.Duration, burst int) *Bucket {
	return &Bucket{rate: 1 / every.Seconds(), burst: float64(burst), now: time.Now, keys: map[string]*state{}}
}

// Defaults from docs/ARCHITECTURE.md.
func NodeReports() *Bucket { return New(10*time.Second, 5) }
func APIKeys() *Bucket     { return New(100*time.Millisecond, 50) }
func LoginPerIP() *Bucket  { return New(6*time.Second, 10) }

// WithClock sets the clock (tests).
func (b *Bucket) WithClock(now func() time.Time) *Bucket { b.now = now; return b }

// Allow implements Limiter.
func (b *Bucket) Allow(key string) (bool, time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	if now.Sub(b.sweep) > time.Minute {
		// Drop keys that have refilled completely; they would start full anyway.
		full := time.Duration(b.burst / b.rate * float64(time.Second))
		for k, s := range b.keys {
			if now.Sub(s.last) > full {
				delete(b.keys, k)
			}
		}
		b.sweep = now
	}
	s, ok := b.keys[key]
	if !ok {
		s = &state{tokens: b.burst, last: now}
		b.keys[key] = s
	}
	s.tokens = math.Min(b.burst, s.tokens+now.Sub(s.last).Seconds()*b.rate)
	s.last = now
	if s.tokens >= 1 {
		s.tokens--
		return true, 0
	}
	wait := time.Duration((1 - s.tokens) / b.rate * float64(time.Second))
	return false, wait
}

// Deny writes 429 with Retry-After (whole seconds, at least 1) and a JSON error.
func Deny(w http.ResponseWriter, retry time.Duration) {
	secs := int(math.Ceil(retry.Seconds()))
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusTooManyRequests)
	w.Write([]byte(`{"error":"rate_limited","message":"too many requests"}` + "\n"))
}
