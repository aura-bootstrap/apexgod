package scoring

import (
	"context"
	"time"

	"fengshen-slicer/generation_server/highlight/domain"
)

type LocalVisionConfig struct {
	BaseURL    string        `json:"base_url"`
	APIKey     string        `json:"-"`
	Model      string        `json:"model"`
	TimeoutSec int           `json:"timeout_sec"`
	MaxRetries int           `json:"-"`
	RetryDelay time.Duration `json:"-"`
}

func DefaultLocalVisionConfig() LocalVisionConfig {
	return LocalVisionConfig{BaseURL: LocalBaseURL, TimeoutSec: DefaultTimeoutSec}
}

func (c LocalVisionConfig) clientConfig() Config {
	return Config{
		Provider: ProviderLocal, BaseURL: c.BaseURL, APIKey: c.APIKey, Model: c.Model,
		TimeoutSec: c.TimeoutSec, VisionEnabled: true, MaxRetries: c.MaxRetries, RetryDelay: c.RetryDelay,
	}
}

func (c LocalVisionConfig) Validate() error {
	return c.clientConfig().Validate()
}

type LocalVisionClient struct {
	client *Client
}

func NewLocalVisionClient(config LocalVisionConfig) (*LocalVisionClient, error) {
	clientConfig := config.clientConfig()
	if err := clientConfig.Validate(); err != nil {
		return nil, newError(ErrorKindLocalVision, 0, config.APIKey, "invalid local vision configuration", SanitizeError(err, config.APIKey))
	}
	client, err := NewClient(clientConfig)
	if err != nil {
		return nil, newError(ErrorKindLocalVision, 0, config.APIKey, "cannot create local vision client", SanitizeError(err, config.APIKey))
	}
	return &LocalVisionClient{client: client}, nil
}

func (c *LocalVisionClient) ScoreEvents(ctx context.Context, request CandidateInput) ([]*RawEvent, error) {
	if domain.IsAudioTextAnalysis(request.AnalysisChain) || request.AudioFeatures != nil {
		return nil, newError(ErrorKindLocalVision, 0, c.client.config.APIKey, "local vision requires a separate visual review request", nil)
	}
	return c.client.ScoreEvents(ctx, request)
}
