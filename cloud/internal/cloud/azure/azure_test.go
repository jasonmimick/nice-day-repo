// SPDX-License-Identifier: Apache-2.0

package azure

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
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

type fakeAzure struct {
	t   *testing.T
	url string
	mu  sync.Mutex

	blobs    map[string][]byte
	headers  map[string]http.Header
	authOf   map[string]string
	secrets  map[string]string
	wrapped  map[string]string // wrapped -> plaintext (b64url)
	queues   map[string][]*sbMsg
	n        int
	resource []string
}

type sbMsg struct {
	id, lock string
	body     []byte
	locked   bool
}

func (f *fakeAzure) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	auth := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if auth == "" {
		http.Error(w, "", 401)
		return
	}
	p := r.URL.EscapedPath()
	body, _ := io.ReadAll(r.Body)
	var in map[string]string
	json.Unmarshal(body, &in)
	out := func(v any) { json.NewEncoder(w).Encode(v) }
	switch {
	case strings.HasPrefix(p, "/blob/"):
		if r.Header.Get("x-ms-version") == "" {
			f.t.Error("missing x-ms-version")
		}
		rest := strings.TrimPrefix(p, "/blob/") // account/container[/key...]
		parts := strings.SplitN(rest, "/", 3)
		cont := parts[0] + "/" + parts[1]
		if len(parts) == 2 && r.URL.Query().Get("comp") == "list" {
			prefix := r.URL.Query().Get("prefix")
			var names []string
			for k := range f.blobs {
				if c, n, _ := strings.Cut(strings.TrimPrefix(k, parts[0]+"/"), "/"); c == parts[1] && strings.HasPrefix(n, prefix) {
					names = append(names, n)
				}
			}
			slices.Sort(names)
			start := 0
			fmt.Sscan(r.URL.Query().Get("marker"), &start)
			fmt.Fprint(w, "<EnumerationResults><Blobs>")
			if start < len(names) {
				fmt.Fprintf(w, "<Blob><Name>%s</Name></Blob>", names[start])
			}
			fmt.Fprint(w, "</Blobs><NextMarker>")
			if start+1 < len(names) {
				fmt.Fprint(w, start+1)
			}
			fmt.Fprint(w, "</NextMarker></EnumerationResults>")
			return
		}
		key, _ := url.PathUnescape(parts[2])
		k := cont + "/" + key
		switch r.Method {
		case http.MethodPut:
			if r.Header.Get("x-ms-blob-type") != "BlockBlob" {
				http.Error(w, "", 400)
				return
			}
			f.blobs[k], f.headers[k], f.authOf[k] = body, r.Header.Clone(), auth
			w.WriteHeader(201)
		case http.MethodGet:
			b, ok := f.blobs[k]
			if !ok {
				http.Error(w, "<Error><Message>The specified blob does not exist.</Message></Error>", 404)
				return
			}
			w.Write(b)
		}
	case strings.HasPrefix(p, "/secrets/"):
		v, ok := f.secrets[strings.TrimPrefix(p, "/secrets/")]
		if !ok {
			http.Error(w, `{"error":{"message":"SecretNotFound"}}`, 404)
			return
		}
		out(map[string]string{"value": v})
	case p == "/keys/cell/wrapkey":
		id := make([]byte, 16)
		rand.Read(id)
		f.wrapped[hex.EncodeToString(id)] = in["value"]
		out(map[string]string{"kid": f.url + "/keys/cell/v1", "value": b64u.EncodeToString([]byte(hex.EncodeToString(id)))})
	case p == "/keys/cell/v1/unwrapkey":
		wk, _ := b64u.DecodeString(in["value"])
		pt, ok := f.wrapped[string(wk)]
		if !ok {
			http.Error(w, `{"error":{"message":"bad"}}`, 400)
			return
		}
		out(map[string]string{"value": pt})
	case strings.HasPrefix(p, "/sb/"):
		rest := strings.TrimPrefix(p, "/sb/")
		q, tail, _ := strings.Cut(rest, "/")
		switch {
		case r.Method == http.MethodPost && tail == "messages":
			f.n++
			f.queues[q] = append(f.queues[q], &sbMsg{id: fmt.Sprint("m", f.n), body: body})
			w.WriteHeader(201)
		case r.Method == http.MethodPost && tail == "messages/head":
			for _, m := range f.queues[q] {
				if !m.locked {
					f.n++
					m.locked, m.lock = true, fmt.Sprintf("00000000-0000-0000-0000-%012d", f.n)
					bp, _ := json.Marshal(map[string]string{"MessageId": m.id, "LockToken": m.lock})
					w.Header().Set("BrokerProperties", string(bp))
					w.WriteHeader(201)
					w.Write(m.body)
					return
				}
			}
			w.WriteHeader(204)
		case r.Method == http.MethodDelete:
			seg := strings.Split(tail, "/") // messages/id/lock
			f.queues[q] = slices.DeleteFunc(f.queues[q], func(m *sbMsg) bool { return m.id == seg[1] && m.lock == seg[2] })
			w.WriteHeader(200)
		}
	default:
		f.t.Errorf("unexpected %s %s", r.Method, p)
		http.Error(w, "", 500)
	}
}

func (f *fakeAzure) redeliver() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, ms := range f.queues {
		for _, m := range ms {
			m.locked = false
		}
	}
}

func newProvider(t *testing.T) (cloud.Provider, *fakeAzure) {
	f := &fakeAzure{t: t, blobs: map[string][]byte{}, headers: map[string]http.Header{}, authOf: map[string]string{},
		secrets: map[string]string{}, wrapped: map[string]string{}, queues: map[string][]*sbMsg{}}
	srv := httptest.NewTLSServer(f)
	t.Cleanup(srv.Close)
	f.url = srv.URL
	p, err := NewWithConfig(Config{
		StorageAccount: "ndaudit", VaultURL: srv.URL, KMSKey: srv.URL + "/keys/cell", QueuePrefix: "nd-",
		BlobURL: func(a string) string { return srv.URL + "/blob/" + a }, ServiceBusURL: srv.URL + "/sb",
		HTTP: srv.Client(),
		Token: func(_ context.Context, res, id string) (string, error) {
			f.mu.Lock()
			f.resource = append(f.resource, res)
			f.mu.Unlock()
			return "tok:" + id, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return p, f
}

func TestConformance(t *testing.T) {
	p, f := newProvider(t)
	f.secrets["niceday-db-api"] = "postgres://u:p@h/niceday"
	t.Run("objects", func(t *testing.T) { cloudtest.ObjectStore(t, p.Objects, "audit") })
	t.Run("secrets", func(t *testing.T) {
		cloudtest.Secrets(t, p.Secrets, "niceday-db-api", []byte("postgres://u:p@h/niceday"))
	})
	t.Run("kms", func(t *testing.T) { cloudtest.KMS(t, p.KMS) })
	t.Run("queue", func(t *testing.T) { cloudtest.Queue(t, p.Queue, "audit-export", f.redeliver) })
}

func TestImmutabilityAndIdentity(t *testing.T) {
	p, f := newProvider(t)
	ctx := context.Background()
	until := time.Date(2033, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := p.Objects.Put(ctx, "audit", "a/b", strings.NewReader("x"), cloud.PutOptions{RetainUntil: until, ContentType: "application/json"}); err != nil {
		t.Fatal(err)
	}
	h := f.headers["ndaudit/audit/a/b"]
	if h.Get("x-ms-immutability-policy-mode") != "Locked" || h.Get("x-ms-immutability-policy-until-date") != "Sat, 01 Jan 2033 00:00:00 GMT" {
		t.Fatalf("immutability headers = %v", h)
	}
	if err := p.Objects.Put(ctx, "cust/exports", "k", strings.NewReader("x"), cloud.PutOptions{AssumeRole: "not-a-guid"}); err == nil {
		t.Fatal("bad client id accepted")
	}
	id := "11111111-2222-3333-4444-555555555555"
	if err := p.Objects.Put(ctx, "custacct/exports", "k", strings.NewReader("x"), cloud.PutOptions{AssumeRole: id}); err != nil {
		t.Fatal(err)
	}
	if f.authOf["custacct/exports/k"] != "tok:"+id {
		t.Fatalf("customer blob written as %q", f.authOf["custacct/exports/k"])
	}
	for _, b := range []string{"UPPER", "a/b/c", "x", "acct/../etc"} {
		if err := p.Objects.Put(ctx, b, "k", strings.NewReader("x"), cloud.PutOptions{}); err == nil {
			t.Errorf("bucket %q accepted", b)
		}
	}
}

func TestKMSRefusesOtherKeys(t *testing.T) {
	p, _ := newProvider(t)
	ctx := context.Background()
	c, err := p.KMS.Encrypt(ctx, []byte("s"), []byte("a"))
	if err != nil {
		t.Fatal(err)
	}
	// A version that tries to escape the key path is rejected before any call.
	bad := bytes.Replace(c, []byte("v1\x00"), []byte("..\x00"), 1)
	if _, err := p.KMS.Decrypt(ctx, bad, []byte("a")); err == nil {
		t.Fatal("path in key version accepted")
	}
	if _, err := NewWithConfig(Config{VaultURL: "https://v", KMSKey: "http://v/keys/k"}); err == nil {
		t.Fatal("non-https key accepted")
	}
}

func TestSecretNames(t *testing.T) {
	p, _ := newProvider(t)
	for _, n := range []string{"a/b", "../x", "a_b", ""} {
		if _, err := p.Secrets.Get(context.Background(), n); err == nil {
			t.Errorf("secret name %q accepted", n)
		}
	}
}
