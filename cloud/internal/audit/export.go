// SPDX-License-Identifier: Apache-2.0

package audit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/redact"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/store"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

// FailAfter is how long a sink may keep failing before it is disabled and an
// audit event is written.
const FailAfter = 24 * time.Hour

// Exporter drains the outbox and delivers audit events to sinks.
type Exporter struct {
	DB      store.DB // the worker login for Drain; any app login for Export/TestSink
	Audit   Appender
	Objects cloud.ObjectStore // nil: object sinks and the archive are skipped
	KMS     cloud.KMS         // nil: webhook sinks are skipped
	// Archive is our own Object Lock bucket (NICEDAY_AUDIT_BUCKET); empty: none.
	Archive     string
	ArchiveDays int
	// HTTP is the webhook client; nil means SafeClient(false).
	HTTP  *http.Client
	Batch int
	Log   *slog.Logger
	Now   func() time.Time
}

func (x *Exporter) now() time.Time {
	if x.Now != nil {
		return x.Now().UTC()
	}
	return time.Now().UTC()
}

func (x *Exporter) log() *slog.Logger {
	if x.Log != nil {
		return x.Log
	}
	return slog.Default()
}

type outboxRow struct {
	id    int64
	org   tenant.OrgID
	topic string
}

// Drain claims up to limit outbox rows (worker login only: outbox_claim is a
// cross-org function), exports each org once, and marks rows done. A failed
// org's rows stay leased and are retried when the lease ends.
func (x *Exporter) Drain(ctx context.Context, limit int) (int, error) {
	var rows []outboxRow
	err := x.DB.System(ctx, "outbox_claim", func(ctx context.Context, tx store.Tx) error {
		rs, err := tx.Query(ctx, `SELECT id, org_id::text, topic FROM outbox_claim($1, interval '2 minutes')`, limit)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var r outboxRow
			var org string
			if err := rs.Scan(&r.id, &org, &r.topic); err != nil {
				return err
			}
			r.org = tenant.OrgID(org)
			rows = append(rows, r)
		}
		return rs.Err()
	})
	if err != nil || len(rows) == 0 {
		return 0, err
	}
	byOrg := map[tenant.OrgID][]int64{}
	for _, r := range rows {
		byOrg[r.org] = append(byOrg[r.org], r.id)
	}
	done := 0
	for org, ids := range byOrg {
		if err := x.Export(tenant.WithOrg(ctx, org)); err != nil {
			x.log().Warn("audit export", "org", string(org), "err", err)
			continue
		}
		err := x.DB.System(ctx, "outbox_done", func(ctx context.Context, tx store.Tx) error {
			for _, id := range ids {
				if _, err := tx.Exec(ctx, `SELECT outbox_done($1)`, id); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return done, err
		}
		done += len(ids)
	}
	return done, nil
}

type sinkRow struct {
	id, kind   string
	cfg        map[string]any
	secret     []byte
	exported   int64
	verifiedAt *time.Time
	failing    *time.Time
}

// Export delivers the org's (ctx) events to the archive and to each enabled
// sink, from its exported_seq. One sink failing does not stop the others.
func (x *Exporter) Export(ctx context.Context) error {
	org, err := tenant.Org(ctx)
	if err != nil {
		return err
	}
	batch := x.Batch
	if batch <= 0 {
		batch = 1000
	}
	if x.Archive != "" && x.Objects != nil {
		if err := x.exportArchive(ctx, org, batch); err != nil {
			return fmt.Errorf("archive: %w", err)
		}
	}
	var sinks []sinkRow
	err = x.DB.InTenant(ctx, func(ctx context.Context, tx store.Tx) error {
		rs, err := tx.Query(ctx, `SELECT id::text, kind, config, secret_ciphertext, exported_seq, verified_at, failing_since
			FROM audit_sinks WHERE org_id = $1 AND enabled`, string(org))
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var s sinkRow
			var cfg []byte
			if err := rs.Scan(&s.id, &s.kind, &cfg, &s.secret, &s.exported, &s.verifiedAt, &s.failing); err != nil {
				return err
			}
			json.Unmarshal(cfg, &s.cfg)
			sinks = append(sinks, s)
		}
		return rs.Err()
	})
	if err != nil {
		return err
	}
	var firstErr error
	for _, s := range sinks {
		if err := x.exportSink(ctx, org, s, batch); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (x *Exporter) exportArchive(ctx context.Context, org tenant.OrgID, batch int) error {
	for {
		var evs []Stored
		var head int64
		var headHash [32]byte
		var archived int64
		err := x.DB.InTenant(ctx, func(ctx context.Context, tx store.Tx) error {
			if err := tx.QueryRow(ctx, `SELECT archived_seq FROM audit_heads WHERE org_id = $1`, string(org)).Scan(&archived); err != nil {
				return err
			}
			var err error
			if head, headHash, err = Head(ctx, tx); err != nil {
				return err
			}
			evs, err = Range(ctx, tx, archived, batch)
			return err
		})
		if err != nil || len(evs) == 0 {
			return err
		}
		sink := &ObjectSink{Store: x.Objects, Bucket: x.Archive, HeadSeq: head, HeadHash: headHash, RetainDays: x.ArchiveDays, Now: x.Now}
		if err := sink.Deliver(ctx, org, evs); err != nil {
			return err
		}
		last := evs[len(evs)-1].Seq
		if err := x.DB.InTenant(ctx, func(ctx context.Context, tx store.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE audit_heads SET archived_seq = greatest(archived_seq, $2) WHERE org_id = $1`, string(org), last)
			return err
		}); err != nil {
			return err
		}
		if len(evs) < batch {
			return nil
		}
	}
}

// build returns a Sink for s, or an error if it cannot be used (yet).
func (x *Exporter) build(ctx context.Context, org tenant.OrgID, s sinkRow, head int64, headHash [32]byte) (Sink, error) {
	str := func(k string) string { v, _ := s.cfg[k].(string); return v }
	switch s.kind {
	case "webhook":
		if x.KMS == nil {
			return nil, errors.New("no KMS configured")
		}
		pt, err := x.KMS.Decrypt(ctx, s.secret, []byte("audit_sinks:"+string(org)+":"+s.id))
		if err != nil {
			return nil, errors.New("cannot decrypt the webhook secret")
		}
		// Re-check the URL at every delivery, not only at creation; the client
		// also refuses private addresses at connect time (DNS rebinding).
		if x.HTTP == nil {
			if err := CheckWebhookURL(ctx, str("url")); err != nil {
				return nil, err
			}
		}
		c := x.HTTP
		if c == nil {
			c = SafeClient(false)
		}
		return &Webhook{URL: str("url"), Format: str("format"), Secret: redact.Secret(pt), Client: c, Now: x.Now}, nil
	case "s3", "gcs", "azblob":
		if x.Objects == nil {
			return nil, errors.New("object storage is not configured")
		}
		bucket, opts := str("bucket"), cloud.PutOptions{}
		switch s.kind {
		case "s3":
			opts.AssumeRole, opts.ExternalID = str("role_arn"), str("external_id")
		case "azblob":
			bucket = str("account") + "/" + str("container")
		}
		// gcs and azblob have no external id: the verify file is checked before
		// every export (docs/ARCHITECTURE.md), so a bucket owner who removes it
		// stops further writes, not only the first.
		if s.kind != "s3" {
			if !CheckVerifyFile(ctx, x.Objects, bucket, str("prefix"), str("verify_token")) {
				return nil, fmt.Errorf("not verified: write the verify token to %s/%s", strings.Trim(str("prefix"), "/"), VerifyFile)
			}
		}
		if s.kind != "s3" && s.verifiedAt == nil {
			if err := x.DB.InTenant(ctx, func(ctx context.Context, tx store.Tx) error {
				_, err := tx.Exec(ctx, `UPDATE audit_sinks SET verified_at = now() WHERE org_id = $1 AND id = $2`, string(org), s.id)
				return err
			}); err != nil {
				return nil, err
			}
		}
		return &ObjectSink{Store: x.Objects, Bucket: bucket, Prefix: str("prefix"), Options: opts, HeadSeq: head, HeadHash: headHash, Now: x.Now}, nil
	}
	return nil, fmt.Errorf("unknown sink kind %q", s.kind)
}

func (x *Exporter) exportSink(ctx context.Context, org tenant.OrgID, s sinkRow, batch int) error {
	for {
		var evs []Stored
		var head int64
		var headHash [32]byte
		err := x.DB.InTenant(ctx, func(ctx context.Context, tx store.Tx) error {
			var err error
			if head, headHash, err = Head(ctx, tx); err != nil {
				return err
			}
			evs, err = Range(ctx, tx, s.exported, batch)
			return err
		})
		if err != nil {
			return err
		}
		if len(evs) == 0 {
			return nil
		}
		sink, err := x.build(ctx, org, s, head, headHash)
		if err == nil {
			err = sink.Deliver(ctx, org, evs)
		}
		if err != nil {
			return x.sinkFailed(ctx, org, s, err)
		}
		s.exported = evs[len(evs)-1].Seq
		t := x.now()
		s.verifiedAt = &t
		if err := x.DB.InTenant(ctx, func(ctx context.Context, tx store.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE audit_sinks SET exported_seq = greatest(exported_seq, $3), last_success_at = now(),
				last_error = NULL, failing_since = NULL WHERE org_id = $1 AND id = $2`, string(org), s.id, s.exported)
			return err
		}); err != nil {
			return err
		}
		if len(evs) < batch {
			return nil
		}
	}
}

func (x *Exporter) sinkFailed(ctx context.Context, org tenant.OrgID, s sinkRow, cause error) error {
	msg := cause.Error()
	if len(msg) > 500 {
		msg = msg[:500]
	}
	now := x.now()
	disable := s.failing != nil && now.Sub(*s.failing) > FailAfter
	err := x.DB.InTenant(ctx, func(ctx context.Context, tx store.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE audit_sinks SET last_error = $3, failing_since = coalesce(failing_since, $4),
			enabled = enabled AND NOT $5 WHERE org_id = $1 AND id = $2`, string(org), s.id, msg, now, disable); err != nil {
			return err
		}
		if disable && x.Audit != nil {
			_, err := x.Audit.Append(ctx, tx, Event{Actor: Actor{Type: ActorSystem, ID: "worker", Label: "audit exporter"},
				Action: "audit_sink.failing", TargetType: "audit_sink", TargetID: s.id,
				Data: map[string]any{"kind": s.kind, "error": msg, "disabled": true}})
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	return fmt.Errorf("sink %s: %s", s.id, msg)
}

// TestSink delivers one synthetic event to a sink of the org in ctx. It is not
// part of the chain and does not move exported_seq.
func (x *Exporter) TestSink(ctx context.Context, id string) error {
	org, err := tenant.Org(ctx)
	if err != nil {
		return err
	}
	var s sinkRow
	err = x.DB.InTenant(ctx, func(ctx context.Context, tx store.Tx) error {
		var cfg []byte
		if err := tx.QueryRow(ctx, `SELECT id::text, kind, config, secret_ciphertext, exported_seq, verified_at
			FROM audit_sinks WHERE org_id = $1 AND id = $2`, string(org), id).
			Scan(&s.id, &s.kind, &cfg, &s.secret, &s.exported, &s.verifiedAt); err != nil {
			return err
		}
		return json.Unmarshal(cfg, &s.cfg)
	})
	if err != nil {
		return err
	}
	sink, err := x.build(ctx, org, s, 0, [32]byte{})
	if err != nil {
		return err
	}
	ev := Stored{Event: Event{Actor: Actor{Type: ActorSystem, ID: "test", Label: "sink test"}, Action: "audit_sink.test",
		TargetType: "audit_sink", TargetID: id, Data: map[string]any{"test": true}}, Seq: 0, ID: store.NewUUID(), Time: x.now()}
	return sink.Deliver(ctx, org, []Stored{ev})
}
