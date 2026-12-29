// Package queue sends event IDs to SQS.
package queue

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
)

// MaxBatch is the most messages SQS accepts in one call.
const MaxBatch = 10

type Queue struct {
	client *sqs.Client
	url    string
}

// New uses the standard AWS settings. AWS_ENDPOINT_URL_SQS points it at a local queue.
func New(ctx context.Context, url string) (*Queue, error) {
	settings, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("load AWS settings: %w", err)
	}
	return &Queue{client: sqs.NewFromConfig(settings), url: url}, nil
}

// Send queues up to MaxBatch event IDs and returns the ones SQS accepted.
// Only the ID is sent, so customer details stay in the database.
func (q *Queue) Send(ctx context.Context, eventIDs []string) ([]string, error) {
	entries := make([]types.SendMessageBatchRequestEntry, len(eventIDs))
	for i, id := range eventIDs {
		entries[i] = types.SendMessageBatchRequestEntry{Id: aws.String(strconv.Itoa(i)), MessageBody: aws.String(id)}
	}
	output, err := q.client.SendMessageBatch(ctx, &sqs.SendMessageBatchInput{QueueUrl: &q.url, Entries: entries})
	if err != nil {
		return nil, fmt.Errorf("send to queue: %w", err)
	}

	var sent []string
	for _, result := range output.Successful {
		i, err := strconv.Atoi(aws.ToString(result.Id))
		if err != nil || i < 0 || i >= len(eventIDs) {
			return nil, fmt.Errorf("send to queue: unexpected result ID %q", aws.ToString(result.Id))
		}
		sent = append(sent, eventIDs[i])
	}
	var failures []error
	for _, failure := range output.Failed {
		failures = append(failures, fmt.Errorf("send to queue: %s: %s", aws.ToString(failure.Code), aws.ToString(failure.Message)))
	}
	return sent, errors.Join(failures...)
}
