// generationapi is the Lambda Function URL entry for the independent V3 data plane.
// Build: GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o bootstrap ./cmd/generationapi
package main

import (
	"context"
	"log"
	"os"

	"fengshen-slicer/generation_server/internal/api"
	"fengshen-slicer/generation_server/internal/artifacts"
	"fengshen-slicer/generation_server/internal/images"
	"fengshen-slicer/generation_server/internal/jobs"
	"fengshen-slicer/generation_server/internal/worker"
	"github.com/aws/aws-lambda-go/lambda"
	"github.com/aws/aws-sdk-go-v2/config"
	lambdaservice "github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
)

func requiredEnvironment(name string) string {
	value := os.Getenv(name)
	if value == "" {
		log.Fatalf("generationapi: %s is required", name)
	}
	return value
}

func main() {
	ctx := context.Background()
	table := requiredEnvironment("GENERATION_TABLE")
	bucket := requiredEnvironment("GENERATION_ARTIFACT_BUCKET")
	queueURL := requiredEnvironment("GENERATION_QUEUE_URL")
	authFunction := requiredEnvironment("GENERATION_AUTH_FUNCTION_ARN")
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		log.Fatalf("generationapi AWS config: %v", err)
	}
	database, err := jobs.NewDynamoDBClient(cfg)
	if err != nil {
		log.Fatalf("generationapi database: %v", err)
	}
	repository, err := jobs.NewDynamoDBRepository(database, table)
	if err != nil {
		log.Fatalf("generationapi repository: %v", err)
	}
	store, err := artifacts.NewS3Store(s3.NewFromConfig(cfg), bucket)
	if err != nil {
		log.Fatalf("generationapi artifact store: %v", err)
	}
	dispatcher, err := worker.NewSQSDispatcher(sqs.NewFromConfig(cfg), queueURL)
	if err != nil {
		log.Fatalf("generationapi dispatcher: %v", err)
	}
	authorizer, err := api.NewLambdaAuthorizer(lambdaservice.NewFromConfig(cfg), authFunction)
	if err != nil {
		log.Fatalf("generationapi authorizer: %v", err)
	}
	faces, err := images.NewOpenCVFaceValidator()
	if err != nil {
		log.Fatalf("generationapi local OpenCV face validator: %v", err)
	}
	imageService, err := images.NewService(store, images.NewJobRepository(repository), faces, images.DefaultLimits())
	if err != nil {
		log.Fatalf("generationapi image service: %v", err)
	}
	server, err := api.NewServer(repository, authorizer, store, imageService, dispatcher)
	if err != nil {
		log.Fatalf("generationapi server: %v", err)
	}
	server.SetGenerationDisabled(!api.GenerationModeEnabled())
	lambda.Start(server.HandleLambda)
}
