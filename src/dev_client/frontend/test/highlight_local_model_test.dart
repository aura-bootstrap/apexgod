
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
    expect(fresh.analysisChain, 'audio_text_stream_v1');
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
        HighlightDiagnosticCategory.cloudModel,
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
    // Mirrors the Go stable codes and their localized copy. Kept inline so the
    // contract lives with the client that renders it, not in a shared fixture.
    const contract = <Map<String, String>>[
      {'code': 'HIGHLIGHT_CONFIG_INVALID', 'category': 'configuration', 'execution': '', 'message': '高光操作失败：请检查配置与本机引擎状态；敏感详情已隐藏。'},
      {'code': 'HIGHLIGHT_REQUEST_INVALID', 'category': 'configuration', 'execution': '', 'message': '高光操作失败：请检查配置与本机引擎状态；敏感详情已隐藏。'},
      {'code': 'HIGHLIGHT_UNAUTHORIZED', 'category': 'cloud_authorization', 'execution': 'cloud', 'message': '云端授权失败：请检查 Provider 与 API Key；密钥内容已隐藏。'},
      {'code': 'HIGHLIGHT_QUOTA_EXCEEDED', 'category': 'cloud_model', 'execution': 'cloud', 'message': '云端模型失败：请检查 Provider、Base URL、模型、超时与服务状态。'},
      {'code': 'HIGHLIGHT_PROVIDER_TIMEOUT', 'category': 'cloud_model', 'execution': 'cloud', 'message': '云端模型失败：请检查 Provider、Base URL、模型、超时与服务状态。'},
      {'code': 'HIGHLIGHT_PROVIDER_UNAVAILABLE', 'category': 'cloud_model', 'execution': 'cloud', 'message': '云端模型失败：请检查 Provider、Base URL、模型、超时与服务状态。'},
      {'code': 'HIGHLIGHT_RESPONSE_INVALID', 'category': 'cloud_model', 'execution': 'cloud', 'message': '云端模型失败：请检查 Provider、Base URL、模型、超时与服务状态。'},
      {'code': 'HIGHLIGHT_CANCELED', 'category': 'configuration', 'execution': '', 'message': '高光操作失败：请检查配置与本机引擎状态；敏感详情已隐藏。'},
      {'code': 'HIGHLIGHT_AUDIO_ANALYSIS_FAILED', 'category': 'audio', 'execution': '', 'message': '音频分析失败：请检查源片音轨、音频解码与本机音频工具。'},
      {'code': 'HIGHLIGHT_TRANSCRIPT_FAILED', 'category': 'transcription', 'execution': '', 'message': '转写失败：请检查 Whisper 模型、音频输入与本机转写工具。'},
      {'code': 'HIGHLIGHT_LOCAL_MODEL_CONFIG_INVALID', 'category': 'local_model', 'execution': '', 'message': '本地模型不可用：请检查回环服务、Base URL、模型与超时设置。'},
      {'code': 'HIGHLIGHT_LOCAL_ENDPOINT_REJECTED', 'category': 'local_model', 'execution': '', 'message': '本地模型不可用：请检查回环服务、Base URL、模型与超时设置。'},
      {'code': 'HIGHLIGHT_LOCAL_SECRET_UNAVAILABLE', 'category': 'local_model', 'execution': '', 'message': '本地模型不可用：请检查回环服务、Base URL、模型与超时设置。'},
      {'code': 'HIGHLIGHT_LOCAL_MODEL_UNAVAILABLE', 'category': 'local_model', 'execution': '', 'message': '本地模型不可用：请检查回环服务、Base URL、模型与超时设置。'},
      {'code': 'HIGHLIGHT_AUDIO_FEATURES_INVALID', 'category': 'configuration', 'execution': '', 'message': '高光操作失败：请检查配置与本机引擎状态；敏感详情已隐藏。'},
      {'code': 'HIGHLIGHT_ANALYSIS_CHAIN_INVALID', 'category': 'configuration', 'execution': '', 'message': '高光操作失败：请检查配置与本机引擎状态；敏感详情已隐藏。'},
      {'code': 'HIGHLIGHT_AMBIGUOUS_EXECUTION', 'category': 'ambiguous_snapshot', 'execution': '', 'message': '高光任务配置快照无法判定，请重新读取任务详情；不会改用当前全局配置。'},
      {'code': 'HIGHLIGHT_LOCAL_VISION_FAILED', 'category': 'local_vision', 'execution': '', 'message': '本地视觉补充失败：请检查独立回环多模态服务、Base URL、模型与超时。'},
    ];
    const categories = <String, HighlightDiagnosticCategory>{
      'audio': HighlightDiagnosticCategory.audio,
      'transcription': HighlightDiagnosticCategory.transcription,
      'local_model': HighlightDiagnosticCategory.localModel,
      'cloud_authorization': HighlightDiagnosticCategory.cloudAuthorization,
      'cloud_model': HighlightDiagnosticCategory.cloudModel,
      'local_vision': HighlightDiagnosticCategory.localVision,
      'ambiguous_snapshot': HighlightDiagnosticCategory.ambiguousSnapshot,
      'configuration': HighlightDiagnosticCategory.configuration,
    };
    for (final item in contract) {
      final diagnostic = diagnoseHighlightError(
        '[${item['code']}] sk-live-secret 台词正文 raw model response',
        execution: item['execution']!,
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
