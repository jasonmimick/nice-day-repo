// SPDX-License-Identifier: Apache-2.0

package audit_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/audit"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/redact"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/store"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/store/pgtest"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

type memObjects struct {
	mu   sync.Mutex
	objs map[string][]byte
}

func (m *memObjects) Put(_ context.Context, b, k string, r io.Reader, _ cloud.PutOptions) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.objs == nil {
		m.objs = map[string][]byte{}
	}
	d, _ := io.ReadAll(r)
	m.objs[b+"/"+k] = d
	return nil
}
func (m *memObjects) Get(_ context.Context, b, k string) (io.ReadCloser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.objs[b+"/"+k]
	if !ok {
		return nil, errors.New("not found")
	}
	return io.NopCloser(bytes.NewReader(d)), nil
}
func (m *memObjects) List(context.Context, string, string) ([]string, error) { return nil, nil }

type kms struct{}

func (kms) Encrypt(_ context.Context, pt, aad []byte) ([]byte, error) {
	return append(append([]byte{}, aad...), pt...), nil
}
func (kms) Decrypt(_ context.Context, ct, aad []byte) ([]byte, error) {
	if !bytes.HasPrefix(ct, aad) {
		return nil, errors.New("aad mismatch")
	}
	return ct[len(aad):], nil
}

func TestExport(t *testing.T) {
	pgtest.Need(t, env)
	db := env.Open(t)
	wdb := env.OpenWorker(t)
	ap := &audit.PG{DB: db}
	org := pgtest.Org(t, db, "export-a", "")
	ctx := tenant.WithOrg(context.Background(), org)
	var mu sync.Mutex
	var got []string
	var fail bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		if fail {
			w.WriteHeader(500)
			return
		}
		ts := strings.TrimPrefix(strings.Split(r.Header.Get("X-Niceday-Signature"), ",")[0], "t=")
		want := audit.Sign(redact.Secret("webhook-secret-123456"), time.Unix(atoi(ts), 0), b)
		if r.Header.Get("X-Niceday-Signature") != want {
			w.WriteHeader(401)
			return
		}
		got = append(got, string(b))
	}))
	defer srv.Close()
	sinkID := store.NewUUID()
	gcsID := store.NewUUID()
	db.InTenant(ctx, func(ctx context.Context, tx store.Tx) error {
		ct, _ := kms{}.Encrypt(ctx, []byte("webhook-secret-123456"), []byte("audit_sinks:"+string(org)+":"+sinkID))
		if _, err := tx.Exec(ctx, `INSERT INTO audit_sinks (id, org_id, kind, config, secret_ciphertext) VALUES ($1, $2, 'webhook', $3::jsonb, $4)`,
			sinkID, string(org), `{"url":"`+srv.URL+`","format":"json"}`, ct); err != nil {
			t.Fatal(err)
		}
		_, err := tx.Exec(ctx, `INSERT INTO audit_sinks (id, org_id, kind, config) VALUES ($1, $2, 'gcs', '{"bucket":"cust","prefix":"nd","verify_token":"tok-1"}'::jsonb)`,
			gcsID, string(org))
		return err
	})
	for i := 0; i < 3; i++ {
		db.InTenant(ctx, func(ctx context.Context, tx store.Tx) error {
			_, err := ap.Append(ctx, tx, audit.Event{Actor: audit.Actor{Type: audit.ActorSystem, ID: "t", Label: "t"}, Action: "test.e"})
			return err
		})
	}
	objs := &memObjects{}
	x := &audit.Exporter{DB: wdb, Audit: ap, Objects: objs, KMS: kms{}, Archive: "archive", HTTP: srv.Client()}
	n, err := x.Drain(context.Background(), 100)
	// The gcs sink is unverified, so this org's export reports an error and its
	// outbox rows stay leased; the webhook and archive still got everything.
	if err != nil {
		t.Fatalf("drain %d %v", n, err)
	}
	var pending int
	db.InTenant(ctx, func(ctx context.Context, tx store.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM outbox WHERE org_id = $1 AND done_at IS NULL`, string(org)).Scan(&pending)
	})
	if pending != 3 {
		t.Fatalf("outbox rows of a failed export marked done: %d pending", pending)
	}
	mu.Lock()
	if len(got) != 1 || strings.Count(got[0], "\n") != 3 {
		t.Fatalf("webhook got %v", got)
	}
	mu.Unlock()
	var archived int
	for k := range objs.objs {
		if strings.HasPrefix(k, "archive/org="+string(org)) {
			archived++
		}
	}
	if archived != 2 {
		t.Fatalf("archive objects %d: %v", archived, objs.objs)
	}
	// Customer writes the verify file; now the gcs export works.
	objs.Put(context.Background(), "cust", "nd/niceday-verify.txt", strings.NewReader("tok-1\n"), cloud.PutOptions{})
	if err := x.Export(ctx); err != nil {
		t.Fatal(err)
	}
	var seqs []int64
	db.InTenant(ctx, func(ctx context.Context, tx store.Tx) error {
		rs, _ := tx.Query(ctx, `SELECT exported_seq FROM audit_sinks WHERE org_id = $1 ORDER BY kind`, string(org))
		defer rs.Close()
		for rs.Next() {
			var s int64
			rs.Scan(&s)
			seqs = append(seqs, s)
		}
		return nil
	})
	if len(seqs) != 2 || seqs[0] != 3 || seqs[1] != 3 {
		t.Fatalf("exported seqs %v", seqs)
	}
	if _, ok := objs.objs["cust/nd/niceday-verify.txt"]; !ok {
		t.Fatal("verify file overwritten")
	}
	// The bucket owner removes the verify file: later exports to it stop, even
	// though the sink was verified once.
	delete(objs.objs, "cust/nd/niceday-verify.txt")
	db.InTenant(ctx, func(ctx context.Context, tx store.Tx) error {
		_, err := ap.Append(ctx, tx, audit.Event{Actor: audit.Actor{Type: audit.ActorSystem, ID: "t", Label: "t"}, Action: "test.v"})
		return err
	})
	if err := x.Export(ctx); err == nil || !strings.Contains(err.Error(), "not verified") {
		t.Fatalf("export to a bucket whose verify file is gone: %v", err)
	}
	objs.Put(context.Background(), "cust", "nd/niceday-verify.txt", strings.NewReader("tok-1\n"), cloud.PutOptions{})
	if err := x.Export(ctx); err != nil {
		t.Fatal(err)
	}
	// A failing webhook records the error; after FailAfter it is disabled and audited.
	mu.Lock()
	fail = true
	mu.Unlock()
	db.InTenant(ctx, func(ctx context.Context, tx store.Tx) error {
		_, err := ap.Append(ctx, tx, audit.Event{Actor: audit.Actor{Type: audit.ActorSystem, ID: "t", Label: "t"}, Action: "test.e"})
		return err
	})
	if err := x.Export(ctx); err == nil {
		t.Fatal("failing sink not reported")
	}
	x.Now = func() time.Time { return time.Now().Add(25 * time.Hour) }
	x.Export(ctx)
	var enabled bool
	var lastErr string
	db.InTenant(ctx, func(ctx context.Context, tx store.Tx) error {
		return tx.QueryRow(ctx, `SELECT enabled, last_error FROM audit_sinks WHERE org_id = $1 AND id = $2`, string(org), sinkID).Scan(&enabled, &lastErr)
	})
	if enabled || !strings.Contains(lastErr, "500") {
		t.Fatalf("enabled=%v err=%q", enabled, lastErr)
	}
	evs, _ := ap.List(ctx, audit.Filter{Action: "audit_sink.failing"})
	if len(evs) != 1 {
		t.Fatal("sink failure not audited")
	}
	// The api login cannot drain the cross-org outbox.
	if _, err := (&audit.Exporter{DB: db}).Drain(context.Background(), 10); err == nil {
		t.Fatal("api login claimed the outbox")
	}
}

func TestWebhookURLCheck(t *testing.T) {
	ctx := context.Background()
	for _, u := range []string{"http://example.com/x", "https://127.0.0.1/x", "https://169.254.169.254/latest", "https://10.1.2.3/",
		"https://[::1]/", "https://localhost/", "https://user:pw@example.com/", "https://metadata.google.internal/", "https://[fd00:ec2::254]/",
		"https://8.8.8.8/hook?dd-api-key=secret", "https://8.8.8.8/hook?", "https://[2002:a00:1::]/", "https://[64:ff9b:1::a00:1]/"} {
		if err := audit.CheckWebhookURL(ctx, u); err == nil {
			t.Errorf("%s accepted", u)
		}
	}
	if err := audit.CheckWebhookURL(ctx, "https://8.8.8.8/hook"); err != nil {
		t.Errorf("public IP refused: %v", err)
	}
	// Datadog and Splunk HEC get the sink secret in their auth header.
	hdr := make(chan http.Header, 2)
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hdr <- r.Header.Clone() }))
	defer hs.Close()
	for _, c := range []struct{ format, key, want string }{{"datadog", "DD-API-KEY", "s3cret-s3cret-s3"}, {"splunk_hec", "Authorization", "Splunk s3cret-s3cret-s3"}} {
		wh := &audit.Webhook{URL: hs.URL, Format: c.format, Secret: "s3cret-s3cret-s3", Client: audit.SafeClient(true)}
		if err := wh.Deliver(ctx, "o", []audit.Stored{{}}); err != nil {
			t.Fatal(err)
		}
		if h := <-hdr; h.Get(c.key) != c.want {
			t.Errorf("%s: %s = %q", c.format, c.key, h.Get(c.key))
		}
	}
	// The safe client refuses to connect to loopback even if a URL got through.
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	wh := &audit.Webhook{URL: srv.URL, Secret: "x", Client: audit.SafeClient(false)}
	if err := wh.Deliver(ctx, "o", []audit.Stored{{}}); err == nil {
		t.Fatal("safe client connected to loopback")
	}
}

func atoi(s string) int64 {
	var n int64
	for _, c := range s {
		n = n*10 + int64(c-'0')
	}
	return n
}
