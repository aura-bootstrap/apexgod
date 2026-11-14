import 'dart:convert';

import 'package:crypto/crypto.dart';

class TemplatePage {
  final List<TemplateSummary> templates;
  final int total;
  final int page;
  final int pageSize;

  const TemplatePage({this.templates = const [], this.total = 0, this.page = 1, this.pageSize = 20});

  factory TemplatePage.fromJson(Map<String, dynamic> j) => TemplatePage(
        templates: (j['templates'] as List? ?? const [])
            .whereType<Map>()
            .map((item) => TemplateSummary.fromJson(item.cast<String, dynamic>()))
            .toList(),
        total: (j['total'] as num?)?.toInt() ?? 0,
        page: (j['page'] as num?)?.toInt() ?? 1,
        pageSize: (j['page_size'] as num?)?.toInt() ?? 20,
      );
}

class TemplateSummary {
  final String id;
  final int version;
  final String name;
  final DateTime? savedAt;

  const TemplateSummary({required this.id, required this.version, required this.name, this.savedAt});

  factory TemplateSummary.fromJson(Map<String, dynamic> j) => TemplateSummary(
        id: j['id'] as String? ?? '',
        version: (j['version'] as num?)?.toInt() ?? 0,
        name: j['name'] as String? ?? '',
        savedAt: DateTime.tryParse(j['saved_at'] as String? ?? ''),
      );

  String get selectionKey => '$id@$version';
}

class TextTemplateInfo extends TemplateSummary {
  const TextTemplateInfo({required super.id, required super.version, required super.name, super.savedAt});
}

class TextTemplateDetailInfo extends TextTemplateInfo {
  final String visualRequirement;
  final String cameraRequirement;
  final String dialogueText;

  const TextTemplateDetailInfo({
    required super.id,
    required super.version,
    required super.name,
    super.savedAt,
    this.visualRequirement = '',
    this.cameraRequirement = '',
    this.dialogueText = '',
  });

  factory TextTemplateDetailInfo.fromJson(Map<String, dynamic> j) => TextTemplateDetailInfo(
        id: j['id'] as String? ?? '',
        version: (j['version'] as num?)?.toInt() ?? 0,
        name: j['name'] as String? ?? '',
        savedAt: DateTime.tryParse(j['saved_at'] as String? ?? ''),
        visualRequirement: j['visual_requirement'] as String? ?? '',
        cameraRequirement: j['camera_requirement'] as String? ?? '',
        dialogueText: j['dialogue_text'] as String? ?? '',
      );
}

class GenerationConfig {
  final String resolution;
  final int credits;
  final int durationSeconds;
  final String ratio;
  final String outputResolution;
  final bool autoDownload;

  const GenerationConfig({
    this.resolution = '768P',
    this.credits = 1,
    this.durationSeconds = 8,
    this.ratio = '9:16',
    this.outputResolution = 'original',
    this.autoDownload = true,
  });

  factory GenerationConfig.fromJson(Map<String, dynamic> j) => GenerationConfig(
        resolution: j['resolution'] as String? ?? '768P',
        credits: (j['credits'] as num?)?.toInt() ?? 1,
        durationSeconds: (j['duration_seconds'] as num?)?.toInt() ?? 8,
        ratio: j['ratio'] as String? ?? '9:16',
        outputResolution: j['output_resolution'] as String? ?? 'original',
        autoDownload: j['auto_download'] as bool? ?? true,
      );

  Map<String, dynamic> toJson() => {
        'resolution': resolution,
        'credits': credits,
        'duration_seconds': durationSeconds,
        'ratio': ratio,
        'output_resolution': outputResolution,
        'auto_download': autoDownload,
      };

  GenerationConfig copyWith({
    String? resolution,
    int? credits,
    int? durationSeconds,
    String? ratio,
    String? outputResolution,
    bool? autoDownload,
  }) =>
      GenerationConfig(
        resolution: resolution ?? this.resolution,
        credits: credits ?? this.credits,
        durationSeconds: durationSeconds ?? this.durationSeconds,
        ratio: ratio ?? this.ratio,
        outputResolution: outputResolution ?? this.outputResolution,
        autoDownload: autoDownload ?? this.autoDownload,
      );
}

const highlightAudioTextChain = 'audio_text_v1';
const highlightAudioTextStreamChain = 'audio_text_stream_v1';
const highlightLegacyChain = 'legacy_contact_sheet_v1';
const highlightAudioFeatureSchema = 'audio_features_v1';
const highlightAudioTextPrompt = 'audio_text_prompt_v1';
const highlightLocalBaseUrl = 'http://127.0.0.1:11434/v1';

/// 与管理版 highlight_params.dart / 服务端 params_defaults.json 的
/// highlight.analysis 默认表逐项一致，仅用于缺项回显与公开投影回退。
const highlightAnalysisDefaults = <String, Object>{
  'min_highlight_score': 0.60,
  'min_completeness_score': 0.70,
  'candidate_min_sec': 10,
  'candidate_target_sec': 12,
  'candidate_max_sec': 15,
  'long_shot_step_sec': 10,
  'min_candidate_start_gap_sec': 5,
  'statement_pause_sec': 0.6,
  'max_context_expansion_sec': 8,
  'max_event_duration_sec': 136,
  'max_lead_sec': 0.12,
  'max_trail_sec': 0.20,
  'min_mean_word_probability': 0.5,
  'min_boundary_word_probability': 0.35,
  'duplicate_overlap_ratio': 0.5,
  'min_highlights_per_episode': 1,
  'max_highlights_per_episode': 5,
  'max_candidates_per_episode': 0,
  'candidate_workers': 2,
  'stream_window_sec': 30,
  'stream_step_sec': 2,
  'stream_stable_rounds': 2,
  'stream_timestamp_tolerance_sec': 0.20,
  'stream_finalize_delay_sec': 2,
  'vad_noise_floor_percentile': 20,
  'vad_enter_offset_db': 10,
  'vad_exit_offset_db': 6,
  'vad_absolute_enter_dbfs': -50,
  'vad_absolute_exit_dbfs': -55,
  'vad_enter_frames': 2,
  'vad_exit_frames': 3,
  'vad_min_speech_duration_sec': 0.06,
  'vad_merge_speech_gap_sec': 0.20,
  'vad_pause_threshold_sec': 0.35,
  'pitch_min_hz': 70,
  'pitch_max_hz': 350,
  'pitch_min_rms': 0.003,
  'pitch_min_confidence': 0.55,
  'pitch_max_zero_crossing_rate': 0.30,
  'overlap_min_consecutive_frames': 3,
  'overlap_min_confidence': 0.60,
};

/// 仅属于完整音频文本配置的扩展键；后端 AnalysisConfig 对这些键与
/// min_highlights_per_episode 使用 omitempty，零值不进入公开投影。
const highlightExtendedConfigKeys = <String>[
  'max_candidates_per_episode',
  'stream_window_sec',
  'stream_step_sec',
  'stream_stable_rounds',
  'stream_timestamp_tolerance_sec',
  'stream_finalize_delay_sec',
  'vad_noise_floor_percentile',
  'vad_enter_offset_db',
  'vad_exit_offset_db',
  'vad_absolute_enter_dbfs',
  'vad_absolute_exit_dbfs',
  'vad_enter_frames',
  'vad_exit_frames',
  'vad_min_speech_duration_sec',
  'vad_merge_speech_gap_sec',
  'vad_pause_threshold_sec',
  'pitch_min_hz',
  'pitch_max_hz',
  'pitch_min_rms',
  'pitch_min_confidence',
  'pitch_max_zero_crossing_rate',
  'overlap_min_consecutive_frames',
  'overlap_min_confidence',
];

const highlightExportDefaults = <String, Object>{'min': 3, 'max': 60};

class HighlightScoringConfig {
  final String provider;
  final String baseUrl;
  final String model;
  final int timeoutSec;
  final bool visionEnabled;

  const HighlightScoringConfig({
    this.provider = 'local',
    this.baseUrl = highlightLocalBaseUrl,
    this.model = '',
    this.timeoutSec = 120,
    this.visionEnabled = false,
  });

  factory HighlightScoringConfig.fromJson(Map<String, dynamic> j) =>
      HighlightScoringConfig(
        provider: j['provider'] as String? ?? 'local',
        baseUrl: j['base_url'] as String? ?? highlightLocalBaseUrl,
        model: j['model'] as String? ?? '',
        timeoutSec: (j['timeout_sec'] as num?)?.toInt() ?? 120,
        visionEnabled: j['vision_enabled'] as bool? ?? false,
      );

  Map<String, dynamic> toJson() => {
        'provider': provider,
        'base_url': baseUrl,
        'model': model,
        'timeout_sec': timeoutSec,
        'vision_enabled': visionEnabled,
      };

  HighlightScoringConfig copyWith({
    String? provider,
    String? baseUrl,
    String? model,
    int? timeoutSec,
    bool? visionEnabled,
  }) =>
      HighlightScoringConfig(
        provider: provider ?? this.provider,
        baseUrl: baseUrl ?? this.baseUrl,
        model: model ?? this.model,
        timeoutSec: timeoutSec ?? this.timeoutSec,
        visionEnabled: visionEnabled ?? this.visionEnabled,
      );
}

/// 可选本地视觉的公开 UI 投影。当前引擎未返回此字段时只用于编辑与门禁，
/// 不会声称已经持久化；独立 Key 也只经显式请求字段提交。
class HighlightLocalVisionConfig {
  final bool enabled;
  final String baseUrl;
  final String model;
  final int timeoutSec;
  final String secretRevision;

  const HighlightLocalVisionConfig({
    this.enabled = false,
    this.baseUrl = highlightLocalBaseUrl,
    this.model = '',
    this.timeoutSec = 120,
    this.secretRevision = '',
  });

  factory HighlightLocalVisionConfig.fromJson(Map<String, dynamic> j) =>
      HighlightLocalVisionConfig(
        enabled: j['enabled'] as bool? ?? false,
        baseUrl: j['base_url'] as String? ?? highlightLocalBaseUrl,
        model: j['model'] as String? ?? '',
        timeoutSec: (j['timeout_sec'] as num?)?.toInt() ?? 120,
        secretRevision: j['secret_revision'] as String? ?? '',
      );

  Map<String, dynamic> toJson() => {
        'enabled': enabled,
        'base_url': baseUrl,
        'model': model,
        'timeout_sec': timeoutSec,
        'secret_revision': secretRevision,
      };

  HighlightLocalVisionConfig copyWith({
    bool? enabled,
    String? baseUrl,
    String? model,
    int? timeoutSec,
    String? secretRevision,
  }) =>
      HighlightLocalVisionConfig(
        enabled: enabled ?? this.enabled,
        baseUrl: baseUrl ?? this.baseUrl,
        model: model ?? this.model,
        timeoutSec: timeoutSec ?? this.timeoutSec,
        secretRevision: secretRevision ?? this.secretRevision,
      );
}

String? validateHighlightLoopbackUrl(String raw, {String label = 'Base URL'}) {
  final value = raw.trim();
  if (value.isEmpty) return '$label 不能为空';
  try {
    final uri = Uri.parse(value);
    final host = uri.host.toLowerCase();
    if ((uri.scheme != 'http' && uri.scheme != 'https') ||
        uri.host.isEmpty ||
        uri.userInfo.isNotEmpty ||
        uri.hasQuery ||
        uri.hasFragment) {
      return '$label 须为不含凭据、query 或 fragment 的绝对 HTTP(S) URL';
    }
    if (host != 'localhost' && host != '127.0.0.1' && host != '::1') {
      return '$label 仅允许 localhost、127.0.0.1 或 ::1 回环地址';
    }
    // 访问 port 以触发 Dart 对非法端口的延迟解析。
    uri.port;
  } catch (_) {
    return '$label 不是有效 URL';
  }
  return null;
}

String? validateHighlightModel(String raw, {String label = '模型'}) {
  final value = raw.trim();
  if (value.isEmpty) return '$label不能为空，需显式填写';
  if (!RegExp(r'^[A-Za-z0-9][A-Za-z0-9._:/-]{0,255}$').hasMatch(value)) {
    return '$label须为 1..256 位字母、数字或 . _ : / - 标识';
  }
  return null;
}

/// 版本化高光公开配置。密钥只通过独立请求字段提交，永不进入此快照。
class HighlightConfig {
  final int version;
  final Map<String, dynamic> local;
  final Map<String, dynamic> analysis;
  final Map<String, dynamic> export;
  final HighlightScoringConfig scoring;
  final String secretRevision;
  final String analysisChain;
  final String audioFeatureSchema;
  final String promptVersion;
  final String modelExecution;
  final String scoreRoute;
  final HighlightLocalVisionConfig localVision;
  final bool localVisionSupported;

  const HighlightConfig({
    this.version = 0,
    this.local = const {},
    this.analysis = const {},
    this.export = const {},
    this.scoring = const HighlightScoringConfig(),
    this.secretRevision = '',
    this.analysisChain = highlightAudioTextStreamChain,
    this.audioFeatureSchema = highlightAudioFeatureSchema,
    this.promptVersion = highlightAudioTextPrompt,
    this.modelExecution = 'local',
    this.scoreRoute = 'loopback',
    this.localVision = const HighlightLocalVisionConfig(),
    this.localVisionSupported = false,
  });

  factory HighlightConfig.fromJson(Map<String, dynamic> j) {
    final version = (j['version'] as num?)?.toInt() ?? 0;
    final fresh = version == 0;
    final vision = j['local_vision'];
    return HighlightConfig(
      version: version,
      local: (j['local'] as Map? ?? const {}).cast<String, dynamic>(),
      analysis: (j['analysis'] as Map? ?? const {}).cast<String, dynamic>(),
      export: (j['export'] as Map? ?? const {}).cast<String, dynamic>(),
      scoring: HighlightScoringConfig.fromJson(
          (j['scoring'] as Map? ?? const {}).cast<String, dynamic>()),
      secretRevision: j['secret_revision'] as String? ?? '',
      analysisChain: j['analysis_chain'] as String? ??
          (fresh ? highlightAudioTextStreamChain : ''),
      audioFeatureSchema: j['audio_feature_schema'] as String? ??
          (fresh ? highlightAudioFeatureSchema : ''),
      promptVersion:
          j['prompt_version'] as String? ?? (fresh ? highlightAudioTextPrompt : ''),
      modelExecution:
          j['model_execution'] as String? ?? (fresh ? 'local' : 'cloud'),
      scoreRoute: j['score_route'] as String? ?? (fresh ? 'loopback' : 'direct'),
      localVision: vision is Map
          ? HighlightLocalVisionConfig.fromJson(vision.cast<String, dynamic>())
          : const HighlightLocalVisionConfig(),
      localVisionSupported: j.containsKey('local_vision'),
    );
  }

  Map<String, dynamic> toJson() => {
        'version': version,
        'local': local,
        'analysis': analysis,
        if (export.isNotEmpty) 'export': export,
        'scoring': scoring.toJson(),
        'secret_revision': secretRevision,
        if (analysisChain.isNotEmpty) 'analysis_chain': analysisChain,
        if (audioFeatureSchema.isNotEmpty)
          'audio_feature_schema': audioFeatureSchema,
        if (promptVersion.isNotEmpty) 'prompt_version': promptVersion,
        if (modelExecution.isNotEmpty) 'model_execution': modelExecution,
        if (scoreRoute.isNotEmpty) 'score_route': scoreRoute,
        if (localVisionSupported) 'local_vision': localVision.toJson(),
      };

  bool get isLocal => modelExecution == 'local';
  bool get isLegacy =>
      analysisChain.isEmpty || analysisChain == highlightLegacyChain;
  bool get isStreaming => analysisChain == highlightAudioTextStreamChain;

  /// 旧链、批处理链或携带视觉字段的配置都必须经用户显式修订：界面已不提供换链入口，
  /// 而引擎刻意不静默迁移已存链(保旧 Ref 哈希)，修订按钮是唯一出路。
  bool get needsRevision =>
      isLegacy ||
      analysisChain == highlightAudioTextChain ||
      scoring.visionEnabled;

  HighlightConfig copyWith({
    Map<String, dynamic>? local,
    Map<String, dynamic>? analysis,
    Map<String, dynamic>? export,
    HighlightScoringConfig? scoring,
    String? analysisChain,
    String? audioFeatureSchema,
    String? promptVersion,
    String? modelExecution,
    String? scoreRoute,
    String? secretRevision,
    HighlightLocalVisionConfig? localVision,
    bool? localVisionSupported,
  }) =>
      HighlightConfig(
        version: version,
        local: local ?? this.local,
        analysis: analysis ?? this.analysis,
        export: export ?? this.export,
        scoring: scoring ?? this.scoring,
        secretRevision: secretRevision ?? this.secretRevision,
        analysisChain: analysisChain ?? this.analysisChain,
        audioFeatureSchema: audioFeatureSchema ?? this.audioFeatureSchema,
        promptVersion: promptVersion ?? this.promptVersion,
        modelExecution: modelExecution ?? this.modelExecution,
        scoreRoute: scoreRoute ?? this.scoreRoute,
        localVision: localVision ?? this.localVision,
        localVisionSupported: localVisionSupported ?? this.localVisionSupported,
      );

  /// 与后端 Config.Ref() 相同的公开字段投影；秘密和本机路径不参与摘要。
  /// 后端若显式返回 config_sha256，配置响应会优先采用该权威值。
  Map<String, dynamic> publicReferenceJson() {
    Object? localValue(String key, Object? fallback) =>
        local.containsKey(key) ? local[key] : fallback;
    Object? analysisValue(String key, Object? fallback) =>
        analysis.containsKey(key) ? analysis[key] : fallback;
    final localRef = <String, dynamic>{
      'subtitle_enabled': localValue('subtitle_enabled', true),
      'transcript_cache_dir': '',
      'whisper_cli_path': '',
      'whisper_model_path': '',
      'vad_model_path': '',
      'whisper_threads': localValue('whisper_threads', 4),
      'scene_threshold': localValue('scene_threshold', 0.3),
    };
    final analysisRef = <String, dynamic>{};
    // 后端对 min_highlights_per_episode 与全部扩展键使用 omitempty：
    // 零值不进入 canonical 投影，旧配置（无流式字段）的哈希语义保持不变。
    final omitZeroKeys = <String>{
      'min_highlights_per_episode',
      ...highlightExtendedConfigKeys,
    };
    for (final entry in highlightAnalysisDefaults.entries) {
      final value = analysisValue(entry.key, entry.value);
      if (omitZeroKeys.contains(entry.key) && value is num && value == 0) {
        continue;
      }
      analysisRef[entry.key] = value;
    }
    // 评分选择开关同属 analysis 域：反向 bool + omitempty，关闭态不进 canonical 投影。
    if (analysis['scoring_selection_disabled'] == true) {
      analysisRef['scoring_selection_disabled'] = true;
    }
    final exportDuration = export['export_duration_seconds'] as Map? ?? const {};
    Object? exportValue(String key, Object fallback) =>
        exportDuration.containsKey(key) ? exportDuration[key] : fallback;
    return <String, dynamic>{
      'version': version,
      'local': localRef,
      'analysis': analysisRef,
      if (export.isNotEmpty)
        'export': {
          'export_duration_seconds': {
            'min': exportValue('min', 3),
            'max': exportValue('max', 60),
            'default': exportValue('default', 60),
          },
        },
      'scoring': scoring.toJson(),
      'secret_revision': '',
      if (analysisChain.isNotEmpty) 'analysis_chain': analysisChain,
      if (audioFeatureSchema.isNotEmpty)
        'audio_feature_schema': audioFeatureSchema,
      if (promptVersion.isNotEmpty) 'prompt_version': promptVersion,
      if (modelExecution.isNotEmpty) 'model_execution': modelExecution,
      if (scoreRoute.isNotEmpty) 'score_route': scoreRoute,
      if (localVisionSupported)
        'local_vision': localVision.copyWith(secretRevision: '').toJson(),
    };
  }

  String get publicSHA256 =>
      sha256.convert(utf8.encode(jsonEncode(publicReferenceJson()))).toString();
}

class HighlightConfigResponse {
  final HighlightConfig config;
  final bool apiKeySet;
  final bool localVisionApiKeySet;
  final String sha256;

  const HighlightConfigResponse(
    this.config,
    this.apiKeySet, {
    this.localVisionApiKeySet = false,
    this.sha256 = '',
  });

  String get publicSHA256 => sha256.isNotEmpty ? sha256 : config.publicSHA256;

  factory HighlightConfigResponse.fromJson(Map<String, dynamic> j) {
    final config = j['config'];
    if (config is! Map) {
      throw const FormatException('高光配置响应缺少 config');
    }
    final ref = j['config_ref'];
    final refHash = ref is Map ? ref['sha256'] as String? ?? '' : '';
    final directHash = j['config_sha256'] as String? ??
        j['sha256'] as String? ??
        '';
    return HighlightConfigResponse(
      HighlightConfig.fromJson(config.cast<String, dynamic>()),
      j['api_key_set'] as bool? ?? false,
      localVisionApiKeySet: j['local_vision_api_key_set'] as bool? ?? false,
      sha256: directHash.isNotEmpty ? directHash : refHash,
    );
  }
}

class TemplateDetail {
  final TextTemplateDetailInfo template;
  final GenerationConfig generation;
  final DateTime? savedAt;

  const TemplateDetail({required this.template, this.generation = const GenerationConfig(), this.savedAt});

  factory TemplateDetail.fromJson(Map<String, dynamic> j) {
    final template = j['template'];
    final generation = j['generation'];
    if (template is! Map || generation is! Map) {
      throw const FormatException('本地模板详情缺少 template 或 generation');
    }
    return TemplateDetail(
      template: TextTemplateDetailInfo.fromJson(template.cast<String, dynamic>()),
      generation: GenerationConfig.fromJson(generation.cast<String, dynamic>()),
      savedAt: DateTime.tryParse(j['saved_at'] as String? ?? ''),
    );
  }

  Map<String, dynamic> toInputJson() => {
        'id': template.id,
        'name': template.name,
        'visual_requirement': template.visualRequirement,
        'camera_requirement': template.cameraRequirement,
        'dialogue_text': template.dialogueText,
        'generation': generation.toJson(),
      };
}

class TemplateDiff {
  final TemplateDetail from;
  final TemplateDetail to;

  const TemplateDiff(this.from, this.to);

  factory TemplateDiff.fromJson(Map<String, dynamic> j) {
    final from = j['from'];
    final to = j['to'];
    if (from is! Map || to is! Map) throw const FormatException('版本对比响应缺少 from/to');
    return TemplateDiff(
      TemplateDetail.fromJson(from.cast<String, dynamic>()),
      TemplateDetail.fromJson(to.cast<String, dynamic>()),
    );
  }
}

class TaskWindow {
  final List<TaskInfo> tasks;
  final int total;
  final bool hasNewer;
  final bool hasOlder;

  const TaskWindow(this.tasks, this.total, this.hasNewer, this.hasOlder);
}

const v3JobStatuses = <String>{
  'queued',
  'refining',
  'submitting',
  'running',
  'cancel_requested',
  'needs_review',
  'succeeded',
  'failed',
  'cancelled',
};

const v3ActiveJobStatuses = <String>{'queued', 'refining', 'submitting', 'running', 'cancel_requested'};

DateTime _requiredTime(Object? value, String field) {
  if (value is! String) throw FormatException('V3 $field 必须是 RFC3339 字符串');
  final parsed = DateTime.tryParse(value);
  if (parsed == null) throw FormatException('V3 $field 不是有效时间');
  return parsed;
}

DateTime? _optionalTime(Object? value, String field) {
  if (value == null || value == '') return null;
  return _requiredTime(value, field);
}

String _requiredId(Object? value) {
  if (value is! String || value.isEmpty) throw const FormatException('V3 job ID 必须是非空字符串');
  return value;
}

String _jobStatus(Object? value, {bool allowEmpty = false}) {
  if (allowEmpty && (value == null || value == '')) return '';
  if (value is! String || !v3JobStatuses.contains(value)) throw FormatException('未知 V3 任务状态: $value');
  return value;
}

class ImageRefInfo {
  final String imageId;
  final String sha256;

  const ImageRefInfo({this.imageId = '', this.sha256 = ''});

  factory ImageRefInfo.fromJson(Object? value) {
    if (value is! Map) return const ImageRefInfo();
    return ImageRefInfo(imageId: value['image_id'] as String? ?? '', sha256: value['sha256'] as String? ?? '');
  }
}

class PortraitVideoInput {
  final ImageRefInfo image;
  final String templateId;
  final int templateVersion;
  final String resolution;
  final int durationSeconds;
  final String ratio;

  const PortraitVideoInput({
    this.image = const ImageRefInfo(),
    this.templateId = '',
    this.templateVersion = 0,
    this.resolution = '',
    this.durationSeconds = 0,
    this.ratio = '',
  });

  factory PortraitVideoInput.fromJson(Object? value) {
    if (value is! Map) return const PortraitVideoInput();
    return PortraitVideoInput(
      image: ImageRefInfo.fromJson(value['image']),
      templateId: value['template_id'] as String? ?? '',
      templateVersion: (value['template_version'] as num?)?.toInt() ?? 0,
      resolution: value['resolution'] as String? ?? '',
      durationSeconds: (value['duration_seconds'] as num?)?.toInt() ?? 0,
      ratio: value['ratio'] as String? ?? '',
    );
  }
}

class PortraitVideoDraft {
  final String name;
  final String localImagePath;
  final String imageSHA256;
  final String templateId;
  final int templateVersion;
  final String resolution;
  final int durationSeconds;
  final String ratio;
  final String outputDir;
  final String outputResolution;
  final bool runNow;

  const PortraitVideoDraft({
    this.name = '',
    required this.localImagePath,
    required this.imageSHA256,
    required this.templateId,
    required this.templateVersion,
    required this.resolution,
    required this.durationSeconds,
    required this.ratio,
    required this.outputDir,
    this.outputResolution = 'original',
    this.runNow = true,
  });

  Map<String, dynamic> toJson() => {
        'name': name,
        'local_image_path': localImagePath,
        'image_sha256': imageSHA256,
        'template_id': templateId,
        'template_version': templateVersion,
        'resolution': resolution,
        'duration_seconds': durationSeconds,
        'ratio': ratio,
        'output_dir': outputDir,
        'output_resolution': outputResolution,
        'run_now': runNow,
      };
}

class TaskErrorInfo {
  final String code;
  final String message;

  const TaskErrorInfo({this.code = '', this.message = ''});

  factory TaskErrorInfo.fromJson(Object? value) {
    if (value is! Map) return const TaskErrorInfo();
    return TaskErrorInfo(code: value['code'] as String? ?? '', message: value['message'] as String? ?? '');
  }

  String get label => message.trim().isNotEmpty ? message.trim() : code.trim();
}

class ArtifactInfo {
  final String id;
  final String kind;
  final int schemaVersion;
  final int size;
  final String sha256;
  final DateTime? expiresAt;
  final String state;
  final String deliveryPath;
  final int deliverySize;
  final String deliverySha256;
  final String error;

  const ArtifactInfo({
    required this.id,
    this.kind = '',
    this.schemaVersion = 0,
    this.size = 0,
    this.sha256 = '',
    this.expiresAt,
    this.state = 'pending',
    this.deliveryPath = '',
    this.deliverySize = 0,
    this.deliverySha256 = '',
    this.error = '',
  });

  factory ArtifactInfo.fromJson(Map<String, dynamic> j) => ArtifactInfo(
        id: _requiredId(j['id']),
        kind: j['kind'] as String? ?? '',
        schemaVersion: (j['schema_version'] as num?)?.toInt() ?? 0,
        size: (j['size'] as num?)?.toInt() ?? 0,
        sha256: j['sha256'] as String? ?? '',
        expiresAt: _optionalTime(j['expires_at'], 'artifact.expires_at'),
        state: j['state'] as String? ?? 'pending',
        deliveryPath: j['delivery_path'] as String? ?? '',
        deliverySize: (j['delivery_size'] as num?)?.toInt() ?? 0,
        deliverySha256: j['delivery_sha256'] as String? ?? '',
        error: j['error'] as String? ?? '',
      );

  bool get delivered => state == 'delivered';
  bool get canOpen => delivered && deliveryPath.isNotEmpty;
  String get kindLabel => kind == 'video' ? '视频' : '产物';
  String get stateLabel => switch (state) {
        'pending' => '等待远端产物',
        'ready' => '待下载',
        'delivering' => '下载交付中',
        'delivered' => '已交付',
        'failed' => '交付失败',
        _ => '状态未知',
      };
}

class TaskInfo {
  final int sequence;
  final String id;
  final String remoteId;
  final String name;
  final String status;
  final String remoteStatus;
  final PortraitVideoInput input;
  final String localImagePath;
  final int imageSize;
  final String imageState;
  final String templateHash;
  final String outputDir;
  final String outputResolution;
  final List<ArtifactInfo> artifacts;
  final bool runRequested;
  final bool autoDownload;
  final bool downloadRequested;
  final bool createUnknown;
  final TaskErrorInfo? lastError;
  final DateTime createdAt;
  final DateTime updatedAt;
  final DateTime? remoteCreatedAt;

  const TaskInfo({
    required this.id,
    required this.name,
    required this.status,
    required this.createdAt,
    required this.updatedAt,
    this.sequence = 0,
    this.remoteId = '',
    this.remoteStatus = '',
    this.input = const PortraitVideoInput(),
    this.localImagePath = '',
    this.imageSize = 0,
    this.imageState = '',
    this.templateHash = '',
    this.outputDir = '',
    this.outputResolution = 'original',
    this.artifacts = const [],
    this.runRequested = false,
    this.autoDownload = true,
    this.downloadRequested = false,
    this.createUnknown = false,
    this.lastError,
    this.remoteCreatedAt,
  });

  factory TaskInfo.fromJson(Map<String, dynamic> j) => TaskInfo(
        sequence: (j['sequence'] as num?)?.toInt() ?? 0,
        id: _requiredId(j['id']),
        remoteId: j['job_id'] as String? ?? '',
        name: j['name'] as String? ?? '',
        status: _jobStatus(j['status']),
        remoteStatus: _jobStatus(j['remote_status'], allowEmpty: true),
        input: PortraitVideoInput.fromJson(j['input']),
        localImagePath: j['local_image_path'] as String? ?? '',
        imageSize: (j['image_size'] as num?)?.toInt() ?? 0,
        imageState: j['image_state'] as String? ?? '',
        templateHash: j['template_hash'] as String? ?? '',
        outputDir: j['output_dir'] as String? ?? '',
        outputResolution: j['output_resolution'] as String? ?? 'original',
        artifacts: (j['artifacts'] as List? ?? const [])
            .whereType<Map>()
            .map((item) => ArtifactInfo.fromJson(item.cast<String, dynamic>()))
            .toList(),
        runRequested: j['run_requested'] as bool? ?? false,
        autoDownload: j['auto_download'] as bool? ?? true,
        downloadRequested: j['download_requested'] as bool? ?? false,
        createUnknown: j['create_unknown'] as bool? ?? false,
        lastError: j['last_error'] is Map ? TaskErrorInfo.fromJson(j['last_error']) : null,
        createdAt: _requiredTime(j['created_at'], 'created_at'),
        updatedAt: _requiredTime(j['updated_at'], 'updated_at'),
        remoteCreatedAt: _optionalTime(j['remote_created_at'], 'remote_created_at'),
      );

  bool get active => v3ActiveJobStatuses.contains(status);
  bool get terminal => status == 'succeeded' || status == 'failed' || status == 'cancelled';
  bool get needsReview => status == 'needs_review';
  bool get remoteActive => v3ActiveJobStatuses.contains(remoteStatus);
  bool get canRun => status == 'queued' && !runRequested;
  bool get canCancel => active && runRequested;
  bool get awaitingDownload =>
      status == 'running' && remoteStatus == 'succeeded' && !runRequested && artifacts.any((item) => !item.delivered);
  bool get canDownload =>
      (remoteStatus == 'succeeded' || status == 'succeeded') && artifacts.any((item) => !item.delivered);
  bool get canDelete {
    final draft = status == 'queued' && !runRequested && remoteId.isEmpty && !createUnknown;
    return draft || (!active && !createUnknown && !remoteActive && remoteStatus != 'needs_review');
  }

  int get deliveredCount => artifacts.where((item) => item.delivered).length;
  bool get allArtifactsDelivered => artifacts.isNotEmpty && deliveredCount == artifacts.length;
  double get deliveryProgress =>
      artifacts.isEmpty ? (status == 'succeeded' ? 1 : 0) : deliveredCount / artifacts.length;
  String get statusLabel => awaitingDownload ? '待下载' : jobStatusLabel(status);
  String get remoteStatusLabel => remoteStatus.isEmpty ? '尚未提交' : jobStatusLabel(remoteStatus);
  String get imageStateLabel => switch (imageState) {
        'uploading' => '图片上传中',
        'uploaded' => '正脸校验中',
        'validated' => '正脸校验通过',
        'legacy' when remoteId.isNotEmpty || createUnknown => '旧任务保留远端恢复',
        'legacy' => '旧任务不可恢复',
        _ => '待服务端正脸校验',
      };
  int get stageIndex {
    if (status == 'succeeded' || remoteStatus == 'succeeded' || artifacts.isNotEmpty) return 4;
    if (remoteStatus == 'submitting' || remoteStatus == 'running' || remoteStatus == 'cancel_requested') return 3;
    if (remoteStatus == 'refining' || (remoteId.isNotEmpty && remoteStatus == 'queued')) return 2;
    if (imageState == 'uploaded' || imageState == 'validated') return 1;
    return 0;
  }

  String get stageLabel {
    if (status == 'succeeded') return '已完成';
    if (awaitingDownload) return '等待本地下载';
    if (remoteStatus == 'succeeded' || artifacts.any((item) => item.state == 'delivering')) return '本地下载中';
    if (remoteStatus == 'refining' || (remoteId.isNotEmpty && remoteStatus == 'queued')) return '文本微调中';
    if (remoteStatus == 'submitting' || remoteStatus == 'running') return '视频生成中';
    if (imageState == 'uploaded') return '正脸校验中';
    if (imageState == 'validated') return '正脸校验通过';
    if (imageState == 'uploading' || (runRequested && remoteId.isEmpty)) return '图片上传中';
    return '待上传校验';
  }

  String get createdLabel => formatTaskTime(createdAt);
}

const taskStageLabels = <String>['图片上传', '正脸校验', '文本微调', '视频生成', '本地下载'];

String jobStatusLabel(String status) => switch (status) {
      'queued' => '排队等待',
      'refining' => '文本微调中',
      'submitting' => '提交中',
      'running' => '运行中',
      'cancel_requested' => '取消中',
      'needs_review' => '需要人工核查',
      'succeeded' => '已完成',
      'failed' => '失败',
      'cancelled' => '已取消',
      _ => '未知状态',
    };

String formatTaskTime(DateTime value, {bool seconds = false}) {
  final date = value.toLocal();
  String two(int part) => part.toString().padLeft(2, '0');
  final day = '${date.year}-${two(date.month)}-${two(date.day)}';
  final time = '${two(date.hour)}:${two(date.minute)}';
  return seconds ? '$day $time:${two(date.second)}' : '$day $time';
}

class RunStateInfo {
  final bool running;
  final List<String> activeTaskIds;
  final int queued;
  final String stage;
  final String taskId;

  const RunStateInfo({
    this.running = false,
    this.activeTaskIds = const [],
    this.queued = 0,
    this.stage = '',
    this.taskId = '',
  });

  factory RunStateInfo.fromJson(Map<String, dynamic> j) => RunStateInfo(
        running: j['running'] as bool? ?? false,
        activeTaskIds: (j['active_task_ids'] as List? ?? const [])
            .whereType<String>()
            .where((id) => id.isNotEmpty)
            .toList(),
        queued: (j['queued'] as num?)?.toInt() ?? 0,
        stage: j['stage'] as String? ?? '',
        taskId: j['task_id'] as String? ?? '',
      );

  String get primaryTaskId =>
      taskId.isNotEmpty ? taskId : (activeTaskIds.isEmpty ? '' : activeTaskIds.first);
}

class EngineEvent {
  final String type;
  final String level;
  final String jobId;
  final TaskInfo? task;
  final TaskErrorInfo? error;
  final String msg;
  final String ts;

  const EngineEvent({
    required this.type,
    this.level = '',
    this.jobId = '',
    this.task,
    this.error,
    this.msg = '',
    this.ts = '',
  });

  factory EngineEvent.fromJson(Map<String, dynamic> j) => EngineEvent(
        type: j['type'] as String? ?? 'job',
        level: j['level'] is String ? j['level'] as String : '',
        jobId: j['job_id'] as String? ?? '',
        task: j['job'] is Map ? TaskInfo.fromJson((j['job'] as Map).cast<String, dynamic>()) : null,
        error: j['error'] is Map ? TaskErrorInfo.fromJson(j['error']) : null,
        msg: j['msg'] is String ? j['msg'] as String : '',
        ts: j['ts'] is String ? j['ts'] as String : '',
      );
}

Map<String, dynamic> decodeJsonObject(String body) {
  final decoded = jsonDecode(body);
  if (decoded is! Map) throw const FormatException('响应必须是 JSON 对象');
  return decoded.cast<String, dynamic>();
}
