// generationworker consumes SQS and EventBridge Scheduler recovery events.
// Build: GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o bootstrap ./cmd/generationworker
package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"strings"
	"time"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/generation_server/fake"
	"fengshen-slicer/generation_server/internal/artifacts"
	"fengshen-slicer/generation_server/internal/jobs"
	"fengshen-slicer/generation_server/internal/provider"
	"fengshen-slicer/generation_server/internal/provider/deepseek"
	"fengshen-slicer/generation_server/internal/provider/minimaxh3"
	"fengshen-slicer/generation_server/internal/worker"
	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-lambda-go/lambda"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
)

var engine *worker.Worker
var repository jobs.Repository
var dispatcher *worker.SQSDispatcher
var eventLogger = log.New(os.Stderr, "", 0)

func logEvent(event, jobID, errorCode string) {
	payload, _ := json.Marshal(map[string]string{"event": event, "job_id": jobID, "error_code": errorCode})
	// Keep the complete log line as JSON so the CloudWatch JSON metric filter
	// can match needs_review without a timestamp prefix.
	eventLogger.Print(string(payload))
}

func handle(ctx context.Context, raw json.RawMessage) (any, error) {
	if !strings.EqualFold(strings.TrimSpace(os.Getenv("FENGSHEN_GENERATION_MODE")), "enabled") {
		return map[string]string{"status": "generation_mode_disabled"}, nil
	}
	var scheduled struct {
		Action string `json:"action"`
		Limit  int    `json:"limit"`
	}
	if err := json.Unmarshal(raw, &scheduled); err == nil && scheduled.Action == "dispatch_due" {
		count, err := worker.DispatchDue(ctx, repository, dispatcher, time.Now().UTC(), scheduled.Limit)
		return map[string]int{"dispatched": count}, err
	}
	var event events.SQSEvent
	if err := json.Unmarshal(raw, &event); err != nil || len(event.Records) == 0 {
		return nil, errors.New("unsupported generation worker event")
	}
	response := events.SQSEventResponse{BatchItemFailures: []events.SQSBatchItemFailure{}}
	for _, record := range event.Records {
		message, err := worker.ParseMessage(record.Body)
		if err == nil {
			err = engine.Process(ctx, message.JobID)
		}
		if err != nil {
			logEvent("worker_retry", message.JobID, string(contracts.NormalizeError(err).Code))
			response.BatchItemFailures = append(response.BatchItemFailures, events.SQSBatchItemFailure{ItemIdentifier: record.MessageId})
		}
	}
	return response, nil
}

func registerMiniMax(registry *provider.Registry, resolver minimaxh3.SecretResolver, images minimaxh3.ImageStore) error {
	return registry.RegisterFactory(minimaxh3.Name, func(snapshot contracts.ExecutionSnapshot) (contracts.Provider, error) {
		return minimaxh3.New(minimaxh3.Config{
			Execution: snapshot.MiniMax, SecretResolver: resolver, ImageStore: images,
		})
	})
}

func main() {
	ctx := context.Background()
	table := os.Getenv("GENERATION_TABLE")
	bucket := os.Getenv("GENERATION_ARTIFACT_BUCKET")
	queueURL := os.Getenv("GENERATION_QUEUE_URL")
	fakeEnabled := os.Getenv("GENERATION_ENABLE_FAKE") == "true"
	if table == "" || bucket == "" || queueURL == "" {
		log.Fatal("generationworker: storage and queue configuration are required")
	}
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		log.Fatalf("generationworker AWS config: %v", err)
	}
	database, err := jobs.NewDynamoDBClient(cfg)
	if err != nil {
		log.Fatalf("generationworker database: %v", err)
	}
	repository, err = jobs.NewDynamoDBRepository(database, table)
	if err != nil {
		log.Fatalf("generationworker repository: %v", err)
	}
	store, err := artifacts.NewS3Store(s3.NewFromConfig(cfg), bucket)
	if err != nil {
		log.Fatalf("generationworker artifact store: %v", err)
	}
	dispatcher, err = worker.NewSQSDispatcher(sqs.NewFromConfig(cfg), queueURL)
	if err != nil {
		log.Fatalf("generationworker dispatcher: %v", err)
	}
	registry := provider.NewRegistry()
	resolver, err := minimaxh3.NewSecretsManagerResolver(secretsmanager.NewFromConfig(cfg))
	if err == nil {
		err = registerMiniMax(registry, resolver, store)
	}
	if err != nil {
		log.Fatalf("generationworker MiniMax provider: %v", err)
	}
	if fakeEnabled {
		if err := registry.Register("fake", fake.New(fake.Config{CancelSupported: true})); err != nil {
			log.Fatalf("generationworker fake provider: %v", err)
		}
	}
	engine, err = worker.New(repository, registry, store, func(snapshot contracts.ExecutionSnapshot) (contracts.TextRefiner, error) {
		return deepseek.New(deepseek.Config{Execution: snapshot.DeepSeek, SecretResolver: resolver})
	})
	if err != nil {
		log.Fatalf("generationworker: %v", err)
	}
	engine.OnNeedsReview = func(jobID string) { logEvent("needs_review", jobID, "SUBMIT_UNKNOWN") }
	lambda.Start(handle)
}
