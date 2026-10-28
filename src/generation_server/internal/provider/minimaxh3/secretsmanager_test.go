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

func TestSecretsManagerResolverReadsRequestedARNEveryTime(t *testing.T) {
	const firstARN = "arn:aws:secretsmanager:ap-east-1:123456789012:secret:minimax"
	const secondARN = "arn:aws:secretsmanager:ap-east-1:123456789012:secret:minimax-rotated"
	calls := 0
	client := secretsManagerFunc(func(_ context.Context, input *secretsmanager.GetSecretValueInput, _ ...func(*secretsmanager.Options)) (*secretsmanager.GetSecretValueOutput, error) {
		calls++
		expected := firstARN
		if calls == 2 {
			expected = secondARN
		}
		if aws.ToString(input.SecretId) != expected {
			t.Errorf("secret id = %q, want %q", aws.ToString(input.SecretId), expected)
		}
		return &secretsmanager.GetSecretValueOutput{SecretString: aws.String(canaryToken)}, nil
	})
	resolver, err := NewSecretsManagerResolver(client)
	if err != nil {
		t.Fatal(err)
	}
	for _, arn := range []string{firstARN, secondARN} {
		token, err := resolver.Resolve(context.Background(), arn)
		if err != nil || token != canaryToken {
			t.Fatalf("token length=%d err=%v", len(token), err)
		}
	}
	if calls != 2 {
		t.Fatalf("secret reads = %d, want 2", calls)
	}
}

func TestSecretsManagerResolverRejectsInvalidValuesWithoutLeaks(t *testing.T) {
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
			resolver, err := NewSecretsManagerResolver(secretsManagerFunc(func(context.Context, *secretsmanager.GetSecretValueInput, ...func(*secretsmanager.Options)) (*secretsmanager.GetSecretValueOutput, error) {
				return test.output, test.err
			}))
			if err != nil {
				t.Fatal(err)
			}
			token, err := resolver.Resolve(context.Background(), "secret-arn")
			if err == nil || token != "" || strings.Contains(err.Error(), canaryToken) {
				t.Fatalf("token length=%d err=%v", len(token), err)
			}
		})
	}
}

func TestSecretsManagerResolverRequiresClientAndARN(t *testing.T) {
	client := secretsManagerFunc(func(context.Context, *secretsmanager.GetSecretValueInput, ...func(*secretsmanager.Options)) (*secretsmanager.GetSecretValueOutput, error) {
		return nil, nil
	})
	if _, err := NewSecretsManagerResolver(nil); err == nil {
		t.Fatal("nil client accepted")
	}
	resolver, err := NewSecretsManagerResolver(client)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := resolver.Resolve(context.Background(), ""); err == nil {
		t.Fatal("empty ARN accepted")
	}
}
