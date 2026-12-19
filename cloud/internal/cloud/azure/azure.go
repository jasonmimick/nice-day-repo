// SPDX-License-Identifier: Apache-2.0

package azure

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud/internal/envelope"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud/internal/rest"
)

const (
	storageVersion = "2023-11-03"
	vaultVersion   = "7.4"

	resStorage    = "https://storage.azure.com/"
	resVault      = "https://vault.azure.net"
	resServiceBus = "https://servicebus.azure.net"
)

// TokenSource returns a token for an Azure resource, as the identity with
// clientID (empty: the default identity).
type TokenSource func(ctx context.Context, resource, clientID string) (string, error)

// Config names the resources the provider uses.
type Config struct {
	StorageAccount string // NICEDAY_AZURE_STORAGE_ACCOUNT
	VaultURL       string // NICEDAY_AZURE_KEY_VAULT_URL
	KMSKey         string // NICEDAY_KMS_KEY: https://<vault>.vault.azure.net/keys/<name>[/<version>]
	ServiceBus     string // NICEDAY_AZURE_SERVICEBUS_NAMESPACE: <ns>.servicebus.windows.net
	QueuePrefix    string // NICEDAY_QUEUE_PREFIX
	ClientID       string // AZURE_CLIENT_ID: user-assigned identity of this process

	// BlobURL maps a storage account to its endpoint (tests).
	BlobURL func(account string) string
	// ServiceBusURL overrides https://<ServiceBus> (tests).
	ServiceBusURL string
	HTTP          *http.Client
	Token         TokenSource
}

// New builds the Azure provider from the environment.
func New(ctx context.Context) (cloud.Provider, error) {
	c := Config{
		StorageAccount: os.Getenv("NICEDAY_AZURE_STORAGE_ACCOUNT"),
		VaultURL:       os.Getenv("NICEDAY_AZURE_KEY_VAULT_URL"),
		KMSKey:         os.Getenv("NICEDAY_KMS_KEY"),
		ServiceBus:     os.Getenv("NICEDAY_AZURE_SERVICEBUS_NAMESPACE"),
		QueuePrefix:    os.Getenv("NICEDAY_QUEUE_PREFIX"),
		ClientID:       os.Getenv("AZURE_CLIENT_ID"),
	}
	if c.VaultURL == "" {
		return cloud.Provider{}, errors.New("azure: NICEDAY_AZURE_KEY_VAULT_URL is not set")
	}
	return NewWithConfig(c)
}

// NewWithConfig builds the provider from c.
func NewWithConfig(c Config) (cloud.Provider, error) {
	if c.HTTP == nil {
		c.HTTP = &http.Client{Timeout: 60 * time.Second}
	}
	if c.Token == nil {
		c.Token = managedIdentity(c.HTTP)
	}
	if c.BlobURL == nil {
		c.BlobURL = func(a string) string { return "https://" + a + ".blob.core.windows.net" }
	}
	if c.ServiceBusURL == "" && c.ServiceBus != "" {
		c.ServiceBusURL = "https://" + c.ServiceBus
	}
	vault := strings.TrimRight(c.VaultURL, "/")
	var keyBase string
	if c.KMSKey != "" {
		u, err := url.Parse(c.KMSKey)
		if err != nil || u.Scheme != "https" || !strings.HasPrefix(u.Path, "/keys/") {
			return cloud.Provider{}, errors.New("azure: NICEDAY_KMS_KEY must be https://<vault>/keys/<name>")
		}
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		keyBase = u.Scheme + "://" + u.Host + "/keys/" + parts[1]
	}
	tok := func(res, id string) rest.TokenFunc {
		return func(ctx context.Context) (string, error) { return c.Token(ctx, res, id) }
	}
	storageHdr := http.Header{"x-ms-version": {storageVersion}}
	return cloud.Provider{
		Name: "azure",
		Objects: &ObjectStore{
			account: c.StorageAccount, blobURL: c.BlobURL,
			c: &rest.Client{HTTP: c.HTTP, Token: tok(resStorage, c.ClientID), Header: storageHdr},
			forID: func(id string) *rest.Client {
				return &rest.Client{HTTP: c.HTTP, Token: tok(resStorage, id), Header: storageHdr}
			},
			byRole: map[string]*rest.Client{},
		},
		Secrets: &Secrets{c: &rest.Client{HTTP: c.HTTP, Token: tok(resVault, c.ClientID)}, vault: vault, cache: &rest.TTLCache{TTL: 5 * time.Minute}},
		KMS:     &KMS{c: &rest.Client{HTTP: c.HTTP, Token: tok(resVault, c.ClientID)}, keyBase: keyBase, key: strings.TrimRight(c.KMSKey, "/")},
		Queue:   &Queue{c: &rest.Client{HTTP: c.HTTP, Token: tok(resServiceBus, c.ClientID)}, base: c.ServiceBusURL, prefix: c.QueuePrefix},
	}, nil
}

// managedIdentity gets tokens from the Container Apps / App Service identity
// endpoint, else from IMDS, cached per resource and client id.
func managedIdentity(hc *http.Client) TokenSource {
	var mu sync.Mutex
	cache := map[string]*rest.CachedToken{}
	return func(ctx context.Context, resource, clientID string) (string, error) {
		k := resource + "|" + clientID
		mu.Lock()
		ct, ok := cache[k]
		if !ok {
			ct = &rest.CachedToken{Fetch: func(ctx context.Context) (string, time.Time, error) {
				return fetchMI(ctx, hc, resource, clientID)
			}}
			cache[k] = ct
		}
		mu.Unlock()
		return ct.Token(ctx)
	}
}

func fetchMI(ctx context.Context, hc *http.Client, resource, clientID string) (string, time.Time, error) {
	q := url.Values{"resource": {resource}}
	if clientID != "" {
		q.Set("client_id", clientID)
	}
	var u string
	h := http.Header{}
	if ep := os.Getenv("IDENTITY_ENDPOINT"); ep != "" {
		q.Set("api-version", "2019-08-01")
		u = ep + "?" + q.Encode()
		h.Set("X-IDENTITY-HEADER", os.Getenv("IDENTITY_HEADER"))
	} else {
		q.Set("api-version", "2018-02-01")
		u = "http://169.254.169.254/metadata/identity/oauth2/token?" + q.Encode()
		h.Set("Metadata", "true")
	}
	c := &rest.Client{HTTP: hc, Header: h}
	var t struct {
		AccessToken string          `json:"access_token"`
		ExpiresOn   json.RawMessage `json:"expires_on"`
	}
	if err := c.JSON(ctx, "azure managed identity", http.MethodGet, u, nil, &t); err != nil {
		return "", time.Time{}, err
	}
	sec, _ := strconv.ParseInt(strings.Trim(string(t.ExpiresOn), `"`), 10, 64)
	exp := time.Unix(sec, 0)
	if sec == 0 {
		exp = time.Now().Add(10 * time.Minute)
	}
	return t.AccessToken, exp, nil
}

// ------------------------------------------------------------------ blobs

// ObjectStore is Blob Storage.
type ObjectStore struct {
	account string
	blobURL func(string) string
	c       *rest.Client
	forID   func(string) *rest.Client

	mu     sync.Mutex
	byRole map[string]*rest.Client
}

var (
	accountRe   = regexp.MustCompile(`^[a-z0-9]{3,24}$`)
	containerRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`)
	guidRe      = regexp.MustCompile(`^[0-9a-fA-F-]{36}$`)
	versionRe   = regexp.MustCompile(`^[0-9a-zA-Z]{1,64}$`)
)

func (s *ObjectStore) base(bucket string) (string, error) {
	account, container := s.account, bucket
	if a, c, ok := strings.Cut(bucket, "/"); ok {
		account, container = a, c
	}
	if !accountRe.MatchString(account) || !containerRe.MatchString(container) {
		return "", fmt.Errorf("azure: invalid storage account or container %q", bucket)
	}
	return s.blobURL(account) + "/" + container, nil
}

func blobPath(key string) string {
	parts := strings.Split(key, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

func (s *ObjectStore) client(o cloud.PutOptions) (*rest.Client, error) {
	if o.AssumeRole == "" {
		return s.c, nil
	}
	if !guidRe.MatchString(o.AssumeRole) {
		return nil, errors.New("azure: AssumeRole must be a managed identity client id")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.byRole[o.AssumeRole]
	if !ok {
		c = s.forID(o.AssumeRole)
		s.byRole[o.AssumeRole] = c
	}
	return c, nil
}

// Put uploads body as a block blob.
func (s *ObjectStore) Put(ctx context.Context, bucket, key string, body io.Reader, o cloud.PutOptions) error {
	c, err := s.client(o)
	if err != nil {
		return err
	}
	b, err := s.base(bucket)
	if err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(body, 256<<20+1))
	if err != nil {
		return err
	}
	if len(data) > 256<<20 {
		return errors.New("azure: object larger than 256 MiB")
	}
	h := http.Header{"x-ms-blob-type": {"BlockBlob"}}
	if o.ContentType != "" {
		h.Set("x-ms-blob-content-type", o.ContentType)
	}
	if !o.RetainUntil.IsZero() {
		h.Set("x-ms-immutability-policy-until-date", o.RetainUntil.UTC().Format(http.TimeFormat))
		h.Set("x-ms-immutability-policy-mode", "Locked")
	}
	resp, err := c.Do(ctx, "azure blob", http.MethodPut, b+"/"+blobPath(key), strings.NewReader(string(data)), h)
	if err != nil {
		return fmt.Errorf("azure: put %s/%s: %w", bucket, key, err)
	}
	resp.Body.Close()
	return nil
}

// Get reads a blob. Missing blobs match fs.ErrNotExist.
func (s *ObjectStore) Get(ctx context.Context, bucket, key string) (io.ReadCloser, error) {
	b, err := s.base(bucket)
	if err != nil {
		return nil, err
	}
	resp, err := s.c.Do(ctx, "azure blob", http.MethodGet, b+"/"+blobPath(key), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("azure: get %s/%s: %w", bucket, key, err)
	}
	return resp.Body, nil
}

// List returns the sorted blob names under prefix.
func (s *ObjectStore) List(ctx context.Context, bucket, prefix string) ([]string, error) {
	b, err := s.base(bucket)
	if err != nil {
		return nil, err
	}
	keys := []string{}
	marker := ""
	for {
		q := url.Values{"restype": {"container"}, "comp": {"list"}, "prefix": {prefix}}
		if marker != "" {
			q.Set("marker", marker)
		}
		resp, err := s.c.Do(ctx, "azure blob", http.MethodGet, b+"?"+q.Encode(), nil, nil)
		if err != nil {
			return nil, fmt.Errorf("azure: list %s/%s: %w", bucket, prefix, err)
		}
		var out struct {
			Blobs struct {
				Blob []struct {
					Name string `xml:"Name"`
				} `xml:"Blob"`
			} `xml:"Blobs"`
			NextMarker string `xml:"NextMarker"`
		}
		err = xml.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("azure: list %s: decode: %w", bucket, err)
		}
		for _, bl := range out.Blobs.Blob {
			keys = append(keys, bl.Name)
		}
		if out.NextMarker == "" {
			break
		}
		marker = out.NextMarker
	}
	slices.Sort(keys)
	return keys, nil
}

// ---------------------------------------------------------------- secrets

// Secrets is Key Vault secrets.
type Secrets struct {
	c     *rest.Client
	vault string
	cache *rest.TTLCache
}

var secretNameRe = regexp.MustCompile(`^[0-9a-zA-Z-]{1,127}$`)

// Get returns the current version of the secret.
func (s *Secrets) Get(ctx context.Context, name string) ([]byte, error) {
	if !secretNameRe.MatchString(name) {
		return nil, fmt.Errorf("azure: invalid Key Vault secret name %q", name)
	}
	if v, ok := s.cache.Get(name); ok {
		return v, nil
	}
	var out struct {
		Value string `json:"value"`
	}
	if err := s.c.JSON(ctx, "azure keyvault", http.MethodGet, s.vault+"/secrets/"+name+"?api-version="+vaultVersion, nil, &out); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("azure: secret %s: %w", name, fs.ErrNotExist)
		}
		return nil, fmt.Errorf("azure: secret %s: %w", name, err)
	}
	s.cache.Put(name, []byte(out.Value))
	return []byte(out.Value), nil
}

// -------------------------------------------------------------------- KMS

// KMS wraps data keys with a Key Vault RSA key.
type KMS struct {
	c       *rest.Client
	keyBase string // https://<vault>/keys/<name>
	key     string // as configured, maybe with a version
}

var b64u = base64.RawURLEncoding

// Encrypt seals plaintext bound to aad. The wrapped key records the key
// version used, so rotation keeps old values readable.
func (k *KMS) Encrypt(ctx context.Context, plaintext, aad []byte) ([]byte, error) {
	if k.key == "" {
		return nil, errors.New("azure: NICEDAY_KMS_KEY is not set")
	}
	dk, err := envelope.NewKey()
	if err != nil {
		return nil, err
	}
	defer envelope.Zero(dk)
	var out struct {
		Kid   string `json:"kid"`
		Value string `json:"value"`
	}
	in := map[string]string{"alg": "RSA-OAEP-256", "value": b64u.EncodeToString(dk)}
	if err := k.c.JSON(ctx, "azure keyvault", http.MethodPost, k.key+"/wrapkey?api-version="+vaultVersion, in, &out); err != nil {
		return nil, fmt.Errorf("azure: wrap data key: %w", err)
	}
	if !strings.HasPrefix(out.Kid, k.keyBase+"/") {
		return nil, errors.New("azure: wrapkey answered for another key")
	}
	w, err := b64u.DecodeString(out.Value)
	if err != nil {
		return nil, errors.New("azure: bad wrapped key encoding")
	}
	version := strings.TrimPrefix(out.Kid, k.keyBase+"/")
	frame := append([]byte(version+"\x00"), w...)
	return envelope.Seal(dk, frame, plaintext, aad)
}

// Decrypt opens ciphertext made by Encrypt with the same aad.
func (k *KMS) Decrypt(ctx context.Context, ciphertext, aad []byte) ([]byte, error) {
	if k.key == "" {
		return nil, errors.New("azure: NICEDAY_KMS_KEY is not set")
	}
	frame, err := envelope.Wrapped(ciphertext)
	if err != nil {
		return nil, err
	}
	version, w, ok := strings.Cut(string(frame), "\x00")
	if !ok || !versionRe.MatchString(version) {
		return nil, envelope.ErrFormat
	}
	var out struct {
		Value string `json:"value"`
	}
	in := map[string]string{"alg": "RSA-OAEP-256", "value": b64u.EncodeToString([]byte(w))}
	if err := k.c.JSON(ctx, "azure keyvault", http.MethodPost, k.keyBase+"/"+version+"/unwrapkey?api-version="+vaultVersion, in, &out); err != nil {
		return nil, fmt.Errorf("azure: unwrap data key: %w", err)
	}
	dk, err := b64u.DecodeString(out.Value)
	if err != nil {
		return nil, errors.New("azure: bad unwrapped key encoding")
	}
	defer envelope.Zero(dk)
	return envelope.Open(dk, ciphertext, aad)
}

// ------------------------------------------------------------------ queue

// Queue is Service Bus queues over REST (peek-lock).
type Queue struct {
	c      *rest.Client
	base   string
	prefix string
}

var queueRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,259}$`)

func (q *Queue) url(topic string) (string, error) {
	if q.base == "" {
		return "", errors.New("azure: NICEDAY_AZURE_SERVICEBUS_NAMESPACE is not set")
	}
	if !queueRe.MatchString(q.prefix + topic) {
		return "", fmt.Errorf("azure: invalid topic %q", topic)
	}
	return q.base + "/" + q.prefix + topic, nil
}

// Send enqueues body.
func (q *Queue) Send(ctx context.Context, topic string, body []byte) error {
	u, err := q.url(topic)
	if err != nil {
		return err
	}
	resp, err := q.c.Do(ctx, "azure servicebus", http.MethodPost, u+"/messages", strings.NewReader(string(body)),
		http.Header{"Content-Type": {"application/octet-stream"}})
	if err != nil {
		return fmt.Errorf("azure: send to %s: %w", topic, err)
	}
	resp.Body.Close()
	return nil
}

// Receive peek-locks up to limit messages, one request each, stopping at the
// first empty answer.
func (q *Queue) Receive(ctx context.Context, topic string, limit int) ([]cloud.Message, error) {
	u, err := q.url(topic)
	if err != nil {
		return nil, err
	}
	var ms []cloud.Message
	for range max(limit, 1) {
		resp, err := q.c.Do(ctx, "azure servicebus", http.MethodPost, u+"/messages/head?timeout=1", nil, nil)
		if err != nil {
			return ms, fmt.Errorf("azure: receive from %s: %w", topic, err)
		}
		if resp.StatusCode == http.StatusNoContent {
			resp.Body.Close()
			break
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if err != nil {
			return ms, err
		}
		var bp struct {
			MessageID string `json:"MessageId"`
			LockToken string `json:"LockToken"`
		}
		if err := json.Unmarshal([]byte(resp.Header.Get("BrokerProperties")), &bp); err != nil || bp.LockToken == "" {
			return ms, fmt.Errorf("azure: receive from %s: missing BrokerProperties", topic)
		}
		ms = append(ms, cloud.Message{ID: bp.MessageID, Body: body, Receipt: bp.MessageID + "/" + bp.LockToken})
	}
	return ms, nil
}

// Ack deletes the locked message.
func (q *Queue) Ack(ctx context.Context, topic string, m cloud.Message) error {
	u, err := q.url(topic)
	if err != nil {
		return err
	}
	id, lock, ok := strings.Cut(m.Receipt, "/")
	if !ok {
		return errors.New("azure: bad receipt")
	}
	resp, err := q.c.Do(ctx, "azure servicebus", http.MethodDelete, u+"/messages/"+url.PathEscape(id)+"/"+url.PathEscape(lock), nil, nil)
	if err != nil {
		return fmt.Errorf("azure: ack on %s: %w", topic, err)
	}
	resp.Body.Close()
	return nil
}
