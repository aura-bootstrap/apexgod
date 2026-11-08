package domain

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type requirementCoverageEvidence struct {
	file     string
	test     string
	surfaces []string
}

type requirementCoverageRow struct {
	requirement int
	evidence    []requirementCoverageEvidence
}

func TestHighlightLocalModelRequirementsCoverageMatrix(t *testing.T) {
	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("无法定位需求覆盖矩阵")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(currentFile), "..", "..", "..", ".."))
	matrix := []requirementCoverageRow{
		{1, []requirementCoverageEvidence{
			{"src/generation_server/highlight/pipeline/audio_text_test.go", "func TestAudioTextPipelineUsesSharedAudioInputWithoutVisualCalls(", []string{"local", "generation"}},
			{"src/generation_server/highlightapi/audio_text_test.go", "func TestSharedAudioTextScorerEquivalentAcrossLocalDirectAndHighlightAPI(", []string{"local", "cloud", "generation"}},
		}},
		{2, []requirementCoverageEvidence{
			{"src/generation_server/highlight/audio/vad_test.go", "func TestNoiseFloorAndVADQuietConstantNoiseAndDynamicSpeech(", []string{"local", "generation"}},
			{"src/generation_server/highlight/audio/metrics_test.go", "func TestStatementAndCandidateSpeechRateAndSource(", []string{"local", "generation"}},
			{"src/generation_server/highlight/audio/analyzer_test.go", "func TestOptionalSoundEventAbsenceFailureAndInvalidResultsDoNotBlock(", []string{"local", "generation", "failure"}},
		}},
		{3, []requirementCoverageEvidence{
			{"src/generation_server/highlight/transcript/audio_text_test.go", "func TestAudioTextSourceOrderSubtitleCacheThenWhisper(", []string{"local", "generation"}},
			{"src/generation_server/highlight/analysis/audio_candidates_test.go", "func TestAudioCandidatesGroupStatementsAtPausesWithinDurationLimits(", []string{"local", "generation"}},
			{"src/generation_server/highlight/analysis/audio_candidates_test.go", "func TestSpeakerHintsAndOverlapGuardProtectCandidateBoundaries(", []string{"local", "generation"}},
		}},
		{4, []requirementCoverageEvidence{
			{"src/generation_server/highlight/scoring/text_protocol_test.go", "func TestParseTextResponseStrictMultiEventMatrix(", []string{"local", "cloud", "generation", "failure"}},
			{"src/generation_server/highlight/scoring/text_protocol_test.go", "func TestAudioTextThresholdsCannotBeLowered(", []string{"local", "cloud", "generation"}},
			{"src/user_client/frontend/test/highlight_config_test.dart", "test('新配置默认本地回环，已有缺字段配置保留 legacy cloud'", []string{"user", "local", "cloud", "legacy"}},
		}},
		{5, []requirementCoverageEvidence{
			{"src/generation_server/highlight/scoring/local_transport_test.go", "func TestLocalActualPeerRejectedBeforeRequestBody(", []string{"local", "generation", "failure"}},
			{"src/generation_server/highlight/scoring/local_transport_test.go", "func TestLocalOptionalAuthorizationAndSanitizedErrors(", []string{"local", "generation"}},
			{"src/dev_client/backend/cmd/fengshen-engine/highlight_task_simulation_test.go", "func TestHighlightTaskCompleteLocalSimulationModesAndProtocols(", []string{"dev", "local", "cloud"}},
		}},
		{6, []requirementCoverageEvidence{
			{"src/generation_server/highlight/pipeline/local_vision_test.go", "func TestAudioTextPipelineGatesLocalVisionContactSheets(", []string{"local", "generation"}},
			{"src/generation_server/highlight/pipeline/local_vision_test.go", "func TestAudioTextPipelineRequiresPureVisualDoubleEvidence(", []string{"local", "generation", "failure"}},
			{"src/generation_server/highlight/pipeline/local_vision_test.go", "func TestAudioTextPipelineMergesLocalVisionScoreDeterministically(", []string{"local", "generation"}},
			{"src/generation_server/highlight/scoring/local_vision_test.go", "func TestLocalVisionClientDoesNotFallbackToCloud(", []string{"local", "cloud", "generation", "failure"}},
		}},
		{7, []requirementCoverageEvidence{
			{"src/user_client/backend/cmd/fengshen-engine/highlight_task_simulation_test.go", "func TestHighlightTaskSimulationPreservesCroppingModes(", []string{"user", "local", "cloud"}},
			{"src/dev_client/backend/cmd/fengshen-engine/highlight_task_integration_test.go", "func TestHighlightTaskRealFFmpegFullWindowShuffleIntegration(", []string{"dev", "local"}},
			{"src/generation_server/highlight/pipeline/local_vision_test.go", "func TestAudioTextPipelineKeepsTargetShortfallWithoutUnreviewedFill(", []string{"generation", "failure"}},
		}},
		{8, []requirementCoverageEvidence{
			{"src/generation_server/highlight/plan/legacy_resume_fixture_test.go", "func TestHistoricalCloudVisionCatalogFixtureResumesWithoutRewriteOrAnalysis(", []string{"generation", "cloud", "legacy"}},
			{"src/generation_server/highlight/scoring/candidate_input_test.go", "func TestCandidateInputLegacyJSONAndDefaultsRemainUnchanged(", []string{"generation", "legacy"}},
			{"src/user_client/backend/cmd/fengshen-engine/highlight_task_simulation_test.go", "func TestHighlightTaskSimulationResumeAndConfigRotation(", []string{"user", "cloud", "legacy"}},
		}},
		{9, []requirementCoverageEvidence{
			{"src/generation_server/highlight/pipeline/audio_preparation_test.go", "func TestAudioTextPipelineTranscriptFailureIsIsolatedAndPermanentlySanitized(", []string{"generation", "failure"}},
			{"src/generation_server/highlight/scoring/local_transport_test.go", "func TestLocalRetriesFixedEndpointModelAndNoFallback(", []string{"local", "generation", "failure"}},
			{"src/dev_client/backend/cmd/fengshen-engine/highlight_task_simulation_test.go", "func TestHighlightTaskEpisodeAndCandidateFailureIsolation(", []string{"dev", "failure"}},
		}},
		{10, []requirementCoverageEvidence{
			{"src/user_client/backend/cmd/fengshen-engine/highlight_task_simulation_test.go", "func TestHighlightTaskSimulationTextAndVisualFullChain(", []string{"user", "cloud", "legacy"}},
			{"src/dev_client/backend/cmd/fengshen-engine/highlight_task_simulation_test.go", "func TestHighlightAudioTextTaskSharesPreparedAudioAndSkipsVisualAnalysis(", []string{"dev", "local"}},
			{"src/dev_client/frontend/test/highlight_local_model_test.dart", "test('分类中文诊断不泄露 Key、台词、提示词或模型原始响应'", []string{"dev", "failure"}},
			{"src/generation_server/highlight/scoring/live_text_model_test.go", "func TestLiveLocalTextStrictJSONStability(", []string{"local", "generation"}},
			{"src/generation_server/highlight/pipeline/live_local_vision_test.go", "func TestLiveLocalVisionPureVisualGate(", []string{"local", "generation"}},
		}},
		{11, []requirementCoverageEvidence{
			{"src/admin_client/test/highlight_audio_text_config_test.dart", "test('12.1 新配置默认原生流式并强制禁止云端与本地视觉字段'", []string{"admin", "cloud"}},
			{"src/billing_server/internal/core/highlight_integration_test.go", "func TestAuthorizeHighlightDeviceTaskRefQuotaAndRedactedUsage(", []string{"billing", "cloud"}},
			{"src/billing_server/internal/core/highlight_config_test.go", "func TestHighlightUsageAuditDetailLegacyBytesAndAudioSuffix(", []string{"billing", "legacy"}},
			{"src/generation_server/highlightapi/audio_text_e2e_test.go", "func TestManagementResolveScoreBillingAuditLoopback(", []string{"admin", "billing", "generation", "cloud"}},
		}},
	}

	requiredSurfaces := []string{"local", "cloud", "user", "dev", "admin", "generation", "billing", "legacy", "failure"}
	knownSurfaces := make(map[string]bool, len(requiredSurfaces))
	for _, surface := range requiredSurfaces {
		knownSurfaces[surface] = true
	}
	seenRequirements := make(map[int]bool, len(matrix))
	seenSurfaces := make(map[string]bool, len(requiredSurfaces))
	for _, row := range matrix {
		if row.requirement < 1 || row.requirement > 11 || seenRequirements[row.requirement] {
			t.Fatalf("需求矩阵编号无效或重复: %d", row.requirement)
		}
		seenRequirements[row.requirement] = true
		if len(row.evidence) == 0 {
			t.Fatalf("需求 %d 没有自动化证据", row.requirement)
		}
		for _, evidence := range row.evidence {
			content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(evidence.file)))
			if err != nil {
				t.Fatalf("需求 %d 证据不可读: %s: %v", row.requirement, evidence.file, err)
			}
			text := string(content)
			if !strings.Contains(text, evidence.test) {
				t.Fatalf("需求 %d 证据测试不存在: %s: %s", row.requirement, evidence.file, evidence.test)
			}
			switch filepath.Ext(evidence.file) {
			case ".go":
				if !strings.HasPrefix(evidence.test, "func Test") || (!strings.Contains(text, "t.Fatal") && !strings.Contains(text, "t.Error")) {
					t.Fatalf("需求 %d Go 证据缺少测试或断言: %s", row.requirement, evidence.file)
				}
			case ".dart":
				if !strings.HasPrefix(evidence.test, "test") || (!strings.Contains(text, "expect(") && !strings.Contains(text, "expectLater(")) {
					t.Fatalf("需求 %d Flutter 证据缺少测试或断言: %s", row.requirement, evidence.file)
				}
			default:
				t.Fatalf("需求 %d 证据类型无效: %s", row.requirement, evidence.file)
			}
			if len(evidence.surfaces) == 0 {
				t.Fatalf("需求 %d 证据未标端侧: %s", row.requirement, evidence.test)
			}
			for _, surface := range evidence.surfaces {
				if !knownSurfaces[surface] {
					t.Fatalf("需求 %d 证据端侧无效: %s", row.requirement, surface)
				}
				seenSurfaces[surface] = true
			}
		}
	}
	for requirement := 1; requirement <= 11; requirement++ {
		if !seenRequirements[requirement] {
			t.Errorf("需求 %d 未进入覆盖矩阵", requirement)
		}
	}
	for _, surface := range requiredSurfaces {
		if !seenSurfaces[surface] {
			t.Errorf("端侧未进入覆盖矩阵: %s", surface)
		}
	}
}
