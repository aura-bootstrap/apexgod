import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

import 'package:fengshen_admin_client/api.dart';
import 'package:fengshen_admin_client/pages/highlight_config_section.dart';
import 'package:fengshen_admin_client/state.dart';
import 'package:fengshen_admin_client/theme.dart';
import 'package:fengshen_admin_client/widgets/param_field.dart';

class _HighlightApi extends AdminApi {
  _HighlightApi() : super('', '');

  HighlightConfigSnapshot highlightValue = const HighlightConfigSnapshot();
  Completer<HighlightConfigSnapshot>? nextLoad;
  Object? putError;
  bool conflictNext = false;
  int loadCalls = 0;
  final putRequests = <({HighlightConfig config, int baseVersion})>[];
  final secretRequests = <({HighlightProvider provider, String key})>[];

  @override
  Future<HighlightConfigSnapshot> highlightConfig() async {
    loadCalls++;
    final pending = nextLoad;
    if (pending != null) {
      nextLoad = null;
      return pending.future;
    }
    return highlightValue;
  }

  @override
  Future<HighlightConfigSnapshot> putHighlightConfig(
    HighlightConfig config, {
    required int baseVersion,
  }) async {
    putRequests.add((config: config, baseVersion: baseVersion));
    final error = putError;
    if (error != null) throw error;
    if (conflictNext) {
      conflictNext = false;
      throw const ApiException(409, 'CONFLICT', '高光配置已被他人修改');
    }
    highlightValue = HighlightConfigSnapshot(
      version: highlightValue.version + 1,
      sha256: 'sha-${highlightValue.version + 1}',
      config: config,
      savedAt: 1000 + highlightValue.version + 1,
      actor: 'admin',
      secrets: highlightValue.secrets,
    );
    return highlightValue;
  }

  @override
  Future<HighlightSecretStatus> putHighlightSecret(
    HighlightProvider provider,
    String key,
  ) async {
    secretRequests.add((provider: provider, key: key));
    const status = HighlightSecretStatus(
      isSet: true,
      maskedKey: '********',
      updatedAt: 2000,
    );
    highlightValue = HighlightConfigSnapshot(
      version: highlightValue.version,
      sha256: highlightValue.sha256,
      config: highlightValue.config,
      savedAt: highlightValue.savedAt,
      actor: highlightValue.actor,
      secrets: highlightValue.secrets.withStatus(provider, status),
    );
    return status;
  }

  @override
  Future<Session> login(String user, String password) async =>
      Session('token', user, 'admin');

  @override
  Future<({String username, String role})> me() async =>
      (username: 'admin', role: 'admin');

  @override
  Future<void> logout({bool revoke = true}) async {}
}

Future<AdminState> _loggedState(AdminApi api) async {
  final state = AdminState()..apiFactory = (_, _) => api;
  await state.login('admin', 'pw');
  return state;
}

Future<void> _pumpSection(WidgetTester tester, AdminState state) async {
  tester.view.physicalSize = const Size(1440, 1200);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.resetPhysicalSize);
  addTearDown(tester.view.resetDevicePixelRatio);
  await tester.pumpWidget(
    MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: SingleChildScrollView(
          child: HighlightConfigSection(store: state.highlightConfig, showModels: true),
        ),
      ),
    ),
  );
}

Map<String, dynamic> _legacyPayload() {
  final payload = const HighlightConfig(
    analysisChain: highlightAnalysisChainAudioTextV1,
    provider: HighlightProvider.volcano,
    baseUrl: 'https://ark.cn-beijing.volces.com/api/v3',
    model: 'doubao-vision-pro-32k',
    visionEnabled: true,
  ).toJson()
    ..remove('analysis_chain')
    ..remove('audio_feature_schema')
    ..remove('min_highlights_per_episode');
  payload['vision_enabled'] = true;
  return payload;
}

void main() {
  testWidgets('隐藏 URL 编辑，Provider 切换及版本保存保留非规范历史地址', (tester) async {
    final api = _HighlightApi();
    api.highlightValue = const HighlightConfigSnapshot(
      version: 4,
      config: HighlightConfig(baseUrl: 'https://historic.example/custom/v2'),
    );
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    await _pumpSection(tester, state);
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('highlight-field-base_url')), findsNothing);
    expect(find.byKey(const Key('highlight-endpoint-readonly')), findsOneWidget);
    expect(api.putRequests, isEmpty);
    await tester.ensureVisible(find.byKey(const Key('highlight-provider')));
    await tester.tap(find.byKey(const Key('highlight-provider')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Volcano（火山方舟）').last);
    await tester.pumpAndSettle();
    await tester.enterText(find.byKey(const Key('highlight-field-model')), 'endpoint-new');
    await tester.enterText(find.byKey(const Key('highlight-field-timeout_sec')), '180');
    await tester.ensureVisible(find.byKey(const Key('highlight-config-save')));
    await tester.tap(find.byKey(const Key('highlight-config-save')));
    await tester.pumpAndSettle();
    final saved = api.putRequests.single;
    expect(saved.baseVersion, 4);
    expect(saved.config.baseUrl, 'https://historic.example/custom/v2');
    expect(saved.config.provider, HighlightProvider.volcano);
    expect(saved.config.model, 'endpoint-new');
    expect(saved.config.timeoutSec, 180);
  });

  test('12.1 新配置默认原生流式并强制禁止云端与本地视觉字段', () {
    const config = HighlightConfig();
    expect(config.analysisChain, highlightAnalysisChainAudioTextStreamV1);
    expect(config.audioFeatureSchema, highlightAudioFeatureSchemaV1);
    expect(config.provider, HighlightProvider.deepseek);
    expect(config.baseUrl, 'https://api.deepseek.com/v1');
    expect(config.model, 'deepseek-chat');
    expect(config.model, isNot(contains('vision')));
    expect(config.visionEnabled, isFalse);
    expect(config.minHighlightScore, 0.60);
    expect(config.minCompletenessScore, 0.70);
    expect(config.minHighlightsPerEpisode, 1);
    expect(config.maxHighlightsPerEpisode, 5);
    expect(config.validate(), isNull);
    expect(config.toJson(), hasLength(48));
    expect(config.toJson(), containsPair('min_highlights_per_episode', 1));
    final withoutMinimum = Map<String, dynamic>.from(config.toJson())
      ..remove('min_highlights_per_episode');
    expect(HighlightConfig.fromJson(withoutMinimum).minHighlightsPerEpisode, 1);
    for (final entry in <String, dynamic>{
      'max_candidates_per_episode': 0,
      'stream_window_sec': 30.0,
      'stream_step_sec': 2.0,
      'stream_stable_rounds': 2,
      'stream_timestamp_tolerance_sec': 0.20,
      'stream_finalize_delay_sec': 2.0,
      'vad_noise_floor_percentile': 20.0,
      'vad_enter_offset_db': 10.0,
      'vad_exit_offset_db': 6.0,
      'vad_absolute_enter_dbfs': -50.0,
      'vad_absolute_exit_dbfs': -55.0,
      'vad_enter_frames': 2,
      'vad_exit_frames': 3,
      'vad_min_speech_duration_sec': 0.06,
      'vad_merge_speech_gap_sec': 0.20,
      'vad_pause_threshold_sec': 0.35,
      'pitch_min_hz': 70.0,
      'pitch_max_hz': 350.0,
      'pitch_min_rms': 0.003,
      'pitch_min_confidence': 0.55,
      'pitch_max_zero_crossing_rate': 0.30,
      'overlap_min_consecutive_frames': 3,
      'overlap_min_confidence': 0.60,
    }.entries) {
      expect(config.toJson(), containsPair(entry.key, entry.value), reason: entry.key);
    }
    expect(HighlightConfig.fromJson(config.toJson()).toJson(), config.toJson());

    final batch = config.withField(
      'analysis_chain',
      highlightAnalysisChainAudioTextV1,
    );
    expect(batch.validate(), isNull);
    expect(batch.toJson(), hasLength(25));
    expect(batch.toJson()['analysis_chain'], highlightAnalysisChainAudioTextV1);
    for (final key in highlightExtendedConfigKeys) {
      expect(batch.toJson(), isNot(contains(key)), reason: key);
    }
    expect(HighlightConfig.fromJson(batch.toJson()).toJson(), batch.toJson());

    final edited = config
        .withField('statement_pause_sec', 0.8)
        .withField('long_shot_step_sec', 25)
        .withField('max_context_expansion_sec', 12)
        .withField('candidate_min_sec', 24)
        .withField('candidate_target_sec', 64)
        .withField('candidate_max_sec', 128)
        .withField('min_candidate_start_gap_sec', 18)
        .withField('min_highlights_per_episode', 2)
        .withField('max_highlights_per_episode', 5)
        .withField('candidate_workers', 4)
        .withField('max_event_duration_sec', 140);
    expect(edited.validate(), isNull);
    expect(edited.toJson(), containsPair('statement_pause_sec', 0.8));
    expect(edited.toJson(), containsPair('long_shot_step_sec', 25));
    expect(edited.toJson(), containsPair('max_context_expansion_sec', 12));
    expect(edited.toJson(), containsPair('min_highlights_per_episode', 2));
    expect(edited.toJson(), containsPair('candidate_workers', 4));

    for (final invalid in [
      config.withField('analysis_chain', 'legacy_contact_sheet_v1'),
      config.withField('analysis_chain', 'AUDIO_TEXT_V1'),
      config.withField('analysis_chain', 42),
      config.withField('audio_feature_schema', 'audio_features_v2'),
      config.withField('audio_feature_schema', false),
      config.withField('candidate_workers', 0),
      config.withField('candidate_workers', 5),
      config.withField('min_highlights_per_episode', 0),
      config.withField('min_highlights_per_episode', 10000),
      config.withField('min_highlights_per_episode', 6),
      config.withField('statement_pause_sec', 10.1),
      config.withField('max_context_expansion_sec', 61),
    ]) {
      expect(invalid.validate(), isNotNull);
    }

    const cloudVision = HighlightConfig(visionEnabled: true);
    expect(cloudVision.validate(), contains('不得开启云端视觉'));
    expect(cloudVision.toJson()['vision_enabled'], isFalse);
    const deepSeek = HighlightConfig(
      provider: HighlightProvider.deepseek,
      baseUrl: 'https://api.deepseek.com/v1',
      model: 'deepseek-chat',
      timeoutSec: 180,
    );
    expect(deepSeek.validate(), isNull);
    const volcano = HighlightConfig(
      provider: HighlightProvider.volcano,
      baseUrl: 'https://ark.cn-beijing.volces.com/api/v3',
      model: 'doubao-pro-32k',
    );
    expect(volcano.validate(), isNull);

    final encoded = jsonEncode(edited.toJson());
    for (final forbidden in [
      'local_vision',
      'local_vision_base_url',
      'local_vision_model',
      'local_vision_api_key',
      'contact_sheet_path',
      'api_key',
      'masked_key',
    ]) {
      expect(encoded, isNot(contains(forbidden)), reason: forbidden);
    }
  });

  test('12.1/12.2 完整流式字段保留合法显式零值与边界值', () {
    const config = HighlightConfig();
    final zero = config
        .withField('min_highlight_score', 0)
        .withField('min_completeness_score', 0)
        .withField('min_candidate_start_gap_sec', 0)
        .withField('statement_pause_sec', 0)
        .withField('max_context_expansion_sec', 0)
        .withField('max_lead_sec', 0)
        .withField('max_trail_sec', 0)
        .withField('duplicate_overlap_ratio', 0)
        .withField('max_candidates_per_episode', 0)
        .withField('stream_timestamp_tolerance_sec', 0)
        .withField('stream_finalize_delay_sec', 0)
        .withField('vad_enter_offset_db', 0)
        .withField('vad_exit_offset_db', 0)
        .withField('vad_absolute_enter_dbfs', 0)
        .withField('vad_absolute_exit_dbfs', 0)
        .withField('vad_min_speech_duration_sec', 0)
        .withField('vad_merge_speech_gap_sec', 0)
        .withField('vad_pause_threshold_sec', 0);
    expect(zero.validate(), isNull);
    for (final key in [
      'min_highlight_score',
      'min_completeness_score',
      'min_candidate_start_gap_sec',
      'statement_pause_sec',
      'max_context_expansion_sec',
      'max_lead_sec',
      'max_trail_sec',
      'duplicate_overlap_ratio',
      'max_candidates_per_episode',
      'stream_timestamp_tolerance_sec',
      'stream_finalize_delay_sec',
      'vad_enter_offset_db',
      'vad_exit_offset_db',
      'vad_absolute_enter_dbfs',
      'vad_absolute_exit_dbfs',
      'vad_min_speech_duration_sec',
      'vad_merge_speech_gap_sec',
      'vad_pause_threshold_sec',
    ]) {
      expect(zero.toJson()[key], 0, reason: key);
    }
    expect(HighlightConfig.fromJson(zero.toJson()).toJson(), zero.toJson());

    const boundaries = HighlightConfig(
      minHighlightsPerEpisode: 9999,
      maxHighlightsPerEpisode: 9999,
      maxCandidatesPerEpisode: 9999,
      streamWindowSec: 120,
      streamStepSec: 10,
      streamStableRounds: 5,
      streamTimestampToleranceSec: 2,
      streamFinalizeDelaySec: 10,
      vadNoiseFloorPercentile: 99.9,
      vadEnterOffsetDb: 120,
      vadExitOffsetDb: 120,
      vadAbsoluteEnterDbfs: 0,
      vadAbsoluteExitDbfs: 0,
      vadEnterFrames: 1000,
      vadExitFrames: 1000,
      vadMinSpeechDurationSec: 86400,
      vadMergeSpeechGapSec: 86400,
      vadPauseThresholdSec: 86400,
      pitchMinHz: 50,
      pitchMaxHz: 500,
      pitchMinRms: 1,
      pitchMinConfidence: 1,
      pitchMaxZeroCrossingRate: 1,
      overlapMinConsecutiveFrames: 100,
      overlapMinConfidence: 1,
    );
    expect(boundaries.validate(), isNull);
  });

  test('12.1/12.2 全部新增字段拒绝非有限数、非法整数、越界与跨字段冲突', () {
    const config = HighlightConfig();
    const doubleKeys = [
      'stream_window_sec',
      'stream_step_sec',
      'stream_timestamp_tolerance_sec',
      'stream_finalize_delay_sec',
      'vad_noise_floor_percentile',
      'vad_enter_offset_db',
      'vad_exit_offset_db',
      'vad_absolute_enter_dbfs',
      'vad_absolute_exit_dbfs',
      'vad_min_speech_duration_sec',
      'vad_merge_speech_gap_sec',
      'vad_pause_threshold_sec',
      'pitch_min_hz',
      'pitch_max_hz',
      'pitch_min_rms',
      'pitch_min_confidence',
      'pitch_max_zero_crossing_rate',
      'overlap_min_confidence',
    ];
    for (final key in doubleKeys) {
      for (final value in [double.nan, double.infinity, double.negativeInfinity]) {
        expect(
          config.withField(key, value).validate(),
          contains(key),
          reason: '$key=$value',
        );
      }
    }
    for (final key in [
      'min_highlights_per_episode',
      'max_candidates_per_episode',
      'stream_stable_rounds',
      'vad_enter_frames',
      'vad_exit_frames',
      'overlap_min_consecutive_frames',
    ]) {
      expect(config.withField(key, 1.5).validate(), contains(key), reason: key);
      expect(config.withField(key, '2').validate(), contains(key), reason: key);
    }

    for (final (invalid, field) in <(HighlightConfig, String)>[
      (const HighlightConfig(minHighlightsPerEpisode: 0), 'min_highlights_per_episode'),
      (const HighlightConfig(minHighlightsPerEpisode: 10000), 'min_highlights_per_episode'),
      (
        const HighlightConfig(minHighlightsPerEpisode: 6, maxHighlightsPerEpisode: 5),
        'min_highlights_per_episode',
      ),
      (const HighlightConfig(maxCandidatesPerEpisode: -1), 'max_candidates_per_episode'),
      (const HighlightConfig(maxCandidatesPerEpisode: 10000), 'max_candidates_per_episode'),
      (const HighlightConfig(streamWindowSec: 4.9), 'stream_window_sec'),
      (const HighlightConfig(streamWindowSec: 120.1), 'stream_window_sec'),
      (const HighlightConfig(streamStepSec: 0.49), 'stream_step_sec'),
      (const HighlightConfig(streamStepSec: 10.1), 'stream_step_sec'),
      (const HighlightConfig(streamWindowSec: 5, streamStepSec: 6), 'stream_step_sec'),
      (const HighlightConfig(streamStableRounds: 0), 'stream_stable_rounds'),
      (const HighlightConfig(streamStableRounds: 6), 'stream_stable_rounds'),
      (const HighlightConfig(streamTimestampToleranceSec: -0.1), 'stream_timestamp_tolerance_sec'),
      (const HighlightConfig(streamTimestampToleranceSec: 2.1), 'stream_timestamp_tolerance_sec'),
      (const HighlightConfig(streamFinalizeDelaySec: -0.1), 'stream_finalize_delay_sec'),
      (const HighlightConfig(streamFinalizeDelaySec: 10.1), 'stream_finalize_delay_sec'),
      (const HighlightConfig(vadNoiseFloorPercentile: 0), 'vad_noise_floor_percentile'),
      (const HighlightConfig(vadNoiseFloorPercentile: 100), 'vad_noise_floor_percentile'),
      (const HighlightConfig(vadEnterOffsetDb: -0.1), 'vad_enter_offset_db'),
      (const HighlightConfig(vadEnterOffsetDb: 120.1), 'vad_enter_offset_db'),
      (const HighlightConfig(vadExitOffsetDb: -0.1), 'vad_exit_offset_db'),
      (const HighlightConfig(vadEnterOffsetDb: 5, vadExitOffsetDb: 6), 'vad_exit_offset_db'),
      (const HighlightConfig(vadAbsoluteEnterDbfs: -120.1), 'vad_absolute_enter_dbfs'),
      (const HighlightConfig(vadAbsoluteEnterDbfs: 0.1), 'vad_absolute_enter_dbfs'),
      (const HighlightConfig(vadAbsoluteExitDbfs: -120.1), 'vad_absolute_exit_dbfs'),
      (const HighlightConfig(vadAbsoluteExitDbfs: -40), 'vad_absolute_exit_dbfs'),
      (const HighlightConfig(vadEnterFrames: 0), 'vad_enter_frames'),
      (const HighlightConfig(vadEnterFrames: 1001), 'vad_enter_frames'),
      (const HighlightConfig(vadExitFrames: 0), 'vad_exit_frames'),
      (const HighlightConfig(vadExitFrames: 1001), 'vad_exit_frames'),
      (const HighlightConfig(vadMinSpeechDurationSec: -0.1), 'vad_min_speech_duration_sec'),
      (const HighlightConfig(vadMinSpeechDurationSec: 86400.1), 'vad_min_speech_duration_sec'),
      (const HighlightConfig(vadMergeSpeechGapSec: -0.1), 'vad_merge_speech_gap_sec'),
      (const HighlightConfig(vadMergeSpeechGapSec: 86400.1), 'vad_merge_speech_gap_sec'),
      (const HighlightConfig(vadPauseThresholdSec: -0.1), 'vad_pause_threshold_sec'),
      (const HighlightConfig(vadPauseThresholdSec: 86400.1), 'vad_pause_threshold_sec'),
      (const HighlightConfig(pitchMinHz: 49.9), 'pitch_min_hz'),
      (const HighlightConfig(pitchMinHz: 350, pitchMaxHz: 350), 'pitch_min_hz'),
      (const HighlightConfig(pitchMaxHz: 500.1), 'pitch_max_hz'),
      (const HighlightConfig(pitchMinRms: 0), 'pitch_min_rms'),
      (const HighlightConfig(pitchMinRms: 1.1), 'pitch_min_rms'),
      (const HighlightConfig(pitchMinConfidence: 0), 'pitch_min_confidence'),
      (const HighlightConfig(pitchMinConfidence: 1.1), 'pitch_min_confidence'),
      (const HighlightConfig(pitchMaxZeroCrossingRate: 0), 'pitch_max_zero_crossing_rate'),
      (const HighlightConfig(pitchMaxZeroCrossingRate: 1.1), 'pitch_max_zero_crossing_rate'),
      (const HighlightConfig(overlapMinConsecutiveFrames: 0), 'overlap_min_consecutive_frames'),
      (const HighlightConfig(overlapMinConsecutiveFrames: 101), 'overlap_min_consecutive_frames'),
      (const HighlightConfig(overlapMinConfidence: 0), 'overlap_min_confidence'),
      (const HighlightConfig(overlapMinConfidence: 1.1), 'overlap_min_confidence'),
      (const HighlightConfig(candidateTargetSec: 10, longShotStepSec: 12), 'long_shot_step_sec'),
    ]) {
      expect(invalid.validate(), contains(field), reason: field);
    }
  });

  test('131/134/135 legacy 精确只读解码且 api_key_set 仅投影纯星号', () {
    final legacyPayload = _legacyPayload();
    final snapshot = HighlightConfigSnapshot.fromJson({
      'version': 9,
      'sha256': 'legacy-hash',
      'config': legacyPayload,
      'secrets': {
        'volcano': {
          'api_key_set': true,
          'masked_key': 'abcd1234',
          'key': 'must-not-be-exposed',
        },
      },
    });

    expect(snapshot.config.isLegacy, isTrue);
    expect(snapshot.config.analysisChain, highlightAnalysisChainLegacyContactSheetV1);
    expect(snapshot.config.audioFeatureSchema, isEmpty);
    expect(snapshot.config.visionEnabled, isTrue);
    expect(snapshot.config.validate(), isNull);
    expect(snapshot.config.toJson(), legacyPayload);
    expect(snapshot.config.toJson(), isNot(contains('analysis_chain')));
    expect(snapshot.config.toJson(), isNot(contains('audio_feature_schema')));
    expect(snapshot.config.toJson(), isNot(contains('min_highlights_per_episode')));
    for (final key in highlightExtendedConfigKeys) {
      expect(snapshot.config.toJson(), isNot(contains(key)), reason: key);
    }
    expect(snapshot.secrets.volcano.apiKeySet, isTrue);
    expect(snapshot.secrets.volcano.maskedKey, '********');
    expect(jsonEncode(snapshot.secrets.volcano.maskedKey), isNot(contains('abcd')));

    final partialPayload = Map<String, dynamic>.from(
      const HighlightConfig().toJson(),
    )..remove('audio_feature_schema');
    final partial = HighlightConfigSnapshot.fromJson({
      'version': 10,
      'config': partialPayload,
    });
    expect(partial.config.isLegacy, isFalse);
    expect(partial.config.audioFeatureSchema, isEmpty);
    expect(partial.config.validate(), contains('audio_feature_schema'));

    final explicitLegacy = HighlightConfigSnapshot.fromJson({
      'version': 11,
      'config': const HighlightConfig(
        analysisChain: highlightAnalysisChainLegacyContactSheetV1,
      ).toJson(),
    });
    expect(explicitLegacy.config.isLegacy, isFalse);
    expect(explicitLegacy.config.validate(), contains('analysis_chain'));
  });

  test('134/136 legacy 不自动迁移，显式新草稿仍使用原 baseVersion', () async {
    final api = _HighlightApi();
    api.highlightValue = HighlightConfigSnapshot.fromJson({
      'version': 4,
      'config': _legacyPayload(),
    });
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    final store = state.highlightConfig;
    await store.ensureLoaded();

    store.edit('candidate_workers', 4);
    expect(store.draft.candidateWorkers, 2);
    expect(await store.save(), isFalse);
    expect(api.putRequests, isEmpty);
    expect(store.draft.isLegacy, isTrue);
    expect(store.draft.visionEnabled, isTrue);

    store.startAudioTextRevision();
    expect(store.draft.isLegacy, isFalse);
    expect(store.draft.analysisChain, highlightAnalysisChainAudioTextStreamV1);
    expect(store.draft.audioFeatureSchema, highlightAudioFeatureSchemaV1);
    expect(store.draft.model, 'doubao-pro-32k');
    expect(store.draft.visionEnabled, isFalse);
    expect(store.version, 4);
    expect(api.putRequests, isEmpty);

    store.edit('candidate_workers', 4);
    expect(await store.save(), isTrue);
    expect(api.putRequests.single.baseVersion, 4);
    expect(api.putRequests.single.config.toJson()['vision_enabled'], isFalse);
    expect(store.version, 5);
  });

  test('136 baseVersion 冲突刷新最新高光版本且重试不覆盖他人配置', () async {
    final api = _HighlightApi();
    api.highlightValue = const HighlightConfigSnapshot(
      version: 2,
      config: HighlightConfig(candidateTargetSec: 60, candidateMaxSec: 120),
    );
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    final store = state.highlightConfig;
    await store.ensureLoaded();
    store.edit('statement_pause_sec', 0.9);

    api.highlightValue = const HighlightConfigSnapshot(
      version: 3,
      sha256: 'other-writer',
      config: HighlightConfig(
        candidateTargetSec: 88,
        candidateMaxSec: 120,
        statementPauseSec: 0.7,
      ),
      actor: 'other-admin',
    );
    api.conflictNext = true;
    expect(await store.save(), isFalse);
    expect(api.putRequests.single.baseVersion, 2);
    expect(store.version, 3);
    expect(store.draft.candidateTargetSec, 88);
    expect(store.draft.statementPauseSec, 0.7);
    expect(store.error, contains('已加载最新版本 3'));

    store.edit('statement_pause_sec', 1.0);
    expect(await store.save(), isTrue);
    expect(api.putRequests, hasLength(2));
    expect(api.putRequests.last.baseVersion, 3);
    expect(api.putRequests.last.config.candidateTargetSec, 88);
    expect(api.putRequests.last.config.statementPauseSec, 1.0);
    expect(store.version, 4);
  });

  testWidgets('131/132/138 首帧即投影并在版本切换同步全部音频控制器', (tester) async {
    final api = _HighlightApi();
    final firstLoad = Completer<HighlightConfigSnapshot>();
    api.nextLoad = firstLoad;
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    await _pumpSection(tester, state);
    await tester.pump();

    expect(
      tester.widget<DropdownButtonFormField<String>>(
        find.byKey(const Key('highlight-analysis_chain')),
      ).initialValue,
      highlightAnalysisChainAudioTextStreamV1,
    );
    expect(
      tester.widget<DropdownButtonFormField<String>>(
        find.byKey(const Key('highlight-audio_feature_schema')),
      ).initialValue,
      highlightAudioFeatureSchemaV1,
    );
    for (final entry in const HighlightConfig().toJson().entries.where(
      (entry) => entry.value is num,
    )) {
      final key = entry.key;
      final field = tester.widget<TextFormField>(
        find.byKey(Key('highlight-field-$key')),
      );
      expect(field.controller!.text, isNotEmpty, reason: key);
      expect(field.enabled, isTrue, reason: key);
    }
    final minimumPosition = tester.getTopLeft(
      find.byKey(const Key('highlight-field-min_highlights_per_episode')),
    );
    final maximumPosition = tester.getTopLeft(
      find.byKey(const Key('highlight-field-max_highlights_per_episode')),
    );
    expect(
      minimumPosition.dy < maximumPosition.dy ||
          (minimumPosition.dy == maximumPosition.dy && minimumPosition.dx < maximumPosition.dx),
      isTrue,
      reason: '每集最少高光数必须位于每集最多高光数之前',
    );

    firstLoad.complete(const HighlightConfigSnapshot(
      version: 5,
      config: HighlightConfig(
        candidateMinSec: 23,
        candidateTargetSec: 63,
        candidateMaxSec: 123,
        longShotStepSec: 27,
        statementPauseSec: 0.75,
        maxContextExpansionSec: 11,
        minCandidateStartGapSec: 17,
        maxEventDurationSec: 139,
        minHighlightsPerEpisode: 2,
        maxHighlightsPerEpisode: 6,
        maxCandidatesPerEpisode: 9,
        candidateWorkers: 3,
        streamWindowSec: 40,
        streamStepSec: 3,
        streamStableRounds: 4,
        streamTimestampToleranceSec: 0,
        streamFinalizeDelaySec: 0,
        vadEnterOffsetDb: 0,
        vadExitOffsetDb: 0,
        pitchMinHz: 80,
        overlapMinConsecutiveFrames: 4,
      ),
    ));
    await tester.pumpAndSettle();
    expect(
      tester.widget<TextFormField>(
        find.byKey(const Key('highlight-field-candidate_target_sec')),
      ).controller!.text,
      '63.0',
    );
    expect(
      tester.widget<TextFormField>(
        find.byKey(const Key('highlight-field-statement_pause_sec')),
      ).controller!.text,
      '0.75',
    );
    expect(
      tester.widget<TextFormField>(
        find.byKey(const Key('highlight-field-candidate_workers')),
      ).controller!.text,
      '3',
    );
    for (final entry in state.highlightConfig.draft.toJson().entries.where(
      (entry) => entry.value is num,
    )) {
      expect(
        tester
            .widget<TextFormField>(
              find.byKey(Key('highlight-field-${entry.key}')),
            )
            .controller!
            .text,
        '${entry.value}',
        reason: entry.key,
      );
    }

    api.highlightValue = const HighlightConfigSnapshot(
      version: 6,
      config: HighlightConfig(
        candidateTargetSec: 66,
        candidateMaxSec: 120,
        statementPauseSec: 0.95,
        candidateWorkers: 4,
      ),
    );
    await state.highlightConfig.load();
    await tester.pumpAndSettle();
    expect(
      tester.widget<TextFormField>(
        find.byKey(const Key('highlight-field-candidate_target_sec')),
      ).controller!.text,
      '66.0',
    );
    expect(
      tester.widget<TextFormField>(
        find.byKey(const Key('highlight-field-statement_pause_sec')),
      ).controller!.text,
      '0.95',
    );
    expect(
      tester.widget<TextFormField>(
        find.byKey(const Key('highlight-field-candidate_workers')),
      ).controller!.text,
      '4',
    );
    final vision = tester.widget<SwitchListTile>(
      find.byKey(const Key('highlight-vision-enabled')),
    );
    expect(vision.value, isFalse);
    expect(vision.onChanged, isNull);
    expect(find.textContaining('本地视觉'), findsNothing);
    expect(tester.takeException(), isNull);
  });

  testWidgets('12.2 链选择启用完整流式控件，零值可保存且非法范围阻止保存', (
    tester,
  ) async {
    final api = _HighlightApi();
    api.highlightValue = const HighlightConfigSnapshot(
      version: 3,
      config: HighlightConfig(
        analysisChain: highlightAnalysisChainAudioTextV1,
      ),
    );
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    await _pumpSection(tester, state);
    await tester.pumpAndSettle();

    expect(
      tester.widget<DropdownButtonFormField<String>>(
        find.byKey(const Key('highlight-analysis_chain')),
      ).initialValue,
      highlightAnalysisChainAudioTextV1,
    );
    expect(
      tester.widget<TextFormField>(
        find.byKey(const Key('highlight-field-stream_window_sec')),
      ).enabled,
      isFalse,
    );
    expect(
      tester.widget<TextFormField>(
        find.byKey(const Key('highlight-field-max_candidates_per_episode')),
      ).enabled,
      isFalse,
    );
    expect(
      tester.widget<TextFormField>(
        find.byKey(const Key('highlight-field-candidate_workers')),
      ).enabled,
      isTrue,
    );
    expect(
      tester.widget<TextFormField>(
        find.byKey(const Key('highlight-field-min_highlights_per_episode')),
      ).enabled,
      isTrue,
    );

    await tester.tap(find.byKey(const Key('highlight-analysis_chain')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('audio_text_stream_v1（原生流式 + 即时出片）').last);
    await tester.pumpAndSettle();
    expect(state.highlightConfig.draft.isStreaming, isTrue);
    for (final key in highlightExtendedConfigKeys) {
      expect(
        tester.widget<TextFormField>(
          find.byKey(Key('highlight-field-$key')),
        ).enabled,
        isTrue,
        reason: key,
      );
    }

    await tester.enterText(
      find.byKey(const Key('highlight-field-max_candidates_per_episode')),
      '0',
    );
    await tester.enterText(
      find.byKey(const Key('highlight-field-stream_timestamp_tolerance_sec')),
      '0',
    );
    await tester.enterText(
      find.byKey(const Key('highlight-field-vad_min_speech_duration_sec')),
      '0',
    );
    await tester.enterText(
      find.byKey(const Key('highlight-field-stream_window_sec')),
      '4',
    );
    await tester.ensureVisible(find.byKey(const Key('highlight-config-save')));
    await tester.tap(find.byKey(const Key('highlight-config-save')));
    await tester.pumpAndSettle();
    expect(api.putRequests, isEmpty);
    expect(state.highlightConfig.error, contains('stream_window_sec'));

    await tester.enterText(
      find.byKey(const Key('highlight-field-stream_window_sec')),
      '30',
    );
    await tester.ensureVisible(find.byKey(const Key('highlight-config-save')));
    await tester.tap(find.byKey(const Key('highlight-config-save')));
    await tester.pumpAndSettle();
    expect(api.putRequests, hasLength(1));
    final saved = api.putRequests.single.config;
    expect(saved.analysisChain, highlightAnalysisChainAudioTextStreamV1);
    expect(saved.maxCandidatesPerEpisode, 0);
    expect(saved.streamTimestampToleranceSec, 0);
    expect(saved.vadMinSpeechDurationSec, 0);
    expect(saved.toJson(), hasLength(48));
    expect(tester.takeException(), isNull);
  });

  testWidgets('134/135 legacy 控件只读且秘密眼睛只影响当前输入', (tester) async {
    final api = _HighlightApi();
    api.highlightValue = HighlightConfigSnapshot.fromJson({
      'version': 7,
      'config': _legacyPayload(),
      'secrets': {
        'volcano': {
          'api_key_set': true,
          'masked_key': 's3cr-prefix-and-suffix',
          'key': 'saved-secret-never-rendered',
        },
      },
    });
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    await _pumpSection(tester, state);
    await tester.pumpAndSettle();

    expect(
      tester.widget<TextFormField>(
        find.byKey(const Key('highlight-analysis_chain')),
      ).enabled,
      isFalse,
    );
    expect(
      tester.widget<TextFormField>(
        find.byKey(const Key('highlight-field-candidate_workers')),
      ).enabled,
      isFalse,
    );
    final provider = find.byKey(const Key('highlight-provider'));
    expect(tester.widget<StyledDropdown>(provider).value, 'volcano');
    expect(
      tester.widget<IgnorePointer>(
        find.ancestor(of: provider, matching: find.byType(IgnorePointer)).first,
      ).ignoring,
      isTrue,
    );
    final legacyVision = tester.widget<SwitchListTile>(
      find.byKey(const Key('highlight-vision-enabled')),
    );
    expect(legacyVision.value, isTrue);
    expect(legacyVision.onChanged, isNull);
    expect(
      tester.widget<FilledButton>(
        find.byKey(const Key('highlight-config-save')),
      ).onPressed,
      isNull,
    );
    expect(find.textContaining('saved-secret-never-rendered'), findsNothing);
    expect(find.textContaining('s3cr-prefix-and-suffix'), findsNothing);
    expect(find.text('已设置 ********'), findsOneWidget);

    final volcanoInput = find.byKey(
      const Key('highlight-secret-input-volcano'),
    );
    final deepSeekInput = find.byKey(
      const Key('highlight-secret-input-deepseek'),
    );
    await tester.ensureVisible(deepSeekInput);
    await tester.enterText(volcanoInput, 'current-volcano-input');
    await tester.enterText(deepSeekInput, 'current-deepseek-input');
    expect(tester.widget<TextField>(volcanoInput).obscureText, isTrue);
    expect(tester.widget<TextField>(deepSeekInput).obscureText, isTrue);

    await tester.tap(
      find.byKey(const Key('highlight-secret-visibility-volcano')),
    );
    await tester.pump();
    expect(tester.widget<TextField>(volcanoInput).obscureText, isFalse);
    expect(tester.widget<TextField>(deepSeekInput).obscureText, isTrue);

    await tester.tap(find.byKey(const Key('highlight-secret-save-volcano')));
    await tester.pumpAndSettle();
    expect(api.secretRequests.single.key, 'current-volcano-input');
    expect(tester.widget<TextField>(volcanoInput).controller!.text, isEmpty);
    expect(tester.widget<TextField>(volcanoInput).obscureText, isTrue);
    expect(
      tester.widget<TextField>(deepSeekInput).controller!.text,
      'current-deepseek-input',
    );
    expect(tester.widget<TextField>(deepSeekInput).obscureText, isTrue);
    expect(find.textContaining('current-volcano-input'), findsNothing);

    await tester.ensureVisible(
      find.byKey(const Key('highlight-start-audio-text')),
    );
    await tester.tap(find.byKey(const Key('highlight-start-audio-text')));
    await tester.pumpAndSettle();
    expect(api.putRequests, isEmpty);
    expect(state.highlightConfig.version, 7);
    expect(state.highlightConfig.draft.isLegacy, isFalse);
    expect(
      tester.widget<TextFormField>(
        find.byKey(const Key('highlight-field-candidate_workers')),
      ).enabled,
      isTrue,
    );
    expect(
      tester.widget<SwitchListTile>(
        find.byKey(const Key('highlight-vision-enabled')),
      ).value,
      isFalse,
    );
    expect(tester.takeException(), isNull);
  });

  testWidgets('140 fake Billing 保存完整 JSON 与不可变历史且 master 参数不变', (
    tester,
  ) async {
    final billing = _FakeBilling();
    final api = AdminApi(
      'https://fake-billing.test',
      '',
      clientFactory: () => MockClient(billing.handle),
    );
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    await state.paramsV2.load();
    final masterBefore = Map<String, dynamic>.from(state.paramsV2.data);
    await _pumpSection(tester, state);
    await tester.pumpAndSettle();

    await tester.enterText(
      find.byKey(const Key('highlight-field-statement_pause_sec')),
      '0.85',
    );
    await tester.enterText(
      find.byKey(const Key('highlight-field-long_shot_step_sec')),
      '25',
    );
    await tester.enterText(
      find.byKey(const Key('highlight-field-max_context_expansion_sec')),
      '12',
    );
    await tester.enterText(
      find.byKey(const Key('highlight-field-candidate_min_sec')),
      '24',
    );
    await tester.enterText(
      find.byKey(const Key('highlight-field-candidate_target_sec')),
      '64',
    );
    await tester.enterText(
      find.byKey(const Key('highlight-field-candidate_max_sec')),
      '128',
    );
    await tester.enterText(
      find.byKey(const Key('highlight-field-max_event_duration_sec')),
      '140',
    );
    await tester.enterText(
      find.byKey(const Key('highlight-field-min_candidate_start_gap_sec')),
      '18',
    );
    await tester.enterText(
      find.byKey(const Key('highlight-field-max_highlights_per_episode')),
      '5',
    );
    await tester.enterText(
      find.byKey(const Key('highlight-field-candidate_workers')),
      '4',
    );
    await tester.ensureVisible(find.byKey(const Key('highlight-provider')));
    await tester.tap(find.byKey(const Key('highlight-provider')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('DeepSeek（纯文本）').last);
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('highlight-field-base_url')), findsNothing);
    expect(find.byKey(const Key('highlight-endpoint-readonly')), findsOneWidget);
    await tester.enterText(
      find.byKey(const Key('highlight-field-model')),
      'deepseek-chat',
    );
    await tester.enterText(
      find.byKey(const Key('highlight-field-timeout_sec')),
      '180',
    );
    await tester.enterText(
      find.byKey(const Key('highlight-field-stream_timestamp_tolerance_sec')),
      '0',
    );
    await tester.ensureVisible(find.byKey(const Key('highlight-config-save')));
    await tester.tap(find.byKey(const Key('highlight-config-save')));
    await tester.pumpAndSettle();

    expect(billing.highlightPuts, hasLength(1));
    expect(billing.highlightPuts.single.baseVersion, 0);
    final firstPayload = billing.highlightPuts.single.payload;
    expect(firstPayload, hasLength(48));
    expect(firstPayload['analysis_chain'], 'audio_text_stream_v1');
    expect(firstPayload['audio_feature_schema'], 'audio_features_v1');
    final streamDefaults = const HighlightConfig().toJson();
    for (final key in highlightExtendedConfigKeys) {
      expect(firstPayload, contains(key), reason: key);
      if (key != 'stream_timestamp_tolerance_sec') {
        expect(firstPayload[key], streamDefaults[key], reason: key);
      }
    }
    expect(firstPayload['stream_timestamp_tolerance_sec'], 0.0);
    expect(firstPayload['statement_pause_sec'], 0.85);
    expect(firstPayload['long_shot_step_sec'], 25.0);
    expect(firstPayload['max_context_expansion_sec'], 12.0);
    expect(firstPayload['candidate_min_sec'], 24.0);
    expect(firstPayload['candidate_target_sec'], 64.0);
    expect(firstPayload['candidate_max_sec'], 128.0);
    expect(firstPayload['min_candidate_start_gap_sec'], 18.0);
    expect(firstPayload['max_highlights_per_episode'], 5);
    expect(firstPayload['candidate_workers'], 4);
    expect(firstPayload['provider'], 'deepseek');
    expect(firstPayload['base_url'], 'https://api.deepseek.com/v1');
    expect(firstPayload['model'], 'deepseek-chat');
    expect(firstPayload['timeout_sec'], 180);
    expect(firstPayload['vision_enabled'], isFalse);
    final firstEncoded = jsonEncode(firstPayload);
    for (final forbidden in [
      'local_vision',
      'contact_sheet',
      'api_key',
      'secret_arn',
      'masked_key',
    ]) {
      expect(firstEncoded, isNot(contains(forbidden)), reason: forbidden);
    }

    final firstHistory = await api.highlightConfigHistory();
    expect(firstHistory.map((entry) => entry.version), [1]);
    final firstDetail = await api.highlightConfigHistoryDetail(1);
    expect(firstDetail.version, 1);
    expect(firstDetail.config.toJson(), firstPayload);

    await tester.enterText(
      find.byKey(const Key('highlight-field-statement_pause_sec')),
      '0.95',
    );
    await tester.ensureVisible(find.byKey(const Key('highlight-config-save')));
    await tester.tap(find.byKey(const Key('highlight-config-save')));
    await tester.pumpAndSettle();
    expect(billing.highlightPuts, hasLength(2));
    expect(billing.highlightPuts.last.baseVersion, 1);

    final history = await api.highlightConfigHistory();
    expect(history.map((entry) => entry.version), [2, 1]);
    final secondDetail = await api.highlightConfigHistoryDetail(2);
    final unchangedFirst = await api.highlightConfigHistoryDetail(1);
    expect(secondDetail.config.statementPauseSec, 0.95);
    expect(secondDetail.config.candidateWorkers, 4);
    expect(unchangedFirst.config.toJson(), firstPayload);
    expect(unchangedFirst.config.statementPauseSec, 0.85);

    expect(state.paramsV2.data, masterBefore);
    expect(billing.masterPayload, masterBefore);
    expect(billing.masterPuts, isEmpty);
    for (final key in firstPayload.keys) {
      expect(masterBefore, isNot(contains(key)), reason: key);
    }
    expect(tester.takeException(), isNull);
  });
}

class _FakeBilling {
  int highlightVersion = 0;
  Map<String, dynamic> currentHighlight = const HighlightConfig().toJson();
  final highlightHistory = <int, Map<String, dynamic>>{};
  final highlightPuts = <({int baseVersion, Map<String, dynamic> payload})>[];
  Map<String, dynamic> masterPayload = {
    'marker': 'ordinary-master-unchanged',
    'nested': {'value': 7},
  };
  final masterPuts = <Map<String, dynamic>>[];

  Future<http.Response> handle(http.Request request) async {
    final path = request.url.path;
    if (path == '/admin/login' && request.method == 'POST') {
      return _ok({
        'token': 'fake-session',
        'username': 'admin',
        'role': 'admin',
      });
    }
    if (path == '/admin/params' && request.method == 'GET') {
      return _ok(masterPayload, version: 7);
    }
    if (path == '/admin/params' && request.method == 'PUT') {
      final body = jsonDecode(request.body) as Map<String, dynamic>;
      masterPuts.add(
        Map<String, dynamic>.from(body['payload'] as Map),
      );
      return _ok(masterPayload, version: 8);
    }
    if (path == '/admin/params/highlight' && request.method == 'GET') {
      return _ok(_snapshot(highlightVersion, currentHighlight));
    }
    if (path == '/admin/params/highlight' && request.method == 'PUT') {
      final body = jsonDecode(request.body) as Map<String, dynamic>;
      final payload = Map<String, dynamic>.from(body['payload'] as Map);
      final baseVersion = (body['base_version'] as num).toInt();
      highlightPuts.add((baseVersion: baseVersion, payload: payload));
      if (baseVersion != highlightVersion) {
        return _error(409, 'CONFLICT', '高光配置已被他人修改');
      }
      final validation = HighlightConfig.fromJson(
        payload,
        requireAnalysisFields: true,
      ).validate();
      if (validation != null) {
        return _error(400, 'BAD_REQUEST', validation);
      }
      highlightVersion++;
      currentHighlight = _copy(payload);
      highlightHistory[highlightVersion] = _copy(payload);
      return _ok(
        _snapshot(highlightVersion, currentHighlight),
        version: highlightVersion,
      );
    }
    if (path == '/admin/params/highlight/history' && request.method == 'GET') {
      final versions = highlightHistory.keys.toList()
        ..sort((a, b) => b.compareTo(a));
      return _ok([
        for (final version in versions)
          {'version': version, 'saved_at': 1000 + version, 'actor': 'admin'},
      ]);
    }
    if (path.startsWith('/admin/params/highlight/history/') &&
        request.method == 'GET') {
      final version = int.tryParse(path.split('/').last) ?? 0;
      final payload = highlightHistory[version];
      if (payload == null) {
        return _error(404, 'HIGHLIGHT_CONFIG_NOT_FOUND', '版本不存在');
      }
      return _ok(_snapshot(version, payload), version: version);
    }
    return _error(404, 'NOT_FOUND', '未实现的 fake 路由 $path');
  }

  Map<String, dynamic> _snapshot(
    int version,
    Map<String, dynamic> payload,
  ) =>
      {
        'version': version,
        'sha256': 'fake-public-sha-$version',
        'config': _copy(payload),
        'saved_at': version == 0 ? 0 : 1000 + version,
        'actor': version == 0 ? '' : 'admin',
        'secrets': {
          'volcano': {'api_key_set': false},
          'deepseek': {'api_key_set': false},
        },
      };
}

Map<String, dynamic> _copy(Map<String, dynamic> value) =>
    (jsonDecode(jsonEncode(value)) as Map).cast<String, dynamic>();

http.Response _ok(Object message, {int version = 0}) => http.Response(
      jsonEncode({
        'ok': true,
        'message': jsonEncode(message),
        'param_version': version,
      }),
      200,
      headers: {'content-type': 'application/json; charset=utf-8'},
    );

http.Response _error(int status, String code, String message) => http.Response(
      jsonEncode({'ok': false, 'code': code, 'message': message}),
      status,
      headers: {'content-type': 'application/json; charset=utf-8'},
    );
