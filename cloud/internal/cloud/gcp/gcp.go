// SPDX-License-Identifier: Apache-2.0

package gcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud/internal/envelope"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud/internal/rest"
)

// Endpoints are the API base URLs (overridden in tests).
type Endpoints struct {
	Metadata       string // http://metadata.google.internal
	Storage        string // https://storage.googleapis.com
	SecretManager  string // https://secretmanager.googleapis.com
	KMS            string // https://cloudkms.googleapis.com
	PubSub         string // https://pubsub.googleapis.com
	IAMCredentials string // https://iamcredentials.googleapis.com
}

// DefaultEndpoints are Google's public endpoints.
var DefaultEndpoints = Endpoints{
	Metadata:       "http://metadata.google.internal",
	Storage:        "https://storage.googleapis.com",
	SecretManager:  "https://secretmanager.googleapis.com",
	KMS:            "https://cloudkms.googleapis.com",
	PubSub:         "https://pubsub.googleapis.com",
	IAMCredentials: "https://iamcredentials.googleapis.com",
}

// Config names the resources the provider uses.
type Config struct {
	Project     string // NICEDAY_GCP_PROJECT
	KMSKey      string // NICEDAY_KMS_KEY: projects/.../cryptoKeys/...
	QueuePrefix string // NICEDAY_QUEUE_PREFIX
	Endpoints   Endpoints
	HTTP        *http.Client
	// Token overrides the metadata-server token (tests).
	Token rest.TokenFunc
}

// New builds the GCP provider from the environment.
func New(ctx context.Context) (cloud.Provider, error) {
	c := Config{
		Project:     os.Getenv("NICEDAY_GCP_PROJECT"),
		KMSKey:      os.Getenv("NICEDAY_KMS_KEY"),
		QueuePrefix: os.Getenv("NICEDAY_QUEUE_PREFIX"),
	}
	if c.Project == "" {
		return cloud.Provider{}, errors.New("gcp: NICEDAY_GCP_PROJECT is not set")
	}
	return NewWithConfig(c), nil
}

// NewWithConfig builds the provider from c.
func NewWithConfig(c Config) cloud.Provider {
	if c.Endpoints == (Endpoints{}) {
		c.Endpoints = DefaultEndpoints
	}
	if c.HTTP == nil {
		c.HTTP = &http.Client{Timeout: 60 * time.Second}
	}
	tok := c.Token
	if tok == nil {
		tok = metadataToken(c.HTTP, c.Endpoints.Metadata)
	}
	rc := &rest.Client{HTTP: c.HTTP, Token: tok}
	return cloud.Provider{
		Name:    "gcp",
		Objects: &ObjectStore{c: rc, ep: c.Endpoints, roles: map[string]*rest.Client{}},
		Secrets: &Secrets{c: rc, ep: c.Endpoints, project: c.Project, cache: &rest.TTLCache{TTL: 5 * time.Minute}},
		KMS:     &KMS{c: rc, ep: c.Endpoints, key: c.KMSKey},
		Queue:   &Queue{c: rc, ep: c.Endpoints, project: c.Project, prefix: c.QueuePrefix},
	}
}

func metadataToken(hc *http.Client, base string) rest.TokenFunc {
	ct := &rest.CachedToken{Fetch: func(ctx context.Context) (string, time.Time, error) {
		mc := &rest.Client{HTTP: hc, Header: http.Header{"Metadata-Flavor": {"Google"}}}
		var t struct {
			AccessToken string `json:"access_token"`
			ExpiresIn   int    `json:"expires_in"`
		}
		err := mc.JSON(ctx, "gcp metadata", http.MethodGet, base+"/computeMetadata/v1/instance/service-accounts/default/token", nil, &t)
		if err != nil {
			return "", time.Time{}, err
		}
		return t.AccessToken, time.Now().Add(time.Duration(t.ExpiresIn) * time.Second), nil
	}}
	return ct.Token
}

// ---------------------------------------------------------------- storage

// ObjectStore is Cloud Storage.
type ObjectStore struct {
	c  *rest.Client
	ep Endpoints

	mu    sync.Mutex
	roles map[string]*rest.Client
}

func (s *ObjectStore) client(o cloud.PutOptions) (*rest.Client, error) {
	if o.AssumeRole == "" {
		return s.c, nil
	}
	if !strings.HasSuffix(o.AssumeRole, ".iam.gserviceaccount.com") || strings.ContainsAny(o.AssumeRole, "/?#") {
		return nil, errors.New("gcp: AssumeRole must be a service account email")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.roles[o.AssumeRole]; ok {
		return c, nil
	}
	sa := o.AssumeRole
	ct := &rest.CachedToken{Fetch: func(ctx context.Context) (string, time.Time, error) {
		var out struct {
			AccessToken string    `json:"accessToken"`
			ExpireTime  time.Time `json:"expireTime"`
		}
		in := map[string]any{"scope": []string{"https://www.googleapis.com/auth/devstorage.read_write"}, "lifetime": "3600s"}
		err := s.c.JSON(ctx, "gcp iamcredentials", http.MethodPost,
			s.ep.IAMCredentials+"/v1/projects/-/serviceAccounts/"+url.PathEscape(sa)+":generateAccessToken", in, &out)
		return out.AccessToken, out.ExpireTime, err
	}}
	c := &rest.Client{HTTP: s.c.HTTP, Token: ct.Token}
	s.roles[sa] = c
	return c, nil
}

// Put uploads body as bucket/key in one multipart request.
func (s *ObjectStore) Put(ctx context.Context, bucket, key string, body io.Reader, o cloud.PutOptions) error {
	c, err := s.client(o)
	if err != nil {
		return err
	}
	meta := map[string]any{"name": key}
	if o.ContentType != "" {
		meta["contentType"] = o.ContentType
	}
	if !o.RetainUntil.IsZero() {
		meta["retention"] = map[string]string{"mode": "Locked", "retainUntilTime": o.RetainUntil.UTC().Format(time.RFC3339)}
	}
	mj, _ := json.Marshal(meta)
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	h := textproto.MIMEHeader{"Content-Type": {"application/json; charset=UTF-8"}}
	pw, _ := mw.CreatePart(h)
	pw.Write(mj)
	ct := o.ContentType
	if ct == "" {
		ct = "application/octet-stream"
	}
	pw, _ = mw.CreatePart(textproto.MIMEHeader{"Content-Type": {ct}})
	if _, err := io.Copy(pw, body); err != nil {
		return err
	}
	mw.Close()
	u := s.ep.Storage + "/upload/storage/v1/b/" + url.PathEscape(bucket) + "/o?uploadType=multipart"
	resp, err := c.Do(ctx, "gcs", http.MethodPost, u, &buf, http.Header{"Content-Type": {"multipart/related; boundary=" + mw.Boundary()}})
	if err != nil {
		return fmt.Errorf("gcp: put gs://%s/%s: %w", bucket, key, err)
	}
	resp.Body.Close()
	return nil
}

// Get reads bucket/key. Missing objects match fs.ErrNotExist.
func (s *ObjectStore) Get(ctx context.Context, bucket, key string) (io.ReadCloser, error) {
	u := s.ep.Storage + "/storage/v1/b/" + url.PathEscape(bucket) + "/o/" + url.PathEscape(key) + "?alt=media"
	resp, err := s.c.Do(ctx, "gcs", http.MethodGet, u, nil, nil)
	if err != nil {
		return nil, fmt.Errorf("gcp: get gs://%s/%s: %w", bucket, key, err)
	}
	return resp.Body, nil
}

// List returns the sorted object names under prefix.
func (s *ObjectStore) List(ctx context.Context, bucket, prefix string) ([]string, error) {
	keys := []string{}
	token := ""
	for {
		q := url.Values{"prefix": {prefix}, "fields": {"items(name),nextPageToken"}}
		if token != "" {
			q.Set("pageToken", token)
		}
		var out struct {
			Items []struct {
				Name string `json:"name"`
			} `json:"items"`
			NextPageToken string `json:"nextPageToken"`
		}
		if err := s.c.JSON(ctx, "gcs", http.MethodGet, s.ep.Storage+"/storage/v1/b/"+url.PathEscape(bucket)+"/o?"+q.Encode(), nil, &out); err != nil {
			return nil, fmt.Errorf("gcp: list gs://%s/%s: %w", bucket, prefix, err)
		}
		for _, it := range out.Items {
			keys = append(keys, it.Name)
		}
		if out.NextPageToken == "" {
			break
		}
		token = out.NextPageToken
	}
	slices.Sort(keys)
	return keys, nil
}

// ---------------------------------------------------------------- secrets

// Secrets is Secret Manager.
type Secrets struct {
	c       *rest.Client
	ep      Endpoints
	project string
	cache   *rest.TTLCache
}

// Get returns the latest version of secret name (a secret id in the project,
// or a full projects/.../secrets/... name).
func (s *Secrets) Get(ctx context.Context, name string) ([]byte, error) {
	if v, ok := s.cache.Get(name); ok {
		return v, nil
	}
	full := name
	if !strings.HasPrefix(name, "projects/") {
		if strings.ContainsAny(name, "/?#") {
			return nil, fmt.Errorf("gcp: invalid secret name %q", name)
		}
		full = "projects/" + s.project + "/secrets/" + name
	}
	if !strings.Contains(full, "/versions/") {
		full += "/versions/latest"
	}
	var out struct {
		Payload struct {
			Data string `json:"data"`
		} `json:"payload"`
	}
	if err := s.c.JSON(ctx, "secretmanager", http.MethodGet, s.ep.SecretManager+"/v1/"+full+":access", nil, &out); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("gcp: secret %s: %w", name, fs.ErrNotExist)
		}
		return nil, fmt.Errorf("gcp: secret %s: %w", name, err)
	}
	v, err := base64.StdEncoding.DecodeString(out.Payload.Data)
	if err != nil {
		return nil, fmt.Errorf("gcp: secret %s: bad payload encoding", name)
	}
	s.cache.Put(name, v)
	return v, nil
}

// -------------------------------------------------------------------- KMS

// KMS is envelope encryption under a Cloud KMS key.
type KMS struct {
	c   *rest.Client
	ep  Endpoints
	key string
}

func aadDigest(aad []byte) string {
	h := sha256.Sum256(append([]byte("niceday-envelope-v1\x00"), aad...))
	return base64.StdEncoding.EncodeToString(h[:])
}

// Encrypt seals plaintext bound to aad.
func (k *KMS) Encrypt(ctx context.Context, plaintext, aad []byte) ([]byte, error) {
	if k.key == "" {
		return nil, errors.New("gcp: NICEDAY_KMS_KEY is not set")
	}
	dk, err := envelope.NewKey()
	if err != nil {
		return nil, err
	}
	defer envelope.Zero(dk)
	var out struct {
		Ciphertext string `json:"ciphertext"`
	}
	in := map[string]string{"plaintext": base64.StdEncoding.EncodeToString(dk), "additionalAuthenticatedData": aadDigest(aad)}
	if err := k.c.JSON(ctx, "cloudkms", http.MethodPost, k.ep.KMS+"/v1/"+k.key+":encrypt", in, &out); err != nil {
		return nil, fmt.Errorf("gcp: wrap data key: %w", err)
	}
	w, err := base64.StdEncoding.DecodeString(out.Ciphertext)
	if err != nil {
		return nil, errors.New("gcp: bad KMS ciphertext encoding")
	}
	return envelope.Seal(dk, w, plaintext, aad)
}

// Decrypt opens ciphertext made by Encrypt with the same aad.
func (k *KMS) Decrypt(ctx context.Context, ciphertext, aad []byte) ([]byte, error) {
	if k.key == "" {
		return nil, errors.New("gcp: NICEDAY_KMS_KEY is not set")
	}
	w, err := envelope.Wrapped(ciphertext)
	if err != nil {
		return nil, err
	}
	var out struct {
		Plaintext string `json:"plaintext"`
	}
	in := map[string]string{"ciphertext": base64.StdEncoding.EncodeToString(w), "additionalAuthenticatedData": aadDigest(aad)}
	if err := k.c.JSON(ctx, "cloudkms", http.MethodPost, k.ep.KMS+"/v1/"+k.key+":decrypt", in, &out); err != nil {
		return nil, fmt.Errorf("gcp: unwrap data key: %w", err)
	}
	dk, err := base64.StdEncoding.DecodeString(out.Plaintext)
	if err != nil {
		return nil, errors.New("gcp: bad KMS plaintext encoding")
	}
	defer envelope.Zero(dk)
	return envelope.Open(dk, ciphertext, aad)
}

// ------------------------------------------------------------------ queue

// Queue is Pub/Sub with one topic and one subscription per Nice Day topic.
type Queue struct {
	c       *rest.Client
	ep      Endpoints
	project string
	prefix  string
}

func (q *Queue) name(kind, topic string) (string, error) {
	if topic == "" || strings.ContainsAny(topic, "/?#") {
		return "", fmt.Errorf("gcp: invalid topic %q", topic)
	}
	return q.ep.PubSub + "/v1/projects/" + q.project + "/" + kind + "/" + q.prefix + topic, nil
}

// Send publishes body.
func (q *Queue) Send(ctx context.Context, topic string, body []byte) error {
	u, err := q.name("topics", topic)
	if err != nil {
		return err
	}
	in := map[string]any{"messages": []map[string]string{{"data": base64.StdEncoding.EncodeToString(body)}}}
	if err := q.c.JSON(ctx, "pubsub", http.MethodPost, u+":publish", in, nil); err != nil {
		return fmt.Errorf("gcp: publish to %s: %w", topic, err)
	}
	return nil
}

// Receive pulls up to limit messages.
func (q *Queue) Receive(ctx context.Context, topic string, limit int) ([]cloud.Message, error) {
	u, err := q.name("subscriptions", topic)
	if err != nil {
		return nil, err
	}
	var out struct {
		ReceivedMessages []struct {
			AckID   string `json:"ackId"`
			Message struct {
				MessageID string `json:"messageId"`
				Data      string `json:"data"`
			} `json:"message"`
		} `json:"receivedMessages"`
	}
	in := map[string]any{"maxMessages": max(limit, 1), "returnImmediately": true}
	if err := q.c.JSON(ctx, "pubsub", http.MethodPost, u+":pull", in, &out); err != nil {
		return nil, fmt.Errorf("gcp: pull from %s: %w", topic, err)
	}
	ms := make([]cloud.Message, 0, len(out.ReceivedMessages))
	for _, r := range out.ReceivedMessages {
		b, err := base64.StdEncoding.DecodeString(r.Message.Data)
		if err != nil {
			return nil, fmt.Errorf("gcp: message %s: bad data encoding", r.Message.MessageID)
		}
		ms = append(ms, cloud.Message{ID: r.Message.MessageID, Body: b, Receipt: r.AckID})
	}
	return ms, nil
}

// Ack acknowledges the message.
func (q *Queue) Ack(ctx context.Context, topic string, m cloud.Message) error {
	u, err := q.name("subscriptions", topic)
	if err != nil {
		return err
	}
	if err := q.c.JSON(ctx, "pubsub", http.MethodPost, u+":acknowledge", map[string]any{"ackIds": []string{m.Receipt}}, nil); err != nil {
		return fmt.Errorf("gcp: ack on %s: %w", topic, err)
	}
	return nil
}
