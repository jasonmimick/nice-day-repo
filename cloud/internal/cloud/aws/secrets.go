// SPDX-License-Identifier: Apache-2.0

package aws

import (
	"context"
	"fmt"
	"io/fs"
	"sync"
	"time"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
)

// SecretsTTL is how long a secret value is cached (contract: at most 5 min).
const SecretsTTL = 5 * time.Minute

// SecretsAPI is the subset of the Secrets Manager client used here.
type SecretsAPI interface {
	GetSecretValue(context.Context, *secretsmanager.GetSecretValueInput, ...func(*secretsmanager.Options)) (*secretsmanager.GetSecretValueOutput, error)
}

// Secrets reads Secrets Manager with a short cache.
type Secrets struct {
	c   SecretsAPI
	now func() time.Time

	mu    sync.Mutex
	cache map[string]cached
}

type cached struct {
	v  []byte
	at time.Time
}

// NewSecrets wraps a Secrets Manager client.
func NewSecrets(c SecretsAPI) *Secrets {
	return &Secrets{c: c, now: time.Now, cache: map[string]cached{}}
}

// Get returns the current value of secret name (name or ARN).
func (s *Secrets) Get(ctx context.Context, name string) ([]byte, error) {
	s.mu.Lock()
	if e, ok := s.cache[name]; ok && s.now().Sub(e.at) < SecretsTTL {
		s.mu.Unlock()
		return append([]byte(nil), e.v...), nil
	}
	s.mu.Unlock()
	out, err := s.c.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: sdkaws.String(name)})
	if err != nil {
		if isNotFound(err) {
			return nil, fmt.Errorf("aws: secret %s: %w", name, fs.ErrNotExist)
		}
		return nil, fmt.Errorf("aws: get secret %s: %w", name, err)
	}
	var v []byte
	if out.SecretString != nil {
		v = []byte(*out.SecretString)
	} else {
		v = append([]byte(nil), out.SecretBinary...)
	}
	s.mu.Lock()
	s.cache[name] = cached{v: v, at: s.now()}
	s.mu.Unlock()
	return append([]byte(nil), v...), nil
}
