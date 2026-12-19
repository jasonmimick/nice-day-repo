package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Node tokens look like ndt_<id>_<secret>. The id finds the record; the secret is
// checked by comparing SHA-256 hashes in constant time. Only hashes are stored.
const (
	tokenPrefix = "ndt_"
	tokenIDLen  = 16 // hex characters
)

type tokenRecord struct {
	Node    string    `json:"node"`
	ID      string    `json:"id"`
	SHA256  string    `json:"sha256"`
	Created time.Time `json:"created"`
}

type tokenFile struct {
	Tokens []tokenRecord `json:"tokens"`
}

func tokensPath(dir string) string { return filepath.Join(dir, "tokens.json") }

func readTokens(dir string) (tokenFile, error) {
	var tf tokenFile
	b, err := os.ReadFile(tokensPath(dir))
	if errors.Is(err, fs.ErrNotExist) {
		return tf, nil
	}
	if err != nil {
		return tf, err
	}
	return tf, json.Unmarshal(b, &tf)
}

func hashToken(t string) [32]byte { return sha256.Sum256([]byte(t)) }

// addToken creates a token for node, replacing any token it had, and returns the
// secret. The secret is not stored.
func addToken(dir, node string) (secret string, replaced bool, err error) {
	if !nodeName.MatchString(node) || node == "admin" {
		return "", false, fmt.Errorf("invalid node name %q", node)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", false, err
	}
	tf, err := readTokens(dir)
	if err != nil {
		return "", false, err
	}
	id, sec := make([]byte, tokenIDLen/2), make([]byte, 32)
	rand.Read(id)
	rand.Read(sec)
	secret = tokenPrefix + hex.EncodeToString(id) + "_" + base64.RawURLEncoding.EncodeToString(sec)
	h := hashToken(secret)
	keep := tf.Tokens[:0]
	for _, t := range tf.Tokens {
		if t.Node == node {
			replaced = true
			continue
		}
		keep = append(keep, t)
	}
	tf.Tokens = append(keep, tokenRecord{node, hex.EncodeToString(id), hex.EncodeToString(h[:]), time.Now().UTC()})
	sort.Slice(tf.Tokens, func(i, j int) bool { return tf.Tokens[i].Node < tf.Tokens[j].Node })
	if err := writeAtomic(tokensPath(dir), tf); err != nil {
		return "", false, err
	}
	auditLocal(dir, map[string]any{"time": time.Now().UTC(), "by": "admin", "action": "token-add", "node": node})
	return secret, replaced, nil
}

func revokeToken(dir, node string) error {
	tf, err := readTokens(dir)
	if err != nil {
		return err
	}
	keep, found := tf.Tokens[:0], false
	for _, t := range tf.Tokens {
		if t.Node == node {
			found = true
			continue
		}
		keep = append(keep, t)
	}
	if !found {
		return fmt.Errorf("no token for node %q", node)
	}
	tf.Tokens = keep
	if err := writeAtomic(tokensPath(dir), tf); err != nil {
		return err
	}
	auditLocal(dir, map[string]any{"time": time.Now().UTC(), "by": "admin", "action": "token-revoke", "node": node})
	return nil
}

// auditLocal appends to the server's audit log from the CLI. Failure is not fatal:
// the token change itself has already happened.
func auditLocal(dir string, v any) {
	f, err := os.OpenFile(filepath.Join(dir, "audit.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	b, _ := json.Marshal(v)
	f.Write(append(b, '\n'))
}

// tokenStore is the server's view of tokens.json. It reloads when the file changes,
// so tokens added or revoked with the CLI take effect without a restart. Changes are
// detected by content, not modification time: a rotation can keep the file's size,
// and some filesystems only store whole-second times, so a stat check could keep a
// replaced token alive.
type tokenStore struct {
	mu   sync.Mutex
	dir  string
	sum  [32]byte
	byID map[string]tokenRecord
}

func (ts *tokenStore) reload() {
	b, err := os.ReadFile(tokensPath(ts.dir))
	if errors.Is(err, fs.ErrNotExist) {
		b, err = nil, nil
	}
	sum := sha256.Sum256(b)
	if err == nil && ts.byID != nil && sum == ts.sum {
		return
	}
	var tf tokenFile
	m := map[string]tokenRecord{}
	if err == nil && len(b) > 0 {
		err = json.Unmarshal(b, &tf)
	}
	if err == nil {
		for _, t := range tf.Tokens {
			m[t.ID] = t
		}
	} else {
		// Every node token is rejected until the file is readable again. Failing
		// closed is the safe direction. Leaving byID nil retries on the next request.
		log.Printf("tokens.json: %v; rejecting all node tokens", err)
		ts.byID, ts.sum = nil, [32]byte{}
		return
	}
	ts.byID, ts.sum = m, sum
}

// node returns the node name for a node token, or "" if the token is not valid.
func (ts *tokenStore) node(tok string) string {
	rest, ok := strings.CutPrefix(tok, tokenPrefix)
	if !ok || len(rest) < tokenIDLen+2 || rest[tokenIDLen] != '_' {
		return ""
	}
	ts.mu.Lock()
	ts.reload()
	rec, found := ts.byID[rest[:tokenIDLen]]
	ts.mu.Unlock()
	want, err := hex.DecodeString(rec.SHA256)
	if !found || err != nil || len(want) != sha256.Size {
		want = make([]byte, sha256.Size) // compare anyway so a miss costs the same
	}
	got := hashToken(tok)
	if subtle.ConstantTimeCompare(got[:], want) != 1 || !found {
		return ""
	}
	return rec.Node
}
