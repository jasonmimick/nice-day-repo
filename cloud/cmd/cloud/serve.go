// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/api"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/audit"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/billing"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/billing/awsmarketplace"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/billing/stripe"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/fleet"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/metrics"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/ratelimit"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/store"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

// identityService is what builder D's identity.Service provides
// (docs/PLAN.md: Middleware() and Routes(mux)), plus Wait for queued mail.
type identityService interface {
	Middleware() identity.Middleware
	Routes(mux *http.ServeMux)
	Wait()
}

// newIdentity builds identity; a variable so tests can replace it.
var newIdentity = wireIdentity

func billingProvider(name string) (billing.Provider, error) {
	switch name {
	case "", "none":
		return billing.Noop{}, nil
	case "fake":
		return &billing.Fake{}, nil
	case "stripe":
		return stripe.Provider{}, nil
	case "aws_marketplace":
		return awsmarketplace.Provider{}, nil
	}
	return nil, fmt.Errorf("unknown NICEDAY_BILLING %q", name)
}

func openDB(ctx context.Context, p cloud.Provider, name, what string, o store.Options) (*store.PG, error) {
	url, err := secret(ctx, p, name, what)
	if err != nil {
		return nil, err
	}
	return store.Open(ctx, url, o)
}

func healthz(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok\n")) }

// handlers builds the HTTP handler for a role. Exposed for tests.
type deps struct {
	db       store.DB
	prov     cloud.Provider
	auditPG  *audit.PG
	bill     billing.Provider
	ident    identityService
	keys     identity.Authenticator
	pathKey  fleet.PathKeyFunc
	exporter *audit.Exporter
}

func ingestRoutes(mux *http.ServeMux, d deps) {
	st := &fleet.PGStore{DB: d.db, Audit: d.auditPG, PathKey: d.pathKey}
	(&fleet.Handler{Store: st, Admin: st, Keys: d.keys, NodeLimit: ratelimit.NodeReports(), KeyLimit: ratelimit.APIKeys()}).Routes(mux)
}

func apiRoutes(mux *http.ServeMux, d deps, c config) {
	d.ident.Routes(mux)
	a := api.New(api.Config{DB: d.db, Audit: d.auditPG, Metrics: &metrics.PG{DB: d.db}, Billing: d.bill, KMS: d.prov.KMS,
		KeyLimit: ratelimit.APIKeys(), IngestURL: c.IngestURL, Tester: d.exporter, PathKey: d.pathKey != nil})
	a.Routes(mux, d.ident.Middleware())
	if c.WebDir != "" {
		// "/" (every method) rather than "GET /": a method-specific catch-all
		// conflicts with identity's method-less "/scim/v2/" in ServeMux. spa
		// probes mux so a wrong method on an API route is still 405.
		mux.Handle("/", spa(c.WebDir, mux))
	}
}

func serve(ctx context.Context, c config, role string, log *slog.Logger) error {
	prov, err := provider(ctx, c)
	if err != nil {
		return err
	}
	// Only the worker login may be in niceday_worker (D-26); `cloud all` without
	// a separate worker login runs the worker on this one.
	allowWorker := role == "worker" || (role == "all" && c.WorkerDBSecret == "")
	db, err := openDB(ctx, prov, c.DBSecret, "NICEDAY_DB_SECRET", store.Options{Logger: log, AllowWorker: allowWorker})
	if err != nil {
		return err
	}
	defer db.Close()
	d := deps{db: db, prov: prov, auditPG: &audit.PG{DB: db}}
	if d.bill, err = billingProvider(c.BillingProvider); err != nil {
		return err
	}
	if c.PathKeySecret != "" {
		k, err := secret(ctx, prov, c.PathKeySecret, "NICEDAY_PATH_KEY_SECRET")
		if err != nil {
			return err
		}
		d.pathKey = fleet.OrgPathKey([]byte(k.Reveal()))
	}
	if role != "worker" {
		ic := c
		ic.noMail = role == "ingest"
		if d.ident, d.keys, err = newIdentity(ctx, ic, db, prov, d.auditPG, log); err != nil {
			return fmt.Errorf("identity: %w", err)
		}
	}
	d.exporter = &audit.Exporter{DB: db, Audit: d.auditPG, Objects: prov.Objects, KMS: prov.KMS, Log: log}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", healthz)
	var wg sync.WaitGroup
	switch role {
	case "ingest":
		ingestRoutes(mux, d)
	case "api":
		apiRoutes(mux, d, c)
	case "all":
		ingestRoutes(mux, d)
		apiRoutes(mux, d, c)
	}
	if role == "worker" || role == "all" {
		wdb := db
		if role == "all" && c.WorkerDBSecret != "" {
			if wdb, err = openDB(ctx, prov, c.WorkerDBSecret, "NICEDAY_WORKER_DB_SECRET", store.Options{Logger: log, AllowWorker: true}); err != nil {
				return err
			}
			defer wdb.Close()
		}
		w := &worker{db: wdb, bill: d.bill, log: log, exporter: &audit.Exporter{DB: wdb, Audit: &audit.PG{DB: wdb},
			Objects: prov.Objects, KMS: prov.KMS, Archive: c.AuditBucket, ArchiveDays: c.AuditArchiveDays, Log: log}}
		wg.Add(1)
		go func() { defer wg.Done(); w.run(ctx) }()
		if role == "all" && c.RetentionDBSecret != "" {
			wg.Add(1)
			go func() {
				defer wg.Done()
				every(ctx, 24*time.Hour, func() {
					if err := runRetention(ctx, c, log); err != nil {
						log.Error("retention", "err", err)
					}
				})
			}()
		}
	}
	var h http.Handler = mux
	if role == "api" || role == "all" {
		h = securityHeaders(adminEmailOnly(c.AdminEmail, h))
	}
	h = clientIP(c.ClientIPHeader, api.RequestID(h))
	srv := &http.Server{Addr: c.Addr, Handler: h, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 60 * time.Second,
		WriteTimeout: 60 * time.Second, IdleTimeout: 120 * time.Second, MaxHeaderBytes: 64 << 10,
		ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelWarn)}
	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "role", role, "addr", c.Addr, "version", version)
		if c.TLSCert != "" {
			errc <- srv.ListenAndServeTLS(c.TLSCert, c.TLSKey)
		} else {
			errc <- srv.ListenAndServe()
		}
	}()
	select {
	case err = <-errc:
	case <-ctx.Done():
		sctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		err = srv.Shutdown(sctx)
	}
	wg.Wait()
	if d.ident != nil {
		d.ident.Wait() // queued sign-in mail (D-23)
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// every runs fn now and then every d until ctx ends.
func every(ctx context.Context, d time.Duration, fn func()) {
	t := time.NewTicker(d)
	defer t.Stop()
	for {
		fn()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

type worker struct {
	db       store.DB
	bill     billing.Provider
	exporter *audit.Exporter
	log      *slog.Logger
	now      func() time.Time
}

func (w *worker) run(ctx context.Context) {
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		every(ctx, 5*time.Second, func() {
			for {
				n, err := w.exporter.Drain(ctx, 200)
				if err != nil {
					w.log.Error("outbox", "err", err)
				}
				if n < 200 || err != nil || ctx.Err() != nil {
					return
				}
			}
		})
	}()
	go func() {
		defer wg.Done()
		every(ctx, 6*time.Hour, func() {
			if err := w.partitions(ctx); err != nil {
				w.log.Error("partitions", "err", err)
			}
		})
	}()
	go func() {
		defer wg.Done()
		every(ctx, time.Hour, func() {
			if err := w.meter(ctx); err != nil {
				w.log.Error("billing meter", "err", err)
			}
		})
	}()
	wg.Wait()
}

func (w *worker) clock() time.Time {
	if w.now != nil {
		return w.now().UTC()
	}
	return time.Now().UTC()
}

// partitions keeps monthly partitions two months ahead.
func (w *worker) partitions(ctx context.Context) error {
	now := w.clock()
	return w.db.System(ctx, "ensure_month_partitions", func(ctx context.Context, tx store.Tx) error {
		for i := 0; i < 3; i++ {
			m := time.Date(now.Year(), now.Month()+time.Month(i), 1, 0, 0, 0, 0, time.UTC)
			if _, err := tx.Exec(ctx, `SELECT ensure_month_partitions($1::date)`, m); err != nil {
				return err
			}
		}
		return nil
	})
}

// meter records and reports active nodes for every live org: this month, and
// last month during the first two days (so month close is reported).
func (w *worker) meter(ctx context.Context) error {
	var orgs []string
	err := w.db.System(ctx, "live_org_ids", func(ctx context.Context, tx store.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id::text FROM live_org_ids() AS id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				return err
			}
			orgs = append(orgs, s)
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	now := w.clock()
	periods := []time.Time{billing.MonthStart(now)}
	if now.Day() <= 2 {
		periods = append(periods, billing.MonthStart(now.AddDate(0, 0, -3)))
	}
	var firstErr error
	for _, o := range orgs {
		for _, p := range periods {
			if _, err := billing.Meter(ctx, w.db, w.bill, tenant.OrgID(o), p); err != nil && firstErr == nil {
				firstErr = fmt.Errorf("org %s: %w", o, err)
			}
		}
	}
	return firstErr
}
