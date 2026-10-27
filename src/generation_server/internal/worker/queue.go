package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/generation_server/internal/jobs"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
)

type Message struct {
	JobID string `json:"job_id"`
}

func ParseMessage(body string) (Message, error) {
	var message Message
	if err := json.Unmarshal([]byte(body), &message); err != nil || !contracts.ValidIdentifier(message.JobID) {
		return Message{}, errors.New("invalid generation queue message")
	}
	return message, nil
}

type SQSSendMessageAPI interface {
	SendMessage(context.Context, *sqs.SendMessageInput, ...func(*sqs.Options)) (*sqs.SendMessageOutput, error)
}

type SQSDispatcher struct {
	client   SQSSendMessageAPI
	queueURL string
}

func NewSQSDispatcher(client SQSSendMessageAPI, queueURL string) (*SQSDispatcher, error) {
	if client == nil || queueURL == "" {
		return nil, errors.New("SQS client and queue URL are required")
	}
	return &SQSDispatcher{client: client, queueURL: queueURL}, nil
}

func (d *SQSDispatcher) Dispatch(ctx context.Context, jobID string) error {
	if !contracts.ValidIdentifier(jobID) {
		return errors.New("invalid job id")
	}
	body, err := json.Marshal(Message{JobID: jobID})
	if err != nil {
		return err
	}
	_, err = d.client.SendMessage(ctx, &sqs.SendMessageInput{QueueUrl: aws.String(d.queueURL), MessageBody: aws.String(string(body))})
	return err
}

// DispatchDue recovers durable jobs whose initial queue send failed or whose
// lease/backoff became due. A bounded page keeps Scheduler invocations short.
func DispatchDue(ctx context.Context, repository jobs.Repository, dispatcher interface {
	Dispatch(context.Context, string) error
}, now time.Time, limit int) (int, error) {
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	due, err := repository.Due(ctx, now, limit)
	if err != nil {
		return 0, err
	}
	dispatched := 0
	for _, job := range due {
		if err := dispatcher.Dispatch(ctx, job.ID); err != nil {
			return dispatched, fmt.Errorf("dispatch job %s: %w", job.ID, err)
		}
		dispatched++
	}
	return dispatched, nil
}

type MemoryDispatcher struct {
	mu       sync.Mutex
	messages []string
	Err      error
}

func NewMemoryDispatcher() *MemoryDispatcher { return &MemoryDispatcher{} }

func (d *MemoryDispatcher) Dispatch(_ context.Context, jobID string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.Err != nil {
		return d.Err
	}
	d.messages = append(d.messages, jobID)
	return nil
}

func (d *MemoryDispatcher) Messages() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.messages...)
}

var _ interface {
	Dispatch(context.Context, string) error
} = (*SQSDispatcher)(nil)
