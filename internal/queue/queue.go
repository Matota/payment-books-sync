// Package queue sends event IDs to SQS and receives them.
package queue

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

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

// hold is how long SQS keeps a received message from other workers. It must be
// longer than a worker spends on one message.
const hold = 2 * time.Minute

type Message struct {
	EventID string
	Attempt int // 1 the first time
	receipt string
}

// Receive waits this long for a message, in whole seconds up to 20. It returns
// false if none came.
func (q *Queue) Receive(ctx context.Context, wait time.Duration) (Message, bool, error) {
	output, err := q.client.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{
		QueueUrl:                    &q.url,
		MaxNumberOfMessages:         1,
		WaitTimeSeconds:             int32(wait.Seconds()),
		VisibilityTimeout:           int32(hold.Seconds()),
		MessageSystemAttributeNames: []types.MessageSystemAttributeName{types.MessageSystemAttributeNameApproximateReceiveCount},
	})
	if err != nil {
		return Message{}, false, fmt.Errorf("receive from queue: %w", err)
	}
	if len(output.Messages) == 0 {
		return Message{}, false, nil
	}
	message := output.Messages[0]
	attempt, err := strconv.Atoi(message.Attributes[string(types.MessageSystemAttributeNameApproximateReceiveCount)])
	if err != nil {
		return Message{}, false, fmt.Errorf("receive from queue: no receive count: %w", err)
	}
	return Message{EventID: aws.ToString(message.Body), Attempt: attempt, receipt: aws.ToString(message.ReceiptHandle)}, true, nil
}

// Done removes a handled message.
func (q *Queue) Done(ctx context.Context, message Message) error {
	if _, err := q.client.DeleteMessage(ctx, &sqs.DeleteMessageInput{QueueUrl: &q.url, ReceiptHandle: &message.receipt}); err != nil {
		return fmt.Errorf("remove from queue: %w", err)
	}
	return nil
}

// Retry makes a message available again after a delay. After five attempts SQS
// moves it to the dead-letter queue instead.
func (q *Queue) Retry(ctx context.Context, message Message, after time.Duration) error {
	if _, err := q.client.ChangeMessageVisibility(ctx, &sqs.ChangeMessageVisibilityInput{
		QueueUrl: &q.url, ReceiptHandle: &message.receipt, VisibilityTimeout: int32(after.Seconds()),
	}); err != nil {
		return fmt.Errorf("delay retry: %w", err)
	}
	return nil
}
