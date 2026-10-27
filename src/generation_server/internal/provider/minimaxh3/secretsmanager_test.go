package minimaxh3

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
)

type secretsManagerFunc func(context.Context, *secretsmanager.GetSecretValueInput, ...func(*secretsmanager.Options)) (*secretsmanager.GetSecretValueOutput, error)

func (function secretsManagerFunc) GetSecretValue(ctx context.Context, input *secretsmanager.GetSecretValueInput, options ...func(*secretsmanager.Options)) (*secretsmanager.GetSecretValueOutput, error) {
	return function(ctx, input, options...)
}

func TestSecretsManagerTokenSourceReadsRawSecret(t *testing.T) {
	const arn = "arn:aws:secretsmanager:ap-east-1:123456789012:secret:minimax-h3"
	client := secretsManagerFunc(func(_ context.Context, input *secretsmanager.GetSecretValueInput, _ ...func(*secretsmanager.Options)) (*secretsmanager.GetSecretValueOutput, error) {
		if aws.ToString(input.SecretId) != arn {
			t.Errorf("secret id = %q", aws.ToString(input.SecretId))
		}
		return &secretsmanager.GetSecretValueOutput{SecretString: aws.String(canaryToken)}, nil
	})
	source, err := NewSecretsManagerTokenSource(client, arn)
	if err != nil {
		t.Fatal(err)
	}
	token, err := source.Token(context.Background())
	if err != nil || token != canaryToken {
		t.Fatalf("token length=%d err=%v", len(token), err)
	}
}

func TestSecretsManagerTokenSourceRejectsInvalidValuesWithoutLeaks(t *testing.T) {
	tests := []struct {
		name   string
		output *secretsmanager.GetSecretValueOutput
		err    error
	}{
		{"backend error", nil, errors.New("backend " + canaryToken)},
		{"nil output", nil, nil},
		{"binary only", &secretsmanager.GetSecretValueOutput{SecretBinary: []byte(canaryToken)}, nil},
		{"empty", &secretsmanager.GetSecretValueOutput{SecretString: aws.String("")}, nil},
		{"surrounding whitespace", &secretsmanager.GetSecretValueOutput{SecretString: aws.String(" " + canaryToken)}, nil},
		{"control character", &secretsmanager.GetSecretValueOutput{SecretString: aws.String(canaryToken + "\n")}, nil},
		{"too long", &secretsmanager.GetSecretValueOutput{SecretString: aws.String(strings.Repeat("x", 16<<10+1))}, nil},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			source, err := NewSecretsManagerTokenSource(secretsManagerFunc(func(context.Context, *secretsmanager.GetSecretValueInput, ...func(*secretsmanager.Options)) (*secretsmanager.GetSecretValueOutput, error) {
				return test.output, test.err
			}), "secret-arn")
			if err != nil {
				t.Fatal(err)
			}
			token, err := source.Token(context.Background())
			if err == nil || token != "" || strings.Contains(err.Error(), canaryToken) {
				t.Fatalf("token length=%d err=%v", len(token), err)
			}
		})
	}
}

func TestSecretsManagerTokenSourceRequiresClientAndARN(t *testing.T) {
	client := secretsManagerFunc(func(context.Context, *secretsmanager.GetSecretValueInput, ...func(*secretsmanager.Options)) (*secretsmanager.GetSecretValueOutput, error) {
		return nil, nil
	})
	if _, err := NewSecretsManagerTokenSource(nil, "arn"); err == nil {
		t.Fatal("nil client accepted")
	}
	if _, err := NewSecretsManagerTokenSource(client, ""); err == nil {
		t.Fatal("empty ARN accepted")
	}
}
