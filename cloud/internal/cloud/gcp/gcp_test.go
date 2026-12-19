// SPDX-License-Identifier: Apache-2.0

package gcp

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud/cloudtest"
)

// fakeGoogle implements the slice of GCS, Secret Manager, Cloud KMS, Pub/Sub
// and IAM Credentials that the provider calls.
type fakeGoogle struct {
	t  *testing.T
	mu sync.Mutex

	objects   map[string][]byte
	meta      map[string]map[string]any
	authOf    map[string]string // object -> bearer used to write it
	secrets   map[string]string
	wrapped   map[string][2]string // ciphertext -> plaintext, aad
	subs      map[string][]*psMsg
	n         int
	tokenUsed []string
}

type psMsg struct {
	id, data, ack string
	out           bool
}

func newFake(t *testing.T) *fakeGoogle {
	return &fakeGoogle{t: t, objects: map[string][]byte{}, meta: map[string]map[string]any{}, authOf: map[string]string{},
		secrets: map[string]string{}, wrapped: map[string][2]string{}, subs: map[string][]*psMsg{}}
}

func (f *fakeGoogle) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	auth := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if auth == "" {
		http.Error(w, `{"error":{"message":"no auth"}}`, 401)
		return
	}
	p := r.URL.EscapedPath()
	jsonOut := func(v any) { w.Header().Set("Content-Type", "application/json"); json.NewEncoder(w).Encode(v) }
	var in map[string]any
	if r.Header.Get("Content-Type") == "application/json" {
		json.NewDecoder(r.Body).Decode(&in)
	}
	switch {
	case strings.HasPrefix(p, "/upload/storage/v1/b/"):
		bucket := strings.TrimSuffix(strings.TrimPrefix(p, "/upload/storage/v1/b/"), "/o")
		_, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		mr := multipart.NewReader(r.Body, params["boundary"])
		part, _ := mr.NextPart()
		var meta map[string]any
		json.NewDecoder(part).Decode(&meta)
		part, _ = mr.NextPart()
		data, _ := io.ReadAll(part)
		k := bucket + "/" + meta["name"].(string)
		f.objects[k], f.meta[k], f.authOf[k] = data, meta, auth
		jsonOut(map[string]string{"name": meta["name"].(string)})
	case strings.HasPrefix(p, "/storage/v1/b/") && strings.Contains(p, "/o/"):
		rest := strings.TrimPrefix(p, "/storage/v1/b/")
		bucket, enc, _ := strings.Cut(rest, "/o/")
		name, _ := url.PathUnescape(enc)
		b, ok := f.objects[bucket+"/"+name]
		if !ok {
			http.Error(w, `{"error":{"message":"No such object"}}`, 404)
			return
		}
		w.Write(b)
	case strings.HasPrefix(p, "/storage/v1/b/") && strings.HasSuffix(p, "/o"):
		bucket := strings.TrimSuffix(strings.TrimPrefix(p, "/storage/v1/b/"), "/o")
		prefix := r.URL.Query().Get("prefix")
		var names []string
		for k := range f.objects {
			b, n, _ := strings.Cut(k, "/")
			if b == bucket && strings.HasPrefix(n, prefix) {
				names = append(names, n)
			}
		}
		slices.Sort(names)
		start := 0
		fmt.Sscan(r.URL.Query().Get("pageToken"), &start)
		out := map[string]any{}
		if start < len(names) {
			out["items"] = []map[string]string{{"name": names[start]}}
		}
		if start+1 < len(names) {
			out["nextPageToken"] = fmt.Sprint(start + 1)
		}
		jsonOut(out)
	case strings.HasPrefix(p, "/v1/projects/") && strings.HasSuffix(p, ":access"):
		name := strings.TrimSuffix(strings.TrimPrefix(p, "/v1/"), "/versions/latest:access")
		v, ok := f.secrets[name]
		if !ok {
			http.Error(w, `{"error":{"message":"Secret not found"}}`, 404)
			return
		}
		jsonOut(map[string]any{"payload": map[string]string{"data": base64.StdEncoding.EncodeToString([]byte(v))}})
	case strings.HasSuffix(p, ":encrypt"):
		id := make([]byte, 16)
		rand.Read(id)
		f.wrapped[hex.EncodeToString(id)] = [2]string{in["plaintext"].(string), in["additionalAuthenticatedData"].(string)}
		jsonOut(map[string]string{"ciphertext": base64.StdEncoding.EncodeToString([]byte(hex.EncodeToString(id)))})
	case strings.HasSuffix(p, ":decrypt"):
		c, _ := base64.StdEncoding.DecodeString(in["ciphertext"].(string))
		e, ok := f.wrapped[string(c)]
		if !ok || e[1] != in["additionalAuthenticatedData"] {
			http.Error(w, `{"error":{"message":"Decryption failed"}}`, 400)
			return
		}
		jsonOut(map[string]string{"plaintext": e[0]})
	case strings.HasSuffix(p, ":publish"):
		sub := strings.Replace(strings.TrimSuffix(p, ":publish"), "/topics/", "/subscriptions/", 1)
		for _, m := range in["messages"].([]any) {
			f.n++
			f.subs[sub] = append(f.subs[sub], &psMsg{id: fmt.Sprint(f.n), data: m.(map[string]any)["data"].(string)})
		}
		jsonOut(map[string]any{})
	case strings.HasSuffix(p, ":pull"):
		sub := strings.TrimSuffix(p, ":pull")
		max := int(in["maxMessages"].(float64))
		var rm []map[string]any
		for _, m := range f.subs[sub] {
			if len(rm) == max {
				break
			}
			if !m.out {
				f.n++
				m.out, m.ack = true, fmt.Sprint("ack", f.n)
				rm = append(rm, map[string]any{"ackId": m.ack, "message": map[string]string{"messageId": m.id, "data": m.data}})
			}
		}
		jsonOut(map[string]any{"receivedMessages": rm})
	case strings.HasSuffix(p, ":acknowledge"):
		sub := strings.TrimSuffix(p, ":acknowledge")
		ids := in["ackIds"].([]any)
		f.subs[sub] = slices.DeleteFunc(f.subs[sub], func(m *psMsg) bool { return m.ack == ids[0].(string) })
		jsonOut(map[string]any{})
	case strings.HasSuffix(p, ":generateAccessToken"):
		f.tokenUsed = append(f.tokenUsed, p)
		jsonOut(map[string]any{"accessToken": "impersonated", "expireTime": time.Now().Add(time.Hour).Format(time.RFC3339)})
	default:
		f.t.Errorf("unexpected %s %s", r.Method, p)
		http.Error(w, "{}", 500)
	}
}

func (f *fakeGoogle) redeliver() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, ms := range f.subs {
		for _, m := range ms {
			m.out = false
		}
	}
}

func newProvider(t *testing.T) (cloud.Provider, *fakeGoogle) {
	f := newFake(t)
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	ep := Endpoints{Metadata: srv.URL, Storage: srv.URL, SecretManager: srv.URL, KMS: srv.URL, PubSub: srv.URL, IAMCredentials: srv.URL}
	p := NewWithConfig(Config{
		Project: "proj", KMSKey: "projects/proj/locations/us/keyRings/r/cryptoKeys/cell", QueuePrefix: "nd-",
		Endpoints: ep, Token: func(context.Context) (string, error) { return "test-token", nil },
	})
	return p, f
}

func TestConformance(t *testing.T) {
	p, f := newProvider(t)
	f.secrets["projects/proj/secrets/nd-db-api"] = "postgres://u:p@/niceday"
	t.Run("objects", func(t *testing.T) { cloudtest.ObjectStore(t, p.Objects, "audit") })
	t.Run("secrets", func(t *testing.T) { cloudtest.Secrets(t, p.Secrets, "nd-db-api", []byte("postgres://u:p@/niceday")) })
	t.Run("kms", func(t *testing.T) { cloudtest.KMS(t, p.KMS) })
	t.Run("queue", func(t *testing.T) { cloudtest.Queue(t, p.Queue, "audit-export", f.redeliver) })
}

func TestRetentionAndImpersonation(t *testing.T) {
	p, f := newProvider(t)
	ctx := context.Background()
	until := time.Date(2033, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := p.Objects.Put(ctx, "audit", "k", strings.NewReader("x"), cloud.PutOptions{RetainUntil: until}); err != nil {
		t.Fatal(err)
	}
	ret := f.meta["audit/k"]["retention"].(map[string]any)
	if ret["mode"] != "Locked" || ret["retainUntilTime"] != "2033-01-01T00:00:00Z" {
		t.Fatalf("retention = %v", ret)
	}
	if err := p.Objects.Put(ctx, "cust", "k", strings.NewReader("x"), cloud.PutOptions{AssumeRole: "../evil"}); err == nil {
		t.Fatal("bad service account accepted")
	}
	sa := "export@customer-proj.iam.gserviceaccount.com"
	if err := p.Objects.Put(ctx, "cust", "k", strings.NewReader("x"), cloud.PutOptions{AssumeRole: sa}); err != nil {
		t.Fatal(err)
	}
	if f.authOf["cust/k"] != "impersonated" {
		t.Fatalf("customer object written with %q", f.authOf["cust/k"])
	}
	if len(f.tokenUsed) != 1 || !strings.Contains(f.tokenUsed[0], url.PathEscape(sa)) {
		t.Fatalf("generateAccessToken calls = %v", f.tokenUsed)
	}
}

func TestSecretNameValidationAndErrors(t *testing.T) {
	p, _ := newProvider(t)
	if _, err := p.Secrets.Get(context.Background(), "a/../b"); err == nil {
		t.Fatal("path in secret name accepted")
	}
	_, err := p.Queue.Receive(context.Background(), "x/y", 1)
	if err == nil {
		t.Fatal("bad topic accepted")
	}
	bin := []byte{0, 0xff, '\n'}
	p.Queue.Send(context.Background(), "bin", bin)
	ms, err := p.Queue.Receive(context.Background(), "bin", 5)
	if err != nil || len(ms) != 1 || !bytes.Equal(ms[0].Body, bin) {
		t.Fatalf("binary = %v %v", ms, err)
	}
}

func TestMetadataToken(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Metadata-Flavor") != "Google" {
			http.Error(w, "", 403)
			return
		}
		calls++
		fmt.Fprint(w, `{"access_token":"meta-tok","expires_in":3599}`)
	}))
	defer srv.Close()
	tok := metadataToken(srv.Client(), srv.URL)
	for range 3 {
		if v, err := tok(context.Background()); err != nil || v != "meta-tok" {
			t.Fatalf("token = %q, %v", v, err)
		}
	}
	if calls != 1 {
		t.Fatalf("metadata calls = %d, want 1 (cached)", calls)
	}
}
