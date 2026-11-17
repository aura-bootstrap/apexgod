package testsupport

import (
	"context"
	"fmt"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
)

// SecretStore 是 Secrets Manager 的内存替身,供 highlight 秘密链路测试注入。
type SecretStore struct {
	mu        sync.Mutex
	values    map[string]string
	versions  map[string]int
	getErrors map[string]error
}

func NewSecretStore() *SecretStore {
	return &SecretStore{values: make(map[string]string), versions: make(map[string]int), getErrors: make(map[string]error)}
}

func (s *SecretStore) PutSecretValue(_ context.Context, input *secretsmanager.PutSecretValueInput, _ ...func(*secretsmanager.Options)) (*secretsmanager.PutSecretValueOutput, error) {
	if input == nil || input.SecretId == nil || input.SecretString == nil {
		return nil, fmt.Errorf("secret id and value are required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	arn := *input.SecretId
	s.versions[arn]++
	s.values[arn] = *input.SecretString
	version := fmt.Sprintf("version-%d", s.versions[arn])
	return &secretsmanager.PutSecretValueOutput{ARN: aws.String(arn), VersionId: aws.String(version)}, nil
}

func (s *SecretStore) GetSecretValue(_ context.Context, input *secretsmanager.GetSecretValueInput, _ ...func(*secretsmanager.Options)) (*secretsmanager.GetSecretValueOutput, error) {
	if input == nil || input.SecretId == nil {
		return nil, fmt.Errorf("secret id is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.getErrors[*input.SecretId]; err != nil {
		return nil, err
	}
	value, ok := s.values[*input.SecretId]
	if !ok {
		return nil, fmt.Errorf("secret not found")
	}
	return &secretsmanager.GetSecretValueOutput{ARN: input.SecretId, SecretString: aws.String(value)}, nil
}

func (s *SecretStore) SetGetError(arn string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		delete(s.getErrors, arn)
		return
	}
	s.getErrors[arn] = err
}