package highlight

import (
	"fmt"

	"fengshen-slicer/generation_server/highlight/domain"
	"fengshen-slicer/generation_server/highlight/scoring"
)

func NewScorer(snapshot Config, plaintext []byte) (*scoring.Service, error) {
	if err := snapshot.Validate(); err != nil {
		return nil, err
	}
	if domain.IsAudioTextAnalysis(domain.AnalysisChain(snapshot.AnalysisChain)) {
		if err := domain.ValidateExecutionRoute(domain.ExecutionClientDevelopment, domain.ModelExecution(snapshot.ModelExecution), domain.ScoreRoute(snapshot.ScoreRoute)); err != nil {
			return nil, err
		}
	} else if snapshot.ModelExecution != "" && snapshot.ModelExecution != string(domain.ModelExecutionCloud) || snapshot.ScoreRoute != "" && snapshot.ScoreRoute != string(domain.ScoreRouteDirect) {
		return nil, fmt.Errorf("legacy 高光快照路由无效")
	}
	return scoring.NewService(scoring.Config{
		Provider: snapshot.Scoring.Provider, BaseURL: snapshot.Scoring.BaseURL,
		APIKey: string(plaintext), Model: snapshot.Scoring.Model,
		TimeoutSec: snapshot.Scoring.TimeoutSec, VisionEnabled: snapshot.Scoring.VisionEnabled,
	})
}
