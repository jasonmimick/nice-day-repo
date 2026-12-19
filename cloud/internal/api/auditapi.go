// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"crypto/rand"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/audit"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/rbac"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/store"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

func (a *API) listAudit(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	if !p.Can(rbac.ReadAudit, "") {
		a.fail(w, r, forbidden())
		return
	}
	q := r.URL.Query()
	limit, err := limitOf(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	f := audit.Filter{Action: q.Get("action"), ActorType: q.Get("actor_type"), Limit: limit + 1}
	format := q.Get("format")
	if format == "csv" {
		f.Limit = 1001 // CSV export: newest 1,000 per page; follow next_cursor via header
	} else if format != "" && format != "json" {
		a.fail(w, r, invalid("format must be json or csv"))
		return
	}
	if c, err := decCursor(r); err != nil {
		a.fail(w, r, err)
		return
	} else if c != "" {
		if f.Before, err = strconv.ParseInt(c, 10, 64); err != nil || f.Before < 1 {
			a.fail(w, r, invalid("bad cursor"))
			return
		}
	}
	for _, t := range []struct {
		k   string
		dst *time.Time
	}{{"from", &f.From}, {"to", &f.To}} {
		if s := q.Get(t.k); s != "" {
			v, err := time.Parse(time.RFC3339, s)
			if err != nil {
				a.fail(w, r, invalid(t.k+" must be RFC 3339"))
				return
			}
			*t.dst = v
		}
	}
	if slug := q.Get("fleet"); slug != "" {
		err := a.c.DB.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
			var id string
			err := tx.QueryRow(ctx, `SELECT id::text FROM fleets WHERE org_id = $1 AND slug = $2`, string(tx.Org()), slug).Scan(&id)
			f.Fleet = tenant.FleetID(id)
			return err
		})
		if err != nil {
			a.fail(w, r, err)
			return
		}
	}
	evs, err := a.c.Audit.List(r.Context(), f)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	next := ""
	if len(evs) > f.Limit-1 {
		evs = evs[:f.Limit-1]
		next = encCursor(strconv.FormatInt(evs[len(evs)-1].Seq, 10))
	}
	org := p.Org
	if format == "csv" {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="audit.csv"`)
		if next != "" {
			w.Header().Set("X-Next-Cursor", next)
		}
		cw := csv.NewWriter(w)
		cw.Write([]string{"seq", "id", "time", "actor_type", "actor_id", "actor_label", "action", "target_type", "target_id",
			"fleet_id", "data", "ip", "user_agent", "prev_hash", "hash"})
		for _, s := range evs {
			e := audit.Wire(org, s)
			d, _ := json.Marshal(e.Data)
			cw.Write([]string{strconv.FormatInt(e.Seq, 10), e.ID, e.Time.Format(time.RFC3339Nano), e.Actor.Type, e.Actor.ID,
				csvSafe(e.Actor.Label), e.Action, e.Target.Type, e.Target.ID, e.Fleet, csvSafe(string(d)), e.IP, csvSafe(e.UserAgent),
				e.PrevHash, e.Hash})
		}
		cw.Flush()
		return
	}
	items := make([]audit.WireEvent, 0, len(evs))
	for _, s := range evs {
		items = append(items, audit.Wire(org, s))
	}
	writeJSON(w, 200, struct {
		Items      []audit.WireEvent `json:"items"`
		NextCursor string            `json:"next_cursor,omitempty"`
	}{items, next})
}

// csvSafe stops spreadsheet formula injection from user-controlled fields.
func csvSafe(s string) string {
	if s != "" && (s[0] == '=' || s[0] == '+' || s[0] == '-' || s[0] == '@' || s[0] == '\t' || s[0] == '\r') {
		return "'" + s
	}
	return s
}

func (a *API) verifyAudit(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	if !p.Can(rbac.ReadAudit, "") {
		a.fail(w, r, forbidden())
		return
	}
	q := r.URL.Query()
	var from, to int64
	var err error
	if s := q.Get("from_seq"); s != "" {
		if from, err = strconv.ParseInt(s, 10, 64); err != nil || from < 1 {
			a.fail(w, r, invalid("from_seq must be >= 1"))
			return
		}
	}
	if s := q.Get("to_seq"); s != "" {
		if to, err = strconv.ParseInt(s, 10, 64); err != nil || to < 1 {
			a.fail(w, r, invalid("to_seq must be >= 1"))
			return
		}
	}
	res, err := a.c.Audit.Verify(r.Context(), from, to)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	out := map[string]any{"ok": res.OK, "from_seq": res.From, "to_seq": res.To, "head_hash": hex.EncodeToString(res.HeadHash[:])}
	if !res.OK {
		out["first_bad_seq"] = res.FirstBadSeq
	}
	writeJSON(w, 200, out)
}

// --- sinks -------------------------------------------------------------------

type sinkOut struct {
	ID            string         `json:"id"`
	Kind          string         `json:"kind"`
	Config        map[string]any `json:"config"`
	ExternalID    string         `json:"external_id,omitempty"`
	VerifyToken   string         `json:"verify_token,omitempty"`
	Verified      bool           `json:"verified"`
	Enabled       bool           `json:"enabled"`
	ExportedSeq   int64          `json:"exported_seq"`
	LastSuccessAt *time.Time     `json:"last_success_at,omitempty"`
	LastError     string         `json:"last_error,omitempty"`
}

const sinkSelect = `SELECT id::text, kind, config, enabled, exported_seq, last_success_at, coalesce(last_error, ''), verified_at
	FROM audit_sinks`

func scanSink(row interface{ Scan(...any) error }) (sinkOut, error) {
	var s sinkOut
	var cfg []byte
	var ok, ver *time.Time
	if err := row.Scan(&s.ID, &s.Kind, &cfg, &s.Enabled, &s.ExportedSeq, &ok, &s.LastError, &ver); err != nil {
		return s, err
	}
	json.Unmarshal(cfg, &s.Config)
	if v, ok := s.Config["external_id"].(string); ok {
		s.ExternalID = v
		delete(s.Config, "external_id")
	}
	if v, ok := s.Config["verify_token"].(string); ok {
		s.VerifyToken = v
		delete(s.Config, "verify_token")
	}
	s.LastSuccessAt = ptrTime(ok)
	s.Verified = ver != nil || s.Kind == "webhook" || s.Kind == "s3" // s3: external id; webhook: signed
	return s, nil
}

func (a *API) listSinks(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	if !p.Can(rbac.ReadSinks, "") {
		a.fail(w, r, forbidden())
		return
	}
	out := struct {
		Items []sinkOut `json:"items"`
	}{Items: []sinkOut{}}
	err := a.c.DB.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		rows, err := tx.Query(ctx, sinkSelect+` WHERE org_id = $1 ORDER BY created_at`, string(tx.Org()))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			s, err := scanSink(rows)
			if err != nil {
				return err
			}
			out.Items = append(out.Items, s)
		}
		return rows.Err()
	})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, 200, out)
}

var (
	bucketRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,221}[a-z0-9]$`)
	prefixRe = regexp.MustCompile(`^[A-Za-z0-9._/=-]{0,256}$`)
	roleRe   = regexp.MustCompile(`^arn:aws[a-z-]*:iam::[0-9]{12}:role/[A-Za-z0-9+=,.@_/-]{1,512}$`)
	regionRe = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[0-9]$`)
	acctRe   = regexp.MustCompile(`^[a-z0-9]{3,24}$`)
)

func str(m map[string]any, k string) string { s, _ := m[k].(string); return s }

// sinkConfig validates and normalizes the config for kind; only known keys
// are kept, so nothing secret can be smuggled into config.
func sinkConfig(kind string, in map[string]any) (map[string]any, error) {
	out := map[string]any{}
	prefix := str(in, "prefix")
	if !prefixRe.MatchString(prefix) {
		return nil, invalid("prefix may contain only letters, digits and ._/=-")
	}
	switch kind {
	case "s3":
		if !bucketRe.MatchString(str(in, "bucket")) || !roleRe.MatchString(str(in, "role_arn")) ||
			(str(in, "region") != "" && !regionRe.MatchString(str(in, "region"))) {
			return nil, invalid("s3 needs bucket, role_arn and an optional region")
		}
		out["bucket"], out["role_arn"], out["region"] = str(in, "bucket"), str(in, "role_arn"), str(in, "region")
	case "gcs":
		if !bucketRe.MatchString(str(in, "bucket")) {
			return nil, invalid("gcs needs bucket")
		}
		out["bucket"] = str(in, "bucket")
	case "azblob":
		if !acctRe.MatchString(str(in, "account")) || !bucketRe.MatchString(str(in, "container")) {
			return nil, invalid("azblob needs account and container")
		}
		out["account"], out["container"] = str(in, "account"), str(in, "container")
	case "webhook":
		f := str(in, "format")
		if f == "" {
			f = "json"
		}
		if f != "json" && f != "splunk_hec" && f != "datadog" {
			return nil, invalid("format must be json, splunk_hec or datadog")
		}
		out["url"], out["format"] = str(in, "url"), f
		return out, nil
	default:
		return nil, invalid("kind must be s3, gcs, azblob or webhook")
	}
	out["prefix"] = prefix
	return out, nil
}

func randToken(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func (a *API) createSink(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	if !p.Can(rbac.WriteSinks, "") {
		a.fail(w, r, forbidden())
		return
	}
	var in struct {
		Kind   string         `json:"kind"`
		Config map[string]any `json:"config"`
		Secret string         `json:"secret"`
	}
	if !decode(w, r, &in, true) {
		return
	}
	cfg, err := sinkConfig(in.Kind, in.Config)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if in.Kind == "webhook" {
		if err := a.c.WebhookCheck(r.Context(), str(cfg, "url")); err != nil {
			a.fail(w, r, invalid("url must be https to a public address"))
			return
		}
		if len(in.Secret) < 16 {
			a.fail(w, r, invalid("webhook sinks need a secret of at least 16 characters"))
			return
		}
		if a.c.KMS == nil {
			a.fail(w, r, &httpErr{http.StatusNotImplemented, "not_implemented", "no KMS configured for webhook secrets"})
			return
		}
	} else if in.Secret != "" {
		a.fail(w, r, invalid("secret is only for webhook sinks"))
		return
	}
	switch in.Kind {
	case "s3":
		cfg["external_id"] = "nd-" + randToken(16)
	case "gcs", "azblob":
		cfg["verify_token"] = "nd-verify-" + randToken(16)
	}
	var out sinkOut
	err = a.c.DB.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		id := store.NewUUID()
		org := string(tx.Org())
		var ct []byte
		if in.Kind == "webhook" {
			var err error
			// aad binds the ciphertext to this org and row.
			if ct, err = a.c.KMS.Encrypt(ctx, []byte(in.Secret), []byte("audit_sinks:"+org+":"+id)); err != nil {
				return err
			}
		}
		cb, _ := json.Marshal(cfg)
		if _, err := tx.Exec(ctx, `INSERT INTO audit_sinks (id, org_id, kind, config, secret_ciphertext) VALUES ($1, $2, $3, $4::jsonb, $5)`,
			id, org, in.Kind, string(cb), ct); err != nil {
			return err
		}
		logCfg := map[string]any{}
		for k, v := range cfg {
			if k != "verify_token" {
				logCfg[k] = v
			}
		}
		if _, err := a.c.Audit.Append(ctx, tx, a.event(r, p, "audit_sink.create", "audit_sink", id, "",
			map[string]any{"kind": in.Kind, "config": logCfg})); err != nil {
			return err
		}
		var err error
		out, err = scanSink(tx.QueryRow(ctx, sinkSelect+` WHERE org_id = $1 AND id = $2`, org, id))
		return err
	})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, 201, out)
}

func (a *API) deleteSink(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	if !p.Can(rbac.WriteSinks, "") {
		a.fail(w, r, forbidden())
		return
	}
	id := r.PathValue("sink")
	if !store.ValidUUID(id) {
		a.fail(w, r, notFound())
		return
	}
	err := a.c.DB.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		n, err := tx.Exec(ctx, `DELETE FROM audit_sinks WHERE org_id = $1 AND id = $2`, string(tx.Org()), id)
		if err != nil {
			return err
		}
		if n == 0 {
			return notFound()
		}
		_, err = a.c.Audit.Append(ctx, tx, a.event(r, p, "audit_sink.delete", "audit_sink", id, "", nil))
		return err
	})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// SinkTester delivers a test event to one sink (implemented by the worker).
type SinkTester interface {
	TestSink(ctx context.Context, sinkID string) error
}

// testSink needs WriteSinks; the delivery itself is done by Tester.
func (a *API) testSink(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	if !p.Can(rbac.WriteSinks, "") {
		a.fail(w, r, forbidden())
		return
	}
	id := r.PathValue("sink")
	if !store.ValidUUID(id) {
		a.fail(w, r, notFound())
		return
	}
	err := a.c.DB.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		var x string
		return tx.QueryRow(ctx, `SELECT id::text FROM audit_sinks WHERE org_id = $1 AND id = $2`, string(tx.Org()), id).Scan(&x)
	})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if a.c.Tester == nil {
		writeJSON(w, 200, map[string]any{"ok": false, "error": "sink testing is not configured on this server"})
		return
	}
	if err := a.c.Tester.TestSink(r.Context(), id); err != nil {
		msg := err.Error()
		if errors.Is(err, audit.ErrUnsafeURL) {
			msg = "url must be https to a public address"
		}
		writeJSON(w, 200, map[string]any{"ok": false, "error": msg})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
