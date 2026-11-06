// highlightapi is the independent synchronous highlight scoring Function URL.
// Build: GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o bootstrap ./cmd/highlightapi
package main

import (
	"context"
	"log"
	"os"

	"fengshen-slicer/generation_server/highlightapi"
	"github.com/aws/aws-lambda-go/lambda"
	"github.com/aws/aws-sdk-go-v2/config"
	lambdaservice "github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
)

func main() {
	functionName := os.Getenv("HIGHLIGHT_AUTH_FUNCTION_ARN")
	if functionName == "" {
		log.Fatal("highlightapi: HIGHLIGHT_AUTH_FUNCTION_ARN is required")
	}
	ctx := context.Background()
	awsConfig, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		log.Fatalf("highlightapi AWS config: %v", err)
	}
	authorizer, err := highlightapi.NewLambdaAuthorizer(lambdaservice.NewFromConfig(awsConfig), functionName)
	if err != nil {
		log.Fatalf("highlightapi authorizer: %v", err)
	}
	secrets, err := highlightapi.NewSecretsManagerResolver(secretsmanager.NewFromConfig(awsConfig))
	if err != nil {
		log.Fatalf("highlightapi secrets: %v", err)
	}
	server, err := highlightapi.NewServer(authorizer, secrets, nil)
	if err != nil {
		log.Fatalf("highlightapi server: %v", err)
	}
	lambda.Start(server.HandleLambda)
}
