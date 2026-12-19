// SPDX-License-Identifier: Apache-2.0

package aws

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"sync"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud"
)

// MaxObjectSize caps a single Put; bodies are buffered so S3 gets a length
// and a checksum (required for Object Lock writes).
const MaxObjectSize = 512 << 20

// S3API is the subset of the S3 client used here.
type S3API interface {
	PutObject(context.Context, *s3.PutObjectInput, ...func(*s3.Options)) (*s3.PutObjectOutput, error)
	GetObject(context.Context, *s3.GetObjectInput, ...func(*s3.Options)) (*s3.GetObjectOutput, error)
	ListObjectsV2(context.Context, *s3.ListObjectsV2Input, ...func(*s3.Options)) (*s3.ListObjectsV2Output, error)
}

// ObjectStore is S3, optionally as an assumed customer role.
type ObjectStore struct {
	s3      S3API
	sts     stscreds.AssumeRoleAPIClient
	forRole func(sdkaws.CredentialsProvider) S3API

	mu    sync.Mutex
	roles map[[2]string]S3API
}

// NewObjectStore uses client for our buckets and forRole to build a client
// with assumed-role credentials for customer buckets.
func NewObjectStore(client S3API, stsClient stscreds.AssumeRoleAPIClient, forRole func(sdkaws.CredentialsProvider) S3API) *ObjectStore {
	return &ObjectStore{s3: client, sts: stsClient, forRole: forRole, roles: map[[2]string]S3API{}}
}

func (s *ObjectStore) client(o cloud.PutOptions) (S3API, error) {
	if o.AssumeRole == "" {
		return s.s3, nil
	}
	if o.ExternalID == "" {
		return nil, errors.New("aws: AssumeRole requires ExternalID")
	}
	k := [2]string{o.AssumeRole, o.ExternalID}
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.roles[k]; ok {
		return c, nil
	}
	p := stscreds.NewAssumeRoleProvider(s.sts, o.AssumeRole, func(ao *stscreds.AssumeRoleOptions) {
		ao.ExternalID = sdkaws.String(o.ExternalID)
		ao.RoleSessionName = "niceday-audit-export"
	})
	c := s.forRole(sdkaws.NewCredentialsCache(p))
	s.roles[k] = c
	return c, nil
}

// Put writes body to s3://bucket/key.
func (s *ObjectStore) Put(ctx context.Context, bucket, key string, body io.Reader, o cloud.PutOptions) error {
	c, err := s.client(o)
	if err != nil {
		return err
	}
	b, err := io.ReadAll(io.LimitReader(body, MaxObjectSize+1))
	if err != nil {
		return err
	}
	if len(b) > MaxObjectSize {
		return fmt.Errorf("aws: object larger than %d bytes", MaxObjectSize)
	}
	in := &s3.PutObjectInput{
		Bucket:            sdkaws.String(bucket),
		Key:               sdkaws.String(key),
		Body:              bytes.NewReader(b),
		ContentLength:     sdkaws.Int64(int64(len(b))),
		ChecksumAlgorithm: types.ChecksumAlgorithmSha256,
	}
	if o.ContentType != "" {
		in.ContentType = sdkaws.String(o.ContentType)
	}
	if !o.RetainUntil.IsZero() {
		in.ObjectLockMode = types.ObjectLockModeCompliance
		in.ObjectLockRetainUntilDate = sdkaws.Time(o.RetainUntil.UTC())
	}
	if o.AssumeRole != "" {
		in.ACL = types.ObjectCannedACLBucketOwnerFullControl
	}
	if _, err := c.PutObject(ctx, in); err != nil {
		return fmt.Errorf("aws: put s3://%s/%s: %w", bucket, key, err)
	}
	return nil
}

// Get reads s3://bucket/key. Missing keys match fs.ErrNotExist.
func (s *ObjectStore) Get(ctx context.Context, bucket, key string) (io.ReadCloser, error) {
	out, err := s.s3.GetObject(ctx, &s3.GetObjectInput{Bucket: sdkaws.String(bucket), Key: sdkaws.String(key)})
	if err != nil {
		if isNotFound(err) {
			return nil, fmt.Errorf("aws: s3://%s/%s: %w", bucket, key, fs.ErrNotExist)
		}
		return nil, fmt.Errorf("aws: get s3://%s/%s: %w", bucket, key, err)
	}
	return out.Body, nil
}

// List returns the sorted keys under prefix.
func (s *ObjectStore) List(ctx context.Context, bucket, prefix string) ([]string, error) {
	keys := []string{}
	p := s3.NewListObjectsV2Paginator(s.s3, &s3.ListObjectsV2Input{Bucket: sdkaws.String(bucket), Prefix: sdkaws.String(prefix)})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("aws: list s3://%s/%s: %w", bucket, prefix, err)
		}
		for _, o := range page.Contents {
			keys = append(keys, sdkaws.ToString(o.Key))
		}
	}
	slices.Sort(keys)
	return keys, nil
}

func isNotFound(err error) bool {
	var nsk *types.NoSuchKey
	if errors.As(err, &nsk) {
		return true
	}
	var nf *types.NotFound
	if errors.As(err, &nf) {
		return true
	}
	var api smithy.APIError
	if errors.As(err, &api) {
		switch api.ErrorCode() {
		case "NoSuchKey", "NotFound", "ResourceNotFoundException":
			return true
		}
	}
	return false
}
