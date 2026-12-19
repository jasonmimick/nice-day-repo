// SPDX-License-Identifier: Apache-2.0

package aws

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	smtypes "github.com/aws/aws-sdk-go-v2/service/secretsmanager/types"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	ststypes "github.com/aws/aws-sdk-go-v2/service/sts/types"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud/cloudtest"
)

// fakeS3 is an in-memory S3 that records the last PutObject input.
type fakeS3 struct {
	mu      sync.Mutex
	objects map[string][]byte
	last    *s3.PutObjectInput
	creds   sdkaws.CredentialsProvider
}

func newFakeS3() *fakeS3 { return &fakeS3{objects: map[string][]byte{}} }

func (f *fakeS3) PutObject(_ context.Context, in *s3.PutObjectInput, _ ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	b, _ := io.ReadAll(in.Body)
	if in.ContentLength == nil || *in.ContentLength != int64(len(b)) {
		return nil, errors.New("fake s3: missing or wrong content length")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objects[*in.Bucket+"/"+*in.Key] = b
	f.last = in
	return &s3.PutObjectOutput{}, nil
}

func (f *fakeS3) GetObject(_ context.Context, in *s3.GetObjectInput, _ ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.objects[*in.Bucket+"/"+*in.Key]
	if !ok {
		return nil, &s3types.NoSuchKey{}
	}
	return &s3.GetObjectOutput{Body: io.NopCloser(bytes.NewReader(b))}, nil
}

// ListObjectsV2 returns one key per page to exercise pagination.
func (f *fakeS3) ListObjectsV2(_ context.Context, in *s3.ListObjectsV2Input, _ ...func(*s3.Options)) (*s3.ListObjectsV2Output, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var keys []string
	for k := range maps.Keys(f.objects) {
		b, key, _ := strings.Cut(k, "/")
		if b == *in.Bucket && strings.HasPrefix(key, sdkaws.ToString(in.Prefix)) {
			keys = append(keys, key)
		}
	}
	slices.Sort(slices.Compact(keys))
	start := 0
	if in.ContinuationToken != nil {
		fmt.Sscan(*in.ContinuationToken, &start)
	}
	out := &s3.ListObjectsV2Output{}
	if start < len(keys) {
		out.Contents = []s3types.Object{{Key: sdkaws.String(keys[start])}}
	}
	if start+1 < len(keys) {
		out.IsTruncated = sdkaws.Bool(true)
		out.NextContinuationToken = sdkaws.String(fmt.Sprint(start + 1))
	}
	return out, nil
}

type fakeSTS struct {
	calls []sts.AssumeRoleInput
}

func (f *fakeSTS) AssumeRole(_ context.Context, in *sts.AssumeRoleInput, _ ...func(*sts.Options)) (*sts.AssumeRoleOutput, error) {
	f.calls = append(f.calls, *in)
	exp := time.Now().Add(time.Hour)
	return &sts.AssumeRoleOutput{Credentials: &ststypes.Credentials{
		AccessKeyId: sdkaws.String("AKIDEXAMPLE"), SecretAccessKey: sdkaws.String("x"), SessionToken: sdkaws.String("t"), Expiration: &exp,
	}}, nil
}

func TestObjectStore(t *testing.T) {
	f := newFakeS3()
	s := NewObjectStore(f, &fakeSTS{}, nil)
	cloudtest.ObjectStore(t, s, "audit")
}

func TestObjectLockAndAssumeRole(t *testing.T) {
	ours, theirs := newFakeS3(), newFakeS3()
	st := &fakeSTS{}
	s := NewObjectStore(ours, st, func(c sdkaws.CredentialsProvider) S3API { theirs.creds = c; return theirs })
	ctx := context.Background()
	until := time.Date(2033, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := s.Put(ctx, "audit", "k", strings.NewReader("x"), cloud.PutOptions{RetainUntil: until}); err != nil {
		t.Fatal(err)
	}
	if ours.last.ObjectLockMode != s3types.ObjectLockModeCompliance || !ours.last.ObjectLockRetainUntilDate.Equal(until) {
		t.Fatalf("object lock not set: %+v", ours.last)
	}
	if ours.last.ChecksumAlgorithm == "" {
		t.Fatal("no checksum (Object Lock puts need one)")
	}
	if err := s.Put(ctx, "cust", "k", strings.NewReader("x"), cloud.PutOptions{AssumeRole: "arn:aws:iam::111122223333:role/r"}); err == nil {
		t.Fatal("AssumeRole without ExternalID accepted")
	}
	o := cloud.PutOptions{AssumeRole: "arn:aws:iam::111122223333:role/r", ExternalID: "ext-1"}
	if err := s.Put(ctx, "cust", "k", strings.NewReader("y"), o); err != nil {
		t.Fatal(err)
	}
	if _, ok := theirs.objects["cust/k"]; !ok {
		t.Fatal("assumed-role put went to our client")
	}
	if _, ok := ours.objects["cust/k"]; ok {
		t.Fatal("assumed-role put also used our credentials")
	}
	if theirs.last.ACL != s3types.ObjectCannedACLBucketOwnerFullControl {
		t.Fatal("customer object not bucket-owner-full-control")
	}
	if _, err := theirs.creds.Retrieve(ctx); err != nil {
		t.Fatal(err)
	}
	if len(st.calls) != 1 || sdkaws.ToString(st.calls[0].ExternalId) != "ext-1" || sdkaws.ToString(st.calls[0].RoleArn) != o.AssumeRole {
		t.Fatalf("AssumeRole calls = %+v", st.calls)
	}
}

type fakeSM struct {
	vals  map[string]string
	calls int
}

func (f *fakeSM) GetSecretValue(_ context.Context, in *secretsmanager.GetSecretValueInput, _ ...func(*secretsmanager.Options)) (*secretsmanager.GetSecretValueOutput, error) {
	f.calls++
	v, ok := f.vals[*in.SecretId]
	if !ok {
		return nil, &smtypes.ResourceNotFoundException{}
	}
	return &secretsmanager.GetSecretValueOutput{SecretString: sdkaws.String(v)}, nil
}

func TestSecrets(t *testing.T) {
	f := &fakeSM{vals: map[string]string{"niceday/db/api": "postgres://u:p@h/db"}}
	s := NewSecrets(f)
	now := time.Now()
	s.now = func() time.Time { return now }
	cloudtest.Secrets(t, s, "niceday/db/api", []byte("postgres://u:p@h/db"))
	calls := f.calls
	s.Get(context.Background(), "niceday/db/api")
	if f.calls != calls {
		t.Fatal("cache not used")
	}
	f.vals["niceday/db/api"] = "rotated"
	now = now.Add(SecretsTTL + time.Second)
	b, _ := s.Get(context.Background(), "niceday/db/api")
	if string(b) != "rotated" {
		t.Fatal("rotation not picked up after TTL")
	}
}

// fakeKMS keeps data keys by their "ciphertext" and enforces the context and key.
type fakeKMS struct {
	keys map[string]struct {
		pt  []byte
		ctx map[string]string
		key string
	}
}

func (f *fakeKMS) GenerateDataKey(_ context.Context, in *kms.GenerateDataKeyInput, _ ...func(*kms.Options)) (*kms.GenerateDataKeyOutput, error) {
	pt := make([]byte, 32)
	rand.Read(pt)
	id := make([]byte, 16)
	rand.Read(id)
	f.keys[string(id)] = struct {
		pt  []byte
		ctx map[string]string
		key string
	}{bytes.Clone(pt), maps.Clone(in.EncryptionContext), *in.KeyId}
	return &kms.GenerateDataKeyOutput{Plaintext: pt, CiphertextBlob: id}, nil
}

func (f *fakeKMS) Decrypt(_ context.Context, in *kms.DecryptInput, _ ...func(*kms.Options)) (*kms.DecryptOutput, error) {
	e, ok := f.keys[string(in.CiphertextBlob)]
	if !ok || !maps.Equal(e.ctx, in.EncryptionContext) || (in.KeyId != nil && *in.KeyId != e.key) {
		return nil, errors.New("InvalidCiphertextException")
	}
	return &kms.DecryptOutput{Plaintext: bytes.Clone(e.pt)}, nil
}

func TestKMS(t *testing.T) {
	f := &fakeKMS{keys: map[string]struct {
		pt  []byte
		ctx map[string]string
		key string
	}{}}
	k := NewKMS(f, "alias/niceday-test")
	cloudtest.KMS(t, k)
	c, _ := k.Encrypt(context.Background(), []byte("x"), []byte("a"))
	if _, err := NewKMS(f, "alias/other").Decrypt(context.Background(), c, []byte("a")); err == nil {
		t.Fatal("decrypt under another key id accepted")
	}
	if _, err := NewKMS(f, "").Encrypt(context.Background(), []byte("x"), nil); err == nil {
		t.Fatal("encrypt without key accepted")
	}
}

// fakeSQS models visibility: received messages are hidden until "redeliver".
type fakeSQS struct {
	mu     sync.Mutex
	queues map[string][]*sqsMsg
	n      int
}

type sqsMsg struct {
	id, body, receipt string
	hidden            bool
}

func (f *fakeSQS) GetQueueUrl(_ context.Context, in *sqs.GetQueueUrlInput, _ ...func(*sqs.Options)) (*sqs.GetQueueUrlOutput, error) {
	if !strings.HasPrefix(*in.QueueName, "niceday-test-") {
		return nil, &sqstypes.QueueDoesNotExist{}
	}
	return &sqs.GetQueueUrlOutput{QueueUrl: sdkaws.String("https://sqs.example/" + *in.QueueName)}, nil
}

func (f *fakeSQS) SendMessage(_ context.Context, in *sqs.SendMessageInput, _ ...func(*sqs.Options)) (*sqs.SendMessageOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n++
	f.queues[*in.QueueUrl] = append(f.queues[*in.QueueUrl], &sqsMsg{id: fmt.Sprint("m", f.n), body: *in.MessageBody})
	return &sqs.SendMessageOutput{}, nil
}

func (f *fakeSQS) ReceiveMessage(_ context.Context, in *sqs.ReceiveMessageInput, _ ...func(*sqs.Options)) (*sqs.ReceiveMessageOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if in.MaxNumberOfMessages > 10 {
		return nil, errors.New("fake sqs: max 10")
	}
	out := &sqs.ReceiveMessageOutput{}
	for _, m := range f.queues[*in.QueueUrl] {
		if int32(len(out.Messages)) == in.MaxNumberOfMessages {
			break
		}
		if !m.hidden {
			f.n++
			m.hidden, m.receipt = true, fmt.Sprint("r", f.n)
			out.Messages = append(out.Messages, sqstypes.Message{MessageId: sdkaws.String(m.id), Body: sdkaws.String(m.body), ReceiptHandle: sdkaws.String(m.receipt)})
		}
	}
	return out, nil
}

func (f *fakeSQS) DeleteMessage(_ context.Context, in *sqs.DeleteMessageInput, _ ...func(*sqs.Options)) (*sqs.DeleteMessageOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	q := f.queues[*in.QueueUrl]
	for i, m := range q {
		if m.receipt == *in.ReceiptHandle {
			f.queues[*in.QueueUrl] = append(q[:i], q[i+1:]...)
		}
	}
	return &sqs.DeleteMessageOutput{}, nil
}

func (f *fakeSQS) redeliver() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, q := range f.queues {
		for _, m := range q {
			m.hidden = false
		}
	}
}

func TestQueue(t *testing.T) {
	f := &fakeSQS{queues: map[string][]*sqsMsg{}}
	q := NewQueue(f, "niceday-test-")
	cloudtest.Queue(t, q, "audit-export", f.redeliver)
	if err := NewQueue(f, "wrong-").Send(context.Background(), "x", nil); err == nil {
		t.Fatal("missing queue accepted")
	}
	// Binary bodies survive.
	bin := []byte{0, 0xff, 0xfe, '\n'}
	q.Send(context.Background(), "bin", bin)
	ms, _ := q.Receive(context.Background(), "bin", 50)
	if len(ms) != 1 || !bytes.Equal(ms[0].Body, bin) {
		t.Fatalf("binary body = %v", ms)
	}
}
