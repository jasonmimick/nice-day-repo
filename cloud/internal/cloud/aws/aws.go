// SPDX-License-Identifier: Apache-2.0

package aws

import (
	"context"
	"errors"
	"fmt"
	"os"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud"
)

// Config names the resources the provider uses.
type Config struct {
	KMSKey      string // NICEDAY_KMS_KEY: key id, ARN or alias ARN
	QueuePrefix string // NICEDAY_QUEUE_PREFIX: SQS queue name prefix
}

// New builds the AWS provider from the default credential chain and the
// environment.
func New(ctx context.Context) (cloud.Provider, error) {
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return cloud.Provider{}, fmt.Errorf("aws: load config: %w", err)
	}
	if cfg.Region == "" {
		return cloud.Provider{}, errors.New("aws: no region (set AWS_REGION)")
	}
	return NewWithConfig(cfg, Config{
		KMSKey:      os.Getenv("NICEDAY_KMS_KEY"),
		QueuePrefix: os.Getenv("NICEDAY_QUEUE_PREFIX"),
	}), nil
}

// NewWithConfig builds the provider from an SDK config.
func NewWithConfig(cfg sdkaws.Config, c Config) cloud.Provider {
	stsClient := sts.NewFromConfig(cfg)
	return cloud.Provider{
		Name:    "aws",
		Objects: NewObjectStore(s3.NewFromConfig(cfg), stsClient, func(creds sdkaws.CredentialsProvider) S3API {
			return s3.NewFromConfig(cfg, func(o *s3.Options) { o.Credentials = creds })
		}),
		Secrets: NewSecrets(secretsmanager.NewFromConfig(cfg)),
		KMS:     NewKMS(kms.NewFromConfig(cfg), c.KMSKey),
		Queue:   NewQueue(sqs.NewFromConfig(cfg), c.QueuePrefix),
	}
}
