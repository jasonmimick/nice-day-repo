// SPDX-License-Identifier: Apache-2.0

package audit

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

// VerifyFile is the object a customer writes (gcs, azblob) to prove they meant
// to grant this org's sink access. The exporter never writes this name.
const VerifyFile = "niceday-verify.txt"

// ObjectSink writes batches to object storage as
// <prefix>/org=<id>/date=YYYY-MM-DD/<first>-<last>.jsonl.gz plus a manifest.
type ObjectSink struct {
	Store      cloud.ObjectStore
	Bucket     string
	Prefix     string
	Options    cloud.PutOptions // AssumeRole/ExternalID for customer S3; RetainUntil for WORM
	HeadSeq    int64
	HeadHash   [32]byte
	Now        func() time.Time
	RetainDays int // our archive: Object Lock retention
}

var _ Sink = (*ObjectSink)(nil)

// Manifest describes one export file.
type Manifest struct {
	Org      string    `json:"org_id"`
	File     string    `json:"file"`
	Count    int       `json:"count"`
	FirstSeq int64     `json:"first_seq"`
	LastSeq  int64     `json:"last_seq"`
	LastHash string    `json:"last_hash"`
	HeadSeq  int64     `json:"chain_head_seq"`
	HeadHash string    `json:"chain_head_hash"`
	SHA256   string    `json:"sha256"`
	Created  time.Time `json:"created_at"`
}

func clean(p string) string {
	p = strings.Trim(path.Clean("/"+p), "/")
	if p == "." {
		return ""
	}
	return p
}

// Deliver implements Sink.
func (o *ObjectSink) Deliver(ctx context.Context, org tenant.OrgID, batch []Stored) error {
	if len(batch) == 0 {
		return nil
	}
	now := time.Now().UTC()
	if o.Now != nil {
		now = o.Now().UTC()
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	for _, s := range batch {
		b, _ := json.Marshal(Wire(org, s))
		gz.Write(append(b, '\n'))
	}
	gz.Close()
	first, last := batch[0], batch[len(batch)-1]
	dir := path.Join(clean(o.Prefix), "org="+string(org), "date="+now.Format("2006-01-02"))
	name := fmt.Sprintf("%020d-%020d.jsonl.gz", first.Seq, last.Seq)
	if path.Base(name) == VerifyFile {
		return errors.New("audit: refusing to write the verify file")
	}
	sum := sha256.Sum256(buf.Bytes())
	opts := o.Options
	if o.RetainDays > 0 {
		opts.RetainUntil = now.AddDate(0, 0, o.RetainDays)
	}
	opts.ContentType = "application/gzip"
	if err := o.Store.Put(ctx, o.Bucket, path.Join(dir, name), bytes.NewReader(buf.Bytes()), opts); err != nil {
		return err
	}
	m := Manifest{Org: string(org), File: name, Count: len(batch), FirstSeq: first.Seq, LastSeq: last.Seq,
		LastHash: hex.EncodeToString(last.Hash[:]), HeadSeq: o.HeadSeq, HeadHash: hex.EncodeToString(o.HeadHash[:]),
		SHA256: hex.EncodeToString(sum[:]), Created: now}
	mb, _ := json.MarshalIndent(m, "", "  ")
	opts.ContentType = "application/json"
	return o.Store.Put(ctx, o.Bucket, path.Join(dir, strings.TrimSuffix(name, ".jsonl.gz")+".manifest.json"), bytes.NewReader(mb), opts)
}

// CheckVerifyFile reports whether <prefix>/niceday-verify.txt holds token.
func CheckVerifyFile(ctx context.Context, st cloud.ObjectStore, bucket, prefix, token string) bool {
	rc, err := st.Get(ctx, bucket, path.Join(clean(prefix), VerifyFile))
	if err != nil {
		return false
	}
	defer rc.Close()
	b, _ := io.ReadAll(io.LimitReader(rc, 1024))
	return token != "" && strings.TrimSpace(string(b)) == token
}
