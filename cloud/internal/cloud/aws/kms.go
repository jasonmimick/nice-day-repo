// SPDX-License-Identifier: Apache-2.0

package aws

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	"github.com/aws/aws-sdk-go-v2/service/kms/types"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud/internal/envelope"
)

// KMSAPI is the subset of the KMS client used here.
type KMSAPI interface {
	GenerateDataKey(context.Context, *kms.GenerateDataKeyInput, ...func(*kms.Options)) (*kms.GenerateDataKeyOutput, error)
	Decrypt(context.Context, *kms.DecryptInput, ...func(*kms.Options)) (*kms.DecryptOutput, error)
}

// KMS is envelope encryption under one KMS key.
type KMS struct {
	c   KMSAPI
	key string
}

// NewKMS uses key (id, ARN or alias) as the cell key.
func NewKMS(c KMSAPI, key string) *KMS { return &KMS{c: c, key: key} }

func encryptionContext(aad []byte) map[string]string {
	h := sha256.Sum256(aad)
	return map[string]string{"niceday": "envelope-v1", "aad_sha256": hex.EncodeToString(h[:])}
}

// Encrypt seals plaintext bound to aad.
func (k *KMS) Encrypt(ctx context.Context, plaintext, aad []byte) ([]byte, error) {
	if k.key == "" {
		return nil, errors.New("aws: NICEDAY_KMS_KEY is not set")
	}
	out, err := k.c.GenerateDataKey(ctx, &kms.GenerateDataKeyInput{
		KeyId:             sdkaws.String(k.key),
		KeySpec:           types.DataKeySpecAes256,
		EncryptionContext: encryptionContext(aad),
	})
	if err != nil {
		return nil, fmt.Errorf("aws: generate data key: %w", err)
	}
	defer envelope.Zero(out.Plaintext)
	return envelope.Seal(out.Plaintext, out.CiphertextBlob, plaintext, aad)
}

// Decrypt opens ciphertext made by Encrypt with the same aad.
func (k *KMS) Decrypt(ctx context.Context, ciphertext, aad []byte) ([]byte, error) {
	w, err := envelope.Wrapped(ciphertext)
	if err != nil {
		return nil, err
	}
	in := &kms.DecryptInput{CiphertextBlob: w, EncryptionContext: encryptionContext(aad)}
	if k.key != "" {
		in.KeyId = sdkaws.String(k.key) // refuse ciphertext wrapped by any other key
	}
	out, err := k.c.Decrypt(ctx, in)
	if err != nil {
		return nil, fmt.Errorf("aws: unwrap data key: %w", err)
	}
	defer envelope.Zero(out.Plaintext)
	return envelope.Open(out.Plaintext, ciphertext, aad)
}
