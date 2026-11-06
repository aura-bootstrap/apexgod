package highlightapi

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
)

type SecretsManagerAPI interface {
	GetSecretValue(context.Context, *secretsmanager.GetSecretValueInput, ...func(*secretsmanager.Options)) (*secretsmanager.GetSecretValueOutput, error)
}

type SecretsManagerResolver struct{ client SecretsManagerAPI }

func NewSecretsManagerResolver(client SecretsManagerAPI) (*SecretsManagerResolver, error) {
	if client == nil {
		return nil, errors.New("highlight Secrets Manager client is required")
	}
	return &SecretsManagerResolver{client: client}, nil
}

func (r *SecretsManagerResolver) ResolveSecret(ctx context.Context, arn, version string) (string, error) {
	if strings.TrimSpace(arn) == "" || strings.TrimSpace(version) == "" {
		return "", errors.New("highlight secret execution reference is incomplete")
	}
	output, err := r.client.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: aws.String(arn), VersionId: aws.String(version)})
	if err != nil || output == nil || output.SecretString == nil {
		return "", errors.New("highlight secret is unavailable")
	}
	secret := *output.SecretString
	if secret == "" || len(secret) > 4096 || !utf8.ValidString(secret) || strings.ContainsAny(secret, "\x00\r\n") {
		return "", errors.New("highlight secret is invalid")
	}
	return secret, nil
}
