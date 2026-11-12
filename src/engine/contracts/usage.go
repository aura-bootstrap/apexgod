package contracts

// ProviderUsage is normalized metering; upstream usage envelopes stay in adapters.
type ProviderUsage struct {
	TotalSeconds      int64 `json:"total_seconds,omitempty"`
	InputSeconds      int64 `json:"input_seconds,omitempty"`
	OutputSeconds     int64 `json:"output_seconds,omitempty"`
	InputImageCount   int64 `json:"input_image_count,omitempty"`
	InputAudioSeconds int64 `json:"input_audio_seconds,omitempty"`
	TotalTokens       int64 `json:"total_tokens,omitempty"`
	PromptTokens      int64 `json:"prompt_tokens,omitempty"`
	CompletionTokens  int64 `json:"completion_tokens,omitempty"`
}
