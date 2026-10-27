package minimaxh3

import (
	"context"
	"errors"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
)

type SecretsManagerAPI interface {
	GetSecretValue(context.Context, *secretsmanager.GetSecretValueInput, ...func(*secretsmanager.Options)) (*secretsmanager.GetSecretValueOutput, error)
}

type SecretsManagerTokenSource struct {
	client    SecretsManagerAPI
	secretARN string
}

func NewSecretsManagerTokenSource(client SecretsManagerAPI, secretARN string) (*SecretsManagerTokenSource, error) {
	if client == nil || secretARN == "" {
		return nil, errors.New("Secrets Manager client and secret ARN are required")
	}
	return &SecretsManagerTokenSource{client: client, secretARN: secretARN}, nil
}

func (s *SecretsManagerTokenSource) Token(ctx context.Context) (string, error) {
	output, err := s.client.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: aws.String(s.secretARN)})
	if err != nil || output == nil || output.SecretString == nil {
		return "", errors.New("upstream secret could not be read")
	}
	if !validToken(*output.SecretString) {
		return "", errors.New("upstream secret has an invalid form")
	}
	return *output.SecretString, nil
}

var _ TokenSource = (*SecretsManagerTokenSource)(nil)
