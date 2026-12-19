// SPDX-License-Identifier: Apache-2.0

package audit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/store"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

// TopicAudit is the outbox topic written with every event; the worker exports
// the org's events from exported_seq on.
const TopicAudit = "audit"

// canonical is the frozen hashed form of an event. Field order, names and the
// time format must never change: old chains are verified with this struct.
type canonical struct {
	OrgID     string          `json:"org_id"`
	Seq       int64           `json:"seq"`
	ID        string          `json:"id"`
	Time      string          `json:"time"`
	Actor     canonicalActor  `json:"actor"`
	Action    string          `json:"action"`
	Target    canonicalTarget `json:"target"`
	FleetID   string          `json:"fleet_id"`
	Data      json.RawMessage `json:"data"`
	IP        string          `json:"ip"`
	UserAgent string          `json:"user_agent"`
	PrevHash  string          `json:"prev_hash"`
}

type canonicalActor struct {
	Type  string `json:"type"`
	ID    string `json:"id"`
	Label string `json:"label"`
}

type canonicalTarget struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// timeFormat is RFC 3339 in UTC with nanoseconds (Postgres keeps microseconds,
// so times are truncated to microseconds before hashing).
const timeFormat = "2006-01-02T15:04:05.000000000Z07:00"

// Hash computes SHA-256(prev_hash || canonical JSON) for a stored event whose
// Data is already canonical (see canonData).
func Hash(org tenant.OrgID, s Stored, data json.RawMessage) [32]byte {
	c := canonical{
		OrgID: string(org), Seq: s.Seq, ID: s.ID, Time: s.Time.UTC().Format(timeFormat),
		Actor:  canonicalActor{s.Actor.Type, s.Actor.ID, s.Actor.Label},
		Action: s.Action, Target: canonicalTarget{s.TargetType, s.TargetID},
		FleetID: string(s.Fleet), Data: data, IP: s.IP, UserAgent: s.UserAgent,
		PrevHash: hex.EncodeToString(s.PrevHash[:]),
	}
	b, _ := json.Marshal(c)
	h := sha256.New()
	h.Write(s.PrevHash[:])
	h.Write(b)
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// canonData re-encodes JSON text with sorted keys and numbers kept as written.
// It is applied to the text Postgres returns for the jsonb value, so the hash
// computed at append time matches the one recomputed from the stored row.
func canonData(text []byte) (json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(text))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	return json.Marshal(v)
}

func normIP(s string) string {
	if s == "" {
		return ""
	}
	if p, err := netip.ParsePrefix(s); err == nil && p.IsSingleIP() {
		return p.Addr().Unmap().String()
	}
	if a, err := netip.ParseAddr(s); err == nil {
		return a.Unmap().String()
	}
	return ""
}

// PG is the Postgres Appender, Verifier and Reader.
type PG struct {
	DB store.DB
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

var (
	_ Appender = (*PG)(nil)
	_ Verifier = (*PG)(nil)
)

var validActor = map[string]bool{ActorUser: true, ActorAPIKey: true, ActorNode: true, ActorSCIM: true, ActorSystem: true, ActorStaff: true}

// Append implements Appender. tx must be a tenant transaction.
func (a *PG) Append(ctx context.Context, tx store.Tx, e Event) (int64, error) {
	org := tx.Org()
	if org == "" {
		return 0, errors.New("audit: Append needs a tenant transaction")
	}
	if !validActor[e.Actor.Type] || e.Action == "" {
		return 0, fmt.Errorf("audit: invalid event (actor %q, action %q)", e.Actor.Type, e.Action)
	}
	if e.Data == nil {
		e.Data = map[string]any{}
	}
	raw, err := json.Marshal(e.Data)
	if err != nil {
		return 0, fmt.Errorf("audit: data: %w", err)
	}
	// Let Postgres normalize the jsonb first, then hash its text form.
	var pgText string
	if err := tx.QueryRow(ctx, `SELECT $1::jsonb::text`, string(raw)).Scan(&pgText); err != nil {
		return 0, err
	}
	data, err := canonData([]byte(pgText))
	if err != nil {
		return 0, err
	}
	var seq int64
	var prev []byte
	if err := tx.QueryRow(ctx, `SELECT seq, hash FROM audit_heads WHERE org_id = $1 FOR UPDATE`, string(org)).Scan(&seq, &prev); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return 0, errors.New("audit: org has no audit head (not bootstrapped)")
		}
		return 0, err
	}
	now := time.Now
	if a.Now != nil {
		now = a.Now
	}
	s := Stored{Event: e, Seq: seq + 1, ID: store.NewUUID(), Time: now().UTC().Truncate(time.Microsecond)}
	s.IP = normIP(e.IP)
	if len(s.UserAgent) > 512 {
		s.UserAgent = s.UserAgent[:512]
	}
	s.UserAgent = strings.ToValidUTF8(s.UserAgent, "")
	copy(s.PrevHash[:], prev)
	s.Hash = Hash(org, s, data)
	var fleet, ip, ua any
	if s.Fleet != "" {
		fleet = string(s.Fleet)
	}
	if s.IP != "" {
		ip = s.IP
	}
	if s.UserAgent != "" {
		ua = s.UserAgent
	}
	if _, err := tx.Exec(ctx, `INSERT INTO audit_events (org_id, seq, id, time, actor_type, actor_id, actor_label,
		action, target_type, target_id, fleet_id, data, ip, user_agent, prev_hash, hash)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12::jsonb, $13::inet, $14, $15, $16)`,
		string(org), s.Seq, s.ID, s.Time, s.Actor.Type, s.Actor.ID, s.Actor.Label, s.Action,
		s.TargetType, s.TargetID, fleet, string(data), ip, ua, s.PrevHash[:], s.Hash[:]); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `UPDATE audit_heads SET seq = $2, hash = $3 WHERE org_id = $1`, string(org), s.Seq, s.Hash[:]); err != nil {
		return 0, err
	}
	payload, _ := json.Marshal(map[string]any{"seq": s.Seq})
	if _, err := tx.Exec(ctx, `INSERT INTO outbox (org_id, topic, payload) VALUES ($1, $2, $3::jsonb)`, string(org), TopicAudit, string(payload)); err != nil {
		return 0, err
	}
	return s.Seq, nil
}

const selectEvent = `SELECT seq, id::text, time, actor_type, actor_id, actor_label, action, target_type, target_id,
	coalesce(fleet_id::text, ''), data::text, coalesce(host(ip), ''), coalesce(user_agent, ''), prev_hash, hash FROM audit_events`

func scanEvent(r store.Rows) (Stored, json.RawMessage, error) {
	var s Stored
	var fleet, data string
	var prev, hash []byte
	if err := r.Scan(&s.Seq, &s.ID, &s.Time, &s.Actor.Type, &s.Actor.ID, &s.Actor.Label, &s.Action,
		&s.TargetType, &s.TargetID, &fleet, &data, &s.IP, &s.UserAgent, &prev, &hash); err != nil {
		return s, nil, err
	}
	s.Time = s.Time.UTC()
	s.Fleet = tenant.FleetID(fleet)
	s.IP = normIP(s.IP)
	copy(s.PrevHash[:], prev)
	copy(s.Hash[:], hash)
	cd, err := canonData([]byte(data))
	if err != nil {
		return s, nil, err
	}
	var m map[string]any
	dec := json.NewDecoder(bytes.NewReader(cd))
	dec.UseNumber()
	dec.Decode(&m)
	s.Data = m
	return s, cd, nil
}

// Verify implements Verifier: it recomputes every hash in [from, to] and checks
// each row links to the previous one. from <= 0 means the oldest kept row (after
// retention, the chain starts at that row's prev_hash); to <= 0 means the head.
func (a *PG) Verify(ctx context.Context, from, to int64) (VerifyResult, error) {
	org, err := tenant.Org(ctx)
	if err != nil {
		return VerifyResult{}, err
	}
	res := VerifyResult{OK: true}
	err = a.DB.InTenant(ctx, func(ctx context.Context, tx store.Tx) error {
		var lo, hi *int64
		if err := tx.QueryRow(ctx, `SELECT min(seq), max(seq) FROM audit_events WHERE org_id = $1`, string(org)).Scan(&lo, &hi); err != nil {
			return err
		}
		if lo == nil {
			return nil
		}
		if from <= 0 || from < *lo {
			from = *lo
		}
		if to <= 0 || to > *hi {
			to = *hi
		}
		res.From, res.To = from, to
		if from > to {
			return nil
		}
		// Page through the range so a long chain does not load at once.
		var prev *[32]byte
		next := from
		for next <= to {
			rows, err := tx.Query(ctx, selectEvent+` WHERE org_id = $1 AND seq >= $2 AND seq <= $3 ORDER BY seq LIMIT 1000`,
				string(org), next, to)
			if err != nil {
				return err
			}
			n := 0
			for rows.Next() {
				s, data, err := scanEvent(rows)
				if err != nil {
					rows.Close()
					return err
				}
				n++
				gap := s.Seq != next
				badLink := prev != nil && s.PrevHash != *prev
				if res.OK && (gap || badLink || Hash(org, s, data) != s.Hash) {
					res.OK = false
					res.FirstBadSeq = s.Seq
					if gap {
						res.FirstBadSeq = next
					}
				}
				h := s.Hash
				prev = &h
				res.HeadHash = h
				next = s.Seq + 1
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return err
			}
			if n == 0 {
				if res.OK {
					res.OK, res.FirstBadSeq = false, next
				}
				break
			}
		}
		return nil
	})
	return res, err
}

// Filter selects events for List.
type Filter struct {
	Action, ActorType string
	Fleet             tenant.FleetID
	From, To          time.Time
	// Before is the cursor: only seq < Before (0 = from the head).
	Before int64
	Limit  int
}

// List returns events newest first for the org in ctx.
func (a *PG) List(ctx context.Context, f Filter) ([]Stored, error) {
	org, err := tenant.Org(ctx)
	if err != nil {
		return nil, err
	}
	if f.Limit <= 0 || f.Limit > 1000 {
		f.Limit = 50
	}
	q := selectEvent + ` WHERE org_id = $1`
	args := []any{string(org)}
	add := func(cond string, v any) {
		args = append(args, v)
		q += fmt.Sprintf(" AND "+cond, len(args))
	}
	if f.Action != "" {
		add("action = $%d", f.Action)
	}
	if f.ActorType != "" {
		add("actor_type = $%d", f.ActorType)
	}
	if f.Fleet != "" {
		add("fleet_id = $%d::uuid", string(f.Fleet))
	}
	if !f.From.IsZero() {
		add("time >= $%d", f.From)
	}
	if !f.To.IsZero() {
		add("time < $%d", f.To)
	}
	if f.Before > 0 {
		add("seq < $%d", f.Before)
	}
	args = append(args, f.Limit)
	q += fmt.Sprintf(" ORDER BY seq DESC LIMIT $%d", len(args))
	var out []Stored
	err = a.DB.InTenant(ctx, func(ctx context.Context, tx store.Tx) error {
		rows, err := tx.Query(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			s, _, err := scanEvent(rows)
			if err != nil {
				return err
			}
			out = append(out, s)
		}
		return rows.Err()
	})
	return out, err
}

// Range returns events with seq in (after, after+limit], oldest first, for
// exporters. It runs in tx (the org's tenant transaction).
func Range(ctx context.Context, tx store.Tx, after int64, limit int) ([]Stored, error) {
	rows, err := tx.Query(ctx, selectEvent+` WHERE org_id = $1 AND seq > $2 ORDER BY seq LIMIT $3`, string(tx.Org()), after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Stored
	for rows.Next() {
		s, _, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// Head returns the org's chain head (seq, hash) inside tx.
func Head(ctx context.Context, tx store.Tx) (int64, [32]byte, error) {
	var seq int64
	var h []byte
	var out [32]byte
	err := tx.QueryRow(ctx, `SELECT seq, hash FROM audit_heads WHERE org_id = $1`, string(tx.Org())).Scan(&seq, &h)
	copy(out[:], h)
	return seq, out, err
}
