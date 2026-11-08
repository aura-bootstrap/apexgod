import 'dart:convert';
import 'dart:io';

import 'package:fengshen_dev_client/highlight_diagnostics.dart';
import 'package:fengshen_dev_client/modes/ai/models.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  test('全新配置默认本地回环且不猜模型,已保存缺省字段仍是旧云端', () {
    final fresh = HighlightConfig.fromJson(const {
      'version': 0,
      'scoring': <String, dynamic>{},
    });
    expect(fresh.isLocal, isTrue);
    expect(fresh.modelExecution, 'local');
    expect(fresh.scoreRoute, 'loopback');
    expect(fresh.scoring.provider, 'local');
    expect(fresh.scoring.baseUrl, 'http://127.0.0.1:11434/v1');
    expect(fresh.scoring.model, isEmpty);
    expect(fresh.scoring.visionEnabled, isFalse);
    expect(fresh.analysisChain, 'audio_text_v1');
    expect(fresh.localVision.enabled, isFalse);
    expect(fresh.localVisionSupported, isFalse);

    final legacy = HighlightConfig.fromJson(const {
      'version': 3,
      'scoring': {'provider': 'volcano', 'vision_enabled': true},
    });
    expect(legacy.isLocal, isFalse);
    expect(legacy.isLegacy, isTrue);
    expect(legacy.modelExecution, 'cloud');
    expect(legacy.scoreRoute, 'direct');
    expect(legacy.scoring.visionEnabled, isTrue);
  });

  test('本地 URL 只接受无凭据/query/fragment 的回环绝对 HTTP(S) URL', () {
    for (final url in [
      'http://127.0.0.1:11434/v1',
      'https://localhost:11434/v1',
      'http://[::1]:11434/v1',
    ]) {
      expect(validateHighlightLoopbackUrl(url), isNull, reason: url);
    }
    for (final url in [
      '',
      'http://192.168.1.2:11434/v1',
      'https://example.com/v1',
      'http://user:pass@127.0.0.1:11434/v1',
      'http://127.0.0.1:11434/v1?target=remote',
      'http://127.0.0.1:11434/v1#fragment',
      'ftp://127.0.0.1:11434/v1',
      'http://127.0.0.1:bad/v1',
    ]) {
      expect(validateHighlightLoopbackUrl(url), isNotNull, reason: url);
    }
    expect(validateHighlightModel(''), isNotNull);
    expect(validateHighlightModel('qwen2.5:7b'), isNull);
    expect(validateHighlightModel('bad model name'), isNotNull);
  });

  test('公开版本哈希排除秘密修订、本机路径和未接入的本地视觉投影', () {
    final base = HighlightConfig.fromJson(const {
      'version': 7,
      'local': {
        'subtitle_enabled': true,
        'transcript_cache_dir': r'W:\private-cache',
        'whisper_cli_path': r'W:\private\whisper.exe',
        'whisper_model_path': r'W:\private\model.bin',
        'vad_model_path': r'W:\private\vad.bin',
        'whisper_threads': 4,
        'scene_threshold': 0.3,
      },
      'analysis': {'candidate_workers': 2},
      'scoring': {
        'provider': 'local',
        'base_url': 'http://127.0.0.1:11434/v1',
        'model': 'qwen2.5:7b',
        'timeout_sec': 120,
        'vision_enabled': false,
      },
      'secret_revision': 'secret-revision-a',
      'analysis_chain': 'audio_text_v1',
      'audio_feature_schema': 'audio_features_v1',
      'prompt_version': 'audio_text_prompt_v1',
      'model_execution': 'local',
      'score_route': 'loopback',
    });
    final changedSecretAndPaths = HighlightConfig.fromJson({
      ...base.toJson(),
      'local': {
        ...base.local,
        'transcript_cache_dir': r'D:\other-cache',
        'whisper_cli_path': r'D:\other\whisper.exe',
      },
      'secret_revision': 'secret-revision-b',
    });
    expect(base.publicSHA256, changedSecretAndPaths.publicSHA256);
    expect(base.publicSHA256, matches(RegExp(r'^[0-9a-f]{64}$')));
    final projected = base.publicReferenceJson();
    expect(projected['secret_revision'], isEmpty);
    expect(projected['local']['transcript_cache_dir'], isEmpty);
    expect(projected['local']['whisper_cli_path'], isEmpty);
    expect(projected.containsKey('local_vision'), isFalse);
    expect(projected.toString(), isNot(contains('private')));
    expect(projected.toString(), isNot(contains('secret-revision')));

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
    final cases = [
      (
        'ffmpeg audio decode failed $secret $dialogue',
        HighlightDiagnosticCategory.audio,
        '',
        false,
        false,
      ),
      (
        'HIGHLIGHT_PREPARATION_FAILED: all_episodes_failed $secret $dialogue',
        HighlightDiagnosticCategory.audio,
        'local',
        false,
        false,
      ),
      (
        'whisper transcription failed $secret $dialogue',
        HighlightDiagnosticCategory.transcription,
        '',
        false,
        false,
      ),
      (
        'HTTP 500 model raw response $secret $dialogue',
        HighlightDiagnosticCategory.localModel,
        'local',
        false,
        false,
      ),
      (
        'HTTP 401 unauthorized api_key=$secret $dialogue',
        HighlightDiagnosticCategory.cloudAuthorization,
        'cloud',
        false,
        false,
      ),
      (
        'Volcano provider failed $secret $dialogue',
        HighlightDiagnosticCategory.cloudProvider,
        'cloud',
        false,
        false,
      ),
      (
        'multimodal failed $secret $dialogue',
        HighlightDiagnosticCategory.localVision,
        'local',
        true,
        false,
      ),
      (
        'ambiguous snapshot $secret $dialogue',
        HighlightDiagnosticCategory.ambiguousSnapshot,
        '',
        false,
        true,
      ),
    ];
    for (final item in cases) {
      final diagnostic = diagnoseHighlightError(
        item.$1,
        execution: item.$3,
        localVision: item.$4,
        ambiguousSnapshot: item.$5,
      );
      expect(diagnostic.category, item.$2);
      expect(diagnostic.message, isNot(contains(secret)));
      expect(diagnostic.message, isNot(contains(dialogue)));
      expect(diagnostic.message, isNot(contains(item.$1)));
    }
  });

  test('共享错误码 fixture 与 Go 稳定码保持相同中文分类和脱敏文案', () {
    final fixture = jsonDecode(
      File('../../testdata/highlight_error_contract.json').readAsStringSync(),
    ) as Map<String, dynamic>;
    const categories = <String, HighlightDiagnosticCategory>{
      'audio': HighlightDiagnosticCategory.audio,
      'transcription': HighlightDiagnosticCategory.transcription,
      'local_model': HighlightDiagnosticCategory.localModel,
      'cloud_authorization': HighlightDiagnosticCategory.cloudAuthorization,
      'cloud_model': HighlightDiagnosticCategory.cloudProvider,
      'local_vision': HighlightDiagnosticCategory.localVision,
      'ambiguous_snapshot': HighlightDiagnosticCategory.ambiguousSnapshot,
      'configuration': HighlightDiagnosticCategory.configuration,
    };
    for (final rawCase in fixture['cases'] as List<dynamic>) {
      final item = rawCase as Map<String, dynamic>;
      final diagnostic = diagnoseHighlightError(
        '[${item['code']}] sk-live-secret 台词正文 raw model response',
        execution: item['execution'] as String,
      );
      expect(diagnostic.category, categories[item['category']], reason: item['code']);
      expect(diagnostic.message, item['dev_message'], reason: item['code']);
      expect(diagnostic.message, isNot(contains('sk-live-secret')));
      expect(diagnostic.message, isNot(contains('台词正文')));
      expect(diagnostic.message, isNot(contains('raw model response')));
    }
  });
}
