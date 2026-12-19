// SPDX-License-Identifier: Apache-2.0

package aws

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"sync"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud"
)

// SQSAPI is the subset of the SQS client used here.
type SQSAPI interface {
	GetQueueUrl(context.Context, *sqs.GetQueueUrlInput, ...func(*sqs.Options)) (*sqs.GetQueueUrlOutput, error)
	SendMessage(context.Context, *sqs.SendMessageInput, ...func(*sqs.Options)) (*sqs.SendMessageOutput, error)
	ReceiveMessage(context.Context, *sqs.ReceiveMessageInput, ...func(*sqs.Options)) (*sqs.ReceiveMessageOutput, error)
	DeleteMessage(context.Context, *sqs.DeleteMessageInput, ...func(*sqs.Options)) (*sqs.DeleteMessageOutput, error)
}

// Queue maps topics to SQS queues named prefix+topic.
type Queue struct {
	c      SQSAPI
	prefix string
	// WaitSeconds is the long-poll time for Receive (0-20).
	WaitSeconds int32

	mu   sync.Mutex
	urls map[string]string
}

// NewQueue wraps an SQS client.
func NewQueue(c SQSAPI, prefix string) *Queue {
	return &Queue{c: c, prefix: prefix, WaitSeconds: 10, urls: map[string]string{}}
}

func (q *Queue) url(ctx context.Context, topic string) (string, error) {
	if topic == "" {
		return "", errors.New("aws: empty topic")
	}
	q.mu.Lock()
	u, ok := q.urls[topic]
	q.mu.Unlock()
	if ok {
		return u, nil
	}
	out, err := q.c.GetQueueUrl(ctx, &sqs.GetQueueUrlInput{QueueName: sdkaws.String(q.prefix + topic)})
	if err != nil {
		return "", fmt.Errorf("aws: queue %s%s: %w", q.prefix, topic, err)
	}
	u = sdkaws.ToString(out.QueueUrl)
	q.mu.Lock()
	q.urls[topic] = u
	q.mu.Unlock()
	return u, nil
}

// Send enqueues body.
func (q *Queue) Send(ctx context.Context, topic string, body []byte) error {
	u, err := q.url(ctx, topic)
	if err != nil {
		return err
	}
	_, err = q.c.SendMessage(ctx, &sqs.SendMessageInput{QueueUrl: sdkaws.String(u), MessageBody: sdkaws.String(base64.StdEncoding.EncodeToString(body))})
	if err != nil {
		return fmt.Errorf("aws: send to %s: %w", topic, err)
	}
	return nil
}

// Receive long-polls for up to limit (at most 10) messages.
func (q *Queue) Receive(ctx context.Context, topic string, limit int) ([]cloud.Message, error) {
	u, err := q.url(ctx, topic)
	if err != nil {
		return nil, err
	}
	n := int32(min(max(limit, 1), 10))
	out, err := q.c.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{QueueUrl: sdkaws.String(u), MaxNumberOfMessages: n, WaitTimeSeconds: q.WaitSeconds})
	if err != nil {
		return nil, fmt.Errorf("aws: receive from %s: %w", topic, err)
	}
	ms := make([]cloud.Message, 0, len(out.Messages))
	for _, m := range out.Messages {
		b, err := base64.StdEncoding.DecodeString(sdkaws.ToString(m.Body))
		if err != nil {
			return nil, fmt.Errorf("aws: message %s on %s is not base64", sdkaws.ToString(m.MessageId), topic)
		}
		ms = append(ms, cloud.Message{ID: sdkaws.ToString(m.MessageId), Body: b, Receipt: sdkaws.ToString(m.ReceiptHandle)})
	}
	return ms, nil
}

// Ack deletes the message.
func (q *Queue) Ack(ctx context.Context, topic string, m cloud.Message) error {
	u, err := q.url(ctx, topic)
	if err != nil {
		return err
	}
	if _, err := q.c.DeleteMessage(ctx, &sqs.DeleteMessageInput{QueueUrl: sdkaws.String(u), ReceiptHandle: sdkaws.String(m.Receipt)}); err != nil {
		return fmt.Errorf("aws: ack on %s: %w", topic, err)
	}
	return nil
}
