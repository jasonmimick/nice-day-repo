// SPDX-License-Identifier: Apache-2.0

package local

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud"
)

// DefaultVisibility is how long a received message stays hidden before it is
// delivered again if not acked.
const DefaultVisibility = 30 * time.Second

// Queue is an in-memory at-least-once queue per topic.
type Queue struct {
	mu         sync.Mutex
	visibility time.Duration
	now        func() time.Time
	topics     map[string][]*entry
}

type entry struct {
	id, receipt string
	body        []byte
	visibleAt   time.Time
}

// NewQueue returns a queue; visibility 0 means DefaultVisibility.
func NewQueue(visibility time.Duration) *Queue {
	if visibility <= 0 {
		visibility = DefaultVisibility
	}
	return &Queue{visibility: visibility, now: time.Now, topics: map[string][]*entry{}}
}

func randID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Send enqueues a copy of body.
func (q *Queue) Send(ctx context.Context, topic string, body []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.topics[topic] = append(q.topics[topic], &entry{id: randID(), body: append([]byte(nil), body...)})
	return nil
}

// Receive returns up to max visible messages and hides them for the visibility
// timeout. It does not block.
func (q *Queue) Receive(ctx context.Context, topic string, max int) ([]cloud.Message, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if max <= 0 {
		max = 1
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.now()
	var out []cloud.Message
	for _, e := range q.topics[topic] {
		if len(out) == max {
			break
		}
		if now.Before(e.visibleAt) {
			continue
		}
		e.receipt = randID()
		e.visibleAt = now.Add(q.visibility)
		out = append(out, cloud.Message{ID: e.id, Body: append([]byte(nil), e.body...), Receipt: e.receipt})
	}
	return out, nil
}

// ErrStaleReceipt is returned when acking with a receipt that was superseded by
// a later delivery or already acked.
var ErrStaleReceipt = errors.New("local: stale or unknown receipt")

// Ack deletes the message delivered with m.Receipt.
func (q *Queue) Ack(_ context.Context, topic string, m cloud.Message) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	es := q.topics[topic]
	for i, e := range es {
		if e.receipt != "" && e.receipt == m.Receipt {
			q.topics[topic] = append(es[:i], es[i+1:]...)
			return nil
		}
	}
	return ErrStaleReceipt
}
