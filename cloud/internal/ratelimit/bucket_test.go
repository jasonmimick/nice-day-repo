// SPDX-License-Identifier: Apache-2.0

package ratelimit

import (
	"net/http/httptest"
	"testing"
	"time"
)

func TestBucket(t *testing.T) {
	now := time.Unix(1000, 0)
	b := NodeReports().WithClock(func() time.Time { return now })
	for i := 0; i < 5; i++ {
		if ok, _ := b.Allow("n"); !ok {
			t.Fatalf("burst %d denied", i)
		}
	}
	ok, retry := b.Allow("n")
	if ok || retry <= 0 || retry > 10*time.Second {
		t.Fatalf("6th: %v %v", ok, retry)
	}
	if ok, _ := b.Allow("other"); !ok {
		t.Fatal("keys are not independent")
	}
	now = now.Add(10 * time.Second)
	if ok, _ := b.Allow("n"); !ok {
		t.Fatal("no refill")
	}
	if ok, _ := b.Allow("n"); ok {
		t.Fatal("refilled too much")
	}
	now = now.Add(time.Hour)
	b.Allow("x") // sweeps
	if len(b.keys) != 1 {
		t.Fatalf("sweep kept %d keys", len(b.keys))
	}
	w := httptest.NewRecorder()
	Deny(w, 1500*time.Millisecond)
	if w.Code != 429 || w.Header().Get("Retry-After") != "2" {
		t.Fatal(w.Code, w.Header())
	}
}
