package deepseek

import (
	"context"
	"errors"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
)

type SecretsManagerAPI interface {
	GetSecretValue(context.Context, *secretsmanager.GetSecretValueInput, ...func(*secretsmanager.Options)) (*secretsmanager.GetSecretValueOutput, error)
}

type SecretsManagerResolver struct {
	client SecretsManagerAPI
}

func NewSecretsManagerResolver(client SecretsManagerAPI) (*SecretsManagerResolver, error) {
	if client == nil {
		return nil, errors.New("Secrets Manager client is required")
	}
	return &SecretsManagerResolver{client: client}, nil
}

func (r *SecretsManagerResolver) Resolve(ctx context.Context, secretARN string) (string, error) {
	if secretARN == "" || len(secretARN) > 2048 || strings.ContainsAny(secretARN, " \t\r\n") {
		return "", errors.New("upstream secret reference is invalid")
	}
	output, err := r.client.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: aws.String(secretARN)})
	if err != nil || output == nil || output.SecretString == nil {
		return "", errors.New("upstream secret could not be read")
	}
	if !validToken(*output.SecretString) {
		return "", errors.New("upstream secret has an invalid form")
	}
	return *output.SecretString, nil
}

func validToken(token string) bool {
	if token == "" || len(token) > 16<<10 || strings.TrimSpace(token) != token {
		return false
	}
	for _, r := range token {
		if r < 0x21 || r == 0x7f {
			return false
		}
	}
	return true
}

var _ SecretResolver = (*SecretsManagerResolver)(nil)
