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

func TestModelCenterSoleRouteRequirementsCoverageMatrix(t *testing.T) {
	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("无法定位需求覆盖矩阵")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(currentFile), "..", "..", "..", ".."))
	matrix := []requirementCoverageRow{
		{1, []requirementCoverageEvidence{
			{"src/engine/modelclient/contract_test.go", "func TestRuntimeRoutesMatchCenterAllowList(", []string{"local", "generation"}},
			{"src/engine/modelclient/highlightclient/contract_test.go", "func TestMissingBindingsNeverFallback(", []string{"local", "generation", "failure"}},
			{"src/engine/internal/user/engine/center_timbre_test.go", "func TestOrdinaryCenterModelErrorNeverFallsBack(", []string{"user", "local", "failure"}},
			{"src/engine/internal/user/timbre/timbre_test.go", "func TestProcessMissingCenterModelsIsFatal(", []string{"user", "local", "failure"}},
		}},
		{2, []requirementCoverageEvidence{
			{"src/engine/internal/user/config/highlight_local_source_test.go", "func TestHighlightArchiveProjectionDropsDeletedFields(", []string{"user", "local", "legacy"}},
			{"src/engine/internal/user/config/highlight_center_test.go", "func TestCenterDecoderRejectsUnknownPrivateFieldsAndTrailingJSON(", []string{"user", "local", "failure"}},
			{"src/engine/internal/dev/highlight/config_test.go", "func TestDefaultConfigAndValidation(", []string{"dev", "local", "failure"}},
			{"src/engine/highlight/subtitle/subtitle_test.go", "func TestParseFile(", []string{"local", "generation"}},
		}},
		{3, []requirementCoverageEvidence{
			{"src/engine/highlight/scoring/candidate_input_test.go", "func TestCandidateInputOldJSONSemanticsRemainUnchanged(", []string{"local", "generation", "legacy"}},
			{"src/engine/highlight/scoring/public_errors_test.go", "func TestSharedErrorContractMatchesGoStableCodes(", []string{"local", "generation", "failure"}},
			{"src/engine/highlightapi/types_test.go", "func TestPublicConfigScoringSelectionDisabledWire(", []string{"local", "billing", "generation"}},
			{"src/engine/highlight/domain/export_policy_test.go", "func TestExportPolicyStrictWire(", []string{"local", "generation"}},
		}},
		{4, []requirementCoverageEvidence{
			{"src/engine/highlight/pipeline/center_vision_test.go", "func TestCenterVisionRequiredRoute(", []string{"local", "generation"}},
			{"src/engine/highlight/pipeline/center_vision_test.go", "func TestCenterVisionReviewFailurePolicy(", []string{"local", "generation", "failure"}},
			{"src/engine/highlight/pipeline/local_vision_test.go", "func TestAudioTextPipelineIsolatesLocalVisionFailures(", []string{"local", "generation", "failure"}},
			{"src/engine/highlight/pipeline/audio_text_test.go", "func TestAudioTextPipelineWithoutLocalVisionProducesNoPureVisualCandidates(", []string{"local", "generation"}},
		}},
		{5, []requirementCoverageEvidence{
			{"src/engine/internal/user/timbre/models_test.go", "func TestModelsFailureLeavesMasterBytesIntact(", []string{"user", "local", "failure"}},
			{"src/engine/internal/dev/engine/center_timbre_test.go", "func TestCenterTimbreMissingModelsStopsBeforeLegacySidecar(", []string{"dev", "local", "failure"}},
			{"src/engine/internal/user/timbre/models_test.go", "func TestModelsDisabledAndDSP(", []string{"user", "local", "generation"}},
			{"src/engine/internal/user/compose/compose_test.go", "func TestBuildAudioChainTimbreColoring(", []string{"user", "local", "generation"}},
		}},
		{6, []requirementCoverageEvidence{
			{"src/engine/highlight/domain/execution_route_test.go", "func TestExecutionRouteParsersAcceptOnlyCenter(", []string{"local", "generation"}},
			{"src/engine/highlight/domain/execution_route_test.go", "func TestValidateExecutionRouteRejectsEveryNonCenterCombination(", []string{"local", "failure"}},
			{"src/engine/highlight/catalog/center_execution_test.go", "func TestCenterExecutionRejectsBareIdentityAndEveryHistoricalRoute(", []string{"local", "generation", "legacy"}},
			{"src/engine/internal/dev/highlight/config_identity_test.go", "func TestNonCenterIdentityIsConvergedOnSave(", []string{"dev", "local", "legacy"}},
		}},
		{7, []requirementCoverageEvidence{
			{"src/engine/internal/user/config/config_test.go", "func TestDecodeLocalRejectsIncompleteAndExtraShape(", []string{"user", "local", "failure"}},
			{"src/engine/internal/dev/config/local_test.go", "func TestDecodeLocalRejectsUnknownAndMissing(", []string{"dev", "local", "failure"}},
			{"src/engine/internal/user/config/highlight_model_config_test.go", "func TestHighlightExportOverrideValidationAndRefExclusion(", []string{"user", "local"}},
			{"src/engine/internal/dev/highlight/config_local_test.go", "func TestPublicConfigHashExcludesSecretRevision(", []string{"dev", "local"}},
		}},
		{8, []requirementCoverageEvidence{
			{"src/billing_server/internal/core/highlight_config_test.go", "func TestHighlightDomainRejectsModelDirectFields(", []string{"billing", "admin", "failure"}},
			{"src/billing_server/internal/core/params_defaults_test.go", "func TestParamsDefaultsTableContract(", []string{"billing", "admin", "generation"}},
			{"src/billing_server/internal/core/params_defaults_test.go", "func TestParamsDefaultsHighlightDomainMatchesServer(", []string{"billing", "admin", "dev"}},
			{"src/billing_server/internal/core/highlight_config_test.go", "func TestHighlightScoringSelectionDisabledDelivery(", []string{"billing", "admin", "user"}},
		}},
		{9, []requirementCoverageEvidence{
			{"src/billing_server/internal/core/paramlock_internal_test.go", "func TestPickLockV22RoutingBoundary(", []string{"billing", "legacy"}},
			{"src/billing_server/internal/core/paramlock_test.go", "func TestParamLockFreezesRemovedModelFieldsForOldClients(", []string{"billing", "admin", "legacy"}},
			{"src/engine/internal/dev/paramlock/paramlock_mirror_test.go", "func TestPickLockV22RoutingBoundaryMirror(", []string{"dev", "billing", "legacy"}},
			{"src/engine/internal/dev/store/param_locks_test.go", "func TestParamLockVersionMustIncrease(", []string{"dev", "billing", "admin"}},
		}},
		{10, []requirementCoverageEvidence{
			{"src/engine/internal/user/config/highlight_center_test.go", "func TestOldUserHighlightBytesHashAndRecoveryGolden(", []string{"user", "local", "legacy", "failure"}},
			{"src/engine/highlight/plan/legacy_resume_fixture_test.go", "func TestHistoricalCloudVisionCatalogFixtureIsRejectedWithoutRewriteOrAnalysis(", []string{"local", "generation", "legacy", "failure"}},
			{"src/engine/internal/devapp/task_v2_center_contract_test.go", "func TestDevCenterStartSkipsSecretManagerAndLegacyFailsClosed(", []string{"dev", "legacy", "failure"}},
			{"src/engine/internal/user/config/highlight_center_test.go", "func TestCenterExecutionRejectsIncompleteOrMixedIdentity(", []string{"user", "local", "failure"}},
		}},
		{11, []requirementCoverageEvidence{
			{"src/engine/internal/user/deps/deps_test.go", "func TestChecksForModeLists(", []string{"user", "local"}},
			{"src/engine/internal/dev/deps/deps_test.go", "func TestChecksForModeLists(", []string{"dev", "local"}},
			{"src/engine/internal/user/deps/model_center_test.go", "func TestModelCenterOptionalTimbreComponents(", []string{"user", "local", "generation"}},
			{"src/engine/modelclient/inventory_compose_test.go", "func TestDependenciesComposesPersistedInventory(", []string{"local", "generation"}},
		}},
		{12, []requirementCoverageEvidence{
			{"src/dev_client/frontend/test/field_parity_test.dart", "test('admin 键集是 dev 子集,dev 仅多 versions_per_process'", []string{"dev", "admin", "user"}},
			{"src/dev_client/frontend/test/field_parity_test.dart", "test('dev/user 共享 widget 与 diff 段逐字节一致'", []string{"dev", "user"}},
			{"src/engine/internal/devapp/mirror_center_test.go", "func TestCenterChainMirrorsUserapp(", []string{"dev", "user"}},
			{"src/user_client/frontend/test/models_test.dart", "test('高光页=管理版可编辑子集分区(空 FieldDef,控件由分区组件注入)'", []string{"user", "admin"}},
		}},
		{13, []requirementCoverageEvidence{
			{"src/engine/assetclient/assets_test.go", "func TestFallbackKeepsExeDirLayout(", []string{"local", "legacy"}},
			{"src/engine/assetclient/assets_test.go", "func TestLoadInstalledManifest(", []string{"local", "legacy"}},
		}},
		{14, []requirementCoverageEvidence{
			{"src/dev_client/frontend/test/highlight_local_model_test.dart", "test('分类中文诊断不泄露 Key、台词、提示词或模型原始响应'", []string{"dev", "failure"}},
			{"src/dev_client/frontend/test/highlight_local_model_test.dart", "test('共享错误码 fixture 与 Go 稳定码保持相同中文分类和脱敏文案'", []string{"dev", "failure", "legacy"}},
			{"src/engine/highlight/scoring/public_errors_test.go", "func TestPublicAudioTextErrorClassifications(", []string{"local", "failure"}},
			{"src/engine/internal/userapp/highlight_task_api_test.go", "func TestHighlightErrorMessageUsesStableChineseDiagnostics(", []string{"user", "failure"}},
		}},
		{15, []requirementCoverageEvidence{
			{"src/engine/modelclient/highlightclient/client_test.go", "func TestCompleteResultDurableBeforeAck(", []string{"local", "generation"}},
			{"src/engine/modelclient/highlightclient/client_test.go", "func TestCompletionRequiredAndFrozenSessionScope(", []string{"local", "generation"}},
			{"src/engine/internal/user/compose/chunkargs_test.go", "func TestBuildChunkArgsAtempoOffset(", []string{"user", "local", "generation"}},
			{"src/billing_server/internal/core/v2_storage_golden_test.go", "func TestV2ParamsStorageGoldenBytes(", []string{"billing", "legacy"}},
			{"src/billing_server/internal/core/highlight_config_test.go", "func TestHighlightConfigDefaultsAndCanonicalHash(", []string{"billing", "legacy"}},
		}},
	}

	// cloud 端侧已随直连与云端评分传输层删除,不再是合法覆盖面。
	requiredSurfaces := []string{"local", "user", "dev", "admin", "generation", "billing", "legacy", "failure"}
	knownSurfaces := make(map[string]bool, len(requiredSurfaces))
	for _, surface := range requiredSurfaces {
		knownSurfaces[surface] = true
	}
	seenRequirements := make(map[int]bool, len(matrix))
	seenSurfaces := make(map[string]bool, len(requiredSurfaces))
	for _, row := range matrix {
		if row.requirement < 1 || row.requirement > 15 || seenRequirements[row.requirement] {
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
	for requirement := 1; requirement <= 15; requirement++ {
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
