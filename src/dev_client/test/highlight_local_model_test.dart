import 'package:fengshen_dev_client/highlight_diagnostics.dart';
import 'package:fengshen_dev_client/modes/ai/models.dart';
import 'package:fengshen_dev_client/modes/traditional/app_state.dart';
import 'package:fengshen_dev_client/modes/traditional/engine_client.dart';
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

    // 整集批处理链同样须显式修订,读取不静默迁移。
    final batch =
        HighlightConfig.fromJson(const {'version': 5, 'analysis_chain': 'audio_text_v1'});
    expect(batch.isLegacy, isFalse);
    expect(batch.needsRevision, isTrue);
  });

  test('traditional 与 ai 双副本高光配置面逐字同构', () {
    const wire = {
      'version': 7,
      'local': {'subtitle_enabled': false, 'scene_threshold': 0.4},
      'media': {'subtitle_enabled': false, 'scene_threshold': 0.4},
      'quality': {'candidate_workers': 3, 'min_highlights_per_episode': 0},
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
  });

  test('原始配置无损往返,秘密字段不复活,响应只消费配置与密钥存在标记', () {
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
      'quality': {'candidate_workers': 2},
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
    expect(base.toJson()['local'], base.local);
    expect(base.toJson()['quality'], base.quality);
    expect(base.toJson().containsKey('scoring'), isFalse);
    expect(base.toJson().containsKey('local_vision'), isFalse);
    expect(base.toJson()['model_execution'], 'center');
    expect(base.toJson()['score_route'], 'center');

    final response = HighlightConfigResponse.fromJson({
      'config': base.toJson(),
      'api_key_set': true,
    });
    expect(response.apiKeySet, isTrue);
    expect(response.config.toJson(), base.toJson());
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

  test('删集续跑与断点拒绝给出可操作中文诊断且脱敏', () {
    const secret = 'sk-live-do-not-show';
    final cases = [
      ('HIGHLIGHT_INPUT_CHANGED: episode 12 size changed $secret', '已删除的剧集不影响续跑'),
      ('HIGHLIGHT_INPUT_CHANGED: episode 12 changed $secret; highlight_output_shortfall 完成 598/2000', '恢复原文件或新建任务'),
      ('HIGHLIGHT_CATALOG_INVALID: stream resume identity mismatch $secret', '任务标识或执行配置不一致'),
      ('stream resume identity mismatch $secret; highlight_output_shortfall 完成 598/2000', '恢复原任务配置后重试'),
      ('HIGHLIGHT_CATALOG_INVALID: malformed JSON $secret', '高光断点目录校验失败或已损坏'),
    ];
    for (final item in cases) {
      final diagnostic = diagnoseHighlightError(item.$1);
      expect(diagnostic.category, HighlightDiagnosticCategory.configuration);
      expect(diagnostic.message, contains(item.$2), reason: item.$1);
      expect(diagnostic.message, isNot(contains(secret)));
      expect(diagnostic.message, isNot(contains('敏感详情已隐藏')));
    }
  });

  test('dev 高光事件展示删集续跑明确诊断并保留总结 warn 原文', () {
    final state = AppState(EngineClient());
    state.handleEvent(trad.EngineEvent('log', 'error', 0, 0,
        'HIGHLIGHT_INPUT_CHANGED: episode 12 changed sk-secret', '12:00:01',
        stageId: 'highlight_select'));
    expect(state.logs.last.kind, LogKind.err);
    expect(state.logs.last.text, contains('已删除的剧集不影响续跑'));
    expect(state.logs.last.text, isNot(contains('sk-secret')));

    for (final summary in [
      '高光任务总结：处理成功 12 集，失败 0 集，成片 598/2000 条',
      '高光目标理论上限提示：当前集数与导出时长最多约 1500 条，低于目标 2000 条',
    ]) {
      state.handleEvent(trad.EngineEvent('log', 'warn', 0, 0, summary, '12:00:02',
          stageId: 'highlight_select'));
      expect(state.logs.last.kind, LogKind.warn);
      expect(state.logs.last.text, summary);
    }
  });

  test('剧集正则无匹配给出可操作诊断,不落通用脱敏兜底', () {
    for (final raw in [
      r'剧集正则在目录 "D:\挂载\某剧" 中无匹配: "^某剧-8-(\d+)\.mp4$"',
      r'在 D:\挂载\某剧 里没找到匹配 "^某剧-8-(\d+)\.mp4$" 的剧集文件',
    ]) {
      final diagnostic = diagnoseHighlightError(raw);
      expect(diagnostic.category, HighlightDiagnosticCategory.configuration);
      expect(diagnostic.message, contains('历史成片'));
      expect(diagnostic.message, contains('重新创建任务'));
      expect(diagnostic.message, isNot(contains('敏感详情已隐藏')));
      expect(diagnostic.message, isNot(contains('D:\\挂载')));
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

  test('五分组原始 JSON 直读直写,显式零值与导出域完整保留', () {
    const fresh = HighlightConfig(
      quality: {
        'min_highlights_per_episode': 0,
        'max_candidates_per_episode': 0,
      },
      window: {'candidate_target_sec': 60},
      stream: {'stream_window_sec': 0},
      localAudio: {'vad_enter_frames': 0},
      media: {'subtitle_enabled': false, 'scene_threshold': 0.95},
      export: {
        'export_duration_seconds': {'min': 5, 'max': 30, 'default': 30},
      },
    );
    final json = fresh.toJson();
    expect(json['quality'], fresh.quality);
    expect(json['window'], fresh.window);
    expect(json['stream'], fresh.stream);
    expect(json['local_audio'], fresh.localAudio);
    expect(json['media'], fresh.media);
    expect(json['export'], fresh.export);
    expect(HighlightConfig.fromJson(json).toJson(), json);
    expect(HighlightConfig.fromJson(json).group('media'), fresh.media);
  });

  test('旧高光 JSON 缺 media 时使用默认值,copyWith 保留显式媒体值', () {
    final old = HighlightConfig.fromJson(const {
      'version': 7,
      'analysis_chain': 'audio_text_stream_v1',
    });
    expect(old.media, isEmpty);
    expect(highlightAnalysisDefault('subtitle_enabled'), isTrue);
    expect(highlightAnalysisDefault('scene_threshold'), 0.3);

    final explicit = old.copyWith(media: const {
      'subtitle_enabled': false,
      'scene_threshold': 0.05,
    });
    expect(explicit.media, {
      'subtitle_enabled': false,
      'scene_threshold': 0.05,
    });
    expect(explicit.toJson()['media'], explicit.media);
    expect(old.media, isEmpty);
  });
}