import 'package:fengshen_dev_client/highlight_diagnostics.dart';
import 'package:fengshen_dev_client/modes/ai/models.dart';
import 'package:fengshen_dev_client/modes/traditional/models.dart' as trad;
import 'package:flutter_test/flutter_test.dart';

void main() {
  test('全新配置默认中心执行,历史直连/云端字段不再是可配置面', () {
    final fresh = HighlightConfig.fromJson(const {'version': 0});
    expect(fresh.analysisChain, 'audio_text_stream_v1');
    expect(fresh.isLegacy, isFalse);
    expect(fresh.needsRevision, isFalse);
    expect(fresh.toJson()['model_execution'], 'center');
    expect(fresh.toJson()['score_route'], 'center');
    expect(fresh.toJson().containsKey('scoring'), isFalse);
    expect(fresh.toJson().containsKey('local_vision'), isFalse);

    final legacy = HighlightConfig.fromJson(const {
      'version': 3,
      'analysis_chain': 'legacy_contact_sheet_v1',
      'scoring': {'provider': 'volcano', 'vision_enabled': true},
      'model_execution': 'cloud',
      'score_route': 'direct',
      'local_vision': {'enabled': true},
    });
    expect(legacy.isLegacy, isTrue);
    expect(legacy.needsRevision, isTrue);
    expect(legacy.toJson()['model_execution'], 'center');
    expect(legacy.toJson()['score_route'], 'center');
    expect(legacy.toJson().containsKey('scoring'), isFalse);
    expect(legacy.toJson().containsKey('local_vision'), isFalse);

    // 整集批处理链同样须显式修订,读取不静默迁移(保旧 Ref 哈希)。
    final batch =
        HighlightConfig.fromJson(const {'version': 5, 'analysis_chain': 'audio_text_v1'});
    expect(batch.isLegacy, isFalse);
    expect(batch.needsRevision, isTrue);
  });

  test('traditional 与 ai 双副本高光配置面逐字同构', () {
    const wire = {
      'version': 7,
      'local': {'subtitle_enabled': false, 'scene_threshold': 0.4},
      'analysis': {'candidate_workers': 3, 'min_highlights_per_episode': 0},
      'export': {
        'export_duration_seconds': {'min': 5, 'max': 30, 'default': 30},
      },
      'analysis_chain': 'audio_text_stream_v1',
      'audio_feature_schema': 'audio_features_v1',
      'prompt_version': 'audio_text_prompt_v1',
      'scoring': {'provider': 'volcano'},
      'model_execution': 'cloud',
      'score_route': 'direct',
    };
    expect(HighlightConfig.fromJson(wire).toJson(),
        trad.HighlightConfig.fromJson(wire).toJson());
    expect(HighlightConfig.fromJson(wire).publicReferenceJson(),
        trad.HighlightConfig.fromJson(wire).publicReferenceJson());
    expect(HighlightConfig.fromJson(wire).publicSHA256,
        trad.HighlightConfig.fromJson(wire).publicSHA256);
  });

  test('公开版本哈希只投影链路身份与两个本机开关,秘密与模型字段不参与', () {
    final base = HighlightConfig.fromJson({
      'version': 7,
      'local': {
        'subtitle_enabled': true,
        'scene_threshold': 0.3,
        'transcript_cache_dir': r'W:\private-cache',
        'whisper_cli_path': r'W:\private\whisper.exe',
        'whisper_model_path': r'W:\private\model.bin',
        'vad_model_path': r'W:\private\vad.bin',
        'whisper_threads': 4,
      },
      'analysis': {'candidate_workers': 2},
      'scoring': {
        'provider': 'local',
        'base_url': 'http://127.0.0.1:11434/v1',
        'model': 'qwen2.5:7b',
        'timeout_sec': 120,
        'vision_enabled': false,
      },
      'local_vision': {'enabled': true, 'base_url': 'http://127.0.0.1:11435/v1'},
      'secret_revision': 'secret-revision-a',
      'analysis_chain': 'audio_text_v1',
      'audio_feature_schema': 'audio_features_v1',
      'prompt_version': 'audio_text_prompt_v1',
      'model_execution': 'local',
      'score_route': 'loopback',
    });
    final projected = base.publicReferenceJson();
    expect(projected['local'], {'subtitle_enabled': true, 'scene_threshold': 0.3});
    expect(projected.containsKey('scoring'), isFalse);
    expect(projected.containsKey('local_vision'), isFalse);
    expect(projected['model_execution'], 'center');
    expect(projected['score_route'], 'center');
    expect(projected['secret_revision'], isEmpty);
    expect(projected.toString(), isNot(contains('private')));
    expect(projected.toString(), isNot(contains('secret-revision')));
    expect(projected.toString(), isNot(contains('11434')));
    expect(base.publicSHA256, matches(RegExp(r'^[0-9a-f]{64}$')));

    // 历史本机路径与秘密修订变化不改公开哈希:它们已不在投影面内。
    final changed = HighlightConfig.fromJson({
      ...base.toJson(),
      'local': {
        ...base.local,
        'transcript_cache_dir': r'D:\other-cache',
        'whisper_cli_path': r'D:\other\whisper.exe',
      },
      'secret_revision': 'secret-revision-b',
    });
    expect(base.publicSHA256, changed.publicSHA256);

    final response = HighlightConfigResponse.fromJson({
      'config': base.toJson(),
      'api_key_set': true,
      'config_ref': {'sha256': 'b' * 64},
    });
    expect(response.apiKeySet, isTrue);
    expect(response.publicSHA256, 'b' * 64);
  });

  test('分类中文诊断不泄露 Key、台词、提示词或模型原始响应', () {
    const secret = 'sk-live-do-not-show';
    const dialogue = '绝密台词正文与提示词';
    final cases = <(String, HighlightDiagnosticCategory, bool)>[
      ('ffmpeg audio decode failed $secret $dialogue',
          HighlightDiagnosticCategory.audio, false),
      ('HIGHLIGHT_PREPARATION_FAILED: all_episodes_failed $secret $dialogue',
          HighlightDiagnosticCategory.audio, false),
      ('whisper transcription failed $secret $dialogue',
          HighlightDiagnosticCategory.transcription, false),
      ('HTTP 500 model raw response $secret $dialogue',
          HighlightDiagnosticCategory.configuration, false),
      ('HTTP 401 unauthorized api_key=$secret $dialogue',
          HighlightDiagnosticCategory.cloudAuthorization, false),
      ('center timbre binding unavailable $secret $dialogue',
          HighlightDiagnosticCategory.configuration, false),
      ('ambiguous snapshot $secret $dialogue',
          HighlightDiagnosticCategory.ambiguousSnapshot, true),
      ('highlight_legacy_snapshot_unsupported $secret $dialogue',
          HighlightDiagnosticCategory.legacySnapshot, false),
    ];
    for (final item in cases) {
      final diagnostic =
          diagnoseHighlightError(item.$1, ambiguousSnapshot: item.$3);
      expect(diagnostic.category, item.$2, reason: item.$1);
      expect(diagnostic.message, isNot(contains(secret)));
      expect(diagnostic.message, isNot(contains(dialogue)));
      expect(diagnostic.message, isNot(contains(item.$1)));
    }
  });

  test('共享错误码 fixture 与 Go 稳定码保持相同中文分类和脱敏文案', () {
    // Mirrors the Go stable codes and their localized copy. Kept inline so the
    // contract lives with the client that renders it, not in a shared fixture.
    const configuration = '高光操作失败：请检查配置与本机引擎状态；敏感详情已隐藏。';
    const contract = <Map<String, String>>[
      {'code': 'HIGHLIGHT_CONFIG_INVALID', 'category': 'configuration', 'message': configuration},
      {'code': 'HIGHLIGHT_REQUEST_INVALID', 'category': 'configuration', 'message': configuration},
      {'code': 'HIGHLIGHT_UNAUTHORIZED', 'category': 'cloud_authorization', 'message': '授权失败：请检查设备授权与配额；秘密内容已隐藏。'},
      {'code': 'HIGHLIGHT_QUOTA_EXCEEDED', 'category': 'configuration', 'message': configuration},
      {'code': 'HIGHLIGHT_PROVIDER_TIMEOUT', 'category': 'configuration', 'message': configuration},
      {'code': 'HIGHLIGHT_PROVIDER_UNAVAILABLE', 'category': 'configuration', 'message': configuration},
      {'code': 'HIGHLIGHT_RESPONSE_INVALID', 'category': 'configuration', 'message': configuration},
      {'code': 'HIGHLIGHT_CANCELED', 'category': 'configuration', 'message': configuration},
      {'code': 'HIGHLIGHT_AUDIO_ANALYSIS_FAILED', 'category': 'audio', 'message': '音频分析失败：请检查源片音轨、音频解码与本机音频工具。'},
      {'code': 'HIGHLIGHT_TRANSCRIPT_FAILED', 'category': 'transcription', 'message': '转写失败：请检查中心转写绑定、音频输入与模型状态。'},
      {'code': 'HIGHLIGHT_LOCAL_MODEL_CONFIG_INVALID', 'category': 'configuration', 'message': configuration},
      {'code': 'HIGHLIGHT_LOCAL_ENDPOINT_REJECTED', 'category': 'configuration', 'message': configuration},
      {'code': 'HIGHLIGHT_LOCAL_SECRET_UNAVAILABLE', 'category': 'configuration', 'message': configuration},
      {'code': 'HIGHLIGHT_LOCAL_MODEL_UNAVAILABLE', 'category': 'configuration', 'message': configuration},
      {'code': 'HIGHLIGHT_AUDIO_FEATURES_INVALID', 'category': 'configuration', 'message': configuration},
      {'code': 'HIGHLIGHT_ANALYSIS_CHAIN_INVALID', 'category': 'configuration', 'message': configuration},
      {'code': 'HIGHLIGHT_AMBIGUOUS_EXECUTION', 'category': 'ambiguous_snapshot', 'message': '高光任务配置快照无法判定，请重新读取任务详情；不会改用当前全局配置。'},
      {'code': 'HIGHLIGHT_LOCAL_VISION_FAILED', 'category': 'configuration', 'message': configuration},
      {'code': 'HIGHLIGHT_LEGACY_SNAPSHOT_UNSUPPORTED', 'category': 'legacy_snapshot', 'message': highlightLegacySnapshotMessage},
    ];
    const categories = <String, HighlightDiagnosticCategory>{
      'audio': HighlightDiagnosticCategory.audio,
      'transcription': HighlightDiagnosticCategory.transcription,
      'cloud_authorization': HighlightDiagnosticCategory.cloudAuthorization,
      'ambiguous_snapshot': HighlightDiagnosticCategory.ambiguousSnapshot,
      'legacy_snapshot': HighlightDiagnosticCategory.legacySnapshot,
      'configuration': HighlightDiagnosticCategory.configuration,
    };
    for (final item in contract) {
      final diagnostic = diagnoseHighlightError(
        '[${item['code']}] sk-live-secret 台词正文 raw model response',
      );
      expect(diagnostic.category, categories[item['category']], reason: item['code']);
      expect(diagnostic.message, item['message'], reason: item['code']);
      expect(diagnostic.message, isNot(contains('sk-live-secret')));
      expect(diagnostic.message, isNot(contains('台词正文')));
      expect(diagnostic.message, isNot(contains('raw model response')));
    }
  });

  test('公开投影覆盖 38 个分析键,omitempty 零值省略且导出域随快照投影', () {
    const fresh = HighlightConfig();
    final projected = fresh.publicReferenceJson();
    final analysis = projected['analysis'] as Map<String, dynamic>;
    // 候选 min/target/max 三键已随导出区间接管移除;余 38 键中
    // max_candidates_per_episode 默认 0 按 omitempty 省略,min_highlights_per_episode 默认 1 保留。
    expect(analysis.length, 37);
    expect(analysis.containsKey('max_candidates_per_episode'), isFalse);
    expect(analysis['min_highlights_per_episode'], 1);
    expect(analysis['min_highlight_score'], 0.60);
    expect(analysis['max_highlights_per_episode'], 5);
    expect(analysis['stream_window_sec'], 30);
    expect(analysis['overlap_min_confidence'], 0.60);
    expect(projected.containsKey('export'), isFalse);

    final withExport = fresh.copyWith(export: const {
      'export_duration_seconds': {'min': 5, 'max': 30, 'default': 30},
    });
    final exportRef =
        withExport.publicReferenceJson()['export'] as Map<String, dynamic>;
    expect(exportRef['export_duration_seconds'],
        {'min': 5, 'max': 30, 'default': 30});
    expect(withExport.toJson()['export'], withExport.export);
    expect(
      HighlightConfig.fromJson(withExport.toJson()).export,
      withExport.export,
    );

    // 扩展键显式零值仍省略;每集保底 0 是合法值(不保底),音频文本链必须保留,
    // 与后端 MarshalJSON 的 canonical 投影一致。
    final zeroed = fresh.copyWith(analysis: const {
      'min_highlights_per_episode': 0,
      'stream_window_sec': 0,
      'max_candidates_per_episode': 4,
    });
    final zeroedAnalysis =
        zeroed.publicReferenceJson()['analysis'] as Map<String, dynamic>;
    expect(zeroedAnalysis['min_highlights_per_episode'], 0);
    expect(zeroedAnalysis.containsKey('stream_window_sec'), isFalse);
    expect(zeroedAnalysis['max_candidates_per_episode'], 4);
    expect(zeroedAnalysis.length, 37);

    // 旧视觉链沿用零值省略:保底 0 不进投影,历史档身份不漂移。
    final legacyZeroed = zeroed.copyWith(analysisChain: '');
    final legacyAnalysis =
        legacyZeroed.publicReferenceJson()['analysis'] as Map<String, dynamic>;
    expect(legacyAnalysis.containsKey('min_highlights_per_episode'), isFalse);
  });
}